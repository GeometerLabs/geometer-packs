package monitor_test

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/runtime"
)

const (
	cPaired   = monitor.CodeFidelityOrdersBelowMinimum
	cMissedEq = monitor.CodeFidelityMissedTradesNotEquivalent
	cFillEq   = monitor.CodeFidelityFillRateNotEquivalent
	cSlipEq   = monitor.CodeFidelitySlippageNotEquivalent
	cLatEq    = monitor.CodeFidelityLatencyNotEquivalent
	cRegimes  = monitor.CodeRegimesBelowMinimum
	cTrackN   = monitor.CodeTrackingAlarmsAboveMaximum
	cHaircut  = monitor.CodeScalingHaircutCrossed
	cNoDouble = monitor.CodeScalingDoublingNotEarned
	cPnLBand  = monitor.CodeTrackingPnLOutsideBand
)

func fid(f func(*monitor.FidelityReport)) func(*monitor.Evidence) {
	return func(e *monitor.Evidence) { f(e.Fidelity) }
}

// Execution fidelity in shadow: each paired difference must be shown
// equivalent to zero within its margin. Default G6 margins: slippage 1 bps,
// fill rate 0.05, latency 5 s, missed trades 0.02; 30 paired orders.
func TestG6FidelityBoundaries(t *testing.T) {
	runBoundaries(t, g6, []boundaryCase{
		{name: "interval just inside the slippage margin", mut: fid(func(r *monitor.FidelityReport) { r.Slippage = fidStat(0.8, 0.1) })},
		{name: "slippage interval reaches past the margin", mut: fid(func(r *monitor.FidelityReport) { r.Slippage = fidStat(0.9, 0.1) }), want: []monitor.Code{cSlipEq}},
		{name: "slippage better than the model by more than the margin", mut: fid(func(r *monitor.FidelityReport) { r.Slippage = fidStat(-3, 0.1) }), want: []monitor.Code{cSlipEq}},
		{name: "fill rate too uncertain", mut: fid(func(r *monitor.FidelityReport) { r.FillRate = fidStat(0, 0.04) }), want: []monitor.Code{cFillEq}},
		{name: "latency slower than the margin", mut: fid(func(r *monitor.FidelityReport) { r.Latency = fidStat(6, 0.5) }), want: []monitor.Code{cLatEq}},
		{name: "missed trades above the margin", mut: fid(func(r *monitor.FidelityReport) { r.MissedTrades = fidStat(0.05, 0.01) }), want: []monitor.Code{cMissedEq}},
		{name: "every difference fails, in report order", mut: fid(func(r *monitor.FidelityReport) {
			r.MissedTrades, r.FillRate, r.Slippage, r.Latency = fidStat(1, 0), fidStat(1, 0), fidStat(9, 1), fidStat(-60, 1)
		}), want: []monitor.Code{cMissedEq, cFillEq, cSlipEq, cLatEq}},
		{name: "a difference over one decision cannot be tested", mut: fid(func(r *monitor.FidelityReport) { r.Latency = monitor.Stat{N: 3, Clusters: 1} }), want: []monitor.Code{cMissing}},
		{name: "a difference that is not a number", mut: fid(func(r *monitor.FidelityReport) { r.Slippage.Mean = math.NaN() }), want: []monitor.Code{cInvalid}},
		{name: "a wider margin passes it", th: func(t *monitor.Thresholds) { t.G6.SlippageMarginBPS = 2 }, mut: fid(func(r *monitor.FidelityReport) { r.Slippage = fidStat(0.9, 0.1) })},
		{name: "no fidelity report", mut: func(e *monitor.Evidence) { e.Fidelity = nil }, want: []monitor.Code{cMissing}},
		{name: "paired orders at the minimum", mut: fid(func(r *monitor.FidelityReport) { r.Paired = 30 })},
		// Short of paired orders: an extension, and the tests wait.
		{name: "paired orders one below", mut: fid(func(r *monitor.FidelityReport) { r.Paired, r.Slippage = 29, fidStat(9, 0.1) }), want: []monitor.Code{cPaired}},
		{name: "a short record defers the tests", mut: func(e *monitor.Evidence) { e.Days, e.Fidelity.Slippage = ip(13), fidStat(9, 0.1) }, want: []monitor.Code{cDays}},
	})
}

func TestG7FidelityAndRegimes(t *testing.T) {
	runBoundaries(t, g7, []boundaryCase{
		{name: "paper's slippage margin is wider", mut: fid(func(r *monitor.FidelityReport) { r.Slippage = fidStat(3, 1) })},
		{name: "beyond paper's slippage margin", mut: fid(func(r *monitor.FidelityReport) { r.Slippage = fidStat(4.5, 1) }), want: []monitor.Code{cSlipEq}},
		{name: "two regimes at the minimum days", mut: func(e *monitor.Evidence) { e.Regimes.Labels[0].Days = 3 }},
		{name: "a second regime seen too briefly", mut: func(e *monitor.Evidence) { e.Regimes.Labels[0].Days = 2 }, want: []monitor.Code{cRegimes}},
		{name: "one regime only", mut: func(e *monitor.Evidence) {
			e.Regimes = &monitor.RegimeCoverage{Version: "regimes/1", Labels: []monitor.RegimeDays{{Label: "low_vol_up", Days: 100}}}
		}, want: []monitor.Code{cRegimes}},
		{name: "one regime defers the equivalence tests", mut: func(e *monitor.Evidence) {
			e.Regimes.Labels = e.Regimes.Labels[1:]
			e.Fidelity.Slippage = fidStat(40, 1)
		}, want: []monitor.Code{cRegimes}},
		{name: "a changed regime minimum", th: func(t *monitor.Thresholds) { t.G7.MinRegimes = 3 }, want: []monitor.Code{cRegimes}},
		{name: "no regime coverage", mut: func(e *monitor.Evidence) { e.Regimes = nil }, want: []monitor.Code{cMissing}},
		{name: "no fidelity report", mut: func(e *monitor.Evidence) { e.Fidelity = nil }, want: []monitor.Code{cMissing}},
	})
}

// A result that is short only of record is an extension; one that also says
// something is wrong is not.
func TestExtendIsShortOfRecordOnly(t *testing.T) {
	th := thresholds()
	ev := passing()
	ev.Regimes.Labels = ev.Regimes.Labels[:1]
	res := monitor.Evaluate(th.G7, ev)
	if res.Passed || !res.Extend || !reflect.DeepEqual(reasonCodes(res.Reasons), []monitor.Code{cRegimes}) {
		t.Fatalf("one regime: %+v", res)
	}
	if !reflect.DeepEqual(res.Waived, []string{monitor.WaivedFidelityUntilFullRecord}) {
		t.Fatalf("waived = %v", res.Waived)
	}
	ev.Reconciliation.Unresolved = 1
	if res := monitor.Evaluate(th.G7, ev); res.Passed || res.Extend {
		t.Fatalf("one regime and a break: %+v", res)
	}
	ev = passing()
	ev.Days, ev.Costs.Fills, ev.Fidelity.Paired = ip(3), 2, 2
	if res := monitor.Evaluate(th.G6, ev); res.Passed || !res.Extend || len(res.Reasons) != 3 {
		t.Fatalf("a short shadow record: %+v", res)
	}
	if res := monitor.Evaluate(th.G6, passing()); res.Extend {
		t.Fatal("a pass is not an extension")
	}
	ev = passing()
	ev.Fidelity = nil
	if res := monitor.Evaluate(th.G6, ev); res.Extend {
		t.Fatal("missing evidence is not an extension")
	}
	th.G6.MinDays = 0
	if res := monitor.Evaluate(th.G6, passing()); res.Extend || res.Reasons[0].Code != monitor.CodeConfigInvalid {
		t.Fatalf("an invalid gate: %+v", res)
	}
}

func TestFidelityReasonExplainsTheInterval(t *testing.T) {
	ev := passing()
	ev.Fidelity.Slippage = fidStat(0.9, 0.1)
	res := monitor.Evaluate(thresholds().G6, ev)
	if len(res.Reasons) != 1 {
		t.Fatalf("reasons = %+v", res.Reasons)
	}
	r := res.Reasons[0]
	if r.Metric != "fidelity.slippage_bps.p" || r.Op != monitor.OpAtMost || r.Threshold != 0.05 || !(r.Observed > 0.05) ||
		!strings.Contains(r.Detail, "mean 0.9 bps, 90% interval [") || !strings.Contains(r.Detail, "margin +-1 bps, 100 orders in 60 decisions") {
		t.Fatalf("reason = %+v", r)
	}
}

func tr(f func(*monitor.TrackingReport)) func(*monitor.Evidence) {
	return func(e *monitor.Evidence) { f(e.Tracking) }
}

func sc(f func(*monitor.ScalingReport)) func(*monitor.Evidence) {
	return func(e *monitor.Evidence) { f(e.Scaling) }
}

func pnlAlarm() monitor.Alarm {
	return monitor.Alarm{Check: monitor.CheckTrackingPnL, Severity: monitor.SeveritySoft, Code: cPnLBand, Metric: "tracking.pnl.window_misses", Op: monitor.OpAtMost, Threshold: 13, Observed: 20}
}

// G8: eight weeks inside the tracking band, a haircut e-process that never
// crossed, and a capital doubling earned and not yet used.
func TestG8TrackingAndScaling(t *testing.T) {
	runBoundaries(t, g8, []boundaryCase{
		{name: "the P&L band judged eight weeks", mut: tr(func(r *monitor.TrackingReport) { r.PnL.Judged = 56 })},
		{name: "the P&L band judged a day less", mut: tr(func(r *monitor.TrackingReport) { r.PnL.Judged = 55 }), want: []monitor.Code{cDays}},
		{name: "the slippage band never formed", mut: tr(func(r *monitor.TrackingReport) { r.Slippage.Judged = 0 }), want: []monitor.Code{cDays}},
		{name: "a tracking alarm", mut: tr(func(r *monitor.TrackingReport) { r.Alarms = []monitor.Alarm{pnlAlarm()} }), want: []monitor.Code{cTrackN, cPnLBand}},
		{name: "tracking alarms at a changed maximum", th: func(t *monitor.Thresholds) { t.G8.MaxTrackingAlarms = 1 },
			mut: tr(func(r *monitor.TrackingReport) { r.Alarms = []monitor.Alarm{pnlAlarm()} })},
		{name: "no tracking report", mut: func(e *monitor.Evidence) { e.Tracking = nil }, want: []monitor.Code{cMissing}},

		{name: "scaling over eight weeks", mut: sc(func(r *monitor.ScalingReport) { r.Days = 56 })},
		{name: "scaling over fewer days", mut: sc(func(r *monitor.ScalingReport) { r.Days = 55 }), want: []monitor.Code{cDays}},
		{name: "no doubling earned", mut: sc(func(r *monitor.ScalingReport) { r.DoublingsEarned, r.DoublingAllowed = 0, false }), want: []monitor.Code{cNoDouble}},
		{name: "every doubling used", mut: sc(func(r *monitor.ScalingReport) { r.DoublingsEarned, r.DoublingsUsed, r.DoublingAllowed = 2, 2, false }), want: []monitor.Code{cNoDouble}},
		{name: "one doubling left", mut: sc(func(r *monitor.ScalingReport) { r.DoublingsEarned, r.DoublingsUsed, r.DoublingAllowed = 3, 2, true })},
		{name: "the haircut process crossed", mut: sc(func(r *monitor.ScalingReport) {
			r.HaircutCrossed, r.HaircutCrossedOn, r.State.Haircut.Crossings, r.State.Haircut.CrossedOn = true, 40, 1, []int{40}
		}), want: []monitor.Code{cHaircut}},
		{name: "an inconsistent report", mut: sc(func(r *monitor.ScalingReport) { r.DoublingAllowed = false }), want: []monitor.Code{cInvalid}},
		{name: "no scaling report", mut: func(e *monitor.Evidence) { e.Scaling = nil }, want: []monitor.Code{cMissing}},
	})
}

// EvaluateAtCap is G8 without the doubling: the M9 exit test.
func TestG8AtCapWaivesOnlyTheDoubling(t *testing.T) {
	th := thresholds()
	ev := passing()
	ev.Scaling.DoublingsEarned, ev.Scaling.DoublingAllowed = 0, false
	full := monitor.Evaluate(th.G8, ev)
	if full.Passed || !full.Extend || !reflect.DeepEqual(reasonCodes(full.Reasons), []monitor.Code{cNoDouble}) {
		t.Fatalf("G8 without a doubling: %+v", full)
	}
	at := th.G8.EvaluateAtCap(ev)
	if !at.Passed || !reflect.DeepEqual(at.Waived, []string{monitor.WaivedCapitalDoubling}) {
		t.Fatalf("at cap: %+v", at)
	}
	ev.Tracking.Alarms = []monitor.Alarm{pnlAlarm()}
	if at := th.G8.EvaluateAtCap(ev); at.Passed || at.Extend {
		t.Fatalf("at cap with a tracking alarm: %+v", at)
	}
	th.G8.MinDays = 0
	if at := th.G8.EvaluateAtCap(passing()); at.Passed || at.Reasons[0].Code != monitor.CodeConfigInvalid {
		t.Fatalf("invalid gate at cap: %+v", at)
	}
}

func TestValidationRulesOfTheUpgrades(t *testing.T) {
	tests := []struct {
		name string
		mut  func(*monitor.Thresholds)
		want string
	}{
		{"g6 one paired order", func(t *monitor.Thresholds) { t.G6.MinFidelityOrders = 1 }, "g6 min_fidelity_orders"},
		{"g6 alpha half", func(t *monitor.Thresholds) { t.G6.FidelityAlpha = 0.5 }, "g6 fidelity_alpha"},
		{"g6 zero slippage margin", func(t *monitor.Thresholds) { t.G6.SlippageMarginBPS = 0 }, "g6 slippage_margin_bps"},
		{"g6 fill rate margin above one", func(t *monitor.Thresholds) { t.G6.FillRateMargin = 1.5 }, "g6 fill_rate_margin"},
		{"g6 zero latency margin", func(t *monitor.Thresholds) { t.G6.LatencyMargin = 0 }, "g6 latency_margin"},
		{"g7 missed margin zero", func(t *monitor.Thresholds) { t.G7.MissedTradesMargin = 0 }, "g7 missed_trades_margin"},
		{"g7 no regimes", func(t *monitor.Thresholds) { t.G7.MinRegimes = 0 }, "g7 min_regimes"},
		{"g7 no regime days", func(t *monitor.Thresholds) { t.G7.MinRegimeDays = 0 }, "g7 min_regime_days"},
		{"g8 negative tracking alarms", func(t *monitor.Thresholds) { t.G8.MaxTrackingAlarms = -1 }, "g8 max_*"},
		{"tracking level one", func(t *monitor.Thresholds) { t.Tracking.Level = 1 }, "tracking level"},
		{"tracking negative gamma", func(t *monitor.Thresholds) { t.Tracking.Gamma = -0.1 }, "tracking gamma"},
		{"tracking short calibration", func(t *monitor.Thresholds) { t.Tracking.MinCalibrationDays = 5 }, "tracking min_calibration_days"},
		{"tracking window below calibration", func(t *monitor.Thresholds) { t.Tracking.CalibrationDays = 20 }, "tracking calibration_days"},
		{"tracking short window", func(t *monitor.Thresholds) { t.Tracking.WindowDays = 3 }, "tracking window_days"},
		{"tracking significance zero", func(t *monitor.Thresholds) { t.Tracking.MissSignificance = 0 }, "tracking miss_significance"},
		{"tracking cusum h", func(t *monitor.Thresholds) { t.Tracking.CUSUMH = 0 }, "tracking cusum_h"},
		{"scaling alpha", func(t *monitor.Thresholds) { t.Scaling.GrowthAlpha = 0.5 }, "scaling growth_alpha"},
		{"scaling haircut above one", func(t *monitor.Thresholds) { t.Scaling.Haircut = 1.2 }, "scaling haircut"},
		{"scaling target", func(t *monitor.Thresholds) { t.Scaling.TargetSharpe = 0 }, "scaling target_sharpe"},
		{"scaling haircut alpha", func(t *monitor.Thresholds) { t.Scaling.HaircutAlpha = 0 }, "scaling haircut_alpha"},
		{"scaling annualises differently", func(t *monitor.Thresholds) { t.Scaling.PeriodsPerYear = 252 }, "scaling periods_per_year 252 differs from drift periods_per_year 365"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			th := monitor.DefaultThresholds()
			tc.mut(&th)
			err := monitor.Config{Version: monitor.SchemaVersion, Families: map[string]monitor.Thresholds{"x": th}}.Validate()
			if !errors.Is(err, monitor.ErrInvalidConfig) {
				t.Fatalf("Validate = %v, want ErrInvalidConfig", err)
			}
			mustContain(t, err, tc.want)
		})
	}
}

// ---- demotion ---------------------------------------------------------------------

func TestRecommendOnTrackingAndScaling(t *testing.T) {
	hair := func(s *monitor.Signals) {
		s.Scaling = &monitor.ScalingReport{HaircutCrossed: true, HaircutCrossedOn: 90, State: monitor.ScalingState{Haircut: monitor.EProcess{Crossings: 1, CrossedOn: []int{90}}}}
	}
	alarmed := func(s *monitor.Signals) { s.Tracking.Alarms = []monitor.Alarm{pnlAlarm()} }
	for _, tc := range []struct {
		name string
		mode runtime.Mode
		mut  func(*monitor.Signals)
		want monitor.Action
		code monitor.Code
	}{
		{"haircut crossed live", runtime.Live, hair, monitor.ActionDemote, cHaircut},
		{"haircut is a live rule", runtime.Paper, hair, monitor.ActionNone, ""},
		{"tracking alarm live", runtime.Live, alarmed, monitor.ActionReduceCap, cPnLBand},
		{"tracking alarm on paper", runtime.Paper, alarmed, monitor.ActionReduceCap, cPnLBand},
		{"tracking is not a shadow rule", runtime.Shadow, alarmed, monitor.ActionNone, ""},
		{"paper needs no tracking", runtime.Paper, func(s *monitor.Signals) { s.Tracking, s.Scaling = nil, nil }, monitor.ActionNone, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := quiet(tc.mode)
			tc.mut(&s)
			r := recommend(t, s)
			if r.Action != tc.want {
				t.Fatalf("action = %s, want %s (%+v)", r.Action, tc.want, r.Reasons)
			}
			if tc.code != "" && (len(r.Reasons) != 1 || r.Reasons[0].Code != tc.code || r.Reasons[0].Gate != monitor.IDDemotion || r.Reasons[0].Action != tc.want) {
				t.Fatalf("reasons = %+v", r.Reasons)
			}
		})
	}
	// Both together: demote first, then the reduction.
	s := quiet(runtime.Live)
	hair(&s)
	alarmed(&s)
	r := recommend(t, s)
	if r.Action != monitor.ActionDemote || len(r.Reasons) != 2 || r.Reasons[0].Code != cHaircut || r.Reasons[1].Code != cPnLBand {
		t.Fatalf("both = %+v", r)
	}
}

func TestRecommendNeedsTrackingAndScalingLive(t *testing.T) {
	for name, mut := range map[string]func(*monitor.Signals){
		"tracking": func(s *monitor.Signals) { s.Tracking = nil },
		"scaling":  func(s *monitor.Signals) { s.Scaling = nil },
	} {
		s := quiet(runtime.Live)
		mut(&s)
		_, err := monitor.Recommend(demotionCfg(), s)
		if !errors.Is(err, monitor.ErrMissingMonitor) {
			t.Fatalf("%s: error %v", name, err)
		}
		mustContain(t, err, name)
	}
}

// A Scale report and a Track report flow into G8 and Recommend as produced.
func TestScaleAndTrackFeedTheGateEndToEnd(t *testing.T) {
	th := thresholds()
	sd := 0.01
	live := normals(41, 120, 0.003, sd)
	expected := make([]float64, len(live))
	for i := range expected {
		expected[i] = 0.003
	}
	ref := normals(42, 250, 0, sd)
	trk, err := monitor.Track(monitor.TrackingInput{Live: live, Expected: expected, Reference: ref, SlippageExcess: normals(43, 60, 0, 1), SlippageReference: normals(44, 100, 0, 1)}, th.Tracking)
	if err != nil {
		t.Fatal(err)
	}
	ds := make([]monitor.ScalingDay, len(live))
	for i := range ds {
		ds[i] = monitor.ScalingDay{Return: live[i], Expected: expected[i]}
	}
	scl, err := monitor.Scale(monitor.ScalingInput{Days: ds, ReferenceSD: sd}, th.Scaling)
	if err != nil {
		t.Fatal(err)
	}
	ev := passing()
	ev.Tracking, ev.Scaling = &trk, &scl
	res := th.G8.EvaluateAtCap(ev)
	if !res.Passed {
		t.Fatalf("a version tracking its expectation does not pass at its cap: %+v", res)
	}
	s := quiet(runtime.Live)
	s.Tracking, s.Scaling = &trk, &scl
	if r := recommend(t, s); r.Action != monitor.ActionNone {
		t.Fatalf("recommendation = %+v", r)
	}
}
