package canary

import (
	"math"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/siddhant-71/feature-flag-platform/platform/internal/metrics"
	"github.com/siddhant-71/feature-flag-platform/platform/internal/store"
)

// release describes how a simulated version behaves.
type release struct {
	errRate      float64
	medianMs     float64
	extraMs      float64 // added to every request
	paymentFails float64
}

var healthy = release{errRate: 0.01, medianMs: 100, paymentFails: 0.005}

// simulate builds the stats n requests of r would produce.
// Latency is log-normal (a long right tail, like real services).
func simulate(rng *rand.Rand, r release, n int) metrics.Stats {
	s := metrics.NewStats()
	for i := 0; i < n; i++ {
		s.Requests++
		if rng.Float64() < r.errRate {
			s.Errors++
		}
		lat := r.medianMs*math.Exp(0.5*rng.NormFloat64()) + r.extraMs
		s.Latency[metrics.BucketIndex(lat)]++
		p := s.Business["payment"]
		p.N++
		if rng.Float64() < r.paymentFails {
			p.Fail++
		}
		s.Business["payment"] = p
	}
	return s
}

var planSteps = []store.Step{
	{Percentage: 1, MinRequests: 500},
	{Percentage: 5, MinRequests: 2000},
	{Percentage: 25, MinRequests: 10000},
	{Percentage: 50, MinRequests: 20000},
}

var planChecks = []store.HealthCheck{
	{Metric: "error_rate", MaxIncrease: 0.01},
	{Metric: "latency_p99", MaxIncrease: 0.25},
	{Metric: "payment", MaxIncrease: 0.01},
}

// runRollout walks the plan and returns the step it rolled back at (0 = reached 100%).
func runRollout(rng *rand.Rand, newRelease release) (rolledBackAt int, reason string) {
	for i, st := range planSteps {
		nNew := st.MinRequests
		nOld := nNew * (100 - st.Percentage) / st.Percentage // traffic splits by percentage
		sig := Analyze(simulate(rng, newRelease, nNew), simulate(rng, healthy, nOld), planChecks, DefaultOptions)
		if d, why := Decide(sig); d == Rollback {
			return i + 1, why
		}
	}
	return 0, ""
}

func TestNoFalseRollbacksOnHealthyReleases(t *testing.T) {
	if testing.Short() {
		t.Skip("simulation")
	}
	runs := 100 // FF_SIM_RUNS=1000 go test ./internal/canary/ for a longer check
	if n, err := strconv.Atoi(os.Getenv("FF_SIM_RUNS")); err == nil && n > 0 {
		runs = n
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for run := 1; run <= runs; run++ {
		if step, why := runRollout(rng, healthy); step != 0 {
			t.Fatalf("run %d: healthy release rolled back at step %d: %s", run, step, why)
		}
	}
}

func TestBadReleasesCaughtEarly(t *testing.T) {
	cases := map[string]release{
		"+3% errors":        {errRate: 0.04, medianMs: 100, paymentFails: 0.005},
		"+500ms latency":    {errRate: 0.01, medianMs: 100, extraMs: 500, paymentFails: 0.005},
		"+3% payment fails": {errRate: 0.01, medianMs: 100, paymentFails: 0.035},
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			rng := rand.New(rand.NewPCG(3, 4))
			for run := 1; run <= 20; run++ {
				step, _ := runRollout(rng, bad)
				if step == 0 || step > 2 {
					t.Fatalf("run %d: caught at step %d, want step 1 or 2 (1%% or 5%%)", run, step)
				}
			}
		})
	}
}

func TestNotEnoughDataWaits(t *testing.T) {
	rng := rand.New(rand.NewPCG(5, 6))
	sig := Analyze(simulate(rng, healthy, 10), simulate(rng, healthy, 10_000), nil, DefaultOptions)
	if d, _ := Decide(sig); d != Wait {
		t.Fatalf("decision = %s, want wait", d)
	}
}

func TestSmallSampleBadLuckIsNotARollback(t *testing.T) {
	// 2 errors in 60 requests is "3.3%" but not real evidence against a 1% baseline.
	n, o := metrics.NewStats(), metrics.NewStats()
	n.Requests, n.Errors = 60, 2
	o.Requests, o.Errors = 10_000, 100
	s := rateSignal(store.HealthCheck{Metric: "error_rate", MaxIncrease: 0.01}, n.ErrorRate(), o.ErrorRate(), DefaultOptions)
	if s.Verdict == Fail {
		t.Fatalf("rolled back on bad luck: %+v", s)
	}
}

func TestHardLimit(t *testing.T) {
	recent := metrics.NewStats()
	recent.Requests, recent.Errors = 100, 30
	hit, why := HardLimit(recent, nil, DefaultOptions) // default error_rate hard limit is 20%
	if !hit {
		t.Fatal("30% errors should trip the 20% hard limit")
	}
	t.Log(why)

	recent.Requests, recent.Errors = 5, 5 // too few to act on
	if hit, _ := HardLimit(recent, nil, DefaultOptions); hit {
		t.Fatal("hard limit fired on 5 requests")
	}
}

func TestExactTestForRareFailures(t *testing.T) {
	// 8 failures in 500 when ~2.6 are expected: the z-test says p≈0.0005,
	// the true chance is ≈0.005 (Poisson λ=2.6). The exact path must be used.
	p := FailureRateWorse(8, 500, 256, 49_500)
	if p < 0.003 || p > 0.008 {
		t.Errorf("p = %g, want ≈0.005", p)
	}
	if got := binomialUpperTail(0, 10, 0.3); got != 1 {
		t.Errorf("P(X>=0) = %g, want 1", got)
	}
	if got := binomialUpperTail(10, 10, 0.5); math.Abs(got-1.0/1024) > 1e-12 {
		t.Errorf("P(X>=10 | n=10, p=.5) = %g, want 1/1024", got)
	}
}

func TestTwoProportionZ(t *testing.T) {
	_, p := TwoProportionZ(41, 1000, 10, 1000) // 4.1% vs 1.0%
	if p > 0.0001 {
		t.Errorf("p = %g, want tiny", p)
	}
	_, p = TwoProportionZ(10, 1000, 10, 1000)
	if math.Abs(p-0.5) > 1e-9 {
		t.Errorf("equal rates: p = %g, want 0.5", p)
	}
}
