// Package gates evaluates a strategy's validation evidence against the
// gauntlet's pass/fail gates G1 to G5 and explains every failure.
//
// The gates, with the starting thresholds of Default:
//
//   - G1 evidence: net expectancy per trade above 0, backed by at least 200
//     trades or at least 30 independent bets.
//   - G2 walk-forward: out-of-sample net Sharpe above 0 in at least 70% of
//     purged walk-forward folds, a pooled out-of-sample Sharpe of at least
//     0.8 (annualised), and the 10th percentile of the combinatorial purged
//     cross-validation path Sharpe ratios above 0.
//   - G3 selection bias: Deflated Sharpe Ratio at least 0.95, Probability of
//     Backtest Overfitting at most 0.25, Hansen's SPA and Romano-Wolf StepM
//     p-values against every benchmark at most 0.05, the Harvey-Liu
//     BHY-adjusted p-value at most 0.05, and a t-statistic above 3.
//   - G4 robustness: parameters perturbed by 20% keep at least 70% of the
//     Sharpe, the strategy is profitable at 2x costs, the 5th percentile of the
//     bootstrap Sharpe is above 0, no regime holds more than 60% of P&L (unless
//     the spec is regime-gated) and no calendar month more than 30%. The
//     memorisation audit and negative controls: on perturbed data the
//     strategy keeps at least half its Sharpe, on random walks calibrated to
//     the data its mean Sharpe is at most 1, and its Sharpe beats at least
//     nine negative controls with a rank p-value of at most 0.1.
//   - G5 holdout: Sharpe on the sealed holdout above 0 and inside the
//     walk-forward 90% interval.
//
// Each family's thresholds also carry G0's complexity budget (Thresholds.G0:
// a cap on a spec's degrees of freedom and the trial penalty per degree),
// which the static gate applies through spec.CheckComplexity; G0 itself is
// not a Gate here because it judges the spec, not Metrics.
//
// Invariants:
//   - Configuration is data. Thresholds live in Config, which round-trips
//     through JSON, is validated, and is looked up per strategy family; no
//     threshold is hard-coded in the evaluation logic. Decode rejects unknown
//     fields, missing fields and trailing data, so a typo or an omitted
//     threshold can never silently loosen a gate to its zero value.
//   - Lookups fail rather than default: an unknown family is an error
//     (ErrUnknownFamily). The conventional fallback is an explicit family named
//     DefaultFamily in the configuration, chosen by the caller.
//   - Evaluation is a pure function of a gate and Metrics. Every threshold
//     that is not met yields a typed Reason carrying the code, the metric, the
//     comparison, the threshold and the observed value; the result is never
//     just a bool. A missing or non-finite metric is itself a failure
//     (CodeMetricMissing, CodeMetricInvalid), never a pass by default.
//   - Comparisons are exactly as written: "above" is strict, "at least" and "at
//     most" are inclusive, and a NaN never satisfies any of them.
//   - Reasons are in a fixed order, so results are reproducible and diffable.
//
// Units: Sharpe ratios compared with absolute thresholds or with each other
// (pooled out-of-sample, holdout and the walk-forward interval) must be
// annualised with the same periods-per-year, which the producer states in
// Metrics.SharpePeriodsPerYear. DSR and PBO are probabilities. P&L shares are
// fractions of total net P&L (0.6 is 60%).
package gates

import (
	"errors"
	"fmt"
	"math"
)

// ID names a gate.
type ID string

// Gate identifiers.
const (
	IDG1 ID = "G1"
	IDG2 ID = "G2"
	IDG3 ID = "G3"
	IDG4 ID = "G4"
	IDG5 ID = "G5"
)

// Code identifies why a gate failed. Codes are stable, machine-readable
// strings suitable for storage and for dashboards.
type Code string

// Reason codes.
const (
	// CodeMetricMissing: a metric the gate needs was not supplied.
	CodeMetricMissing Code = "metric_missing"
	// CodeMetricInvalid: a supplied metric is not finite or is internally
	// inconsistent (an interval with Lo above Hi).
	CodeMetricInvalid Code = "metric_invalid"
	// CodeConfigInvalid: the gate's own thresholds fail validation.
	CodeConfigInvalid Code = "config_invalid"

	CodeExpectancyNotAboveMinimum        Code = "expectancy_not_above_minimum"
	CodeTradesBelowMinimum               Code = "trades_below_minimum"
	CodeIndependentBetsBelowMinimum      Code = "independent_bets_below_minimum"
	CodePositiveFoldShareBelowMinimum    Code = "positive_fold_share_below_minimum"
	CodePooledOOSSharpeBelowMinimum      Code = "pooled_oos_sharpe_below_minimum"
	CodeCPCVLevelMismatch                Code = "cpcv_path_quantile_level_mismatch"
	CodeCPCVPathSharpeNotAboveMinimum    Code = "cpcv_path_sharpe_quantile_not_above_minimum"
	CodeDSRBelowMinimum                  Code = "dsr_below_minimum"
	CodePBOAboveMaximum                  Code = "pbo_above_maximum"
	CodeSPAPValueAboveMaximum            Code = "spa_pvalue_above_maximum"
	CodeStepMPValueAboveMaximum          Code = "stepm_pvalue_above_maximum"
	CodeBHYPValueAboveMaximum            Code = "bhy_pvalue_above_maximum"
	CodeTStatNotAboveMinimum             Code = "t_stat_not_above_minimum"
	CodePerturbationSmallerThanRequired  Code = "perturbation_smaller_than_required"
	CodeParameterRetentionBelowMinimum   Code = "parameter_sharpe_retention_below_minimum"
	CodeCostStressSmallerThanRequired    Code = "cost_stress_smaller_than_required"
	CodeNetPnLNotAboveMinimumAtStress    Code = "net_pnl_not_above_minimum_at_cost_stress"
	CodeBootstrapLevelMismatch           Code = "bootstrap_quantile_level_mismatch"
	CodeBootstrapQuantileNotAboveMinimum Code = "bootstrap_sharpe_quantile_not_above_minimum"
	CodeRegimeConcentrationAboveMaximum  Code = "regime_concentration_above_maximum"
	CodeMonthConcentrationAboveMaximum   Code = "month_concentration_above_maximum"
	CodePerturbedRetentionBelowMinimum   Code = "perturbed_sharpe_retention_below_minimum"
	CodeRandomWalkSharpeAboveMaximum     Code = "random_walk_sharpe_above_maximum"
	CodeNegativeControlsBelowMinimum     Code = "negative_controls_below_minimum"
	CodeNegativeControlPAboveMaximum     Code = "negative_control_p_above_maximum"
	CodeHoldoutSharpeNotAboveMinimum     Code = "holdout_sharpe_not_above_minimum"
	CodeWalkForwardIntervalLevelMismatch Code = "walk_forward_interval_level_mismatch"
	CodeHoldoutBelowWalkForwardInterval  Code = "holdout_below_walk_forward_interval"
	CodeHoldoutAboveWalkForwardInterval  Code = "holdout_above_walk_forward_interval"
)

// Op is the comparison the observed value failed to satisfy: the requirement
// reads "observed Op threshold". The values are words, not symbols, so they
// survive JSON encoding and logging unescaped.
type Op string

// Comparison operators.
const (
	OpGreater Op = "above"    // observed > threshold
	OpAtLeast Op = "at_least" // observed >= threshold
	OpAtMost  Op = "at_most"  // observed <= threshold
	OpEqual   Op = "equal"    // observed == threshold
)

// Symbol is the mathematical form of the comparison.
func (o Op) Symbol() string {
	switch o {
	case OpGreater:
		return ">"
	case OpAtLeast:
		return ">="
	case OpAtMost:
		return "<="
	case OpEqual:
		return "=="
	}
	return string(o)
}

// Reason explains one failed requirement.
type Reason struct {
	Gate ID   `json:"gate"`
	Code Code `json:"code"`
	// Metric is the Metrics field (or sub-field) that was compared.
	Metric string `json:"metric"`
	// Op, Threshold and Observed state the requirement "observed Op threshold"
	// that was not met. For CodeMetricMissing and CodeMetricInvalid, Observed is
	// 0 and the requirement is the one that could not be checked.
	Op        Op      `json:"op"`
	Threshold float64 `json:"threshold"`
	Observed  float64 `json:"observed"`
	// Detail carries free text for CodeConfigInvalid only.
	Detail string `json:"detail,omitempty"`
}

// String is a one-line human-readable form of the reason.
func (r Reason) String() string {
	switch r.Code {
	case CodeMetricMissing:
		return fmt.Sprintf("%s: %s: metric %s not supplied (needs %s %g)", r.Gate, r.Code, r.Metric, r.Op.Symbol(), r.Threshold)
	case CodeMetricInvalid:
		return fmt.Sprintf("%s: %s: metric %s is not usable (needs %s %g)", r.Gate, r.Code, r.Metric, r.Op.Symbol(), r.Threshold)
	case CodeConfigInvalid:
		return fmt.Sprintf("%s: %s: %s", r.Gate, r.Code, r.Detail)
	}
	return fmt.Sprintf("%s: %s: %s = %g, need %s %g", r.Gate, r.Code, r.Metric, r.Observed, r.Op.Symbol(), r.Threshold)
}

// Result is the outcome of evaluating one gate.
type Result struct {
	Gate   ID   `json:"gate"`
	Passed bool `json:"passed"`
	// Reasons lists every unmet requirement, in a fixed order. It is empty
	// exactly when Passed is true.
	Reasons []Reason `json:"reasons"`
	// Waived lists requirements that were deliberately not applied (for
	// example the regime-concentration limit for a regime-gated spec), so that
	// a pass can be audited.
	Waived []string `json:"waived,omitempty"`
}

// Gate is one configured gate.
type Gate interface {
	// ID names the gate.
	ID() ID
	// Validate reports whether the gate's thresholds are usable.
	Validate() error
	// Evaluate checks the metrics against the thresholds.
	Evaluate(Metrics) Result
}

// Evaluate checks m against g. A gate whose own configuration is invalid
// fails with CodeConfigInvalid rather than being evaluated.
func Evaluate(g Gate, m Metrics) Result {
	if err := g.Validate(); err != nil {
		return Result{Gate: g.ID(), Reasons: []Reason{{Gate: g.ID(), Code: CodeConfigInvalid, Metric: "config", Detail: err.Error()}}}
	}
	return g.Evaluate(m)
}

// Quantile is a lower-tail quantile of a bootstrap distribution.
type Quantile struct {
	Level float64 `json:"level"` // for example 0.05 for the 5th percentile
	Value float64 `json:"value"`
}

// Interval is a two-sided interval at a confidence level.
type Interval struct {
	Level float64 `json:"level"` // for example 0.90
	Lo    float64 `json:"lo"`
	Hi    float64 `json:"hi"`
}

// Metrics are the measured quantities the gates judge. Pointer fields and
// slices are optional only in the sense that leaving one out fails the gate
// that needs it with CodeMetricMissing; nothing defaults to zero.
type Metrics struct {
	// G1. Expectancy is the mean net P&L per trade in the strategy's P&L unit.
	// Trades counts closed trades. IndependentBets is the effective number of
	// independent bets (for example resample.EffectiveSampleSize of the P&L
	// series).
	Expectancy      *float64 `json:"expectancy,omitempty"`
	Trades          *int     `json:"trades,omitempty"`
	IndependentBets *float64 `json:"independent_bets,omitempty"`

	// G2. FoldOOSSharpes holds one out-of-sample net Sharpe ratio per
	// walk-forward fold (any consistent unit; only the sign is used).
	// PooledOOSSharpe is the Sharpe of the concatenated out-of-sample returns,
	// annualised with SharpePeriodsPerYear, which must be supplied for G2 so the
	// unit of the 0.8-style threshold is explicit.
	// CPCVPathSharpe is the lower-tail quantile, at the configured level, of
	// the annualised Sharpe ratios of the combinatorial purged
	// cross-validation paths (core/validation/cvpaths).
	FoldOOSSharpes       []float64 `json:"fold_oos_sharpes,omitempty"`
	PooledOOSSharpe      *float64  `json:"pooled_oos_sharpe,omitempty"`
	SharpePeriodsPerYear *float64  `json:"sharpe_periods_per_year,omitempty"`
	CPCVPathSharpe       *Quantile `json:"cpcv_path_sharpe,omitempty"`

	// G3. DSR and PBO are probabilities in [0,1]. SPAPValue is the largest
	// consistent SPA p-value over the benchmarks and StepMPValue the largest
	// StepM adjusted p-value of the strategy over the benchmarks
	// (core/validation/superiority); BHYPValue is the largest Harvey-Liu
	// BHY-adjusted p-value over the assumed correlations; TStat is the
	// t-statistic of the mean daily return.
	DSR         *float64 `json:"dsr,omitempty"`
	PBO         *float64 `json:"pbo,omitempty"`
	SPAPValue   *float64 `json:"spa_pvalue,omitempty"`
	StepMPValue *float64 `json:"stepm_pvalue,omitempty"`
	BHYPValue   *float64 `json:"bhy_pvalue,omitempty"`
	TStat       *float64 `json:"t_stat,omitempty"`

	// G4. ParameterPerturbation is the fraction every parameter was moved by in
	// the reruns (0.2 for plus and minus 20%); ParameterSharpeRetention is the
	// WORST ratio of perturbed to baseline Sharpe across them. CostFactor is the
	// cost multiple the strategy was rerun at (2 for doubled costs) and
	// NetPnLAtCostFactor the net P&L there. BootstrapSharpe is the lower-tail
	// quantile of the block-bootstrap Sharpe distribution at the configured
	// level. MaxRegimeShare and MaxMonthShare are the largest bucket shares of
	// total net P&L. RegimeGated declares that the spec is regime-gated by
	// design, which waives the regime-concentration limit.
	ParameterPerturbation    *float64  `json:"parameter_perturbation,omitempty"`
	ParameterSharpeRetention *float64  `json:"parameter_sharpe_retention,omitempty"`
	CostFactor               *float64  `json:"cost_factor,omitempty"`
	NetPnLAtCostFactor       *float64  `json:"net_pnl_at_cost_factor,omitempty"`
	BootstrapSharpe          *Quantile `json:"bootstrap_sharpe,omitempty"`
	MaxRegimeShare           *float64  `json:"max_regime_share,omitempty"`
	RegimeGated              bool      `json:"regime_gated,omitempty"`
	MaxMonthShare            *float64  `json:"max_month_share,omitempty"`

	// G4, the memorisation audit and the negative controls. The runs behind
	// them read the research data through replay transforms
	// (platform/go/pkg/backtesting/transform). PerturbedSharpeRetention is
	// the Sharpe on perturbed data over the baseline Sharpe. RandomWalkSharpe
	// is the mean annualised Sharpe over random walks calibrated to the real
	// series. NegativeControls counts the control runs (block-shuffled days,
	// sign-flipped moves), and NegativeControlP is the rank p-value of the
	// baseline Sharpe among their Sharpes: (1 + the number of controls at or
	// above it) / (1 + NegativeControls).
	PerturbedSharpeRetention *float64 `json:"perturbed_sharpe_retention,omitempty"`
	RandomWalkSharpe         *float64 `json:"random_walk_sharpe,omitempty"`
	NegativeControls         *int     `json:"negative_controls,omitempty"`
	NegativeControlP         *float64 `json:"negative_control_p,omitempty"`

	// G5. HoldoutSharpe and WalkForwardInterval must be in the same unit
	// (annualised with the same periods-per-year). The interval must describe
	// the Sharpe of a sample AS LONG AS THE HOLDOUT, at the configured level:
	// for example a block bootstrap of the pooled out-of-sample returns drawn at
	// the holdout length (resample.SharpeDistributionLen), or the spread of fold
	// Sharpes when the test windows are about the holdout's length. An interval
	// for a much longer sample is too narrow, and a good strategy would fail the
	// check as "above the interval".
	HoldoutSharpe       *float64  `json:"holdout_sharpe,omitempty"`
	WalkForwardInterval *Interval `json:"walk_forward_interval,omitempty"`
}

// F returns a pointer to x, for building Metrics literals.
func F(x float64) *float64 { return &x }

// N returns a pointer to n, for building Metrics literals.
func N(n int) *int { return &n }

// ErrInvalidConfig is wrapped by every configuration validation error.
var ErrInvalidConfig = errors.New("gates: invalid config")

// levelTolerance is how closely a metric's stated confidence level must match
// the configured one.
const levelTolerance = 1e-9

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// checker accumulates the reasons of one gate evaluation.
type checker struct {
	gate    ID
	reasons []Reason
	waived  []string
}

func (c *checker) add(code Code, metric string, op Op, threshold, observed float64) {
	c.reasons = append(c.reasons, Reason{Gate: c.gate, Code: code, Metric: metric, Op: op, Threshold: threshold, Observed: observed})
}

func (c *checker) result() Result {
	r := Result{Gate: c.gate, Passed: len(c.reasons) == 0, Reasons: c.reasons, Waived: c.waived}
	if r.Reasons == nil {
		r.Reasons = []Reason{}
	}
	return r
}

// value reports a missing or non-finite metric as a failure and otherwise
// returns it.
func (c *checker) value(metric string, op Op, threshold float64, v *float64) (float64, bool) {
	if v == nil {
		c.add(CodeMetricMissing, metric, op, threshold, 0)
		return 0, false
	}
	if !finite(*v) {
		c.add(CodeMetricInvalid, metric, op, threshold, 0)
		return 0, false
	}
	return *v, true
}

func (c *checker) above(code Code, metric string, v *float64, threshold float64) {
	if x, ok := c.value(metric, OpGreater, threshold, v); ok && !(x > threshold) {
		c.add(code, metric, OpGreater, threshold, x)
	}
}

func (c *checker) atLeast(code Code, metric string, v *float64, threshold float64) {
	if x, ok := c.value(metric, OpAtLeast, threshold, v); ok && !(x >= threshold) {
		c.add(code, metric, OpAtLeast, threshold, x)
	}
}

func (c *checker) atMost(code Code, metric string, v *float64, threshold float64) {
	if x, ok := c.value(metric, OpAtMost, threshold, v); ok && !(x <= threshold) {
		c.add(code, metric, OpAtMost, threshold, x)
	}
}

// ---- G1 ----------------------------------------------------------------------

// ID implements Gate.
func (G1) ID() ID { return IDG1 }

// Evaluate implements Gate. Expectancy must exceed MinExpectancy, and the
// evidence must be sufficient by EITHER measure: at least MinTrades trades or
// at least MinIndependentBets independent bets. When neither measure is met,
// both are reported; when one is met the other is not a failure.
func (g G1) Evaluate(m Metrics) Result {
	c := checker{gate: IDG1}
	c.above(CodeExpectancyNotAboveMinimum, "expectancy", m.Expectancy, g.MinExpectancy)

	tradesOK, tradesPresent := false, false
	var tradesObs float64
	if m.Trades != nil {
		tradesPresent = true
		tradesObs = float64(*m.Trades)
		tradesOK = *m.Trades >= g.MinTrades
	}
	betsOK, betsPresent := false, false
	var betsObs float64
	if m.IndependentBets != nil && finite(*m.IndependentBets) {
		betsPresent = true
		betsObs = *m.IndependentBets
		betsOK = betsObs >= g.MinIndependentBets
	}
	if !tradesOK && !betsOK {
		switch {
		case !tradesPresent:
			c.add(CodeMetricMissing, "trades", OpAtLeast, float64(g.MinTrades), 0)
		default:
			c.add(CodeTradesBelowMinimum, "trades", OpAtLeast, float64(g.MinTrades), tradesObs)
		}
		switch {
		case m.IndependentBets == nil:
			c.add(CodeMetricMissing, "independent_bets", OpAtLeast, g.MinIndependentBets, 0)
		case !betsPresent:
			c.add(CodeMetricInvalid, "independent_bets", OpAtLeast, g.MinIndependentBets, 0)
		default:
			c.add(CodeIndependentBetsBelowMinimum, "independent_bets", OpAtLeast, g.MinIndependentBets, betsObs)
		}
	}
	return c.result()
}

// ---- G2 ----------------------------------------------------------------------

// ID implements Gate.
func (G2) ID() ID { return IDG2 }

// Evaluate implements Gate. The share of folds with an out-of-sample Sharpe
// strictly above 0 must reach MinPositiveFoldShare, the pooled
// out-of-sample Sharpe must reach MinPooledSharpe in the stated
// annualisation, and the CPCVPathQuantile quantile of the CPCV path Sharpe
// ratios must be strictly above MinCPCVPathSharpe.
func (g G2) Evaluate(m Metrics) Result {
	c := checker{gate: IDG2}
	switch {
	case len(m.FoldOOSSharpes) == 0:
		c.add(CodeMetricMissing, "fold_oos_sharpes", OpAtLeast, g.MinPositiveFoldShare, 0)
	default:
		valid, positive := true, 0
		for _, s := range m.FoldOOSSharpes {
			if !finite(s) {
				valid = false
				break
			}
			if s > 0 {
				positive++
			}
		}
		if !valid {
			c.add(CodeMetricInvalid, "fold_oos_sharpes", OpAtLeast, g.MinPositiveFoldShare, 0)
			break
		}
		if share := float64(positive) / float64(len(m.FoldOOSSharpes)); !(share >= g.MinPositiveFoldShare) {
			c.add(CodePositiveFoldShareBelowMinimum, "fold_oos_sharpes", OpAtLeast, g.MinPositiveFoldShare, share)
		}
	}
	c.atLeast(CodePooledOOSSharpeBelowMinimum, "pooled_oos_sharpe", m.PooledOOSSharpe, g.MinPooledSharpe)
	if p, ok := c.value("sharpe_periods_per_year", OpGreater, 0, m.SharpePeriodsPerYear); ok && !(p > 0) {
		c.add(CodeMetricInvalid, "sharpe_periods_per_year", OpGreater, 0, p)
	}
	c.quantileAbove("cpcv_path_sharpe", m.CPCVPathSharpe, g.CPCVPathQuantile, g.MinCPCVPathSharpe, CodeCPCVLevelMismatch, CodeCPCVPathSharpeNotAboveMinimum)
	return c.result()
}

// quantileAbove checks a lower-tail quantile metric: present, finite, at the
// configured level, and strictly above the minimum.
func (c *checker) quantileAbove(metric string, q *Quantile, level, minimum float64, mismatch, below Code) {
	switch {
	case q == nil:
		c.add(CodeMetricMissing, metric, OpGreater, minimum, 0)
	case !finite(q.Level) || !finite(q.Value):
		c.add(CodeMetricInvalid, metric, OpGreater, minimum, 0)
	case math.Abs(q.Level-level) > levelTolerance:
		c.add(mismatch, metric+".level", OpEqual, level, q.Level)
	case !(q.Value > minimum):
		c.add(below, metric+".value", OpGreater, minimum, q.Value)
	}
}

// ---- G3 ----------------------------------------------------------------------

// ID implements Gate.
func (G3) ID() ID { return IDG3 }

// Evaluate implements Gate: DSR at least MinDSR, PBO at most MaxPBO, the SPA,
// StepM and BHY p-values at most their maxima, and the t-statistic strictly
// above MinTStat.
func (g G3) Evaluate(m Metrics) Result {
	c := checker{gate: IDG3}
	c.atLeast(CodeDSRBelowMinimum, "dsr", m.DSR, g.MinDSR)
	c.atMost(CodePBOAboveMaximum, "pbo", m.PBO, g.MaxPBO)
	c.atMost(CodeSPAPValueAboveMaximum, "spa_pvalue", m.SPAPValue, g.MaxSPAPValue)
	c.atMost(CodeStepMPValueAboveMaximum, "stepm_pvalue", m.StepMPValue, g.MaxStepMPValue)
	c.atMost(CodeBHYPValueAboveMaximum, "bhy_pvalue", m.BHYPValue, g.MaxBHYPValue)
	c.above(CodeTStatNotAboveMinimum, "t_stat", m.TStat, g.MinTStat)
	return c.result()
}

// ---- G4 ----------------------------------------------------------------------

// ID implements Gate.
func (G4) ID() ID { return IDG4 }

// Evaluate implements Gate. The reruns must have perturbed parameters by at
// least ParameterPerturbation and stressed costs by at least CostFactor, so a
// gentler test cannot pass for the required one.
func (g G4) Evaluate(m Metrics) Result {
	c := checker{gate: IDG4}
	c.atLeast(CodePerturbationSmallerThanRequired, "parameter_perturbation", m.ParameterPerturbation, g.ParameterPerturbation)
	c.atLeast(CodeParameterRetentionBelowMinimum, "parameter_sharpe_retention", m.ParameterSharpeRetention, g.MinParameterRetention)
	c.atLeast(CodeCostStressSmallerThanRequired, "cost_factor", m.CostFactor, g.CostFactor)
	c.above(CodeNetPnLNotAboveMinimumAtStress, "net_pnl_at_cost_factor", m.NetPnLAtCostFactor, g.MinNetPnLAtCostFactor)

	switch q := m.BootstrapSharpe; {
	case q == nil:
		c.add(CodeMetricMissing, "bootstrap_sharpe", OpGreater, g.MinBootstrapSharpe, 0)
	case !finite(q.Level) || !finite(q.Value):
		c.add(CodeMetricInvalid, "bootstrap_sharpe", OpGreater, g.MinBootstrapSharpe, 0)
	case math.Abs(q.Level-g.BootstrapQuantile) > levelTolerance:
		c.add(CodeBootstrapLevelMismatch, "bootstrap_sharpe.level", OpEqual, g.BootstrapQuantile, q.Level)
	case !(q.Value > g.MinBootstrapSharpe):
		c.add(CodeBootstrapQuantileNotAboveMinimum, "bootstrap_sharpe.value", OpGreater, g.MinBootstrapSharpe, q.Value)
	}

	if m.RegimeGated {
		c.waived = append(c.waived, "max_regime_share")
	} else {
		c.atMost(CodeRegimeConcentrationAboveMaximum, "max_regime_share", m.MaxRegimeShare, g.MaxRegimeShare)
	}
	c.atMost(CodeMonthConcentrationAboveMaximum, "max_month_share", m.MaxMonthShare, g.MaxMonthShare)

	// The memorisation audit and the negative controls. Fewer controls than
	// required is a weaker test and fails as one, like a smaller cost stress.
	c.atLeast(CodePerturbedRetentionBelowMinimum, "perturbed_sharpe_retention", m.PerturbedSharpeRetention, g.MinPerturbedRetention)
	c.atMost(CodeRandomWalkSharpeAboveMaximum, "random_walk_sharpe", m.RandomWalkSharpe, g.MaxRandomWalkSharpe)
	switch {
	case m.NegativeControls == nil:
		c.add(CodeMetricMissing, "negative_controls", OpAtLeast, float64(g.MinNegativeControls), 0)
	case *m.NegativeControls < g.MinNegativeControls:
		c.add(CodeNegativeControlsBelowMinimum, "negative_controls", OpAtLeast, float64(g.MinNegativeControls), float64(*m.NegativeControls))
	}
	c.atMost(CodeNegativeControlPAboveMaximum, "negative_control_p", m.NegativeControlP, g.MaxNegativeControlP)
	return c.result()
}

// ---- G5 ----------------------------------------------------------------------

// ID implements Gate.
func (G5) ID() ID { return IDG5 }

// Evaluate implements Gate. The holdout Sharpe must exceed MinHoldoutSharpe and,
// when RequireInsideInterval is set, lie inside the walk-forward interval:
// Lo <= holdout <= Hi. A holdout ABOVE the interval fails as well as one below
// it, because a result far better than walk-forward predicts is as much a sign
// of contamination or luck as one far worse. That is only valid if the interval
// is for samples of the holdout's length (see Metrics.WalkForwardInterval).
func (g G5) Evaluate(m Metrics) Result {
	c := checker{gate: IDG5}
	c.above(CodeHoldoutSharpeNotAboveMinimum, "holdout_sharpe", m.HoldoutSharpe, g.MinHoldoutSharpe)
	if !g.RequireInsideInterval {
		c.waived = append(c.waived, "walk_forward_interval")
		return c.result()
	}
	h, haveH := 0.0, false
	if m.HoldoutSharpe != nil && finite(*m.HoldoutSharpe) {
		h, haveH = *m.HoldoutSharpe, true
	}
	switch iv := m.WalkForwardInterval; {
	case iv == nil:
		c.add(CodeMetricMissing, "walk_forward_interval", OpAtLeast, g.IntervalLevel, 0)
	case !finite(iv.Level) || !finite(iv.Lo) || !finite(iv.Hi) || iv.Lo > iv.Hi:
		c.add(CodeMetricInvalid, "walk_forward_interval", OpAtLeast, g.IntervalLevel, 0)
	case math.Abs(iv.Level-g.IntervalLevel) > levelTolerance:
		c.add(CodeWalkForwardIntervalLevelMismatch, "walk_forward_interval.level", OpEqual, g.IntervalLevel, iv.Level)
	case haveH && h < iv.Lo:
		c.add(CodeHoldoutBelowWalkForwardInterval, "holdout_sharpe", OpAtLeast, iv.Lo, h)
	case haveH && h > iv.Hi:
		c.add(CodeHoldoutAboveWalkForwardInterval, "holdout_sharpe", OpAtMost, iv.Hi, h)
	}
	return c.result()
}
