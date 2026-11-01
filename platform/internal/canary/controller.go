package canary

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/alert"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/audit"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/cache"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/control"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/flags"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/pubsub"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

// ValidationError means the request itself is wrong (HTTP 400).
type ValidationError string

func (e ValidationError) Error() string { return string(e) }

// ErrWrongState means the plan isn't in a state that allows this action (HTTP 409).
var ErrWrongState = errors.New("plan is not in a state that allows this")

// Controller changes plan state. The API (humans) and the Engine (automatic)
// both use it, so every transition updates SQL, the flag, and Pub/Sub the same way.
type Controller struct {
	Store *store.Store
	Flags *control.Service
	Bus   *pubsub.Bus
	Cache *cache.Cache
	Alert *alert.Notifier
}

func (c *Controller) Create(ctx context.Context, p store.Plan) (store.Plan, error) {
	if p.TargetType == "" {
		p.TargetType = "flag"
	}
	if p.TargetType != "flag" && p.TargetType != "build" {
		return p, ValidationError(`target_type must be "flag" or "build"`)
	}
	if len(p.Steps) == 0 {
		return p, ValidationError("a plan needs at least one step")
	}
	prev := 0
	for i, st := range p.Steps {
		if st.Percentage <= prev || st.Percentage > 100 {
			return p, ValidationError(fmt.Sprintf("step %d: percentages must go up, between 1 and 100", i+1))
		}
		if st.MinWaitSeconds < 0 || st.MinRequests < 0 {
			return p, ValidationError(fmt.Sprintf("step %d: min_wait_seconds and min_requests can't be negative", i+1))
		}
		prev = st.Percentage
	}
	if prev != 100 {
		return p, ValidationError("the last step must be 100%")
	}
	for _, hc := range p.Checks {
		if hc.Metric == "" || hc.MaxIncrease < 0 {
			return p, ValidationError("each health check needs a metric and max_increase >= 0")
		}
	}
	if _, err := c.Flags.GetFlag(ctx, p.Environment, p.FlagKey); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return p, ValidationError("flag " + p.FlagKey + " not found in " + p.Environment)
		}
		return p, err
	}
	p, err := c.Store.CreatePlan(ctx, p)
	if errors.Is(err, store.ErrConflict) {
		return p, fmt.Errorf("flag already has an unfinished rollout: %w", store.ErrConflict)
	}
	return p, err
}

func (c *Controller) Start(ctx context.Context, id int, by string) (store.Plan, error) {
	p, err := c.Store.GetPlan(ctx, id)
	if err != nil {
		return p, err
	}
	now := time.Now().UTC()
	p.Status, p.CurrentStep, p.StartedAt, p.StepStartedAt = store.StatusRunning, 1, &now, &now
	if err := c.transition(ctx, p, store.StatusPending); err != nil {
		return p, err
	}
	st, _ := p.Current()
	err = c.setPercentage(ctx, p, st.Percentage, by, fmt.Sprintf("rollout #%d started: step 1 (%d%%)", p.ID, st.Percentage))
	return p, err
}

func (c *Controller) Pause(ctx context.Context, id int, by, reason string) (store.Plan, error) {
	p, err := c.Store.GetPlan(ctx, id)
	if err != nil {
		return p, err
	}
	p.Status = store.StatusPaused
	if err := c.transition(ctx, p, store.StatusRunning); err != nil {
		return p, err
	}
	slog.Info("rollout paused", "plan", p.ID, "flag", p.FlagKey, "by", by, "reason", reason)
	return p, nil
}

// Resume restarts the current step's clock, so the wait time and minimum
// requests are measured fresh.
func (c *Controller) Resume(ctx context.Context, id int, by string) (store.Plan, error) {
	p, err := c.Store.GetPlan(ctx, id)
	if err != nil {
		return p, err
	}
	now := time.Now().UTC()
	p.Status, p.StepStartedAt = store.StatusRunning, &now
	if err := c.transition(ctx, p, store.StatusPaused); err != nil {
		return p, err
	}
	slog.Info("rollout resumed", "plan", p.ID, "flag", p.FlagKey, "by", by)
	return p, nil
}

// Rollback turns the flag off (0%), marks the plan rolled back, saves the
// health report and alerts the team.
func (c *Controller) Rollback(ctx context.Context, p store.Plan, by, reason string, report *Report) (store.Plan, error) {
	p.Status = store.StatusRolledBack
	if err := c.transition(ctx, p, store.StatusRunning, store.StatusPaused); err != nil {
		return p, err
	}
	_, _, err := c.Flags.Update(ctx, p.Environment, p.FlagKey, by, reason, func(f *flags.Flag) error {
		f.Enabled, f.Percentage = false, 0
		return nil
	})
	if err != nil {
		return p, fmt.Errorf("plan marked rolled back but flag update failed: %w", err)
	}
	if report == nil {
		report = &Report{PlanID: p.ID, Step: p.CurrentStep, Decision: Rollback, Reason: reason, At: time.Now().UTC()}
	}
	c.recordDecision(ctx, p, *report)
	c.Alert.Send(alert.Alert{
		Title: "Rollout rolled back", FlagKey: p.FlagKey, Environment: p.Environment,
		Reason: reason, Details: report,
	})
	return p, nil
}

// Promote moves to the next step. Reaching the last (100%) step completes the plan.
func (c *Controller) Promote(ctx context.Context, p store.Plan, report Report) (store.Plan, error) {
	if p.CurrentStep >= len(p.Steps) {
		return p, ErrWrongState
	}
	now := time.Now().UTC()
	p.CurrentStep++
	p.StepStartedAt = &now
	if p.CurrentStep == len(p.Steps) {
		p.Status = store.StatusCompleted
	}
	if err := c.transition(ctx, p, store.StatusRunning); err != nil {
		return p, err
	}
	st, _ := p.Current()
	reason := fmt.Sprintf("rollout #%d: step %d → %d%% (%s)", p.ID, p.CurrentStep, st.Percentage, report.Reason)
	if err := c.setPercentage(ctx, p, st.Percentage, audit.ByCanary, reason); err != nil {
		return p, err
	}
	c.recordDecision(ctx, p, report)
	return p, nil
}

func (c *Controller) transition(ctx context.Context, p store.Plan, from ...string) error {
	err := c.Store.UpdatePlanState(ctx, p, from...)
	if errors.Is(err, store.ErrConflict) {
		return ErrWrongState
	}
	if err != nil {
		return err
	}
	if err := c.Bus.PublishRollout(ctx, p.ID); err != nil {
		slog.Error("could not announce rollout change", "plan", p.ID, "err", err)
	}
	return nil
}

func (c *Controller) setPercentage(ctx context.Context, p store.Plan, pct int, by, reason string) error {
	_, _, err := c.Flags.Update(ctx, p.Environment, p.FlagKey, by, reason, func(f *flags.Flag) error {
		f.Enabled, f.Percentage = true, pct
		return nil
	})
	return err
}

func (c *Controller) recordDecision(ctx context.Context, p store.Plan, r Report) {
	details, _ := json.Marshal(r)
	if err := c.Store.InsertDecision(ctx, store.Decision{
		PlanID: p.ID, StepNo: r.Step, Verdict: r.Decision, Details: details,
	}); err != nil {
		slog.Error("could not save canary decision", "plan", p.ID, "err", err)
	}
	c.SaveLatest(ctx, r)
}

func latestKey(planID int) string { return "ff:canary:last:" + strconv.Itoa(planID) }

// SaveLatest keeps the most recent report in Redis (not SQL) because "wait"
// reports are written every few seconds.
func (c *Controller) SaveLatest(ctx context.Context, r Report) {
	if err := c.Cache.SetJSON(ctx, latestKey(r.PlanID), r, 7*24*time.Hour); err != nil {
		slog.Warn("could not save latest canary report", "plan", r.PlanID, "err", err)
	}
}

func (c *Controller) Latest(ctx context.Context, planID int) (*Report, error) {
	var r Report
	ok, err := c.Cache.GetJSON(ctx, latestKey(planID), &r)
	if !ok || err != nil {
		return nil, err
	}
	return &r, nil
}
