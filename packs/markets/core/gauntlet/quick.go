package gauntlet

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/validation/cvpaths"
	"github.com/GeometerLabs/markets/core/validation/folds"
	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
	"github.com/GeometerLabs/markets/core/validation/robustness"
)

// QuickReportSchema names the canonical schema of a QuickReport.
const QuickReportSchema = "geometer-quick-gauntlet/1"

// Verdict constants returned by RunQuickGauntlet.
const (
	VerdictPass = "pass"
	VerdictWarn = "warn"
	VerdictFail = "fail"
)

// Default settings for RunQuickGauntlet.
const (
	DefaultQuickPeriodsPerYear = 252
	DefaultQuickInitialEquity  = 100000.0
	DefaultQuickCostStressBps  = 10.0
	DefaultQuickCostMultiplier = 2.0
	DefaultQuickBootstrapReps  = 500
	DefaultQuickCPCVGroups     = 6
	DefaultQuickCPCVTestGroups = 2
)

// ErrQuickInput is wrapped by validation errors from RunQuickGauntlet.
var ErrQuickInput = errors.New("gauntlet: invalid quick input")

// QuickInput accepts a simple bar/daily return slice or trade list from any
// strategy (Python, Go, CSV/JSONL) and runs the core robustness gauntlet.
type QuickInput struct {
	Strategy StrategyMeta `json:"strategy"`

	// Dates are optional UTC timestamps aligned with Returns/PnL. When
	// omitted, sequential UTC days starting from 2020-01-01 are generated.
	Dates []time.Time `json:"dates,omitempty"`
	// Returns is the strategy's periodic return series (e.g. daily equity
	// returns). Optional when Trades or TradePnLs is supplied.
	Returns []float64 `json:"returns,omitempty"`
	// PnL is optional per-period net P&L in reporting currency. When omitted,
	// it is derived by compounding Returns from InitialEquity.
	PnL []float64 `json:"pnl,omitempty"`

	// Trades or TradePnLs may be provided instead of (or alongside) Returns.
	// When Returns is empty, a period return series is derived from them.
	Trades    []Trade   `json:"trades,omitempty"`
	TradePnLs []float64 `json:"trade_pnls,omitempty"`

	// BenchmarkCloses or BenchmarkReturns optionally supply the market series
	// used for regime labelling (bull/bear/chop and volatility buckets). When
	// both are omitted and the series has at least 31 observations, regimes
	// are labelled from the strategy's own compounded equity curve.
	BenchmarkCloses  []DailyClose `json:"benchmark_closes,omitempty"`
	BenchmarkReturns []float64    `json:"benchmark_returns,omitempty"`

	// PerturbedReturns optionally maps parameter-variant names to their
	// periodic return slices (aligned with Returns) for multi-column CPCV,
	// PBO, and parameter-retention checks.
	PerturbedReturns map[string][]float64 `json:"perturbed_returns,omitempty"`

	// InitialEquity is the starting capital used when deriving PnL from
	// Returns or Returns from Trades (default 100000).
	InitialEquity float64 `json:"initial_equity,omitempty"`
	// PeriodsPerYear sets Sharpe annualisation (default 252 trading days).
	PeriodsPerYear int `json:"periods_per_year,omitempty"`
	// TrialCount is the number of trials evaluated in the search for DSR
	// (default max(1, Strategy.EffectiveDegrees())).
	TrialCount int `json:"trial_count,omitempty"`
	// CostStressBps is the assumed per-active-period cost in basis points
	// scaled by CostMultiplier during cost stress (default 10 bps).
	CostStressBps float64 `json:"cost_stress_bps,omitempty"`
	// CostMultiplier scales CostStressBps for the stressed scenario (default
	// 2.0, adding (multiplier-1)*CostStressBps per active period).
	CostMultiplier float64 `json:"cost_multiplier,omitempty"`
	// WalkForwardFolds sets the target number of walk-forward test windows
	// (default 4, automatically clamped to fit the sample length).
	WalkForwardFolds int `json:"walk_forward_folds,omitempty"`
	// CPCVGroups and CPCVTestGroups configure combinatorial purged
	// cross-validation (defaults 6 and 2, adjusted for short series).
	CPCVGroups     int `json:"cpcv_groups,omitempty"`
	CPCVTestGroups int `json:"cpcv_test_groups,omitempty"`
	// BootstrapReplicates sets the stationary block bootstrap sample count
	// (default 500).
	BootstrapReplicates int `json:"bootstrap_replicates,omitempty"`
	// MaxDegrees optionally enforces a G0 complexity cap when positive.
	MaxDegrees int `json:"max_degrees,omitempty"`
	// Thresholds optionally overrides gates.DefaultThresholds().
	Thresholds *gates.Thresholds `json:"thresholds,omitempty"`
	// SeedKey derives deterministic bootstrap seeds; defaults to Strategy.ID
	// or Strategy.Name.
	SeedKey string `json:"seed_key,omitempty"`
}

// QuickCheck is one structured diagnostic check in a QuickReport.
type QuickCheck struct {
	Name      string   `json:"name"`
	Status    string   `json:"status"` // "pass", "warn", or "fail"
	Value     *float64 `json:"value,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
	Summary   string   `json:"summary"`
}

// QuickCostStress summarises baseline vs cost-stressed outcomes.
type QuickCostStress struct {
	Multiplier      float64 `json:"multiplier"`
	ExtraBpsPerBar  float64 `json:"extra_bps_per_bar"`
	ActivePeriods   int     `json:"active_periods"`
	BaselineNetPnL  float64 `json:"baseline_net_pnl"`
	StressedNetPnL  float64 `json:"stressed_net_pnl"`
	BaselineSharpe  float64 `json:"baseline_sharpe"`
	StressedSharpe  float64 `json:"stressed_sharpe"`
	SharpeRetention float64 `json:"sharpe_retention"`
	Survives        bool    `json:"survives"`
}

// QuickReport is the self-contained output of RunQuickGauntlet.
type QuickReport struct {
	Schema              string               `json:"schema"`
	Strategy            StrategyMeta         `json:"strategy"`
	Verdict             string               `json:"verdict"`
	Summary             string               `json:"summary"`
	Observations        int                  `json:"observations"`
	PeriodsPerYear      int                  `json:"periods_per_year"`
	BaselineSharpe      float64              `json:"baseline_sharpe"`
	TotalReturn         float64              `json:"total_return"`
	NetPnL              float64              `json:"net_pnl"`
	MaxDrawdown         float64              `json:"max_drawdown"`
	G0                  gates.Result         `json:"g0"`
	WalkForward         *WalkForwardResult   `json:"walk_forward,omitempty"`
	CPCV                *CPCVResult          `json:"cpcv,omitempty"`
	Deflation           *DeflatedSharpe      `json:"deflation,omitempty"`
	Overfitting         *Overfitting         `json:"overfitting,omitempty"`
	Perturbations       []PerturbationResult `json:"perturbations,omitempty"`
	Bootstrap           *BootstrapResult     `json:"bootstrap,omitempty"`
	CostStress          QuickCostStress      `json:"cost_stress"`
	Regimes             *RegimeBreakdown     `json:"regimes,omitempty"`
	RegimeConcentration *Concentration       `json:"regime_concentration,omitempty"`
	MonthConcentration  *Concentration       `json:"month_concentration,omitempty"`
	Checks              []QuickCheck         `json:"checks"`
	Notes               map[string]string    `json:"notes,omitempty"`
}

// RunQuickGauntlet runs a complete, deterministic robustness evaluation—static
// G0 check, walk-forward, Deflated Sharpe Ratio, CPCV / PBO overfitting checks,
// stationary block bootstrap, cost stress, and regime split—from a simple slice
// of bar/daily return observations or trades.
func RunQuickGauntlet(in QuickInput) (QuickReport, error) {
	norm, err := normalizeQuickInput(in)
	if err != nil {
		return QuickReport{}, err
	}

	th := gates.DefaultThresholds()
	if in.Thresholds != nil {
		th = *in.Thresholds
	}

	out := outcome(norm.series)
	baseSR := annualSharpeAt(norm.series.Returns, norm.periodsPerYear)

	rep := QuickReport{
		Schema:         QuickReportSchema,
		Strategy:       norm.strategy,
		Observations:   norm.series.Len(),
		PeriodsPerYear: norm.periodsPerYear,
		BaselineSharpe: baseSR,
		TotalReturn:    out.Return,
		NetPnL:         out.PnL,
		MaxDrawdown:    out.MaxDrawdown,
		G0:             G0Meta(norm.strategy, in.MaxDegrees),
		Notes:          map[string]string{},
	}

	// 1. G0 static metadata check.
	if rep.G0.Passed {
		rep.Checks = append(rep.Checks, QuickCheck{
			Name:    "g0_static",
			Status:  VerdictPass,
			Summary: "metadata and complexity checks passed",
		})
	} else {
		rep.Checks = append(rep.Checks, QuickCheck{
			Name:    "g0_static",
			Status:  VerdictFail,
			Summary: fmt.Sprintf("failed %d static check(s)", len(rep.G0.Reasons)),
		})
	}

	// 2. Walk-forward stability check.
	rep.Checks = append(rep.Checks, runQuickWalkForward(&rep, norm))

	// 3. Deflated Sharpe Ratio (selection bias).
	rep.Checks = append(rep.Checks, runQuickDSR(&rep, norm, th))

	// 4. CPCV (and PBO + retention when perturbed variants are provided).
	cpcvCheck, pboCheck := runQuickCPCVAndOverfit(&rep, norm, th)
	rep.Checks = append(rep.Checks, cpcvCheck)
	if pboCheck != nil {
		rep.Checks = append(rep.Checks, *pboCheck)
	}

	// 5. Stationary block bootstrap.
	rep.Checks = append(rep.Checks, runQuickBootstrap(&rep, norm, th))

	// 6. Cost stress.
	rep.Checks = append(rep.Checks, runQuickCostStress(&rep, norm))

	// 7. Regime split and concentration.
	rep.Checks = append(rep.Checks, runQuickRegimes(&rep, norm, th))

	if len(rep.Notes) == 0 {
		rep.Notes = nil
	}
	rep.Verdict, rep.Summary = summarizeQuickChecks(rep.Checks)
	return rep, nil
}

type normalizedQuick struct {
	strategy       StrategyMeta
	series         Series
	perturbed      []Column
	periodsPerYear int
	initialEquity  float64
	trialCount     int
	costBps        float64
	costMultiplier float64
	wfFolds        int
	cpcvGroups     int
	cpcvTestGroups int
	bootstrapReps  int
	seedKey        string
	benchCloses    []DailyClose
}

var defaultQuickEpoch = time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)

func normalizeQuickInput(in QuickInput) (normalizedQuick, error) {
	if in.InitialEquity < 0 || math.IsNaN(in.InitialEquity) || math.IsInf(in.InitialEquity, 0) {
		return normalizedQuick{}, fmt.Errorf("%w: initial_equity must be positive and finite", ErrQuickInput)
	}
	initEq := in.InitialEquity
	if initEq == 0 {
		initEq = DefaultQuickInitialEquity
	}

	ppy := in.PeriodsPerYear
	if ppy == 0 {
		ppy = DefaultQuickPeriodsPerYear
	}
	if ppy < 1 {
		return normalizedQuick{}, fmt.Errorf("%w: periods_per_year must be positive, got %d", ErrQuickInput, ppy)
	}

	costBps := in.CostStressBps
	if costBps == 0 {
		costBps = DefaultQuickCostStressBps
	}
	if costBps < 0 || math.IsNaN(costBps) || math.IsInf(costBps, 0) {
		return normalizedQuick{}, fmt.Errorf("%w: cost_stress_bps must be non-negative and finite", ErrQuickInput)
	}

	costMult := in.CostMultiplier
	if costMult == 0 {
		costMult = DefaultQuickCostMultiplier
	}
	if costMult < 1 || math.IsNaN(costMult) || math.IsInf(costMult, 0) {
		return normalizedQuick{}, fmt.Errorf("%w: cost_multiplier must be at least 1 and finite", ErrQuickInput)
	}

	reps := in.BootstrapReplicates
	if reps == 0 {
		reps = DefaultQuickBootstrapReps
	}
	if reps < 10 {
		return normalizedQuick{}, fmt.Errorf("%w: bootstrap_replicates must be at least 10, got %d", ErrQuickInput, reps)
	}

	cpcvG := in.CPCVGroups
	if cpcvG == 0 {
		cpcvG = DefaultQuickCPCVGroups
	}
	cpcvK := in.CPCVTestGroups
	if cpcvK == 0 {
		cpcvK = DefaultQuickCPCVTestGroups
	}
	if cpcvG < 2 || cpcvK < 1 || cpcvK >= cpcvG {
		return normalizedQuick{}, fmt.Errorf("%w: invalid CPCV groups (%d) and test groups (%d)", ErrQuickInput, cpcvG, cpcvK)
	}

	wfFolds := in.WalkForwardFolds
	if wfFolds == 0 {
		wfFolds = 4
	}
	if wfFolds < 1 {
		return normalizedQuick{}, fmt.Errorf("%w: walk_forward_folds must be positive, got %d", ErrQuickInput, wfFolds)
	}

	days, rets, pnls, err := buildQuickSeries(in, initEq)
	if err != nil {
		return normalizedQuick{}, err
	}
	series, err := NewSeries(days, rets, pnls)
	if err != nil {
		return normalizedQuick{}, fmt.Errorf("%w: %v", ErrQuickInput, err)
	}

	strat := in.Strategy
	if strat.ID == "" && strat.Name == "" {
		strat.ID = "strategy"
		strat.Name = "strategy"
	}

	trials := in.TrialCount
	if trials < 0 {
		return normalizedQuick{}, fmt.Errorf("%w: trial_count must not be negative", ErrQuickInput)
	}
	if trials == 0 {
		trials = strat.EffectiveDegrees()
		if trials < 1 {
			trials = 1
		}
	}

	seedKey := in.SeedKey
	if seedKey == "" {
		if strat.ID != "" {
			seedKey = strat.ID
		} else {
			seedKey = strat.Name
		}
	}

	// Build optional perturbed columns in deterministic sorted order.
	var perturbed []Column
	if len(in.PerturbedReturns) > 0 {
		names := make([]string, 0, len(in.PerturbedReturns))
		for name := range in.PerturbedReturns {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			pr := in.PerturbedReturns[name]
			if len(pr) != len(days) {
				return normalizedQuick{}, fmt.Errorf("%w: perturbed series %q length %d does not match baseline length %d", ErrQuickInput, name, len(pr), len(days))
			}
			ppnl := derivePnL(pr, initEq)
			ps, err := NewSeries(days, pr, ppnl)
			if err != nil {
				return normalizedQuick{}, fmt.Errorf("%w: perturbed series %q: %v", ErrQuickInput, name, err)
			}
			perturbed = append(perturbed, Column{Name: name, Series: ps})
		}
	}

	// Prepare benchmark closes for regime labelling.
	benchCloses, err := buildBenchmarkCloses(in, days, rets)
	if err != nil {
		return normalizedQuick{}, err
	}

	return normalizedQuick{
		strategy:       strat,
		series:         series,
		perturbed:      perturbed,
		periodsPerYear: ppy,
		initialEquity:  initEq,
		trialCount:     trials,
		costBps:        costBps,
		costMultiplier: costMult,
		wfFolds:        wfFolds,
		cpcvGroups:     cpcvG,
		cpcvTestGroups: cpcvK,
		bootstrapReps:  reps,
		seedKey:        seedKey,
		benchCloses:    benchCloses,
	}, nil
}

func buildQuickSeries(in QuickInput, initEq float64) ([]time.Time, []float64, []float64, error) {
	switch {
	case len(in.Returns) > 0:
		n := len(in.Returns)
		if n < 2 {
			return nil, nil, nil, fmt.Errorf("%w: need at least 2 observations, got %d", ErrQuickInput, n)
		}
		rets := make([]float64, n)
		for i, r := range in.Returns {
			if math.IsNaN(r) || math.IsInf(r, 0) || r <= -1 {
				return nil, nil, nil, fmt.Errorf("%w: observation %d must be finite and above -1", ErrQuickInput, i)
			}
			rets[i] = r
		}
		var pnls []float64
		if len(in.PnL) > 0 {
			if len(in.PnL) != n {
				return nil, nil, nil, fmt.Errorf("%w: pnl length %d does not match observation count %d", ErrQuickInput, len(in.PnL), n)
			}
			pnls = append([]float64(nil), in.PnL...)
		} else {
			pnls = derivePnL(rets, initEq)
		}
		days, err := normalizeDates(in.Dates, n)
		if err != nil {
			return nil, nil, nil, err
		}
		return days, rets, pnls, nil

	case len(in.Trades) > 0:
		n := len(in.Trades)
		if n < 2 {
			return nil, nil, nil, fmt.Errorf("%w: need at least 2 trades, got %d", ErrQuickInput, n)
		}
		pnls := make([]float64, n)
		for i, tr := range in.Trades {
			pnls[i] = tr.PnL.Float64()
		}
		rets, err := deriveReturnsFromPnL(pnls, initEq)
		if err != nil {
			return nil, nil, nil, err
		}
		days, err := normalizeDates(in.Dates, n)
		if err != nil {
			return nil, nil, nil, err
		}
		return days, rets, pnls, nil

	case len(in.TradePnLs) > 0:
		n := len(in.TradePnLs)
		if n < 2 {
			return nil, nil, nil, fmt.Errorf("%w: need at least 2 trade P&L values, got %d", ErrQuickInput, n)
		}
		pnls := append([]float64(nil), in.TradePnLs...)
		rets, err := deriveReturnsFromPnL(pnls, initEq)
		if err != nil {
			return nil, nil, nil, err
		}
		days, err := normalizeDates(in.Dates, n)
		if err != nil {
			return nil, nil, nil, err
		}
		return days, rets, pnls, nil

	default:
		return nil, nil, nil, fmt.Errorf("%w: supply a periodic return slice, Trades, or TradePnLs", ErrQuickInput)
	}
}

func normalizeDates(dates []time.Time, n int) ([]time.Time, error) {
	if len(dates) == 0 {
		out := make([]time.Time, n)
		for i := 0; i < n; i++ {
			out[i] = defaultQuickEpoch.Add(time.Duration(i) * Day)
		}
		return out, nil
	}
	if len(dates) != n {
		return nil, fmt.Errorf("%w: dates length %d does not match observation count %d", ErrQuickInput, len(dates), n)
	}
	out := make([]time.Time, n)
	for i, d := range dates {
		u := d.UTC().Truncate(Day)
		if i > 0 && !u.After(out[i-1]) {
			return nil, fmt.Errorf("%w: dates must be strictly increasing UTC days at index %d", ErrQuickInput, i)
		}
		out[i] = u
	}
	return out, nil
}

func derivePnL(rets []float64, initEq float64) []float64 {
	eq := initEq
	pnls := make([]float64, len(rets))
	for i, r := range rets {
		pnls[i] = eq * r
		eq += pnls[i]
	}
	return pnls
}

func deriveReturnsFromPnL(pnls []float64, initEq float64) ([]float64, error) {
	eq := initEq
	rets := make([]float64, len(pnls))
	for i, p := range pnls {
		if math.IsNaN(p) || math.IsInf(p, 0) {
			return nil, fmt.Errorf("%w: trade P&L at %d must be finite", ErrQuickInput, i)
		}
		if eq <= 0 {
			return nil, fmt.Errorf("%w: equity depleted to %.4g before observation %d", ErrQuickInput, eq, i)
		}
		r := p / eq
		if r <= -1 {
			r = -0.999999
		}
		rets[i] = r
		eq += p
	}
	return rets, nil
}

func buildBenchmarkCloses(in QuickInput, days []time.Time, stratRets []float64) ([]DailyClose, error) {
	if len(in.BenchmarkCloses) > 0 {
		return in.BenchmarkCloses, nil
	}
	source := stratRets
	if len(in.BenchmarkReturns) > 0 {
		if len(in.BenchmarkReturns) != len(days) {
			return nil, fmt.Errorf("%w: benchmark series length %d does not match observation count %d", ErrQuickInput, len(in.BenchmarkReturns), len(days))
		}
		source = in.BenchmarkReturns
	}
	if len(source) < regimeWindow+1 {
		return nil, nil
	}
	// Construct contiguous daily closes starting one day before days[0] when
	// days are contiguous, otherwise use days directly.
	closes := make([]DailyClose, len(days))
	px := 100.0
	for i, d := range days {
		r := source[i]
		if math.IsNaN(r) || math.IsInf(r, 0) || r <= -1 {
			return nil, fmt.Errorf("%w: benchmark observation %d must be finite and above -1", ErrQuickInput, i)
		}
		px *= 1 + r
		if px <= 0 {
			px = 1e-6
		}
		closes[i] = DailyClose{Day: d, Close: px}
	}
	return closes, nil
}

func annualSharpeAt(rets []float64, periodsPerYear int) float64 {
	sr, err := overfit.SharpeAnnualized(rets, float64(periodsPerYear))
	if err != nil {
		return 0
	}
	return sr
}

func runQuickWalkForward(rep *QuickReport, norm normalizedQuick) QuickCheck {
	n := norm.series.Len()
	if n < 10 {
		rep.Notes["walk_forward"] = "fewer than 10 observations; walk-forward skipped"
		return QuickCheck{
			Name:    "walk_forward",
			Status:  VerdictWarn,
			Summary: "sample too short for multi-fold walk-forward",
		}
	}
	numFolds := norm.wfFolds
	if maxFolds := n / 5; numFolds > maxFolds {
		numFolds = maxFolds
	}
	if numFolds < 2 {
		numFolds = 2
	}
	spanDays := int(norm.series.Days[n-1].Sub(norm.series.Days[0])/Day) + 1
	testDays := spanDays / numFolds
	if testDays < 2 {
		testDays = 2
	}
	anchor := norm.series.Days[0].Add(-Day)
	seal := norm.series.Days[n-1].Add(Day)
	wf, err := WalkForward(norm.series, anchor, seal, time.Duration(testDays)*Day)
	if err != nil {
		rep.Notes["walk_forward"] = err.Error()
		return QuickCheck{
			Name:    "walk_forward",
			Status:  VerdictWarn,
			Summary: "walk-forward windows could not be constructed",
		}
	}
	// Rescale Sharpe values to norm.periodsPerYear.
	scale := math.Sqrt(float64(norm.periodsPerYear) / float64(PeriodsPerYear))
	posFolds := 0
	for i := range wf.Folds {
		wf.Folds[i].Sharpe *= scale
		if wf.Folds[i].Sharpe > 0 {
			posFolds++
		}
	}
	wf.Pooled = annualSharpeAt(wf.Returns, norm.periodsPerYear)
	rep.WalkForward = &wf

	minSharpe := 0.0
	status := VerdictFail
	summary := fmt.Sprintf("pooled OOS Sharpe %.2f across %d folds (%d positive)", wf.Pooled, len(wf.Folds), posFolds)
	switch {
	case wf.Pooled > 0 && posFolds*2 >= len(wf.Folds):
		status = VerdictPass
	case wf.Pooled > 0:
		status = VerdictWarn
	}
	return QuickCheck{
		Name:      "walk_forward",
		Status:    status,
		Value:     ptr(wf.Pooled),
		Threshold: ptr(minSharpe),
		Summary:   summary,
	}
}

func runQuickDSR(rep *QuickReport, norm normalizedQuick, th gates.Thresholds) QuickCheck {
	tc, err := NewTrialContext(norm.trialCount, nil, norm.series.Len())
	if err != nil {
		rep.Notes["dsr"] = err.Error()
		return QuickCheck{
			Name:    "deflated_sharpe",
			Status:  VerdictWarn,
			Summary: "deflated Sharpe could not be computed",
		}
	}
	dsr, err := Deflate(norm.series.Returns, tc)
	if err != nil {
		rep.Notes["dsr"] = err.Error()
		return QuickCheck{
			Name:    "deflated_sharpe",
			Status:  VerdictWarn,
			Summary: "deflated Sharpe undefined on zero-variance series",
		}
	}
	rep.Deflation = &dsr
	target := th.G3.MinDSR
	status := VerdictFail
	switch {
	case dsr.DSR >= target:
		status = VerdictPass
	case dsr.DSR >= 0.5:
		status = VerdictWarn
	}
	return QuickCheck{
		Name:      "deflated_sharpe",
		Status:    status,
		Value:     ptr(dsr.DSR),
		Threshold: ptr(target),
		Summary:   fmt.Sprintf("DSR %.3f (PSR %.3f, trials N=%d)", dsr.DSR, dsr.PSR, tc.N),
	}
}

func runQuickCPCVAndOverfit(rep *QuickReport, norm normalizedQuick, th gates.Thresholds) (QuickCheck, *QuickCheck) {
	days := norm.series.Days
	cols := [][]float64{norm.series.Returns}
	colNames := []string{"baseline"}
	for _, c := range norm.perturbed {
		cols = append(cols, c.Series.Returns)
		colNames = append(colNames, c.Name)
	}

	// Adjust CPCV groups cleanly for shorter histories.
	groups := norm.cpcvGroups
	testGroups := norm.cpcvTestGroups
	for groups > 2 && len(days) < groups*3 {
		groups--
	}
	if testGroups >= groups {
		testGroups = 1
	}

	var cpcvCheck QuickCheck
	if len(days) < groups*2 || groups < 2 {
		rep.Notes["cpcv"] = "sample too short for CPCV"
		cpcvCheck = QuickCheck{
			Name:    "cpcv",
			Status:  VerdictWarn,
			Summary: "sample too short for CPCV path construction",
		}
	} else {
		matrix := make([][]float64, len(days))
		for t := range days {
			matrix[t] = make([]float64, len(cols))
			for j := range cols {
				matrix[t][j] = cols[j][t]
			}
		}
		cfg := folds.CPCVConfig{Groups: groups, TestGroups: testGroups, Purge: Day, Embargo: Day}
		res, err := cvpaths.Build(matrix, folds.FromTimes(days), cfg)
		if err != nil {
			rep.Notes["cpcv"] = err.Error()
			cpcvCheck = QuickCheck{
				Name:    "cpcv",
				Status:  VerdictWarn,
				Summary: "CPCV paths could not be built",
			}
		} else {
			scale := math.Sqrt(float64(norm.periodsPerYear))
			level := th.G2.CPCVPathQuantile
			val := res.Quantile(level) * scale
			med := res.Quantile(0.5) * scale
			pathSharpes := make([]float64, len(res.PathSharpes))
			for i, s := range res.PathSharpes {
				pathSharpes[i] = s * scale
			}
			rep.CPCV = &CPCVResult{
				Groups:         groups,
				TestGroups:     testGroups,
				PurgeDays:      1,
				EmbargoDays:    1,
				Splits:         res.Splits,
				Paths:          res.Paths,
				Days:           len(days),
				Candidates:     colNames,
				BaselineChosen: res.Chosen(0),
				PathSharpes:    pathSharpes,
				Level:          level,
				Value:          val,
				Median:         med,
			}
			status := VerdictFail
			switch {
			case med > 0 && val >= 0:
				status = VerdictPass
			case med > 0:
				status = VerdictWarn
			}
			cpcvCheck = QuickCheck{
				Name:      "cpcv",
				Status:    status,
				Value:     ptr(med),
				Threshold: ptr(0.0),
				Summary:   fmt.Sprintf("CPCV median path Sharpe %.2f (%.0f%% quantile %.2f across %d paths)", med, level*100, val, res.Paths),
			}
		}
	}

	// If perturbed variants were supplied, also compute PBO and Sharpe retention.
	if len(norm.perturbed) == 0 {
		return cpcvCheck, nil
	}
	if rep.BaselineSharpe > 0 {
		sharpes := make(map[string]float64, len(norm.perturbed))
		for _, p := range norm.perturbed {
			sharpes[p.Name] = annualSharpeAt(p.Series.Returns, norm.periodsPerYear)
		}
		if ret, err := robustness.SharpeRetention(rep.BaselineSharpe, sharpes); err == nil {
			for _, r := range ret.Ratios {
				rep.Perturbations = append(rep.Perturbations, PerturbationResult{
					Label: r.Label, Sharpe: r.Sharpe, Ratio: r.Ratio,
				})
			}
		}
	}

	pboCols := make([]Column, 0, len(norm.perturbed)+1)
	pboCols = append(pboCols, Column{Name: "baseline", Series: norm.series})
	pboCols = append(pboCols, norm.perturbed...)
	pbo, err := ProbabilityOfOverfitting(days, pboCols, 16, 1e-6)
	if err != nil {
		rep.Notes["pbo"] = err.Error()
		chk := QuickCheck{
			Name:    "pbo",
			Status:  VerdictWarn,
			Summary: "PBO could not be computed for provided variants",
		}
		return cpcvCheck, &chk
	}
	rep.Overfitting = &pbo
	maxPBO := th.G3.MaxPBO
	status := VerdictFail
	switch {
	case pbo.PBO <= maxPBO:
		status = VerdictPass
	case pbo.PBO <= 0.5:
		status = VerdictWarn
	}
	chk := QuickCheck{
		Name:      "pbo",
		Status:    status,
		Value:     ptr(pbo.PBO),
		Threshold: ptr(maxPBO),
		Summary:   fmt.Sprintf("PBO %.3f across %d partitions and %d variants", pbo.PBO, pbo.Partitions, len(pbo.Columns)),
	}
	return cpcvCheck, &chk
}

func runQuickBootstrap(rep *QuickReport, norm normalizedQuick, th gates.Thresholds) QuickCheck {
	level := th.G4.BootstrapQuantile
	blkCfg := BootstrapSettings{
		Replicates:   norm.bootstrapReps,
		Mode:         BlockAuto,
		MinBlockDays: 2,
		MaxBlockDays: 20,
	}
	blk, err := blkCfg.blockFor(norm.series.Returns)
	if err != nil {
		blk = blockChoice{Mode: BlockFixed, Days: 5}
	}
	cfg := resample.Config{
		Scheme:   resample.StationaryBlock,
		BlockLen: blk.Days,
		Seed:     Seed(norm.seedKey, "quick-bootstrap"),
	}
	dist, err := resample.SharpeDistribution(norm.series.Returns, cfg, norm.bootstrapReps, float64(norm.periodsPerYear))
	if err != nil {
		rep.Notes["bootstrap"] = err.Error()
		return QuickCheck{
			Name:    "bootstrap",
			Status:  VerdictWarn,
			Summary: "block bootstrap distribution undefined",
		}
	}
	q := dist.Quantile(level)
	med := dist.Quantile(0.5)
	if math.IsNaN(q) || math.IsNaN(med) {
		rep.Notes["bootstrap"] = "bootstrap quantiles undefined"
		return QuickCheck{
			Name:    "bootstrap",
			Status:  VerdictWarn,
			Summary: "block bootstrap quantiles undefined",
		}
	}
	rep.Bootstrap = &BootstrapResult{
		Level:              level,
		Value:              q,
		Median:             med,
		Replicates:         dist.Replicates(),
		Degenerate:         dist.Degenerate,
		BlockDays:          cfg.BlockLen,
		Seed:               cfg.Seed,
		BlockMode:          blk.Mode,
		EstimatedBlockDays: blk.Estimated,
	}
	status := VerdictFail
	switch {
	case q > 0:
		status = VerdictPass
	case med > 0:
		status = VerdictWarn
	}
	return QuickCheck{
		Name:      "bootstrap",
		Status:    status,
		Value:     ptr(q),
		Threshold: ptr(0.0),
		Summary:   fmt.Sprintf("bootstrap %.0f%% Sharpe %.2f (median %.2f, block %.1f)", level*100, q, med, cfg.BlockLen),
	}
}

func runQuickCostStress(rep *QuickReport, norm normalizedQuick) QuickCheck {
	extraBps := (norm.costMultiplier - 1.0) * norm.costBps
	extraDrag := extraBps / 10000.0
	stressedRets := make([]float64, norm.series.Len())
	active := 0
	for i, r := range norm.series.Returns {
		sr := r
		if r != 0 {
			active++
			sr -= extraDrag
			if sr <= -1 {
				sr = -0.999999
			}
		}
		stressedRets[i] = sr
	}
	stressedPnL := Sum(derivePnL(stressedRets, norm.initialEquity))
	stressedSR := annualSharpeAt(stressedRets, norm.periodsPerYear)
	retention := 0.0
	if rep.BaselineSharpe > 0 {
		retention = stressedSR / rep.BaselineSharpe
	}
	survives := stressedPnL > 0 && stressedSR > 0
	rep.CostStress = QuickCostStress{
		Multiplier:      norm.costMultiplier,
		ExtraBpsPerBar:  extraBps,
		ActivePeriods:   active,
		BaselineNetPnL:  rep.NetPnL,
		StressedNetPnL:  stressedPnL,
		BaselineSharpe:  rep.BaselineSharpe,
		StressedSharpe:  stressedSR,
		SharpeRetention: retention,
		Survives:        survives,
	}
	status := VerdictFail
	switch {
	case survives && (rep.BaselineSharpe <= 0 || retention >= 0.5):
		status = VerdictPass
	case stressedPnL > 0:
		status = VerdictWarn
	}
	return QuickCheck{
		Name:      "cost_stress",
		Status:    status,
		Value:     ptr(stressedSR),
		Threshold: ptr(0.0),
		Summary:   fmt.Sprintf("%.1fx cost stress (+%.1f bps/active bar): Sharpe %.2f, net P&L %.2f", norm.costMultiplier, extraBps, stressedSR, stressedPnL),
	}
}

func runQuickRegimes(rep *QuickReport, norm normalizedQuick, th gates.Thresholds) QuickCheck {
	if c, err := robustness.ByMonth(norm.series.Days, norm.series.PnL); err == nil {
		rep.MonthConcentration = concentration(c, norm.series.Len())
	}
	if len(norm.benchCloses) < regimeWindow+1 {
		rep.Notes["regimes"] = "fewer than 31 observations for regime split"
		return QuickCheck{
			Name:    "regime_split",
			Status:  VerdictWarn,
			Summary: "fewer than 31 observations; regime split skipped",
		}
	}
	regimes, err := LabelRegimes(norm.benchCloses)
	if err != nil {
		rep.Notes["regimes"] = err.Error()
		return QuickCheck{
			Name:    "regime_split",
			Status:  VerdictWarn,
			Summary: "regimes could not be labelled from close series",
		}
	}
	bd := ByRegime(norm.series, regimes)
	if bd != nil {
		// Rescale trend regime Sharpe ratios to norm.periodsPerYear.
		scale := math.Sqrt(float64(norm.periodsPerYear) / float64(PeriodsPerYear))
		for k, st := range bd.Trend {
			st.Sharpe *= scale
			bd.Trend[k] = st
		}
		rep.Regimes = bd
	}

	var pnl []float64
	var labels []string
	for i, d := range norm.series.Days {
		if l, ok := regimes.Label(d); ok {
			pnl = append(pnl, norm.series.PnL[i])
			labels = append(labels, l)
		}
	}
	if len(pnl) == 0 {
		rep.Notes["regimes"] = "no observations matched labelled regime dates"
		return QuickCheck{
			Name:    "regime_split",
			Status:  VerdictWarn,
			Summary: "no observations matched regime labels",
		}
	}
	c, err := robustness.ByLabel(pnl, labels)
	if err != nil {
		rep.Notes["regimes"] = concentrationNote(err)
		return QuickCheck{
			Name:    "regime_split",
			Status:  VerdictFail,
			Summary: "non-positive net P&L across labelled market regimes",
		}
	}
	rep.RegimeConcentration = concentration(c, len(pnl))
	maxShare := th.G4.MaxRegimeShare
	status := VerdictPass
	if c.Largest.Share > maxShare {
		status = VerdictWarn
	}
	return QuickCheck{
		Name:      "regime_split",
		Status:    status,
		Value:     ptr(c.Largest.Share),
		Threshold: ptr(maxShare),
		Summary:   fmt.Sprintf("largest regime bucket %s accounts for %.1f%% of net P&L", c.Largest.Label, c.Largest.Share*100),
	}
}

func summarizeQuickChecks(checks []QuickCheck) (string, string) {
	passCount, warnCount, failCount := 0, 0, 0
	for _, c := range checks {
		switch c.Status {
		case VerdictPass:
			passCount++
		case VerdictWarn:
			warnCount++
		default:
			failCount++
		}
	}
	verdict := VerdictPass
	if failCount > 0 {
		verdict = VerdictFail
	} else if warnCount > 0 {
		verdict = VerdictWarn
	}
	summary := fmt.Sprintf("verdict %s: %d passed, %d warning(s), %d failed out of %d checks",
		verdict, passCount, warnCount, failCount, len(checks))
	return verdict, summary
}
