// From dedun/core/sim/nextbar_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

const perpID = "binance:perpetual:BTC-USDT:USDT"

// The three hourly bars every NextBar test replays (1h trade bars of the
// Binance perpetual, each known at its close):
//
//	bar0 00:00-01:00  O 65000  H 65500  L 64800  C 65200  vol 100   known 01:00
//	bar1 01:00-02:00  O 65210  H 65800  L 65100  C 65700  vol 120   known 02:00
//	bar2 02:00-03:00  O 65700  H 65750  L 64900  C 65000  vol 150   known 03:00
func bar0() marketdata.Event {
	return barEvent("binance", perpID, hour(0), time.Hour, "65000", "65500", "64800", "65200", "100")
}
func bar1() marketdata.Event {
	return barEvent("binance", perpID, hour(1), time.Hour, "65210", "65800", "65100", "65700", "120")
}
func bar2() marketdata.Event {
	return barEvent("binance", perpID, hour(2), time.Hour, "65700", "65750", "64900", "65000", "150")
}

func binanceNextBar(t testing.TB, latency sim.Latency, usdtBalance string) *sim.Exchange {
	t.Helper()
	return exchange(t, binanceRules(t), "binance", nextBar(t, "2"), latency, map[money.Asset]decimal.Decimal{"USDT": d(usdtBalance)})
}

func TestNextBarMarketBuyFillsAtNextOpenPlusSlippage(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())

	// The strategy sees bar0 close at 01:00 and buys 0.01 BTC at market.
	ack, events := submit(t, x, hour(1), market("buy-1", perpID, order.Buy, "0.01"))
	if ack.Status != order.Open || ack.VenueOrderID == "" || !ack.Received.Equal(hour(1)) {
		t.Fatalf("ack = %+v", ack)
	}
	if u := updates(events); len(u) != 1 || u[0].Status != order.Open || len(fills(events)) != 0 {
		t.Fatalf("submit events = %s", dump(events))
	}

	// bar1 opens at 01:00, exactly when the order arrived, so it is the
	// order's bar. Market price = open 65210 × (1 + 2 bps) = 65223.042,
	// rounded up to the 0.1 tick = 65223.1, inside [65100, 65800].
	events = run(t, x, bar1())
	f := onlyFill(t, events)
	if f.Price.String() != "65223.1" || f.Size.String() != "0.01" || f.Liquidity != order.Taker || f.ClientID != "buy-1" {
		t.Fatalf("fill = %+v", f)
	}
	// Reported when bar1 closes, not when it opened.
	if !f.Exchange.Equal(hour(2)) || !f.Received.Equal(hour(2)) {
		t.Errorf("fill times %s / %s", f.Exchange, f.Received)
	}
	// Taker fee: 0.0005 × (0.01 × 65223.1 = 652.231) = 0.3261155 USDT, charged
	// (positive) in the settle asset.
	if f.Fee.String() != "0.3261155 USDT" {
		t.Errorf("fee = %s", f.Fee)
	}
	u := updates(events)
	if len(u) != 1 || u[0].Status != order.Filled || u[0].Filled.String() != "0.01" || !u[0].Remaining.IsZero() {
		t.Errorf("update = %+v", u)
	}

	// Wallet 10000 − 0.3261155 = 9999.6738845; unrealised at the bar1 close
	// 65700 is 0.01 × (65700 − 65223.1) = 4.769; initial margin is 10% of the
	// 657 notional, so available = 9999.6738845 + 4.769 − 65.7 = 9938.7428845.
	total, available := balance(t, x, "USDT")
	if total != "9999.6738845" || available != "9938.7428845" {
		t.Errorf("balance total %s available %s", total, available)
	}
	if got := position(t, x, perpID); got != "0.01@65223.1" {
		t.Errorf("position = %s", got)
	}
}

func TestNextBarLatencyCostsOneBar(t *testing.T) {
	// 100 ms to the engine, 50 ms back. The order arrives at 01:00:00.100,
	// inside bar1, so bar1's open is not available to it: it waits for bar2.
	x := binanceNextBar(t, sim.Latency{Submit: 100 * time.Millisecond, Report: 50 * time.Millisecond}, "10000")
	run(t, x, bar0())
	ack, events := submit(t, x, hour(1), market("buy-1", perpID, order.Buy, "0.01"))
	if ack.Status != order.Open || !ack.Received.Equal(hour(1).Add(150*time.Millisecond)) || len(events) != 0 {
		t.Fatalf("ack %+v events %s", ack, dump(events))
	}
	if len(x.OpenOrders()) != 0 {
		t.Fatal("an order still in flight is not open at the venue")
	}

	events = run(t, x, bar1())
	if len(fills(events)) != 0 {
		t.Fatalf("bar1 must not fill an order that arrived inside it: %s", dump(events))
	}
	u := updates(events)
	if len(u) != 1 || u[0].Status != order.Open || !u[0].Exchange.Equal(hour(1).Add(100*time.Millisecond)) ||
		!u[0].Received.Equal(hour(1).Add(150*time.Millisecond)) {
		t.Fatalf("the order reaches the engine at 01:00:00.100: %s", dump(events))
	}

	// bar2 open 65700 × 1.0002 = 65713.14, rounded up to 65713.2, inside
	// [64900, 65750]; reported at 03:00 and received 50 ms later.
	events = run(t, x, bar2())
	f := onlyFill(t, events)
	if f.Price.String() != "65713.2" || !f.Exchange.Equal(hour(3)) || !f.Received.Equal(hour(3).Add(50*time.Millisecond)) {
		t.Fatalf("fill = %+v", f)
	}
}

func TestNextBarLimitOrders(t *testing.T) {
	t.Run("resting buy fills only when the bar trades strictly through", func(t *testing.T) {
		x := binanceNextBar(t, sim.Latency{}, "10000")
		run(t, x, bar0())
		// Limit 65100 equals bar1's low: touching is not enough.
		submit(t, x, hour(1), limit("touch", perpID, order.Buy, "0.01", "65100"))
		// Limit 65000 is below bar1's low of 65100 and above bar2's 64900.
		submit(t, x, hour(1), limit("through", perpID, order.Buy, "0.01", "65000"))
		if events := run(t, x, bar1()); len(fills(events)) != 0 {
			t.Fatalf("bar1 only touched 65100: %s", dump(events))
		}
		events := run(t, x, bar2())
		// bar2 low 64900 is below both limits: each fills in full at its own
		// limit, as maker. Maker fee 0.0002 × (0.01 × 65100 = 651) = 0.1302 and
		// 0.0002 × (0.01 × 65000 = 650) = 0.13, in arrival-then-client order.
		fs := fills(events)
		if len(fs) != 2 {
			t.Fatalf("fills = %s", dump(events))
		}
		if fs[0].ClientID != "through" || fs[0].Price.String() != "65000" || fs[0].Fee.String() != "0.13 USDT" || fs[0].Liquidity != order.Maker {
			t.Errorf("first fill %+v", fs[0])
		}
		if fs[1].ClientID != "touch" || fs[1].Price.String() != "65100" || fs[1].Fee.String() != "0.1302 USDT" {
			t.Errorf("second fill %+v", fs[1])
		}
	})

	t.Run("marketable limit takes the open with slippage, capped at the limit", func(t *testing.T) {
		x := binanceNextBar(t, sim.Latency{}, "10000")
		run(t, x, bar0())
		// Limit 65300 is above bar1's open 65210: taker at the slipped open
		// 65223.1, which is inside the limit.
		submit(t, x, hour(1), limit("roomy", perpID, order.Buy, "0.01", "65300"))
		// Limit 65215 is above the open but below the slipped price 65223.1:
		// it fills at its limit, as taker (0.0005 × 652.15 = 0.326075).
		submit(t, x, hour(1), limit("tight", perpID, order.Buy, "0.01", "65215"))
		fs := fills(run(t, x, bar1()))
		if len(fs) != 2 || fs[0].ClientID != "roomy" || fs[0].Price.String() != "65223.1" || fs[0].Liquidity != order.Taker {
			t.Fatalf("fills = %+v", fs)
		}
		if fs[1].Price.String() != "65215" || fs[1].Fee.String() != "0.326075 USDT" || fs[1].Liquidity != order.Taker {
			t.Errorf("tight fill = %+v", fs[1])
		}
	})

	t.Run("a sell mirrors a buy", func(t *testing.T) {
		x := binanceNextBar(t, sim.Latency{}, "10000")
		run(t, x, bar0())
		// Sell limit 65790 rests above the open 65210 and bar1's high 65800 is
		// strictly through it: fills at 65790 as maker.
		submit(t, x, hour(1), limit("sell", perpID, order.Sell, "0.01", "65790"))
		f := onlyFill(t, run(t, x, bar1()))
		if f.Price.String() != "65790" || f.Liquidity != order.Maker || f.Side != order.Sell {
			t.Fatalf("fill = %+v", f)
		}
		if got := position(t, x, perpID); got != "-0.01@65790" {
			t.Errorf("position = %s", got)
		}
	})
}

func TestNextBarImmediateOrdersExpireAfterTheirBar(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	ioc := limit("ioc", perpID, order.Buy, "0.01", "65000")
	ioc.TimeInForce = order.ImmediateOrCancel
	fok := limit("fok", perpID, order.Buy, "0.01", "65000")
	fok.TimeInForce = order.FillOrKill
	submit(t, x, hour(1), ioc)
	submit(t, x, hour(1), fok)
	events := run(t, x, bar1())
	u := updates(events)
	if len(fills(events)) != 0 || len(u) != 2 {
		t.Fatalf("events = %s", dump(events))
	}
	if u[0].ClientID != "fok" || u[0].Status != order.Expired || sim.ReasonOf(u[0].Reason) != sim.ReasonFillOrKillUnfilled {
		t.Errorf("fok update = %+v", u[0])
	}
	if u[1].ClientID != "ioc" || u[1].Status != order.Expired || sim.ReasonOf(u[1].Reason) != sim.ReasonImmediateUnfilled {
		t.Errorf("ioc update = %+v", u[1])
	}
	if len(x.OpenOrders()) != 0 {
		t.Error("nothing should be left open")
	}
}

func TestNextBarPostOnly(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	cross := limit("cross", perpID, order.Buy, "0.01", "65300")
	cross.PostOnly = true
	rest := limit("rest", perpID, order.Buy, "0.01", "65000")
	rest.PostOnly = true
	submit(t, x, hour(1), cross)
	submit(t, x, hour(1), rest)
	// bar1 opens at 65210, below the 65300 bid: a post-only bid there would
	// have taken liquidity, so it is refused; the 65000 bid rests.
	events := run(t, x, bar1())
	u := updates(events)
	if len(fills(events)) != 0 || len(u) != 1 || u[0].ClientID != "cross" || u[0].Status != order.Rejected ||
		sim.ReasonOf(u[0].Reason) != sim.ReasonPostOnlyWouldCross {
		t.Fatalf("events = %s", dump(events))
	}
	if open := x.OpenOrders(); len(open) != 1 || open[0].ClientID != "rest" {
		t.Errorf("open orders = %+v", open)
	}
}

func TestReduceOnly(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())

	// Flat: a reduce-only order has nothing to reduce.
	ro := market("ro-flat", perpID, order.Sell, "0.01")
	ro.ReduceOnly = true
	ack, events := submit(t, x, hour(1), ro)
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonReduceOnly || len(events) != 0 {
		t.Fatalf("ack %+v events %s", ack, dump(events))
	}

	// Open a long of 0.01, then try to add to it with a reduce-only buy.
	submit(t, x, hour(1), market("open", perpID, order.Buy, "0.01"))
	run(t, x, bar1())
	grow := market("ro-grow", perpID, order.Buy, "0.01")
	grow.ReduceOnly = true
	if ack, _ := submit(t, x, hour(2), grow); ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonReduceOnly {
		t.Fatalf("a reduce-only buy against a long must be refused: %+v", ack)
	}

	// A reduce-only sell larger than the position executes only up to the
	// position and the remainder is cancelled, so it can never flip it.
	shrink := market("ro-shrink", perpID, order.Sell, "0.02")
	shrink.ReduceOnly = true
	if ack, _ := submit(t, x, hour(2), shrink); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	events = run(t, x, bar2())
	f := onlyFill(t, events)
	if f.Size.String() != "0.01" || f.Side != order.Sell {
		t.Fatalf("fill = %+v", f)
	}
	u := updates(events)
	if last := u[len(u)-1]; last.Status != order.Expired || last.Filled.String() != "0.01" || last.Remaining.String() != "0.01" {
		t.Errorf("final update = %+v", last)
	}
	if got := position(t, x, perpID); got != "flat" {
		t.Errorf("position = %s", got)
	}
	// Sold at bar2's open 65700 − 2 bps = 65686.86, rounded down to 65686.8;
	// bought at 65223.1. Realised 0.01 × (65686.8 − 65223.1) = 4.637.
	// Fees: 0.3261155 on the buy, 0.0005 × 656.868 = 0.3284340 on the sell.
	// Wallet = 10000 + 4.637 − 0.3261155 − 0.328434 = 10003.9824505.
	if total, _ := balance(t, x, "USDT"); total != "10003.9824505" {
		t.Errorf("wallet = %s", total)
	}
}

func TestSubmitIsIdempotentOnClientID(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	req := limit("same", perpID, order.Buy, "0.01", "65000")
	first, _ := submit(t, x, hour(1), req)
	again, events := submit(t, x, hour(1), req)
	if again != first || len(events) != 0 {
		t.Fatalf("resubmit returned %+v / %s, want %+v", again, dump(events), first)
	}
	if len(x.OpenOrders()) != 1 {
		t.Fatalf("one order, got %d", len(x.OpenOrders()))
	}

	// The same ID with a different size is a conflict: the original ack comes
	// back with an error, never a Rejected ack that would read as a dead order.
	other := req
	other.Size = d("0.02")
	ack, _, err := x.Submit(hour(1), other)
	if !errors.Is(err, sim.ErrClientIDConflict) || ack != first || len(x.OpenOrders()) != 1 {
		t.Fatalf("conflict: ack %+v err %v", ack, err)
	}

	// A rejected order is remembered too: the retry gets the same rejection.
	bad := limit("bad", perpID, order.Buy, "0.01", "65000.05")
	rejected, _ := submit(t, x, hour(1), bad)
	retry, _ := submit(t, x, hour(1), bad)
	if rejected.Status != order.Rejected || retry != rejected {
		t.Fatalf("rejected %+v retry %+v", rejected, retry)
	}
}

func TestCancel(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	submit(t, x, hour(1), limit("c1", perpID, order.Buy, "0.01", "65000"))

	ack, events, err := x.Cancel(hour(1), perpID, "c1")
	if err != nil || ack.Status != order.Canceled {
		t.Fatalf("ack %+v err %v", ack, err)
	}
	if u := updates(events); len(u) != 1 || u[0].Status != order.Canceled || u[0].Remaining.String() != "0.01" {
		t.Fatalf("events = %s", dump(events))
	}
	// bar2 trades through 65000 but the order is gone.
	if events := run(t, x, bar1(), bar2()); len(fills(events)) != 0 {
		t.Fatalf("cancelled order filled: %s", dump(events))
	}

	if ack, _, _ := x.Cancel(hour(3), perpID, "never-sent"); ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonUnknownOrder {
		t.Errorf("unknown order ack = %+v", ack)
	}
	if ack, _, _ := x.Cancel(hour(3), perpID, "c1"); ack.Status != order.Canceled || sim.ReasonOf(ack.Reason) != sim.ReasonNotOpen {
		t.Errorf("repeat cancel ack = %+v", ack)
	}
}

func TestCancelRacesWithFillUnderLatency(t *testing.T) {
	// Cancels pay the same latency as orders, so an order can fill before
	// the cancel reaches the engine.
	x := binanceNextBar(t, sim.Latency{Submit: time.Second}, "10000")
	run(t, x, bar0())
	submit(t, x, hour(1), limit("race", perpID, order.Buy, "0.01", "65000"))
	// The order arrives at 01:00:01. Sending the cancel at 02:00 makes it
	// arrive at 02:00:01, after bar2... which opens at 02:00 and is processed
	// at 03:00, so run bar1 first and then cancel at 02:00.
	run(t, x, bar1())
	ack, events, err := x.Cancel(hour(2), perpID, "race")
	if err != nil || ack.Status != order.Open || sim.ReasonOf(ack.Reason) != sim.ReasonCancelPending || len(events) != 0 {
		t.Fatalf("pending cancel: ack %+v events %s err %v", ack, dump(events), err)
	}
	// bar2 (02:00-03:00) trades through 65000: the cancel arrives at 02:00:01,
	// before bar2 is known at 03:00, so it wins and nothing fills.
	events = run(t, x, bar2())
	if len(fills(events)) != 0 {
		t.Fatalf("cancel arrived first: %s", dump(events))
	}
	if u := updates(events); len(u) != 1 || u[0].Status != order.Canceled {
		t.Fatalf("events = %s", dump(events))
	}
}

func TestStaticRejections(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	tests := []struct {
		name string
		req  order.Request
		want sim.Reason
	}{
		{"off tick", limit("a", perpID, order.Buy, "0.01", "65000.05"), sim.ReasonOffTick},
		{"off lot", limit("b", perpID, order.Buy, "0.0105", "65000"), sim.ReasonOffLotStep},
		{"zero size", market("c", perpID, order.Buy, "0"), sim.ReasonQuantityNotPositive},
		{"below minimum notional", limit("d", perpID, order.Buy, "0.001", "65000"), sim.ReasonBelowMinNotional},
		{"unknown instrument", market("e", "binance:perpetual:ETH-USDT:USDT", order.Buy, "1"), sim.ReasonUnknownInstrument},
		{"malformed", order.Request{ClientID: "f", Instrument: perpID, Side: "hold", Type: order.Market, Size: d("0.01")}, sim.ReasonInvalidRequest},
	}
	for _, tt := range tests {
		ack, events := submit(t, x, hour(1), tt.req)
		if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != tt.want || ack.VenueOrderID != "" || len(events) != 0 {
			t.Errorf("%s: ack %+v events %s, want reason %s", tt.name, ack, dump(events), tt.want)
		}
	}
}

func TestInitialMarginAdmission(t *testing.T) {
	// 60 USDT cannot carry 0.01 BTC at 10% initial margin plus fees: the
	// reservation is 0.01 × 65200 × (0.10 + 0.0005) = 65.526 USDT.
	x := binanceNextBar(t, sim.Latency{}, "60")
	run(t, x, bar0())
	ack, events := submit(t, x, hour(1), market("big", perpID, order.Buy, "0.01"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInsufficientMargin || len(events) != 0 {
		t.Fatalf("ack %+v events %s", ack, dump(events))
	}
	// 0.009 BTC needs 0.009 × 65200 × 0.1005 = 58.97 USDT and is admitted.
	if ack, _ := submit(t, x, hour(1), market("small", perpID, order.Buy, "0.009")); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	// A resting order reserves its margin, so a second one cannot reuse it:
	// 0.009 more would need another 58.97 USDT against 60 − 58.97 = 1.03.
	if ack, _ := submit(t, x, hour(1), market("second", perpID, order.Buy, "0.009")); ack.Status != order.Rejected ||
		sim.ReasonOf(ack.Reason) != sim.ReasonInsufficientMargin {
		t.Fatalf("second order must not fit: %+v", ack)
	}
}

func TestTimeOrderAndVenueChecks(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0(), bar1())
	if _, err := x.OnMarket(bar0()); !errors.Is(err, sim.ErrTimeOrder) {
		t.Errorf("an old event: %v", err)
	}
	if _, _, err := x.Submit(hour(1), market("late", perpID, order.Buy, "0.01")); !errors.Is(err, sim.ErrTimeOrder) {
		t.Errorf("a submit in the past: %v", err)
	}
	foreign := bar2()
	foreign.Venue = "deribit"
	if _, err := x.OnMarket(foreign); !errors.Is(err, sim.ErrWrongVenue) {
		t.Errorf("another venue's event: %v", err)
	}
	// None of those refusals changed anything: the exchange still works.
	if _, err := x.OnMarket(bar2()); err != nil {
		t.Errorf("exchange should be unharmed: %v", err)
	}
}

func TestReduceOnlyOrdersAreCancelledWhenThePositionCloses(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	submit(t, x, hour(1), market("open", perpID, order.Buy, "0.02"))
	run(t, x, bar1())
	// A reduce-only take-profit rests above the market.
	tp := limit("tp", perpID, order.Sell, "0.02", "70000")
	tp.ReduceOnly = true
	if ack, _ := submit(t, x, hour(2), tp); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	// A market sell closes the position first. The venue then cancels the
	// take-profit, which has nothing left to reduce.
	submit(t, x, hour(2), market("exit", perpID, order.Sell, "0.02"))
	events := run(t, x, bar2())
	u := updates(events)
	last := u[len(u)-1]
	if last.ClientID != "tp" || last.Status != order.Canceled || sim.ReasonOf(last.Reason) != sim.ReasonReduceOnly {
		t.Fatalf("events = %s", dump(events))
	}
	if len(x.OpenOrders()) != 0 {
		t.Errorf("open = %+v", x.OpenOrders())
	}
}
