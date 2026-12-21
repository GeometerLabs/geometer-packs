package cvpaths_test

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/cvpaths"
	"github.com/GeometerLabs/markets/core/validation/folds"
)

func days(n int) []folds.Observation {
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	out := make([]folds.Observation, n)
	for i := range out {
		out[i] = folds.Observation{At: t0.Add(time.Duration(i) * 24 * time.Hour)}
	}
	return out
}

func mean(x []float64) float64 {
	var s float64
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

// Two candidates whose edges reverse: A earns 2, 1, -1, -2 a day on average in
// the four groups, B the opposite (each day +-0.5 around it). Choosing on the
// training groups picks whichever did well there, which then does badly on
// the held-out groups. By hand, with the six splits of N=4, k=2 in order
// {0,1} {0,2} {0,3} {1,2} {1,3} {2,3}: the training means pick B, B, then a
// tie (A, the lower column), A, A, A; and the three paths average -1, -1 and
// 0 a day, though the better candidate earns 0 over the whole sample.
func TestSelectionThatDoesNotPersistGivesNegativePaths(t *testing.T) {
	const per = 10
	groupMean := []float64{2, 1, -1, -2}
	rows := make([][]float64, 4*per)
	for i := range rows {
		a := groupMean[i/per] + []float64{0.5, -0.5}[i%2]
		b := -groupMean[i/per] + []float64{0.5, -0.5}[i%2]
		rows[i] = []float64{a, b}
	}
	r, err := cvpaths.Build(rows, days(len(rows)), folds.CPCVConfig{Groups: 4, TestGroups: 2})
	if err != nil {
		t.Fatal(err)
	}
	if r.Splits != 6 || r.Paths != 3 || !reflect.DeepEqual(r.Choices, []int{1, 1, 0, 0, 0, 0}) {
		t.Fatalf("splits %d paths %d choices %v", r.Splits, r.Paths, r.Choices)
	}
	for p, want := range []float64{-1, -1, 0} {
		if got := mean(r.Returns[p]); math.Abs(got-want) > 1e-12 || len(r.Returns[p]) != 4*per {
			t.Errorf("path %d: mean %g over %d days, want %g over %d", p, got, len(r.Returns[p]), want, 4*per)
		}
	}
	if !(r.Quantile(0) < 0 && r.Quantile(1) == 0) || r.Chosen(0) != 4 {
		t.Errorf("sorted %v, chosen %d", r.Sorted, r.Chosen(0))
	}
}

// A candidate that is best everywhere is chosen on every split, and every
// path is its own return series: the paths agree with its Sharpe ratio. With
// one candidate the same holds trivially.
func TestARobustChoiceGivesItsOwnSharpeOnEveryPath(t *testing.T) {
	n := 120
	rows := make([][]float64, n)
	single := make([][]float64, n)
	var base []float64
	for i := range rows {
		v := 0.01 + 0.02*math.Sin(float64(i)*1.3)
		rows[i] = []float64{v, 0.005 * math.Cos(float64(i)*0.7)}
		single[i] = []float64{v}
		base = append(base, v)
	}
	m := mean(base)
	var ss float64
	for _, v := range base {
		ss += (v - m) * (v - m)
	}
	want := m / math.Sqrt(ss/float64(n-1))
	for name, x := range map[string][][]float64{"two candidates": rows, "one candidate": single} {
		r, err := cvpaths.Build(x, days(n), folds.CPCVConfig{Groups: 6, TestGroups: 2, Embargo: 48 * time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		if r.Paths != 5 || r.Chosen(0) != r.Splits {
			t.Errorf("%s: %d paths, column 0 chosen %d of %d", name, r.Paths, r.Chosen(0), r.Splits)
		}
		for p, s := range r.PathSharpes {
			if math.Abs(s-want) > 1e-12 {
				t.Errorf("%s: path %d Sharpe %g, want %g", name, p, s, want)
			}
		}
	}
}

func TestBuildRejectsBadInput(t *testing.T) {
	rows := [][]float64{{1}, {2}, {3}, {4}}
	cfg := folds.CPCVConfig{Groups: 2, TestGroups: 1}
	for name, c := range map[string]struct {
		rows [][]float64
		obs  []folds.Observation
		cfg  folds.CPCVConfig
	}{
		"length":  {rows, days(3), cfg},
		"empty":   {nil, nil, cfg},
		"ragged":  {[][]float64{{1}, {2, 3}, {3}, {4}}, days(4), cfg},
		"nan":     {[][]float64{{1}, {math.NaN()}, {3}, {4}}, days(4), cfg},
		"no cols": {[][]float64{{}, {}, {}, {}}, days(4), cfg},
	} {
		if _, err := cvpaths.Build(c.rows, c.obs, c.cfg); !errors.Is(err, cvpaths.ErrInvalidInput) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, err := cvpaths.Build(rows, days(4), folds.CPCVConfig{Groups: 5, TestGroups: 2}); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("too few observations for the groups: %v", err)
	}
}
