// From fairstake/trader/pkg/tca/tca_test.go, 6 Dec 2026; changes: adapted to
// core/tca types and pure deterministic RecordID.
package tca

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func q(bid, ask float64) Benchmark {
	return Known(Quote{Bid: bid, Ask: ask, SourceTime: t0, SourceClock: "exchange", CapturedAt: t0})
}

func p(v int64) *int64 { return &v }

// A half-paisa mid stays exact: bid 100.00 / ask 100.05 has mid 100.025, and
// 10 units bought at 100.05 cost 10 * (100.05 - 100.025) = 0.25 exactly.
// Rounding is applied once, half away from zero.
func TestHalfPaisaMidIsExact(t *testing.T) {
	s := Compute(Input{
		Side: SideBuy, OrderedUnits: 10, FilledUnits: 10, AvgFillPrice: 100.05,
		Decision: q(100.00, 100.05), Arrival: q(100.00, 100.05), End: Unknown("-"), ExplicitCharges: p(0),
	})
	if v, _ := s.Execution.Value(); v != 25 {
		t.Fatalf("execution = %d paise, want 25", v)
	}
	// 3 units * 0.025 = 0.075 -> 7.5 paise -> 8 away from zero; a sell of the
	// same is -8.
	buy := Compute(Input{Side: SideBuy, OrderedUnits: 3, FilledUnits: 3, AvgFillPrice: 100.05, Arrival: q(100.00, 100.05), ExplicitCharges: p(0)})
	sell := Compute(Input{Side: SideSell, OrderedUnits: 3, FilledUnits: 3, AvgFillPrice: 100.05, Arrival: q(100.00, 100.05), ExplicitCharges: p(0)})
	if b, _ := buy.Execution.Value(); b != 8 {
		t.Fatalf("buy execution = %d, want 8", b)
	}
	if v, _ := sell.Execution.Value(); v != -8 {
		t.Fatalf("sell execution = %d, want -8", v)
	}
}

// Buying and selling the same fill against the same quote are exact mirrors.
func TestSellIsTheMirrorOfBuy(t *testing.T) {
	in := Input{OrderedUnits: 50, FilledUnits: 50, AvgFillPrice: 80.35, Decision: q(79.9, 80.1), Arrival: q(80.0, 80.2), ExplicitCharges: p(1234)}
	in.Side = SideBuy
	b := Compute(in)
	in.Side = SideSell
	s := Compute(in)
	for name, pair := range map[string][2]Amount{"delay": {b.Delay, s.Delay}, "execution": {b.Execution, s.Execution}} {
		x, _ := pair[0].Value()
		y, _ := pair[1].Value()
		if x != -y {
			t.Errorf("%s: buy %d, sell %d", name, x, y)
		}
	}
	// Charges are a cost on both sides.
	bi, _ := b.Implementation.Value()
	si, _ := s.Implementation.Value()
	if bi+si != 2*1234 {
		t.Errorf("implementation buy %d + sell %d, want 2 * charges", bi, si)
	}
}

// Unknown benchmarks give unknown components, never zero, and the reason names
// what is missing.
func TestUnknownBenchmarksGiveUnknownComponents(t *testing.T) {
	s := Compute(Input{
		Side: SideBuy, OrderedUnits: 100, FilledUnits: 60, AvgFillPrice: 10,
		Decision: Unknown("no evidence"), Arrival: Unknown("no quote"),
		End: Unknown("no end quote"), ExplicitCharges: nil, ChargesReason: "route not priced",
	})
	for name, a := range map[string]Amount{
		"implementation": s.Implementation, "delay": s.Delay, "execution": s.Execution, "half spread": s.QuotedHalfSpread,
		"residual": s.ExecutionResidual, "opportunity": s.Opportunity, "charges": s.ExplicitCharges, "total": s.ImplementationWithOpportunity,
	} {
		if a.Known() || a.UnknownReason == nil || *a.UnknownReason == "" {
			t.Errorf("%s = %+v, want unknown with a reason", name, a)
		}
	}
	if !strings.Contains(*s.Delay.UnknownReason, "no evidence") || !strings.Contains(*s.Delay.UnknownReason, "no quote") {
		t.Errorf("delay reason = %q", *s.Delay.UnknownReason)
	}
	if s.UnexecutedUnits != 40 {
		t.Errorf("unexecuted = %d, want 40", s.UnexecutedUnits)
	}
	for _, bad := range []Quote{{Bid: 0, Ask: 10, SourceTime: t0}, {Bid: 11, Ask: 10, SourceTime: t0}, {Bid: 10, Ask: 11}} {
		if b := Known(bad); b.Status != "unknown" || b.Reason == "" {
			t.Errorf("Known(%+v) = %+v, want unknown", bad, b)
		}
	}
}

// A child with no fill has exact zero price components and, with a decision
// and end quote, a separate opportunity cost on the whole order.
func TestNoFillIsOpportunityCostOnly(t *testing.T) {
	s := Compute(Input{Side: SideBuy, OrderedUnits: 100, Decision: q(49.9, 50.1), Arrival: q(49.9, 50.1), End: q(50.9, 51.1), ExplicitCharges: p(0)})
	for name, a := range map[string]Amount{"implementation": s.Implementation, "delay": s.Delay, "execution": s.Execution} {
		if v, ok := a.Value(); !ok || v != 0 {
			t.Errorf("%s = %+v, want known 0", name, a)
		}
	}
	if v, ok := s.Opportunity.Value(); !ok || v != 10000 {
		t.Errorf("opportunity = %v %v, want 10000 paise", v, ok)
	}
	if v, ok := s.ImplementationWithOpportunity.Value(); !ok || v != 10000 {
		t.Errorf("total = %v %v", v, ok)
	}
}

func TestAggregateNeverSumsPartially(t *testing.T) {
	a := Compute(Input{Side: SideBuy, OrderedUnits: 10, FilledUnits: 10, AvgFillPrice: 100, Decision: q(99, 101), Arrival: q(99, 101), ExplicitCharges: p(100)})
	b := Compute(Input{Side: SideSell, OrderedUnits: 10, FilledUnits: 10, AvgFillPrice: 100, Decision: Unknown("x"), Arrival: q(99, 101), ExplicitCharges: p(100)})
	agg := Aggregate([]Shortfall{a, b})
	if agg.Implementation.Known() || agg.Delay.Known() {
		t.Fatalf("aggregate of a known and an unknown child must be unknown: %+v", agg)
	}
	if v, ok := agg.ExplicitCharges.Value(); !ok || v != 200 {
		t.Fatalf("charges = %v %v, want 200", v, ok)
	}
	if v, ok := agg.Execution.Value(); !ok || v != 0 {
		t.Fatalf("execution = %v %v", v, ok)
	}
}

// Brokerage is charged once per executed child order however it filled: three
// fills of a flat-brokerage option order pay one ₹20, not three.
func TestChildOrderChargesBrokerageOnce(t *testing.T) {
	f := loadFixture(t)
	c := ChildOrder{
		ChildID: "c", Route: RouteXTS, Segment: SegmentOptions, Side: SideBuy,
		Fills: []Fill{{Qty: 25, Price: 10}, {Qty: 25, Price: 10}, {Qty: 25, Price: 10}},
	}
	cc, err := ChildOrderCharges(f.RateCard, c)
	if err != nil {
		t.Fatal(err)
	}
	var brokerage float64
	for _, l := range cc.Lines {
		if l.Code == CodeBrokerage {
			brokerage = l.Amount
		}
	}
	if brokerage != 20 || cc.BrokerageOrders != 1 {
		t.Fatalf("brokerage = %v over %d orders, want 20 over 1", brokerage, cc.BrokerageOrders)
	}
	if _, err := ChildOrderCharges(f.RateCard, ChildOrder{ChildID: "empty", Route: RouteXTS, Segment: SegmentOptions, Side: SideBuy}); err == nil {
		t.Fatal("a child with no fill was priced")
	}
}

func TestSettlementCharges(t *testing.T) {
	f := loadFixture(t)
	for _, tc := range []struct {
		name string
		s    Settlement
		want int64
	}{
		{"exercised ITM option", Settlement{Kind: SettleExercise, Segment: SegmentOptions, Units: 75, Intrinsic: 36}, 270},
		{"assigned short", Settlement{Kind: SettleAssignment, Segment: SegmentOptions, Units: 75, Intrinsic: 36}, 0},
		{"expired worthless", Settlement{Kind: SettleExpireWorthless, Segment: SegmentOptions, Units: 75}, 0},
		{"future held to expiry", Settlement{Kind: SettleFuturesExpiry, Segment: SegmentFutures, Units: 25}, 0},
	} {
		got := SettleCharges(f.RateCard, tc.s)
		if got.TotalPaise != tc.want || len(got.NotModelled) == 0 {
			t.Errorf("%s: %+v, want %d paise and the unmodelled charges named", tc.name, got, tc.want)
		}
	}
}

func TestRoundingRules(t *testing.T) {
	for _, tc := range []struct {
		r    RoundRule
		in   int64
		want int64
	}{
		{RoundPaise, 1234, 1234}, {RoundRupeeNearest, 249, 200}, {RoundRupeeNearest, 250, 300}, {RoundRupeeUp, 201, 300},
		{RoundRupeeUp, 200, 200}, {RoundRupeeDown, 299, 200}, {RoundRupeeNearest, 0, 0},
	} {
		if got := tc.r.Apply(tc.in); got != tc.want {
			t.Errorf("%s(%d) = %d, want %d", tc.r, tc.in, got, tc.want)
		}
	}
}

func TestReconcileNoteVersionsAndMismatches(t *testing.T) {
	kid := ExpectedChild{
		ChildID: "k1", Broker: "zerodha", BrokerOrderID: "B1", TradeDate: "2026-10-12", Segment: SegmentOptions,
		Qty: 75, AvgPrice: 24, Lines: map[string]int64{"brokerage": 2000, "gst": 360},
	}
	v1 := ContractNote{
		Broker: "zerodha", NoteID: "N", Version: 1, TradeDate: "2026-10-12", Segment: SegmentOptions,
		Orders:  []NoteOrder{{BrokerOrderID: "B1", Qty: 70, AvgPrice: 24}},
		Charges: []NoteCharge{{Code: "brokerage", AmountPaise: 2000}, {Code: "gst", AmountPaise: 300}},
	}
	v2 := v1
	v2.Version = 2
	v2.Orders = []NoteOrder{{BrokerOrderID: "B1", Qty: 75, AvgPrice: 24}}
	v2.Charges = []NoteCharge{{Code: "brokerage", AmountPaise: 2000}, {Code: "gst", AmountPaise: 360}}

	rep := Reconcile([]ExpectedChild{kid}, []ContractNote{v2, v1}, nil, 0)
	if len(rep.Matches) != 1 || rep.Matches[0].Version != 2 || rep.Total.N != 1 || rep.Total.WorstPaise != 0 || len(rep.Matches[0].FillMismatches) != 0 {
		t.Fatalf("superseded version used: %+v", rep)
	}
	rep = Reconcile([]ExpectedChild{kid}, []ContractNote{v1}, nil, 0)
	if len(rep.Matches[0].FillMismatches) != 1 || rep.Total.WorstPaise != 60 || rep.Total.Breaches != 1 || rep.Total.BiasPaise != 60 {
		t.Fatalf("v1: %+v", rep)
	}
	// A line the note does not print is 0 actual; the error shows.
	v3 := v2
	v3.Charges = v2.Charges[:1]
	rep = Reconcile([]ExpectedChild{kid}, []ContractNote{v3}, nil, 0)
	if rep.Total.WorstPaise != 360 {
		t.Fatalf("missing line: worst = %d, want 360", rep.Total.WorstPaise)
	}
}

func TestRecordVersioningAndHash(t *testing.T) {
	f := loadFixture(t)
	c := f.Cases[0]
	facts := Facts{
		UserID: "u1", OrderID: "o1", StructureExecutionID: "se1", ChildID: c.Child.ChildID, BrokerOrderID: c.Child.BrokerOrderID,
		DecisionID: "d1", ExecutionPlanID: "p1", EvidenceID: "ev1", Broker: "zerodha", Route: RouteZerodha, RouteKnown: true, PlanID: "free", PlanKnown: true,
		Symbol: "SYNTH_IDX", Segment: c.Child.Segment, Side: c.Child.Side, Status: "executed", OrderedUnits: c.Child.OrderedUnits, Fills: c.Child.Fills,
		Arrival: bench(c.Arrival, ""), Decision: bench(c.Decision, ""), End: Unknown("-"), Fidelity: FidelityLive, Pricer: f.RateCard, TolerancePaise: 1, Now: t0,
	}
	v1, err := Assemble(facts)
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := v1.Shortfall.Implementation.Value(); v != 12820 || v1.Version != 1 || v1.Supersedes != nil || v1.Reconciliation.State != ReconNoNote {
		t.Fatalf("v1 = %+v", v1)
	}

	// Same facts hash identically regardless of generation time.
	factsLater := facts
	factsLater.Now = t0.Add(time.Hour)
	again, _ := Assemble(factsLater)
	if v1.ContentHash() != again.ContentHash() {
		t.Fatal("hash depends on the generation time")
	}
	facts.Fills = []Fill{{Qty: 200, Price: 501}}
	changed, _ := Assemble(facts)
	if changed.ContentHash() == v1.ContentHash() {
		t.Fatal("hash ignores a changed fill")
	}

	v2 := Revise(v1, changed, "fill revised")
	if v2.Version != 2 || v2.Supersedes == nil || *v2.Supersedes != v1.RecordID || v2.RecordID == v1.RecordID || v2.CorrectionReason == "" {
		t.Fatalf("v2 = %+v", v2)
	}
	if v2.RecordID != RecordID(c.Child.ChildID, 2) {
		t.Fatal("record id is not derived from child and version")
	}

	// Unknown stays null on the wire, and a known zero stays 0.
	raw, _ := json.Marshal(v1)
	var data map[string]any
	_ = json.Unmarshal(raw, &data)
	sf := data["shortfall"].(map[string]any)
	if sf["opportunity_cost"].(map[string]any)["paise"] != float64(0) {
		t.Fatalf("opportunity_cost = %v, want a known 0", sf["opportunity_cost"])
	}
	if data["fidelity"] != "live" || data["decision_quote"].(map[string]any)["status"] != "known" {
		t.Fatalf("data = %v", data)
	}
	if _, err := Assemble(Facts{Fidelity: "guess"}); err == nil {
		t.Fatal("an unknown fidelity was accepted")
	}
}

func TestRecordUnpricedRouteIsUnknownCharges(t *testing.T) {
	f := loadFixture(t)
	r, err := Assemble(Facts{
		ChildID: "c", Broker: "unknown", RouteKnown: false, Segment: SegmentOptions, Side: SideBuy, OrderedUnits: 10,
		Fills: []Fill{{Qty: 10, Price: 5}}, Arrival: q(4.9, 5.1), Decision: q(4.9, 5.1), Fidelity: FidelityLive, Pricer: f.RateCard, Now: t0,
	})
	if err != nil {
		t.Fatal(err)
	}
	if r.Charges.TotalPaise != nil || r.Charges.UnknownWhy == "" || r.Shortfall.ExplicitCharges.Known() || r.Shortfall.Implementation.Known() {
		t.Fatalf("an unpriced route must leave charges and implementation unknown: %+v", r.Charges)
	}
	if !r.Shortfall.Execution.Known() {
		t.Fatal("execution does not depend on charges")
	}
}

func TestOpportunityEndIsCappedAtSessionClose(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	got := OpportunityEnd(time.Date(2026, 10, 12, 15, 20, 0, 0, ist), 15*time.Minute)
	if want := time.Date(2026, 10, 12, 15, 30, 0, 0, ist); !got.Equal(want) {
		t.Fatalf("end = %v, want the 15:30 close %v", got, want)
	}
	got = OpportunityEnd(time.Date(2026, 10, 12, 10, 0, 0, 0, ist), 15*time.Minute)
	if want := time.Date(2026, 10, 12, 10, 15, 0, 0, ist); !got.Equal(want) {
		t.Fatalf("end = %v, want %v", got, want)
	}
	late := time.Date(2026, 10, 12, 16, 0, 0, 0, ist)
	if got := OpportunityEnd(late, 15*time.Minute); !got.Equal(late) {
		t.Fatalf("after the close the window is empty: %v", got)
	}
}
