package monitor

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/risk"
)

// BreakRecord is a reconciliation break with the times the service saw it
// appear and clear. portfolio.Break itself carries no times.
type BreakRecord struct {
	Break      portfolio.Break `json:"break"`
	DetectedAt time.Time       `json:"detected_at"`
	// ResolvedAt is zero while the break is unresolved.
	ResolvedAt time.Time `json:"resolved_at,omitzero"`
}

// OpenAt reports whether the break was open at t: detected, and not resolved
// by then. A break resolved after t was still open at t.
func (b BreakRecord) OpenAt(t time.Time) bool {
	return !b.DetectedAt.After(t) && (b.ResolvedAt.IsZero() || b.ResolvedAt.After(t))
}

// Reconciliation counts a period's breaks.
type Reconciliation struct {
	// Breaks counts every break, resolved or not; Unresolved those still open
	// as of the summary time.
	Breaks     int `json:"breaks"`
	Unresolved int `json:"unresolved"`
	// LongestUnresolved is the age of the oldest unresolved break.
	LongestUnresolved Duration `json:"longest_unresolved"`
}

// SummarizeBreaks counts the breaks and the age of the oldest unresolved one
// as of asOf. A break needs a detection time, and cannot be resolved before
// it was detected or be detected after asOf. A break resolved after asOf was
// still unresolved at asOf and counts as such.
func SummarizeBreaks(records []BreakRecord, asOf time.Time) (Reconciliation, error) {
	var r Reconciliation
	for i, b := range records {
		switch {
		case b.DetectedAt.IsZero():
			return Reconciliation{}, invalid("break %d has no detection time", i)
		case !b.ResolvedAt.IsZero() && b.ResolvedAt.Before(b.DetectedAt):
			return Reconciliation{}, invalid("break %d was resolved before it was detected", i)
		case b.DetectedAt.After(asOf):
			return Reconciliation{}, invalid("break %d was detected after %s", i, stamp(asOf))
		}
		r.Breaks++
		if b.OpenAt(asOf) {
			r.Unresolved++
			if age := Duration(asOf.Sub(b.DetectedAt)); age > r.LongestUnresolved {
				r.LongestUnresolved = age
			}
		}
	}
	return r, nil
}

// KillSummary counts a period's automatic kill-switch trips. A trip is a
// risk.EventTrip transition: an automatic trigger that raised a hold only a
// human clears (strategy loss and drawdown limits, account limits). Holds
// that lift by themselves (disconnects, stale data), human engagements and
// re-arms are not trips.
type KillSummary struct {
	// NonManualTrips counts trips whose cause is not CauseManual.
	NonManualTrips int `json:"non_manual_trips"`
	// DrawdownTrips counts trips by the strategy drawdown limit.
	DrawdownTrips int `json:"drawdown_trips"`
}

// SummarizeKillSwitch counts trips among the kill switch's transitions.
func SummarizeKillSwitch(transitions []risk.Transition) KillSummary {
	var k KillSummary
	for _, t := range transitions {
		if t.Event != risk.EventTrip || t.Cause == risk.CauseManual {
			continue
		}
		k.NonManualTrips++
		if t.Cause == risk.CauseStrategyDrawdown {
			k.DrawdownTrips++
		}
	}
	return k
}

// Evidence is what the stage gates judge. Every section is a pointer: a nil
// section is missing evidence and fails the gate that needs it, never passes
// by default.
type Evidence struct {
	// Days is the number of UTC days of running record behind the evidence.
	// The drift report's and the live Sharpe interval's own days (the number
	// of daily returns they were computed on) must reach the gate's minimum
	// too.
	Days           *int            `json:"days,omitempty"`
	Reconciliation *Reconciliation `json:"reconciliation,omitempty"`
	Parity         *ParityReport   `json:"parity,omitempty"`
	Drift          *DriftReport    `json:"drift,omitempty"`
	Costs          *CostReport     `json:"costs,omitempty"`
	KillSwitch     *KillSummary    `json:"kill_switch,omitempty"`
	// Calibration compares paper fills with shadow fills (G7).
	Calibration *CalibrationReport `json:"calibration,omitempty"`
	// LiveSharpe is the confidence interval of the live Sharpe ratio and
	// EvaluationSharpeLowerBound the evaluation's lower bound on the Sharpe
	// ratio, in the same annualisation (G8).
	LiveSharpe                 *SharpeCI `json:"live_sharpe,omitempty"`
	EvaluationSharpeLowerBound *float64  `json:"evaluation_sharpe_lower_bound,omitempty"`
	// Fidelity pairs the run's execution with the model's, order by order
	// (G6, G7).
	Fidelity *FidelityReport `json:"fidelity,omitempty"`
	// Regimes counts the record's days per market regime (G7).
	Regimes *RegimeCoverage `json:"regimes,omitempty"`
	// Tracking is the tracking band against expected P&L and slippage, and
	// Scaling the e-processes behind capital scaling (G8).
	Tracking *TrackingReport `json:"tracking,omitempty"`
	Scaling  *ScalingReport  `json:"scaling,omitempty"`
	// Power is the record's Sharpe test seen as a test with a power and a
	// size, with the minimum track record length and P(real | pass)
	// (StagePower, upgrade V5). It is reported, never judged: no gate reads
	// it, so unlike every other section a missing one fails nothing.
	Power *PowerReport `json:"power,omitempty"`
}

// Gate is one configured stage gate.
type Gate interface {
	ID() GateID
	Validate() error
	Evaluate(Evidence) Result
}

// Evaluate checks the evidence against g. A gate whose own configuration is
// invalid fails with CodeConfigInvalid rather than being evaluated.
func Evaluate(g Gate, e Evidence) Result {
	if err := g.Validate(); err != nil {
		return Result{Gate: g.ID(), Reasons: []Reason{{Gate: g.ID(), Code: CodeConfigInvalid, Metric: "config", Detail: err.Error()}}}
	}
	return g.Evaluate(e)
}

// G6 holds the shadow-gate thresholds. Shadow runs the real runtime on the
// live feed against the simulated venue, so it must equal a backtest replay,
// stay reconciled and unalarmed, and keep its costs consistent with the
// simulated cost model that produced them.
type G6 struct {
	// MinDays is the fewest days of shadow record.
	MinDays int `json:"min_days"`
	// MaxBreaks is the most reconciliation breaks, resolved or not.
	MaxBreaks int `json:"max_breaks"`
	// MaxUnexplainedDifferences is the most parity differences with no
	// explanation (stale explanations count as differences).
	MaxUnexplainedDifferences int `json:"max_unexplained_differences"`
	// MaxDriftAlarms is the most drift alarms, soft or hard.
	MaxDriftAlarms int `json:"max_drift_alarms"`
	// MinFills, MaxUnpricedFills, MaxMeanExcessBPS and MaxCostAlarms judge the
	// cost analysis: enough priced fills, none (beyond the maximum) unpriced,
	// the mean excess cost over the model at most this many basis points, and
	// no cost alarm.
	MinFills         int     `json:"min_fills"`
	MaxUnpricedFills int     `json:"max_unpriced_fills"`
	MaxMeanExcessBPS float64 `json:"max_mean_excess_bps"`
	MaxCostAlarms    int     `json:"max_cost_alarms"`
	// MaxNonManualKillTrips is the most automatic kill-switch trips.
	MaxNonManualKillTrips int `json:"max_non_manual_kill_trips"`
	// Execution fidelity against the backtest replay (ExecutionFidelity): at
	// least MinFidelityOrders paired orders, and each paired difference
	// (missed trades, fill rate, slippage, latency) equivalent to zero within
	// its margin by the two one-sided tests at level FidelityAlpha. There is
	// no Sharpe criterion: 14 days cannot tell a Sharpe ratio of 1 from 0.
	MinFidelityOrders  int      `json:"min_fidelity_orders"`
	FidelityAlpha      float64  `json:"fidelity_alpha"`
	SlippageMarginBPS  float64  `json:"slippage_margin_bps"`
	FillRateMargin     float64  `json:"fill_rate_margin"`
	LatencyMargin      Duration `json:"latency_margin"`
	MissedTradesMargin float64  `json:"missed_trades_margin"`
}

// G7 holds the paper-gate thresholds. Paper trades on a venue's testnet, so
// realised costs are real observations and the simulated fill model can be
// calibrated against them.
type G7 struct {
	MinDays int `json:"min_days"`
	// MaxUnresolvedBreaks is the most breaks still open.
	MaxUnresolvedBreaks int `json:"max_unresolved_breaks"`
	MaxDriftAlarms      int `json:"max_drift_alarms"`
	MinFills            int `json:"min_fills"`
	MaxUnpricedFills    int `json:"max_unpriced_fills"`
	// MaxMeanExcessBPS is how far realised costs may run above the model.
	MaxMeanExcessBPS float64 `json:"max_mean_excess_bps"`
	MaxCostAlarms    int     `json:"max_cost_alarms"`
	// Calibration of paper fills against shadow fills for the same decisions:
	// at least MinMatchedOrders orders filled in both runs, at least
	// MinMatchShare of the shadow-filled orders also filled in paper, the mean
	// adverse price difference at most MaxMeanAdversePriceBPS, and the mean
	// size ratio within MaxSizeRatioDeviation of 1.
	MinMatchedOrders       int     `json:"min_matched_orders"`
	MinMatchShare          float64 `json:"min_match_share"`
	MaxMeanAdversePriceBPS float64 `json:"max_mean_adverse_price_bps"`
	MaxSizeRatioDeviation  float64 `json:"max_size_ratio_deviation"`
	// Execution fidelity against the model of the same decisions, as in G6
	// but with paper's wider margins: real fills differ from simulated ones.
	MinFidelityOrders  int      `json:"min_fidelity_orders"`
	FidelityAlpha      float64  `json:"fidelity_alpha"`
	SlippageMarginBPS  float64  `json:"slippage_margin_bps"`
	FillRateMargin     float64  `json:"fill_rate_margin"`
	LatencyMargin      Duration `json:"latency_margin"`
	MissedTradesMargin float64  `json:"missed_trades_margin"`
	// MinRegimes is how many market regimes the paper record must have seen,
	// each on at least MinRegimeDays days. Fewer extends paper (an extend
	// result), it does not fail it: a record from one kind of market says
	// nothing about the others. The labels are the caller's; the stage-gate
	// producer gives regimes/2's trend (bull, bear, chop) crossed with the
	// funding sign.
	MinRegimes    int `json:"min_regimes"`
	MinRegimeDays int `json:"min_regime_days"`
}

// G8 holds the live-at-a-cap gate thresholds.
type G8 struct {
	MinDays          int     `json:"min_days"`
	MaxBreaks        int     `json:"max_breaks"`
	MaxDriftAlarms   int     `json:"max_drift_alarms"`
	MinFills         int     `json:"min_fills"`
	MaxUnpricedFills int     `json:"max_unpriced_fills"`
	MaxMeanExcessBPS float64 `json:"max_mean_excess_bps"`
	MaxCostAlarms    int     `json:"max_cost_alarms"`
	// LiveSharpeLevel is the two-sided level of the live Sharpe interval.
	LiveSharpeLevel float64 `json:"live_sharpe_level"`
	// MaxTrackingAlarms is the most tracking alarms (P&L band, slippage band,
	// CUSUM of live-minus-expected P&L). The P&L band must have judged at
	// least MinDays days: "eight weeks inside the conformal bands".
	MaxTrackingAlarms int `json:"max_tracking_alarms"`
}

func nonNeg(xs ...int) bool {
	for _, x := range xs {
		if x < 0 {
			return false
		}
	}
	return true
}

// Validate implements Gate.
func (g G6) Validate() error {
	return errors.Join(check("g6",
		rule{"min_days", g.MinDays >= 1, "at least 1"},
		rule{"max_*", nonNeg(g.MaxBreaks, g.MaxUnexplainedDifferences, g.MaxDriftAlarms, g.MaxUnpricedFills, g.MaxCostAlarms, g.MaxNonManualKillTrips), "not negative"},
		rule{"min_fills", g.MinFills >= 1, "at least 1"},
		rule{"max_mean_excess_bps", finite(g.MaxMeanExcessBPS), "finite"},
	), g.margins().validate("g6"))
}

// Validate implements Gate.
func (g G7) Validate() error {
	return errors.Join(check("g7",
		rule{"min_days", g.MinDays >= 1, "at least 1"},
		rule{"max_*", nonNeg(g.MaxUnresolvedBreaks, g.MaxDriftAlarms, g.MaxUnpricedFills, g.MaxCostAlarms), "not negative"},
		rule{"min_fills", g.MinFills >= 1, "at least 1"},
		rule{"max_mean_excess_bps", finite(g.MaxMeanExcessBPS), "finite"},
		rule{"min_matched_orders", g.MinMatchedOrders >= 1, "at least 1"},
		rule{"min_match_share", finite(g.MinMatchShare) && inHalfOpenLo(g.MinMatchShare, 0, 1), "in (0, 1]"},
		rule{"max_mean_adverse_price_bps", finite(g.MaxMeanAdversePriceBPS), "finite"},
		rule{"max_size_ratio_deviation", finite(g.MaxSizeRatioDeviation) && inHalfOpenHi(g.MaxSizeRatioDeviation, 0, 1), "in [0, 1)"},
		rule{"min_regimes", g.MinRegimes >= 1, "at least 1"},
		rule{"min_regime_days", g.MinRegimeDays >= 1, "at least 1"},
	), g.margins().validate("g7"))
}

// Validate implements Gate.
func (g G8) Validate() error {
	return check("g8",
		rule{"min_days", g.MinDays >= 1, "at least 1"},
		rule{"max_*", nonNeg(g.MaxBreaks, g.MaxDriftAlarms, g.MaxUnpricedFills, g.MaxCostAlarms, g.MaxTrackingAlarms), "not negative"},
		rule{"min_fills", g.MinFills >= 1, "at least 1"},
		rule{"max_mean_excess_bps", finite(g.MaxMeanExcessBPS), "finite"},
		rule{"live_sharpe_level", finite(g.LiveSharpeLevel) && inOpen(g.LiveSharpeLevel, 0, 1), "in (0, 1)"},
	)
}

func (g G6) margins() FidelityMargins {
	return FidelityMargins{MinPairedOrders: g.MinFidelityOrders, Alpha: g.FidelityAlpha, SlippageBPS: g.SlippageMarginBPS,
		FillRate: g.FillRateMargin, Latency: g.LatencyMargin.Std(), MissedTradesShare: g.MissedTradesMargin}
}

func (g G7) margins() FidelityMargins {
	return FidelityMargins{MinPairedOrders: g.MinFidelityOrders, Alpha: g.FidelityAlpha, SlippageBPS: g.SlippageMarginBPS,
		FillRate: g.FillRateMargin, Latency: g.LatencyMargin.Std(), MissedTradesShare: g.MissedTradesMargin}
}

// ID implements Gate.
func (G6) ID() GateID { return IDG6 }

// ID implements Gate.
func (G7) ID() GateID { return IDG7 }

// ID implements Gate.
func (G8) ID() GateID { return IDG8 }

// Evaluate implements Gate. Shadow passes when it has at least MinDays days,
// no more than MaxBreaks reconciliation breaks, parity with a backtest replay
// (at most MaxUnexplainedDifferences unexplained differences), no more than
// MaxDriftAlarms drift alarms, costs within the band of the model, and no
// more than MaxNonManualKillTrips automatic kill-switch trips.
//
// In shadow the "model" is the simulated cost model that priced the fills, so
// the cost check establishes internal consistency only; the result records
// that as waived (WaivedIndependentCosts).
//
// Execution fidelity is judged by equivalence tests against the replay. They
// are judged once, on the first evaluation whose record reaches every minimum
// (days, fills, paired orders); before that the result is an extension and
// the tests wait (WaivedFidelityUntilFullRecord).
func (g G6) Evaluate(e Evidence) Result {
	c := checker{gate: IDG6, waived: []string{WaivedIndependentCosts}}
	c.days(e, g.MinDays)
	if e.Reconciliation == nil {
		c.missing("reconciliation.breaks", OpAtMost, float64(g.MaxBreaks))
	} else {
		c.countAtMost(CodeBreaksAboveMaximum, "reconciliation.breaks", e.Reconciliation.Breaks, g.MaxBreaks)
	}
	c.parity(e, g.MaxUnexplainedDifferences)
	c.drift(e, g.MinDays, g.MaxDriftAlarms)
	c.costs(e, g.MinFills, g.MaxUnpricedFills, g.MaxMeanExcessBPS, g.MaxCostAlarms)
	if e.KillSwitch == nil {
		c.missing("kill_switch.non_manual_trips", OpAtMost, float64(g.MaxNonManualKillTrips))
	} else {
		c.countAtMost(CodeKillTripsAboveMaximum, "kill_switch.non_manual_trips", e.KillSwitch.NonManualTrips, g.MaxNonManualKillTrips)
	}
	c.fidelity(e, g.margins(), recordFull(e, g.MinDays, g.MinFills, g.MinFidelityOrders))
	return c.result()
}

// recordFull reports whether the record reaches the minimums a stage gate
// counts in days, fills and paired orders. Sections that are missing do not
// count as short: they fail the gate on their own.
func recordFull(e Evidence, minDays, minFills, minPaired int) bool {
	switch {
	case e.Days != nil && *e.Days < minDays,
		e.Drift != nil && e.Drift.Days < minDays,
		e.Costs != nil && e.Costs.Fills < minFills,
		e.Fidelity != nil && e.Fidelity.Paired < minPaired:
		return false
	}
	return true
}

// WaivedIndependentCosts is recorded on a G6 result: shadow costs are judged
// against the simulated model that produced them.
const WaivedIndependentCosts = "costs_against_independent_model"

// Evaluate implements Gate. Paper passes when it has at least MinDays days,
// no more than MaxUnresolvedBreaks unresolved breaks, no more than
// MaxDriftAlarms drift alarms, realised costs within the band of the model,
// a fill model calibrated against shadow within tolerance, execution
// equivalent to the model's within the margins (judged once, on the first
// full record, as in G6), and a record that has seen at least MinRegimes
// market regimes. A record that is only short (of days, fills, orders or
// regimes) is an extension: paper runs on.
func (g G7) Evaluate(e Evidence) Result {
	c := checker{gate: IDG7}
	c.days(e, g.MinDays)
	if e.Reconciliation == nil {
		c.missing("reconciliation.unresolved", OpAtMost, float64(g.MaxUnresolvedBreaks))
	} else {
		c.countAtMost(CodeUnresolvedBreaksAboveMaximum, "reconciliation.unresolved", e.Reconciliation.Unresolved, g.MaxUnresolvedBreaks)
	}
	c.drift(e, g.MinDays, g.MaxDriftAlarms)
	c.costs(e, g.MinFills, g.MaxUnpricedFills, g.MaxMeanExcessBPS, g.MaxCostAlarms)
	if cal := e.Calibration; cal == nil {
		c.missing("calibration", OpAtLeast, g.MinMatchShare)
	} else {
		if cal.Matched < g.MinMatchedOrders {
			c.add(CodeCalibrationMatchedBelowMinimum, "calibration.matched", OpAtLeast, float64(g.MinMatchedOrders), float64(cal.Matched))
		}
		c.atLeast(CodeCalibrationMatchShareBelowMin, "calibration.match_share", cal.MatchShare, g.MinMatchShare)
		c.atMost(CodeCalibrationAdversePriceAboveMax, "calibration.mean_adverse_price_bps", cal.MeanAdversePriceBPS, g.MaxMeanAdversePriceBPS)
		c.atMost(CodeCalibrationSizeRatioAboveMax, "calibration.size_ratio_deviation", cal.SizeRatioDeviation, g.MaxSizeRatioDeviation)
	}
	full := recordFull(e, g.MinDays, g.MinFills, g.MinFidelityOrders) &&
		(e.Calibration == nil || e.Calibration.Matched >= g.MinMatchedOrders) &&
		(e.Regimes == nil || e.Regimes.Seen(g.MinRegimeDays) >= g.MinRegimes)
	c.fidelity(e, g.margins(), full)
	if r := e.Regimes; r == nil {
		c.missing("regimes.seen", OpAtLeast, float64(g.MinRegimes))
	} else if seen := r.Seen(g.MinRegimeDays); seen < g.MinRegimes {
		c.addDetail(CodeRegimesBelowMinimum, "regimes.seen", OpAtLeast, float64(g.MinRegimes), float64(seen),
			fmt.Sprintf("regimes with at least %d days (%s)", g.MinRegimeDays, r.Version))
	}
	return c.result()
}

// Evaluate implements Gate. Live at a cap passes when it has at least MinDays
// days, no more than MaxBreaks breaks, no more than MaxDriftAlarms drift
// alarms, costs within the band of the model, and a live Sharpe interval, at
// level LiveSharpeLevel, whose upper end is not below the evaluation's lower
// bound: live results significantly worse than the evaluation allowed fail.
// An interval wholly above the bound is not excluded in the sense that
// matters, so it passes.
//
// It also requires the live record inside its tracking band (no tracking
// alarm, with the P&L band judged on at least MinDays days), the haircut
// e-process never to have crossed, and the growth e-process to have earned a
// doubling of the capital cap not yet used: a pass is what a human approves a
// doubling on. A result short only of days or of an earned doubling is an
// extension: the version keeps running at its cap (see EvaluateAtCap).
func (g G8) Evaluate(e Evidence) Result { return g.evaluate(e, true) }

func (g G8) evaluate(e Evidence, requireDoubling bool) Result {
	c := checker{gate: IDG8}
	if !requireDoubling {
		c.waived = []string{WaivedCapitalDoubling}
	}
	c.days(e, g.MinDays)
	if e.Reconciliation == nil {
		c.missing("reconciliation.breaks", OpAtMost, float64(g.MaxBreaks))
	} else {
		c.countAtMost(CodeBreaksAboveMaximum, "reconciliation.breaks", e.Reconciliation.Breaks, g.MaxBreaks)
	}
	c.drift(e, g.MinDays, g.MaxDriftAlarms)
	c.costs(e, g.MinFills, g.MaxUnpricedFills, g.MaxMeanExcessBPS, g.MaxCostAlarms)
	if iv := e.LiveSharpe; iv != nil && iv.Days < g.MinDays {
		c.add(CodeDaysBelowMinimum, "live_sharpe.days", OpAtLeast, float64(g.MinDays), float64(iv.Days))
	}
	switch iv, bound := e.LiveSharpe, e.EvaluationSharpeLowerBound; {
	case iv == nil:
		c.missing("live_sharpe", OpAtLeast, 0)
	case bound == nil:
		c.missing("evaluation_sharpe_lower_bound", OpAtLeast, 0)
	case !finite(*bound):
		c.invalid("evaluation_sharpe_lower_bound", OpAtLeast, 0)
	case !finite(iv.Lo) || !finite(iv.Hi) || !finite(iv.Level) || iv.Lo > iv.Hi:
		c.invalid("live_sharpe", OpAtLeast, *bound)
	case levelMismatch(iv.Level, g.LiveSharpeLevel):
		c.add(CodeLiveSharpeLevelMismatch, "live_sharpe.level", OpEqual, g.LiveSharpeLevel, iv.Level)
	case iv.Hi < *bound:
		c.add(CodeLiveSharpeBelowEvaluationBound, "live_sharpe.hi", OpAtLeast, *bound, iv.Hi)
	}
	c.tracking(e, g.MinDays, g.MaxTrackingAlarms)
	c.scaling(e, g.MinDays, requireDoubling)
	return c.result()
}

// WaivedCapitalDoubling is recorded on a G8 result from EvaluateAtCap: the
// e-process's permission to double the cap was not asked for.
const WaivedCapitalDoubling = "capital_doubling_earned"

// EvaluateAtCap judges whether the live version may keep running at its
// current cap: everything Evaluate checks except that a capital doubling is
// earned, which is recorded as waived. It is the milestone M9 exit test: a
// pass on at least eight weeks of live record is "eight weeks of execution
// fidelity inside the conformal bands", while the cap grows only through
// Evaluate, as the e-process allows.
func (g G8) EvaluateAtCap(e Evidence) Result {
	if err := g.Validate(); err != nil {
		return Result{Gate: IDG8, Reasons: []Reason{{Gate: IDG8, Code: CodeConfigInvalid, Metric: "config", Detail: err.Error()}}}
	}
	return g.evaluate(e, false)
}

// tracking requires a tracking report whose P&L band judged at least minDays
// days and whose slippage band judged any, with at most maxAlarms alarms.
// When there are more, one reason gives the count and one more each alarm.
func (c *checker) tracking(e Evidence, minDays, maxAlarms int) {
	t := e.Tracking
	if t == nil {
		c.missing("tracking.alarms", OpAtMost, float64(maxAlarms))
		return
	}
	if t.PnL.Judged < minDays {
		c.add(CodeDaysBelowMinimum, "tracking.pnl.judged", OpAtLeast, float64(minDays), float64(t.PnL.Judged))
	}
	if t.Slippage.Judged < 1 {
		c.add(CodeDaysBelowMinimum, "tracking.slippage.judged", OpAtLeast, 1, float64(t.Slippage.Judged))
	}
	if len(t.Alarms) > maxAlarms {
		c.add(CodeTrackingAlarmsAboveMaximum, "tracking.alarms", OpAtMost, float64(maxAlarms), float64(len(t.Alarms)))
		for _, a := range t.Alarms {
			c.reasons = append(c.reasons, a.Reason(c.gate))
		}
	}
}

// scaling requires a scaling report over at least minDays live days whose
// haircut e-process never crossed and, when requireDoubling is set, whose
// growth e-process has crossed more often than the cap has been raised.
func (c *checker) scaling(e Evidence, minDays int, requireDoubling bool) {
	s := e.Scaling
	if s == nil {
		c.missing("scaling.doublings_earned", OpGreater, 0)
		return
	}
	if s.DoublingsEarned < 0 || s.DoublingsUsed < 0 || s.DoublingAllowed != (s.DoublingsEarned > s.DoublingsUsed) ||
		s.HaircutCrossed != (s.State.Haircut.Crossings > 0) {
		c.invalid("scaling.doublings_earned", OpGreater, float64(s.DoublingsUsed))
		return
	}
	if s.Days < minDays {
		c.add(CodeDaysBelowMinimum, "scaling.days", OpAtLeast, float64(minDays), float64(s.Days))
	}
	if s.HaircutCrossed {
		c.addDetail(CodeScalingHaircutCrossed, "scaling.haircut_crossings", OpAtMost, 0, float64(s.State.Haircut.Crossings),
			fmt.Sprintf("first on live day %d", s.HaircutCrossedOn))
	}
	if requireDoubling && !s.DoublingAllowed {
		c.add(CodeScalingDoublingNotEarned, "scaling.doublings_earned", OpGreater, float64(s.DoublingsUsed), float64(s.DoublingsEarned))
	}
}

func levelMismatch(a, b float64) bool {
	d := a - b
	return d > 1e-9 || d < -1e-9
}

// days requires a stated number of days of record.
func (c *checker) days(e Evidence, min int) {
	switch {
	case e.Days == nil:
		c.missing("days", OpAtLeast, float64(min))
	case *e.Days < min:
		c.add(CodeDaysBelowMinimum, "days", OpAtLeast, float64(min), float64(*e.Days))
	}
}

// parity requires a clean parity report: unexplained differences and stale
// explanations together at most max.
func (c *checker) parity(e Evidence, max int) {
	if e.Parity == nil {
		c.missing("parity.unexplained_differences", OpAtMost, float64(max))
		return
	}
	n := e.Parity.Unexplained + len(e.Parity.StaleExplanations)
	if n > max {
		detail := ""
		if s := len(e.Parity.StaleExplanations); s > 0 {
			detail = fmt.Sprintf("%d unexplained, %d stale explanations", e.Parity.Unexplained, s)
		}
		c.addDetail(CodeParityDifferencesAboveMaximum, "parity.unexplained_differences", OpAtMost, float64(max), float64(n), detail)
	}
}

// drift requires a fully evaluated drift report, computed on at least minDays
// days of live record, with at most max alarms. When there are more, one reason
// gives the count and one more each alarm. The report's own days are checked
// as well as the evidence's, so a pass cannot rest on drift evidence from a
// shorter record than the gate demands.
func (c *checker) drift(e Evidence, minDays, max int) {
	d := e.Drift
	if d == nil {
		c.missing("drift.alarms", OpAtMost, float64(max))
		return
	}
	if d.Days < minDays {
		c.add(CodeDaysBelowMinimum, "drift.days", OpAtLeast, float64(minDays), float64(d.Days))
	}
	for _, m := range []struct {
		ok   bool
		name string
	}{{d.Sharpe.Evaluated, "drift.sharpe"}, {d.CUSUM.Evaluated, "drift.cusum"}, {d.Drawdown.Evaluated, "drift.drawdown"}, {d.Volatility.Evaluated, "drift.volatility"}} {
		if !m.ok {
			c.missing(m.name, OpAtMost, float64(max))
		}
	}
	if len(d.Alarms) > max {
		c.add(CodeDriftAlarmsAboveMaximum, "drift.alarms", OpAtMost, float64(max), float64(len(d.Alarms)))
		for _, a := range d.Alarms {
			c.reasons = append(c.reasons, a.Reason(c.gate))
		}
	}
}

// costs requires enough priced fills, at most maxUnpriced unpriced ones, a
// mean excess cost over the model within the band, and at most maxAlarms cost
// alarms.
func (c *checker) costs(e Evidence, minFills, maxUnpriced int, maxMean float64, maxAlarms int) {
	r := e.Costs
	if r == nil {
		c.missing("costs.mean_excess_bps", OpAtMost, maxMean)
		return
	}
	if r.Fills < minFills {
		c.add(CodeCostFillsBelowMinimum, "costs.fills", OpAtLeast, float64(minFills), float64(r.Fills))
	}
	c.countAtMost(CodeCostUnpricedFillsAboveMaximum, "costs.unpriced", len(r.Unpriced), maxUnpriced)
	if r.Fills > 0 {
		c.atMost(CodeCostMeanExcessAboveMaximum, "costs.mean_excess_bps", r.Overall.Excess.Mean, maxMean)
	}
	if len(r.Alarms) > maxAlarms {
		scopes := make([]string, len(r.Alarms))
		for i, a := range r.Alarms {
			scopes[i] = a.Scope
		}
		c.addDetail(CodeCostAlarmsAboveMaximum, "costs.alarms", OpAtMost, float64(maxAlarms), float64(len(r.Alarms)), strings.Join(scopes, ", "))
	}
}
