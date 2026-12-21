// From dedun/core/sim/inject_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

// shocked builds the flat Binance exchange of the funding tests with shocks.
func shocked(t testing.TB, shocks ...sim.Shock) *sim.Exchange {
	t.Helper()
	x, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: nextBar(t, "0"),
		Margin: sim.AssumedMargin("binance"), Balances: map[money.Asset]decimal.Decimal{"USDT": d("10000")}, Shocks: shocks})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

// longAt65000 buys size BTC of the perpetual: the order is sent at 06:00 and
// fills at the open of the 06:00 bar, 65000, paying 0.05% taker fee.
func longAt65000(t testing.TB, x *sim.Exchange, side order.Side, size string) {
	t.Helper()
	run(t, x, hourBar("binance", perpID, 5, "65000"))
	submit(t, x, hour(6), market("open", perpID, side, size))
	if f := fills(run(t, x, hourBar("binance", perpID, 6, "65000"))); len(f) != 1 {
		t.Fatalf("the entry did not fill: %+v", f)
	}
}

// An ADL shock at 07:30 takes effect at the first market event after it, the
// 08:00 mark of 66000. The long of 0.1 BTC entered at 65000 is in profit, so
// half of it, 0.05, is closed at the mark with no fee: the wallet gains the
// realised 0.05 x 1000 = 50 on top of 10000 - 3.25 (the entry fee).
func TestADLClosesAFractionOfAProfitablePositionAtTheMark(t *testing.T) {
	x := shocked(t, sim.Shock{Kind: sim.ShockDeleverage, At: hour(7).Add(30 * time.Minute), Fraction: d("0.5")})
	longAt65000(t, x, order.Buy, "0.1")
	if events := run(t, x, markEvent("binance", perpID, hour(7), "65500")); len(fills(events)) != 0 {
		t.Fatalf("ADL before its time: %s", dump(events))
	}
	events := run(t, x, markEvent("binance", perpID, hour(8), "66000"))
	f := onlyFill(t, events)
	if f.Kind != order.ADLFill || f.ClientID != "" || f.Side != order.Sell || f.Price.String() != "66000" ||
		f.Size.String() != "0.05" || f.Fee.String() != "0 USDT" || !f.Exchange.Equal(hour(8)) {
		t.Fatalf("ADL fill = %+v", f)
	}
	if got := position(t, x, perpID); got != "0.05@65000" {
		t.Errorf("position = %s", got)
	}
	if total, _ := balance(t, x, "USDT"); total != "10046.75" {
		t.Errorf("wallet = %s, want 10046.75", total)
	}
	done := x.Deleveraged()
	if len(done) != 1 || !done[0].At.Equal(hour(8)) || done[0].Instrument != perpID || done[0].Side != order.Sell ||
		done[0].Size.String() != "0.05" || done[0].Price.String() != "66000" {
		t.Errorf("record = %+v", done)
	}
	// It happens once.
	if events := run(t, x, markEvent("binance", perpID, hour(9), "67000")); len(fills(events)) != 0 {
		t.Errorf("a second ADL: %s", dump(events))
	}
}

// A shock and a Deleverage call deleverage one way: the same position
// closed by the same size at the mark gives the same fill, wallet, position
// and record, whichever path closed it.
func TestAShockAndADeleverageCallAreOneMechanism(t *testing.T) {
	shock := shocked(t, sim.Shock{Kind: sim.ShockDeleverage, At: hour(8), Fraction: d("0.5")})
	longAt65000(t, shock, order.Buy, "0.1")
	byShock := onlyFill(t, run(t, shock, markEvent("binance", perpID, hour(8), "66000")))

	call := shocked(t)
	longAt65000(t, call, order.Buy, "0.1")
	run(t, call, markEvent("binance", perpID, hour(8), "66000"))
	events, err := call.Deleverage(hour(8), perpID, d("0.05"), decimal.Zero) // zero: at the mark
	if err != nil {
		t.Fatal(err)
	}
	byCall := onlyFill(t, events)
	byShock.TradeID, byCall.TradeID = "", ""
	a, b := dump([]order.Event{{Fill: &byShock}}), dump([]order.Event{{Fill: &byCall}})
	if a != b || byCall.Kind != order.ADLFill || byCall.Price.String() != "66000" {
		t.Errorf("shock fill %s, call fill %s", a, b)
	}
	for _, x := range []*sim.Exchange{shock, call} {
		if got := position(t, x, perpID); got != "0.05@65000" {
			t.Errorf("position = %s", got)
		}
		if total, _ := balance(t, x, "USDT"); total != "10046.75" {
			t.Errorf("wallet = %s, want 10046.75", total)
		}
		if done := x.Deleveraged(); len(done) != 1 || done[0].Price.String() != "66000" || done[0].Size.String() != "0.05" {
			t.Errorf("record = %+v", done)
		}
	}
	if _, err := call.Deleverage(hour(9), perpID, d("0.01"), d("-1")); err == nil {
		t.Error("a negative price was accepted")
	}
}

// ADL takes the profitable side only: a short in profit is bought back, a
// long at a loss is left alone. The size rounds down to the quantity step:
// 0.33 of 0.015 is 0.00495, which is 0.004 in steps of 0.001.
func TestADLTakesOnlyTheProfitableSideAndRoundsDown(t *testing.T) {
	short := shocked(t, sim.Shock{Kind: sim.ShockDeleverage, At: hour(8), Fraction: d("0.33")})
	longAt65000(t, short, order.Sell, "0.015")
	f := onlyFill(t, run(t, short, markEvent("binance", perpID, hour(8), "64000")))
	if f.Side != order.Buy || f.Size.String() != "0.004" || f.Price.String() != "64000" {
		t.Errorf("short ADL fill = %+v", f)
	}
	if got := position(t, short, perpID); got != "-0.011@65000" {
		t.Errorf("short position = %s", got)
	}

	losing := shocked(t, sim.Shock{Kind: sim.ShockDeleverage, At: hour(8), Fraction: d("1")})
	longAt65000(t, losing, order.Buy, "0.1")
	if events := run(t, losing, markEvent("binance", perpID, hour(8), "64000")); len(fills(events)) != 0 {
		t.Errorf("a losing position was deleveraged: %s", dump(events))
	}
	if got := position(t, losing, perpID); got != "0.1@65000" || len(losing.Deleveraged()) != 0 {
		t.Errorf("position = %s, record %+v", got, losing.Deleveraged())
	}

	// An ADL limited to another instrument leaves this one alone.
	other := shocked(t, sim.Shock{Kind: sim.ShockDeleverage, At: hour(8), Fraction: d("1"), Instruments: []instrument.ID{"binance:perpetual:BTC-USD:BTC"}})
	longAt65000(t, other, order.Buy, "0.1")
	if events := run(t, other, markEvent("binance", perpID, hour(8), "66000")); len(fills(events)) != 0 {
		t.Errorf("an ADL for another instrument applied: %s", dump(events))
	}
}

// During a halt every new order is refused with venue_halted and a resting
// order does not match, even when the market trades through it; once the
// halt ends it fills as usual.
func TestHaltRefusesOrdersAndStopsMatching(t *testing.T) {
	x := shocked(t, sim.Shock{Kind: sim.ShockHalt, At: hour(7), Until: hour(9)})
	run(t, x, hourBar("binance", perpID, 5, "65000"))
	ack, _ := submit(t, x, hour(6), limit("rest", perpID, order.Buy, "0.1", "64000"))
	if ack.Status != order.Open {
		t.Fatalf("before the halt: %+v", ack)
	}
	run(t, x, hourBar("binance", perpID, 6, "65000"))

	refused, _ := submit(t, x, hour(7), market("in-halt", perpID, order.Buy, "0.1"))
	if refused.Status != order.Rejected || sim.ReasonOf(refused.Reason) != sim.ReasonVenueHalted {
		t.Fatalf("an order in the halt: %+v", refused)
	}
	if x.HaltRefusals() != 1 {
		t.Errorf("refusals = %d", x.HaltRefusals())
	}
	// The 07:00 bar trades down to 63000, through the resting bid, while
	// halted.
	if events := run(t, x, barEvent("binance", perpID, hour(7), time.Hour, "65000", "65000", "63000", "63500", "10")); len(fills(events)) != 0 {
		t.Fatalf("matched during the halt: %s", dump(events))
	}
	// The halt ends at 09:00; the 08:00 bar, known at 09:00, trades through
	// the bid again and the order fills.
	f := onlyFill(t, run(t, x, barEvent("binance", perpID, hour(8), time.Hour, "63500", "64500", "63000", "64200", "10")))
	if f.ClientID != "rest" || !f.Exchange.Equal(hour(9)) {
		t.Errorf("fill after the halt = %+v", f)
	}
	after, _ := submit(t, x, hour(10), market("after", perpID, order.Sell, "0.1"))
	if after.Status != order.Open {
		t.Errorf("an order after the halt: %+v", after)
	}
}

func TestShocksAreValidated(t *testing.T) {
	for name, s := range map[string]sim.Shock{
		"no time":         {Kind: sim.ShockDeleverage, Fraction: d("0.5")},
		"zero fraction":   {Kind: sim.ShockDeleverage, At: hour(1)},
		"fraction over 1": {Kind: sim.ShockDeleverage, At: hour(1), Fraction: d("1.5")},
		"empty halt":      {Kind: sim.ShockHalt, At: hour(1), Until: hour(1)},
		"unknown kind":    {Kind: "flood", At: hour(1)},
	} {
		_, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: nextBar(t, "0"),
			Margin: sim.AssumedMargin("binance"), Balances: usdt, Shocks: []sim.Shock{s}})
		if !errors.Is(err, sim.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
