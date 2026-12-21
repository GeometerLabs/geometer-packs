// From dedun/core/runtime/spotflatten_test.go, 5 Dec 2026; changes: module path renamed.

package runtime_test

import (
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/backtest"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

func spotSpec(t *testing.T) instrument.Spec {
	t.Helper()
	s := instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "spot",
		Kind: instrument.Spot, ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT",
		QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: d("0.01")},
		QuantityStep: d("0.00001"), MinQuantity: d("0.00001"), MinNotional: dp("5")}}
	s.ID = s.CanonicalID()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// spotBacktest runs the scripted strategy on a spot instrument through
// core/backtest, with a spot wallet and fees charged in the asset received,
// engaging the modes as it goes.
func spotBacktest(t *testing.T, plan map[time.Time]string, eng []engagement) (backtest.Result, *runtime.Engine) {
	t.Helper()
	spec := spotSpec(t)
	rules := sim.NewStaticRules()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(rules.AddInstrument(spec))
	must(rules.SetFees("regular", spec.ID, costs.FeeTerms{Maker: d("0.001"), Taker: d("0.001"), Basis: costs.OnReceived}))
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	must(rules.SetLedger("USDT", ledger))
	must(rules.SetLedger("BTC", ledger))
	model, err := fill.NewNextBar(fill.NextBarConfig{})
	must(err)
	x, err := sim.New(sim.Config{Venue: "binance", Rules: rules, FeeTier: "regular", Fill: model, Margin: sim.AssumedMargin("binance"),
		SpotBalances: map[money.Asset]decimal.Decimal{"USDT": d("10000")}})
	must(err)
	g := gate(t)
	sw := risk.NewSwitch()
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: plan, style: runtime.ExecutionStyle{Kind: runtime.Aggressive}},
		Specs:    func(id instrument.ID, at time.Time) (instrument.Spec, error) { return rules.Spec(id, at) },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Switch: sw, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
		Prices: map[money.Asset]runtime.PriceSource{"BTC": {Instrument: spec.ID}},
	})
	must(err)
	res, err := backtest.Run(engaging(t, barsAndMarks(spec, 8), sw, eng), backtest.Config{Venue: "binance", Exchange: x, Engine: e, Gate: g, EquityEvery: time.Hour})
	must(err)
	return res, e
}

// TestFlattenSellsASpotHolding: Flatten closes a spot holding. The kill
// planner flags its orders reduce-only, which spot venues refuse; the
// runtime sends the spot order without the flag, rounded down to the lot
// step, so the holding (the buy's fee came out of the BTC it delivered)
// is sold down to less than a step, with nothing rejected.
func TestFlattenSellsASpotHolding(t *testing.T) {
	spec := spotSpec(t)
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1"}
	res, eng := spotBacktest(t, plan, []engagement{{t0.Add(2*time.Hour + 15*time.Minute), risk.Flatten}})
	if len(res.Breaks) != 0 || len(res.Rejected) != 0 {
		t.Fatalf("breaks %+v, rejected %+v", res.Breaks, res.Rejected)
	}
	if len(res.Fills) != 2 {
		t.Fatalf("fills = %+v, want the buy and one flattening sell", res.Fills)
	}
	buy, sell := res.Fills[0], res.Fills[1]
	if buy.Side != order.Buy || !buy.Size.Equal(d("0.1")) || buy.Fee.Asset != "BTC" {
		t.Errorf("buy = %+v, want 0.1 with the fee in BTC", buy)
	}
	if !strings.HasPrefix(string(sell.ClientID), "kf") || sell.Side != order.Sell || !sell.Size.Equal(d("0.0999")) {
		t.Errorf("sell = %+v, want a kill-switch sell of the 0.0999 left after the fee", sell)
	}
	view, ok := eng.Order(sell.ClientID)
	if !ok || view.Request.ReduceOnly || view.Status != order.Filled {
		t.Errorf("flattening order = %+v, want filled and not reduce-only", view)
	}
	if pos := eng.Book().Position(spec.ID); !pos.IsZero() {
		t.Errorf("spot holding %s after Flatten, want none", pos)
	}
}

// TestSpotFlattenAtTheClock: with the market stopped, a Flatten evaluated
// at a later clock still sells a spot holding. The order is not flagged
// reduce-only (spot venues refuse the flag); a spot sell cannot add to a
// long holding or go short, since the venue refuses a sell past the free
// balance, so it is kept as a reducing order ahead of market time.
func TestSpotFlattenAtTheClock(t *testing.T) {
	spec := spotSpec(t)
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	sw := risk.NewSwitch()
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: map[time.Time]string{}},
		Specs:    func(instrument.ID, time.Time) (instrument.Spec, error) { return spec, nil },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     gate(t), Switch: sw, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
		Prices: map[money.Asset]runtime.PriceSource{"BTC": {Instrument: spec.ID}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// A holding of 0.12345678 BTC, off the lot step.
	f := order.Fill{TradeID: "t1", VenueOrderID: "o1", Instrument: spec.ID, Side: order.Buy, Price: d("50000"), Size: d("0.12345678"),
		Fee: money.New("BTC", d("0")), Liquidity: order.Taker, Exchange: t0, Received: t0}
	cf := account.CashFlow{ID: "opening:USDT", Kind: account.Transfer, Amount: money.New("USDT", d("10000")), Exchange: t0, Received: t0}
	cash := order.Event{CashFlow: &cf}
	for _, ev := range []order.Event{cash, {Fill: &f}} {
		if _, err := e.OnExecution("binance", ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.OnMarket(bars(spec, 1)[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := sw.Engage(risk.StrategyScope("scripted"), risk.Flatten, risk.Human("ops"), "test", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	actions := e.EvaluateAt(t0.Add(3 * time.Hour))
	if len(actions) != 1 || actions[0].Kind != runtime.Submit {
		t.Fatalf("actions = %+v, want one flattening sell", actions)
	}
	req := actions[0].Approved.Request()
	if req.Side != order.Sell || req.ReduceOnly || !req.Size.Equal(d("0.12345")) || !actions[0].Approved.Reducing() {
		t.Errorf("request = %+v, want a sell of 0.12345 without reduce-only", req)
	}
}
