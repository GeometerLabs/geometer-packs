// Purpose: Tests for Summarize, DemoData, global currency formatting
// (INR/USD/EUR/GBP/JPY + multi-currency), and native core/costs/india
// IndiaPricer integration.
package tca

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs/india"
	"github.com/GeometerLabs/markets/core/decimal"
)

func TestDemoDataAndSummarize(t *testing.T) {
	records, notes := DemoData()
	if len(records) != 3 || len(notes) != 3 {
		t.Fatalf("DemoData returned %d records, %d notes, want 3 and 3", len(records), len(notes))
	}
	for _, r := range records {
		if r.Symbol != "SYNTH_ETF" && r.Symbol != "SYNTH_IDX" {
			t.Errorf("unexpected non-synthetic demo symbol %q", r.Symbol)
		}
	}

	sum := Summarize(records, notes)
	if sum.Currency != "INR" {
		t.Errorf("currency = %q, want INR", sum.Currency)
	}
	if sum.FilledOrders != 3 || sum.TotalFills != 5 || sum.TotalFilledUnits != 450 {
		t.Errorf("counts = orders:%d fills:%d units:%d, want 3/5/450", sum.FilledOrders, sum.TotalFills, sum.TotalFilledUnits)
	}
	if sum.ReconciledOrders != 2 || sum.MismatchedOrders != 1 || sum.UnmatchedOrders != 0 {
		t.Errorf("reconciliation = %d reconciled, %d mismatched, %d unmatched, want 2/1/0",
			sum.ReconciledOrders, sum.MismatchedOrders, sum.UnmatchedOrders)
	}
	if sum.ChargeDiscrepancyMinor != -2000 {
		t.Errorf("charge discrepancy = %d paise, want -2000 (broker overcharged ₹20)", sum.ChargeDiscrepancyMinor)
	}
	if sum.WorstSlippageSymbol != "SYNTH_IDX" || sum.WorstSlippageBps <= 0 {
		t.Errorf("worst slippage = %.2f bps (%s), want >0 on SYNTH_IDX", sum.WorstSlippageBps, sum.WorstSlippageSymbol)
	}
	if !strings.HasPrefix(sum.FormattedExpectedCharges, "₹") || !strings.HasPrefix(sum.FormattedActualCharges, "₹") {
		t.Errorf("formatted charges = %q / %q, want ₹ prefix", sum.FormattedExpectedCharges, sum.FormattedActualCharges)
	}
	if sum.FormattedDiscrepancy != "-₹20.00" {
		t.Errorf("formatted discrepancy = %q, want -₹20.00", sum.FormattedDiscrepancy)
	}
	rendered := sum.Format()
	if !strings.Contains(rendered, "TCA Summary (INR)") || !strings.Contains(rendered, "2 reconciled, 1 mismatched") {
		t.Errorf("Format() output unexpected:\n%s", rendered)
	}
}

func TestGlobalCurrencyFormatting(t *testing.T) {
	cases := []struct {
		currency string
		minor    int64
		want     string
	}{
		{"INR", 12820, "₹128.20"},
		{"INR", -2000, "-₹20.00"},
		{"USD", 450, "$4.50"},
		{"USD", -125, "-$1.25"},
		{"EUR", 1905, "€19.05"},
		{"GBP", 780, "£7.80"},
		{"JPY", 1250, "¥1250"},
		{"JPY", -300, "-¥300"},
		{"CHF", 995, "CHF 9.95"},
	}
	for _, tc := range cases {
		if got := FormatMinor(tc.minor, tc.currency); got != tc.want {
			t.Errorf("FormatMinor(%d, %q) = %q, want %q", tc.minor, tc.currency, got, tc.want)
		}
	}
}

func TestSummarizeGlobalCurrenciesAndMultiCurrency(t *testing.T) {
	ts := time.Date(2026, 10, 12, 14, 30, 0, 0, time.UTC)
	mkRec := func(childID, brokerOrd, sym, cur string, bid, ask, fillPx float64, units int, feeMinor int64) Record {
		avg := fillPx
		fee := feeMinor
		arr := Known(Quote{Bid: bid, Ask: ask, SourceTime: ts, SourceClock: "exchange", CapturedAt: ts})
		sf := Compute(Input{Side: SideBuy, OrderedUnits: units, FilledUnits: units, AvgFillPrice: fillPx, Arrival: arr, Decision: arr, ExplicitCharges: &fee})
		return Record{
			SchemaVersion: RecordSchemaVersion,
			RecordID:      RecordID(childID, 1),
			Version:       1,
			Lineage:       Lineage{OrderID: childID, ChildOrderID: childID, BrokerOrderID: brokerOrd},
			Fidelity:      FidelityLive,
			Broker:        "global_brk",
			Currency:      cur,
			TradeDate:     "2026-10-12",
			Symbol:        sym,
			Segment:       SegmentEquity,
			Side:          SideBuy,
			Status:        "executed",
			OrderedUnits:  units,
			FilledUnits:   units,
			FillCount:     1,
			AvgFillPrice:  &avg,
			Arrival:       arr,
			Decision:      arr,
			Shortfall:     sf,
			Charges: ChargesPart{
				Basis:      BasisRateCard,
				TotalPaise: &fee,
				Child: &ChildCharges{
					Currency: cur, Units: units, AvgPrice: fillPx, TotalPaise: feeMinor, BrokerageOrders: 1,
					Lines: []ChargeLine{{Code: "commission", Label: "Commission", AmountMinor: feeMinor}},
				},
			},
		}
	}

	usdRec := mkRec("c-usd", "US-1", "SYNTH_ETF", "USD", 99.95, 100.05, 100.10, 100, 150)
	usdNote := ContractNote{
		Broker: "global_brk", NoteID: "N-US-1", Version: 1, TradeDate: "2026-10-12",
		Currency: "USD", Segment: SegmentEquity,
		Orders:  []NoteOrder{{BrokerOrderID: "US-1", Side: SideBuy, Qty: 100, AvgPrice: 100.10}},
		Charges: []NoteCharge{{Code: "commission", AmountPaise: 150}},
	}
	usdSum := Summarize([]Record{usdRec}, []ContractNote{usdNote})
	if usdSum.Currency != "USD" || usdSum.FormattedExpectedCharges != "$1.50" || usdSum.FormattedActualCharges != "$1.50" || usdSum.ReconciledOrders != 1 {
		t.Fatalf("USD summary = %+v", usdSum)
	}
	if math.Abs(usdSum.AvgSlippageBps-10.0) > 1e-6 {
		t.Errorf("USD slippage = %.4f bps, want 10.00 bps", usdSum.AvgSlippageBps)
	}

	jpyRec := mkRec("c-jpy", "JP-1", "SYNTH_IDX", "JPY", 999, 1001, 1002, 10, 200)
	jpyNote := ContractNote{
		Broker: "global_brk", NoteID: "N-JP-1", Version: 1, TradeDate: "2026-10-12",
		Currency: "JPY", Segment: SegmentEquity,
		Orders:  []NoteOrder{{BrokerOrderID: "JP-1", Side: SideBuy, Qty: 10, AvgPrice: 1002}},
		Charges: []NoteCharge{{Code: "commission", AmountPaise: 250}},
	}
	multiSum := Summarize([]Record{usdRec, jpyRec}, []ContractNote{usdNote, jpyNote})
	if multiSum.Currency != "MULTI" || multiSum.ReconciledOrders != 1 || multiSum.MismatchedOrders != 1 {
		t.Fatalf("MULTI summary = %+v", multiSum)
	}
	if multiSum.ByCurrency["JPY"].FormattedDiscrepancy != "-¥50" {
		t.Errorf("JPY discrepancy = %q, want -¥50", multiSum.ByCurrency["JPY"].FormattedDiscrepancy)
	}
}

func TestIndiaPricerIntegration(t *testing.T) {
	sched := &india.Schedule{
		Version:         "nse-test",
		Currency:        "INR",
		EffectiveFrom:   "2026-01-01",
		ExerciseSTTRate: decimal.MustParse("0.001"),
		Sources:         []india.Source{{ID: "s1", URL: "https://example.test", RetrievedAt: "2026-01-01"}},
		Lines: []india.ChargeLine{
			{Code: india.CodeSTT, Name: "STT", Basis: india.BasisPremium, Side: india.SideSell, Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Rate: decimal.MustParse("0.001")},
			{Code: india.CodeExchangeTxn, Name: "Exchange Txn", Basis: india.BasisPremium, Side: india.SideBoth, Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Rate: decimal.MustParse("0.0005")},
			{Code: india.CodeSEBIFee, Name: "SEBI Fee", Basis: india.BasisPremium, Side: india.SideBoth, Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Rate: decimal.MustParse("0.000002")},
			{Code: india.CodeStampDuty, Name: "Stamp Duty", Basis: india.BasisPremium, Side: india.SideBuy, Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Rate: decimal.MustParse("0.00003")},
			{Code: india.CodeGST, Name: "GST", Basis: india.BasisBrokeragePlusTxn, Side: india.SideBoth, Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Rate: decimal.MustParse("0.18")},
		},
	}
	broker := &india.BrokerageSchedule{
		BrokerID: "zerodha",
		Rules: []india.BrokerageRule{
			{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Type: india.BrokerageFlat, Flat: decimal.MustParse("20")},
		},
	}
	pricer := IndiaPricer{Schedule: sched, Broker: broker}
	child := ChildOrder{
		ChildID: "c-ind", BrokerOrderID: "Z1", Route: RouteZerodha, Segment: SegmentOptions, Side: SideSell,
		Fills: []Fill{{Qty: 50, Price: 50}, {Qty: 50, Price: 50}},
	}
	cc, err := ChildOrderCharges(pricer, child)
	if err != nil {
		t.Fatalf("IndiaPricer ChildOrderCharges: %v", err)
	}
	// Matches fixture case C exactly: brokerage 2000 + stt 500 + exch 250 + sebi 1 + stamp 0 + gst 405 = 3156 paise.
	if cc.TotalPaise != 3156 || cc.BrokerageOrders != 1 {
		t.Fatalf("IndiaPricer total = %d (orders %d), want 3156 (1)", cc.TotalPaise, cc.BrokerageOrders)
	}
	// Exercise STT via IndiaPricer matches fixture case B (270 paise).
	sc := SettleCharges(pricer, Settlement{Kind: SettleExercise, Segment: SegmentOptions, Units: 75, Intrinsic: 36})
	if sc.TotalPaise != 270 {
		t.Fatalf("IndiaPricer settle STT = %d, want 270", sc.TotalPaise)
	}
}
