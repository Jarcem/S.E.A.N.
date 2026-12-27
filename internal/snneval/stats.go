package snneval

import (
	"math"
	"math/rand"
	"sort"
)

const wilsonZ95 = 1.959963984540054

// percentile uses linear interpolation between order statistics (the same
// convention as numpy's default). sorted must be ascending and non-empty.
func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return math.NaN()
	}
	if p <= 0 {
		return sorted[0]
	}
	if p >= 1 {
		return sorted[len(sorted)-1]
	}
	pos := p * float64(len(sorted)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	if lo == hi {
		return sorted[lo]
	}
	frac := pos - float64(lo)
	return sorted[lo] + frac*(sorted[hi]-sorted[lo])
}

// percentileCI95 returns the 2.5th and 97.5th percentiles of values.
func percentileCI95(values []float64) (lower, upper float64) {
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	return percentile(sorted, 0.025), percentile(sorted, 0.975)
}

// pairedBootstrapCI resamples paired per-case values (diffs) with replacement
// and returns the percentile 95% CI of the mean. A fixed seed makes the result
// deterministic. ok is false when there are no observations or resamples.
func pairedBootstrapCI(values []float64, seed int64, resamples int) (lower, upper float64, ok bool) {
	n := len(values)
	if n == 0 || resamples <= 0 {
		return 0, 0, false
	}
	rng := rand.New(rand.NewSource(seed))
	means := make([]float64, 0, resamples)
	for b := 0; b < resamples; b++ {
		var sum float64
		for i := 0; i < n; i++ {
			sum += values[rng.Intn(n)]
		}
		means = append(means, sum/float64(n))
	}
	lower, upper = percentileCI95(means)
	return lower, upper, true
}

// mcnemarExactP computes the two-sided exact McNemar p-value from discordant
// pair counts b (on-only hits) and c (off-only hits): under the null
// hypothesis b ~ Binomial(b+c, 0.5).
func mcnemarExactP(b, c int) float64 {
	n := b + c
	if n == 0 {
		return 1
	}
	k := b
	if c < k {
		k = c
	}
	// p = 2 * sum_{i=0..k} C(n,i) * 0.5^n, evaluated in log space to avoid
	// overflow and underflow for large n.
	lgN, _ := math.Lgamma(float64(n + 1))
	logHalfN := -float64(n) * math.Ln2
	sum := 0.0
	for i := 0; i <= k; i++ {
		lgI, _ := math.Lgamma(float64(i + 1))
		lgNI, _ := math.Lgamma(float64(n - i + 1))
		logTerm := lgN - lgI - lgNI + logHalfN
		sum += math.Exp(logTerm)
	}
	p := 2 * sum
	if p > 1 {
		p = 1
	}
	if p < 0 {
		p = 0
	}
	return p
}

// wilsonCI95 returns the Wilson score 95% confidence interval for k successes
// out of n observations. ok is false when n == 0.
func wilsonCI95(k, n int) (lower, upper float64, ok bool) {
	if n <= 0 {
		return 0, 0, false
	}
	if k < 0 {
		k = 0
	}
	if k > n {
		k = n
	}
	nf := float64(n)
	z := wilsonZ95
	z2 := z * z
	p := float64(k) / nf
	denom := 1 + z2/nf
	center := (p + z2/(2*nf)) / denom
	half := z * math.Sqrt((p*(1-p)+z2/(4*nf))/nf) / denom
	lower = center - half
	upper = center + half
	if lower < 0 {
		lower = 0
	}
	if upper > 1 {
		upper = 1
	}
	if lower > upper {
		lower, upper = upper, lower
	}
	return lower, upper, true
}
