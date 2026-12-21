// From fairstake/trader/pkg/tca/fixture_test.go, 6 Dec 2026; changes: adapted
// imports and types to core/tca; verifies every hand-derived fixture vector
// in testdata/execution_quality_fixtures.json verbatim.
package tca

import (
	"encoding/json"
	"math"
	"os"
	"testing"
	"time"
)

type fxQuote struct {
	Bid float64 `json:"bid"`
	Ask float64 `json:"ask"`
	At  string  `json:"at"`
}

type fxCase struct {
	Name  string `json:"name"`
	Child struct {
		ChildID       string  `json:"child_id"`
		BrokerOrderID string  `json:"broker_order_id"`
		Broker        string  `json:"broker"`
		Route         Route   `json:"route"`
		PlanID        string  `json:"plan_id"`
		Segment       Segment `json:"segment"`
		Side          Side    `json:"side"`
		TradeDate     string  `json:"trade_date"`
		OrderedUnits  int     `json:"ordered_units"`
		Status        string  `json:"status"`
		Fills         []Fill  `json:"fills"`
	} `json:"child"`
	Decision       *fxQuote    `json:"decision"`
	DecisionReason string      `json:"decision_reason"`
	Arrival        *fxQuote    `json:"arrival"`
	End            *fxQuote    `json:"end"`
	Settlement     *Settlement `json:"settlement"`
	Expected       struct {
		FilledUnits                   int              `json:"filled_units"`
		AvgFillPrice                  float64          `json:"avg_fill_price"`
		LinesPaise                    map[string]int64 `json:"lines_paise"`
		ChargesTotalPaise             int64            `json:"charges_total_paise"`
		WrongPerFillBrokeragePaise    int64            `json:"wrong_per_fill_brokerage_paise"`
		SettlementTotalPaise          *int64           `json:"settlement_total_paise"`
		SettlementNotModelled         []string         `json:"settlement_not_modelled"`
		ImplementationShortfall       *int64           `json:"implementation_shortfall"`
		Delay                         *int64           `json:"delay"`
		Execution                     *int64           `json:"execution"`
		ExplicitCharges               *int64           `json:"explicit_charges"`
		QuotedHalfSpread              *int64           `json:"quoted_half_spread"`
		ExecutionResidual             *int64           `json:"execution_residual"`
		OpportunityCost               *int64           `json:"opportunity_cost"`
		ImplementationWithOpportunity *int64           `json:"implementation_with_opportunity"`
	} `json:"expected"`
}

type fixture struct {
	RateCard       RateCard                  `json:"rate_card"`
	Policies       map[string]RoundingPolicy `json:"rounding_policies"`
	TolerancePaise int64                     `json:"tolerance_paise"`
	Cases          []fxCase                  `json:"cases"`
	ContractNotes  []ContractNote            `json:"contract_notes"`
	ExpectedRecon  struct {
		UnmatchedChildren   []string             `json:"unmatched_children"`
		UnmatchedNoteOrders []UnmatchedNoteOrder `json:"unmatched_note_orders"`
		ByCode              map[string]CodeStats `json:"by_code"`
		Total               CodeStats            `json:"total"`
	} `json:"expected_reconciliation"`
}

var t0 = time.Date(2026, 10, 12, 4, 0, 0, 0, time.UTC)

func loadFixture(t *testing.T) fixture {
	t.Helper()
	raw, err := os.ReadFile("testdata/execution_quality_fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var f fixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	return f
}

func bench(q *fxQuote, reason string) Benchmark {
	if q == nil {
		return Unknown(reason)
	}
	at := t0
	if q.At != "" {
		at, _ = time.Parse(time.RFC3339, q.At)
	}
	return Known(Quote{Bid: q.Bid, Ask: q.Ask, SourceTime: at, SourceClock: "exchange", CapturedAt: at})
}

func (c fxCase) childOrder() ChildOrder {
	return ChildOrder{
		ChildID:       c.Child.ChildID,
		BrokerOrderID: c.Child.BrokerOrderID,
		Route:         c.Child.Route,
		PlanID:        c.Child.PlanID,
		Segment:       c.Child.Segment,
		Side:          c.Child.Side,
		Fills:         c.Child.Fills,
	}
}

func wantAmount(t *testing.T, name string, got Amount, want *int64) {
	t.Helper()
	v, ok := got.Value()
	switch {
	case want == nil && ok:
		t.Errorf("%s = %d, want unknown", name, v)
	case want == nil && got.UnknownReason == nil:
		t.Errorf("%s unknown without a reason", name)
	case want != nil && !ok:
		t.Errorf("%s unknown (%s), want %d", name, got.reason(), *want)
	case want != nil && v != *want:
		t.Errorf("%s = %d, want %d", name, v, *want)
	}
}

func TestFixtureCases(t *testing.T) {
	f := loadFixture(t)
	for _, c := range f.Cases {
		t.Run(c.Name, func(t *testing.T) {
			child := c.childOrder()
			units, avg := child.Executed()
			if units != c.Expected.FilledUnits || math.Abs(avg-c.Expected.AvgFillPrice) > 1e-9 {
				t.Fatalf("executed = %d @ %v, want %d @ %v", units, avg, c.Expected.FilledUnits, c.Expected.AvgFillPrice)
			}
			cc, err := ChildOrderCharges(f.RateCard, child)
			if err != nil {
				t.Fatal(err)
			}
			if cc.BrokerageOrders != 1 {
				t.Errorf("brokerage orders = %d, want 1", cc.BrokerageOrders)
			}
			got := map[string]int64{}
			for _, l := range cc.Lines {
				got[l.Code] += l.AmountMinor
			}
			var settleTotal int64
			if c.Settlement != nil {
				s := SettleCharges(f.RateCard, *c.Settlement)
				settleTotal = s.TotalPaise
				for _, l := range s.Lines {
					got[l.Code] += l.AmountMinor
				}
				if c.Expected.SettlementTotalPaise == nil || settleTotal != *c.Expected.SettlementTotalPaise {
					t.Errorf("settlement = %d, want %v", settleTotal, c.Expected.SettlementTotalPaise)
				}
				if len(s.NotModelled) != len(c.Expected.SettlementNotModelled) {
					t.Errorf("not modelled = %v, want %v", s.NotModelled, c.Expected.SettlementNotModelled)
				}
			}
			for code, want := range c.Expected.LinesPaise {
				if got[code] != want {
					t.Errorf("line %s = %d, want %d", code, got[code], want)
				}
			}
			total := cc.TotalPaise + settleTotal
			if total != c.Expected.ChargesTotalPaise {
				t.Errorf("charges total = %d, want %d", total, c.Expected.ChargesTotalPaise)
			}

			// The wrong rule (brokerage per fill) must differ where the
			// fixture says so, or the case would not discriminate.
			if c.Expected.WrongPerFillBrokeragePaise != 0 {
				var perFill int64
				for _, fl := range c.Child.Fills {
					single := ChildOrder{
						ChildID: c.Child.ChildID, Route: c.Child.Route, PlanID: c.Child.PlanID,
						Segment: c.Child.Segment, Side: c.Child.Side, Fills: []Fill{fl},
					}
					scc, err := ChildOrderCharges(f.RateCard, single)
					if err != nil {
						t.Fatal(err)
					}
					perFill += scc.Lines[0].AmountMinor
				}
				if perFill != c.Expected.WrongPerFillBrokeragePaise || perFill == got["brokerage"] {
					t.Errorf("per-fill brokerage = %d (want %d, and != per-order %d)", perFill, c.Expected.WrongPerFillBrokeragePaise, got["brokerage"])
				}
			}

			endBench := Unknown("no end quote")
			if c.End != nil {
				endBench = bench(c.End, "")
			}
			sf := Compute(Input{
				Side: c.Child.Side, OrderedUnits: c.Child.OrderedUnits, FilledUnits: units, AvgFillPrice: avg,
				Decision: bench(c.Decision, c.DecisionReason), Arrival: bench(c.Arrival, "no arrival quote"), End: endBench,
				ExplicitCharges: &total,
			})
			e := c.Expected
			wantAmount(t, "implementation", sf.Implementation, e.ImplementationShortfall)
			wantAmount(t, "delay", sf.Delay, e.Delay)
			wantAmount(t, "execution", sf.Execution, e.Execution)
			wantAmount(t, "explicit charges", sf.ExplicitCharges, e.ExplicitCharges)
			wantAmount(t, "half spread", sf.QuotedHalfSpread, e.QuotedHalfSpread)
			wantAmount(t, "residual", sf.ExecutionResidual, e.ExecutionResidual)
			wantAmount(t, "opportunity", sf.Opportunity, e.OpportunityCost)
			wantAmount(t, "implementation+opportunity", sf.ImplementationWithOpportunity, e.ImplementationWithOpportunity)

			// JSON keeps a known zero and an unknown apart.
			raw, _ := json.Marshal(sf)
			var back map[string]map[string]any
			_ = json.Unmarshal(raw, &back)
			for _, k := range []string{"implementation_shortfall", "delay", "execution", "opportunity_cost"} {
				if _, ok := back[k]["paise"]; !ok {
					t.Errorf("%s: paise key missing from JSON", k)
				}
			}
		})
	}
}

func TestFixtureReconciliation(t *testing.T) {
	f := loadFixture(t)
	var expected []ExpectedChild
	for _, c := range f.Cases {
		child := c.childOrder()
		cc, err := ChildOrderCharges(f.RateCard, child)
		if err != nil {
			t.Fatal(err)
		}
		var settle *SettlementCharges
		if c.Settlement != nil {
			s := SettleCharges(f.RateCard, *c.Settlement)
			settle = &s
		}
		expected = append(expected, ExpectedFromCharges(child, c.Child.Broker, c.Child.TradeDate, cc, settle))
	}
	rep := Reconcile(expected, f.ContractNotes, f.Policies, f.TolerancePaise)

	if len(rep.UnmatchedChildren) != 1 || rep.UnmatchedChildren[0] != f.ExpectedRecon.UnmatchedChildren[0] {
		t.Errorf("unmatched children = %v, want %v", rep.UnmatchedChildren, f.ExpectedRecon.UnmatchedChildren)
	}
	if len(rep.UnmatchedNoteOrders) != 1 || rep.UnmatchedNoteOrders[0] != f.ExpectedRecon.UnmatchedNoteOrders[0] {
		t.Errorf("unmatched note orders = %v, want %v", rep.UnmatchedNoteOrders, f.ExpectedRecon.UnmatchedNoteOrders)
	}
	for _, m := range rep.Matches {
		if m.NoteKey == "zerodha/ZN-1099" && m.Comparable {
			t.Error("a note listing an unknown order must not be comparable")
		}
		if len(m.FillMismatches) != 0 {
			t.Errorf("%s: unexpected fill mismatches %v", m.NoteKey, m.FillMismatches)
		}
	}
	if len(rep.ByCode) != len(f.ExpectedRecon.ByCode) {
		t.Fatalf("codes = %d, want %d", len(rep.ByCode), len(f.ExpectedRecon.ByCode))
	}
	check := func(name string, got, want CodeStats) {
		if got.N != want.N || got.WorstPaise != want.WorstPaise || math.Abs(got.BiasPaise-want.BiasPaise) > 1e-9 || math.Abs(got.MAEPaise-want.MAEPaise) > 1e-9 {
			t.Errorf("%s = %+v, want %+v", name, got, want)
		}
		if got.Breaches != 0 {
			t.Errorf("%s breaches at tolerance 1 = %d, want 0", name, got.Breaches)
		}
	}
	for _, s := range rep.ByCode {
		check(s.Code, s, f.ExpectedRecon.ByCode[s.Code])
	}
	check("total", rep.Total, f.ExpectedRecon.Total)

	strict := Reconcile(expected, f.ContractNotes, f.Policies, 0)
	if strict.Total.Breaches != 2 {
		t.Errorf("total breaches at tolerance 0 = %d, want 2", strict.Total.Breaches)
	}
	for _, s := range strict.ByCode {
		want := 0
		if s.Code == "gst" {
			want = 2
		}
		if s.Breaches != want {
			t.Errorf("%s breaches at tolerance 0 = %d, want %d", s.Code, s.Breaches, want)
		}
	}
}
