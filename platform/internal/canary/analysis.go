// Package canary runs rollout plans: it moves a flag up the staircase
// (1% → 5% → … → 100%) while the new group is healthy, and rolls back when
// statistics say the new group is really worse than the old one.
package canary

import (
	"fmt"
	"strings"
	"time"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/metrics"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

// Signal verdicts.
const (
	Pass   = "pass"
	Fail   = "fail"
	NoData = "no_data"
)

// Plan decisions.
const (
	Promote  = "promote"
	Rollback = "rollback"
	Wait     = "wait"
)

type Options struct {
	// Alpha is how sure we must be before calling the new group worse.
	// 0.001 = "less than 0.1% chance this gap is luck". It's strict because one
	// release runs ~12 tests (3 signals × 4 steps); at 0.01 a healthy release
	// would be wrongly rolled back about 1 time in 10.
	Alpha float64
	// MinSamples is the fewest events per group before a signal is judged.
	MinSamples int64
	// HardLimitMinSamples is the fewest new-group events before a hard limit can fire.
	HardLimitMinSamples int64
}

var DefaultOptions = Options{Alpha: 0.001, MinSamples: 50, HardLimitMinSamples: 20}

// DefaultChecks apply when a plan doesn't list its own.
var DefaultChecks = []store.HealthCheck{
	{Metric: "error_rate", MaxIncrease: 0.01, HardLimit: ptr(0.20)},
	{Metric: "latency_p99", MaxIncrease: 0.25},
}

func ptr(f float64) *float64 { return &f }

type Signal struct {
	Metric  string  `json:"metric"`
	Verdict string  `json:"verdict"`
	New     float64 `json:"new"`
	Old     float64 `json:"old"`
	NewN    int64   `json:"new_n"`
	OldN    int64   `json:"old_n"`
	PValue  float64 `json:"p_value"`
	Limit   float64 `json:"limit"` // worst allowed value for the new group
	Reason  string  `json:"reason"`
}

// Report is the health report saved with every promote/rollback decision.
type Report struct {
	PlanID      int       `json:"plan_id"`
	Step        int       `json:"step"`
	Percentage  int       `json:"percentage"`
	Decision    string    `json:"decision"`
	Reason      string    `json:"reason"`
	NewRequests int64     `json:"new_requests"`
	OldRequests int64     `json:"old_requests"`
	Signals     []Signal  `json:"signals"`
	At          time.Time `json:"at"`
}

func checksOrDefault(cs []store.HealthCheck) []store.HealthCheck {
	if len(cs) == 0 {
		return DefaultChecks
	}
	return cs
}

// Analyze judges every health check, comparing the new group with the old group.
func Analyze(newS, oldS metrics.Stats, checks []store.HealthCheck, opt Options) []Signal {
	out := make([]Signal, 0, len(checks))
	for _, c := range checksOrDefault(checks) {
		switch c.Metric {
		case "error_rate":
			out = append(out, rateSignal(c, newS.ErrorRate(), oldS.ErrorRate(), opt))
		case "latency_p95":
			out = append(out, latencySignal(c, 0.95, newS, oldS, opt))
		case "latency_p99":
			out = append(out, latencySignal(c, 0.99, newS, oldS, opt))
		default: // a business metric the app reports, e.g. "payment"
			out = append(out, rateSignal(c, newS.Business[c.Metric], oldS.Business[c.Metric], opt))
		}
	}
	return out
}

// rateSignal: fail only if the new rate is higher by more than MaxIncrease
// (absolute) AND the test says that gap is very unlikely to be luck.
func rateSignal(c store.HealthCheck, nw, od metrics.Rate, opt Options) Signal {
	s := Signal{Metric: c.Metric, New: nw.Value(), Old: od.Value(), NewN: nw.N, OldN: od.N, PValue: 1}
	s.Limit = s.Old + c.MaxIncrease
	if nw.N < opt.MinSamples || od.N < opt.MinSamples {
		s.Verdict, s.Reason = NoData, fmt.Sprintf("need %d events per group", opt.MinSamples)
		return s
	}
	s.PValue = FailureRateWorse(nw.Fail, nw.N, od.Fail, od.N)
	if s.New > s.Limit && s.PValue < opt.Alpha {
		s.Verdict = Fail
		s.Reason = fmt.Sprintf("%s %.2f%% vs %.2f%% (allowed +%.2f pts, p=%.4f)",
			c.Metric, 100*s.New, 100*s.Old, 100*c.MaxIncrease, s.PValue)
		return s
	}
	s.Verdict = Pass
	return s
}

// latencySignal compares a percentile (p95/p99). The test: take the old
// group's p99 as a line; about 1% of old requests are slower than it. If the
// new group has significantly more requests over that line AND its p99 is
// more than MaxIncrease (relative) above the old p99, the new code is slower.
func latencySignal(c store.HealthCheck, q float64, nw, od metrics.Stats, opt Options) Signal {
	s := Signal{Metric: c.Metric, NewN: nw.Requests, OldN: od.Requests, PValue: 1}
	if nw.Requests < opt.MinSamples || od.Requests < opt.MinSamples {
		s.Verdict, s.Reason = NoData, fmt.Sprintf("need %d requests per group", opt.MinSamples)
		return s
	}
	s.New, s.Old = nw.Quantile(q), od.Quantile(q)
	s.Limit = s.Old * (1 + c.MaxIncrease)

	line := od.QuantileBucket(q)
	s.PValue = FailureRateWorse(nw.CountAbove(line), nw.Requests, od.CountAbove(line), od.Requests)
	if s.New > s.Limit && s.PValue < opt.Alpha {
		s.Verdict = Fail
		s.Reason = fmt.Sprintf("%s %.0fms vs %.0fms (allowed +%.0f%%, p=%.4f)",
			c.Metric, s.New, s.Old, 100*c.MaxIncrease, s.PValue)
		return s
	}
	s.Verdict = Pass
	return s
}

// Decide: any fail → rollback; all pass → promote; otherwise wait for more data.
func Decide(signals []Signal) (decision, reason string) {
	var fails, waits []string
	for _, s := range signals {
		switch s.Verdict {
		case Fail:
			fails = append(fails, s.Reason)
		case NoData:
			waits = append(waits, s.Metric)
		}
	}
	switch {
	case len(fails) > 0:
		return Rollback, strings.Join(fails, "; ")
	case len(waits) > 0:
		return Wait, "not enough data: " + strings.Join(waits, ", ")
	default:
		return Promote, "all health signals passed"
	}
}

// HardLimit checks recent new-group data against absolute ceilings. These fire
// immediately, without waiting for the step's minimum time or a statistical test.
func HardLimit(recent metrics.Stats, checks []store.HealthCheck, opt Options) (bool, string) {
	for _, c := range checksOrDefault(checks) {
		if c.HardLimit == nil {
			continue
		}
		limit := *c.HardLimit
		switch c.Metric {
		case "error_rate":
			if recent.Requests >= opt.HardLimitMinSamples && recent.ErrorRate().Value() > limit {
				return true, fmt.Sprintf("hard limit: error rate %.1f%% > %.1f%%", 100*recent.ErrorRate().Value(), 100*limit)
			}
		case "latency_p95", "latency_p99":
			q := 0.99
			if c.Metric == "latency_p95" {
				q = 0.95
			}
			if recent.Requests >= opt.HardLimitMinSamples && recent.Quantile(q) > limit {
				return true, fmt.Sprintf("hard limit: %s %.0fms > %.0fms", c.Metric, recent.Quantile(q), limit)
			}
		default:
			r := recent.Business[c.Metric]
			if r.N >= opt.HardLimitMinSamples && r.Value() > limit {
				return true, fmt.Sprintf("hard limit: %s failures %.1f%% > %.1f%%", c.Metric, 100*r.Value(), 100*limit)
			}
		}
	}
	return false, ""
}
