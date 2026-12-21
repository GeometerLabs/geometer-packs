package monitor

import (
	"errors"
	"fmt"
	"math"
)

// ErrInvalidInput is wrapped by every error caused by malformed, inconsistent
// or non-finite input to a monitor function.
var ErrInvalidInput = errors.New("monitor: invalid input")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func allFinite(xs []float64) bool {
	for _, x := range xs {
		if !finite(x) {
			return false
		}
	}
	return true
}

// GateID names a promotion gate or the demotion rules. The wire form is the
// same string type as validation/gates.ID, so one registry column can hold
// the gates G1 to G5 and the stage gates G6 to G8.
type GateID string

// Gate identifiers.
const (
	IDG6 GateID = "G6" // shadow
	IDG7 GateID = "G7" // paper
	IDG8 GateID = "G8" // live at a capital cap
	// IDDemotion marks reasons produced by the demotion rules.
	IDDemotion GateID = "demotion"
)

// Code identifies why a gate failed or a rule fired. Codes are stable,
// machine-readable strings suitable for storage and dashboards. Add a code;
// never rename one.
type Code string

// Reason codes shared by every evaluator.
const (
	// CodeMetricMissing: evidence the gate needs was not supplied, or a check
	// that had to be evaluated was not.
	CodeMetricMissing Code = "metric_missing"
	// CodeMetricInvalid: supplied evidence is not finite or is inconsistent.
	CodeMetricInvalid Code = "metric_invalid"
	// CodeConfigInvalid: the gate's own thresholds fail validation.
	CodeConfigInvalid Code = "config_invalid"
)

// Drift alarm codes. They name the check that fired, and are used both by
// the stage gates (any alarm fails) and by the demotion rules (the severity
// decides the action).
const (
	CodeDriftSharpeBelowBand       Code = "drift_sharpe_below_band"
	CodeDriftCUSUM                 Code = "drift_cusum_alarm"
	CodeDriftDrawdownBeyondHard    Code = "drift_drawdown_beyond_hard_limit"
	CodeDriftDrawdownBeyondSoft    Code = "drift_drawdown_beyond_bootstrap_band"
	CodeDriftVolatilityOutsideBand Code = "drift_volatility_outside_band"
)

// Stage gate codes.
const (
	CodeDaysBelowMinimum                Code = "days_below_minimum"
	CodeBreaksAboveMaximum              Code = "breaks_above_maximum"
	CodeUnresolvedBreaksAboveMaximum    Code = "unresolved_breaks_above_maximum"
	CodeParityDifferencesAboveMaximum   Code = "parity_unexplained_differences_above_maximum"
	CodeDriftAlarmsAboveMaximum         Code = "drift_alarms_above_maximum"
	CodeCostFillsBelowMinimum           Code = "cost_fills_below_minimum"
	CodeCostUnpricedFillsAboveMaximum   Code = "cost_unpriced_fills_above_maximum"
	CodeCostMeanExcessAboveMaximum      Code = "cost_mean_excess_above_maximum"
	CodeCostAlarmsAboveMaximum          Code = "cost_alarms_above_maximum"
	CodeKillTripsAboveMaximum           Code = "kill_switch_trips_above_maximum"
	CodeCalibrationMatchedBelowMinimum  Code = "calibration_matched_orders_below_minimum"
	CodeCalibrationMatchShareBelowMin   Code = "calibration_match_share_below_minimum"
	CodeCalibrationAdversePriceAboveMax Code = "calibration_adverse_price_above_maximum"
	CodeCalibrationSizeRatioAboveMax    Code = "calibration_size_ratio_deviation_above_maximum"
	CodeLiveSharpeLevelMismatch         Code = "live_sharpe_interval_level_mismatch"
	CodeLiveSharpeBelowEvaluationBound  Code = "live_sharpe_interval_below_evaluation_bound"
)

// Execution fidelity codes (G6, G7): too few paired orders to judge, or a
// paired difference not shown equivalent to zero within its margin.
const (
	CodeFidelityOrdersBelowMinimum        Code = "fidelity_paired_orders_below_minimum"
	CodeFidelityMissedTradesNotEquivalent Code = "fidelity_missed_trades_not_equivalent"
	CodeFidelityFillRateNotEquivalent     Code = "fidelity_fill_rate_not_equivalent"
	CodeFidelitySlippageNotEquivalent     Code = "fidelity_slippage_not_equivalent"
	CodeFidelityLatencyNotEquivalent      Code = "fidelity_latency_not_equivalent"
)

// CodeRegimesBelowMinimum (G7): the paper record has seen fewer market
// regimes than required. It asks for a longer record, not a verdict.
const CodeRegimesBelowMinimum Code = "paper_regimes_below_minimum"

// Tracking band codes (G8 and the demotion rules). The alarm codes name the
// check that fired; the gate's own code counts them.
const (
	CodeTrackingPnLOutsideBand      Code = "tracking_pnl_outside_band"
	CodeTrackingSlippageOutsideBand Code = "tracking_slippage_outside_band"
	CodeTrackingCUSUM               Code = "tracking_cusum_alarm"
	CodeTrackingAlarmsAboveMaximum  Code = "tracking_alarms_above_maximum"
)

// Capital scaling codes (G8 and the demotion rules).
const (
	// CodeScalingDoublingNotEarned: the growth e-process has not crossed more
	// often than the cap has been raised, so no doubling is due. It asks the
	// version to keep running at its cap, not to stop.
	CodeScalingDoublingNotEarned Code = "scaling_doubling_not_earned"
	// CodeScalingHaircutCrossed: the haircut e-process crossed: the live mean
	// is below the haircut share of the expected mean, with evidence valid
	// under daily looks.
	CodeScalingHaircutCrossed Code = "scaling_haircut_eprocess_crossed"
)

// extendCode reports the codes that ask for a longer record rather than say
// something is wrong: a result whose every reason has one of them is an
// extension (Result.Extend).
func extendCode(c Code) bool {
	switch c {
	case CodeDaysBelowMinimum, CodeCostFillsBelowMinimum, CodeCalibrationMatchedBelowMinimum,
		CodeFidelityOrdersBelowMinimum, CodeRegimesBelowMinimum, CodeScalingDoublingNotEarned:
		return true
	}
	return false
}

// Demotion codes (the drift codes above are reused for drift triggers).
const (
	CodeBreakUnresolvedTooLong Code = "reconciliation_break_unresolved_too_long"
	CodeParityFailureInShadow  Code = "parity_failure_in_shadow"
	CodeKillSwitchDrawdownTrip Code = "kill_switch_drawdown_trip"
	CodeCostAlarm              Code = "cost_alarm"
)

// Op is the comparison the observed value failed to satisfy: the requirement
// reads "observed Op threshold". The words and their JSON form are those of
// validation/gates.Op.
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

// Action is what the demotion rules recommend.
type Action string

// Actions, in increasing severity.
const (
	ActionNone      Action = "none"
	ActionReduceCap Action = "reduce_cap"
	ActionDemote    Action = "demote"
)

func (a Action) rank() int {
	switch a {
	case ActionDemote:
		return 2
	case ActionReduceCap:
		return 1
	}
	return 0
}

// Reason explains one unmet requirement or one fired rule. Its JSON form
// extends validation/gates.Reason: the first seven fields are identical, and
// Action is present only on demotion reasons.
type Reason struct {
	Gate GateID `json:"gate"`
	Code Code   `json:"code"`
	// Metric is the evidence field (or sub-field) that was compared.
	Metric string `json:"metric"`
	// Op, Threshold and Observed state the requirement "observed Op threshold"
	// that was not met. For CodeMetricMissing and CodeMetricInvalid, Observed
	// is 0 and the requirement is the one that could not be checked.
	Op        Op      `json:"op"`
	Threshold float64 `json:"threshold"`
	Observed  float64 `json:"observed"`
	// Detail carries free text where a number cannot say it: the configuration
	// error of CodeConfigInvalid, or the name of the instrument or break.
	Detail string `json:"detail,omitempty"`
	// Action is the action this reason supports; set by the demotion rules only.
	Action Action `json:"action,omitempty"`
}

// String is a one-line human-readable form of the reason.
func (r Reason) String() string {
	switch r.Code {
	case CodeMetricMissing:
		return fmt.Sprintf("%s: %s: %s not supplied (needs %s %g)", r.Gate, r.Code, r.Metric, r.Op.Symbol(), r.Threshold)
	case CodeMetricInvalid:
		return fmt.Sprintf("%s: %s: %s is not usable (needs %s %g)", r.Gate, r.Code, r.Metric, r.Op.Symbol(), r.Threshold)
	case CodeConfigInvalid:
		return fmt.Sprintf("%s: %s: %s", r.Gate, r.Code, r.Detail)
	}
	s := fmt.Sprintf("%s: %s: %s = %g, need %s %g", r.Gate, r.Code, r.Metric, r.Observed, r.Op.Symbol(), r.Threshold)
	if r.Detail != "" {
		s += " (" + r.Detail + ")"
	}
	return s
}

// Result is the outcome of evaluating one stage gate.
type Result struct {
	Gate   GateID `json:"gate"`
	Passed bool   `json:"passed"`
	// Extend is set on a result that did not pass only because the record is
	// not long or varied enough yet: too few days, fills, matched or paired
	// orders, or regimes, or (G8) no capital doubling earned. The stage keeps
	// running and is judged again; nothing is wrong. A result with any other
	// reason is not an extension, whatever else it lists.
	Extend bool `json:"extend,omitempty"`
	// Reasons lists every unmet requirement, in a fixed order. It is empty
	// exactly when Passed is true.
	Reasons []Reason `json:"reasons"`
	// Waived lists requirements that were deliberately not applied, so that a
	// pass can be audited.
	Waived []string `json:"waived,omitempty"`
}

// checker accumulates the reasons of one evaluation.
type checker struct {
	gate    GateID
	reasons []Reason
	waived  []string
}

func (c *checker) add(code Code, metric string, op Op, threshold, observed float64) {
	c.reasons = append(c.reasons, Reason{Gate: c.gate, Code: code, Metric: metric, Op: op, Threshold: threshold, Observed: observed})
}

func (c *checker) addDetail(code Code, metric string, op Op, threshold, observed float64, detail string) {
	c.reasons = append(c.reasons, Reason{Gate: c.gate, Code: code, Metric: metric, Op: op, Threshold: threshold, Observed: observed, Detail: detail})
}

func (c *checker) missing(metric string, op Op, threshold float64) {
	c.add(CodeMetricMissing, metric, op, threshold, 0)
}

func (c *checker) invalid(metric string, op Op, threshold float64) {
	c.add(CodeMetricInvalid, metric, op, threshold, 0)
}

// countAtMost requires an observed count to be at most max.
func (c *checker) countAtMost(code Code, metric string, observed, max int) {
	if observed > max {
		c.add(code, metric, OpAtMost, float64(max), float64(observed))
	}
}

// atMost requires a finite observed value to be at most max; NaN fails.
func (c *checker) atMost(code Code, metric string, observed, max float64) {
	if !finite(observed) {
		c.invalid(metric, OpAtMost, max)
		return
	}
	if !(observed <= max) {
		c.add(code, metric, OpAtMost, max, observed)
	}
}

// atLeast requires a finite observed value to be at least min; NaN fails.
func (c *checker) atLeast(code Code, metric string, observed, min float64) {
	if !finite(observed) {
		c.invalid(metric, OpAtLeast, min)
		return
	}
	if !(observed >= min) {
		c.add(code, metric, OpAtLeast, min, observed)
	}
}

func (c *checker) result() Result {
	r := Result{Gate: c.gate, Passed: len(c.reasons) == 0, Reasons: c.reasons, Waived: c.waived}
	if r.Reasons == nil {
		r.Reasons = []Reason{}
	}
	r.Extend = !r.Passed
	for _, reason := range r.Reasons {
		if !extendCode(reason.Code) {
			r.Extend = false
		}
	}
	return r
}
