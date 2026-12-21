// Purpose: High-level transaction cost analysis summary (Summarize) with
// global currency-aware formatting and deterministic synthetic DemoData for
// zero-setup CLI/UI previews.
package tca

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// SummaryOptions configures contract-note reconciliation inside Summarize.
type SummaryOptions struct {
	Policies       map[string]RoundingPolicy
	ToleranceMinor int64
	PriceTolerance float64
}

// DefaultSummaryOptions returns conservative defaults: 1 minor unit fee
// tolerance (1 paisa / 1 cent) and DefaultPriceTolerance.
func DefaultSummaryOptions() SummaryOptions {
	return SummaryOptions{
		ToleranceMinor: 1,
		PriceTolerance: DefaultPriceTolerance,
	}
}

// CurrencySummary holds per-currency totals when records span multiple
// currencies.
type CurrencySummary struct {
	Currency                 string `json:"currency"`
	TotalFills               int    `json:"total_fills"`
	TotalFilledUnits         int    `json:"total_filled_units"`
	TotalExecutionMinor      int64  `json:"total_execution_minor"`
	TotalExpectedCharges     int64  `json:"total_expected_charges_minor"`
	TotalActualCharges       int64  `json:"total_actual_charges_minor"`
	ChargeDiscrepancyMinor   int64  `json:"charge_discrepancy_minor"`
	FormattedExecutionCost   string `json:"formatted_execution_cost"`
	FormattedExpectedCharges string `json:"formatted_expected_charges"`
	FormattedActualCharges   string `json:"formatted_actual_charges"`
	FormattedDiscrepancy     string `json:"formatted_discrepancy"`
}

// Summary aggregates execution-quality records and contract-note
// reconciliation into top-level metrics with currency-aware display formatting.
type Summary struct {
	Currency               string  `json:"currency"`
	TotalRecords           int     `json:"total_records"`
	FilledOrders           int     `json:"filled_orders"`
	TotalFills             int     `json:"total_fills"`
	TotalFilledUnits       int     `json:"total_filled_units"`
	SlippageSamples        int     `json:"slippage_samples"`
	AvgSlippageBps         float64 `json:"avg_slippage_bps"`
	WorstSlippageBps       float64 `json:"worst_slippage_bps"`
	WorstSlippageSymbol    string  `json:"worst_slippage_symbol,omitempty"`
	TotalExecutionMinor    int64   `json:"total_execution_minor"`
	TotalExpectedCharges   int64   `json:"total_expected_charges_minor"`
	MatchedExpectedCharges int64   `json:"matched_expected_charges_minor"`
	TotalActualCharges     int64   `json:"total_actual_charges_minor"`
	ChargeDiscrepancyMinor int64   `json:"charge_discrepancy_minor"`
	ReconciledOrders       int     `json:"reconciled_orders"`
	MismatchedOrders       int     `json:"mismatched_orders"`
	UnmatchedOrders        int     `json:"unmatched_orders"`
	Reconciliation         Report  `json:"reconciliation"`

	FormattedExecutionCost   string                     `json:"formatted_execution_cost"`
	FormattedExpectedCharges string                     `json:"formatted_expected_charges"`
	FormattedActualCharges   string                     `json:"formatted_actual_charges"`
	FormattedDiscrepancy     string                     `json:"formatted_discrepancy"`
	ByCurrency               map[string]CurrencySummary `json:"by_currency,omitempty"`
}

// Summarize aggregates records and reconciles them against broker contract
// notes using DefaultSummaryOptions.
func Summarize(records []Record, notes []ContractNote) Summary {
	return SummarizeWithOptions(records, notes, DefaultSummaryOptions())
}

// SummarizeWithOptions aggregates records and reconciles them against broker
// contract notes using caller-supplied rounding policies and tolerances.
func SummarizeWithOptions(records []Record, notes []ContractNote, opts SummaryOptions) Summary {
	priceTol := opts.PriceTolerance
	if priceTol <= 0 {
		priceTol = DefaultPriceTolerance
	}
	s := Summary{
		TotalRecords: len(records),
		ByCurrency:   map[string]CurrencySummary{},
	}

	currencies := map[string]bool{}
	var expectedChildren []ExpectedChild
	var sumSlippageBps float64
	hasSlippage := false

	for _, r := range records {
		cur := normalizeCurrency(r.Currency)
		currencies[cur] = true
		cs := s.ByCurrency[cur]
		cs.Currency = cur

		if r.FilledUnits > 0 {
			s.FilledOrders++
			fills := r.FillCount
			if fills <= 0 {
				fills = 1
			}
			s.TotalFills += fills
			s.TotalFilledUnits += r.FilledUnits
			cs.TotalFills += fills
			cs.TotalFilledUnits += r.FilledUnits
			expectedChildren = append(expectedChildren, r.ExpectedChild())

			if r.AvgFillPrice != nil {
				if bps, ok := ArrivalSlippageBps(r.Side, r.Arrival, *r.AvgFillPrice); ok {
					s.SlippageSamples++
					sumSlippageBps += bps
					if !hasSlippage || bps > s.WorstSlippageBps {
						s.WorstSlippageBps = bps
						s.WorstSlippageSymbol = r.Symbol
						hasSlippage = true
					}
				}
			}
		}

		if exec, ok := r.Shortfall.Execution.Value(); ok {
			s.TotalExecutionMinor += exec
			cs.TotalExecutionMinor += exec
		}
		if r.Charges.TotalPaise != nil {
			s.TotalExpectedCharges += *r.Charges.TotalPaise
			cs.TotalExpectedCharges += *r.Charges.TotalPaise
		}
		s.ByCurrency[cur] = cs
	}

	if s.SlippageSamples > 0 {
		s.AvgSlippageBps = math.Round((sumSlippageBps/float64(s.SlippageSamples))*100) / 100
		s.WorstSlippageBps = math.Round(s.WorstSlippageBps*100) / 100
	}

	for _, n := range notes {
		if n.Currency != "" {
			currencies[normalizeCurrency(n.Currency)] = true
		}
	}

	rep := ReconcileWithPriceTolerance(expectedChildren, notes, opts.Policies, opts.ToleranceMinor, priceTol)
	s.Reconciliation = rep

	// Track per-currency matched expected vs actual charges from comparable notes.
	matchedByCurExp := map[string]int64{}
	matchedByCurAct := map[string]int64{}
	for _, m := range rep.Matches {
		if m.HasDiscrepancy() {
			s.MismatchedOrders += len(m.Children)
		} else {
			s.ReconciledOrders += len(m.Children)
		}
		if m.Comparable && m.Total != nil {
			cur := normalizeCurrency(m.Currency)
			s.MatchedExpectedCharges += m.Total.ExpectedPaise
			s.TotalActualCharges += m.Total.ActualPaise
			matchedByCurExp[cur] += m.Total.ExpectedPaise
			matchedByCurAct[cur] += m.Total.ActualPaise
		}
	}
	s.UnmatchedOrders = len(rep.UnmatchedChildren)
	s.ChargeDiscrepancyMinor = s.MatchedExpectedCharges - s.TotalActualCharges

	switch len(currencies) {
	case 0:
		s.Currency = "INR"
	case 1:
		for c := range currencies {
			s.Currency = c
		}
	default:
		s.Currency = "MULTI"
	}

	for cur, cs := range s.ByCurrency {
		cs.TotalActualCharges = matchedByCurAct[cur]
		cs.ChargeDiscrepancyMinor = matchedByCurExp[cur] - matchedByCurAct[cur]
		cs.FormattedExecutionCost = FormatMinor(cs.TotalExecutionMinor, cur)
		cs.FormattedExpectedCharges = FormatMinor(cs.TotalExpectedCharges, cur)
		cs.FormattedActualCharges = FormatMinor(cs.TotalActualCharges, cur)
		cs.FormattedDiscrepancy = FormatMinor(cs.ChargeDiscrepancyMinor, cur)
		s.ByCurrency[cur] = cs
	}

	if s.Currency != "MULTI" {
		s.FormattedExecutionCost = FormatMinor(s.TotalExecutionMinor, s.Currency)
		s.FormattedExpectedCharges = FormatMinor(s.TotalExpectedCharges, s.Currency)
		s.FormattedActualCharges = FormatMinor(s.TotalActualCharges, s.Currency)
		s.FormattedDiscrepancy = FormatMinor(s.ChargeDiscrepancyMinor, s.Currency)
	} else {
		s.FormattedExecutionCost = formatMulti(s.ByCurrency, func(c CurrencySummary) string { return c.FormattedExecutionCost })
		s.FormattedExpectedCharges = formatMulti(s.ByCurrency, func(c CurrencySummary) string { return c.FormattedExpectedCharges })
		s.FormattedActualCharges = formatMulti(s.ByCurrency, func(c CurrencySummary) string { return c.FormattedActualCharges })
		s.FormattedDiscrepancy = formatMulti(s.ByCurrency, func(c CurrencySummary) string { return c.FormattedDiscrepancy })
	}

	return s
}

func formatMulti(m map[string]CurrencySummary, pick func(CurrencySummary) string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, pick(m[k]))
	}
	return strings.Join(parts, " + ")
}

// Format renders a concise, human-readable summary of execution quality and
// contract-note reconciliation.
func (s Summary) Format() string {
	var b strings.Builder
	fmt.Fprintf(&b, "TCA Summary (%s): %d fills across %d orders (%d units)\n",
		s.Currency, s.TotalFills, s.FilledOrders, s.TotalFilledUnits)
	fmt.Fprintf(&b, "Slippage: avg %.2f bps, worst %.2f bps", s.AvgSlippageBps, s.WorstSlippageBps)
	if s.WorstSlippageSymbol != "" {
		fmt.Fprintf(&b, " (%s)", s.WorstSlippageSymbol)
	}
	b.WriteByte('\n')
	fmt.Fprintf(&b, "Execution cost: %s | Charges expected: %s, actual: %s, discrepancy: %s\n",
		s.FormattedExecutionCost, s.FormattedExpectedCharges, s.FormattedActualCharges, s.FormattedDiscrepancy)
	fmt.Fprintf(&b, "Reconciliation: %d reconciled, %d mismatched, %d unmatched",
		s.ReconciledOrders, s.MismatchedOrders, s.UnmatchedOrders)
	return b.String()
}

// DemoData builds deterministic, zero-setup synthetic execution-quality records
// and broker contract notes using synthetic instruments (SYNTH_ETF, SYNTH_IDX)
// for --demo previews and tests. It includes reconciled orders and one fee
// discrepancy so reconciliation flagging is visible immediately.
func DemoData() ([]Record, []ContractNote) {
	t0 := time.Date(2026, 10, 12, 4, 0, 0, 0, time.UTC) // 09:30 IST
	card := demoRateCard()

	mkQuote := func(bid, ask float64, offset time.Duration) Benchmark {
		at := t0.Add(offset)
		return Known(Quote{
			Bid:         bid,
			Ask:         ask,
			BidSize:     500,
			AskSize:     500,
			SourceTime:  at,
			SourceClock: "exchange",
			CapturedAt:  at,
		})
	}

	mustAssemble := func(f Facts) Record {
		rec, err := Assemble(f)
		if err != nil {
			panic("tca.DemoData: " + err.Error())
		}
		return *rec
	}

	// Order 1: SYNTH_ETF buy, 2 partial fills, slight adverse slippage, cleanly reconciled.
	r1 := mustAssemble(Facts{
		UserID: "demo", OrderID: "ORD-DEMO-1", ChildID: "CHD-DEMO-1", BrokerOrderID: "BRK-1001",
		Broker: "demo_broker", Route: Route("demo_broker"), RouteKnown: true,
		Currency: "INR", TradeDate: "2026-10-12", Symbol: "SYNTH_ETF",
		Segment: SegmentEquity, Side: SideBuy, Status: "executed", OrderedUnits: 200,
		Fills:    []Fill{{Qty: 100, Price: 250.05}, {Qty: 100, Price: 250.15}},
		Decision: mkQuote(249.90, 250.00, 0),
		Arrival:  mkQuote(249.95, 250.05, 2*time.Second),
		End:      Unknown("fully filled"),
		Fidelity: FidelityLive, Pricer: card, TolerancePaise: 1, Now: t0.Add(5 * time.Second),
	})

	// Order 2: SYNTH_IDX sell, passive fill with price improvement, cleanly reconciled.
	r2 := mustAssemble(Facts{
		UserID: "demo", OrderID: "ORD-DEMO-2", ChildID: "CHD-DEMO-2", BrokerOrderID: "BRK-1002",
		Broker: "demo_broker", Route: Route("demo_broker"), RouteKnown: true,
		Currency: "INR", TradeDate: "2026-10-12", Symbol: "SYNTH_IDX",
		Segment: SegmentFutures, Side: SideSell, Status: "executed", OrderedUnits: 100,
		Fills:    []Fill{{Qty: 100, Price: 500.25}},
		Decision: mkQuote(500.15, 500.25, 10*time.Second),
		Arrival:  mkQuote(500.10, 500.20, 11*time.Second),
		End:      Unknown("fully filled"),
		Fidelity: FidelityLive, Pricer: card, TolerancePaise: 1, Now: t0.Add(15 * time.Second),
	})

	// Order 3: SYNTH_IDX buy, walked depth (higher slippage) with a broker fee discrepancy on its contract note.
	r3 := mustAssemble(Facts{
		UserID: "demo", OrderID: "ORD-DEMO-3", ChildID: "CHD-DEMO-3", BrokerOrderID: "BRK-1003",
		Broker: "demo_broker", Route: Route("demo_broker"), RouteKnown: true,
		Currency: "INR", TradeDate: "2026-10-12", Symbol: "SYNTH_IDX",
		Segment: SegmentOptions, Side: SideBuy, Status: "executed", OrderedUnits: 150,
		Fills:    []Fill{{Qty: 75, Price: 40.10}, {Qty: 75, Price: 40.30}},
		Decision: mkQuote(39.90, 40.00, 30*time.Second),
		Arrival:  mkQuote(39.95, 40.05, 31*time.Second),
		End:      Unknown("fully filled"),
		Fidelity: FidelityLive, Pricer: card, TolerancePaise: 1, Now: t0.Add(35 * time.Second),
	})

	noteChargesFrom := func(r Record, brokerageDelta int64) []NoteCharge {
		var out []NoteCharge
		if r.Charges.Child == nil {
			return out
		}
		for _, l := range r.Charges.Child.Lines {
			amt := l.AmountMinor
			if l.Code == CodeBrokerage {
				amt += brokerageDelta
			}
			out = append(out, NoteCharge{Code: l.Code, AmountPaise: amt})
		}
		return out
	}

	notes := []ContractNote{
		{
			Broker: "demo_broker", NoteID: "CN-DEMO-01", Version: 1, TradeDate: "2026-10-12",
			Currency: "INR", Segment: SegmentEquity,
			Orders:  []NoteOrder{{BrokerOrderID: "BRK-1001", Side: SideBuy, Qty: 200, AvgPrice: 250.10}},
			Charges: noteChargesFrom(r1, 0),
		},
		{
			Broker: "demo_broker", NoteID: "CN-DEMO-02", Version: 1, TradeDate: "2026-10-12",
			Currency: "INR", Segment: SegmentFutures,
			Orders:  []NoteOrder{{BrokerOrderID: "BRK-1002", Side: SideSell, Qty: 100, AvgPrice: 500.25}},
			Charges: noteChargesFrom(r2, 0),
		},
		{
			// Broker charged ₹40 brokerage (₹20 per partial fill) instead of ₹20 per order -> +₹20 discrepancy.
			Broker: "demo_broker", NoteID: "CN-DEMO-03", Version: 1, TradeDate: "2026-10-12",
			Currency: "INR", Segment: SegmentOptions,
			Orders:  []NoteOrder{{BrokerOrderID: "BRK-1003", Side: SideBuy, Qty: 150, AvgPrice: 40.20}},
			Charges: noteChargesFrom(r3, 2000),
		},
	}

	return []Record{r1, r2, r3}, notes
}

func demoRateCard() RateCard {
	return RateCard{
		Version:       "demo-v1",
		EffectiveFrom: "2026-01-01",
		Currency:      "INR",
		GSTRate:       0.18,
		Segments: map[Segment]SegmentRates{
			SegmentEquity:  {STTSellRate: 0.00025, ExchangeTxnRate: 0.0000325, SEBIRate: 0.000001, StampBuyRate: 0.00003},
			SegmentFutures: {STTSellRate: 0.0002, ExchangeTxnRate: 0.00002, SEBIRate: 0.000001, StampBuyRate: 0.00002},
			SegmentOptions: {STTSellRate: 0.001, STTExerciseRate: 0.001, ExchangeTxnRate: 0.0005, SEBIRate: 0.000001, StampBuyRate: 0.00003},
		},
		Brokerage: RateCardBrokerage{
			Brokers: map[string]BrokerageSchedule{
				"demo_broker": {PerOrder: 20, PctCap: 0.0003, PctCapSegments: []string{"equity", "futures"}},
			},
		},
	}
}
