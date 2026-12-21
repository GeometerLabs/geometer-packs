// From dedun/core/sim/liquidation_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

const coinMID = "binance:perpetual:BTC-USD:BTC"

// leveragedLong opens a long of 0.15 BTC at 65000 on a 1000 USDT account
// (about 9.75x), with the ASSUMED Binance margin terms: initial 10%,
// maintenance 1%, liquidation fee 1.25%.
//
// The taker fee is 0.0005 × 9750 = 4.875, so the wallet is 995.125. With
// mark m the pool's equity is 995.125 + 0.15 × (m − 65000) and its
// maintenance requirement 0.01 × 0.15 × m = 0.0015 m. They cross at
// m = 8754.875 ÷ 0.1485 = 58956.93.
func leveragedLong(t testing.TB) *sim.Exchange {
	x, _ := leveragedLongEvents(t)
	return x
}

// leveragedLongEvents is leveragedLong that also returns every event emitted
// while building the position.
func leveragedLongEvents(t testing.TB) (*sim.Exchange, []order.Event) {
	x := binanceNextBar(t, sim.Latency{}, "1000")
	all := x.OpeningBalances(hour(4))
	all = append(all, run(t, x, hourBar("binance", perpID, 4, "65000"))...)
	ack, events := submit(t, x, hour(5), market("long", perpID, order.Buy, "0.15"))
	if ack.Status != order.Open {
		// 0.15 × 65000 × (0.10 + 0.0005) = 979.875 fits in 1000.
		t.Fatalf("ack = %+v", ack)
	}
	all = append(append(all, events...), run(t, x, hourBar("binance", perpID, 5, "65000"))...)
	if got := position(t, x, perpID); got != "0.15@65000" {
		t.Fatalf("position = %s", got)
	}
	return x, all
}

func TestLiquidationWhenMarkFallsThroughMaintenance(t *testing.T) {
	x := leveragedLong(t)
	// A reduce-only exit order is resting; liquidation cancels it.
	exit := limit("exit", perpID, order.Sell, "0.05", "70000")
	exit.ReduceOnly = true
	submit(t, x, hour(6), exit)

	// Mark 59000: equity 995.125 − 900 = 95.125, maintenance 88.5. Healthy,
	// though there is no margin left to open anything: available is zero.
	if events := run(t, x, markEvent("binance", perpID, hour(7), "59000")); len(events) != 0 {
		t.Fatalf("liquidated too early: %s", dump(events))
	}
	if total, available := balance(t, x, "USDT"); total != "995.125" || available != "0" {
		t.Errorf("at 59000: total %s available %s", total, available)
	}

	// Mark 58900: equity 995.125 − 915 = 80.125 < maintenance 88.35.
	events := run(t, x, markEvent("binance", perpID, hour(8), "58900"))
	u := updates(events)
	if len(u) != 1 || u[0].ClientID != "exit" || u[0].Status != order.Canceled || sim.ReasonOf(u[0].Reason) != sim.ReasonLiquidation {
		t.Fatalf("the resting order should be cancelled: %s", dump(events))
	}
	f := onlyFill(t, events)
	// Closed at the mark. The 1.25% fee on the 8835 notional would be 110.4375,
	// but the loss 0.15 × 6100 = 915 leaves 80.125 of the wallet, and the fee
	// is taken from that.
	if f.Kind != order.LiquidationFill || f.ClientID != "" || f.Side != order.Sell || f.Price.String() != "58900" ||
		f.Size.String() != "0.15" || f.Fee.String() != "80.125 USDT" || f.Liquidity != order.Taker || !f.Exchange.Equal(hour(8)) {
		t.Fatalf("liquidation fill = %+v", f)
	}
	if got := position(t, x, perpID); got != "flat" {
		t.Errorf("position = %s", got)
	}
	if total, _ := balance(t, x, "USDT"); total != "0" {
		t.Errorf("wallet = %s", total)
	}
	if len(cashFlows(events)) != 0 || len(x.Shortfalls()) != 0 {
		t.Errorf("no shortfall expected: %s", dump(events))
	}
}

func TestLiquidationShortfallIsCreditedAndReported(t *testing.T) {
	x := leveragedLong(t)
	// The mark gaps to 57000: the loss 0.15 × 8000 = 1200 exceeds the wallet
	// 995.125 by 204.875. The venue absorbs it: the balance is floored at zero
	// by a settlement cash flow and the shortfall is recorded.
	events := run(t, x, markEvent("binance", perpID, hour(7), "57000"))
	f := onlyFill(t, events)
	if f.Kind != order.LiquidationFill || f.Price.String() != "57000" || f.Fee.String() != "0 USDT" {
		t.Fatalf("fill = %+v", f)
	}
	cf := cashFlows(events)
	if len(cf) != 1 {
		t.Fatalf("events = %s", dump(events))
	}
	flow := cf[0].CashFlow
	if flow.Kind != account.Settlement || flow.Instrument != perpID || flow.Amount.String() != "204.875 USDT" || !strings.HasPrefix(flow.ID, "insurance:USDT:") {
		t.Fatalf("shortfall flow = %+v", flow)
	}
	if total, available := balance(t, x, "USDT"); total != "0" || available != "0" {
		t.Errorf("balance %s / %s must not be negative", total, available)
	}
	sf := x.Shortfalls()
	if len(sf) != 1 || sf[0].Asset != "USDT" || sf[0].Amount.String() != "204.875" || !sf[0].At.Equal(hour(7)) {
		t.Errorf("shortfalls = %+v", sf)
	}
}

func TestMarginPoolsAreSeparatePerSettleAsset(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", nextBar(t, "0"), sim.Latency{},
		map[money.Asset]decimal.Decimal{"USDT": d("1000"), "BTC": d("1")})
	run(t, x, hourBar("binance", perpID, 4, "65000"), hourBar("binance", coinMID, 4, "65000"))
	// 0.15 BTC long on the USDT perpetual; 100 contracts (10 000 USD) long on
	// the BTC-margined one.
	submit(t, x, hour(5), market("usdt-long", perpID, order.Buy, "0.15"))
	submit(t, x, hour(5), market("btc-long", coinMID, order.Buy, "100"))
	run(t, x, hourBar("binance", perpID, 5, "65000"), hourBar("binance", coinMID, 5, "65000"))
	if position(t, x, coinMID) != "100@65000" {
		t.Fatalf("coin-m position = %s", position(t, x, coinMID))
	}

	// The USDT pool is liquidated by a fall in its own mark; the BTC pool, with
	// its own wallet and its own (unchanged) mark, is untouched.
	events := run(t, x, markEvent("binance", perpID, hour(7), "58000"))
	f := onlyFill(t, events)
	if f.Instrument != perpID || f.Kind != order.LiquidationFill {
		t.Fatalf("fill = %+v", f)
	}
	if position(t, x, perpID) != "flat" || position(t, x, coinMID) != "100@65000" {
		t.Errorf("positions: usdt %s, btc %s", position(t, x, perpID), position(t, x, coinMID))
	}
	if usdt, _ := balance(t, x, "USDT"); usdt != "0" {
		t.Errorf("USDT wallet = %s", usdt)
	}
	// 100 contracts × 100 USD at 65000 is 0.15384615 BTC of notional, with a
	// taker fee of 0.0005 × that = 0.0000769230769 → 0.00007692 BTC.
	if btc, _ := balance(t, x, "BTC"); btc != "0.99992308" {
		t.Errorf("BTC wallet = %s", btc)
	}
}

func TestShortPositionLiquidatesOnARise(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "1000")
	run(t, x, hourBar("binance", perpID, 4, "65000"))
	submit(t, x, hour(5), market("short", perpID, order.Sell, "0.15"))
	run(t, x, hourBar("binance", perpID, 5, "65000"))
	// Equity is 995.125 − 0.15 × (m − 65000) against maintenance 0.0015 m. At
	// m = 71000 that is 95.125 against 106.5, so the account is liquidated.
	events := run(t, x, markEvent("binance", perpID, hour(7), "71000"))
	f := onlyFill(t, events)
	if f.Kind != order.LiquidationFill || f.Side != order.Buy || f.Price.String() != "71000" {
		t.Fatalf("fill = %+v", f)
	}
	// Loss 900 leaves 95.125; the fee 0.0125 × 10650 = 133.125 takes all of it.
	if f.Fee.String() != "95.125 USDT" {
		t.Errorf("fee = %s", f.Fee)
	}
}

func TestLiquidationFeeIsSharedAcrossThePoolNotTakenInInstrumentOrder(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "2000")
	quarterly := binanceQuarterly(t).ID
	run(t, x, hourBar("binance", perpID, 4, "65000"), hourBar("binance", quarterly, 4, "65500"))
	// Long 0.15 on the perpetual (9750 notional) and 0.1 on the quarterly
	// (6550), both in the USDT pool. Taker fees 4.875 + 3.275 leave 1991.85.
	submit(t, x, hour(5), market("perp", perpID, order.Buy, "0.15"))
	submit(t, x, hour(5), market("dated", quarterly, order.Buy, "0.1"))
	run(t, x, hourBar("binance", perpID, 5, "65000"), hourBar("binance", quarterly, 5, "65500"))

	// Both marks fall to 57500. The loss is 0.15 × 7500 + 0.1 × 8000 = 1925,
	// leaving 66.85 of the wallet against a maintenance requirement of
	// 1% × (8625 + 5750) = 143.75: liquidated.
	if events := run(t, x, markEvent("binance", perpID, hour(7), "57500")); len(events) != 0 {
		t.Fatalf("liquidated with the quarterly still at 65500: %s", dump(events))
	}
	events := run(t, x, markEvent("binance", quarterly, hour(7), "57500"))
	fs := fills(events)
	if len(fs) != 2 || fs[0].Instrument != quarterly || fs[1].Instrument != perpID {
		t.Fatalf("fills = %s", dump(events))
	}
	// Fees at 1.25% would be 71.875 and 107.8125, 179.6875 together, more than
	// the 66.85 left. The shortage is shared in proportion (40% and 60%): the
	// instrument that happens to be closed first does not get off lightly.
	if fs[0].Fee.String() != "26.74 USDT" || fs[1].Fee.String() != "40.11 USDT" {
		t.Errorf("fees = %s and %s", fs[0].Fee, fs[1].Fee)
	}
	if total, _ := balance(t, x, "USDT"); total != "0" || len(x.Shortfalls()) != 0 {
		t.Errorf("wallet %s, shortfalls %v", total, x.Shortfalls())
	}
}
