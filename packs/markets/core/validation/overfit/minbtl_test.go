package overfit_test

import (
	"errors"
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// Bailey, Borwein, Lopez de Prado and Zhu (2014): five years of data support
// about 45 independent trials at a Sharpe ratio of 1. The values are from an
// independent computation with scipy.stats.norm.
func TestMinBacktestLengthFiveYearsSupport45Trials(t *testing.T) {
	l, err := overfit.MinBacktestLength(45, 1)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "MinBTL(45, 1)", l, 4.998087004443404, 1e-9)
	l46, _ := overfit.MinBacktestLength(46, 1)
	near(t, "MinBTL(46, 1)", l46, 5.036302717997626, 1e-9)
	n, err := overfit.MaxTrialsForBacktest(5, 1)
	if err != nil || n != 45 {
		t.Fatalf("five years at Sharpe 1 support %d trials (%v), want 45", n, err)
	}
	for _, c := range []struct {
		years, sharpe float64
		want          int
	}{
		{5, 1.5, 1422}, {3.5, 1, 18}, {3.5, 1.5, 226}, {2, 1, 7}, {2, 1.5, 33},
	} {
		if n, _ := overfit.MaxTrialsForBacktest(c.years, c.sharpe); n != c.want {
			t.Errorf("%g years at Sharpe %g support %d trials, want %d", c.years, c.sharpe, n, c.want)
		}
	}
}

// One trial needs no history; MinBTL grows with N and falls with the target;
// MaxTrials is its inverse.
func TestMinBacktestLengthShape(t *testing.T) {
	if l, _ := overfit.MinBacktestLength(1, 1); l != 0 {
		t.Errorf("one trial needs %g years", l)
	}
	if n, _ := overfit.MaxTrialsForBacktest(0, 1); n != 1 {
		t.Errorf("no history supports %d trials, want 1", n)
	}
	prev := 0.0
	for _, n := range []int{2, 5, 10, 100, 1000, 100000} {
		l, _ := overfit.MinBacktestLength(n, 1)
		if !(l > prev) {
			t.Errorf("MinBTL(%d) = %g is not above %g", n, l, prev)
		}
		prev = l
		m, _ := overfit.MaxTrialsForBacktest(l, 1)
		if m < n {
			t.Errorf("MaxTrials(MinBTL(%d)) = %d", n, m)
		}
		if l2, _ := overfit.MinBacktestLength(n, 2); math.Abs(l2-l/4) > 1e-12 {
			t.Errorf("doubling the target should quarter MinBTL: %g and %g", l2, l)
		}
	}
	if n, _ := overfit.MaxTrialsForBacktest(1e6, 1); n != 1<<40 {
		t.Errorf("a million years support %d trials, want the cap", n)
	}
	for _, bad := range [][2]float64{{5, 0}, {5, -1}, {-1, 1}, {math.NaN(), 1}, {5, math.Inf(1)}} {
		if _, err := overfit.MaxTrialsForBacktest(bad[0], bad[1]); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Errorf("%v: err = %v", bad, err)
		}
	}
	if _, err := overfit.MinBacktestLength(0, 1); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Errorf("zero trials: %v", err)
	}
}
