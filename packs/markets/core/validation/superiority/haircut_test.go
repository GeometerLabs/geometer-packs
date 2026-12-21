package superiority_test

import (
	"errors"
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/superiority"
)

// Reference values from an independent numpy/scipy transcription of Harvey
// and Liu's haircut program (with the two departures stated on
// HaircutSharpe), run with 20,000 simulations. The autocorrelation
// correction, the months, the single-test p-value and Bonferroni are exact;
// Holm and BHY are medians over simulations, so they agree to the Monte
// Carlo error.
func TestHaircutMatchesTheReference(t *testing.T) {
	for _, c := range []struct {
		in                      superiority.HaircutInput
		sr, p, bon, holmP, bhyP float64
		months                  int
	}{
		{superiority.HaircutInput{Sharpe: 2, Observations: 730, PeriodsPerYear: 365, Autocorrelation: 0.1, Tests: 20, Correlation: 0.4},
			1.8095689168857754, 0.01753955098256199, 0.6734565217689946, 0.29817236670355385, 0.3155136906922835, 24},
		{superiority.HaircutInput{Sharpe: 3, Observations: 694, PeriodsPerYear: 365, Autocorrelation: 0.05, Tests: 18, Correlation: 0.8},
			2.8539611539660323, 0.0008982894742708414, 1.9314324668034284, 0.016169210536875145, 0.05651313836548927, 22},
		{superiority.HaircutInput{Sharpe: 1, Observations: 7200, PeriodsPerYear: 360, Tests: 100, Correlation: 0.2},
			1, 1.1975058908264558e-05, 0.7331736399018519, 0.0011136804784686039, 0.0007764893919142702, 240},
	} {
		c.in.Simulations, c.in.Seed = 20000, 5
		h, err := superiority.HaircutSharpe(c.in)
		if err != nil {
			t.Fatal(err)
		}
		near(t, "corrected Sharpe", h.Sharpe, c.sr, 1e-12)
		near(t, "p-value", h.PValue, c.p, 1e-12*math.Max(1, c.p))
		near(t, "Bonferroni Sharpe", h.Bonferroni.Sharpe, c.bon, 1e-8)
		if h.Months != c.months {
			t.Errorf("months %d, want %d", h.Months, c.months)
		}
		near(t, "Holm p", h.Holm.PValue, c.holmP, 0.04*c.holmP)
		near(t, "BHY p", h.BHY.PValue, c.bhyP, 0.04*c.bhyP)
		near(t, "BHY haircut", h.BHY.Haircut, (h.Sharpe-h.BHY.Sharpe)/h.Sharpe, 1e-15)
	}
}

// One test needs no adjustment; a Sharpe ratio at or below zero is no
// discovery; more tests never shrink the haircut.
func TestHaircutShape(t *testing.T) {
	base := superiority.HaircutInput{Sharpe: 1.5, Observations: 1277, PeriodsPerYear: 365, Tests: 1, Correlation: 0.5, Simulations: 500, Seed: 1}
	h, err := superiority.HaircutSharpe(base)
	if err != nil {
		t.Fatal(err)
	}
	if h.Bonferroni.PValue != h.PValue || h.BHY.PValue != h.PValue || math.Abs(h.BHY.Sharpe-1.5) > 1e-9 {
		t.Errorf("one test: %+v", h)
	}
	neg := base
	neg.Sharpe = -0.3
	h, _ = superiority.HaircutSharpe(neg)
	if h.PValue != 1 || h.BHY.PValue != 1 || h.BHY.Sharpe != -0.3 {
		t.Errorf("negative Sharpe: %+v", h)
	}
	prev := math.Inf(1)
	for _, n := range []int{1, 2, 10, 50, 200} {
		in := base
		in.Tests = n
		h, _ := superiority.HaircutSharpe(in)
		if h.Bonferroni.Sharpe > prev+1e-12 {
			t.Errorf("%d tests: Bonferroni Sharpe %g above %g", n, h.Bonferroni.Sharpe, prev)
		}
		prev = h.Bonferroni.Sharpe
		if h.BHY.PValue < h.PValue {
			t.Errorf("%d tests: BHY p %g below the single-test p %g", n, h.BHY.PValue, h.PValue)
		}
	}
	curve, err := superiority.HaircutCurve(superiority.HaircutInput{Sharpe: 2, Observations: 1000, PeriodsPerYear: 365, Tests: 30, Simulations: 500, Seed: 3},
		[]float64{0.2, 0.4, 0.6, 0.8})
	if err != nil || len(curve) != 4 || curve[0].Correlation != 0.2 || curve[3].Correlation != 0.8 {
		t.Fatalf("curve %+v %v", curve, err)
	}
	for _, bad := range []superiority.HaircutInput{
		{Sharpe: math.NaN(), Observations: 100, PeriodsPerYear: 365, Tests: 1, Simulations: 1},
		{Sharpe: 1, Observations: 30, PeriodsPerYear: 365, Tests: 1, Simulations: 1},
		{Sharpe: 1, Observations: 100, PeriodsPerYear: 365, Tests: 0, Simulations: 1},
		{Sharpe: 1, Observations: 100, PeriodsPerYear: 365, Tests: 1, Correlation: 0.9, Simulations: 1},
		{Sharpe: 1, Observations: 100, PeriodsPerYear: 365, Tests: 1, Autocorrelation: 1, Simulations: 1},
		{Sharpe: 1, Observations: 100, PeriodsPerYear: 365, Tests: 1},
	} {
		if _, err := superiority.HaircutSharpe(bad); !errors.Is(err, superiority.ErrInvalidInput) {
			t.Errorf("%+v: err = %v", bad, err)
		}
	}
}

// A t-statistic so large that the p-value underflows to zero leaves the
// Sharpe ratio unhaircut and every number finite (the report encoder refuses
// NaN and infinity).
func TestHaircutOfOverwhelmingEvidenceIsFinite(t *testing.T) {
	h, err := superiority.HaircutSharpe(superiority.HaircutInput{Sharpe: 40, Observations: 3650, PeriodsPerYear: 365, Tests: 5, Correlation: 0.5, Simulations: 200, Seed: 1})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []superiority.Adjusted{h.Bonferroni, h.Holm, h.BHY} {
		if math.IsNaN(a.Sharpe) || math.IsInf(a.Sharpe, 0) || math.IsNaN(a.Haircut) || a.Sharpe > h.Sharpe {
			t.Errorf("%+v (Sharpe %g, p %g)", a, h.Sharpe, h.PValue)
		}
	}
}
