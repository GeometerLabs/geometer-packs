package monitor_test

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/risk"
)

func ip(n int) *int                  { return &n }
func fp(x float64) *float64          { return &x }
func thresholds() monitor.Thresholds { return monitor.DefaultThresholds() }

// passing returns evidence that satisfies G6, G7 and G8 with the default
// thresholds, with room on every side. Tests mutate a copy.
func passing() monitor.Evidence {
	return monitor.Evidence{
		Days:           ip(100),
		Reconciliation: &monitor.Reconciliation{},
		Parity:         &monitor.ParityReport{Decisions: 100, Fills: 200, Differences: []monitor.Difference{}},
		Drift: &monitor.DriftReport{Days: 100, Alarms: []monitor.Alarm{},
			Sharpe: monitor.SharpeResult{Evaluated: true}, CUSUM: monitor.CUSUMResult{Evaluated: true},
			Drawdown: monitor.DrawdownResult{Evaluated: true}, Volatility: monitor.VolatilityResult{Evaluated: true}},
		Costs: &monitor.CostReport{Fills: 100, Unpriced: []monitor.Unpriced{}, Alarms: []monitor.CostAlarm{},
			Overall: monitor.CostGroup{Fills: 100, Excess: monitor.Stat{N: 100, Mean: 0.1}}},
		KillSwitch:                 &monitor.KillSummary{},
		Calibration:                &monitor.CalibrationReport{ShadowOrders: 50, Matched: 50, MatchShare: 1},
		LiveSharpe:                 &monitor.SharpeCI{Level: 0.9, Lo: 0.2, Hi: 2.2, Point: 1.2, Days: 100},
		EvaluationSharpeLowerBound: fp(0.5),
		Fidelity: &monitor.FidelityReport{ModelOrders: 100, RunOrders: 100, Paired: 100, Orders: []monitor.OrderFidelity{},
			MissedTrades: fidStat(0, 0), FillRate: fidStat(0, 0.002), Slippage: fidStat(0.05, 0.1), Latency: fidStat(0.2, 0.3)},
		Regimes: &monitor.RegimeCoverage{Version: "regimes/1", Labels: []monitor.RegimeDays{{Label: "high_vol_up", Days: 40}, {Label: "low_vol_down", Days: 60}}},
		Tracking: &monitor.TrackingReport{PnL: monitor.BandReport{Evaluated: true, Days: 100, Judged: 100}, Slippage: monitor.BandReport{Evaluated: true, Days: 60, Judged: 60},
			CUSUM: monitor.CUSUMResult{Evaluated: true, Days: 100}, Alarms: []monitor.Alarm{}},
		Scaling: &monitor.ScalingReport{Days: 100, DoublingsEarned: 1, DoublingAllowed: true, Steps: []monitor.ScalingStep{}},
	}
}

// fidStat is a clustered sample of 100 paired orders in 60 decisions.
func fidStat(mean, se float64) monitor.Stat {
	return monitor.Stat{N: 100, Clusters: 60, Mean: mean, SE: se, TDefined: true}
}

func alarm(code monitor.Code, sev monitor.Severity) monitor.Alarm {
	return monitor.Alarm{Check: monitor.CheckSharpeBand, Severity: sev, Code: code, Metric: "drift.sharpe.live", Op: monitor.OpAtLeast, Threshold: -1, Observed: -3}
}

type boundaryCase struct {
	name string
	mut  func(*monitor.Evidence)
	th   func(*monitor.Thresholds)
	want []monitor.Code // nil: the gate passes
}

func runBoundaries(t *testing.T, gate func(monitor.Thresholds) monitor.Gate, cases []boundaryCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			th := thresholds()
			if tc.th != nil {
				tc.th(&th)
			}
			ev := passing()
			if tc.mut != nil {
				tc.mut(&ev)
			}
			g := gate(th)
			res := monitor.Evaluate(g, ev)
			if res.Gate != g.ID() {
				t.Fatalf("gate = %s, want %s", res.Gate, g.ID())
			}
			if res.Passed != (len(tc.want) == 0) {
				t.Fatalf("passed = %v, reasons %v", res.Passed, res.Reasons)
			}
			if res.Reasons == nil {
				t.Fatal("Reasons is nil; it must be an empty list on a pass")
			}
			got := reasonCodes(res.Reasons)
			if len(tc.want) == 0 {
				if len(got) != 0 {
					t.Fatalf("reasons = %v", res.Reasons)
				}
				return
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("reason codes\n got %v\nwant %v\n(%v)", got, tc.want, res.Reasons)
			}
			for _, r := range res.Reasons {
				if r.Gate != g.ID() {
					t.Fatalf("reason %v names the wrong gate", r)
				}
			}
		})
	}
}

func g6(th monitor.Thresholds) monitor.Gate { return th.G6 }
func g7(th monitor.Thresholds) monitor.Gate { return th.G7 }
func g8(th monitor.Thresholds) monitor.Gate { return th.G8 }

const (
	cDays       = monitor.CodeDaysBelowMinimum
	cBreaks     = monitor.CodeBreaksAboveMaximum
	cUnresolved = monitor.CodeUnresolvedBreaksAboveMaximum
	cParity     = monitor.CodeParityDifferencesAboveMaximum
	cDrift      = monitor.CodeDriftAlarmsAboveMaximum
	cFills      = monitor.CodeCostFillsBelowMinimum
	cUnpriced   = monitor.CodeCostUnpricedFillsAboveMaximum
	cMean       = monitor.CodeCostMeanExcessAboveMaximum
	cCostAlarms = monitor.CodeCostAlarmsAboveMaximum
	cKill       = monitor.CodeKillTripsAboveMaximum
	cMissing    = monitor.CodeMetricMissing
	cInvalid    = monitor.CodeMetricInvalid
)

func TestG6EvidenceThatPasses(t *testing.T) {
	res := monitor.Evaluate(thresholds().G6, passing())
	if !res.Passed || res.Gate != monitor.IDG6 || len(res.Reasons) != 0 {
		t.Fatalf("result = %+v", res)
	}
	// A pass records that shadow costs were checked against the simulator's own model.
	if !reflect.DeepEqual(res.Waived, []string{monitor.WaivedIndependentCosts}) {
		t.Fatalf("waived = %v", res.Waived)
	}
}

func TestG6Boundaries(t *testing.T) {
	runBoundaries(t, g6, []boundaryCase{
		{name: "days at the minimum", mut: func(e *monitor.Evidence) { e.Days = ip(14) }},
		{name: "days one below", mut: func(e *monitor.Evidence) { e.Days = ip(13) }, want: []monitor.Code{cDays}},
		{name: "days one above", mut: func(e *monitor.Evidence) { e.Days = ip(15) }},
		{name: "days at a changed minimum", th: func(t *monitor.Thresholds) { t.G6.MinDays = 21 }, mut: func(e *monitor.Evidence) { e.Days = ip(21) }},
		{name: "days below a changed minimum", th: func(t *monitor.Thresholds) { t.G6.MinDays = 21 }, mut: func(e *monitor.Evidence) { e.Days = ip(20) }, want: []monitor.Code{cDays}},

		{name: "one break", mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks = 1 }, want: []monitor.Code{cBreaks}},
		{name: "a resolved break still counts", mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks, e.Reconciliation.Unresolved = 1, 0 }, want: []monitor.Code{cBreaks}},
		{name: "breaks at a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxBreaks = 2 }, mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks = 2 }},
		{name: "breaks above a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxBreaks = 2 }, mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks = 3 }, want: []monitor.Code{cBreaks}},

		{name: "one unexplained difference", mut: func(e *monitor.Evidence) { e.Parity.Unexplained = 1 }, want: []monitor.Code{cParity}},
		{name: "a stale explanation is a difference", mut: func(e *monitor.Evidence) {
			e.Parity.StaleExplanations = []monitor.Explanation{{Kind: monitor.DiffFillMissing, Key: "x", Why: "y"}}
		}, want: []monitor.Code{cParity}},
		{name: "differences at a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxUnexplainedDifferences = 2 }, mut: func(e *monitor.Evidence) { e.Parity.Unexplained = 2 }},
		{name: "differences and stale together above it", th: func(t *monitor.Thresholds) { t.G6.MaxUnexplainedDifferences = 2 },
			mut: func(e *monitor.Evidence) {
				e.Parity.Unexplained = 2
				e.Parity.StaleExplanations = []monitor.Explanation{{Kind: monitor.DiffFillMissing, Key: "x", Why: "y"}}
			}, want: []monitor.Code{cParity}},
		{name: "explained differences pass", mut: func(e *monitor.Evidence) {
			e.Parity.Differences = []monitor.Difference{{Kind: monitor.DiffFillPriceDiffers, Key: "c#1", Explained: true, Why: "known"}}
		}},

		{name: "one soft drift alarm", mut: func(e *monitor.Evidence) {
			e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftVolatilityOutsideBand, monitor.SeveritySoft)}
		},
			want: []monitor.Code{cDrift, monitor.CodeDriftVolatilityOutsideBand}},
		{name: "one hard drift alarm", mut: func(e *monitor.Evidence) {
			e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftCUSUM, monitor.SeverityHard)}
		},
			want: []monitor.Code{cDrift, monitor.CodeDriftCUSUM}},
		{name: "two drift alarms are both listed", mut: func(e *monitor.Evidence) {
			e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftSharpeBelowBand, monitor.SeveritySoft), alarm(monitor.CodeDriftCUSUM, monitor.SeverityHard)}
		}, want: []monitor.Code{cDrift, monitor.CodeDriftSharpeBelowBand, monitor.CodeDriftCUSUM}},
		{name: "drift alarms at a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxDriftAlarms = 1 },
			mut: func(e *monitor.Evidence) {
				e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftCUSUM, monitor.SeverityHard)}
			}},
		{name: "a check that did not run is missing", mut: func(e *monitor.Evidence) { e.Drift.Sharpe.Evaluated = false }, want: []monitor.Code{cMissing}},
		{name: "none of the checks ran", mut: func(e *monitor.Evidence) { e.Drift = &monitor.DriftReport{Days: 100, Alarms: []monitor.Alarm{}} }, want: []monitor.Code{cMissing, cMissing, cMissing, cMissing}},
		{name: "drift computed on the gate's minimum days", mut: func(e *monitor.Evidence) { e.Drift.Days = 14 }},
		{name: "drift computed on fewer days than the gate demands", mut: func(e *monitor.Evidence) { e.Drift.Days = 13 }, want: []monitor.Code{cDays}},

		{name: "fills at the minimum", mut: func(e *monitor.Evidence) { e.Costs.Fills = 30 }},
		{name: "fills one below", mut: func(e *monitor.Evidence) { e.Costs.Fills = 29 }, want: []monitor.Code{cFills}},
		{name: "no fills at all", mut: func(e *monitor.Evidence) { e.Costs.Fills = 0 }, want: []monitor.Code{cFills}},
		{name: "one unpriced fill", mut: func(e *monitor.Evidence) { e.Costs.Unpriced = []monitor.Unpriced{{Source: "fill", ID: "t1"}} }, want: []monitor.Code{cUnpriced}},
		{name: "unpriced at a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxUnpricedFills = 1 },
			mut: func(e *monitor.Evidence) { e.Costs.Unpriced = []monitor.Unpriced{{Source: "fill", ID: "t1"}} }},
		{name: "mean excess at the maximum", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = 2 }},
		{name: "mean excess just above", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = math.Nextafter(2, 3) }, want: []monitor.Code{cMean}},
		{name: "mean excess negative", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = -50 }},
		{name: "mean excess not a number", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = math.NaN() }, want: []monitor.Code{cInvalid}},
		{name: "one cost alarm", mut: func(e *monitor.Evidence) { e.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}} }, want: []monitor.Code{cCostAlarms}},
		{name: "cost alarms at a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxCostAlarms = 1 }, mut: func(e *monitor.Evidence) { e.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}} }},

		{name: "one automatic kill-switch trip", mut: func(e *monitor.Evidence) { e.KillSwitch.NonManualTrips = 1 }, want: []monitor.Code{cKill}},
		{name: "kill trips at a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxNonManualKillTrips = 1 }, mut: func(e *monitor.Evidence) { e.KillSwitch.NonManualTrips = 1 }},
		{name: "kill trips above a changed maximum", th: func(t *monitor.Thresholds) { t.G6.MaxNonManualKillTrips = 1 }, mut: func(e *monitor.Evidence) { e.KillSwitch.NonManualTrips = 2 }, want: []monitor.Code{cKill}},

		{name: "no days", mut: func(e *monitor.Evidence) { e.Days = nil }, want: []monitor.Code{cMissing}},
		{name: "no reconciliation", mut: func(e *monitor.Evidence) { e.Reconciliation = nil }, want: []monitor.Code{cMissing}},
		{name: "no parity", mut: func(e *monitor.Evidence) { e.Parity = nil }, want: []monitor.Code{cMissing}},
		{name: "no drift", mut: func(e *monitor.Evidence) { e.Drift = nil }, want: []monitor.Code{cMissing}},
		{name: "no costs", mut: func(e *monitor.Evidence) { e.Costs = nil }, want: []monitor.Code{cMissing}},
		{name: "no kill switch", mut: func(e *monitor.Evidence) { e.KillSwitch = nil }, want: []monitor.Code{cMissing}},
		{name: "nothing at all", mut: func(e *monitor.Evidence) { *e = monitor.Evidence{} }, want: []monitor.Code{cMissing, cMissing, cMissing, cMissing, cMissing, cMissing, cMissing}},
		{name: "evidence for the other gates is not needed", mut: func(e *monitor.Evidence) {
			e.Calibration, e.LiveSharpe, e.EvaluationSharpeLowerBound = nil, nil, nil
		}},
		{name: "every failure is reported, in a fixed order", mut: func(e *monitor.Evidence) {
			e.Days = ip(1)
			e.Reconciliation.Breaks = 1
			e.Parity.Unexplained = 1
			e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftCUSUM, monitor.SeverityHard)}
			e.Costs.Fills = 1
			e.KillSwitch.NonManualTrips = 1
		}, want: []monitor.Code{cDays, cBreaks, cParity, cDrift, monitor.CodeDriftCUSUM, cFills, cKill}},
	})
}

func TestReasonsCarryTheRequirementAndTheObservedValue(t *testing.T) {
	ev := passing()
	ev.Days = ip(9)
	ev.Costs.Overall.Excess.Mean = 3.5
	ev.Costs.Unpriced = []monitor.Unpriced{{ID: "a"}, {ID: "b"}}
	res := monitor.Evaluate(thresholds().G6, ev)
	want := []monitor.Reason{
		{Gate: monitor.IDG6, Code: cDays, Metric: "days", Op: monitor.OpAtLeast, Threshold: 14, Observed: 9},
		{Gate: monitor.IDG6, Code: cUnpriced, Metric: "costs.unpriced", Op: monitor.OpAtMost, Threshold: 0, Observed: 2},
		{Gate: monitor.IDG6, Code: cMean, Metric: "costs.mean_excess_bps", Op: monitor.OpAtMost, Threshold: 2, Observed: 3.5},
	}
	if !reflect.DeepEqual(res.Reasons, want) {
		t.Fatalf("reasons\n got %+v\nwant %+v", res.Reasons, want)
	}

	// Parity with stale explanations says how the count splits.
	ev = passing()
	ev.Parity.Unexplained = 1
	ev.Parity.StaleExplanations = []monitor.Explanation{{Kind: monitor.DiffFillMissing, Key: "x", Why: "y"}}
	res = monitor.Evaluate(thresholds().G6, ev)
	if len(res.Reasons) != 1 || res.Reasons[0].Observed != 2 || res.Reasons[0].Detail != "1 unexplained, 1 stale explanations" {
		t.Fatalf("reasons = %+v", res.Reasons)
	}

	// The cost alarm reason names the scopes.
	ev = passing()
	ev.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}, {Scope: "instrument:x"}}
	res = monitor.Evaluate(thresholds().G6, ev)
	if len(res.Reasons) != 1 || res.Reasons[0].Detail != "overall, instrument:x" || res.Reasons[0].Observed != 2 {
		t.Fatalf("reasons = %+v", res.Reasons)
	}

	// A drift alarm reason repeats the alarm's own requirement.
	ev = passing()
	ev.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftSharpeBelowBand, monitor.SeverityHard)}
	res = monitor.Evaluate(thresholds().G6, ev)
	if len(res.Reasons) != 2 || res.Reasons[0].Code != cDrift || res.Reasons[0].Observed != 1 {
		t.Fatalf("reasons = %+v", res.Reasons)
	}
	r := res.Reasons[1]
	if r.Code != monitor.CodeDriftSharpeBelowBand || r.Metric != "drift.sharpe.live" || r.Op != monitor.OpAtLeast || r.Threshold != -1 || r.Observed != -3 || r.Detail != "hard alarm" {
		t.Fatalf("alarm reason = %+v", r)
	}
}

func TestG7Boundaries(t *testing.T) {
	cal := func(f func(*monitor.CalibrationReport)) func(*monitor.Evidence) {
		return func(e *monitor.Evidence) { f(e.Calibration) }
	}
	runBoundaries(t, g7, []boundaryCase{
		{name: "days at the minimum", mut: func(e *monitor.Evidence) { e.Days = ip(14) }},
		{name: "days one below", mut: func(e *monitor.Evidence) { e.Days = ip(13) }, want: []monitor.Code{cDays}},

		// Paper judges unresolved breaks, not all of them.
		{name: "resolved breaks do not count", mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks, e.Reconciliation.Unresolved = 5, 0 }},
		{name: "one unresolved break", mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks, e.Reconciliation.Unresolved = 1, 1 }, want: []monitor.Code{cUnresolved}},
		{name: "unresolved at a changed maximum", th: func(t *monitor.Thresholds) { t.G7.MaxUnresolvedBreaks = 1 }, mut: func(e *monitor.Evidence) { e.Reconciliation.Unresolved = 1 }},

		{name: "one drift alarm", mut: func(e *monitor.Evidence) {
			e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftCUSUM, monitor.SeverityHard)}
		}, want: []monitor.Code{cDrift, monitor.CodeDriftCUSUM}},
		{name: "drift computed on fewer days than the gate demands", mut: func(e *monitor.Evidence) { e.Drift.Days = 13 }, want: []monitor.Code{cDays}},

		{name: "fills at the minimum", mut: func(e *monitor.Evidence) { e.Costs.Fills = 30 }},
		{name: "fills one below", mut: func(e *monitor.Evidence) { e.Costs.Fills = 29 }, want: []monitor.Code{cFills}},
		{name: "mean excess at the maximum", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = 3 }},
		{name: "mean excess just above", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = math.Nextafter(3, 4) }, want: []monitor.Code{cMean}},
		{name: "one cost alarm", mut: func(e *monitor.Evidence) { e.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}} }, want: []monitor.Code{cCostAlarms}},
		{name: "one unpriced fill", mut: func(e *monitor.Evidence) { e.Costs.Unpriced = []monitor.Unpriced{{ID: "t"}} }, want: []monitor.Code{cUnpriced}},

		{name: "matched orders at the minimum", mut: cal(func(c *monitor.CalibrationReport) { c.Matched = 10 })},
		{name: "matched orders one below", mut: cal(func(c *monitor.CalibrationReport) { c.Matched = 9 }), want: []monitor.Code{monitor.CodeCalibrationMatchedBelowMinimum}},
		{name: "match share at the minimum", mut: cal(func(c *monitor.CalibrationReport) { c.MatchShare = 0.8 })},
		{name: "match share just below", mut: cal(func(c *monitor.CalibrationReport) { c.MatchShare = math.Nextafter(0.8, 0) }), want: []monitor.Code{monitor.CodeCalibrationMatchShareBelowMin}},
		{name: "adverse price at the maximum", mut: cal(func(c *monitor.CalibrationReport) { c.MeanAdversePriceBPS = 5 })},
		{name: "adverse price just above", mut: cal(func(c *monitor.CalibrationReport) { c.MeanAdversePriceBPS = math.Nextafter(5, 6) }), want: []monitor.Code{monitor.CodeCalibrationAdversePriceAboveMax}},
		{name: "paper filled better than shadow", mut: cal(func(c *monitor.CalibrationReport) { c.MeanAdversePriceBPS = -40 })},
		{name: "size ratio deviation at the maximum", mut: cal(func(c *monitor.CalibrationReport) { c.SizeRatioDeviation = 0.2 })},
		{name: "size ratio deviation just above", mut: cal(func(c *monitor.CalibrationReport) { c.SizeRatioDeviation = math.Nextafter(0.2, 1) }), want: []monitor.Code{monitor.CodeCalibrationSizeRatioAboveMax}},
		{name: "calibration not a number", mut: cal(func(c *monitor.CalibrationReport) { c.MeanAdversePriceBPS, c.MatchShare = math.NaN(), math.NaN() }), want: []monitor.Code{cInvalid, cInvalid}},
		{name: "everything wrong with calibration", mut: cal(func(c *monitor.CalibrationReport) {
			c.Matched, c.MatchShare, c.MeanAdversePriceBPS, c.SizeRatioDeviation = 1, 0.1, 50, 0.9
		}), want: []monitor.Code{monitor.CodeCalibrationMatchedBelowMinimum, monitor.CodeCalibrationMatchShareBelowMin, monitor.CodeCalibrationAdversePriceAboveMax, monitor.CodeCalibrationSizeRatioAboveMax}},
		{name: "no calibration", mut: func(e *monitor.Evidence) { e.Calibration = nil }, want: []monitor.Code{cMissing}},

		{name: "parity and kill switch are not needed", mut: func(e *monitor.Evidence) { e.Parity, e.KillSwitch = nil, nil }},
		{name: "parity differences do not matter in paper", mut: func(e *monitor.Evidence) { e.Parity.Unexplained = 40 }},
		{name: "kill trips are not a paper condition", mut: func(e *monitor.Evidence) { e.KillSwitch.NonManualTrips = 3 }},
		{name: "no days, reconciliation, drift or costs", mut: func(e *monitor.Evidence) {
			e.Days, e.Reconciliation, e.Drift, e.Costs = nil, nil, nil, nil
		}, want: []monitor.Code{cMissing, cMissing, cMissing, cMissing}},
	})
	res := monitor.Evaluate(thresholds().G7, passing())
	if len(res.Waived) != 0 {
		t.Fatalf("waived = %v; paper costs are checked against an independent model", res.Waived)
	}
}

func TestG7ReasonsForCalibration(t *testing.T) {
	ev := passing()
	ev.Calibration = &monitor.CalibrationReport{Matched: 4, MatchShare: 0.5, MeanAdversePriceBPS: 7.5, SizeRatioDeviation: 0.3}
	res := monitor.Evaluate(thresholds().G7, ev)
	want := []monitor.Reason{
		{Gate: monitor.IDG7, Code: monitor.CodeCalibrationMatchedBelowMinimum, Metric: "calibration.matched", Op: monitor.OpAtLeast, Threshold: 10, Observed: 4},
		{Gate: monitor.IDG7, Code: monitor.CodeCalibrationMatchShareBelowMin, Metric: "calibration.match_share", Op: monitor.OpAtLeast, Threshold: 0.8, Observed: 0.5},
		{Gate: monitor.IDG7, Code: monitor.CodeCalibrationAdversePriceAboveMax, Metric: "calibration.mean_adverse_price_bps", Op: monitor.OpAtMost, Threshold: 5, Observed: 7.5},
		{Gate: monitor.IDG7, Code: monitor.CodeCalibrationSizeRatioAboveMax, Metric: "calibration.size_ratio_deviation", Op: monitor.OpAtMost, Threshold: 0.2, Observed: 0.3},
	}
	if !reflect.DeepEqual(res.Reasons, want) {
		t.Fatalf("reasons\n got %+v\nwant %+v", res.Reasons, want)
	}
}

func TestG8Boundaries(t *testing.T) {
	sharpe := func(lo, hi float64) func(*monitor.Evidence) {
		return func(e *monitor.Evidence) { e.LiveSharpe.Lo, e.LiveSharpe.Hi = lo, hi }
	}
	runBoundaries(t, g8, []boundaryCase{
		{name: "days at the minimum", mut: func(e *monitor.Evidence) { e.Days = ip(56) }},
		{name: "days one below", mut: func(e *monitor.Evidence) { e.Days = ip(55) }, want: []monitor.Code{cDays}},
		{name: "a shadow-length record is too short", mut: func(e *monitor.Evidence) { e.Days = ip(14) }, want: []monitor.Code{cDays}},

		{name: "one break", mut: func(e *monitor.Evidence) { e.Reconciliation.Breaks = 1 }, want: []monitor.Code{cBreaks}},
		{name: "one drift alarm", mut: func(e *monitor.Evidence) {
			e.Drift.Alarms = []monitor.Alarm{alarm(monitor.CodeDriftVolatilityOutsideBand, monitor.SeveritySoft)}
		}, want: []monitor.Code{cDrift, monitor.CodeDriftVolatilityOutsideBand}},

		{name: "drift computed on the gate's minimum days", mut: func(e *monitor.Evidence) { e.Drift.Days = 56 }},
		{name: "drift computed on fewer days than the gate demands", mut: func(e *monitor.Evidence) { e.Drift.Days = 55 }, want: []monitor.Code{cDays}},
		{name: "drift computed on a shadow-length record", mut: func(e *monitor.Evidence) { e.Drift.Days = 20 }, want: []monitor.Code{cDays}},
		{name: "interval computed on the gate's minimum days", mut: func(e *monitor.Evidence) { e.LiveSharpe.Days = 56 }},
		{name: "interval computed on fewer days than the gate demands", mut: func(e *monitor.Evidence) { e.LiveSharpe.Days = 55 }, want: []monitor.Code{cDays}},
		{name: "interval computed on a short record and also too low", mut: func(e *monitor.Evidence) { e.LiveSharpe.Days, e.LiveSharpe.Lo, e.LiveSharpe.Hi = 20, -1, 0.1 },
			want: []monitor.Code{cDays, monitor.CodeLiveSharpeBelowEvaluationBound}},

		{name: "fills at the minimum", mut: func(e *monitor.Evidence) { e.Costs.Fills = 60 }},
		{name: "fills one below", mut: func(e *monitor.Evidence) { e.Costs.Fills = 59 }, want: []monitor.Code{cFills}},
		{name: "mean excess at the maximum", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = 3 }},
		{name: "mean excess just above", mut: func(e *monitor.Evidence) { e.Costs.Overall.Excess.Mean = math.Nextafter(3, 4) }, want: []monitor.Code{cMean}},
		{name: "one cost alarm", mut: func(e *monitor.Evidence) { e.Costs.Alarms = []monitor.CostAlarm{{Scope: "overall"}} }, want: []monitor.Code{cCostAlarms}},

		// The interval must not exclude the evaluation's bound from above: fail only when its upper end is below it.
		{name: "interval upper end at the bound", mut: sharpe(-3, 0.5)},
		{name: "interval upper end just below the bound", mut: sharpe(-3, math.Nextafter(0.5, 0)), want: []monitor.Code{monitor.CodeLiveSharpeBelowEvaluationBound}},
		{name: "interval holding the bound", mut: sharpe(0.1, 2)},
		{name: "interval wholly above the bound", mut: sharpe(1, 3)},
		{name: "interval wholly below the bound", mut: sharpe(-2, 0.1), want: []monitor.Code{monitor.CodeLiveSharpeBelowEvaluationBound}},
		{name: "interval inverted", mut: sharpe(2, 1), want: []monitor.Code{cInvalid}},
		{name: "interval not finite", mut: sharpe(math.Inf(-1), math.NaN()), want: []monitor.Code{cInvalid}},
		{name: "interval at the wrong level", mut: func(e *monitor.Evidence) { e.LiveSharpe.Level = 0.95 }, want: []monitor.Code{monitor.CodeLiveSharpeLevelMismatch}},
		{name: "interval level within rounding", mut: func(e *monitor.Evidence) { e.LiveSharpe.Level = 0.9 + 1e-12 }},
		{name: "interval level not finite", mut: func(e *monitor.Evidence) { e.LiveSharpe.Level = math.NaN() }, want: []monitor.Code{cInvalid}},
		{name: "a negative bound", mut: func(e *monitor.Evidence) {
			e.EvaluationSharpeLowerBound = fp(-1)
			e.LiveSharpe.Lo, e.LiveSharpe.Hi = -3, -1.5
		}, want: []monitor.Code{monitor.CodeLiveSharpeBelowEvaluationBound}},
		{name: "no live interval", mut: func(e *monitor.Evidence) { e.LiveSharpe = nil }, want: []monitor.Code{cMissing}},
		{name: "no evaluation bound", mut: func(e *monitor.Evidence) { e.EvaluationSharpeLowerBound = nil }, want: []monitor.Code{cMissing}},
		{name: "evaluation bound not finite", mut: func(e *monitor.Evidence) { e.EvaluationSharpeLowerBound = fp(math.Inf(1)) }, want: []monitor.Code{cInvalid}},

		{name: "no parity, calibration or kill switch needed", mut: func(e *monitor.Evidence) { e.Parity, e.Calibration, e.KillSwitch = nil, nil, nil }},
		{name: "no days, reconciliation, drift or costs", mut: func(e *monitor.Evidence) { e.Days, e.Reconciliation, e.Drift, e.Costs = nil, nil, nil, nil },
			want: []monitor.Code{cMissing, cMissing, cMissing, cMissing}},
	})
}

func TestG8LiveSharpeReasons(t *testing.T) {
	ev := passing()
	ev.LiveSharpe.Hi = 0.25
	res := monitor.Evaluate(thresholds().G8, ev)
	want := monitor.Reason{Gate: monitor.IDG8, Code: monitor.CodeLiveSharpeBelowEvaluationBound, Metric: "live_sharpe.hi", Op: monitor.OpAtLeast, Threshold: 0.5, Observed: 0.25}
	if len(res.Reasons) != 1 || res.Reasons[0] != want {
		t.Fatalf("reasons = %+v", res.Reasons)
	}
	ev = passing()
	ev.LiveSharpe.Level = 0.95
	res = monitor.Evaluate(thresholds().G8, ev)
	want = monitor.Reason{Gate: monitor.IDG8, Code: monitor.CodeLiveSharpeLevelMismatch, Metric: "live_sharpe.level", Op: monitor.OpEqual, Threshold: 0.9, Observed: 0.95}
	if len(res.Reasons) != 1 || res.Reasons[0] != want {
		t.Fatalf("reasons = %+v", res.Reasons)
	}
}

// A gate whose own thresholds are invalid fails with config_invalid and does
// not look at the evidence, so a typo can never loosen it.
func TestEvaluateRefusesAnInvalidGate(t *testing.T) {
	th := thresholds()
	th.G6.MinDays = 0
	res := monitor.Evaluate(th.G6, passing())
	if res.Passed || len(res.Reasons) != 1 || res.Reasons[0].Code != monitor.CodeConfigInvalid || res.Reasons[0].Gate != monitor.IDG6 || res.Reasons[0].Detail == "" {
		t.Fatalf("result = %+v", res)
	}
	th = thresholds()
	th.G8.LiveSharpeLevel = 1.5
	if res := monitor.Evaluate(th.G8, passing()); res.Passed || res.Reasons[0].Code != monitor.CodeConfigInvalid {
		t.Fatalf("result = %+v", res)
	}
	th = thresholds()
	th.G7.MinMatchShare = 0
	if res := monitor.Evaluate(th.G7, passing()); res.Passed || res.Reasons[0].Code != monitor.CodeConfigInvalid {
		t.Fatalf("result = %+v", res)
	}
}

func TestThresholdsListTheGatesInOrder(t *testing.T) {
	gs := thresholds().Gates()
	if len(gs) != 3 || gs[0].ID() != monitor.IDG6 || gs[1].ID() != monitor.IDG7 || gs[2].ID() != monitor.IDG8 {
		t.Fatalf("gates = %+v", gs)
	}
	// Each gate evaluates the same evidence on its own terms.
	for _, g := range gs {
		if res := monitor.Evaluate(g, passing()); !res.Passed {
			t.Fatalf("%s did not pass the passing evidence: %+v", g.ID(), res)
		}
	}
}

// Evidence that passes one stage does not pass the next merely by being
// longer: G8 asks for more days than G6 and G7.
func TestDefaultsAskMoreOfLiveThanOfShadow(t *testing.T) {
	th := thresholds()
	if !(th.G8.MinDays > th.G6.MinDays) || !(th.G8.MinFills > th.G6.MinFills) {
		t.Fatalf("G8 does not demand more than G6: %+v %+v", th.G8, th.G6)
	}
}

func TestResultAndEvidenceSerialise(t *testing.T) {
	ev := passing()
	ev.Days = ip(3)
	res := monitor.Evaluate(thresholds().G6, ev)
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var back monitor.Result
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res, back) {
		t.Fatalf("result changed in the round trip\n%s\n%+v\n%+v", raw, res, back)
	}
	// A pass has an empty list of reasons, not null.
	raw, _ = json.Marshal(monitor.Evaluate(thresholds().G7, passing()))
	var generic map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	if rs, ok := generic["reasons"].([]any); !ok || len(rs) != 0 || generic["passed"] != true {
		t.Fatalf("passing result = %s", raw)
	}
	// Evidence survives JSON too, so the service can store what it judged.
	raw, err = json.Marshal(passing())
	if err != nil {
		t.Fatal(err)
	}
	var ev2 monitor.Evidence
	if err := json.Unmarshal(raw, &ev2); err != nil {
		t.Fatal(err)
	}
	if res := monitor.Evaluate(thresholds().G8, ev2); !res.Passed {
		t.Fatalf("round-tripped evidence no longer passes: %+v", res)
	}
}

// ---- reconciliation and kill switch summaries --------------------------------------------

func brk(kind portfolio.BreakKind) portfolio.Break {
	return portfolio.Break{Kind: kind, Venue: "nse", Instrument: instrument.ID("nse:nfo:IDX-FUT"), Book: d("1"), Statement: d("2")}
}

func TestSummarizeBreaks(t *testing.T) {
	asOf := t0.Add(10 * time.Hour)
	records := []monitor.BreakRecord{
		{Break: brk(portfolio.SizeMismatch), DetectedAt: t0, ResolvedAt: t0.Add(time.Hour)},                              // resolved
		{Break: brk(portfolio.MissingPosition), DetectedAt: t0.Add(2 * time.Hour)},                                       // open for 8 h
		{Break: brk(portfolio.BalanceMismatch), DetectedAt: t0.Add(9 * time.Hour)},                                       // open for 1 h
		{Break: brk(portfolio.UnknownInstrument), DetectedAt: t0.Add(4 * time.Hour), ResolvedAt: t0.Add(11 * time.Hour)}, // resolved after asOf: open at asOf, for 6 h
	}
	r, err := monitor.SummarizeBreaks(records, asOf)
	if err != nil {
		t.Fatal(err)
	}
	if r.Breaks != 4 || r.Unresolved != 3 || r.LongestUnresolved.Std() != 8*time.Hour {
		t.Fatalf("summary = %+v", r)
	}
	// The same break once its resolution has happened is resolved.
	r, _ = monitor.SummarizeBreaks(records, t0.Add(12*time.Hour))
	if r.Unresolved != 2 {
		t.Fatalf("summary at 12h = %+v", r)
	}
	// No breaks.
	r, err = monitor.SummarizeBreaks(nil, asOf)
	if err != nil || r != (monitor.Reconciliation{}) {
		t.Fatalf("summary of nothing = %+v, %v", r, err)
	}
	// A break resolved at the instant of the evaluation is resolved.
	r, _ = monitor.SummarizeBreaks([]monitor.BreakRecord{{Break: brk(portfolio.SizeMismatch), DetectedAt: t0, ResolvedAt: asOf}}, asOf)
	if r.Breaks != 1 || r.Unresolved != 0 || r.LongestUnresolved != 0 {
		t.Fatalf("a break resolved at asOf counts as open: %+v", r)
	}
}

func TestBreakRecordOpenAt(t *testing.T) {
	b := monitor.BreakRecord{Break: brk(portfolio.SizeMismatch), DetectedAt: t0, ResolvedAt: t0.Add(time.Hour)}
	for _, tc := range []struct {
		at   time.Time
		want bool
	}{
		{t0.Add(-time.Second), false}, // not yet detected
		{t0, true},
		{t0.Add(time.Hour - time.Nanosecond), true},
		{t0.Add(time.Hour), false},
		{t0.Add(2 * time.Hour), false},
	} {
		if got := b.OpenAt(tc.at); got != tc.want {
			t.Errorf("OpenAt(%v) = %v, want %v", tc.at, got, tc.want)
		}
	}
	unresolved := monitor.BreakRecord{DetectedAt: t0}
	if !unresolved.OpenAt(t0.Add(1000 * time.Hour)) {
		t.Error("an unresolved break must be open")
	}
}

func TestSummarizeBreaksRejectsInconsistentRecords(t *testing.T) {
	asOf := t0.Add(time.Hour)
	for name, rec := range map[string]monitor.BreakRecord{
		"no detection time":    {Break: brk(portfolio.SizeMismatch)},
		"resolved before seen": {Break: brk(portfolio.SizeMismatch), DetectedAt: t0.Add(30 * time.Minute), ResolvedAt: t0.Add(10 * time.Minute)},
		"detected in future":   {Break: brk(portfolio.SizeMismatch), DetectedAt: asOf.Add(time.Nanosecond)},
	} {
		if _, err := monitor.SummarizeBreaks([]monitor.BreakRecord{rec}, asOf); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func transition(event risk.Event, cause risk.Cause, scope risk.Scope) risk.Transition {
	return risk.Transition{At: t0, Scope: scope, Event: event, Cause: cause}
}

func TestSummarizeKillSwitch(t *testing.T) {
	strategy := risk.StrategyScope("s1")
	ts := []risk.Transition{
		transition(risk.EventTrip, risk.CauseStrategyDrawdown, strategy),           // counts, and by drawdown
		transition(risk.EventTrip, risk.CauseStrategyDailyLoss, strategy),          // counts
		transition(risk.EventTrip, risk.CauseAccountMarginUse, risk.GlobalScope()), // counts
		transition(risk.EventEngage, risk.CauseManual, strategy),                   // a human engaged: not a trip
		transition(risk.EventTrip, risk.CauseManual, strategy),                     // manual cause: excluded
		transition(risk.EventHold, risk.CauseDisconnected, risk.VenueScope("nse")),
		transition(risk.EventHold, risk.CauseReconciliationBreak, risk.VenueScope("nse")),
		transition(risk.EventClear, risk.CauseDisconnected, risk.VenueScope("nse")),
		transition(risk.EventRearm, risk.CauseStrategyDrawdown, strategy),
		transition(risk.EventResolve, risk.CauseReconciliationBreak, risk.VenueScope("nse")),
		transition(risk.EventTrip, risk.CauseStrategyDrawdown, strategy), // a second drawdown trip
	}
	k := monitor.SummarizeKillSwitch(ts)
	if k.NonManualTrips != 4 || k.DrawdownTrips != 2 {
		t.Fatalf("summary = %+v", k)
	}
	if k := monitor.SummarizeKillSwitch(nil); k != (monitor.KillSummary{}) {
		t.Fatalf("summary of nothing = %+v", k)
	}
}
