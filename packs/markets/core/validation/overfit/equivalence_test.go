package overfit_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// scaledVariantsMatrix is a daily return matrix with a real edge in column 0
// (the baseline), two columns that are the baseline scaled by 0.8 and 1.2 with
// a relative wobble of 1e-4 a day (what a moved volatility target gives once
// positions are rounded and equity compounds differently), and `worse`
// columns that follow the baseline with extra noise and a smaller drift.
func scaledVariantsMatrix(seed uint64, t, worse int) [][]float64 {
	g := prng.New(seed)
	m := make([][]float64, t)
	for i := range m {
		b := 0.002 + 0.01*g.NormFloat64()
		row := []float64{b, 0.8 * b * (1 + 1e-4*g.NormFloat64()), 1.2 * b * (1 + 1e-4*g.NormFloat64())}
		for k := 0; k < worse; k++ {
			row = append(row, b-0.0015+0.004*g.NormFloat64())
		}
		m[i] = row
	}
	return m
}

func keepColumns(m [][]float64, keep []int) [][]float64 {
	out := make([][]float64, len(m))
	for i, row := range m {
		for _, j := range keep {
			out[i] = append(out[i], row[j])
		}
	}
	return out
}

// The coin flip of the build status, reproduced: a strategy whose
// volatility-target variants duplicate it gets a high PBO from the duplicates
// alone. Which copy ranks first is rounding noise, and because the two halves
// of a split share the full sample, the copy that is luckiest in sample tends
// to be the unluckiest out of sample, so the in-sample winner lands at or
// below the median of its copies. With the copies alone PBO is above one
// half; with two genuinely different (worse) variants it is still a quarter
// to two thirds, against a limit of 0.25. Collapsing the copies leaves the
// different variants, and the PBO of a real edge is near zero. (With many
// worse variants the copies hold the top ranks and do no harm; the artefact
// matters for specs with few parameters besides the volatility target.)
func TestCollapsingScaledCopiesRemovesTheCoinFlip(t *testing.T) {
	for _, c := range []struct {
		worse int
		min   float64
	}{{0, 0.5}, {2, 0.24}} {
		worse := c.worse
		for _, seed := range []uint64{11, 12, 13} {
			m := scaledVariantsMatrix(seed, 1000, worse)
			before, err := overfit.PBO(m, 16, overfit.MetricSharpe)
			if err != nil {
				t.Fatal(err)
			}
			if before.PBO < c.min {
				t.Errorf("%d worse variants, seed %d: PBO before collapsing = %.3f, want at least %g", worse, seed, before.PBO, c.min)
			}
			keep, of, err := overfit.EquivalentColumns(m, 1e-3)
			if err != nil {
				t.Fatal(err)
			}
			wantKeep := []int{0}
			for k := 0; k < worse; k++ {
				wantKeep = append(wantKeep, 3+k)
			}
			if !reflect.DeepEqual(keep, wantKeep) || of[1] != 0 || of[2] != 0 {
				t.Fatalf("keep = %v, of = %v", keep, of)
			}
			if len(keep) < 2 {
				// Nothing is left to rank: PBO is not defined, which is the
				// honest answer for a strategy with no real alternatives.
				t.Logf("seed %d: PBO %.3f with the copies alone; nothing left after collapsing", seed, before.PBO)
				continue
			}
			after, err := overfit.PBO(keepColumns(m, keep), 16, overfit.MetricSharpe)
			if err != nil {
				t.Fatal(err)
			}
			if after.PBO > 0.02 {
				t.Errorf("%d worse variants, seed %d: PBO after collapsing = %.3f, want about 0", worse, seed, after.PBO)
			}
			t.Logf("%d worse variants, seed %d: PBO %.3f before collapsing the copies, %.3f after", worse, seed, before.PBO, after.PBO)
		}
	}
}

func TestEquivalentColumnsRules(t *testing.T) {
	rows := [][]float64{
		{0.01, 0.02, -0.01, 0, 0, 0.011},
		{-0.02, -0.04, 0.02, 0, 0, -0.019},
		{0.03, 0.06, -0.03, 0, 0, 0.031},
		{0.005, 0.01, -0.005, 0, 0, 0.004},
	}
	// Column 1 is twice column 0; column 2 is minus column 0 (a short, not a
	// copy); 3 and 4 are flat; 5 is close to column 0 but not within 1e-6.
	keep, of, err := overfit.EquivalentColumns(rows, 1e-6)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(keep, []int{0, 2, 3, 5}) || !reflect.DeepEqual(of, []int{0, 0, 2, 3, 3, 5}) {
		t.Errorf("keep %v of %v", keep, of)
	}
	// A looser tolerance folds column 5 in as well.
	keep, _, _ = overfit.EquivalentColumns(rows, 1e-2)
	if !reflect.DeepEqual(keep, []int{0, 2, 3}) {
		t.Errorf("loose keep %v", keep)
	}
	// Zero tolerance still folds exact multiples.
	keep, _, _ = overfit.EquivalentColumns(rows, 0)
	if len(keep) != 4 {
		t.Errorf("zero tolerance keep %v", keep)
	}
	for _, bad := range []struct {
		m   [][]float64
		tol float64
	}{{nil, 0}, {rows, -1}, {rows, 1}, {[][]float64{{1, 2}, {1}}, 0}, {[][]float64{{1, math.NaN()}}, 0}} {
		if _, _, err := overfit.EquivalentColumns(bad.m, bad.tol); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Errorf("%v %g: err = %v", bad.m, bad.tol, err)
		}
	}
}
