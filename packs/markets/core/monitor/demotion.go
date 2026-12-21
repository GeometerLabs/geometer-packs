package monitor

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
)

// ErrMissingMonitor is returned by Recommend when a monitor result it needs
// was not supplied. A missing monitor is not a clean one: "none" only ever
// means every required monitor was checked and none of them fired.
var ErrMissingMonitor = errors.New("monitor: required monitor result missing")

// DemotionConfig sets the demotion rules' own thresholds. The drift and cost
// alarms they react to are configured with the monitors that raise them.
type DemotionConfig struct {
	// MaxUnresolvedBreakAge is how long a reconciliation break may stay
	// unresolved; a break open for longer (strictly) demotes the version. A
	// break holds new risk at its venue until it is resolved, so a long one is
	// a strategy that cannot trade.
	MaxUnresolvedBreakAge Duration `json:"max_unresolved_break_age"`
}

// Validate implements part of Thresholds.Validate.
func (c DemotionConfig) Validate() error {
	return check("demotion", rule{"max_unresolved_break_age", c.MaxUnresolvedBreakAge > 0, "positive"})
}

// Signals are the latest monitor results of one running version.
type Signals struct {
	// Mode is the version's current stage: runtime.Shadow, runtime.Paper or
	// runtime.Live.
	Mode runtime.Mode
	// AsOf is the time of the evaluation, against which break ages are
	// measured.
	AsOf time.Time
	// Breaks are the period's reconciliation breaks, resolved or not.
	Breaks []BreakRecord
	// Parity is required in shadow, the only stage where the recording must
	// equal a replay; it is ignored in paper and live, where fills (and so
	// the book, and so later decisions) legitimately differ.
	Parity *ParityReport
	// Drift and Costs are required in every stage.
	Drift *DriftReport
	Costs *CostReport
	// KillTransitions are the kill switch's transitions for this strategy
	// over the period.
	KillTransitions []risk.Transition
	// Tracking (the tracking band) and Scaling (the capital e-processes) are
	// required live, where capital is at stake. In paper Tracking is used
	// when supplied; Scaling applies to live only and is ignored elsewhere.
	Tracking *TrackingReport
	Scaling  *ScalingReport
}

// Recommendation is what the demotion rules advise. Reasons lists every rule
// that fired, demote reasons first, each tagged with the action it supports.
type Recommendation struct {
	Action  Action   `json:"action"`
	Reasons []Reason `json:"reasons"`
}

// Recommend applies the demotion rules with a fixed precedence: demote beats
// reduce_cap, which beats none.
//
// Demote on any of
//   - a reconciliation break unresolved for longer than the configured age;
//   - in shadow, a parity failure (an unexplained difference or a stale
//     explanation);
//   - a hard drift alarm: Sharpe below the hard quantile, a CUSUM alarm or a
//     drawdown beyond the hard multiple;
//   - an automatic kill-switch trip by the strategy drawdown limit;
//   - live, a crossing of the haircut e-process: the live mean return is
//     below the haircut share of the expected one, by evidence that stays
//     valid however often it is looked at.
//
// Reduce the cap on any soft drift alarm (Sharpe below the soft quantile,
// drawdown beyond the bootstrap band, volatility outside its band), any cost
// alarm, or any tracking alarm (P&L or slippage outside its conformal band
// too often, or the CUSUM of live-minus-expected P&L): the tracking band
// de-risks automatically. Otherwise none.
//
// It is a pure function of its arguments. It returns an error rather than
// "none" when a required monitor result is missing or the signals are
// inconsistent.
func Recommend(cfg DemotionConfig, s Signals) (Recommendation, error) {
	if err := cfg.Validate(); err != nil {
		return Recommendation{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	switch s.Mode {
	case runtime.Shadow, runtime.Paper, runtime.Live:
	default:
		return Recommendation{}, invalid("mode %q is not shadow, paper or live", s.Mode)
	}
	live := s.Mode == runtime.Live
	if s.Drift == nil || s.Costs == nil || (s.Mode == runtime.Shadow && s.Parity == nil) || (live && (s.Tracking == nil || s.Scaling == nil)) {
		var missing []string
		if s.Drift == nil {
			missing = append(missing, "drift")
		}
		if s.Costs == nil {
			missing = append(missing, "costs")
		}
		if s.Mode == runtime.Shadow && s.Parity == nil {
			missing = append(missing, "parity")
		}
		if live && s.Tracking == nil {
			missing = append(missing, "tracking")
		}
		if live && s.Scaling == nil {
			missing = append(missing, "scaling")
		}
		return Recommendation{}, fmt.Errorf("%w: %s", ErrMissingMonitor, strings.Join(missing, ", "))
	}
	if _, err := SummarizeBreaks(s.Breaks, s.AsOf); err != nil {
		return Recommendation{}, err
	}

	out := Recommendation{Action: ActionNone, Reasons: []Reason{}}
	fire := func(r Reason, a Action) {
		r.Gate, r.Action = IDDemotion, a
		out.Reasons = append(out.Reasons, r)
		if a.rank() > out.Action.rank() {
			out.Action = a
		}
	}

	limit := cfg.MaxUnresolvedBreakAge.Std()
	for _, b := range s.Breaks {
		if !b.OpenAt(s.AsOf) {
			continue
		}
		if age := s.AsOf.Sub(b.DetectedAt); age > limit {
			fire(Reason{Code: CodeBreakUnresolvedTooLong, Metric: "reconciliation.unresolved_age_hours", Op: OpAtMost,
				Threshold: limit.Hours(), Observed: age.Hours(), Detail: b.Break.String()}, ActionDemote)
		}
	}
	if s.Mode == runtime.Shadow {
		if n := s.Parity.Unexplained + len(s.Parity.StaleExplanations); n > 0 {
			fire(Reason{Code: CodeParityFailureInShadow, Metric: "parity.unexplained_differences", Op: OpAtMost, Threshold: 0, Observed: float64(n)}, ActionDemote)
		}
	}
	for _, a := range s.Drift.Hard() {
		fire(a.Reason(IDDemotion), ActionDemote)
	}
	if k := SummarizeKillSwitch(s.KillTransitions); k.DrawdownTrips > 0 {
		fire(Reason{Code: CodeKillSwitchDrawdownTrip, Metric: "kill_switch.drawdown_trips", Op: OpAtMost, Threshold: 0, Observed: float64(k.DrawdownTrips)}, ActionDemote)
	}
	if live && s.Scaling.HaircutCrossed {
		fire(Reason{Code: CodeScalingHaircutCrossed, Metric: "scaling.haircut_crossings", Op: OpAtMost, Threshold: 0,
			Observed: float64(s.Scaling.State.Haircut.Crossings), Detail: fmt.Sprintf("first on live day %d", s.Scaling.HaircutCrossedOn)}, ActionDemote)
	}

	for _, a := range s.Drift.Soft() {
		fire(a.Reason(IDDemotion), ActionReduceCap)
	}
	if n := len(s.Costs.Alarms); n > 0 {
		scopes := make([]string, n)
		for i, a := range s.Costs.Alarms {
			scopes[i] = a.Scope
		}
		fire(Reason{Code: CodeCostAlarm, Metric: "costs.alarms", Op: OpAtMost, Threshold: 0, Observed: float64(n), Detail: strings.Join(scopes, ", ")}, ActionReduceCap)
	}
	if s.Tracking != nil && s.Mode != runtime.Shadow {
		for _, a := range s.Tracking.Alarms {
			fire(a.Reason(IDDemotion), ActionReduceCap)
		}
	}
	return out, nil
}
