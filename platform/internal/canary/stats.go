package canary

import "math"

// FailureRateWorse tests "is the new group's failure rate really higher than
// the old group's, or is it just bad luck?" It returns the one-sided p-value:
// the chance of seeing a gap this big if both groups were truly the same.
// Small p means the new code is really worse.
//
// With plenty of expected failures it uses the two-proportion z-test. When
// failures are rare (e.g. 500 requests at a 0.5% baseline ≈ 2.5 expected),
// the z-test's normal approximation is badly over-confident, so it switches
// to an exact binomial tail instead.
func FailureRateWorse(failNew, nNew, failOld, nOld int64) float64 {
	if nNew == 0 || nOld == 0 {
		return 1
	}
	pooled := float64(failNew+failOld) / float64(nNew+nOld)
	expNew, expOld := pooled*float64(nNew), pooled*float64(nOld)
	if expNew >= 10 && expOld >= 10 && (float64(nNew)-expNew) >= 10 {
		_, p := TwoProportionZ(failNew, nNew, failOld, nOld)
		return p
	}
	return binomialUpperTail(failNew, nNew, pooled)
}

// TwoProportionZ returns the z score and one-sided p-value for p_new > p_old.
func TwoProportionZ(failNew, nNew, failOld, nOld int64) (z, p float64) {
	if nNew == 0 || nOld == 0 {
		return 0, 1
	}
	p1 := float64(failNew) / float64(nNew)
	p2 := float64(failOld) / float64(nOld)
	pooled := float64(failNew+failOld) / float64(nNew+nOld)
	se := math.Sqrt(pooled * (1 - pooled) * (1/float64(nNew) + 1/float64(nOld)))
	if se == 0 { // both groups all-success (or all-failure): identical, no evidence
		return 0, 1
	}
	z = (p1 - p2) / se
	return z, 1 - normalCDF(z)
}

// binomialUpperTail is P(X >= k) for X ~ Binomial(n, p), summed in log space.
func binomialUpperTail(k, n int64, p float64) float64 {
	switch {
	case k <= 0:
		return 1
	case k > n || p <= 0:
		return 0
	case p >= 1:
		return 1
	}
	lgN, _ := math.Lgamma(float64(n) + 1)
	logP, logQ := math.Log(p), math.Log1p(-p)
	logPMF := func(i int64) float64 {
		a, _ := math.Lgamma(float64(i) + 1)
		b, _ := math.Lgamma(float64(n-i) + 1)
		return lgN - a - b + float64(i)*logP + float64(n-i)*logQ
	}
	mean := float64(n) * p
	var sum float64
	for i := k; i <= n; i++ {
		term := math.Exp(logPMF(i))
		sum += term
		if float64(i) > mean && term < sum*1e-12 { // terms only shrink past the mean
			break
		}
	}
	return math.Min(sum, 1)
}

func normalCDF(z float64) float64 {
	return 0.5 * math.Erfc(-z/math.Sqrt2)
}
