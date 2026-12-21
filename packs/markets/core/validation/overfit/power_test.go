package overfit_test

import (
	"errors"
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// dailySharpe1 is an annual Sharpe ratio of 1 in daily units (365 a year).
var dailySharpe1 = 1 / math.Sqrt(365)

// The numbers the research plan quotes, reproduced. Reference values from an
// independent computation with scipy.stats.norm.
func TestPowerReproducesThePlansNumbers(t *testing.T) {
	// A 14-day sample detects a true Sharpe of 1 about 7% of the time at the
	// one-sided 5% level.
	p, err := overfit.SharpeTestPower(dailySharpe1, 0, 14, 0, 3, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "14-day power", p, 0.07281606722240364, 1e-12)
	// It shows a loss 42% of the time.
	pos, _ := overfit.SharpeExceedProbability(dailySharpe1, 0, 14, 0, 3)
	near(t, "14-day loss", 1-pos, 0.4252054985175058, 1e-12)
	// A 106-day holdout fails it (Sharpe not above 0) 29.6% of the time.
	pos, _ = overfit.SharpeExceedProbability(dailySharpe1, 0, 106, 0, 3)
	near(t, "holdout failure", 1-pos, 0.2959851738050969, 1e-12)
	// Telling 1 from 0 with 80% power takes about six years.
	n, err := overfit.SharpeTestLength(dailySharpe1, 0, 0, 3, 0.05, 0.8)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "length for 80% power", n, 2258.679487823956, 1e-6)
	if p, _ := overfit.SharpeTestPower(dailySharpe1, 0, int(math.Ceil(n)), 0, 3, 0.05); !(p >= 0.8 && p < 0.801) {
		t.Errorf("power at the computed length = %g, want just above 0.8", p)
	}
	// Skewed, fat-tailed returns against a non-zero benchmark.
	p, _ = overfit.SharpeTestPower(0.1, 0.02, 250, -1, 6, 0.05)
	near(t, "skewed power", p, 0.35252050408473945, 1e-12)
	n, _ = overfit.SharpeTestLength(0.1, 0.02, -1, 6, 0.05, 0.9)
	near(t, "skewed length", n, 1419.7895544055816, 1e-6)
}

// The size of the test is its level: a strategy with exactly the benchmark
// Sharpe passes alpha of the time. And the critical value is where the PSR
// reaches 1 - alpha.
func TestSharpeCriticalIsThePSRBoundary(t *testing.T) {
	for _, c := range []struct {
		bench, skew, kurt, alpha float64
		t                        int
	}{{0, 0, 3, 0.05, 500}, {0.05, -0.5, 5, 0.1, 1000}, {-0.02, 0.3, 4, 0.01, 60}} {
		crit, err := overfit.SharpeCritical(c.bench, c.t, c.skew, c.kurt, c.alpha)
		if err != nil {
			t.Fatal(err)
		}
		size, _ := overfit.SharpeExceedProbability(c.bench, crit, c.t, c.skew, c.kurt)
		near(t, "size", size, c.alpha, 1e-12)
		psr, _ := overfit.ProbabilisticSharpe(crit, c.bench, c.t, c.skew, c.kurt)
		// The PSR studentises with V at the observed ratio, the critical value
		// with V at the benchmark; they agree to first order.
		if math.Abs(psr-(1-c.alpha)) > 0.01 {
			t.Errorf("PSR at the critical value = %g, want about %g", psr, 1-c.alpha)
		}
	}
}

func TestPowerGrowsWithLengthAndEdge(t *testing.T) {
	prev := 0.0
	for _, n := range []int{10, 30, 100, 300, 1000, 3000} {
		p, _ := overfit.SharpeTestPower(dailySharpe1, 0, n, 0, 3, 0.05)
		if !(p > prev) {
			t.Errorf("power %g at %d days is not above %g", p, n, prev)
		}
		prev = p
	}
	prev = 0
	for _, sr := range []float64{0, 0.5, 1, 2, 3} {
		p, _ := overfit.SharpeTestPower(sr/math.Sqrt(365), 0, 365, 0, 3, 0.05)
		if !(p > prev) {
			t.Errorf("power %g at Sharpe %g is not above %g", p, sr, prev)
		}
		prev = p
	}
}

// Bayes' rule, by hand: base 0.1, power 0.5, alpha 0.05 gives
// 0.05 / (0.05 + 0.045).
func TestProbabilityReal(t *testing.T) {
	p, err := overfit.ProbabilityReal(0.1, 0.5, 0.05)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "P(real)", p, 0.05/(0.05+0.9*0.05), 1e-15)
	if p, _ := overfit.ProbabilityReal(0.1, 0, 0.05); p != 0 {
		t.Errorf("a powerless test gave %g", p)
	}
	if p, _ := overfit.ProbabilityReal(0.1, 0.8, 0); p != 1 {
		t.Errorf("a test with no false positives gave %g", p)
	}
	// More power or a higher base rate never lowers it; more false positives
	// never raise it.
	a, _ := overfit.ProbabilityReal(0.2, 0.5, 0.05)
	b, _ := overfit.ProbabilityReal(0.2, 0.9, 0.05)
	c, _ := overfit.ProbabilityReal(0.4, 0.9, 0.05)
	d, _ := overfit.ProbabilityReal(0.4, 0.9, 0.2)
	if !(a < b && b < c && d < c) {
		t.Errorf("monotonicity: %g %g %g %g", a, b, c, d)
	}
	for _, bad := range [][3]float64{{0, 0.5, 0.05}, {1, 0.5, 0.05}, {0.1, 1.1, 0.05}, {0.1, 0.5, -0.1}, {0.1, 0, 0}, {math.NaN(), 0.5, 0.05}} {
		if _, err := overfit.ProbabilityReal(bad[0], bad[1], bad[2]); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
}

func TestPowerRejectsBadInput(t *testing.T) {
	if _, err := overfit.SharpeTestPower(0.1, 0, 2, 0, 3, 0.05); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Errorf("t = 2: %v", err)
	}
	if _, err := overfit.SharpeTestPower(0.1, 0, 100, 0, 3, 1); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Errorf("alpha = 1: %v", err)
	}
	if _, err := overfit.SharpeTestPower(0.1, 0, 100, 2, 3, 0.05); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Errorf("kurtosis below 1 + skew^2: %v", err)
	}
	if _, err := overfit.SharpeTestLength(0.01, 0.02, 0, 3, 0.05, 0.8); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Errorf("no edge over the benchmark: %v", err)
	}
	if _, err := overfit.SharpeExceedProbability(0.1, math.Inf(1), 100, 0, 3); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Errorf("infinite critical value: %v", err)
	}
}
