// From dedun/core/sim/expiry_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

// expiryAt returns a time on the Deribit option's expiry day.
func expiryDay(h, m, s int) time.Time {
	return time.Date(2026, 10, 14, h, m, s, 0, time.UTC)
}

// longCall buys one 60000 call at the ask 0.0505 BTC (fee 0.0003, wallet
// 0.9492) on the opening day.
func longCall(t testing.TB, deliveryFee string) (*sim.Exchange, instrument.Spec) {
	x, near, _ := optionExchange(t, deliveryFee)
	run(t, x,
		indexEvent("deribit", "btc_usd", sec(0), "65000"),
		quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"))
	_, events := submit(t, x, sec(0), market("long", near.ID, order.Buy, "1"))
	onlyFill(t, events)
	return x, near
}

func TestInverseOptionIsExercisedInTheMoney(t *testing.T) {
	x, near := longCall(t, "0")
	// Index prints before expiry; the last one at or before 08:00 is the
	// delivery price. The 70000 print after expiry must be ignored.
	run(t, x,
		indexEvent("deribit", "btc_usd", expiryDay(7, 30, 0), "65500"),
		indexEvent("deribit", "btc_usd", expiryDay(7, 59, 30), "66000"))
	events := run(t, x, indexEvent("deribit", "btc_usd", expiryDay(8, 5, 0), "70000"))
	f := onlyFill(t, events)
	// An exercise fill closes the position at the underlying's settlement
	// price, on the side that reduces it, stamped at the expiry.
	if f.Kind != order.ExerciseFill || f.ClientID != "" || f.Side != order.Sell || f.Price.String() != "66000" ||
		f.Size.String() != "1" || f.Fee.String() != "0 BTC" || !f.Exchange.Equal(deribitOptionExpiry) {
		t.Fatalf("fill = %+v", f)
	}
	if len(cashFlows(events)) != 0 {
		t.Errorf("delivery must be reported as the fill alone: %s", dump(events))
	}
	// Payoff of an inverse call: (66000 − 60000) ÷ 66000 = 0.0909090909... BTC,
	// rounded once to 0.09090909. Wallet 0.9492 + 0.09090909 = 1.04010909.
	if total, _ := balance(t, x, "BTC"); total != "1.04010909" {
		t.Errorf("wallet = %s", total)
	}
	if position(t, x, near.ID) != "flat" {
		t.Errorf("position = %s", position(t, x, near.ID))
	}
	// Trading stops at expiry.
	ack, _ := submit(t, x, expiryDay(8, 5, 0), market("late", near.ID, order.Buy, "1"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInstrumentExpired {
		t.Errorf("ack = %+v", ack)
	}
}

func TestInverseOptionExpiresWorthlessAndStillClosesWithAFill(t *testing.T) {
	x, near := longCall(t, "0.0001")
	run(t, x, indexEvent("deribit", "btc_usd", expiryDay(7, 59, 0), "58000"))
	events := run(t, x, indexEvent("deribit", "btc_usd", expiryDay(9, 0, 0), "58500"))
	f := onlyFill(t, events)
	if f.Kind != order.ExerciseFill || f.Price.String() != "58000" || f.Side != order.Sell {
		t.Fatalf("fill = %+v", f)
	}
	// Out of the money: no payoff and, although a delivery fee rate is set,
	// no delivery fee.
	if len(cashFlows(events)) != 0 {
		t.Errorf("events = %s", dump(events))
	}
	if total, _ := balance(t, x, "BTC"); total != "0.9492" {
		t.Errorf("wallet = %s", total)
	}
	if position(t, x, near.ID) != "flat" {
		t.Error("position should be closed")
	}
}

func TestShortOptionPaysThePayoffAndDeliveryFeeIsConfigurable(t *testing.T) {
	x, near, _ := optionExchange(t, "0.0001")
	run(t, x,
		indexEvent("deribit", "btc_usd", sec(0), "65000"),
		quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"))
	// Sell one call at the bid 0.0495: premium in, fee 0.0003 out: 1.0492.
	_, events := submit(t, x, sec(0), market("short", near.ID, order.Sell, "1"))
	onlyFill(t, events)
	if total, _ := balance(t, x, "BTC"); total != "1.0492" {
		t.Fatalf("wallet = %s", total)
	}
	run(t, x, indexEvent("deribit", "btc_usd", expiryDay(7, 59, 59), "66000"))
	events = run(t, x, indexEvent("deribit", "btc_usd", expiryDay(8, 30, 0), "66000"))
	f := onlyFill(t, events)
	// The short buys back at settlement: side buy, price 66000.
	if f.Kind != order.ExerciseFill || f.Side != order.Buy || f.Price.String() != "66000" {
		t.Fatalf("fill = %+v", f)
	}
	// It pays 0.09090909 BTC, and the delivery fee is 0.01% of the 1 BTC
	// underlying notional, as a Fee cash flow.
	cf := cashFlows(events)
	if len(cf) != 1 || cf[0].CashFlow.Kind != account.Fee || cf[0].CashFlow.Amount.String() != "-0.0001 BTC" ||
		cf[0].CashFlow.ID != "delivery-fee:"+string(near.ID) || !cf[0].CashFlow.Exchange.Equal(deribitOptionExpiry) {
		t.Fatalf("cash flows = %s", dump(events))
	}
	// 1.0492 − 0.09090909 − 0.0001 = 0.95819091.
	if total, _ := balance(t, x, "BTC"); total != "0.95819091" {
		t.Errorf("wallet = %s", total)
	}
}

func TestDeliveryPriceInputOverridesTheIndex(t *testing.T) {
	x, near := longCall(t, "0")
	must(t, x.SetDeliveryPrice(near.ID, d("67000")))
	run(t, x, indexEvent("deribit", "btc_usd", expiryDay(7, 59, 0), "66000"))
	events := run(t, x, indexEvent("deribit", "btc_usd", expiryDay(8, 1, 0), "66100"))
	f := onlyFill(t, events)
	if f.Price.String() != "67000" {
		t.Fatalf("fill = %+v", f)
	}
	// (67000 − 60000) ÷ 67000 = 0.10447761194... → 0.10447761.
	if total, _ := balance(t, x, "BTC"); total != "1.05367761" {
		t.Errorf("wallet = %s", total)
	}
}

func TestExpiryNeedsADeliveryPrice(t *testing.T) {
	// This exchange only ever sees the option ticker, whose underlying price
	// is enough to trade and to charge fees, but is not a delivery price.
	x, near, _ := optionExchange(t, "0")
	run(t, x,
		optionTicker("deribit", near.ID, sec(0), "0.0495", "0.0505", "0.05", "65000"),
		quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"))
	if ack, _ := submit(t, x, sec(0), market("long", near.ID, order.Buy, "1")); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	_, err := x.OnMarket(optionTicker("deribit", near.ID, expiryDay(8, 5, 0), "0", "0.0001", "0.00005", "58000"))
	if !errors.Is(err, sim.ErrNoDeliveryPrice) {
		t.Fatalf("err = %v", err)
	}
	// The exchange is now halted: its state cannot be trusted.
	if _, err := x.OnMarket(indexEvent("deribit", "btc_usd", expiryDay(8, 6, 0), "58000")); !errors.Is(err, sim.ErrHalted) {
		t.Errorf("after the failure: %v", err)
	}
}

func TestWorkingOrdersExpireWithTheInstrument(t *testing.T) {
	x, near, _ := optionExchange(t, "0")
	run(t, x, indexEvent("deribit", "btc_usd", sec(0), "65000"),
		quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"))
	submit(t, x, sec(0), limit("rest", near.ID, order.Buy, "1", "0.0400"))
	events := run(t, x, indexEvent("deribit", "btc_usd", expiryDay(8, 1, 0), "60000"))
	u := updates(events)
	if len(u) != 1 || u[0].Status != order.Expired || sim.ReasonOf(u[0].Reason) != sim.ReasonInstrumentExpired || !u[0].Exchange.Equal(deribitOptionExpiry) {
		t.Fatalf("events = %s", dump(events))
	}
}

func TestBinanceQuarterlySettlesAtTheIndex(t *testing.T) {
	x := binanceNextBar(t, sim.Latency{}, "10000")
	quarterly := binanceQuarterly(t).ID
	dec := func(day, h, m, s int) time.Time { return time.Date(2026, 12, day, h, m, s, 0, time.UTC) }
	bar := func(day, h int) {
		start := dec(day, h, 0, 0)
		run(t, x, barEvent("binance", quarterly, start, time.Hour, "70000", "70000", "70000", "70000", "100"))
	}
	bar(1, 0)
	submit(t, x, dec(1, 1, 0, 0), market("long", quarterly, order.Buy, "0.5"))
	bar(1, 1)
	// Entry 70000 with no slippage; taker fee 0.0005 × 35000 = 17.5.
	if got := position(t, x, quarterly); got != "0.5@70000" {
		t.Fatalf("position = %s", got)
	}
	run(t, x,
		indexEvent("binance", "btc_usdt", dec(25, 7, 0, 0), "71000"),
		indexEvent("binance", "btc_usdt", dec(25, 7, 59, 59), "72000.5"))
	events := run(t, x, indexEvent("binance", "btc_usdt", dec(25, 8, 1, 0), "80000"))
	f := onlyFill(t, events)
	if f.Kind != order.SettlementFill || f.Side != order.Sell || f.Price.String() != "72000.5" || f.Size.String() != "0.5" ||
		f.Fee.String() != "0 USDT" || !f.Exchange.Equal(binanceQuarterlyExpiry) {
		t.Fatalf("fill = %+v", f)
	}
	// P&L 0.5 × (72000.5 − 70000) = 1000.25; wallet 10000 − 17.5 + 1000.25.
	if total, _ := balance(t, x, "USDT"); total != "10982.75" {
		t.Errorf("wallet = %s", total)
	}
	if position(t, x, quarterly) != "flat" {
		t.Error("position should be settled")
	}
}
