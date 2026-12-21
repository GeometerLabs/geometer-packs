// From dedun/core/backtest/backtest_test.go, 5 Dec 2026; changes: module path renamed; removed funding event and SetFunding from backtest test.

package backtest

import (
	"iter"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

var t0 = time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)

func perp(t *testing.T) instrument.Spec {
	s := instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "usdm",
		Kind: instrument.Perpetual, ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT",
		QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: d("0.1")},
		QuantityStep: d("0.001"), MinQuantity: d("0.001"), MinNotional: dp("100")}}
	s.ID = s.CanonicalID()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// scripted trades to fixed targets at fixed decision times.
type scripted struct {
	spec  instrument.Spec
	plan  map[time.Time]string
	style runtime.ExecutionStyle
}

func (s *scripted) Name() string { return "scripted" }
func (s *scripted) Universe() runtime.Universe {
	return runtime.Universe{Instruments: []instrument.ID{s.spec.ID}}
}
func (s *scripted) OnMarket(marketdata.Event) error { return nil }
func (s *scripted) Due(t time.Time) bool            { _, ok := s.plan[t]; return ok }
func (s *scripted) Decide(v runtime.View) (runtime.Targets, error) {
	return runtime.Targets{At: v.Now(), Positions: map[instrument.ID]decimal.Decimal{s.spec.ID: d(s.plan[v.Now()])}, Execution: s.style, Reason: "scripted"}, nil
}

// events are hourly bars opening at 50000 + 100h and closing 50 higher, a
// mark at 03:30 and a settled funding rate at 04:00.
func events(spec instrument.Spec) []marketdata.Event {
	var out []marketdata.Event
	for h := 0; h < 8; h++ {
		start := t0.Add(time.Duration(h) * time.Hour)
		open := decimal.FromInt(int64(50000 + 100*h))
		close := open.Add(d("50"))
		times := marketdata.Times{Exchange: start, Received: start.Add(time.Hour)}
		out = append(out, marketdata.Event{Kind: marketdata.KindBar, Venue: "binance", Bar: &marketdata.Bar{
			Instrument: spec.ID, Start: start, Interval: time.Hour, Open: open, High: close.Add(d("10")), Low: open.Sub(d("10")), Close: close,
			Volume: d("1000"), Trades: 100, Times: times}})
	}
	markAt := t0.Add(3*time.Hour + 30*time.Minute)
	out = append(out, marketdata.Event{Kind: marketdata.KindMark, Venue: "binance", Mark: &marketdata.MarkPrice{Instrument: spec.ID, Price: d("50300"), Times: marketdata.Times{Exchange: markAt, Received: markAt}}})
	slices.SortFunc(out, marketdata.Compare)
	return out
}

func gate(t *testing.T) risk.Gate {
	l := risk.DefaultLimits()
	l.Order.MaxNotional = dp("100000")
	open := 10
	l.Order.MaxOpenOrders = &open
	l.Order.Rate = &risk.RateLimit{MaxOrders: 100, Window: risk.Duration(time.Minute)}
	l.Instrument.MaxPositionShare = dp("10")
	l.Strategy.MaxGrossExposure = dp("10")
	l.Account.MaxGrossLeverage = dp("10")
	l.Account.MaxNetLeverage = dp("10")
	l.Venue.MaxCapitalShare = dp("1")
	g, err := risk.NewGate("test-limits-1", "USDT", l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func run(t *testing.T, plan map[time.Time]string) Result {
	t.Helper()
	return runStyle(t, plan, runtime.ExecutionStyle{Kind: runtime.Aggressive})
}

func runStyle(t *testing.T, plan map[time.Time]string, style runtime.ExecutionStyle) Result {
	t.Helper()
	spec := perp(t)
	rules := sim.NewStaticRules()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(rules.AddInstrument(spec))
	must(rules.SetFees("regular", spec.ID, costs.FeeTerms{Maker: d("0.0002"), Taker: d("0.0005"), Basis: costs.OnNotional}))
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	must(rules.SetLedger("USDT", ledger))
	model, err := fill.NewNextBar(fill.NextBarConfig{})
	must(err)
	exchange, err := sim.New(sim.Config{Venue: "binance", Rules: rules, FeeTier: "regular", Fill: model, Margin: sim.AssumedMargin("binance"),
		Balances: map[money.Asset]decimal.Decimal{"USDT": d("10000")}})
	must(err)
	g := gate(t)
	engine, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: plan, style: style},
		Specs:    func(id instrument.ID, at time.Time) (instrument.Spec, error) { return rules.Spec(id, at) },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	must(err)
	result, err := Run(seq(events(spec)), Config{Venue: "binance", Exchange: exchange, Engine: engine, Gate: g, EquityEvery: time.Hour})
	must(err)
	return result
}

// seq adapts a slice to the iterator Run takes.
func seq(events []marketdata.Event) iter.Seq2[marketdata.Event, error] {
	return func(yield func(marketdata.Event, error) bool) {
		for _, e := range events {
			if !yield(e, nil) {
				return
			}
		}
	}
}

func TestHandCheckedRoundTrip(t *testing.T) {
	// Decide to go long 0.1 BTC when the 00:00 bar closes (01:00) and flat
	// when the 04:00 bar closes (05:00). Next-bar fills: buy at the 01:00
	// open 50100, sell at the 05:00 open 50500.
	result := run(t, map[time.Time]string{t0.Add(time.Hour): "0.1", t0.Add(5 * time.Hour): "0"})
	if len(result.Breaks) != 0 {
		t.Fatalf("book and venue disagree: %+v", result.Breaks)
	}
	if len(result.Fills) != 2 || !result.Fills[0].Price.Equal(d("50100")) || !result.Fills[1].Price.Equal(d("50500")) {
		t.Fatalf("fills = %+v", result.Fills)
	}
	// Taker fees: 0.1 × 50100 × 0.0005 = 2.505 and 0.1 × 50500 × 0.0005 = 2.525.
	if !result.Fills[0].Fee.Value.Equal(d("2.505")) || !result.Fills[1].Fee.Value.Equal(d("2.525")) {
		t.Errorf("fees = %s, %s", result.Fills[0].Fee, result.Fills[1].Fee)
	}
	// Opening balance cash flow only.
	if len(result.CashFlows) != 1 {
		t.Fatalf("cash flows = %+v", result.CashFlows)
	}
	// 10000 + 0.1 × (50500 − 50100) − 2.505 − 2.525 = 10034.97.
	final := result.Equity[len(result.Equity)-1]
	if !final.Equity.Equal(d("10034.97")) {
		t.Errorf("final equity = %s at %s, want 10034.97", final.Equity, final.At)
	}
	if len(result.Decisions) != 2 || len(result.Decisions[0].Orders) != 1 || len(result.Decisions[1].Orders) != 1 {
		t.Errorf("decisions = %+v", result.Decisions)
	}
	if result.Fills[0].ClientID != result.Decisions[0].Orders[0] {
		t.Error("every fill must join to its decision's order")
	}
}

func TestRunsAreDeterministic(t *testing.T) {
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1", t0.Add(3 * time.Hour): "-0.05", t0.Add(6 * time.Hour): "0"}
	a, b := run(t, plan), run(t, plan)
	if a.Digest != b.Digest || a.Digest == "" {
		t.Fatalf("digests differ: %s vs %s", a.Digest, b.Digest)
	}
	if len(a.Breaks) != 0 {
		t.Fatalf("breaks: %+v", a.Breaks)
	}
	// Flipping from +0.1 to −0.05 is one sell of 0.15 that is not reduce-only.
	if len(a.Fills) != 3 || !a.Fills[1].Size.Equal(d("0.15")) {
		t.Errorf("fills = %+v", a.Fills)
	}
}

func TestGateRefusalsAreRecorded(t *testing.T) {
	// 10 BTC is about 500,000 USDT of notional, above the 100,000 cap.
	result := run(t, map[time.Time]string{t0.Add(time.Hour): "10"})
	if len(result.Fills) != 0 {
		t.Fatalf("a refused order must not trade: %+v", result.Fills)
	}
	refusals := result.Decisions[0].Refusals
	if len(refusals) != 1 || refusals[0].Code != risk.CodeOrderNotionalCap {
		t.Errorf("refusals = %+v", refusals)
	}
}

func TestPassiveFirstCrossesAfterTimeout(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1"}
	result := runStyle(t, plan, runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 30 * time.Minute})
	// At 01:00 the post-only bid rests at the mark 50050 (the 00:00 bar's
	// close). The 01:00 bar's low is 50090, so it does not trade through.
	// At 02:00 the deadline has passed: the bid is cancelled and the
	// remainder crosses at the 02:00 bar's open, 50200, as a taker.
	if len(result.Fills) != 1 || !result.Fills[0].Price.Equal(d("50200")) || result.Fills[0].Liquidity != "taker" {
		t.Fatalf("fills = %+v", result.Fills)
	}
	orders := result.Decisions[0].Orders
	if len(orders) != 2 || orders[1] != result.Fills[0].ClientID {
		t.Errorf("the passive order and its aggressive retry both belong to the decision: %v", orders)
	}
	if len(result.Breaks) != 0 {
		t.Errorf("breaks: %+v", result.Breaks)
	}
	_ = spec
}
