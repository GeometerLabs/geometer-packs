// From dedun/core/sim/optionspread_test.go, 5 Dec 2026; changes: module path renamed; removed fundingEvent from nextBarFill.

package sim_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// spreadExchange is a Deribit account trading the 60000 call (ticker bid
// 0.0495, ask 0.0505: mid 0.05, half-spread 0.0005) and the perpetual, under
// next-bar fills with 1 bp of slippage, wrapped in the option half-spread
// charge at the given stress.
func spreadExchange(t *testing.T, stress string, ticker bool) (*sim.Exchange, instrument.Spec) {
	t.Helper()
	opt := deribitOption(t, instrument.Call, "60000")
	m, err := fill.NewOptionSpread(nextBar(t, "1"), fill.OptionSpreadConfig{Stress: d(stress)})
	if err != nil {
		t.Fatal(err)
	}
	x := exchange(t, deribitRules(t, opt), "deribit", m, sim.Latency{}, map[money.Asset]decimal.Decimal{"BTC": d("10")})
	run(t, x,
		indexEvent("deribit", "btc_usd", hour(0), "65000"),
		markEvent("deribit", deribitPerpID, hour(0), "65000"))
	// The venue needs a price for the option to margin an order: the ticker,
	// or for the no-quote case its mark alone.
	if ticker {
		run(t, x, optionTicker("deribit", opt.ID, hour(0), "0.0495", "0.0505", "0.05", "65000"))
	} else {
		run(t, x, markEvent("deribit", opt.ID, hour(0), "0.05"))
	}
	return x, opt
}

// nextBarFill feeds the bars that fill a market order sent at hour(0): the
// option's bar opens at 0.05 and the perpetual's at 65000.
func nextBarFill(t *testing.T, x *sim.Exchange, opt instrument.Spec) []order.Fill {
	t.Helper()
	events := run(t, x,
		barEvent("deribit", opt.ID, hour(0), time.Hour, "0.05", "0.0505", "0.0495", "0.05", "100"),
		barEvent("deribit", deribitPerpID, hour(0), time.Hour, "65000", "65100", "64900", "65000", "100000"))
	return fills(events)
}

func TestOptionTakersPayTheObservedHalfSpread(t *testing.T) {
	cases := []struct {
		stress, buy, sell string
	}{
		// Stress 1 is the touch: buy at the ask, sell at the bid.
		{"1", "0.0505", "0.0495"},
		// Doubled: mid ± 2 × 0.0005.
		{"2", "0.051", "0.049"},
	}
	for _, c := range cases {
		x, opt := spreadExchange(t, c.stress, true)
		submit(t, x, hour(0), market("b", opt.ID, order.Buy, "1"))
		submit(t, x, hour(0), market("s", opt.ID, order.Sell, "0.5"))
		submit(t, x, hour(0), market("p", deribitPerpID, order.Buy, "100"))
		got := map[order.ClientID]string{}
		for _, f := range nextBarFill(t, x, opt) {
			got[f.ClientID] = f.Price.String()
			if f.Liquidity != order.Taker {
				t.Errorf("%s filled as %s", f.ClientID, f.Liquidity)
			}
		}
		// The perpetual is untouched: the bar's open moved up 1 bp, 65006.5.
		if got["b"] != c.buy || got["s"] != c.sell || got["p"] != "65006.5" {
			t.Errorf("stress %s: fills %v, want buy %s, sell %s, perpetual 65006.5", c.stress, got, c.buy, c.sell)
		}
	}
}

// TestOptionSpreadNeedsAQuote refuses to price an option taker without an
// observed two-sided quote; the bar's trade price is no evidence of the
// spread.
func TestOptionSpreadNeedsAQuote(t *testing.T) {
	x, opt := spreadExchange(t, "1", false)
	if ack, _ := submit(t, x, hour(0), market("b", opt.ID, order.Buy, "1")); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	var events = run(t, x, barEvent("deribit", opt.ID, hour(0), time.Hour, "0.05", "0.0505", "0.0495", "0.05", "100"))
	if len(fills(events)) != 0 {
		t.Fatalf("filled without a quote: %s", dump(events))
	}
	u := updates(events)
	if len(u) == 0 || u[len(u)-1].Status != order.Expired || sim.ReasonOf(u[len(u)-1].Reason) != sim.Reason(fill.ReasonNoMarketData) {
		t.Fatalf("updates = %s", dump(events))
	}
}

// TestOptionSpreadKeepsTheLimit never fills a limit order beyond its limit,
// even when the stressed half-spread is beyond it.
func TestOptionSpreadKeepsTheLimit(t *testing.T) {
	x, opt := spreadExchange(t, "3", true)
	// A buy limit at 0.051 is marketable against the 0.05 open; the stressed
	// price 0.05 + 3 × 0.0005 = 0.0515 is beyond it, so it fills at the limit.
	submit(t, x, hour(0), limit("b", opt.ID, order.Buy, "1", "0.051"))
	fs := nextBarFill(t, x, opt)
	if len(fs) != 1 || fs[0].Price.String() != "0.051" {
		t.Fatalf("fills = %+v", fs)
	}
}

func TestOptionSpreadConfig(t *testing.T) {
	for _, bad := range []string{"0", "-1", "11"} {
		if _, err := fill.NewOptionSpread(nextBar(t, "0"), fill.OptionSpreadConfig{Stress: d(bad)}); err == nil {
			t.Errorf("stress %s accepted", bad)
		}
	}
	if _, err := fill.NewOptionSpread(nil, fill.OptionSpreadConfig{Stress: d("1")}); err == nil {
		t.Error("no inner model accepted")
	}
	m, _ := fill.NewOptionSpread(nextBar(t, "0"), fill.OptionSpreadConfig{Stress: d("1")})
	if m.Name() != "next_bar+option_spread" {
		t.Errorf("name %q", m.Name())
	}
}
