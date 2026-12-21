package gauntlet

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/resample"
	"github.com/GeometerLabs/markets/core/validation/robustness"
)

// Run is one backtest reduced to what the gates use.
type Run struct {
	// Label names the run: "baseline", "perturb:<path>:<factor>", "cost:2".
	Label  string
	Series Series
	// Trades are the run's trades; only the baseline's are used.
	Trades []Trade
}

// BootstrapSettings configures the block bootstrap of G4, the G5 interval and
// G3's superiority tests.
type BootstrapSettings struct {
	Replicates int
	// MeanBlockDays is the mean block length of the stationary bootstrap in
	// fixed mode.
	MeanBlockDays float64
	// Mode is BlockFixed (also the zero value) or BlockAuto. In auto mode each
	// bootstrapped series gets its own Politis-White mean block length, held
	// to [MinBlockDays, MaxBlockDays] (see blockFor).
	Mode                       string
	MinBlockDays, MaxBlockDays float64
}

// Input is everything the research gates (G1 to G4) are measured from.
type Input struct {
	Thresholds gates.Thresholds
	// Anchor is the start of the research data and Seal the first instant of
	// the held-out period; folds run from one to the other.
	Anchor, Seal time.Time
	VersionID    string

	Baseline   Run
	Perturbed  []Run
	Cost       *Run
	CostFactor float64
	// ParameterPerturbation is the fraction every perturbed run moved its
	// parameter by at least.
	ParameterPerturbation float64

	Regimes *Regimes
	Trials  TrialContext
	// Prior are the baseline series of the family's earlier trials, as extra
	// strategies for PBO.
	Prior []Column

	ESSMaxLag     int
	TestLen       time.Duration
	Bootstrap     BootstrapSettings
	PBOPartitions int

	// EquivalenceTolerance folds scale-equivalent columns (a volatility
	// target moved by a factor) before PBO, the CPCV selection and the
	// superiority tests rank them (overfit.EquivalentColumns).
	EquivalenceTolerance float64
	// CPCV configures G2's combinatorial purged cross-validation paths.
	CPCV CPCVSettings
	// Superiority configures G3's tests against benchmarks and the haircut.
	Superiority SuperioritySettings
	// Power configures the power analysis reported for G2 to G4.
	Power PowerSettings
	// Audit are the memorisation audit's and the negative controls' runs
	// (G4); nil leaves their metrics missing, which fails G4.
	Audit *AuditRuns
	// Stress are the stress runs and StressSkipped the scenarios not run.
	// They are reported and never judged.
	Stress        []StressRun
	StressSkipped []StressSkip
}

// Trades summarises gate G1's evidence.
type TradeStats struct {
	Count           int      `json:"count"`
	Expectancy      *float64 `json:"expectancy,omitempty"`
	IndependentBets *float64 `json:"independent_bets,omitempty"`
	StillOpen       int      `json:"still_open"`
	ESSMaxLag       int      `json:"ess_max_lag"`
}

// PerturbationResult is one perturbed run's Sharpe ratio and its retention.
type PerturbationResult struct {
	Label  string  `json:"label"`
	Sharpe float64 `json:"sharpe"`
	Ratio  float64 `json:"retention"`
}

// Concentration is how a measure of net P&L spreads over buckets.
type Concentration struct {
	Largest string  `json:"largest"`
	Share   float64 `json:"share"`
	// Buckets maps each bucket to its share of total net P&L.
	Buckets map[string]float64 `json:"buckets"`
	Days    int                `json:"days"`
}

// Assessment is the measurement of G1 to G4: the metrics the gates judge and
// the detail behind each, with a note for every metric that could not be
// measured saying why.
type Assessment struct {
	Metrics gates.Metrics `json:"metrics"`

	Trades        TradeStats           `json:"trades"`
	Folds         []Fold               `json:"folds"`
	Deflation     *DeflatedSharpe      `json:"deflation,omitempty"`
	Overfitting   *Overfitting         `json:"overfitting,omitempty"`
	Perturbations []PerturbationResult `json:"perturbations"`
	BaselineSR    float64              `json:"baseline_sharpe"`
	Bootstrap     *BootstrapResult     `json:"bootstrap,omitempty"`
	Regimes       *Concentration       `json:"regime_concentration,omitempty"`
	Months        *Concentration       `json:"month_concentration,omitempty"`
	CostNetPnL    *float64             `json:"cost_net_pnl,omitempty"`
	// CPCV is G2's combinatorial purged cross-validation, Superiority G3's
	// tests against benchmarks, and Power the power analysis of G2 to G4.
	CPCV        *CPCVResult        `json:"cpcv,omitempty"`
	Superiority *SuperiorityResult `json:"superiority,omitempty"`
	Power       *PowerResult       `json:"power,omitempty"`
	// Audit is the evidence of the memorisation audit and the negative
	// controls (G4).
	Audit *AuditResult `json:"audit,omitempty"`
	// ByRegime is the baseline's results by regime over the research period,
	// the run G2 to G4 judge.
	ByRegime *RegimeBreakdown `json:"by_regime,omitempty"`
	// Stress is information only: no gate reads it.
	Stress *StressResult `json:"stress,omitempty"`
	// Pooled are the walk-forward test windows' returns laid end to end; the
	// G5 interval is drawn from them.
	Pooled []float64 `json:"-"`

	// Notes maps a metric (as the gates name it) to why it is missing.
	Notes map[string]string `json:"notes,omitempty"`
}

// BootstrapResult is the block-bootstrap Sharpe distribution's summary.
type BootstrapResult struct {
	Level      float64 `json:"level"`
	Value      float64 `json:"value"`
	Median     float64 `json:"median"`
	Replicates int     `json:"replicates"`
	Degenerate int     `json:"degenerate"`
	BlockDays  float64 `json:"mean_block_days"`
	Seed       uint64  `json:"seed"`
	// BlockMode is how BlockDays was chosen; EstimatedBlockDays is the
	// Politis-White estimate before it was held to the configured range.
	BlockMode          string   `json:"block_mode"`
	EstimatedBlockDays *float64 `json:"estimated_block_days,omitempty"`
}

func ptr[T any](v T) *T { return &v }

// Assess measures G1 to G4 from a baseline run, its perturbed runs and its
// costlier run. It does not fail: whatever cannot be measured is left out of
// Metrics, which fails the gate that needs it, and explained in Notes.
func Assess(in Input) Assessment {
	a := Assessment{Notes: map[string]string{}, Perturbations: []PerturbationResult{}}
	m := &a.Metrics
	base := in.Baseline.Series
	baseReturns := base.Returns
	a.BaselineSR = AnnualSharpe(baseReturns)

	a.assessEvidence(in)
	a.assessWalkForward(in)
	a.assessCPCV(in)
	a.assessSelection(in)
	a.assessSuperiority(in)
	a.assessRobustness(in)
	a.assessPower(in)
	a.assessAudit(in)
	if in.Regimes != nil {
		a.ByRegime = ByRegime(base, in.Regimes)
	}
	a.assessStress(in)
	m.RegimeGated = false // spec version 1 has no way to declare it
	return a
}

// assessEvidence measures G1: net expectancy per trade and how many
// independent bets the trades are.
func (a *Assessment) assessEvidence(in Input) {
	trades := in.Baseline.Trades
	a.Trades = TradeStats{Count: len(trades), ESSMaxLag: in.ESSMaxLag}
	a.Metrics.Trades = ptr(len(trades))
	if len(trades) == 0 {
		a.Notes["expectancy"] = "the strategy made no trades"
		a.Notes["independent_bets"] = "the strategy made no trades"
		return
	}
	pnl := make([]float64, len(trades))
	for i, t := range trades {
		pnl[i] = t.PnL.Float64()
		if t.StillOpen {
			a.Trades.StillOpen++
		}
	}
	exp := Sum(pnl) / float64(len(pnl))
	ess := resample.EffectiveSampleSize(pnl, in.ESSMaxLag)
	a.Metrics.Expectancy, a.Metrics.IndependentBets = ptr(exp), ptr(ess)
	a.Trades.Expectancy, a.Trades.IndependentBets = ptr(exp), ptr(ess)
}

// assessWalkForward measures G2.
func (a *Assessment) assessWalkForward(in Input) {
	wf, err := WalkForward(in.Baseline.Series, in.Anchor, in.Seal, in.TestLen)
	if err != nil {
		a.Notes["fold_oos_sharpes"] = err.Error()
		a.Notes["pooled_oos_sharpe"] = err.Error()
		return
	}
	a.Folds, a.Pooled = wf.Folds, wf.Returns
	for _, f := range wf.Folds {
		a.Metrics.FoldOOSSharpes = append(a.Metrics.FoldOOSSharpes, f.Sharpe)
	}
	a.Metrics.PooledOOSSharpe = ptr(wf.Pooled)
	a.Metrics.SharpePeriodsPerYear = ptr(float64(PeriodsPerYear))
}

// assessSelection measures G3.
func (a *Assessment) assessSelection(in Input) {
	base := in.Baseline.Series
	if d, err := Deflate(base.Returns, in.Trials); err != nil {
		a.Notes["dsr"] = err.Error()
	} else {
		a.Deflation = &d
		a.Metrics.DSR = ptr(d.DSR)
	}

	columns := []Column{{Name: in.Baseline.Label, Series: base}}
	for _, p := range in.Perturbed {
		columns = append(columns, Column{Name: p.Label, Series: p.Series})
	}
	columns = append(columns, in.Prior...)
	if o, err := ProbabilityOfOverfitting(base.Days, columns, in.PBOPartitions, in.EquivalenceTolerance); err != nil {
		a.Notes["pbo"] = err.Error()
	} else {
		a.Overfitting = &o
		a.Metrics.PBO = ptr(o.PBO)
	}
}

// assessRobustness measures G4.
func (a *Assessment) assessRobustness(in Input) {
	m := &a.Metrics
	base := in.Baseline.Series

	// Parameter perturbation. The baseline's Sharpe must be positive for
	// "keeps a fraction of it" to mean anything; when it is not the metric is
	// missing, which fails the gate, and G2 and G3 fail the strategy anyway.
	switch {
	case len(in.Perturbed) == 0:
		a.Notes["parameter_sharpe_retention"] = "no parameter could be perturbed"
		a.Notes["parameter_perturbation"] = "no parameter could be perturbed"
	case !(a.BaselineSR > 0):
		a.Notes["parameter_sharpe_retention"] = fmt.Sprintf("the baseline Sharpe %.3g is not positive, so there is nothing to retain", a.BaselineSR)
		a.Notes["parameter_perturbation"] = a.Notes["parameter_sharpe_retention"]
	default:
		sharpes := make(map[string]float64, len(in.Perturbed))
		for _, p := range in.Perturbed {
			sharpes[p.Label] = AnnualSharpe(p.Series.Returns)
		}
		ret, err := robustness.SharpeRetention(a.BaselineSR, sharpes)
		if err != nil {
			a.Notes["parameter_sharpe_retention"] = err.Error()
			break
		}
		for _, r := range ret.Ratios {
			a.Perturbations = append(a.Perturbations, PerturbationResult{Label: r.Label, Sharpe: r.Sharpe, Ratio: r.Ratio})
		}
		m.ParameterSharpeRetention = ptr(ret.Min.Ratio)
		m.ParameterPerturbation = ptr(in.ParameterPerturbation)
	}

	// Costs.
	if in.Cost == nil {
		a.Notes["net_pnl_at_cost_factor"] = "the costlier run did not complete"
	} else {
		pnl := Sum(in.Cost.Series.PnL)
		a.CostNetPnL = ptr(pnl)
		m.CostFactor, m.NetPnLAtCostFactor = ptr(in.CostFactor), ptr(pnl)
	}

	// Bootstrap.
	level := in.Thresholds.G4.BootstrapQuantile
	if n := len(base.Returns); n < 2 {
		a.Notes["bootstrap_sharpe"] = "fewer than two daily returns"
	} else if blk, err := in.Bootstrap.blockFor(base.Returns); err != nil {
		a.Notes["bootstrap_sharpe"] = err.Error()
	} else {
		cfg := resample.Config{Scheme: resample.StationaryBlock, BlockLen: blk.Days, Seed: Seed(in.VersionID, "g4-bootstrap")}
		d, err := resample.SharpeDistribution(base.Returns, cfg, in.Bootstrap.Replicates, PeriodsPerYear)
		if err != nil {
			a.Notes["bootstrap_sharpe"] = err.Error()
		} else if q := d.Quantile(level); math.IsNaN(q) {
			a.Notes["bootstrap_sharpe"] = "the bootstrap quantile is undefined"
		} else {
			m.BootstrapSharpe = &gates.Quantile{Level: level, Value: q}
			a.Bootstrap = &BootstrapResult{Level: level, Value: q, Median: d.Quantile(0.5), Replicates: d.Replicates(), Degenerate: d.Degenerate, BlockDays: cfg.BlockLen, Seed: cfg.Seed,
				BlockMode: blk.Mode, EstimatedBlockDays: blk.Estimated}
		}
	}

	// Concentration by regime and by month, over net P&L.
	var pnl []float64
	var labels []string
	for i, d := range base.Days {
		if l, ok := in.Regimes.Label(d); ok {
			pnl, labels = append(pnl, base.PnL[i]), append(labels, l)
		}
	}
	switch {
	case in.Regimes == nil:
		a.Notes["max_regime_share"] = "the regimes could not be labelled"
	case len(pnl) == 0:
		a.Notes["max_regime_share"] = "no day of the run has a regime label"
	default:
		c, err := robustness.ByLabel(pnl, labels)
		if err != nil {
			a.Notes["max_regime_share"] = concentrationNote(err)
		} else {
			m.MaxRegimeShare = ptr(c.Largest.Share)
			a.Regimes = concentration(c, len(pnl))
		}
	}
	if c, err := robustness.ByMonth(base.Days, base.PnL); err != nil {
		a.Notes["max_month_share"] = concentrationNote(err)
	} else {
		m.MaxMonthShare = ptr(c.Largest.Share)
		a.Months = concentration(c, len(base.Days))
	}
}

func concentration(c robustness.Concentration, days int) *Concentration {
	out := &Concentration{Largest: c.Largest.Label, Share: c.Largest.Share, Buckets: map[string]float64{}, Days: days}
	for _, b := range c.Buckets {
		out.Buckets[b.Label] = b.Share
	}
	return out
}

func concentrationNote(err error) string {
	if errors.Is(err, robustness.ErrNonPositiveTotal) {
		return "total net P&L is not positive, so a share of it is undefined"
	}
	return err.Error()
}

// HoldoutInput is what gate G5 is measured from.
type HoldoutInput struct {
	Thresholds gates.Thresholds
	VersionID  string
	// Holdout is the run over the held-out period.
	Holdout Series
	// Pooled are the research period's walk-forward test returns.
	Pooled    []float64
	Bootstrap BootstrapSettings
}

// HoldoutResult is gate G5's evidence.
type HoldoutResult struct {
	Sharpe   *float64          `json:"sharpe,omitempty"`
	Interval *gates.Interval   `json:"interval,omitempty"`
	Days     int               `json:"days"`
	Seed     uint64            `json:"seed"`
	Notes    map[string]string `json:"notes,omitempty"`
	Metrics  gates.Metrics     `json:"-"`
	// BlockMode, BlockDays and EstimatedBlockDays record the mean block
	// length of the interval's bootstrap, chosen from the pooled returns.
	BlockMode          string   `json:"block_mode,omitempty"`
	BlockDays          float64  `json:"mean_block_days,omitempty"`
	EstimatedBlockDays *float64 `json:"estimated_block_days,omitempty"`
}

// AssessHoldout measures G5: the Sharpe ratio over the held-out period,
// annualised, and the interval the research period's out-of-sample returns
// predict for a sample as long as the holdout, at the configured level, by
// stationary block bootstrap.
func AssessHoldout(in HoldoutInput) HoldoutResult {
	res := HoldoutResult{Notes: map[string]string{}, Days: in.Holdout.Len(), Seed: Seed(in.VersionID, "g5-interval")}
	if in.Holdout.Len() < 2 {
		res.Notes["holdout_sharpe"] = "fewer than two daily returns in the holdout"
		return res
	}
	sr := AnnualSharpe(in.Holdout.Returns)
	res.Sharpe = ptr(sr)
	res.Metrics.HoldoutSharpe = ptr(sr)
	level := in.Thresholds.G5.IntervalLevel
	n := len(in.Pooled)
	if n < 2 {
		res.Notes["walk_forward_interval"] = "no out-of-sample returns to draw the interval from"
		return res
	}
	blk, err := in.Bootstrap.blockFor(in.Pooled)
	if err != nil {
		res.Notes["walk_forward_interval"] = err.Error()
		return res
	}
	res.BlockMode, res.BlockDays, res.EstimatedBlockDays = blk.Mode, blk.Days, blk.Estimated
	cfg := resample.Config{Scheme: resample.StationaryBlock, BlockLen: blk.Days, Seed: res.Seed}
	d, err := resample.SharpeDistributionLen(in.Pooled, in.Holdout.Len(), cfg, in.Bootstrap.Replicates, PeriodsPerYear)
	if err != nil {
		res.Notes["walk_forward_interval"] = err.Error()
		return res
	}
	iv, err := d.Interval(level)
	if err != nil {
		res.Notes["walk_forward_interval"] = err.Error()
		return res
	}
	res.Interval = &gates.Interval{Level: level, Lo: iv.Lo, Hi: iv.Hi}
	res.Metrics.WalkForwardInterval = res.Interval
	return res
}

// Judge evaluates the gates G1 to G4 on the metrics, in order, with the
// family's thresholds.
func Judge(t gates.Thresholds, m gates.Metrics) []gates.Result {
	return []gates.Result{
		gates.Evaluate(t.G1, m), gates.Evaluate(t.G2, m), gates.Evaluate(t.G3, m), gates.Evaluate(t.G4, m),
	}
}

// JudgeHoldout evaluates gate G5.
func JudgeHoldout(t gates.Thresholds, m gates.Metrics) gates.Result {
	return gates.Evaluate(t.G5, m)
}
