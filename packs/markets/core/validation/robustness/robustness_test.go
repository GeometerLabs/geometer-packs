package robustness_test

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/robustness"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %.12g, want %.12g", name, got, want)
	}
}

func TestByLabelHandComputed(t *testing.T) {
	// Regime P&L: bull 30+20 = 50, bear -10, range 40+20 = 60. Total 100.
	pnl := []float64{30, -10, 40, 20, 20}
	lab := []string{"bull", "bear", "range", "bull", "range"}
	c, err := robustness.ByLabel(pnl, lab)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "total", c.Total, 100, 1e-12)
	want := []robustness.Bucket{
		{Label: "bear", PnL: -10, Share: -0.1, Count: 1},
		{Label: "bull", PnL: 50, Share: 0.5, Count: 2},
		{Label: "range", PnL: 60, Share: 0.6, Count: 2},
	}
	if len(c.Buckets) != 3 {
		t.Fatalf("%+v", c)
	}
	for i, w := range want {
		g := c.Buckets[i]
		if g.Label != w.Label || g.Count != w.Count {
			t.Fatalf("bucket %d = %+v", i, g)
		}
		near(t, w.Label+" pnl", g.PnL, w.PnL, 1e-12)
		near(t, w.Label+" share", g.Share, w.Share, 1e-12)
	}
	if c.Largest.Label != "range" {
		t.Fatalf("largest = %+v", c.Largest)
	}
	near(t, "largest share", c.Largest.Share, 0.6, 1e-12)
}

func TestSharesCanExceedOneWhenOtherBucketsLose(t *testing.T) {
	c, err := robustness.ByLabel([]float64{150, -50}, []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "a", c.Largest.Share, 1.5, 1e-12)
	if c.Largest.Label != "a" {
		t.Fatal(c.Largest)
	}
}

func TestByMonthUsesUTCCalendarMonths(t *testing.T) {
	east := time.FixedZone("UTC+9", 9*3600)
	times := []time.Time{
		time.Date(2024, 1, 31, 23, 0, 0, 0, time.UTC), // January
		time.Date(2024, 2, 1, 3, 0, 0, 0, east),       // 2024-01-31 18:00 UTC: January
		time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),   // February
		time.Date(2024, 12, 31, 23, 59, 59, 0, time.UTC),
		time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	pnl := []float64{10, 5, 20, 30, 35}
	c, err := robustness.ByMonth(times, pnl)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]float64{}
	for _, b := range c.Buckets {
		got[b.Label] = b.PnL
	}
	want := map[string]float64{"2024-01": 15, "2024-02": 20, "2024-12": 30, "2025-01": 35}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v", got)
	}
	if c.Largest.Label != "2025-01" {
		t.Fatalf("%+v", c.Largest)
	}
	near(t, "largest", c.Largest.Share, 0.35, 1e-12)
	if robustness.MonthLabel(times[1]) != "2024-01" {
		t.Fatal("non-UTC time not converted")
	}
}

func TestConcentrationPropertiesUnderPermutationAndScale(t *testing.T) {
	r := prng.New(4)
	n := 300
	pnl := make([]float64, n)
	lab := make([]string, n)
	for i := range pnl {
		pnl[i] = 0.4 + r.NormFloat64()
		lab[i] = string(rune('a' + r.IntN(7)))
	}
	base, err := robustness.ByLabel(pnl, lab)
	if err != nil {
		t.Fatal(err)
	}
	var sum float64
	for _, b := range base.Buckets {
		sum += b.Share
		if b.Share > base.Largest.Share {
			t.Fatalf("largest %+v is not the maximum share (%+v)", base.Largest, b)
		}
	}
	near(t, "shares sum to 1", sum, 1, 1e-12)
	// Shuffling the observations changes nothing, bit for bit.
	perm := r.IntN(n-1) + 1
	pnl2 := append(append([]float64(nil), pnl[perm:]...), pnl[:perm]...)
	lab2 := append(append([]string(nil), lab[perm:]...), lab[:perm]...)
	shuf, _ := robustness.ByLabel(pnl2, lab2)
	for i := range base.Buckets {
		near(t, "share", shuf.Buckets[i].Share, base.Buckets[i].Share, 1e-12)
	}
	if shuf.Largest.Label != base.Largest.Label {
		t.Fatal("largest changed")
	}
	// Shares are scale-free.
	scaled := make([]float64, n)
	for i := range pnl {
		scaled[i] = pnl[i] * 1000
	}
	sc, _ := robustness.ByLabel(scaled, lab)
	near(t, "largest share scale-free", sc.Largest.Share, base.Largest.Share, 1e-12)
}

func TestConcentrationErrors(t *testing.T) {
	cases := map[string]struct {
		pnl []float64
		lab []string
	}{
		"empty":       {nil, nil},
		"mismatch":    {[]float64{1, 2}, []string{"a"}},
		"empty label": {[]float64{1, 2}, []string{"a", ""}},
		"nan":         {[]float64{1, math.NaN()}, []string{"a", "b"}},
		"inf":         {[]float64{1, math.Inf(1)}, []string{"a", "b"}},
		"no data":     {[]float64{}, []string{}},
	}
	for name, c := range cases {
		if _, err := robustness.ByLabel(c.pnl, c.lab); !errors.Is(err, robustness.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, total := range [][]float64{{1, -1}, {-5, 2}, {0, 0}} {
		_, err := robustness.ByLabel(total, []string{"a", "b"})
		if !errors.Is(err, robustness.ErrNonPositiveTotal) {
			t.Errorf("total %v: %v", total, err)
		}
	}
	if _, err := robustness.ByMonth([]time.Time{{}}, []float64{1}); !errors.Is(err, robustness.ErrInvalidInput) {
		t.Errorf("zero time: %v", err)
	}
	if _, err := robustness.ByMonth([]time.Time{time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}, nil); !errors.Is(err, robustness.ErrInvalidInput) {
		t.Errorf("length mismatch: %v", err)
	}
}

func TestSharpeRetentionHandComputed(t *testing.T) {
	// Baseline 1.0; perturbed 0.9, 0.75, 1.2, 0.6: worst is 0.6 (label "p=-20%").
	perturbed := map[string]float64{"p=+10%": 0.9, "p=-10%": 0.75, "p=+20%": 1.2, "p=-20%": 0.6}
	r, err := robustness.SharpeRetention(1.0, perturbed)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "min", r.Min.Ratio, 0.6, 1e-15)
	if r.Min.Label != "p=-20%" {
		t.Fatalf("%+v", r.Min)
	}
	near(t, "mean", r.Mean, (0.9+0.75+1.2+0.6)/4, 1e-15)
	labels := []string{}
	for _, x := range r.Ratios {
		labels = append(labels, x.Label)
	}
	if !reflect.DeepEqual(labels, []string{"p=+10%", "p=+20%", "p=-10%", "p=-20%"}) {
		t.Fatalf("not label ordered: %v", labels)
	}
	// Scale: a baseline of 2.0 halves the ratios.
	r2, _ := robustness.SharpeRetention(2.0, perturbed)
	near(t, "min at base 2", r2.Min.Ratio, 0.3, 1e-15)
	// A perturbation that flips the sign gives a negative retention.
	r3, _ := robustness.SharpeRetention(1.0, map[string]float64{"flip": -0.5, "ok": 1.0})
	near(t, "negative", r3.Min.Ratio, -0.5, 1e-15)
	// Deterministic regardless of map iteration order.
	for i := 0; i < 20; i++ {
		again, _ := robustness.SharpeRetention(1.0, perturbed)
		if !reflect.DeepEqual(again, r) {
			t.Fatal("not deterministic")
		}
	}
	// Ties on the minimum resolve to the smaller label.
	tie, _ := robustness.SharpeRetention(1.0, map[string]float64{"b": 0.5, "a": 0.5, "c": 0.9})
	if tie.Min.Label != "a" {
		t.Fatalf("%+v", tie.Min)
	}
}

func TestSharpeRetentionErrors(t *testing.T) {
	ok := map[string]float64{"x": 0.5}
	for _, base := range []float64{0, -1} {
		if _, err := robustness.SharpeRetention(base, ok); !errors.Is(err, robustness.ErrNonPositiveBase) {
			t.Errorf("base %v: %v", base, err)
		}
	}
	for name, c := range map[string]struct {
		base float64
		m    map[string]float64
	}{
		"nan base":  {math.NaN(), ok},
		"empty":     {1, nil},
		"nan run":   {1, map[string]float64{"x": math.NaN()}},
		"inf run":   {1, map[string]float64{"x": math.Inf(-1)}},
		"empty key": {1, map[string]float64{"": 1}},
	} {
		if _, err := robustness.SharpeRetention(c.base, c.m); !errors.Is(err, robustness.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestPerturb(t *testing.T) {
	lo, hi, err := robustness.Perturb(50, 0.2)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "lo", lo, 40, 1e-12)
	near(t, "hi", hi, 60, 1e-12)
	lo, hi, _ = robustness.Perturb(-10, 0.2)
	near(t, "negative lo", lo, -8, 1e-12)
	near(t, "negative hi", hi, -12, 1e-12)
	for _, f := range []float64{0, 1, -0.1, 1.5, math.NaN()} {
		if _, _, err := robustness.Perturb(1, f); !errors.Is(err, robustness.ErrInvalidInput) {
			t.Errorf("fraction %v: %v", f, err)
		}
	}
}

func TestCostMultiplierCheck(t *testing.T) {
	base := robustness.CostRun{Multiplier: 1, NetPnL: 1000, Sharpe: 1.5}
	c, err := robustness.CostMultiplierCheck(base, robustness.CostRun{Multiplier: 2, NetPnL: 400, Sharpe: 0.6})
	if err != nil {
		t.Fatal(err)
	}
	if !c.Profitable || c.Factor != 2 {
		t.Fatalf("%+v", c)
	}
	near(t, "retention", c.SharpeRetention, 0.4, 1e-15)
	// Doubling costs turns the strategy unprofitable.
	c, _ = robustness.CostMultiplierCheck(base, robustness.CostRun{Multiplier: 2, NetPnL: -50, Sharpe: -0.1})
	if c.Profitable {
		t.Fatalf("%+v", c)
	}
	// Exactly zero P&L is not profitable.
	c, _ = robustness.CostMultiplierCheck(base, robustness.CostRun{Multiplier: 2, NetPnL: 0, Sharpe: 0})
	if c.Profitable {
		t.Fatalf("%+v", c)
	}
	// A base case at 0.5x and a stress at 1.5x is a 3x factor.
	c, _ = robustness.CostMultiplierCheck(robustness.CostRun{Multiplier: 0.5, NetPnL: 10, Sharpe: 1}, robustness.CostRun{Multiplier: 1.5, NetPnL: 5, Sharpe: 0.5})
	near(t, "factor", c.Factor, 3, 1e-15)
	// Non-positive base Sharpe leaves retention at zero.
	c, _ = robustness.CostMultiplierCheck(robustness.CostRun{Multiplier: 1, NetPnL: -5, Sharpe: -1}, robustness.CostRun{Multiplier: 2, NetPnL: -9, Sharpe: -2})
	if c.SharpeRetention != 0 {
		t.Fatalf("%+v", c)
	}
	for name, s := range map[string]robustness.CostRun{
		"same multiplier": {Multiplier: 1, NetPnL: 1},
		"lower":           {Multiplier: 0.5},
		"zero":            {Multiplier: 0},
		"nan pnl":         {Multiplier: 2, NetPnL: math.NaN()},
		"inf sharpe":      {Multiplier: 2, Sharpe: math.Inf(1)},
	} {
		if _, err := robustness.CostMultiplierCheck(base, s); !errors.Is(err, robustness.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := robustness.CostMultiplierCheck(robustness.CostRun{Multiplier: 0}, robustness.CostRun{Multiplier: 2}); !errors.Is(err, robustness.ErrInvalidInput) {
		t.Errorf("zero base multiplier: %v", err)
	}
}
