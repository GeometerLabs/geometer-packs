package gauntlet_test

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/gauntlet"
	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// noisy is a daily series of n days from start: mean + sd * N(0,1), seeded.
func noisy(t testing.TB, seed uint64, start time.Time, n int, mean, sd float64) gauntlet.Series {
	t.Helper()
	g := resample.NewSource(seed)
	days, rets, pnl := make([]time.Time, n), make([]float64, n), make([]float64, n)
	for i := range days {
		days[i] = start.Add(time.Duration(i) * gauntlet.Day)
		rets[i] = mean + sd*g.NormFloat64()
		pnl[i] = 1000 * rets[i]
	}
	s, err := gauntlet.NewSeries(days, rets, pnl)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// follower is s plus 0.003 a day of its own noise plus a drift.
func follower(t testing.TB, s gauntlet.Series, seed uint64, drift float64) gauntlet.Series {
	t.Helper()
	g := resample.NewSource(seed)
	r := make([]float64, s.Len())
	p := make([]float64, s.Len())
	for i := range r {
		r[i] = s.Returns[i] + drift + 0.003*g.NormFloat64()
		p[i] = 1000 * r[i]
	}
	out, err := gauntlet.NewSeries(s.Days, r, p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func scaled(t testing.TB, s gauntlet.Series, k float64) gauntlet.Series {
	t.Helper()
	r := make([]float64, s.Len())
	p := make([]float64, s.Len())
	for i := range r {
		r[i], p[i] = k*s.Returns[i], k*s.PnL[i]
	}
	out, err := gauntlet.NewSeries(s.Days, r, p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// edgeInput is a two-year research period with an edge of the given daily
// Sharpe ratio (0.2 is about 3.8 a year), two scale-equivalent copies of it
// (a moved volatility target), two variants that follow it closely but earn
// less (other windows), an index-like benchmark with no drift, and the new
// settings at their shipped values.
func edgeInput(t testing.TB, edge float64) gauntlet.Input {
	t.Helper()
	n := 700
	start := d0.Add(60 * gauntlet.Day)
	base := noisy(t, 1, start, n, edge*0.01, 0.01)
	in := gauntlet.Input{
		Thresholds: gates.DefaultThresholds(), Anchor: d0, Seal: start.Add(time.Duration(n) * gauntlet.Day), VersionID: "v-edge",
		Baseline: gauntlet.Run{Label: "baseline", Series: base}, CostFactor: 2, ParameterPerturbation: 0.2,
		ESSMaxLag: 5, TestLen: 90 * gauntlet.Day, PBOPartitions: 16,
		Bootstrap:            gauntlet.BootstrapSettings{Replicates: 300, MeanBlockDays: 10, Mode: gauntlet.BlockAuto, MinBlockDays: 1, MaxBlockDays: 30},
		EquivalenceTolerance: 1e-3,
		CPCV:                 gauntlet.CPCVSettings{Groups: 12, TestGroups: 3, Purge: gauntlet.Day, Embargo: 5 * gauntlet.Day},
		Superiority: gauntlet.SuperioritySettings{
			Benchmarks:       []gauntlet.Benchmark{{Name: gauntlet.BenchmarkBuyAndHold, Source: "test index", Series: noisy(t, 99, start, n, 0, 0.03)}},
			NullSuiteMaxSize: 1000, NullSuiteMeanHoldDays: 10,
			HaircutCorrelations: []float64{0.2, 0.5, 0.8}, HaircutSimulations: 300,
		},
		Power: gauntlet.PowerSettings{TargetSharpe: 1, BaseRate: 0.1, NullPassRate: 0.05, Confidence: 0.95},
	}
	in.Perturbed = []gauntlet.Run{
		{Label: "perturb:sizing.annual_vol:0.8", Series: scaled(t, base, 0.8)},
		{Label: "perturb:sizing.annual_vol:1.2", Series: scaled(t, base, 1.2)},
		{Label: "perturb:w:0.8", Series: follower(t, base, 2, -edge*0.004)},
		{Label: "perturb:w:1.2", Series: follower(t, base, 3, -edge*0.006)},
	}
	in.Cost = &gauntlet.Run{Label: "cost:2", Series: scaled(t, base, 0.5)}
	tc, err := gauntlet.NewTrialContext(1, nil, n)
	if err != nil {
		t.Fatal(err)
	}
	in.Trials = tc
	return in
}

func TestPenaliseInflatesTheTrialCount(t *testing.T) {
	tc, err := gauntlet.NewTrialContext(3, []float64{0.01, 0.02}, 500)
	if err != nil {
		t.Fatal(err)
	}
	if tc.Counted != 3 || tc.ComplexityFactor != 1 {
		t.Fatalf("%+v", tc)
	}
	p, err := tc.Penalise(17, 1)
	if err != nil || p.N != 54 || p.Counted != 3 || p.ComplexityFactor != 18 || p.Variance != tc.Variance {
		t.Fatalf("17 degrees at 1 trial each: %+v %v", p, err)
	}
	if p, _ := tc.Penalise(17, 0.5); p.N != 29 { // ceil(3 * 9.5)
		t.Errorf("half a trial a degree: N = %d", p.N)
	}
	if p, _ := tc.Penalise(17, 0); p.N != 3 || p.ComplexityFactor != 1 {
		t.Errorf("no penalty: %+v", p)
	}
	// The deflation is harsher for the inflated N.
	r := noisy(t, 4, d0, 500, 0.001, 0.01).Returns
	plain, _ := gauntlet.Deflate(r, tc)
	harsh, _ := gauntlet.Deflate(r, p)
	if !(harsh.SR0 > plain.SR0 && harsh.DSR < plain.DSR) {
		t.Errorf("penalised SR0 %g DSR %g, plain SR0 %g DSR %g", harsh.SR0, harsh.DSR, plain.SR0, plain.DSR)
	}
	if _, err := tc.Penalise(-1, 1); err == nil {
		t.Error("negative degrees accepted")
	}
	if _, err := tc.Penalise(3, math.NaN()); err == nil {
		t.Error("NaN rate accepted")
	}
}

// The volatility-target copies are folded into the baseline before PBO and
// named; with only copies left there is nothing to rank.
func TestPBOFoldsScaleEquivalentCopies(t *testing.T) {
	in := edgeInput(t, 0.2)
	cols := []gauntlet.Column{{Name: "baseline", Series: in.Baseline.Series}}
	for _, p := range in.Perturbed {
		cols = append(cols, gauntlet.Column{Name: p.Label, Series: p.Series})
	}
	o, err := gauntlet.ProbabilityOfOverfitting(in.Baseline.Series.Days, cols, 16, 1e-3)
	if err != nil {
		t.Fatal(err)
	}
	wantFolded := map[string]string{"perturb:sizing.annual_vol:0.8": "baseline", "perturb:sizing.annual_vol:1.2": "baseline"}
	if !reflect.DeepEqual(o.Folded, wantFolded) || !reflect.DeepEqual(o.Columns, []string{"baseline", "perturb:w:0.8", "perturb:w:1.2"}) {
		t.Errorf("folded %v columns %v", o.Folded, o.Columns)
	}
	if o.PBO > 0.05 {
		t.Errorf("PBO of a dominant edge after folding = %g", o.PBO)
	}
	_, err = gauntlet.ProbabilityOfOverfitting(in.Baseline.Series.Days, cols[:3], 16, 1e-3)
	if !errors.Is(err, gauntlet.ErrOverfitting) || !strings.Contains(err.Error(), "2 folded") {
		t.Errorf("only copies: %v", err)
	}
}

func TestCPCVPathsOfARealEdge(t *testing.T) {
	a := gauntlet.Assess(edgeInput(t, 0.2))
	c := a.CPCV
	if c == nil {
		t.Fatalf("no CPCV: %v", a.Notes["cpcv_path_sharpe"])
	}
	// C(12,3) = 220 splits, C(11,2) = 55 paths, over the baseline and the two
	// different variants (the copies are folded).
	if c.Splits != 220 || c.Paths != 55 || len(c.PathSharpes) != 55 || len(c.Candidates) != 3 || len(c.Folded) != 2 {
		t.Fatalf("%+v", c)
	}
	q := a.Metrics.CPCVPathSharpe
	if q == nil || q.Level != 0.1 || !(q.Value > 1) || c.BaselineChosen < c.Splits*9/10 {
		t.Errorf("quantile %+v, baseline chosen %d of %d", q, c.BaselineChosen, c.Splits)
	}
	if !gates.Evaluate(gates.DefaultThresholds().G2, a.Metrics).Passed {
		t.Errorf("G2 failed a strong edge: %+v", gates.Evaluate(gates.DefaultThresholds().G2, a.Metrics).Reasons)
	}
	// No edge: the paths straddle zero and the 10th percentile is below it.
	none := gauntlet.Assess(edgeInput(t, 0))
	if none.Metrics.CPCVPathSharpe == nil || none.Metrics.CPCVPathSharpe.Value > 0.5 {
		t.Errorf("no edge: %+v", none.Metrics.CPCVPathSharpe)
	}
}

func TestSuperiorityAgainstTheBenchmarks(t *testing.T) {
	a := gauntlet.Assess(edgeInput(t, 0.2))
	s := a.Superiority
	if s == nil || len(s.Benchmarks) != 2 || s.Benchmarks[0].Name != gauntlet.BenchmarkBuyAndHold || s.Benchmarks[1].Name != gauntlet.BenchmarkBestNull {
		t.Fatalf("%+v (notes %v)", s, a.Notes)
	}
	if !reflect.DeepEqual(s.Models, []string{"baseline", "perturb:w:0.8", "perturb:w:1.2"}) || s.BlockMode != gauntlet.BlockAuto || s.EstimatedBlockDays == nil {
		t.Errorf("models %v, block %s %v", s.Models, s.BlockMode, s.EstimatedBlockDays)
	}
	m := a.Metrics
	if m.SPAPValue == nil || *m.SPAPValue > 0.05 || m.StepMPValue == nil || *m.StepMPValue > 0.05 {
		t.Fatalf("a strong edge: %+v", s.Benchmarks)
	}
	for _, b := range s.Benchmarks {
		if len(b.Superior) == 0 || b.Superior[0] != "baseline" {
			t.Errorf("%s: superior %v", b.Name, b.Superior)
		}
	}
	// One trial counted, so the null suite is one random-timing strategy.
	if !strings.Contains(s.Benchmarks[1].Source, "of 1 random-timing strategies") {
		t.Errorf("best null: %+v", s.Benchmarks[1])
	}
	if m.TStat == nil || !(*m.TStat > 3) || m.BHYPValue == nil || s.Haircut == nil || len(s.Haircut.Curve) != 3 || s.Haircut.Tests != 1 {
		t.Errorf("t %v, haircut %+v", m.TStat, s.Haircut)
	}
	g3 := gates.Evaluate(gates.DefaultThresholds().G3, m)
	for _, r := range g3.Reasons {
		if r.Code != gates.CodePBOAboveMaximum && r.Code != gates.CodeDSRBelowMinimum {
			t.Errorf("a strong edge failed a superiority check: %+v", r)
		}
	}

	// No edge: neither test finds one, the t-statistic is small.
	none := gauntlet.Assess(edgeInput(t, 0))
	if none.Metrics.SPAPValue == nil || *none.Metrics.SPAPValue < 0.1 || *none.Metrics.StepMPValue < 0.1 || math.Abs(*none.Metrics.TStat) > 3 {
		t.Errorf("no edge: SPA %v StepM %v t %v", none.Metrics.SPAPValue, none.Metrics.StepMPValue, none.Metrics.TStat)
	}
	if r := gates.Evaluate(gates.DefaultThresholds().G3, none.Metrics); r.Passed {
		t.Error("G3 passed a strategy with no edge")
	}

	// A benchmark that misses a day cannot be compared: the metrics are
	// missing, with the reason.
	in := edgeInput(t, 0.2)
	b := in.Superiority.Benchmarks[0].Series
	in.Superiority.Benchmarks[0].Series = gauntlet.Series{Days: b.Days[1:], Returns: b.Returns[1:], PnL: b.PnL[1:]}
	short := gauntlet.Assess(in)
	if short.Metrics.SPAPValue != nil || !strings.Contains(short.Notes["spa_pvalue"], "does not cover") {
		t.Errorf("short benchmark: %v %q", short.Metrics.SPAPValue, short.Notes["spa_pvalue"])
	}
}

// The null suite grows with the strategy's search: the best of 50 tries with
// no skill is luckier than the best of one, and capped at the maximum.
func TestTheNullSuiteMatchesTheSearch(t *testing.T) {
	sharpe := func(counted, maxSize int) (float64, string) {
		in := edgeInput(t, 0.2)
		in.Trials.Counted = counted
		in.Superiority.NullSuiteMaxSize = maxSize
		b := gauntlet.Assess(in).Superiority.Benchmarks[1]
		return b.Sharpe, b.Source
	}
	one, _ := sharpe(1, 1000)
	fifty, src := sharpe(50, 1000)
	capped, srcCap := sharpe(50, 20)
	if !(fifty > one) || !strings.Contains(src, "of 50 random-timing") || !strings.Contains(srcCap, "of 20 random-timing") || capped > fifty {
		t.Errorf("one %g, fifty %g (%s), capped %g (%s)", one, fifty, src, capped, srcCap)
	}
	in := edgeInput(t, 0.2)
	in.Superiority.NullSuiteMaxSize = 0
	if b := gauntlet.Assess(in).Superiority.Benchmarks; len(b) != 1 {
		t.Errorf("a maximum of 0 leaves the null benchmark out: %d benchmarks", len(b))
	}
}

func TestBestNullStrategyIsTheSuitesMaximum(t *testing.T) {
	market := noisy(t, 5, d0, 400, 0, 0.03).Returns
	best, err := gauntlet.BestNullStrategy(market, 30, 7, 11)
	if err != nil {
		t.Fatal(err)
	}
	again, _ := gauntlet.BestNullStrategy(market, 30, 7, 11)
	if !reflect.DeepEqual(best, again) {
		t.Fatal("not deterministic")
	}
	// Every member's return is +-1 times the market's.
	for i, r := range best.Returns {
		if math.Abs(math.Abs(r)-math.Abs(market[i])) > 1e-15 {
			t.Fatalf("day %d: %g is not +-%g", i, r, market[i])
		}
	}
	if math.Abs(gauntlet.AnnualSharpe(best.Returns)-best.Sharpe) > 1e-12 {
		t.Error("the reported Sharpe is not the strategy's")
	}
	fewer, _ := gauntlet.BestNullStrategy(market, 1, 7, 11)
	if fewer.Sharpe > best.Sharpe {
		t.Errorf("one strategy beat the best of thirty: %g > %g", fewer.Sharpe, best.Sharpe)
	}
	if _, err := gauntlet.BestNullStrategy(market, 0, 7, 1); err == nil {
		t.Error("an empty suite was accepted")
	}
}

// In auto mode the bootstrap's block length is the Politis-White estimate,
// held to the configured range, and the report records both; fixed mode is
// unchanged.
func TestAutomaticBlockLength(t *testing.T) {
	in := edgeInput(t, 0.2)
	a := gauntlet.Assess(in)
	b := a.Bootstrap
	if b == nil || b.BlockMode != gauntlet.BlockAuto || b.EstimatedBlockDays == nil {
		t.Fatalf("%+v", b)
	}
	est, _ := resample.OptimalBlockLength(in.Baseline.Series.Returns)
	if *b.EstimatedBlockDays != est.Stationary || b.BlockDays != resample.ClampBlock(est.Stationary, 1, 30, in.Baseline.Series.Len()) {
		t.Errorf("block %g (estimate %g), want the clamped Politis-White %g", b.BlockDays, *b.EstimatedBlockDays, est.Stationary)
	}
	in.Bootstrap.MinBlockDays = 12
	if a := gauntlet.Assess(in); a.Bootstrap.BlockDays != 12 {
		t.Errorf("the floor was not applied: %g", a.Bootstrap.BlockDays)
	}
	in.Bootstrap.Mode = gauntlet.BlockFixed
	if a := gauntlet.Assess(in); a.Bootstrap.BlockDays != 10 || a.Bootstrap.EstimatedBlockDays != nil || a.Bootstrap.BlockMode != gauntlet.BlockFixed {
		t.Errorf("fixed: %+v", a.Bootstrap)
	}
	in.Bootstrap.Mode = "sometimes"
	if a := gauntlet.Assess(in); a.Metrics.BootstrapSharpe != nil || !strings.Contains(a.Notes["bootstrap_sharpe"], "unknown bootstrap block mode") {
		t.Errorf("unknown mode: %v", a.Notes["bootstrap_sharpe"])
	}
	// The holdout interval does the same from the pooled returns.
	in.Bootstrap.Mode = gauntlet.BlockAuto
	in.Bootstrap.MinBlockDays = 1
	ho := gauntlet.AssessHoldout(gauntlet.HoldoutInput{Thresholds: in.Thresholds, VersionID: "v", Holdout: noisy(t, 8, d0, 90, 0.002, 0.01), Pooled: a.Pooled, Bootstrap: in.Bootstrap})
	if ho.Interval == nil || ho.BlockMode != gauntlet.BlockAuto || ho.EstimatedBlockDays == nil || ho.BlockDays < 1 {
		t.Errorf("holdout %+v", ho)
	}
}

// The power analysis restates each gate's Sharpe test; its numbers are the
// overfit package's for the same inputs.
func TestPowerAnalysisOfG2ToG4(t *testing.T) {
	in := edgeInput(t, 0.2)
	a := gauntlet.Assess(in)
	p := a.Power
	if p == nil || len(p.Gates) != 3 || p.Gates[0].Gate != "G2" || p.Gates[1].Gate != "G3" || p.Gates[2].Gate != "G4" {
		t.Fatalf("%+v", p)
	}
	s, _ := overfit.Summarize(in.Baseline.Series.Returns)
	tau := 1 / math.Sqrt(365)
	crit, _ := overfit.SharpeCritical(a.Deflation.SR0, s.N, s.Skew, s.Kurtosis, 0.05)
	pow, _ := overfit.SharpeExceedProbability(tau, crit, s.N, s.Skew, s.Kurtosis)
	size, _ := overfit.SharpeExceedProbability(0, crit, s.N, s.Skew, s.Kurtosis)
	real, _ := overfit.ProbabilityReal(0.1, pow, math.Max(size, 0.05))
	g3 := p.Gates[1]
	if math.Abs(g3.CriticalSharpe-crit*math.Sqrt(365)) > 1e-12 || g3.Power != pow || g3.Size != size || g3.ProbabilityReal != real || g3.MinTrackRecordDays == nil {
		t.Errorf("G3 %+v; want power %g size %g P(real) %g", g3, pow, size, real)
	}
	// Two years of data have modest power against a Sharpe ratio of 1.
	for _, g := range p.Gates {
		if !(g.Power > 0 && g.Power < 0.9) || !(g.Size >= 0 && g.Size < 0.2) {
			t.Errorf("%s: power %g size %g", g.Gate, g.Power, g.Size)
		}
	}
	none := gauntlet.Assess(edgeInput(t, -0.05))
	if g := none.Power.Gates[2]; g.MinTrackRecordDays != nil || !strings.Contains(g.Note, "no track record is long enough") {
		t.Errorf("a losing strategy has a track record length: %+v", g)
	}
	// The report carries it.
	if data, _ := json.Marshal(a); !strings.Contains(string(data), `"probability_real"`) || !strings.Contains(string(data), `"cpcv"`) || !strings.Contains(string(data), `"superiority"`) {
		t.Error("the assessment's JSON lacks the new sections")
	}
}

// The new measures are pure: the same input gives the same assessment.
func TestUpgradedAssessmentIsDeterministic(t *testing.T) {
	a, _ := json.Marshal(gauntlet.Assess(edgeInput(t, 0.1)))
	b, _ := json.Marshal(gauntlet.Assess(edgeInput(t, 0.1)))
	if string(a) != string(b) {
		t.Error("two assessments of the same input differ")
	}
}

func TestBuyAndHoldReturns(t *testing.T) {
	closes := []gauntlet.DailyClose{{Day: d0, Close: 100}, {Day: d0.Add(gauntlet.Day), Close: 110}, {Day: d0.Add(2 * gauntlet.Day), Close: 99},
		{Day: d0.Add(4 * gauntlet.Day), Close: 120}, {Day: d0.Add(5 * gauntlet.Day), Close: 126}}
	s, err := gauntlet.BuyAndHold(closes)
	if err != nil {
		t.Fatal(err)
	}
	// Day 3 has no close, so day 4 has no return; day 5's is 126/120 - 1.
	want := []float64{0.1, 99.0/110 - 1, 126.0/120 - 1}
	if s.Len() != 3 || !s.Days[2].Equal(d0.Add(5*gauntlet.Day)) {
		t.Fatalf("%+v", s)
	}
	for i, w := range want {
		if math.Abs(s.Returns[i]-w) > 1e-15 {
			t.Errorf("day %d: %g, want %g", i, s.Returns[i], w)
		}
	}
	if _, err := gauntlet.BuyAndHold(closes[:1]); !errors.Is(err, gauntlet.ErrSeries) {
		t.Errorf("one close: %v", err)
	}
}

// The null suite is the same for every version: its seed does not depend on
// the version being judged, so two strategies on the same days face the same
// best null strategy. The superiority bootstraps are seeded per version.
func TestTheNullSuiteIsTheSameForEveryVersion(t *testing.T) {
	a, b := edgeInput(t, 0.2), edgeInput(t, 0.2)
	b.VersionID = "another-version"
	ra, rb := gauntlet.Assess(a).Superiority, gauntlet.Assess(b).Superiority
	if ra.Benchmarks[1].Source != rb.Benchmarks[1].Source || ra.Benchmarks[1].Sharpe != rb.Benchmarks[1].Sharpe {
		t.Errorf("the best null strategy differs between versions: %q and %q", ra.Benchmarks[1].Source, rb.Benchmarks[1].Source)
	}
	if ra.Benchmarks[0].Seed == rb.Benchmarks[0].Seed {
		t.Error("the superiority bootstrap seed does not depend on the version")
	}
}

// Every new number is finite, so the report encodes, however strong or weak
// the strategy: the canonical encoder refuses NaN and infinity.
func TestUpgradedAssessmentAlwaysEncodes(t *testing.T) {
	for _, edge := range []float64{-0.5, 0, 0.2, 3} {
		if _, err := gauntlet.Encode(gauntlet.Assess(edgeInput(t, edge))); err != nil {
			t.Errorf("edge %g: %v", edge, err)
		}
	}
}
