package holdout

import (
	"math"
	"testing"
)

func TestLaplaceIsDeterministicPerSeed(t *testing.T) {
	for seed := uint64(0); seed < 50; seed++ {
		if Laplace(seed, 0.5) != Laplace(seed, 0.5) {
			t.Fatalf("seed %d gives two values", seed)
		}
	}
	if Laplace(1, 0.5) == Laplace(2, 0.5) {
		t.Error("two seeds give the same value")
	}
	// The scale multiplies a fixed standard draw.
	if !near(Laplace(9, 2), 4*Laplace(9, 0.5), 1e-12) {
		t.Error("the draw does not scale")
	}
	for _, s := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if Laplace(3, s) != 0 {
			t.Errorf("scale %g is not 'no noise'", s)
		}
	}
}

// Over many seeds the draws have the Laplace distribution: mean 0, mean
// absolute value b, and P(|X| > b) = 1/e.
func TestLaplaceHasTheLaplaceDistribution(t *testing.T) {
	const n, b = 40000, 0.5
	var sum, abs float64
	beyond := 0
	for seed := uint64(1); seed <= n; seed++ {
		x := Laplace(seed*0x9e3779b97f4a7c15, b)
		sum += x
		abs += math.Abs(x)
		if math.Abs(x) > b {
			beyond++
		}
	}
	// The standard deviation of a Laplace(b) draw is b*sqrt(2).
	if m := sum / n; math.Abs(m) > 4*b*math.Sqrt2/math.Sqrt(n) {
		t.Errorf("mean %g", m)
	}
	if m := abs / n; math.Abs(m-b) > 4*b/math.Sqrt(n) {
		t.Errorf("mean absolute value %g, want %g", m, b)
	}
	p := float64(beyond) / n
	if want := math.Exp(-1); math.Abs(p-want) > 4*math.Sqrt(want*(1-want)/n) {
		t.Errorf("P(|X| > b) = %.4f, want %.4f", p, want)
	}
}
