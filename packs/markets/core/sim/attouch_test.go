// From dedun/core/sim/attouch_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

func sec(n int) time.Time { return t0.Add(time.Duration(n) * time.Second) }

// touchExchange builds an AtTouch exchange with 4 bps fixed slippage and 100
// bps of impact at full participation, and a 100 000 USDT wallet.
func touchExchange(t testing.TB) *sim.Exchange {
	return exchange(t, binanceRules(t), "binance", atTouch(t, "4", "100"), sim.Latency{},
		map[money.Asset]decimal.Decimal{"USDT": d("100000")})
}

func TestAtTouchMarketBuyWalksPastTheTouch(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))

	// Buy 2.5: the displayed 2 at the ask 65000.1, then 0.5 priced by the
	// slippage model from the touch with the displayed size 2 as the reference
	// volume: participation 0.5 ÷ 2 = 0.25, √0.25 = 0.5, so slippage is
	// 4 + 100 × 0.5 = 54 bps and the price 65000.1 × 1.0054 = 65351.10054,
	// rounded up to the tick: 65351.2.
	ack, events := submit(t, x, sec(0), market("m1", perpID, order.Buy, "2.5"))
	if ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	fs := fills(events)
	if len(fs) != 2 {
		t.Fatalf("events = %s", dump(events))
	}
	if fs[0].Price.String() != "65000.1" || fs[0].Size.String() != "2" || fs[0].Liquidity != order.Taker {
		t.Errorf("touch fill = %+v", fs[0])
	}
	if fs[1].Price.String() != "65351.2" || fs[1].Size.String() != "0.5" || fs[1].Liquidity != order.Taker {
		t.Errorf("slipped fill = %+v", fs[1])
	}
	// Taker fees: 0.0005 × (2 × 65000.1 = 130000.2) = 65.0001 and
	// 0.0005 × (0.5 × 65351.2 = 32675.6) = 16.3378.
	if fs[0].Fee.String() != "65.0001 USDT" || fs[1].Fee.String() != "16.3378 USDT" {
		t.Errorf("fees = %s, %s", fs[0].Fee, fs[1].Fee)
	}
	// Entry = (130000.2 + 32675.6) ÷ 2.5 = 65070.32.
	if got := position(t, x, perpID); got != "2.5@65070.32" {
		t.Errorf("position = %s", got)
	}
	// The order's updates: open, partially filled, filled.
	u := updates(events)
	if len(u) != 3 || u[0].Status != order.Open || u[1].Status != order.PartiallyFilled || u[2].Status != order.Filled {
		t.Errorf("updates = %+v", u)
	}
}

func TestAtTouchMarketSellAtTheBid(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))
	// Selling exactly the displayed 3 trades at the bid with no slippage.
	_, events := submit(t, x, sec(0), market("s1", perpID, order.Sell, "3"))
	f := onlyFill(t, events)
	// Taker fee 0.0005 × 195000 = 97.5.
	if f.Price.String() != "65000" || f.Size.String() != "3" || f.Fee.String() != "97.5 USDT" || f.Side != order.Sell {
		t.Fatalf("fill = %+v", f)
	}
}

func TestAtTouchImmediateOrders(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))

	// IOC: takes the displayed 2 and cancels the rest.
	ioc := limit("ioc", perpID, order.Buy, "3", "65000.1")
	ioc.TimeInForce = order.ImmediateOrCancel
	_, events := submit(t, x, sec(0), ioc)
	f := onlyFill(t, events)
	u := updates(events)
	last := u[len(u)-1]
	if f.Size.String() != "2" || f.Price.String() != "65000.1" || last.Status != order.Expired ||
		sim.ReasonOf(last.Reason) != sim.ReasonImmediateUnfilled || last.Remaining.String() != "1" {
		t.Fatalf("ioc: fill %+v last update %+v", f, last)
	}

	// FOK: needs the full 3 but only 2 is displayed, so nothing trades.
	fok := limit("fok", perpID, order.Buy, "3", "65000.1")
	fok.TimeInForce = order.FillOrKill
	_, events = submit(t, x, sec(0), fok)
	if len(fills(events)) != 0 {
		t.Fatalf("fok must not fill: %s", dump(events))
	}
	// As on a venue's stream: accepted, then expired.
	if u := updates(events); len(u) != 2 || u[0].Status != order.Open || u[1].Status != order.Expired ||
		sim.ReasonOf(u[1].Reason) != sim.ReasonFillOrKillUnfilled || u[1].Filled.Sign() != 0 {
		t.Errorf("fok updates = %s", dump(events))
	}

	// FOK that fits the displayed size trades.
	fit := limit("fit", perpID, order.Buy, "2", "65000.1")
	fit.TimeInForce = order.FillOrKill
	if _, events := submit(t, x, sec(0), fit); onlyFill(t, events).Size.String() != "2" {
		t.Errorf("fok that fits: %s", dump(events))
	}
}

func TestAtTouchMarketableLimitRestsItsRemainder(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))
	// Buy 3 at 65000.1 GTC: takes the displayed 2 as taker, rests 1 at 65000.1.
	_, events := submit(t, x, sec(0), limit("g1", perpID, order.Buy, "3", "65000.1"))
	f := onlyFill(t, events)
	if f.Size.String() != "2" || f.Liquidity != order.Taker {
		t.Fatalf("fill = %+v", f)
	}
	if open := x.OpenOrders(); len(open) != 1 || open[0].Remaining.String() != "1" || open[0].Status != order.PartiallyFilled {
		t.Fatalf("open = %+v", open)
	}
	// The ask drops to 65000.0 (below the resting 65000.1) showing 5: the
	// remainder fills at its limit 65000.1 as maker. Maker fee
	// 0.0002 × 65000.1 = 13.00002.
	events = run(t, x, quoteEvent("binance", perpID, sec(1), "64999.9", "1", "65000", "5"))
	f = onlyFill(t, events)
	if f.Price.String() != "65000.1" || f.Size.String() != "1" || f.Liquidity != order.Maker || f.Fee.String() != "13.00002 USDT" {
		t.Fatalf("maker fill = %+v", f)
	}
}

func TestAtTouchRestingOrdersNeedStrictlyThrough(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))
	submit(t, x, sec(0), limit("r1", perpID, order.Buy, "1", "65000"))
	if len(x.OpenOrders()) != 1 {
		t.Fatal("a buy at the bid rests")
	}

	// The ask coming down to the limit only touches it.
	if events := run(t, x, quoteEvent("binance", perpID, sec(1), "64999.9", "1", "65000", "9")); len(fills(events)) != 0 {
		t.Fatalf("touch filled: %s", dump(events))
	}
	// A trade at exactly the limit only touches it.
	if events := run(t, x, tradeEvent("binance", perpID, sec(2), "65000", "50", "sell")); len(fills(events)) != 0 {
		t.Fatalf("trade at the limit filled: %s", dump(events))
	}
	// The ask through the limit shows 0.4: the fill is capped at that size.
	events := run(t, x, quoteEvent("binance", perpID, sec(3), "64999.8", "1", "64999.9", "0.4"))
	f := onlyFill(t, events)
	if f.Price.String() != "65000" || f.Size.String() != "0.4" || f.Liquidity != order.Maker {
		t.Fatalf("quote fill = %+v", f)
	}
	// A trade strictly through fills the remaining 0.6, capped at its size 10.
	events = run(t, x, tradeEvent("binance", perpID, sec(4), "64999.5", "10", "sell"))
	f = onlyFill(t, events)
	if f.Size.String() != "0.6" || f.Price.String() != "65000" {
		t.Fatalf("trade fill = %+v", f)
	}
	if len(x.OpenOrders()) != 0 {
		t.Error("order should be done")
	}
}

func TestAtTouchSharesDisplayedSizeInPricePriority(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))
	// Two resting bids; the better-priced one is first in line for the size
	// shown, whatever the arrival order.
	submit(t, x, sec(0), limit("low", perpID, order.Buy, "1", "64999"))
	submit(t, x, sec(0), limit("high", perpID, order.Buy, "1", "65000"))
	events := run(t, x, quoteEvent("binance", perpID, sec(1), "64997", "1", "64998", "1.5"))
	fs := fills(events)
	if len(fs) != 2 || fs[0].ClientID != "high" || fs[0].Size.String() != "1" || fs[1].ClientID != "low" || fs[1].Size.String() != "0.5" {
		t.Fatalf("fills = %s", dump(events))
	}
}

func TestAtTouchSellsMirrorBuys(t *testing.T) {
	x := touchExchange(t)
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))
	submit(t, x, sec(0), limit("ask", perpID, order.Sell, "1", "65100"))
	// A trade at 65100.1 is strictly through a sell at 65100.
	f := onlyFill(t, run(t, x, tradeEvent("binance", perpID, sec(1), "65100.1", "5", "buy")))
	if f.Price.String() != "65100" || f.Side != order.Sell || f.Liquidity != order.Maker {
		t.Fatalf("fill = %+v", f)
	}
}

func TestAtTouchPostOnlyAndMissingQuote(t *testing.T) {
	x := touchExchange(t)
	// No quote yet: a market order has nothing to trade against.
	if ack, _ := submit(t, x, sec(0), market("early", perpID, order.Buy, "1")); ack.Status != order.Rejected ||
		sim.ReasonOf(ack.Reason) != sim.ReasonNoMarketData {
		t.Fatalf("ack = %+v", ack)
	}
	run(t, x, quoteEvent("binance", perpID, sec(1), "65000", "3", "65000.1", "2"))
	po := limit("po", perpID, order.Buy, "1", "65000.1")
	po.PostOnly = true
	if ack, events := submit(t, x, sec(1), po); ack.Status != order.Rejected ||
		sim.ReasonOf(ack.Reason) != sim.ReasonPostOnlyWouldCross || len(events) != 0 {
		t.Fatalf("ack %+v events %s", ack, dump(events))
	}
	po.ClientID = "po2"
	po.Price = d("65000")
	if ack, _ := submit(t, x, sec(1), po); ack.Status != order.Open {
		t.Fatalf("a post-only bid at the bid rests: %+v", ack)
	}
}
