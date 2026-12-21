package gauntlet_test

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/gauntlet"
	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// seriesOf builds a series of n days starting at start with the given
// returns pattern repeated, and P&L equal to 1000 times the return.
func seriesOf(t testing.TB, start time.Time, n int, pattern ...float64) gauntlet.Series {
	t.Helper()
	days := make([]time.Time, n)
	rets := make([]float64, n)
	pnl := make([]float64, n)
	for i := range days {
		days[i] = start.Add(time.Duration(i) * gauntlet.Day)
		rets[i] = pattern[i%len(pattern)]
		pnl[i] = 1000 * rets[i]
	}
	s, err := gauntlet.NewSeries(days, rets, pnl)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// Alternating returns of mean +- sigma give a per-period Sharpe of
// mean / (sigma * sqrt(n/(n-1))), so the mean for a wanted Sharpe is known.
func withDailySharpe(t testing.TB, start time.Time, n int, sharpe float64) gauntlet.Series {
	t.Helper()
	const sigma = 0.01
	mean := sharpe * sigma * math.Sqrt(float64(n)/float64(n-1))
	return seriesOf(t, start, n, mean+sigma, mean-sigma)
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

func TestSeriesValidation(t *testing.T) {
	day := d0
	if _, err := gauntlet.NewSeries([]time.Time{day}, []float64{0.1}, nil); !errors.Is(err, gauntlet.ErrSeries) {
		t.Errorf("mismatched lengths: %v", err)
	}
	if _, err := gauntlet.NewSeries([]time.Time{day.Add(time.Hour)}, []float64{0}, []float64{0}); !errors.Is(err, gauntlet.ErrSeries) {
		t.Errorf("not a midnight: %v", err)
	}
	if _, err := gauntlet.NewSeries([]time.Time{day, day}, []float64{0, 0}, []float64{0, 0}); !errors.Is(err, gauntlet.ErrSeries) {
		t.Errorf("repeated day: %v", err)
	}
	if _, err := gauntlet.NewSeries([]time.Time{day}, []float64{math.NaN()}, []float64{0}); !errors.Is(err, gauntlet.ErrSeries) {
		t.Errorf("NaN: %v", err)
	}
	s := seriesOf(t, day, 10, 0.01)
	if !s.Covers(s.Days[2:5]) || s.Covers([]time.Time{day.Add(-gauntlet.Day)}) {
		t.Error("Covers")
	}
	if _, err := s.ReturnsOn([]time.Time{day.Add(30 * gauntlet.Day)}); !errors.Is(err, gauntlet.ErrSeries) {
		t.Errorf("ReturnsOn invented a value: %v", err)
	}
	w := s.Window(day.Add(2*gauntlet.Day), day.Add(5*gauntlet.Day))
	if w.Len() != 3 || !w.Days[0].Equal(day.Add(2*gauntlet.Day)) {
		t.Errorf("Window = %v", w.Days)
	}
}

// 190 days of returns start on the 11th day of the research data, so
// TrainLen is 10 days and the first test window starts with the series. Two
// 90-day windows fit before the seal at day 190 of the series; the last ten
// days are a shorter tail and are not evaluated.
func TestWalkForwardWindows(t *testing.T) {
	anchor := d0
	first := d0.Add(10 * gauntlet.Day)
	// Window 1 averages +0.0025 a day, window 2 -0.0025, the tail +0.01.
	days := make([]time.Time, 190)
	rets := make([]float64, 190)
	pnl := make([]float64, 190)
	for i := range days {
		days[i] = first.Add(time.Duration(i) * gauntlet.Day)
		switch {
		case i < 90:
			rets[i] = []float64{0.01, -0.005}[i%2]
		case i < 180:
			rets[i] = []float64{-0.01, 0.005}[i%2]
		default:
			rets[i] = 0.01
		}
	}
	s, err := gauntlet.NewSeries(days, rets, pnl)
	if err != nil {
		t.Fatal(err)
	}
	seal := first.Add(190 * gauntlet.Day)
	wf, err := gauntlet.WalkForward(s, anchor, seal, 90*gauntlet.Day)
	if err != nil {
		t.Fatal(err)
	}
	if len(wf.Folds) != 2 {
		t.Fatalf("%d folds, want 2 (the 10-day tail is not a window)", len(wf.Folds))
	}
	for i, f := range wf.Folds {
		if f.Days != 90 || !f.Start.Equal(first.Add(time.Duration(90*i)*gauntlet.Day)) || !f.End.Equal(f.Start.Add(90*gauntlet.Day)) {
			t.Errorf("fold %d = %+v", i, f)
		}
	}
	// The per-day Sharpe of 45 pairs of (+0.01, -0.005) is
	// 0.0025 / sqrt(90 * 0.0075^2 / 89).
	daily := 0.0025 / math.Sqrt(90*0.0075*0.0075/89)
	want := daily * math.Sqrt(365)
	if !near(wf.Folds[0].Sharpe, want, 1e-9) || !near(wf.Folds[1].Sharpe, -want, 1e-9) {
		t.Errorf("fold Sharpes %g and %g, want +-%g", wf.Folds[0].Sharpe, wf.Folds[1].Sharpe, want)
	}
	if len(wf.Returns) != 180 || !near(wf.Pooled, 0, 1e-9) {
		t.Errorf("pooled: %d returns, Sharpe %g; want 180 returns with mean zero", len(wf.Returns), wf.Pooled)
	}
	// A seal before the second window ends leaves one fold.
	wf, err = gauntlet.WalkForward(s, anchor, first.Add(150*gauntlet.Day), 90*gauntlet.Day)
	if err != nil || len(wf.Folds) != 1 {
		t.Errorf("seal at day 150: %v, %d folds", err, len(wf.Folds))
	}
	// Too short for one window is an error, not an empty pass.
	if _, err := gauntlet.WalkForward(s, anchor, first.Add(50*gauntlet.Day), 90*gauntlet.Day); err == nil {
		t.Error("a series shorter than one window was accepted")
	}
}

func TestTrialContextFloorsTheVariance(t *testing.T) {
	sharpes := []float64{0.05, 0.07, 0.03} // sample variance 0.0004
	tc, err := gauntlet.NewTrialContext(3, sharpes, 100)
	if err != nil {
		t.Fatal(err)
	}
	if tc.VarianceSource != "floor" || !near(tc.Variance, 0.01, 1e-15) {
		t.Errorf("T=100: %+v; the floor 1/100 is above 0.0004", tc)
	}
	tc, _ = gauntlet.NewTrialContext(3, sharpes, 10000)
	if tc.VarianceSource != "family" || !near(tc.Variance, 0.0004, 1e-12) {
		t.Errorf("T=10000: %+v; the family variance is above the floor 0.0001", tc)
	}
	tc, _ = gauntlet.NewTrialContext(1, []float64{0.05}, 500)
	if tc.VarianceSource != "floor" || tc.Recorded != 1 || !near(tc.Variance, 0.002, 1e-15) {
		t.Errorf("one recorded Sharpe has no variance: %+v", tc)
	}
	if _, err := gauntlet.NewTrialContext(0, nil, 100); err == nil {
		t.Error("N = 0 was accepted")
	}
}

func TestDeflateAgreesWithTheTextbook(t *testing.T) {
	s := withDailySharpe(t, d0, 400, 0.12)
	one, err := gauntlet.NewTrialContext(1, nil, 400)
	if err != nil {
		t.Fatal(err)
	}
	d, err := gauntlet.Deflate(s.Returns, one)
	if err != nil {
		t.Fatal(err)
	}
	// With one trial nothing is selected from: no deflation.
	if d.SR0 != 0 || d.DSR != d.PSR || d.T != 400 || !near(d.SR, 0.12, 1e-9) {
		t.Errorf("one trial: %+v", d)
	}
	// Alternating returns have skew 0 and kurtosis 1: the variance term is
	// 1 - 0 + (1-1)/4 * SR^2 = 1, so PSR = Phi(SR * sqrt(T-1)).
	if want := 0.5 * math.Erfc(-0.12*math.Sqrt(399)/math.Sqrt2); !near(d.PSR, want, 1e-9) {
		t.Errorf("PSR = %g, want %g", d.PSR, want)
	}
	many, _ := gauntlet.NewTrialContext(50, []float64{0.01, 0.05, -0.02, 0.08}, 400)
	deflated, err := gauntlet.Deflate(s.Returns, many)
	if err != nil {
		t.Fatal(err)
	}
	sr0, _ := overfit.ExpectedMaxSharpe(many.Variance, 50)
	if !near(deflated.SR0, sr0, 1e-12) || !(deflated.DSR < d.DSR) {
		t.Errorf("50 trials: SR0 %g (want %g), DSR %g should be below the undeflated %g", deflated.SR0, sr0, deflated.DSR, d.DSR)
	}
	flat := seriesOf(t, d0, 50, 0.001)
	if _, err := gauntlet.Deflate(flat.Returns, one); err == nil {
		t.Error("a constant series has no Sharpe ratio to deflate")
	}
}

// When one strategy is better than the others in every part of the sample,
// the best in-sample is also the best out of sample, so the probability of
// overfitting is zero; names left out for missing days are reported.
func TestProbabilityOfOverfitting(t *testing.T) {
	n := 160
	best := withDailySharpe(t, d0, n, 0.30)
	middle := withDailySharpe(t, d0, n, 0.05)
	worst := withDailySharpe(t, d0, n, -0.20)
	short := seriesOf(t, d0, n-1, 0.001, -0.001) // does not cover the last day
	o, err := gauntlet.ProbabilityOfOverfitting(best.Days, []gauntlet.Column{
		{Name: "baseline", Series: best}, {Name: "b", Series: middle}, {Name: "c", Series: worst}, {Name: "short", Series: short},
	}, 16, 1e-3)
	if err != nil {
		t.Fatal(err)
	}
	if o.PBO != 0 || o.Partitions != 16 || o.Rows != n || len(o.Columns) != 3 || len(o.Excluded) != 1 || o.Excluded[0] != "short" {
		t.Errorf("%+v", o)
	}
	// 30 rows need S = 14 (2*14 = 28 <= 30; S = 16 would need 32).
	o, err = gauntlet.ProbabilityOfOverfitting(best.Days[:30], []gauntlet.Column{
		{Name: "baseline", Series: best}, {Name: "b", Series: middle},
	}, 16, 1e-3)
	if err != nil || o.Partitions != 14 {
		t.Errorf("30 rows: %v %+v; want S = 14", err, o)
	}
	if _, err := gauntlet.ProbabilityOfOverfitting(best.Days[:6], []gauntlet.Column{{Name: "baseline", Series: best}, {Name: "b", Series: middle}}, 16, 1e-3); !errors.Is(err, gauntlet.ErrOverfitting) {
		t.Errorf("6 rows: %v", err)
	}
	if _, err := gauntlet.ProbabilityOfOverfitting(best.Days, []gauntlet.Column{{Name: "baseline", Series: best}}, 16, 1e-3); !errors.Is(err, gauntlet.ErrOverfitting) {
		t.Errorf("one column: %v", err)
	}
}

// buildInput assembles a complete input around a baseline of the given
// daily Sharpe.
func buildInput(t *testing.T, baselineSharpe float64, perturbed map[string]float64) gauntlet.Input {
	t.Helper()
	n := 400
	start := d0.Add(100 * gauntlet.Day)
	in := gauntlet.Input{
		Thresholds: gates.DefaultThresholds(),
		Anchor:     d0, Seal: start.Add(time.Duration(n) * gauntlet.Day),
		VersionID:  "v1",
		Baseline:   gauntlet.Run{Label: "baseline", Series: withDailySharpe(t, start, n, baselineSharpe)},
		CostFactor: 2, ParameterPerturbation: 0.2,
		ESSMaxLag: 5, TestLen: 90 * gauntlet.Day, PBOPartitions: 16,
		Bootstrap: gauntlet.BootstrapSettings{Replicates: 200, MeanBlockDays: 10},
	}
	for label, sr := range perturbed {
		in.Perturbed = append(in.Perturbed, gauntlet.Run{Label: label, Series: withDailySharpe(t, start, n, sr)})
	}
	cost := withDailySharpe(t, start, n, baselineSharpe/2)
	in.Cost = &gauntlet.Run{Label: "cost:2", Series: cost}
	tc, err := gauntlet.NewTrialContext(1, nil, n)
	if err != nil {
		t.Fatal(err)
	}
	in.Trials = tc
	return in
}

func TestAssessRobustnessMeasures(t *testing.T) {
	in := buildInput(t, 0.10, map[string]float64{"perturb:a:0.8": 0.05, "perturb:a:1.2": 0.09, "perturb:b:0.8": 0.11})
	a := gauntlet.Assess(in)
	m := a.Metrics
	// The worst of 0.05/0.10, 0.09/0.10 and 0.11/0.10 is a half.
	if m.ParameterSharpeRetention == nil || !near(*m.ParameterSharpeRetention, 0.5, 1e-9) {
		t.Fatalf("retention = %v, want 0.5 (notes %v)", m.ParameterSharpeRetention, a.Notes)
	}
	if m.ParameterPerturbation == nil || *m.ParameterPerturbation != 0.2 || m.CostFactor == nil || *m.CostFactor != 2 {
		t.Errorf("claimed moves: %v %v", m.ParameterPerturbation, m.CostFactor)
	}
	if len(a.Perturbations) != 3 || a.Perturbations[0].Label != "perturb:a:0.8" {
		t.Errorf("perturbations = %+v", a.Perturbations)
	}
	// The cost run is 1000 x its returns, summed.
	wantPnL := gauntlet.Sum(in.Cost.Series.PnL)
	if m.NetPnLAtCostFactor == nil || !near(*m.NetPnLAtCostFactor, wantPnL, 1e-9) || !(wantPnL > 0) {
		t.Errorf("net P&L at cost = %v, want %g", m.NetPnLAtCostFactor, wantPnL)
	}
	// No regimes were supplied, so there is no regime measure and a reason.
	if m.MaxRegimeShare != nil || a.Notes["max_regime_share"] == "" {
		t.Errorf("no regimes were supplied: %v %v", m.MaxRegimeShare, a.Notes)
	}
	if m.MaxMonthShare == nil || !(*m.MaxMonthShare > 0 && *m.MaxMonthShare < 0.2) {
		t.Errorf("month share = %v; 400 even days over 14 months", m.MaxMonthShare)
	}
	if m.BootstrapSharpe == nil || m.BootstrapSharpe.Level != 0.05 {
		t.Errorf("bootstrap = %+v (%v)", m.BootstrapSharpe, a.Notes)
	}
	if m.RegimeGated {
		t.Error("spec v1 cannot declare a regime gate")
	}
}

func TestAssessRetentionNeedsAPositiveBaseline(t *testing.T) {
	a := gauntlet.Assess(buildInput(t, -0.05, map[string]float64{"perturb:a:0.8": -0.04}))
	if a.Metrics.ParameterSharpeRetention != nil || a.Metrics.ParameterPerturbation != nil {
		t.Error("retention of a negative Sharpe was reported")
	}
	if note := a.Notes["parameter_sharpe_retention"]; !strings.Contains(note, "not positive") {
		t.Errorf("note = %q", note)
	}
	// And the gate fails on the missing metric, whatever else is true.
	res := gates.Evaluate(gates.DefaultThresholds().G4, a.Metrics)
	if res.Passed {
		t.Error("G4 passed without a retention figure")
	}
	var missing bool
	for _, r := range res.Reasons {
		missing = missing || (r.Code == gates.CodeMetricMissing && r.Metric == "parameter_sharpe_retention")
	}
	if !missing {
		t.Errorf("reasons = %+v", res.Reasons)
	}
	none := gauntlet.Assess(buildInput(t, 0.1, nil))
	if none.Metrics.ParameterSharpeRetention != nil || none.Notes["parameter_sharpe_retention"] == "" {
		t.Error("no perturbed runs must leave retention missing, with a reason")
	}
}

// The regime measure is checked against a plain recomputation from the
// labeller's own labels: the P&L of each label summed by hand, the largest
// share over the total. The prices wobble so that several labels occur. In the
// month check, a strategy that earns on each of the 31 days of January and
// loses a hair in February has a January share of about 1.
func TestAssessConcentrationByRegimeAndMonth(t *testing.T) {
	in := buildInput(t, 0.10, map[string]float64{"perturb:a:0.8": 0.09})
	prices := make([]float64, 0, 520)
	for i := 0; i < 520; i++ {
		prices = append(prices, 100*math.Exp(0.0005*float64(i)+0.03*math.Sin(float64(i)*float64(i)/37)))
	}
	reg, err := gauntlet.LabelRegimes(closesFrom(prices))
	if err != nil {
		t.Fatal(err)
	}
	in.Regimes = reg
	a := gauntlet.Assess(in)
	byLabel := map[string]float64{}
	var total float64
	for i, d := range in.Baseline.Series.Days {
		l, ok := reg.Label(d)
		if !ok {
			continue
		}
		byLabel[l] += in.Baseline.Series.PnL[i]
		total += in.Baseline.Series.PnL[i]
	}
	var want float64
	for _, v := range byLabel {
		want = math.Max(want, v/total)
	}
	if len(byLabel) < 2 {
		t.Fatalf("the test prices only produced %v", byLabel)
	}
	if a.Metrics.MaxRegimeShare == nil || !near(*a.Metrics.MaxRegimeShare, want, 1e-12) {
		t.Errorf("max regime share %v, want %g (%v; notes %v)", a.Metrics.MaxRegimeShare, want, byLabel, a.Notes)
	}

	rets := make([]float64, 62)
	days := make([]time.Time, 62)
	pnl := make([]float64, 62)
	for i := range days {
		days[i] = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * gauntlet.Day)
		if i < 31 {
			rets[i] = 0.001
		}
	}
	rets[40] = -1e-9
	for i := range pnl {
		pnl[i] = rets[i] * 1000
	}
	s, _ := gauntlet.NewSeries(days, rets, pnl)
	in.Baseline.Series = s
	a = gauntlet.Assess(in)
	if a.Metrics.MaxMonthShare == nil || *a.Metrics.MaxMonthShare < 0.999 {
		t.Errorf("January earned everything: share %v", a.Metrics.MaxMonthShare)
	}
	if a.Months == nil || a.Months.Largest != "2024-01" {
		t.Errorf("months = %+v", a.Months)
	}
}

func TestAssessEvidenceFromTrades(t *testing.T) {
	in := buildInput(t, 0.10, nil)
	if a := gauntlet.Assess(in); a.Metrics.Expectancy != nil || a.Metrics.Trades == nil || *a.Metrics.Trades != 0 || a.Notes["expectancy"] == "" {
		t.Errorf("no trades: %+v %v", a.Metrics, a.Notes)
	}
	for _, p := range []string{"10", "-4", "6", "8"} {
		in.Baseline.Trades = append(in.Baseline.Trades, gauntlet.Trade{PnL: dec(p)})
	}
	in.Baseline.Trades[3].StillOpen = true
	a := gauntlet.Assess(in)
	if a.Metrics.Expectancy == nil || !near(*a.Metrics.Expectancy, 5, 1e-12) || *a.Metrics.Trades != 4 || a.Trades.StillOpen != 1 {
		t.Errorf("expectancy %v over %v trades, want 5 over 4", a.Metrics.Expectancy, a.Metrics.Trades)
	}
	if a.Metrics.IndependentBets == nil || *a.Metrics.IndependentBets < 1 || *a.Metrics.IndependentBets > 4 {
		t.Errorf("independent bets = %v, want within [1, 4]", a.Metrics.IndependentBets)
	}
}

func TestAssessHoldout(t *testing.T) {
	pooled := withDailySharpe(t, d0, 360, 0.08).Returns
	hold := withDailySharpe(t, d0.Add(800*gauntlet.Day), 90, 0.08)
	in := gauntlet.HoldoutInput{
		Thresholds: gates.DefaultThresholds(), VersionID: "v1", Holdout: hold, Pooled: pooled,
		Bootstrap: gauntlet.BootstrapSettings{Replicates: 500, MeanBlockDays: 10},
	}
	r := gauntlet.AssessHoldout(in)
	if r.Sharpe == nil || !near(*r.Sharpe, 0.08*math.Sqrt(365), 1e-9) || r.Interval == nil {
		t.Fatalf("%+v", r)
	}
	if r.Interval.Level != 0.90 || !(r.Interval.Lo < *r.Sharpe && *r.Sharpe < r.Interval.Hi) {
		t.Errorf("interval %+v should bracket the holdout's own Sharpe %g", *r.Interval, *r.Sharpe)
	}
	// The interval is for a sample as long as the holdout: far wider than for
	// the full 360 days.
	long := gauntlet.AssessHoldout(gauntlet.HoldoutInput{
		Thresholds: in.Thresholds, VersionID: "v1", Holdout: withDailySharpe(t, d0.Add(800*gauntlet.Day), 360, 0.08), Pooled: pooled, Bootstrap: in.Bootstrap,
	})
	if !((r.Interval.Hi - r.Interval.Lo) > (long.Interval.Hi - long.Interval.Lo)) {
		t.Errorf("90-day interval %+v is not wider than the 360-day one %+v", *r.Interval, *long.Interval)
	}
	again := gauntlet.AssessHoldout(in)
	if *again.Interval != *r.Interval || again.Seed != r.Seed {
		t.Error("the interval is not reproducible")
	}
	if gauntlet.Seed("v1", "g5-interval") == gauntlet.Seed("v1", "g4-bootstrap") || gauntlet.Seed("v1", "x") == gauntlet.Seed("v2", "x") {
		t.Error("seeds collide")
	}
	res := gauntlet.JudgeHoldout(in.Thresholds, r.Metrics)
	if !res.Passed {
		t.Errorf("G5: %+v", res.Reasons)
	}
	empty := gauntlet.AssessHoldout(gauntlet.HoldoutInput{Thresholds: in.Thresholds, VersionID: "v1", Holdout: seriesOf(t, d0, 1, 0.1), Pooled: pooled, Bootstrap: in.Bootstrap})
	if empty.Sharpe != nil || gauntlet.JudgeHoldout(in.Thresholds, empty.Metrics).Passed {
		t.Error("a one-day holdout passed")
	}
}

func TestG0Result(t *testing.T) {
	s, res := gauntlet.G0DecodeMeta([]byte(`{"unknown_field": 1}`), 10)
	if s != nil || res.Passed || len(res.Reasons) == 0 || res.Gate != gauntlet.IDG0 {
		t.Errorf("a document that does not decode: %+v", res)
	}
	for _, r := range res.Reasons {
		if r.Code == "" || r.Gate != gauntlet.IDG0 || r.Detail == "" {
			t.Errorf("reason %+v", r)
		}
	}
	meta, okRes := gauntlet.G0DecodeMeta([]byte(`{"id":"strat-1","name":"Index Momentum","kind":"trend","param_count":3,"symbols":["NSE:NIFTYBEES"]}`), 10)
	if meta == nil || !okRes.Passed || len(okRes.Reasons) != 0 {
		t.Errorf("valid StrategyMeta failed G0: %+v", okRes)
	}
	tooComplex := gauntlet.G0Meta(*meta, 2)
	if tooComplex.Passed || len(tooComplex.Reasons) == 0 || tooComplex.Reasons[0].Code != gates.Code(gauntlet.CodeTooComplex) {
		t.Errorf("complexity cap did not fail G0: %+v", tooComplex)
	}
	if pass := gauntlet.G0(nil); !pass.Passed || len(pass.Reasons) != 0 {
		t.Errorf("no problems: %+v", pass)
	}
}
