// From dedun/core/sim/delivery_test.go, 5 Dec 2026; changes: module path renamed; removed funding.json from DecodeVenue call.

package sim_test

import (
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/refdata"
	"github.com/GeometerLabs/markets/core/sim"
)

// deribitOptionDelivery is Deribit's option delivery schedule as the data
// holds it: 0.015% of the underlying, capped at 12.5% of the settled value.
var deribitOptionDelivery = costs.DeliveryTerms{Rate: d("0.00015"), Basis: costs.DeliveryOnUnderlying, ValueCap: dp("0.125")}

// deliveryOptionExchange is optionExchange with the delivery terms in the
// rules rather than the config.
func deliveryOptionExchange(t testing.TB, configRate string) (*sim.Exchange, instrument.Spec) {
	t.Helper()
	near := deribitOption(t, instrument.Call, "60000")
	rules := deribitRules(t, near)
	must(t, rules.SetDeliveryFees(tier, near.ID, deribitOptionDelivery))
	x, err := sim.New(sim.Config{Venue: "deribit", Rules: rules, FeeTier: tier, Fill: atTouch(t, "0", "0"),
		Margin: sim.AssumedMargin("deribit"), Balances: map[money.Asset]decimal.Decimal{"BTC": d("1")}, DeliveryFeeRate: d(configRate)})
	if err != nil {
		t.Fatal(err)
	}
	return x, near
}

// openOption trades one option at the touch (long: buy the ask 0.0505 and pay
// the 0.0003 fee, wallet 0.9492; short: sell the bid 0.0495, wallet 1.0492).
func openOption(t testing.TB, x *sim.Exchange, near instrument.Spec, side order.Side) {
	t.Helper()
	run(t, x,
		indexEvent("deribit", "btc_usd", sec(0), "65000"),
		quoteEvent("deribit", near.ID, sec(0), "0.0495", "100", "0.0505", "100"))
	_, events := submit(t, x, sec(0), market("open", near.ID, side, "1"))
	onlyFill(t, events)
}

// settleAt sends the index prints that make price the delivery price and
// returns the events of the expiry.
func settleAt(t testing.TB, x *sim.Exchange, price string) []order.Event {
	t.Helper()
	run(t, x, indexEvent("deribit", "btc_usd", expiryDay(7, 59, 59), price))
	return run(t, x, indexEvent("deribit", "btc_usd", expiryDay(8, 30, 0), price))
}

func onlyFee(t testing.TB, events []order.Event, id instrument.ID) order.Event {
	t.Helper()
	cf := cashFlows(events)
	if len(cf) != 1 || cf[0].CashFlow.Kind != account.Fee || cf[0].CashFlow.ID != "delivery-fee:"+string(id) || !cf[0].CashFlow.Exchange.Equal(deribitOptionExpiry) {
		t.Fatalf("cash flows = %s", dump(events))
	}
	return cf[0]
}

// TestOptionDeliveryFeeComesFromTheRules works the settlement of a Deribit call
// out by hand under the rules' terms: rate 0.015% of the underlying notional,
// cap 12.5% of the value settled.
func TestOptionDeliveryFeeComesFromTheRules(t *testing.T) {
	t.Run("long, cap not reached", func(t *testing.T) {
		x, near := deliveryOptionExchange(t, "0")
		openOption(t, x, near, order.Buy)
		events := settleAt(t, x, "66000")
		// 1 BTC of underlying × 0.00015 = 0.00015 BTC, far below 12.5% of the
		// 0.0909... BTC the call settles for.
		if cf := onlyFee(t, events, near.ID); cf.CashFlow.Amount.String() != "-0.00015 BTC" {
			t.Errorf("fee = %s", cf.CashFlow.Amount)
		}
		// 0.9492 + payoff (66000 − 60000) ÷ 66000 = 0.09090909 − 0.00015.
		if total, _ := balance(t, x, "BTC"); total != "1.03995909" {
			t.Errorf("wallet = %s", total)
		}
	})
	t.Run("long, cap binds", func(t *testing.T) {
		x, near := deliveryOptionExchange(t, "0")
		openOption(t, x, near, order.Buy)
		events := settleAt(t, x, "60010")
		// The call settles for 10 ÷ 60010 = 0.00016663889... BTC (0.00016664 to
		// the ledger). 12.5% of the exact value is 0.0000208298... BTC, below
		// the 0.00015 rate fee: the fee is 0.00002083 BTC.
		if cf := onlyFee(t, events, near.ID); cf.CashFlow.Amount.String() != "-0.00002083 BTC" {
			t.Errorf("fee = %s", cf.CashFlow.Amount)
		}
		// 0.9492 + 0.00016664 − 0.00002083.
		if total, _ := balance(t, x, "BTC"); total != "0.94934581" {
			t.Errorf("wallet = %s", total)
		}
	})
	t.Run("short pays the same fee", func(t *testing.T) {
		x, near := deliveryOptionExchange(t, "0")
		openOption(t, x, near, order.Sell)
		events := settleAt(t, x, "66000")
		if cf := onlyFee(t, events, near.ID); cf.CashFlow.Amount.String() != "-0.00015 BTC" {
			t.Errorf("fee = %s", cf.CashFlow.Amount)
		}
		// 1.0492 − 0.09090909 − 0.00015.
		if total, _ := balance(t, x, "BTC"); total != "0.95814091" {
			t.Errorf("wallet = %s", total)
		}
	})
	t.Run("out of the money, nothing delivered", func(t *testing.T) {
		x, near := deliveryOptionExchange(t, "0")
		openOption(t, x, near, order.Buy)
		events := settleAt(t, x, "59000")
		if len(cashFlows(events)) != 0 {
			t.Errorf("events = %s", dump(events))
		}
		if total, _ := balance(t, x, "BTC"); total != "0.9492" {
			t.Errorf("wallet = %s", total)
		}
	})
	t.Run("the config rate is only for instruments the rules do not price", func(t *testing.T) {
		// A config rate of 0.5% would be a fee of 0.005 BTC; the rules' terms
		// win, so the fee is what they say.
		x, near := deliveryOptionExchange(t, "0.005")
		openOption(t, x, near, order.Sell)
		events := settleAt(t, x, "66000")
		if cf := onlyFee(t, events, near.ID); cf.CashFlow.Amount.String() != "-0.00015 BTC" {
			t.Errorf("fee = %s", cf.CashFlow.Amount)
		}
	})
}

// TestFutureDeliveryFeeComesFromTheRules: a long of 0.5 BTC of the quarterly,
// entered at 70000 and delivered at 72000.5, pays rate × 36000.25 USDT.
func TestFutureDeliveryFeeComesFromTheRules(t *testing.T) {
	rules := binanceRules(t)
	quarterly := binanceQuarterly(t).ID
	must(t, rules.SetDeliveryFees(tier, quarterly, costs.DeliveryTerms{Rate: d("0.0001"), Basis: costs.DeliveryOnNotional}))
	x := exchange(t, rules, "binance", nextBar(t, "0"), sim.Latency{}, map[money.Asset]decimal.Decimal{"USDT": d("10000")})
	dec := func(day, h, m, s int) time.Time { return time.Date(2026, 12, day, h, m, s, 0, time.UTC) }
	run(t, x, barEvent("binance", quarterly, dec(1, 0, 0, 0), time.Hour, "70000", "70000", "70000", "70000", "100"))
	submit(t, x, dec(1, 1, 0, 0), market("long", quarterly, order.Buy, "0.5"))
	run(t, x, barEvent("binance", quarterly, dec(1, 1, 0, 0), time.Hour, "70000", "70000", "70000", "70000", "100"))
	run(t, x, indexEvent("binance", "btc_usdt", dec(25, 7, 59, 59), "72000.5"))
	events := run(t, x, indexEvent("binance", "btc_usdt", dec(25, 8, 1, 0), "80000"))

	cf := cashFlows(events)
	if len(cf) != 1 || cf[0].CashFlow.Kind != account.Fee || cf[0].CashFlow.Amount.String() != "-3.600025 USDT" ||
		cf[0].CashFlow.ID != "delivery-fee:"+string(quarterly) || !cf[0].CashFlow.Exchange.Equal(binanceQuarterlyExpiry) {
		t.Fatalf("cash flows = %s", dump(events))
	}
	// 10000 − 17.5 (taker entry) + 1000.25 (P&L) − 3.600025.
	if total, _ := balance(t, x, "USDT"); total != "10979.149975" {
		t.Errorf("wallet = %s", total)
	}
}

const deliveryFees = `{"fees": [{"id": "usdm", "tier": "regular", "applies": {"segment": "usdm", "settle": ["USDT"]},
  "terms": [{"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "src", "value": {"maker": "0.0002", "taker": "0.0005", "basis": "notional"}}]}],
 "delivery_fees": [{"id": "usdm-delivery", "tier": "regular", "applies": {"segment": "usdm", "kinds": ["future"]},
  "terms": [{"from": "2026-01-01T00:00:00Z", "to": "2026-12-01T00:00:00Z", "basis": "assumed", "source": "src", "value": {"rate": "0.0001", "basis": "notional"}},
            {"from": "2026-12-01T00:00:00Z", "to": "2026-12-20T00:00:00Z", "basis": "published", "source": "src", "value": {"rate": "0.0003", "basis": "notional"}}]}]}`

// TestDeliveryTermsFollowTheirEffectiveDates reads the terms in force at the
// expiry, from reference data. The rate was 0.01% until December and 0.03%
// until the 20th; the future expires on the 25th, when the data holds no
// terms: the fee then falls back to the config, which is zero.
func TestDeliveryTermsFollowTheirEffectiveDates(t *testing.T) {
	build := func(fees string, configRate string) (*sim.Exchange, instrument.ID) {
		venue, err := refdata.DecodeVenue(map[string][]byte{
			"venue.json": []byte(refVenue), "instruments.json": []byte(refInstruments),
			"fees.json": []byte(fees)})
		if err != nil {
			t.Fatal(err)
		}
		listing := sim.Listing{Series: "binance:future:BTC-USDT:USDT", Symbol: "BTCUSDT_261225", Expiry: binanceQuarterlyExpiry}
		rules, err := sim.NewVenueRules(venue, listing)
		if err != nil {
			t.Fatal(err)
		}
		x, err := sim.New(sim.Config{Venue: "binance", Rules: rules, FeeTier: "regular", Fill: nextBar(t, "0"),
			Margin: sim.AssumedMargin("binance"), Balances: usdt, DeliveryFeeRate: d(configRate)})
		if err != nil {
			t.Fatal(err)
		}
		return x, instrument.ID("binance:future:BTC-USDT:USDT:20261225T0800Z")
	}
	deliver := func(x *sim.Exchange, id instrument.ID) []order.Event {
		dec := func(day, h, m, s int) time.Time { return time.Date(2026, 12, day, h, m, s, 0, time.UTC) }
		run(t, x, barEvent("binance", id, dec(1, 0, 0, 0), time.Hour, "70000", "70000", "70000", "70000", "100"))
		submit(t, x, dec(1, 1, 0, 0), market("long", id, order.Buy, "0.5"))
		run(t, x, barEvent("binance", id, dec(1, 1, 0, 0), time.Hour, "70000", "70000", "70000", "70000", "100"))
		run(t, x, indexEvent("binance", "btc_usdt", dec(25, 7, 59, 59), "72000.5"))
		return run(t, x, indexEvent("binance", "btc_usdt", dec(25, 8, 1, 0), "80000"))
	}

	// The terms in force at the expiry: extend the second window to cover it.
	x, id := build(replaceOnce(t, deliveryFees, `"to": "2026-12-20T00:00:00Z"`, `"to": "2027-01-01T00:00:00Z"`), "0")
	cf := cashFlows(deliver(x, id))
	// 0.5 × 72000.5 = 36000.25 USDT × 0.0003 = 10.800075.
	if len(cf) != 1 || cf[0].CashFlow.Amount.String() != "-10.800075 USDT" {
		t.Fatalf("fee under the December terms = %v", cf)
	}

	// No terms in force at the expiry: the config's assumption applies, here
	// 0.05% of the notional, 18.000125 → 18.00012500 (8 places).
	x, id = build(deliveryFees, "0.0005")
	cf = cashFlows(deliver(x, id))
	if len(cf) != 1 || cf[0].CashFlow.Amount.String() != "-18.000125 USDT" {
		t.Fatalf("fallback fee = %v", cf)
	}
	// And with the config at its default of zero there is no fee at all.
	x, id = build(deliveryFees, "0")
	if cf := cashFlows(deliver(x, id)); len(cf) != 0 {
		t.Fatalf("fee with no terms and no assumption = %v", cf)
	}
}

func replaceOnce(t testing.TB, s, old, replacement string) string {
	t.Helper()
	if n := strings.Count(s, old); n != 1 {
		t.Fatalf("%q occurs %d times, want 1", old, n)
	}
	return strings.Replace(s, old, replacement, 1)
}
