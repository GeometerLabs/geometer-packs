// From dedun/core/sim/fees_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

func TestDeribitInversePerpetualFeesAreInBTC(t *testing.T) {
	x := deribitFlat(t)
	bar := func(start int, o, h, l, c string) {
		run(t, x, barEvent("deribit", deribitPerpID, hour(start), time.Hour, o, h, l, c, "1000"))
	}
	bar(0, "50000", "50000", "50000", "50000")

	// Taker: 10 000 USD of face value at 50000 is 0.2 BTC; × 0.00035 = 0.00007.
	submit(t, x, hour(1), market("taker", deribitPerpID, order.Buy, "10000"))
	// Maker: a resting buy of 10 000 USD at 49900. At that price the notional
	// is 10000 ÷ 49900 = 0.2004008016... BTC; × 0.00015 = 0.0000300601... which
	// rounds to the 8-place BTC ledger: 0.00003006.
	submit(t, x, hour(1), limit("maker", deribitPerpID, order.Buy, "10000", "49900"))
	events := run(t, x, barEvent("deribit", deribitPerpID, hour(1), time.Hour, "50000", "50100", "49800", "50050", "1000"))
	fs := fills(events)
	if len(fs) != 2 {
		t.Fatalf("fills = %s", dump(events))
	}
	byClient := map[order.ClientID]order.Fill{fs[0].ClientID: fs[0], fs[1].ClientID: fs[1]}
	if f := byClient["taker"]; f.Price.String() != "50000" || f.Liquidity != order.Taker || f.Fee.String() != "0.00007 BTC" {
		t.Errorf("taker fill = %+v", f)
	}
	if f := byClient["maker"]; f.Price.String() != "49900" || f.Liquidity != order.Maker || f.Fee.String() != "0.00003006 BTC" {
		t.Errorf("maker fill = %+v", f)
	}
	// 1 − 0.00007 − 0.00003006 = 0.99989994.
	if total, _ := balance(t, x, "BTC"); total != "0.99989994" {
		t.Errorf("wallet = %s", total)
	}
}

func TestMakerRebateIsANegativeFee(t *testing.T) {
	r := binanceRules(t)
	must(t, r.SetFees(tier, binancePerp(t).ID, costs.FeeTerms{Maker: d("-0.0001"), Taker: d("0.0005"), Basis: costs.OnNotional}))
	x := exchange(t, r, "binance", nextBar(t, "0"), sim.Latency{}, map[money.Asset]decimal.Decimal{"USDT": d("10000")})
	run(t, x, hourBar("binance", perpID, 0, "65000"))
	submit(t, x, hour(1), limit("maker", perpID, order.Buy, "0.01", "64000"))
	events := run(t, x, barEvent("binance", perpID, hour(1), time.Hour, "65000", "65100", "63900", "64500", "10"))
	f := onlyFill(t, events)
	// A 1 bp rebate on 640 USDT is 0.064, reported as a negative fee, and the
	// wallet gains it.
	if f.Fee.String() != "-0.064 USDT" || f.Liquidity != order.Maker {
		t.Fatalf("fill = %+v", f)
	}
	if total, _ := balance(t, x, "USDT"); total != "10000.064" {
		t.Errorf("wallet = %s", total)
	}
}

func TestInverseAccountingIsExact(t *testing.T) {
	x := deribitFlat(t)
	run(t, x, barEvent("deribit", deribitPerpID, hour(0), time.Hour, "50000", "50000", "50000", "50000", "1000"))
	submit(t, x, hour(1), market("a", deribitPerpID, order.Buy, "10000"))
	run(t, x, barEvent("deribit", deribitPerpID, hour(1), time.Hour, "50000", "50000", "50000", "50000", "1000"))
	submit(t, x, hour(2), market("b", deribitPerpID, order.Buy, "10000"))
	run(t, x, barEvent("deribit", deribitPerpID, hour(2), time.Hour, "40000", "40000", "40000", "40000", "1000"))

	// Two lots, 10 000 USD at 50000 and at 40000. The harmonic average entry is
	// 20000 ÷ (0.2 + 0.25) = 44444.4444..., shown to 8 places.
	if got := position(t, x, deribitPerpID); got != "20000@44444.44444444" {
		t.Fatalf("position = %s", got)
	}
	// Closing all 20 000 USD at 50000 realises the sum of the lots' P&L,
	// 0 + 10000 × (1/40000 − 1/50000) = 0.05 BTC, exactly, because the cost
	// basis is kept exact and only the result is rounded.
	before, _ := balance(t, x, "BTC")
	submit(t, x, hour(3), market("close", deribitPerpID, order.Sell, "20000"))
	events := run(t, x, barEvent("deribit", deribitPerpID, hour(3), time.Hour, "50000", "50000", "50000", "50000", "1000"))
	f := onlyFill(t, events)
	// Fee 0.00035 × (20000 ÷ 50000 = 0.4) = 0.00014.
	if f.Fee.String() != "0.00014 BTC" {
		t.Errorf("fee = %s", f.Fee)
	}
	after, _ := balance(t, x, "BTC")
	b, a := d(before), d(after)
	if got := a.Sub(b).String(); got != "0.04986" { // +0.05 P&L − 0.00014 fee
		t.Errorf("wallet change = %s", got)
	}
	if position(t, x, deribitPerpID) != "flat" {
		t.Errorf("position = %s", position(t, x, deribitPerpID))
	}
}

// optionExchange builds an AtTouch Deribit exchange with two options: a
// 60000 call and a deep out-of-the-money 90000 call.
func optionExchange(t testing.TB, deliveryFee string) (x *sim.Exchange, near, far instrument.Spec) {
	near = deribitOption(t, instrument.Call, "60000")
	far = deribitOption(t, instrument.Call, "90000")
	x, err := sim.New(sim.Config{Venue: "deribit", Rules: deribitRules(t, near, far), FeeTier: tier, Fill: atTouch(t, "0", "0"),
		Margin: sim.AssumedMargin("deribit"), Balances: map[money.Asset]decimal.Decimal{"BTC": d("1")}, DeliveryFeeRate: d(deliveryFee)})
	if err != nil {
		t.Fatal(err)
	}
	return x, near, far
}

func TestDeribitInverseOptionFeesAndPremiumCap(t *testing.T) {
	x, near, far := optionExchange(t, "0")
	run(t, x,
		indexEvent("deribit", "btc_usd", sec(0), "65000"),
		quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"),
		quoteEvent("deribit", far.ID, sec(0), "0.0003", "100", "0.0004", "100"))

	// Buy one 60000 call at the ask 0.0505 BTC. The fee is 0.03% of the
	// underlying (1 BTC) = 0.0003 BTC, below the cap of 12.5% of the premium
	// (0.0063125). The premium leaves the wallet at the trade: 1 − 0.0505 −
	// 0.0003 = 0.9492.
	_, events := submit(t, x, sec(0), market("c1", near.ID, order.Buy, "1"))
	f := onlyFill(t, events)
	if f.Price.String() != "0.0505" || f.Fee.String() != "0.0003 BTC" || f.Liquidity != order.Taker {
		t.Fatalf("fill = %+v", f)
	}
	if total, _ := balance(t, x, "BTC"); total != "0.9492" {
		t.Errorf("wallet = %s", total)
	}
	if got := position(t, x, near.ID); got != "1@0.0505" {
		t.Errorf("position = %s", got)
	}

	// A cheap option: the premium is 0.0004 BTC, so the cap 12.5% × 0.0004 =
	// 0.00005 BTC binds below the 0.0003 formula fee.
	_, events = submit(t, x, sec(0), market("c2", far.ID, order.Buy, "1"))
	f = onlyFill(t, events)
	if f.Price.String() != "0.0004" || f.Fee.String() != "0.00005 BTC" {
		t.Fatalf("capped fill = %+v", f)
	}
	// 0.9492 − 0.0004 − 0.00005 = 0.94875.
	if total, _ := balance(t, x, "BTC"); total != "0.94875" {
		t.Errorf("wallet = %s", total)
	}

	// Sell the first call back at the bid 0.0495: premium 0.0495 comes in, the
	// fee is 0.0003 again, the position closes. 0.94875 + 0.0495 − 0.0003.
	_, events = submit(t, x, sec(0), market("c3", near.ID, order.Sell, "1"))
	f = onlyFill(t, events)
	if f.Price.String() != "0.0495" || f.Fee.String() != "0.0003 BTC" {
		t.Fatalf("sell fill = %+v", f)
	}
	if total, _ := balance(t, x, "BTC"); total != "0.99795" {
		t.Errorf("wallet = %s", total)
	}
	if got := position(t, x, near.ID); got != "flat" {
		t.Errorf("position = %s", got)
	}
}

func TestOptionOrdersNeedAnUnderlyingPrice(t *testing.T) {
	x, near, _ := optionExchange(t, "0")
	run(t, x, quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"))
	ack, _ := submit(t, x, sec(0), market("c1", near.ID, order.Buy, "1"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonNoUnderlyingPrice {
		t.Fatalf("ack = %+v", ack)
	}
}
