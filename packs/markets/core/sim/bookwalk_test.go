// From dedun/core/sim/bookwalk_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

// walkExchange builds a BookWalk exchange (4 bps fixed and 100 bps impact
// slippage beyond the displayed depth) with 10 million USDT, and replays the
// opening book at 00:00:
//
//	bids  65000.0 × 3   64999.9 × 5
//	asks  65000.1 × 2   65000.2 × 4   65001.0 × 10
func walkExchange(t testing.TB) *sim.Exchange {
	x := exchange(t, binanceRules(t), "binance", bookWalk(t, "4", "100"), sim.Latency{},
		map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
	run(t, x, openingBook())
	return x
}

func openingBook() marketdata.Event {
	return bookEvent("binance", perpID, sec(0),
		levels("65000", "3", "64999.9", "5"),
		levels("65000.1", "2", "65000.2", "4", "65001", "10"))
}

func TestBookWalkMarketOrderWalksLevels(t *testing.T) {
	x := walkExchange(t)
	// Buy 5: all 2 at 65000.1, then 3 of the 4 at 65000.2.
	_, events := submit(t, x, sec(0), market("m1", perpID, order.Buy, "5"))
	fs := fills(events)
	if len(fs) != 2 || fs[0].Price.String() != "65000.1" || fs[0].Size.String() != "2" ||
		fs[1].Price.String() != "65000.2" || fs[1].Size.String() != "3" {
		t.Fatalf("fills = %s", dump(events))
	}
	// Fees 0.0005 × 130000.2 = 65.0001 and 0.0005 × 195000.6 = 97.5003.
	if fs[0].Fee.String() != "65.0001 USDT" || fs[1].Fee.String() != "97.5003 USDT" {
		t.Errorf("fees %s, %s", fs[0].Fee, fs[1].Fee)
	}
	// Entry (130000.2 + 195000.6) ÷ 5 = 65000.16.
	if got := position(t, x, perpID); got != "5@65000.16" {
		t.Errorf("position = %s", got)
	}

	// The level the order ate stays eaten until the venue reports it again:
	// 1 left at 65000.2, so a second buy of 2 takes 1 there and 1 at 65001.
	_, events = submit(t, x, sec(0), market("m2", perpID, order.Buy, "2"))
	fs = fills(events)
	if len(fs) != 2 || fs[0].Price.String() != "65000.2" || fs[0].Size.String() != "1" || fs[1].Price.String() != "65001" || fs[1].Size.String() != "1" {
		t.Fatalf("second walk = %s", dump(events))
	}

	// A delta restating the level restores it.
	run(t, x, deltaEvent("binance", perpID, sec(1), nil, levels("65000.2", "4")))
	_, events = submit(t, x, sec(1), market("m3", perpID, order.Buy, "1"))
	if f := onlyFill(t, events); f.Price.String() != "65000.2" {
		t.Errorf("restated level: %+v", f)
	}
}

func TestBookWalkBeyondTheDisplayedDepth(t *testing.T) {
	x := walkExchange(t)
	// Buy 20 against 16 displayed: 2, 4 and 10 at their levels, then 4 priced by
	// slippage from the last level 65001 with the displayed depth 16 as the
	// reference volume: participation 4 ÷ 16 = 0.25, √ = 0.5, so 4 + 100 × 0.5
	// = 54 bps and 65001 × 1.0054 = 65352.0054, rounded up to 65352.1.
	_, events := submit(t, x, sec(0), market("big", perpID, order.Buy, "20"))
	fs := fills(events)
	if len(fs) != 4 {
		t.Fatalf("fills = %s", dump(events))
	}
	wantPrices := []string{"65000.1", "65000.2", "65001", "65352.1"}
	wantSizes := []string{"2", "4", "10", "4"}
	for i, f := range fs {
		if f.Price.String() != wantPrices[i] || f.Size.String() != wantSizes[i] || f.Liquidity != order.Taker {
			t.Errorf("fill %d = %+v", i, f)
		}
	}
}

func TestBookWalkLimitOrders(t *testing.T) {
	x := walkExchange(t)

	// Buy 3 limit 65000.2 takes 2 at 65000.1 and 1 at 65000.2.
	_, events := submit(t, x, sec(0), limit("l1", perpID, order.Buy, "3", "65000.2"))
	fs := fills(events)
	if len(fs) != 2 || fs[0].Price.String() != "65000.1" || fs[1].Price.String() != "65000.2" || fs[1].Size.String() != "1" {
		t.Fatalf("fills = %s", dump(events))
	}

	// 3 left at 65000.2 now. IOC 7 at 65000.2 takes those 3 and cancels 4.
	ioc := limit("ioc", perpID, order.Buy, "7", "65000.2")
	ioc.TimeInForce = order.ImmediateOrCancel
	_, events = submit(t, x, sec(0), ioc)
	u := updates(events)
	if f := onlyFill(t, events); f.Size.String() != "3" || u[len(u)-1].Status != order.Expired || u[len(u)-1].Remaining.String() != "4" {
		t.Fatalf("ioc = %s", dump(events))
	}

	// Nothing is left at or below 65000.2. A fill-or-kill for 1 at 65000.2
	// cannot fill and trades nothing; the book is untouched by it.
	fok := limit("fok", perpID, order.Buy, "1", "65000.2")
	fok.TimeInForce = order.FillOrKill
	_, events = submit(t, x, sec(0), fok)
	if len(fills(events)) != 0 || updates(events)[len(updates(events))-1].Status != order.Expired {
		t.Fatalf("fok = %s", dump(events))
	}

	// A GTC buy for 2 at 65001 takes the 10 displayed there... only 2 of them
	// and is done; a GTC buy for 12 takes the remaining 8 and rests 4.
	_, events = submit(t, x, sec(0), limit("g1", perpID, order.Buy, "2", "65001"))
	if f := onlyFill(t, events); f.Price.String() != "65001" || f.Size.String() != "2" {
		t.Fatalf("g1 = %s", dump(events))
	}
	_, events = submit(t, x, sec(0), limit("g2", perpID, order.Buy, "12", "65001"))
	if f := onlyFill(t, events); f.Size.String() != "8" {
		t.Fatalf("g2 = %s", dump(events))
	}
	if open := x.OpenOrders(); len(open) != 1 || open[0].ClientID != "g2" || open[0].Remaining.String() != "4" {
		t.Fatalf("open = %+v", open)
	}
}

func TestBookWalkPostOnly(t *testing.T) {
	x := walkExchange(t)
	po := limit("po", perpID, order.Buy, "1", "65000.1")
	po.PostOnly = true
	if ack, _ := submit(t, x, sec(0), po); ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonPostOnlyWouldCross {
		t.Fatalf("ack = %+v", ack)
	}
	po.ClientID, po.Price = "po2", d("65000")
	if ack, _ := submit(t, x, sec(0), po); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
}

func TestBookWalkQueuePosition(t *testing.T) {
	x := walkExchange(t)
	// A bid for 1 at 65000.0 joins behind the 3 displayed there.
	submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))

	// Cancellations: the venue reports 1 instead of 3 at 65000.0 without a
	// trade. They are taken from the back, so the queue ahead of the order
	// shrinks only because only 1 can be ahead of it.
	run(t, x, deltaEvent("binance", perpID, sec(1), levels("65000", "1"), nil))
	// New volume joins behind: displayed 4 again is 3 more behind the order.
	run(t, x, deltaEvent("binance", perpID, sec(2), levels("65000", "4"), nil))

	// A buyer lifting at 65000.0 does not touch our bid.
	if events := run(t, x, tradeEvent("binance", perpID, sec(3), "65000", "5", "buy")); len(fills(events)) != 0 {
		t.Fatalf("buy-side trade filled a bid: %s", dump(events))
	}
	// Sellers hit 65000.0 for 0.6: the 1 ahead drops to 0.4.
	if events := run(t, x, tradeEvent("binance", perpID, sec(4), "65000", "0.6", "sell")); len(fills(events)) != 0 {
		t.Fatalf("queue not yet cleared: %s", dump(events))
	}
	// 0.4 more clears the queue ahead, and 0.5 of the order fills as maker.
	events := run(t, x, tradeEvent("binance", perpID, sec(5), "65000", "0.9", "sell"))
	f := onlyFill(t, events)
	if f.Price.String() != "65000" || f.Size.String() != "0.5" || f.Liquidity != order.Maker || f.Fee.String() != "6.5 USDT" {
		t.Fatalf("fill = %+v", f)
	}
	// The next trade fills the other 0.5; the public volume behind us is not ours.
	events = run(t, x, tradeEvent("binance", perpID, sec(6), "65000", "10", "sell"))
	if f := onlyFill(t, events); f.Size.String() != "0.5" {
		t.Fatalf("second fill = %+v", f)
	}
	if len(x.OpenOrders()) != 0 {
		t.Error("order should be filled")
	}
}

func TestBookWalkTradeThroughClearsTheLevel(t *testing.T) {
	x := walkExchange(t)
	submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))
	// A sell at 64999.9 is below our bid: the whole level traded, queue and all.
	events := run(t, x, tradeEvent("binance", perpID, sec(1), "64999.9", "0.1", "sell"))
	if f := onlyFill(t, events); f.Size.String() != "1" || f.Price.String() != "65000" || f.Liquidity != order.Maker {
		t.Fatalf("fill = %s", dump(events))
	}
}

func TestBookWalkBookCrossFillsCappedBySizeThroughTheLevel(t *testing.T) {
	x := walkExchange(t)
	submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))
	// Asks reappear at 64999.8 × 0.7 and 64999.95... only 0.7 trades through.
	events := run(t, x, deltaEvent("binance", perpID, sec(1), nil, levels("64999.8", "0.7")))
	if f := onlyFill(t, events); f.Size.String() != "0.7" || f.Price.String() != "65000" {
		t.Fatalf("fill = %s", dump(events))
	}
	if open := x.OpenOrders(); len(open) != 1 || open[0].Remaining.String() != "0.3" {
		t.Fatalf("open = %+v", open)
	}
}

func TestBookWalkSellSideAndCancel(t *testing.T) {
	x := walkExchange(t)
	submit(t, x, sec(0), limit("s", perpID, order.Sell, "1", "65000.1"))
	// Our offer queues behind the 2 displayed at 65000.1. A buyer taking 2
	// clears that queue; a further 0.4 fills 0.4 of ours.
	if events := run(t, x, tradeEvent("binance", perpID, sec(1), "65000.1", "2", "buy")); len(fills(events)) != 0 {
		t.Fatalf("filled too early: %s", dump(events))
	}
	if f := onlyFill(t, run(t, x, tradeEvent("binance", perpID, sec(2), "65000.1", "0.4", "buy"))); f.Size.String() != "0.4" || f.Side != order.Sell {
		t.Fatalf("fill = %+v", f)
	}
	// Cancelling drops the remaining 0.6 from the queue.
	if ack, _, _ := x.Cancel(sec(3), perpID, "s"); ack.Status != order.Canceled {
		t.Fatalf("cancel ack = %+v", ack)
	}
	if events := run(t, x, tradeEvent("binance", perpID, sec(4), "65000.1", "10", "buy")); len(fills(events)) != 0 {
		t.Fatalf("cancelled order filled: %s", dump(events))
	}
}
