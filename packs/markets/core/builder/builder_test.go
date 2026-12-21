package builder

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/scenarios"
)

func TestEvaluateDemoDraftDefinedRiskVerticalSpread(t *testing.T) {
	draft := DemoDraft()

	ev1, err := Evaluate(draft, 10000)
	if err != nil {
		t.Fatalf("Evaluate(DemoDraft): %v", err)
	}
	ev2, err := Evaluate(draft, 10000)
	if err != nil {
		t.Fatalf("Evaluate(DemoDraft, 2): %v", err)
	}

	// Deterministic output.
	if !reflect.DeepEqual(ev1, ev2) {
		t.Fatal("Evaluate is not deterministic across repeated runs")
	}

	if !ev1.BoundedDownside || !ev1.BoundedUpside {
		t.Fatalf("expected vertical spread to have bounded downside & upside, got down=%v up=%v", ev1.BoundedDownside, ev1.BoundedUpside)
	}
	if math.Abs(ev1.WorstCaseLoss-5000) > 1e-6 {
		t.Fatalf("expected WorstCaseLoss=5000, got %.2f", ev1.WorstCaseLoss)
	}
	if math.Abs(ev1.BestCaseOutcome-5000) > 1e-6 {
		t.Fatalf("expected BestCaseOutcome=5000, got %.2f", ev1.BestCaseOutcome)
	}
	if !ev1.FitsDraftCap || !ev1.FitsAccountCap {
		t.Fatalf("expected spread to fit draft cap (6000) and account cap (10000), got draft=%v account=%v", ev1.FitsDraftCap, ev1.FitsAccountCap)
	}
	if len(ev1.PayoffCurve) != 9 {
		t.Fatalf("expected 9 payoff curve points, got %d", len(ev1.PayoffCurve))
	}
	if ev1.PayoffCurve[0].SpotMovePct != -20 || ev1.PayoffCurve[8].SpotMovePct != 20 {
		t.Fatalf("unexpected payoff curve bounds: first=%+v last=%+v", ev1.PayoffCurve[0], ev1.PayoffCurve[8])
	}

	if ev1.UpperExitResult == nil || !ev1.UpperExitResult.Valid || math.Abs(ev1.UpperExitResult.TriggerAmount-2500) > 1e-6 {
		t.Fatalf("unexpected UpperExitResult: %+v", ev1.UpperExitResult)
	}
	if ev1.StopLossResult == nil || !ev1.StopLossResult.Valid || math.Abs(ev1.StopLossResult.TriggerAmount-3000) > 1e-6 {
		t.Fatalf("unexpected StopLossResult: %+v", ev1.StopLossResult)
	}
	if ev1.Disclaimer != RuleDraftDisclaimer {
		t.Fatalf("unexpected disclaimer: %q", ev1.Disclaimer)
	}

	// Account cap tighter than worst-case loss must report FitsAccountCap=false.
	evTight, err := Evaluate(draft, 4000)
	if err != nil {
		t.Fatalf("Evaluate(tight cap): %v", err)
	}
	if evTight.FitsAccountCap {
		t.Fatal("expected FitsAccountCap=false when WorstCaseLoss 5000 > accountMaxWorstCase 4000")
	}

	// JSON marshaling succeeds cleanly (no NaN/Inf).
	if _, err := json.Marshal(ev1); err != nil {
		t.Fatalf("json.Marshal(Evaluation): %v", err)
	}
}

func TestUnboundedDownsideRejectsPctOfBoundStopLoss(t *testing.T) {
	cases := []struct {
		name string
		legs []LegSpec
	}{
		{
			name: "naked short option call",
			legs: []LegSpec{{
				Symbol:     "SYNTH_IDX_22000CE",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindOptionCall,
				Side:       SideSell,
				Qty:        1,
				Strike:     22000,
				ExpiryDays: 10,
				EntryPrice: 240,
				Spot:       22000,
				ImpliedVol: 0.16,
				LotSize:    50,
			}},
		},
		{
			name: "short future",
			legs: []LegSpec{{
				Symbol:     "SYNTH_IDX_FUT",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindFuture,
				Side:       SideSell,
				Qty:        1,
				EntryPrice: 22000,
				Spot:       22000,
				LotSize:    50,
			}},
		},
		{
			name: "naked short option put approaching zero spot",
			legs: []LegSpec{{
				Symbol:     "SYNTH_IDX_22000PE",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindOptionPut,
				Side:       SideSell,
				Qty:        1,
				Strike:     22000,
				ExpiryDays: 10,
				EntryPrice: 220,
				Spot:       22000,
				ImpliedVol: 0.16,
				LotSize:    50,
			}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			draft := RuleDraft{
				ID:               "test-unbounded-down",
				Name:             tc.name,
				Underlying:       "SYNTH_IDX",
				Currency:         "INR",
				Legs:             tc.legs,
				MaxLossCap:       25000,
				StopLossExit:     &ExitTarget{Mode: ModePctOfBound, Value: 50, Enabled: true},
				ReduceOnlyOnExit: true,
			}

			ev, err := Evaluate(draft, 50000)
			if err != nil {
				t.Fatalf("Evaluate: %v", err)
			}
			if ev.BoundedDownside {
				t.Fatalf("expected BoundedDownside=false for %s", tc.name)
			}
			if ev.FitsDraftCap || ev.FitsAccountCap {
				t.Fatalf("expected FitsDraftCap=false & FitsAccountCap=false for unbounded downside, got draft=%v acct=%v", ev.FitsDraftCap, ev.FitsAccountCap)
			}
			if ev.StopLossResult == nil || ev.StopLossResult.Valid {
				t.Fatalf("expected pct_of_bound stop-loss to be rejected, got %+v", ev.StopLossResult)
			}
			if ev.StopLossResult.ProblemCode != ProblemAmountOnlyUnboundedDownside {
				t.Fatalf("ProblemCode = %q, want %q", ev.StopLossResult.ProblemCode, ProblemAmountOnlyUnboundedDownside)
			}
			if !strings.Contains(strings.ToLower(ev.StopLossResult.ProblemMessage), "currency amount") {
				t.Fatalf("expected ProblemMessage to instruct explicit currency amount, got %q", ev.StopLossResult.ProblemMessage)
			}

			// Explicit currency amount mode MUST succeed even with unbounded downside.
			draft.StopLossExit = &ExitTarget{Mode: ModeAmount, Value: 7500, Enabled: true}
			evAmt, err := Evaluate(draft, 50000)
			if err != nil {
				t.Fatalf("Evaluate(amount mode): %v", err)
			}
			if evAmt.StopLossResult == nil || !evAmt.StopLossResult.Valid || evAmt.StopLossResult.TriggerAmount != 7500 {
				t.Fatalf("expected amount mode stop-loss to succeed with 7500, got %+v", evAmt.StopLossResult)
			}
		})
	}
}

func TestUnboundedUpsideRejectsPctOfBoundUpperExit(t *testing.T) {
	draft := RuleDraft{
		ID:         "test-long-option",
		Name:       "Long Synthetic Option",
		Underlying: "SYNTH_IDX",
		Currency:   "INR",
		Legs: []LegSpec{{
			Symbol:     "SYNTH_IDX_22000CE",
			Underlying: "SYNTH_IDX",
			Kind:       scenarios.KindOptionCall,
			Side:       SideBuy,
			Qty:        1,
			Strike:     22000,
			ExpiryDays: 14,
			EntryPrice: 280,
			Spot:       22000,
			ImpliedVol: 0.16,
			LotSize:    50,
		}},
		MaxLossCap:       15000,
		UpperExit:        &ExitTarget{Mode: ModePctOfBound, Value: 50, Enabled: true},
		StopLossExit:     &ExitTarget{Mode: ModePctOfBound, Value: 50, Enabled: true},
		ReduceOnlyOnExit: true,
	}

	ev, err := Evaluate(draft, 20000)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !ev.BoundedDownside {
		t.Fatal("expected long option to have bounded downside")
	}
	if ev.BoundedUpside {
		t.Fatal("expected long option to have unbounded upside")
	}
	if ev.UpperExitResult == nil || ev.UpperExitResult.Valid || ev.UpperExitResult.ProblemCode != ProblemAmountOnlyUnboundedUpside {
		t.Fatalf("expected UpperExitResult rejected with %q, got %+v", ProblemAmountOnlyUnboundedUpside, ev.UpperExitResult)
	}
	if ev.StopLossResult == nil || !ev.StopLossResult.Valid || math.Abs(ev.StopLossResult.TriggerAmount-7000) > 1e-6 {
		t.Fatalf("expected StopLossResult valid with 50%% of 14000 = 7000, got %+v", ev.StopLossResult)
	}
}

func TestPutCreditSpreadIsBoundedBothSides(t *testing.T) {
	draft := RuleDraft{
		ID:         "put-spread",
		Name:       "Synthetic Put Credit Spread",
		Underlying: "SYNTH_IDX",
		Currency:   "INR",
		Legs: []LegSpec{
			{
				Symbol:     "SYNTH_IDX_22000PE",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindOptionPut,
				Side:       SideSell,
				Qty:        1,
				Strike:     22000,
				ExpiryDays: 10,
				EntryPrice: 220,
				Spot:       22000,
				ImpliedVol: 0.16,
				LotSize:    50,
			},
			{
				Symbol:     "SYNTH_IDX_21800PE",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindOptionPut,
				Side:       SideBuy,
				Qty:        1,
				Strike:     21800,
				ExpiryDays: 10,
				EntryPrice: 140,
				Spot:       22000,
				ImpliedVol: 0.16,
				LotSize:    50,
			},
		},
		MaxLossCap:       7000,
		UpperExit:        &ExitTarget{Mode: ModePctOfBound, Value: 50, Enabled: true},
		StopLossExit:     &ExitTarget{Mode: ModePctOfBound, Value: 75, Enabled: true},
		ReduceOnlyOnExit: true,
	}

	ev, err := Evaluate(draft, 10000)
	if err != nil {
		t.Fatalf("Evaluate(put spread): %v", err)
	}
	if !ev.BoundedDownside || !ev.BoundedUpside {
		t.Fatalf("expected put credit spread bounded on both sides, got down=%v up=%v", ev.BoundedDownside, ev.BoundedUpside)
	}
	// Net credit = 80 * 50 = 4000. Spread width = 200 * 50 = 10000. Max loss = 6000.
	if math.Abs(ev.BestCaseOutcome-4000) > 1e-6 {
		t.Fatalf("expected BestCaseOutcome=4000, got %.2f", ev.BestCaseOutcome)
	}
	if math.Abs(ev.WorstCaseLoss-6000) > 1e-6 {
		t.Fatalf("expected WorstCaseLoss=6000, got %.2f", ev.WorstCaseLoss)
	}
	if ev.UpperExitResult == nil || !ev.UpperExitResult.Valid || math.Abs(ev.UpperExitResult.TriggerAmount-2000) > 1e-6 {
		t.Fatalf("unexpected UpperExitResult: %+v", ev.UpperExitResult)
	}
	if ev.StopLossResult == nil || !ev.StopLossResult.Valid || math.Abs(ev.StopLossResult.TriggerAmount-4500) > 1e-6 {
		t.Fatalf("unexpected StopLossResult: %+v", ev.StopLossResult)
	}
}

func TestEvaluateValidationErrorsAndWarnings(t *testing.T) {
	if _, err := Evaluate(RuleDraft{}, 0); err == nil {
		t.Fatal("expected error for empty legs")
	}

	badSide := DemoDraft()
	badSide.Legs[0].Side = "hold"
	if _, err := Evaluate(badSide, 0); err == nil {
		t.Fatal("expected error for invalid side")
	}

	badQty := DemoDraft()
	badQty.Legs[0].Qty = -1
	if _, err := Evaluate(badQty, 0); err == nil {
		t.Fatal("expected error for non-positive qty")
	}

	badTime := DemoDraft()
	badTime.TimeExitLocal = "25:99"
	if _, err := Evaluate(badTime, 0); err == nil {
		t.Fatal("expected error for invalid time_exit_local")
	}

	noReduce := DemoDraft()
	noReduce.ReduceOnlyOnExit = false
	ev, err := Evaluate(noReduce, 0)
	if err != nil {
		t.Fatalf("Evaluate(noReduce): %v", err)
	}
	foundReduceWarn := false
	for _, w := range ev.Warnings {
		if strings.Contains(w, "reduce_only_on_exit") {
			foundReduceWarn = true
		}
	}
	if !foundReduceWarn {
		t.Fatalf("expected warning about reduce_only_on_exit=false, got %v", ev.Warnings)
	}
}
