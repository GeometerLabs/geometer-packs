package monitor_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
)

func demotionCfg() monitor.DemotionConfig { return monitor.DefaultThresholds().Demotion }

// quiet returns signals with every monitor present and none fired.
func quiet(mode runtime.Mode) monitor.Signals {
	return monitor.Signals{
		Mode:     mode,
		AsOf:     t0.Add(100 * time.Hour),
		Drift:    &monitor.DriftReport{Days: 30, Alarms: []monitor.Alarm{}},
		Costs:    &monitor.CostReport{Alarms: []monitor.CostAlarm{}},
		Parity:   &monitor.ParityReport{Differences: []monitor.Difference{}},
		Tracking: &monitor.TrackingReport{Alarms: []monitor.Alarm{}},
		Scaling:  &monitor.ScalingReport{Steps: []monitor.ScalingStep{}},
	}
}

func driftAlarm(check monitor.Check, sev monitor.Severity, code monitor.Code) monitor.Alarm {
	return monitor.Alarm{Check: check, Severity: sev, Code: code, Metric: "m." + string(check), Op: monitor.OpAtMost, Threshold: 1, Observed: 2}
}

func openBreak(age time.Duration, asOf time.Time) monitor.BreakRecord {
	return monitor.BreakRecord{Break: portfolio.Break{Kind: portfolio.SizeMismatch, Venue: "nse", Instrument: idx, Book: d("1"), Statement: d("2")}, DetectedAt: asOf.Add(-age)}
}

func recommend(t *testing.T, s monitor.Signals) monitor.Recommendation {
	t.Helper()
	r, err := monitor.Recommend(demotionCfg(), s)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestRecommendNoneWhenEverythingIsQuiet(t *testing.T) {
	for _, mode := range []runtime.Mode{runtime.Shadow, runtime.Paper, runtime.Live} {
		r := recommend(t, quiet(mode))
		if r.Action != monitor.ActionNone || r.Reasons == nil || len(r.Reasons) != 0 {
			t.Fatalf("%s: recommendation = %+v", mode, r)
		}
	}
}

// The precedence table: each trigger on its own, and what it recommends.
func TestRecommendEachTriggerAlone(t *testing.T) {
	asOf := quiet(runtime.Live).AsOf
	hardSharpe := driftAlarm(monitor.CheckSharpeBand, monitor.SeverityHard, monitor.CodeDriftSharpeBelowBand)
	hardCUSUM := driftAlarm(monitor.CheckCUSUM, monitor.SeverityHard, monitor.CodeDriftCUSUM)
	hardDD := driftAlarm(monitor.CheckDrawdown, monitor.SeverityHard, monitor.CodeDriftDrawdownBeyondHard)
	softSharpe := driftAlarm(monitor.CheckSharpeBand, monitor.SeveritySoft, monitor.CodeDriftSharpeBelowBand)
	softDD := driftAlarm(monitor.CheckDrawdown, monitor.SeveritySoft, monitor.CodeDriftDrawdownBeyondSoft)
	softVol := driftAlarm(monitor.CheckVolatility, monitor.SeveritySoft, monitor.CodeDriftVolatilityOutsideBand)
	strategy := risk.StrategyScope("s1")

	tests := []struct {
		name string
		mode runtime.Mode
		mut  func(*monitor.Signals)
		want monitor.Action
		code monitor.Code
	}{
		// Demote.
		{"break open longer than the limit", runtime.Live, func(s *monitor.Signals) {
			s.Breaks = []monitor.BreakRecord{openBreak(4*time.Hour+time.Nanosecond, asOf)}
		}, monitor.ActionDemote, monitor.CodeBreakUnresolvedTooLong},
		{"parity failure in shadow", runtime.Shadow, func(s *monitor.Signals) { s.Parity.Unexplained = 1 }, monitor.ActionDemote, monitor.CodeParityFailureInShadow},
		{"stale parity explanation in shadow", runtime.Shadow, func(s *monitor.Signals) {
			s.Parity.StaleExplanations = []monitor.Explanation{{Kind: monitor.DiffFillMissing, Key: "x", Why: "y"}}
		}, monitor.ActionDemote, monitor.CodeParityFailureInShadow},
		{"hard Sharpe alarm", runtime.Live, func(s *monitor.Signals) { s.Drift.Alarms = []monitor.Alarm{hardSharpe} }, monitor.ActionDemote, monitor.CodeDriftSharpeBelowBand},
		{"CUSUM alarm", runtime.Paper, func(s *monitor.Signals) { s.Drift.Alarms = []monitor.Alarm{hardCUSUM} }, monitor.ActionDemote, monitor.CodeDriftCUSUM},
		{"drawdown beyond the multiple", runtime.Shadow, func(s *monitor.Signals) { s.Drift.Alarms = []monitor.Alarm{hardDD} }, monitor.ActionDemote, monitor.CodeDriftDrawdownBeyondHard},
		{"strategy drawdown trip", runtime.Live, func(s *monitor.Signals) {
			s.KillTransitions = []risk.Transition{transition(risk.EventTrip, risk.CauseStrategyDrawdown, strategy)}
		}, monitor.ActionDemote, monitor.CodeKillSwitchDrawdownTrip},

		// Reduce the cap.
		{"soft Sharpe alarm", runtime.Live, func(s *monitor.Signals) { s.Drift.Alarms = []monitor.Alarm{softSharpe} }, monitor.ActionReduceCap, monitor.CodeDriftSharpeBelowBand},
		{"soft drawdown alarm", runtime.Live, func(s *monitor.Signals) { s.Drift.Alarms = []monitor.Alarm{softDD} }, monitor.ActionReduceCap, monitor.CodeDriftDrawdownBeyondSoft},
		{"volatility outside the band", runtime.Paper, func(s *monitor.Signals) { s.Drift.Alarms = []monitor.Alarm{softVol} }, monitor.ActionReduceCap, monitor.CodeDriftVolatilityOutsideBand},
		{"cost alarm", runtime.Live, func(s *monitor.Signals) { s.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}} }, monitor.ActionReduceCap, monitor.CodeCostAlarm},

		// Nothing.
		{"break open exactly the limit", runtime.Live, func(s *monitor.Signals) { s.Breaks = []monitor.BreakRecord{openBreak(4*time.Hour, asOf)} }, monitor.ActionNone, ""},
		{"old break that was resolved", runtime.Live, func(s *monitor.Signals) {
			b := openBreak(50*time.Hour, asOf)
			b.ResolvedAt = asOf.Add(-time.Hour)
			s.Breaks = []monitor.BreakRecord{b}
		}, monitor.ActionNone, ""},
		{"parity failure in paper is ignored", runtime.Paper, func(s *monitor.Signals) { s.Parity.Unexplained = 9 }, monitor.ActionNone, ""},
		{"parity failure in live is ignored", runtime.Live, func(s *monitor.Signals) { s.Parity.Unexplained = 9 }, monitor.ActionNone, ""},
		{"parity needs not be supplied in paper", runtime.Paper, func(s *monitor.Signals) { s.Parity = nil }, monitor.ActionNone, ""},
		{"daily loss trip is not a drawdown trip", runtime.Live, func(s *monitor.Signals) {
			s.KillTransitions = []risk.Transition{transition(risk.EventTrip, risk.CauseStrategyDailyLoss, strategy)}
		}, monitor.ActionNone, ""},
		{"manual halt", runtime.Live, func(s *monitor.Signals) {
			s.KillTransitions = []risk.Transition{transition(risk.EventTrip, risk.CauseManual, strategy), transition(risk.EventEngage, risk.CauseManual, strategy)}
		}, monitor.ActionNone, ""},
		{"a hold that clears itself", runtime.Live, func(s *monitor.Signals) {
			s.KillTransitions = []risk.Transition{transition(risk.EventHold, risk.CauseDisconnected, risk.VenueScope("nse"))}
		}, monitor.ActionNone, ""},
		{"a drawdown limit that was only engaged and re-armed", runtime.Live, func(s *monitor.Signals) {
			s.KillTransitions = []risk.Transition{transition(risk.EventRearm, risk.CauseStrategyDrawdown, strategy)}
		}, monitor.ActionNone, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := quiet(tc.mode)
			tc.mut(&s)
			r := recommend(t, s)
			if r.Action != tc.want {
				t.Fatalf("action = %s, want %s (%+v)", r.Action, tc.want, r.Reasons)
			}
			if tc.want == monitor.ActionNone {
				if len(r.Reasons) != 0 {
					t.Fatalf("reasons = %+v", r.Reasons)
				}
				return
			}
			if len(r.Reasons) != 1 || r.Reasons[0].Code != tc.code {
				t.Fatalf("reasons = %+v, want one %s", r.Reasons, tc.code)
			}
			if r.Reasons[0].Gate != monitor.IDDemotion || r.Reasons[0].Action != tc.want {
				t.Fatalf("reason = %+v", r.Reasons[0])
			}
		})
	}
}

func TestRecommendBreakAgeReason(t *testing.T) {
	s := quiet(runtime.Live)
	s.Breaks = []monitor.BreakRecord{openBreak(6*time.Hour, s.AsOf), openBreak(5*time.Hour, s.AsOf), openBreak(time.Hour, s.AsOf)}
	r := recommend(t, s)
	// Both breaks over the limit fire, the one under it does not.
	if r.Action != monitor.ActionDemote || len(r.Reasons) != 2 {
		t.Fatalf("recommendation = %+v", r)
	}
	for i, hours := range []float64{6, 5} {
		got := r.Reasons[i]
		if got.Code != monitor.CodeBreakUnresolvedTooLong || got.Metric != "reconciliation.unresolved_age_hours" || got.Op != monitor.OpAtMost ||
			got.Threshold != 4 || got.Observed != hours || got.Detail != s.Breaks[i].Break.String() {
			t.Fatalf("reason %d = %+v", i, got)
		}
	}
	// A different limit moves the line.
	cfg := monitor.DemotionConfig{MaxUnresolvedBreakAge: monitor.Duration(5 * time.Hour)}
	r, err := monitor.Recommend(cfg, s)
	if err != nil || len(r.Reasons) != 1 || r.Reasons[0].Observed != 6 {
		t.Fatalf("recommendation with a 5h limit = %+v, %v", r, err)
	}
	// A break resolved after the evaluation was open at it.
	s = quiet(runtime.Live)
	b := openBreak(9*time.Hour, s.AsOf)
	b.ResolvedAt = s.AsOf.Add(time.Hour)
	s.Breaks = []monitor.BreakRecord{b}
	if r := recommend(t, s); r.Action != monitor.ActionDemote {
		t.Fatalf("a break resolved after asOf: %+v", r)
	}
}

func TestRecommendReasonsForOtherTriggers(t *testing.T) {
	s := quiet(runtime.Shadow)
	s.Parity.Unexplained = 2
	s.Parity.StaleExplanations = []monitor.Explanation{{Kind: monitor.DiffFillMissing, Key: "x", Why: "y"}}
	r := recommend(t, s)
	want := monitor.Reason{Gate: monitor.IDDemotion, Code: monitor.CodeParityFailureInShadow, Metric: "parity.unexplained_differences", Op: monitor.OpAtMost, Threshold: 0, Observed: 3, Action: monitor.ActionDemote}
	if len(r.Reasons) != 1 || r.Reasons[0] != want {
		t.Fatalf("reasons = %+v", r.Reasons)
	}

	s = quiet(runtime.Live)
	s.KillTransitions = []risk.Transition{
		transition(risk.EventTrip, risk.CauseStrategyDrawdown, risk.StrategyScope("s")),
		transition(risk.EventTrip, risk.CauseStrategyDrawdown, risk.StrategyScope("s")),
	}
	r = recommend(t, s)
	want = monitor.Reason{Gate: monitor.IDDemotion, Code: monitor.CodeKillSwitchDrawdownTrip, Metric: "kill_switch.drawdown_trips", Op: monitor.OpAtMost, Threshold: 0, Observed: 2, Action: monitor.ActionDemote}
	if len(r.Reasons) != 1 || r.Reasons[0] != want {
		t.Fatalf("reasons = %+v", r.Reasons)
	}

	s = quiet(runtime.Live)
	s.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}, {Scope: "instrument:x"}}
	r = recommend(t, s)
	want = monitor.Reason{Gate: monitor.IDDemotion, Code: monitor.CodeCostAlarm, Metric: "costs.alarms", Op: monitor.OpAtMost, Threshold: 0, Observed: 2, Detail: "overall, instrument:x", Action: monitor.ActionReduceCap}
	if len(r.Reasons) != 1 || r.Reasons[0] != want {
		t.Fatalf("reasons = %+v", r.Reasons)
	}

	// A drift alarm keeps its own requirement and is tagged with the action it supports.
	s = quiet(runtime.Live)
	s.Drift.Alarms = []monitor.Alarm{driftAlarm(monitor.CheckSharpeBand, monitor.SeverityHard, monitor.CodeDriftSharpeBelowBand)}
	r = recommend(t, s)
	want = monitor.Reason{Gate: monitor.IDDemotion, Code: monitor.CodeDriftSharpeBelowBand, Metric: "m.sharpe_band", Op: monitor.OpAtMost, Threshold: 1, Observed: 2, Detail: "hard alarm", Action: monitor.ActionDemote}
	if len(r.Reasons) != 1 || r.Reasons[0] != want {
		t.Fatalf("reasons = %+v", r.Reasons)
	}
}

// Demote beats reduce_cap, and the reasons of the winning action come first.
func TestRecommendPrecedence(t *testing.T) {
	s := quiet(runtime.Shadow)
	s.Breaks = []monitor.BreakRecord{openBreak(10*time.Hour, s.AsOf)}
	s.Parity.Unexplained = 1
	s.Drift.Alarms = []monitor.Alarm{
		driftAlarm(monitor.CheckSharpeBand, monitor.SeveritySoft, monitor.CodeDriftSharpeBelowBand),
		driftAlarm(monitor.CheckCUSUM, monitor.SeverityHard, monitor.CodeDriftCUSUM),
		driftAlarm(monitor.CheckVolatility, monitor.SeveritySoft, monitor.CodeDriftVolatilityOutsideBand),
	}
	s.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}}
	s.KillTransitions = []risk.Transition{transition(risk.EventTrip, risk.CauseStrategyDrawdown, risk.StrategyScope("s"))}
	r := recommend(t, s)
	if r.Action != monitor.ActionDemote {
		t.Fatalf("action = %s", r.Action)
	}
	// Demotion reasons in the fixed order break, parity, hard drift, kill switch; then the cap reasons: soft drift, cost.
	want := []monitor.Code{monitor.CodeBreakUnresolvedTooLong, monitor.CodeParityFailureInShadow, monitor.CodeDriftCUSUM, monitor.CodeKillSwitchDrawdownTrip,
		monitor.CodeDriftSharpeBelowBand, monitor.CodeDriftVolatilityOutsideBand, monitor.CodeCostAlarm}
	if got := reasonCodes(r.Reasons); !reflect.DeepEqual(got, want) {
		t.Fatalf("reason codes\n got %v\nwant %v", got, want)
	}
	for i, a := range []monitor.Action{monitor.ActionDemote, monitor.ActionDemote, monitor.ActionDemote, monitor.ActionDemote,
		monitor.ActionReduceCap, monitor.ActionReduceCap, monitor.ActionReduceCap} {
		if r.Reasons[i].Action != a {
			t.Fatalf("reason %d action = %s, want %s", i, r.Reasons[i].Action, a)
		}
	}

	// Without a demoting trigger, the same soft signals only reduce the cap.
	s = quiet(runtime.Shadow)
	s.Drift.Alarms = []monitor.Alarm{
		driftAlarm(monitor.CheckSharpeBand, monitor.SeveritySoft, monitor.CodeDriftSharpeBelowBand),
		driftAlarm(monitor.CheckDrawdown, monitor.SeveritySoft, monitor.CodeDriftDrawdownBeyondSoft),
	}
	s.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}}
	if r := recommend(t, s); r.Action != monitor.ActionReduceCap || len(r.Reasons) != 3 {
		t.Fatalf("recommendation = %+v", r)
	}
	// Two hard alarms both appear.
	s = quiet(runtime.Live)
	s.Drift.Alarms = []monitor.Alarm{
		driftAlarm(monitor.CheckSharpeBand, monitor.SeverityHard, monitor.CodeDriftSharpeBelowBand),
		driftAlarm(monitor.CheckDrawdown, monitor.SeverityHard, monitor.CodeDriftDrawdownBeyondHard),
	}
	if r := recommend(t, s); r.Action != monitor.ActionDemote || len(r.Reasons) != 2 {
		t.Fatalf("recommendation = %+v", r)
	}
}

func TestRecommendNeedsEveryMonitor(t *testing.T) {
	for name, tc := range map[string]struct {
		mode runtime.Mode
		mut  func(*monitor.Signals)
		want string
	}{
		"no drift":            {runtime.Live, func(s *monitor.Signals) { s.Drift = nil }, "drift"},
		"no costs":            {runtime.Paper, func(s *monitor.Signals) { s.Costs = nil }, "costs"},
		"no parity in shadow": {runtime.Shadow, func(s *monitor.Signals) { s.Parity = nil }, "parity"},
		"everything missing":  {runtime.Shadow, func(s *monitor.Signals) { s.Drift, s.Costs, s.Parity = nil, nil, nil }, "drift, costs, parity"},
	} {
		s := quiet(tc.mode)
		tc.mut(&s)
		r, err := monitor.Recommend(demotionCfg(), s)
		if !errors.Is(err, monitor.ErrMissingMonitor) {
			t.Fatalf("%s: error %v, want ErrMissingMonitor", name, err)
		}
		mustContain(t, err, tc.want)
		if r.Action != "" || r.Reasons != nil {
			t.Fatalf("%s: a recommendation was returned with the error: %+v", name, r)
		}
	}
}

func TestRecommendRejectsBadSignals(t *testing.T) {
	for _, mode := range []runtime.Mode{runtime.Backtest, "", "dry-run"} {
		s := quiet(mode)
		if _, err := monitor.Recommend(demotionCfg(), s); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("mode %q: error %v, want ErrInvalidInput", mode, err)
		}
	}
	s := quiet(runtime.Live)
	s.Breaks = []monitor.BreakRecord{openBreak(-time.Hour, s.AsOf)} // detected after asOf
	if _, err := monitor.Recommend(demotionCfg(), s); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("break detected in the future: %v", err)
	}
	s.Breaks = []monitor.BreakRecord{{}} // no detection time
	if _, err := monitor.Recommend(demotionCfg(), s); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("break without a detection time: %v", err)
	}
	if _, err := monitor.Recommend(monitor.DemotionConfig{}, quiet(runtime.Live)); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Errorf("zero break age: %v", err)
	}
	if _, err := monitor.Recommend(monitor.DemotionConfig{MaxUnresolvedBreakAge: -1}, quiet(runtime.Live)); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Errorf("negative break age: %v", err)
	}
}

// Recommend is a pure function: the same signals give the same answer and the
// signals are not changed.
func TestRecommendIsPure(t *testing.T) {
	s := quiet(runtime.Shadow)
	s.Breaks = []monitor.BreakRecord{openBreak(10*time.Hour, s.AsOf)}
	s.Parity.Unexplained = 1
	s.Drift.Alarms = []monitor.Alarm{driftAlarm(monitor.CheckCUSUM, monitor.SeverityHard, monitor.CodeDriftCUSUM)}
	before, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	a, b := recommend(t, s), recommend(t, s)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two calls with the same signals differ")
	}
	after, _ := json.Marshal(s)
	if string(before) != string(after) {
		t.Fatalf("Recommend changed its argument\n%s\n%s", before, after)
	}
}

func TestRecommendationSerialises(t *testing.T) {
	s := quiet(runtime.Live)
	s.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}}
	r := recommend(t, s)
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back monitor.Recommendation
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r, back) {
		t.Fatalf("round trip\n%s\n%+v\n%+v", raw, r, back)
	}
	// The reason is readable as a validation/gates reason.
	var generic map[string]any
	_ = json.Unmarshal(raw, &generic)
	first := generic["reasons"].([]any)[0].(map[string]any)
	if first["gate"] != "demotion" || first["action"] != "reduce_cap" || first["code"] != "cost_alarm" {
		t.Fatalf("reason JSON = %v", first)
	}
}

// The actions are ordered by severity.
func TestActionNames(t *testing.T) {
	for a, s := range map[monitor.Action]string{monitor.ActionNone: "none", monitor.ActionReduceCap: "reduce_cap", monitor.ActionDemote: "demote"} {
		if string(a) != s {
			t.Errorf("action %q is spelled %q", a, s)
		}
	}
}
