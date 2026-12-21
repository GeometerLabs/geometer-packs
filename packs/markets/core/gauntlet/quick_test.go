package gauntlet_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/gauntlet"
)

func syntheticReturns(n int, mean, amp float64, phase float64) []float64 {
	out := make([]float64, n)
	for i := 0; i < n; i++ {
		// Deterministic multi-frequency oscillation so variance, skew, and
		// regime swings are non-degenerate without using math/rand.
		wave := math.Sin(float64(i)*0.19+phase)*0.6 + math.Cos(float64(i)*0.43+phase*1.7)*0.4
		out[i] = mean + amp*wave
	}
	return out
}

func TestRunQuickGauntletPassWithVariants(t *testing.T) {
	const n = 260
	base := syntheticReturns(n, 0.0022, 0.0045, 0.0)
	bench := syntheticReturns(n, 0.0003, 0.0120, 0.7)
	p1 := syntheticReturns(n, 0.0020, 0.0046, 0.25)
	p2 := syntheticReturns(n, 0.0019, 0.0047, 0.55)

	in := gauntlet.QuickInput{
		Strategy: gauntlet.StrategyMeta{
			ID:         "idx-mom-01",
			Name:       "Index Trend Filter",
			Kind:       "trend",
			ParamCount: 3,
			Symbols:    []string{"NSE:NIFTYBEES"},
			Complexity: gauntlet.Complexity{
				Parameters:       3,
				Features:         2,
				Depth:            2,
				DegreesOfFreedom: 7,
			},
			HoldoutKey: "holdout-2025",
		},
		Returns:          base,
		BenchmarkReturns: bench,
		PerturbedReturns: map[string][]float64{
			"lookback_minus": p1,
			"lookback_plus":  p2,
		},
		PeriodsPerYear: 252,
		TrialCount:     4,
		CostStressBps:  5.0,
		CostMultiplier: 2.0,
		MaxDegrees:     10,
	}

	rep1, err := gauntlet.RunQuickGauntlet(in)
	if err != nil {
		t.Fatalf("RunQuickGauntlet: %v", err)
	}
	if rep1.Schema != gauntlet.QuickReportSchema {
		t.Errorf("schema = %q, want %q", rep1.Schema, gauntlet.QuickReportSchema)
	}
	if rep1.Verdict != gauntlet.VerdictPass {
		t.Errorf("verdict = %q (%s), checks = %+v", rep1.Verdict, rep1.Summary, rep1.Checks)
	}
	if !rep1.G0.Passed {
		t.Errorf("G0 failed: %+v", rep1.G0.Reasons)
	}
	if rep1.WalkForward == nil || len(rep1.WalkForward.Folds) < 2 {
		t.Errorf("walk-forward missing or too few folds: %+v", rep1.WalkForward)
	}
	if rep1.CPCV == nil || rep1.CPCV.Paths == 0 {
		t.Errorf("CPCV missing: %+v", rep1.CPCV)
	}
	if rep1.Deflation == nil || rep1.Deflation.DSR < 0.9 {
		t.Errorf("deflation unexpected: %+v", rep1.Deflation)
	}
	if rep1.Overfitting == nil || rep1.Overfitting.PBO > 0.5 {
		t.Errorf("overfitting unexpected: %+v", rep1.Overfitting)
	}
	if rep1.Bootstrap == nil || rep1.Bootstrap.Value <= 0 {
		t.Errorf("bootstrap unexpected: %+v", rep1.Bootstrap)
	}
	if !rep1.CostStress.Survives || rep1.CostStress.StressedNetPnL <= 0 {
		t.Errorf("cost stress unexpected: %+v", rep1.CostStress)
	}
	if rep1.Regimes == nil || rep1.RegimeConcentration == nil || rep1.MonthConcentration == nil {
		t.Errorf("regimes/concentration missing: regimes=%v rc=%v mc=%v", rep1.Regimes, rep1.RegimeConcentration, rep1.MonthConcentration)
	}

	// Determinism and canonical JSON encoding check.
	rep2, err := gauntlet.RunQuickGauntlet(in)
	if err != nil {
		t.Fatalf("second RunQuickGauntlet: %v", err)
	}
	b1, err := gauntlet.Encode(rep1)
	if err != nil {
		t.Fatalf("Encode rep1: %v", err)
	}
	b2, err := gauntlet.Encode(rep2)
	if err != nil {
		t.Fatalf("Encode rep2: %v", err)
	}
	if string(b1) != string(b2) {
		t.Errorf("QuickReport is not deterministic across runs")
	}
}

func TestRunQuickGauntletNegativeEdgeFails(t *testing.T) {
	in := gauntlet.QuickInput{
		Strategy: gauntlet.StrategyMeta{ID: "neg-strat", Name: "Losing Baseline"},
		Returns:  syntheticReturns(180, -0.0015, 0.008, 0.3),
	}
	rep, err := gauntlet.RunQuickGauntlet(in)
	if err != nil {
		t.Fatalf("RunQuickGauntlet: %v", err)
	}
	if rep.Verdict != gauntlet.VerdictFail {
		t.Errorf("verdict = %q, want %q", rep.Verdict, gauntlet.VerdictFail)
	}
	if rep.CostStress.Survives {
		t.Errorf("expected cost stress failure on negative strategy")
	}
}

func TestRunQuickGauntletTradeInputs(t *testing.T) {
	pnls := make([]float64, 80)
	trades := make([]gauntlet.Trade, 80)
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range pnls {
		v := 250.0 + 180.0*math.Sin(float64(i)*0.7)
		pnls[i] = v
		trades[i] = gauntlet.Trade{
			OpenedAt: start.Add(time.Duration(i) * 24 * time.Hour),
			ClosedAt: start.Add(time.Duration(i)*24*time.Hour + 4*time.Hour),
			PnL:      decimal.FromInt(int64(math.Round(v))),
			Fills:    2,
		}
	}

	repPnL, err := gauntlet.RunQuickGauntlet(gauntlet.QuickInput{
		TradePnLs:     pnls,
		CostStressBps: 2.0,
	})
	if err != nil {
		t.Fatalf("RunQuickGauntlet(TradePnLs): %v", err)
	}
	if repPnL.Observations != 80 || repPnL.Verdict == gauntlet.VerdictFail {
		t.Errorf("unexpected TradePnLs report: obs=%d verdict=%s (%s)", repPnL.Observations, repPnL.Verdict, repPnL.Summary)
	}

	repTrades, err := gauntlet.RunQuickGauntlet(gauntlet.QuickInput{
		Trades:        trades,
		CostStressBps: 2.0,
	})
	if err != nil {
		t.Fatalf("RunQuickGauntlet(Trades): %v", err)
	}
	if repTrades.Observations != 80 || repTrades.Verdict == gauntlet.VerdictFail {
		t.Errorf("unexpected Trades report: obs=%d verdict=%s (%s)", repTrades.Observations, repTrades.Verdict, repTrades.Summary)
	}
}

func TestRunQuickGauntletComplexityCapFailsG0(t *testing.T) {
	in := gauntlet.QuickInput{
		Strategy: gauntlet.StrategyMeta{
			ID:         "over-tuned",
			Name:       "High Complexity",
			ParamCount: 25,
		},
		Returns:    syntheticReturns(120, 0.002, 0.004, 0.1),
		MaxDegrees: 10,
	}
	rep, err := gauntlet.RunQuickGauntlet(in)
	if err != nil {
		t.Fatalf("RunQuickGauntlet: %v", err)
	}
	if rep.G0.Passed || rep.Verdict != gauntlet.VerdictFail {
		t.Errorf("expected G0 fail and overall fail, got g0=%v verdict=%s", rep.G0.Passed, rep.Verdict)
	}
}

func TestRunQuickGauntletRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name string
		in   gauntlet.QuickInput
	}{
		{"empty", gauntlet.QuickInput{}},
		{"too_short", gauntlet.QuickInput{Returns: []float64{0.01}}},
		{"nan_return", gauntlet.QuickInput{Returns: []float64{0.01, math.NaN()}}},
		{"mismatched_dates", gauntlet.QuickInput{Returns: []float64{0.01, 0.02}, Dates: []time.Time{time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)}}},
		{"bad_cost_mult", gauntlet.QuickInput{Returns: []float64{0.01, 0.02}, CostMultiplier: 0.5}},
		{"bad_perturbed_len", gauntlet.QuickInput{Returns: []float64{0.01, 0.02}, PerturbedReturns: map[string][]float64{"p": {0.01}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := gauntlet.RunQuickGauntlet(tc.in); !errors.Is(err, gauntlet.ErrQuickInput) {
				t.Errorf("got err = %v, want ErrQuickInput", err)
			}
		})
	}
}
