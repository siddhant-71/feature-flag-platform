package canary

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/alert"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/audit"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/metrics"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

const (
	leaderKey    = "ff:canary:leader"
	recentWindow = 60 * time.Second // hard limits look at this much recent data
)

var (
	promLeader = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "ff_canary_leader", Help: "1 if this engine instance is the active leader.",
	})
	promRunning = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "ff_canary_running_plans", Help: "Rollout plans this engine is driving.",
	})
	promDecisions = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "ff_canary_decisions_total", Help: "Promote/rollback decisions made.",
	}, []string{"decision"})
)

// Engine is the control loop. Several can run for safety; a Redis lock makes
// sure only one acts at a time. It reads health data from Redis on every tick
// and only touches SQL when a plan changes state.
type Engine struct {
	Ctl       *Controller
	Collector *metrics.Collector
	Interval  time.Duration
	Opt       Options
	ID        string // unique per process, for the leader lock

	plans map[int]store.Plan
}

func (e *Engine) Run(ctx context.Context) {
	e.plans = map[int]store.Plan{}
	events := e.Ctl.Bus.SubscribeRollouts(ctx)
	tick := time.NewTicker(e.Interval)
	defer tick.Stop()
	leader := false

	for {
		select {
		case <-ctx.Done():
			return
		case id, ok := <-events:
			if !ok {
				return
			}
			if leader {
				e.reload(ctx, id)
			}
		case <-tick.C:
			held, err := e.Ctl.Cache.HoldLock(ctx, leaderKey, e.ID, 3*e.Interval)
			if err != nil || !held {
				if leader {
					slog.Warn("lost canary leadership", "err", err)
				}
				leader = false
				promLeader.Set(0)
				continue
			}
			if !leader {
				if err := e.loadAll(ctx); err != nil {
					slog.Error("became leader but could not load plans; retrying", "err", err)
					continue
				}
				leader = true
				promLeader.Set(1)
				slog.Info("canary engine is leader", "id", e.ID, "running_plans", len(e.plans))
			}
			for id := range e.plans {
				e.step(ctx, e.plans[id])
			}
			promRunning.Set(float64(len(e.plans)))
		}
	}
}

func (e *Engine) loadAll(ctx context.Context) error {
	plans, err := e.Ctl.Store.ListPlans(ctx, "", store.StatusRunning)
	if err != nil {
		return err
	}
	e.plans = map[int]store.Plan{}
	for _, p := range plans {
		e.plans[p.ID] = p
	}
	return nil
}

func (e *Engine) reload(ctx context.Context, id int) {
	p, err := e.Ctl.Store.GetPlan(ctx, id)
	if err != nil {
		slog.Error("could not reload plan", "plan", id, "err", err)
		return
	}
	e.track(p)
}

func (e *Engine) track(p store.Plan) {
	if p.Status == store.StatusRunning {
		e.plans[p.ID] = p
	} else {
		delete(e.plans, p.ID)
	}
}

// step runs one check of one plan.
func (e *Engine) step(ctx context.Context, p store.Plan) {
	st, ok := p.Current()
	if !ok {
		return
	}
	log := slog.With("plan", p.ID, "flag", p.FlagKey, "env", p.Environment, "step", p.CurrentStep)

	f, err := e.Ctl.Flags.GetFlag(ctx, p.Environment, p.FlagKey)
	if errors.Is(err, store.ErrNotFound) {
		log.Warn("flag was deleted; stopping rollout")
		if _, err := e.Ctl.Pause(ctx, p.ID, audit.ByCanary, "flag deleted"); err == nil {
			delete(e.plans, p.ID)
		}
		return
	}
	if err != nil {
		log.Error("could not read flag", "err", err)
		return
	}
	// Make sure the flag matches the step (e.g. a previous write failed halfway).
	if !f.Enabled || f.Percentage != st.Percentage {
		reason := fmt.Sprintf("rollout #%d: set to step %d (%d%%)", p.ID, p.CurrentStep, st.Percentage)
		if err := e.Ctl.setPercentage(ctx, p, st.Percentage, audit.ByCanary, reason); err != nil {
			log.Error("could not set flag to step percentage", "err", err)
		}
		return
	}

	now := time.Now().UTC()
	stepStart := now
	if p.StepStartedAt != nil {
		stepStart = *p.StepStartedAt
	}
	report := Report{PlanID: p.ID, Step: p.CurrentStep, Percentage: st.Percentage, At: now}

	// 1. Hard limits: look at only the last minute, act right away.
	recent, err := e.Collector.Window(ctx, p.Environment, p.FlagKey, metrics.GroupNew, later(stepStart, now.Add(-recentWindow)), now)
	if err != nil {
		log.Error("could not read recent health data", "err", err)
		return
	}
	if hit, why := HardLimit(recent, p.Checks, e.Opt); hit {
		report.Decision, report.Reason, report.NewRequests = Rollback, why, recent.Requests
		e.act(ctx, p, f, report)
		return
	}

	// 2. Full comparison since the step began.
	newS, err1 := e.Collector.Window(ctx, p.Environment, p.FlagKey, metrics.GroupNew, stepStart, now)
	oldS, err2 := e.Collector.Window(ctx, p.Environment, p.FlagKey, metrics.GroupOld, stepStart, now)
	if err := errors.Join(err1, err2); err != nil {
		log.Error("could not read health data", "err", err)
		return
	}
	report.NewRequests, report.OldRequests = newS.Requests, oldS.Requests
	report.Signals = Analyze(newS, oldS, p.Checks, e.Opt)

	waited := now.Sub(stepStart)
	minWait := time.Duration(st.MinWaitSeconds) * time.Second
	switch {
	case waited < minWait:
		report.Decision = Wait
		report.Reason = fmt.Sprintf("waiting %s of %s", waited.Truncate(time.Second), minWait)
	case newS.Requests < int64(st.MinRequests):
		report.Decision = Wait
		report.Reason = fmt.Sprintf("need %d requests on new code, have %d", st.MinRequests, newS.Requests)
	default:
		report.Decision, report.Reason = Decide(report.Signals)
	}
	e.act(ctx, p, f, report)
}

func (e *Engine) act(ctx context.Context, p store.Plan, f flags.Flag, r Report) {
	log := slog.With("plan", p.ID, "flag", p.FlagKey, "env", p.Environment, "step", p.CurrentStep)
	switch r.Decision {
	case Wait:
		e.Ctl.SaveLatest(ctx, r)

	case Promote:
		np, err := e.Ctl.Promote(ctx, p, r)
		if err != nil {
			log.Error("promote failed", "err", err)
			return
		}
		promDecisions.WithLabelValues(Promote).Inc()
		st, _ := np.Current()
		log.Info("promoted", "to_percentage", st.Percentage, "status", np.Status)
		e.track(np)

	case Rollback:
		if !f.AutoRollback {
			// The team asked not to auto-rollback this flag: stop and ask a human.
			np, err := e.Ctl.Pause(ctx, p.ID, audit.ByCanary, r.Reason)
			if err != nil {
				log.Error("pause failed", "err", err)
				return
			}
			e.Ctl.SaveLatest(ctx, r)
			e.Ctl.Alert.Send(alertFor(np, "Rollout paused: unhealthy, auto-rollback is off", r))
			e.track(np)
			return
		}
		np, err := e.Ctl.Rollback(ctx, p, audit.ByRollback, r.Reason, &r)
		if err != nil {
			log.Error("rollback failed", "err", err)
			return
		}
		promDecisions.WithLabelValues(Rollback).Inc()
		log.Warn("rolled back", "reason", r.Reason)
		e.track(np)
	}
}

func alertFor(p store.Plan, title string, r Report) alert.Alert {
	return alert.Alert{Title: title, FlagKey: p.FlagKey, Environment: p.Environment, Reason: r.Reason, Details: r}
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}
