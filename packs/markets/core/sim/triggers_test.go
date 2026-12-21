// From dedun/core/sim/triggers_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

func stopReq(client string, side order.Side, size, trigger string) order.Request {
	return order.Request{ClientID: order.ClientID(client), Instrument: perpID, Side: side, Type: order.StopMarket,
		Size: d(size), TriggerPrice: d(trigger), ReduceOnly: true}
}

func takeProfitReq(client string, side order.Side, size, trigger string) order.Request {
	r := stopReq(client, side, size, trigger)
	r.Type = order.TakeProfitMarket
	return r
}

// longAfterBar1 is a NextBar exchange holding 0.01 BTC long, bought at bar1's
// open (65223.1 with 2 bps of slippage) and known at 02:00.
func longAfterBar1(t *testing.T) *sim.Exchange {
	t.Helper()
	x := binanceNextBar(t, sim.Latency{}, "10000")
	run(t, x, bar0())
	submit(t, x, hour(1), market("buy-1", perpID, order.Buy, "0.01"))
	run(t, x, bar1())
	if got := position(t, x, perpID); got != "0.01@65223.1" {
		t.Fatalf("position %s", got)
	}
	return x
}

// TestStopLossRestsThenFiresAndFills: a reduce-only sell stop rests outside
// the matching engine (listed, reserving nothing), fires on the first bar
// that trades through its trigger, and is then worked as a market order: on
// NextBar, at the following bar's open.
func TestStopLossRestsThenFiresAndFills(t *testing.T) {
	x := longAfterBar1(t)
	_, avail := balance(t, x, "USDT")
	ack, events := submit(t, x, hour(2), stopReq("stop-1", order.Sell, "0.01", "65000"))
	if ack.Status != order.Open || len(updates(events)) != 1 || len(fills(events)) != 0 {
		t.Fatalf("ack %+v, events %s", ack, dump(events))
	}
	if _, after := balance(t, x, "USDT"); after != avail {
		t.Errorf("a resting reduce-only stop reserved margin: available %s -> %s", avail, after)
	}
	if open := x.OpenOrders(); len(open) != 1 || open[0].ClientID != "stop-1" || open[0].Status != order.Open {
		t.Fatalf("open orders %+v", open)
	}
	// bar2's low is 64900, through the trigger: it fires at bar2's close
	// (03:00) and reaches the engine as a market order, which NextBar fills
	// at bar3's open less slippage.
	events = run(t, x, bar2())
	if len(fills(events)) != 0 {
		t.Fatalf("the stop filled on the bar that fired it: %s", dump(events))
	}
	if open := x.OpenOrders(); len(open) != 1 {
		t.Fatalf("a fired stop is still open until it fills: %+v", open)
	}
	bar3 := barEvent("binance", perpID, hour(3), time.Hour, "64990", "65100", "64500", "64600", "90")
	f := onlyFill(t, run(t, x, bar3))
	// 64990 × (1 − 2 bps) = 64977.002, rounded down to the tick for a sell.
	if f.ClientID != "stop-1" || f.Side != order.Sell || f.Size.String() != "0.01" || f.Price.String() != "64977" || f.Liquidity != order.Taker {
		t.Fatalf("fill = %+v", f)
	}
	if got := position(t, x, perpID); got != "flat" {
		t.Errorf("after the stop: %s", got)
	}
	if open := x.OpenOrders(); len(open) != 0 {
		t.Errorf("open orders after the stop filled: %+v", open)
	}
}

// TestTriggerRules: which events fire a trigger order and which never do.
func TestTriggerRules(t *testing.T) {
	cases := []struct {
		name  string
		req   order.Request
		fires bool
		feed  func(x *sim.Exchange) []order.Event
	}{
		{"a mark at the trigger fires a sell stop", stopReq("s", order.Sell, "0.01", "65000"), true, func(x *sim.Exchange) []order.Event {
			return run(t, x, markEvent("binance", perpID, hour(2).Add(time.Minute), "65000"))
		}},
		{"a mark above it does not", stopReq("s", order.Sell, "0.01", "65000"), false, func(x *sim.Exchange) []order.Event {
			return run(t, x, markEvent("binance", perpID, hour(2).Add(time.Minute), "65000.1"))
		}},
		{"a trade through it fires", stopReq("s", order.Sell, "0.01", "65000"), true, func(x *sim.Exchange) []order.Event {
			return run(t, x, tradeEvent("binance", perpID, hour(2).Add(time.Minute), "64999", "1", ""))
		}},
		{"a quote through it does not", stopReq("s", order.Sell, "0.01", "65000"), false, func(x *sim.Exchange) []order.Event {
			return run(t, x, quoteEvent("binance", perpID, hour(2).Add(time.Minute), "64000", "1", "64001", "1"))
		}},
		{"a take-profit fires on the bar's high", takeProfitReq("s", order.Sell, "0.01", "65750"), true, func(x *sim.Exchange) []order.Event {
			return run(t, x, bar2())
		}},
		{"a take-profit above the high does not", takeProfitReq("s", order.Sell, "0.01", "65750.1"), false, func(x *sim.Exchange) []order.Event {
			return run(t, x, bar2())
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x := exchange(t, binanceRules(t), "binance", atTouch(t, "0", "0"), sim.Latency{}, usdt)
			run(t, x, quoteEvent("binance", perpID, hour(2).Add(-time.Second), "65199.9", "5", "65200", "5"))
			submit(t, x, hour(2).Add(-time.Second), market("buy-1", perpID, order.Buy, "0.01"))
			if got := position(t, x, perpID); got != "0.01@65200" {
				t.Fatalf("position %s", got)
			}
			if ack, _ := submit(t, x, hour(2), c.req); ack.Status != order.Open {
				t.Fatalf("ack %+v", ack)
			}
			events := c.feed(x)
			fired := len(x.OpenOrders()) == 0
			if fired != c.fires {
				t.Fatalf("fired %v, want %v: %s", fired, c.fires, dump(events))
			}
			if c.fires {
				// AtTouch works a fired order at the touch at once.
				if f := onlyFill(t, events); f.ClientID != "s" || f.Side != order.Sell {
					t.Fatalf("fill %+v", f)
				}
			}
		})
	}
}

// TestTriggerRefusals: a trigger order already through its trigger, one on
// spot, and one expiring before it arrives are refused; a fired reduce-only
// stop whose position has gone is refused by the engine.
func TestTriggerRefusals(t *testing.T) {
	x := longAfterBar1(t) // last price 65700 (bar1's close)
	ack, _ := submit(t, x, hour(2), stopReq("through", order.Sell, "0.01", "65800"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonWouldTrigger {
		t.Errorf("a stop above the price: %+v", ack)
	}
	spot := order.Request{ClientID: "spot", Instrument: binanceSpot(t).ID, Side: order.Sell, Type: order.StopMarket, Size: d("0.001"), TriggerPrice: d("60000")}
	if ack, _ := submit(t, x, hour(2), spot); ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInvalidRequest {
		t.Errorf("a spot stop: %+v", ack)
	}
	late := stopReq("late", order.Sell, "0.01", "60000")
	late.ExpireAt = hour(2)
	if ack, _ := submit(t, x, hour(2), late); ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInvalidRequest {
		t.Errorf("an order expiring on arrival: %+v", ack)
	}

	// A stop for more than is left: the stop fires on bar2 while the
	// position is still there, then the exit's market order fills on the same
	// bar, and the stop, with nothing left to reduce, is taken out of the
	// book (as a venue cancels or rejects a reduce-only order whose position
	// closed).
	if ack, _ := submit(t, x, hour(2), stopReq("stop", order.Sell, "0.01", "65000")); ack.Status != order.Open {
		t.Fatalf("stop ack %+v", ack)
	}
	submit(t, x, hour(2), market("exit", perpID, order.Sell, "0.01"))
	events := run(t, x, bar2())
	if got := position(t, x, perpID); got != "flat" {
		t.Fatalf("after the exit: %s", got)
	}
	var refused bool
	for _, u := range updates(events) {
		if u.ClientID == "stop" && u.Status.Terminal() && u.Filled.IsZero() && sim.ReasonOf(u.Reason) == sim.ReasonReduceOnly {
			refused = true
		}
	}
	if !refused || len(x.OpenOrders()) != 0 {
		t.Errorf("the orphaned stop should be refused when it fires: %s, open %+v", dump(events), x.OpenOrders())
	}
}

// TestTriggerCancelAndIdempotency: a resting trigger order is cancelled by
// Cancel and by CancelAll, and resubmitting its client ID with another
// trigger is a conflict.
func TestTriggerCancelAndIdempotency(t *testing.T) {
	x := longAfterBar1(t)
	req := stopReq("stop", order.Sell, "0.01", "64000")
	submit(t, x, hour(2), req)
	other := req
	other.TriggerPrice = d("63000")
	if _, _, err := x.Submit(hour(2), other); !errors.Is(err, sim.ErrClientIDConflict) {
		t.Errorf("another trigger under the same client ID: %v", err)
	}
	if ack, _ := submit(t, x, hour(2), req); ack.Status != order.Open {
		t.Errorf("the same request again: %+v", ack)
	}
	ack, events, err := x.Cancel(hour(2), perpID, "stop")
	if err != nil || ack.Status != order.Canceled || len(updates(events)) != 1 || len(x.OpenOrders()) != 0 {
		t.Fatalf("cancel: %+v %v %s", ack, err, dump(events))
	}
	submit(t, x, hour(2), stopReq("stop-2", order.Sell, "0.01", "64000"))
	submit(t, x, hour(2), takeProfitReq("tp-2", order.Sell, "0.01", "70000"))
	events, err = x.CancelAll(hour(2), "")
	if err != nil || len(updates(events)) != 2 || len(x.OpenOrders()) != 0 {
		t.Fatalf("cancel all: %v %s", err, dump(events))
	}
	// Nothing fires after a cancel.
	if events := run(t, x, bar2()); len(fills(events)) != 0 {
		t.Errorf("a cancelled stop filled: %s", dump(events))
	}
}

// TestGoodTillDateExpiresRestingOrders: a resting limit order and a trigger
// order with ExpireAt are expired at that instant, stamped with it, when the
// clock passes it, and not before.
func TestGoodTillDateExpiresRestingOrders(t *testing.T) {
	x := longAfterBar1(t)
	gtd := limit("gtd", perpID, order.Buy, "0.01", "60000")
	gtd.ExpireAt = hour(2).Add(30 * time.Minute)
	stop := stopReq("stop", order.Sell, "0.01", "60000")
	stop.ExpireAt = hour(2).Add(45 * time.Minute)
	submit(t, x, hour(2), gtd)
	submit(t, x, hour(2), stop)
	events := run(t, x, markEvent("binance", perpID, hour(2).Add(29*time.Minute), "65500"))
	if len(updates(events)) != 0 || len(x.OpenOrders()) != 2 {
		t.Fatalf("before expiry: %s, open %+v", dump(events), x.OpenOrders())
	}
	events, err := x.Advance(hour(3))
	if err != nil {
		t.Fatal(err)
	}
	u := updates(events)
	if len(u) != 2 || u[0].ClientID != "gtd" || u[1].ClientID != "stop" {
		t.Fatalf("expiries: %s", dump(events))
	}
	for i, want := range []time.Time{gtd.ExpireAt, stop.ExpireAt} {
		if u[i].Status != order.Expired || sim.ReasonOf(u[i].Reason) != sim.ReasonGoodTillDate || !u[i].Exchange.Equal(want) {
			t.Errorf("expiry %d: %+v, want Expired at %s", i, u[i], want)
		}
	}
	if len(x.OpenOrders()) != 0 {
		t.Errorf("open after expiry: %+v", x.OpenOrders())
	}
}

// TestTriggersAreDeterministic: the same inputs give the same events, byte
// for byte, whatever order the triggers were placed in relative to other
// orders at the same instant.
func TestTriggersAreDeterministic(t *testing.T) {
	runOnce := func() string {
		x := longAfterBar1(t)
		submit(t, x, hour(2), takeProfitReq("tp", order.Sell, "0.005", "65750"))
		submit(t, x, hour(2), stopReq("sl", order.Sell, "0.005", "65000"))
		events := run(t, x, bar2(), barEvent("binance", perpID, hour(3), time.Hour, "65000", "65100", "64500", "64600", "90"))
		return dump(events)
	}
	a, b := runOnce(), runOnce()
	if a != b {
		t.Fatalf("two runs differ:\n%s\n%s", a, b)
	}
}

// TestDeleverage: an injected auto-deleveraging closes part of a position at
// the price given, books the P&L, charges no fee, and refuses more than the
// position holds.
func TestDeleverage(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", atTouch(t, "0", "0"), sim.Latency{}, map[money.Asset]decimal.Decimal{"USDT": d("10000")})
	run(t, x, quoteEvent("binance", perpID, hour(1), "65000", "5", "65000.1", "5"))
	submit(t, x, hour(1), market("short", perpID, order.Sell, "0.02"))
	before, _ := balance(t, x, "USDT")
	events, err := x.Deleverage(hour(2), perpID, d("0.015"), d("60000"))
	if err != nil {
		t.Fatal(err)
	}
	f := onlyFill(t, events)
	if f.Kind != order.ADLFill || f.ClientID != "" || f.Side != order.Buy || !f.Size.Equal(d("0.015")) || !f.Price.Equal(d("60000")) || !f.Fee.IsZero() || !f.Exchange.Equal(hour(2)) {
		t.Fatalf("fill %+v", f)
	}
	if got := position(t, x, perpID); got != "-0.005@65000" {
		t.Errorf("position %s", got)
	}
	// 0.015 × (65000 − 60000) = 75 USDT of profit, no fee.
	after, _ := balance(t, x, "USDT")
	if want := d(before).Add(d("75")); !d(after).Equal(want) {
		t.Errorf("balance %s, want %s", after, want)
	}
	if _, err := x.Deleverage(hour(2), perpID, d("0.006"), d("60000")); !errors.Is(err, sim.ErrNothingToDeleverage) {
		t.Errorf("more than the position: %v", err)
	}
	if _, err := x.Deleverage(hour(2), binanceQuarterly(t).ID, d("0.001"), d("60000")); !errors.Is(err, sim.ErrNothingToDeleverage) {
		t.Errorf("no position: %v", err)
	}
}

// TestTriggerWithLatency: with submit latency a trigger order joins the
// trigger book when it reaches the engine, and one the price has passed by
// then is refused there, in an Update.
func TestTriggerWithLatency(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", atTouch(t, "0", "0"), sim.Latency{Submit: time.Second}, usdt)
	run(t, x, quoteEvent("binance", perpID, hour(1), "65000", "5", "65000.1", "5"))
	submit(t, x, hour(1), market("buy", perpID, order.Buy, "0.01"))
	run(t, x, markEvent("binance", perpID, hour(1).Add(time.Second), "65000"))
	if got := position(t, x, perpID); got != "0.01@65000.1" {
		t.Fatalf("position %s", got)
	}
	ack, _ := submit(t, x, hour(2), stopReq("ok", order.Sell, "0.005", "64000"))
	late, _ := submit(t, x, hour(2), stopReq("late", order.Sell, "0.005", "64500"))
	if ack.Status != order.Open || late.Status != order.Open || len(x.OpenOrders()) != 0 {
		t.Fatalf("in flight: %+v %+v, open %+v", ack, late, x.OpenOrders())
	}
	// The mark falls to 64400 before they arrive: "late" is already through
	// its trigger when it reaches the engine.
	events := run(t, x, markEvent("binance", perpID, hour(2).Add(500*time.Millisecond), "64400"),
		markEvent("binance", perpID, hour(2).Add(2*time.Second), "64450"))
	var refused bool
	for _, u := range updates(events) {
		if u.ClientID == "late" && u.Status == order.Rejected && sim.ReasonOf(u.Reason) == sim.ReasonWouldTrigger {
			refused = true
		}
	}
	if open := x.OpenOrders(); !refused || len(open) != 1 || open[0].ClientID != "ok" {
		t.Fatalf("refused %v, open %+v: %s", refused, open, dump(events))
	}
}
