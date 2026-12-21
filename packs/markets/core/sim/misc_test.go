// From dedun/core/sim/misc_test.go, 5 Dec 2026; changes: module path renamed; removed funding.json fixture.

package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/refdata"
	"github.com/GeometerLabs/markets/core/sim"
)

func TestAtTouchLatencyMatchesTheMarketAtArrival(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", atTouch(t, "0", "0"),
		sim.Latency{Submit: 100 * time.Millisecond, Report: 10 * time.Millisecond}, map[money.Asset]decimal.Decimal{"USDT": d("100000")})
	ms := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Millisecond) }
	run(t, x, quoteEvent("binance", perpID, ms(0), "65000", "3", "65000.1", "2"))

	ack, events := submit(t, x, ms(0), market("m", perpID, order.Buy, "1"))
	if ack.Status != order.Open || !ack.Received.Equal(ms(110)) || len(events) != 0 {
		t.Fatalf("ack %+v events %s", ack, dump(events))
	}
	// The ask moves up at 50 ms, before the order reaches the engine at 100 ms.
	if events := run(t, x, quoteEvent("binance", perpID, ms(50), "65009.9", "3", "65010", "2")); len(events) != 0 {
		t.Fatalf("events = %s", dump(events))
	}
	// The next quote, at 200 ms, is after the arrival, so the order trades
	// against the quote of 50 ms, not the quote of 0 ms and not this one.
	events = run(t, x, quoteEvent("binance", perpID, ms(200), "65100", "3", "65100.1", "2"))
	f := onlyFill(t, events)
	if f.Price.String() != "65010" || !f.Exchange.Equal(ms(100)) || !f.Received.Equal(ms(110)) {
		t.Fatalf("fill = %+v", f)
	}
}

func TestPostOnlyIsCheckedAtArrivalNotAtSubmission(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", atTouch(t, "0", "0"),
		sim.Latency{Submit: 100 * time.Millisecond}, map[money.Asset]decimal.Decimal{"USDT": d("100000")})
	ms := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Millisecond) }
	run(t, x, quoteEvent("binance", perpID, ms(0), "65000", "3", "65000.1", "2"))
	po := limit("po", perpID, order.Buy, "1", "65000")
	po.PostOnly = true
	// A bid at 65000 does not cross the ask 65000.1 when it is sent.
	if ack, _ := submit(t, x, ms(0), po); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	// By the time it arrives the ask is 64999.9: the venue refuses it, and the
	// refusal comes on the execution stream.
	events := run(t, x, quoteEvent("binance", perpID, ms(50), "64999.8", "3", "64999.9", "2"),
		quoteEvent("binance", perpID, ms(300), "64999.8", "3", "64999.9", "2"))
	u := updates(events)
	if len(u) != 1 || u[0].Status != order.Rejected || sim.ReasonOf(u[0].Reason) != sim.ReasonPostOnlyWouldCross || !u[0].Exchange.Equal(ms(100)) {
		t.Fatalf("events = %s", dump(events))
	}
	if len(x.OpenOrders()) != 0 {
		t.Error("the refused order must not rest")
	}
}

func TestCancelAll(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", atTouch(t, "0", "0"), sim.Latency{},
		map[money.Asset]decimal.Decimal{"USDT": d("100000"), "BTC": d("1")})
	run(t, x, quoteEvent("binance", perpID, sec(0), "65000", "3", "65000.1", "2"))
	submit(t, x, sec(0), limit("a", perpID, order.Buy, "1", "64000"))
	submit(t, x, sec(0), limit("b", perpID, order.Sell, "1", "66000"))
	submit(t, x, sec(0), limit("c", coinMID, order.Buy, "1", "64000"))
	events, err := x.CancelAll(sec(1), perpID)
	if err != nil {
		t.Fatal(err)
	}
	u := updates(events)
	if len(u) != 2 || u[0].ClientID != "a" || u[1].ClientID != "b" || u[0].Status != order.Canceled || u[1].Status != order.Canceled {
		t.Fatalf("events = %s", dump(events))
	}
	if open := x.OpenOrders(); len(open) != 1 || open[0].ClientID != "c" {
		t.Errorf("open = %+v", open)
	}
	if events, _ := x.CancelAll(sec(2), ""); len(updates(events)) != 1 {
		t.Errorf("cancel all instruments: %s", dump(events))
	}
}

func TestStatementsCarryTheClockAndReportLatency(t *testing.T) {
	x := exchange(t, binanceRules(t), "binance", nextBar(t, "0"), sim.Latency{Report: 25 * time.Millisecond}, usdt)
	run(t, x, bar0())
	bs, err := x.Balances()
	if err != nil || len(bs) != 1 || !bs[0].Exchange.Equal(hour(1)) || !bs[0].Received.Equal(hour(1).Add(25*time.Millisecond)) ||
		bs[0].Total.String() != "10000" || bs[0].Available.String() != "10000" {
		t.Fatalf("balances = %+v, %v", bs, err)
	}
	if !x.Now().Equal(hour(1)) {
		t.Errorf("now = %s", x.Now())
	}
}

func TestConfigValidation(t *testing.T) {
	good := sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: nextBar(t, "0"), Margin: sim.AssumedMargin("binance"), Balances: usdt}
	if _, err := sim.New(good); err != nil {
		t.Fatal(err)
	}
	mutations := map[string]func(c *sim.Config){
		"no venue":           func(c *sim.Config) { c.Venue = "" },
		"no rules":           func(c *sim.Config) { c.Rules = nil },
		"no tier":            func(c *sim.Config) { c.FeeTier = "" },
		"no model":           func(c *sim.Config) { c.Fill = nil },
		"no margin":          func(c *sim.Config) { c.Margin = nil },
		"negative latency":   func(c *sim.Config) { c.Latency.Submit = -1 },
		"negative balance":   func(c *sim.Config) { c.Balances = map[money.Asset]decimal.Decimal{"USDT": d("-1")} },
		"asset with no rule": func(c *sim.Config) { c.Balances = map[money.Asset]decimal.Decimal{"DOGE": d("1")} },
		"delivery fee":       func(c *sim.Config) { c.DeliveryFeeRate = d("0.5") },
	}
	for name, mutate := range mutations {
		c := good
		mutate(&c)
		if _, err := sim.New(c); !errors.Is(err, sim.ErrInvalidConfig) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if err := (sim.MarginParams{Initial: d("0.01"), Maintenance: d("0.02"), LiquidationFee: d("0.01")}).Validate(); !errors.Is(err, sim.ErrInvalidConfig) {
		t.Errorf("maintenance above initial: %v", err)
	}
}

func TestAssumedMarginDefaults(t *testing.T) {
	binance := sim.AssumedMargin("binance")
	p, err := binance.Params(binancePerp(t))
	if err != nil || p.LiquidationFee.String() != "0.0125" || p.Initial.String() != "0.1" || p.Maintenance.String() != "0.01" {
		t.Errorf("binance = %+v, %v", p, err)
	}
	deribit := sim.AssumedMargin("deribit")
	p, err = deribit.Params(deribitPerp(t))
	if err != nil || p.LiquidationFee.String() != "0.01" {
		t.Errorf("deribit perp = %+v, %v", p, err)
	}
	p, err = deribit.Params(deribitOption(t, instrument.Call, "60000"))
	if err != nil || p.Initial.String() != "0.15" || p.Maintenance.String() != "0.075" {
		t.Errorf("deribit option = %+v, %v", p, err)
	}
	if other := sim.AssumedMargin("elsewhere"); other.Default.Validate() != nil {
		t.Error("the generic default must be valid")
	}
}

// A small Binance-like venue in reference data: a perpetual, a quarterly
// series, one fee schedule and a funding rule.
const refVenue = `{"id": "binance", "name": "Binance", "segments": [{"id": "usdm", "name": "USDM"}],
  "sources": [{"id": "src", "url": "https://example.test/info", "retrieved": "2026-10-13"}],
  "calendar": [{"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "src", "value": {"kind": "continuous"}}],
  "assets": [{"code": "USDT", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "src"},
             {"code": "BTC", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "src"}]}`

const refInstruments = `{"instruments": {"binance:perpetual:BTC-USDT:USDT": [
  {"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "src", "value": {
    "id": "binance:perpetual:BTC-USDT:USDT", "symbol": "BTCUSDT", "venue": "binance", "segment": "usdm", "kind": "perpetual",
    "contract_type": "linear", "base": "BTC", "quote": "USDT", "settle": "USDT", "quantity_unit": "base",
    "price_ticks": {"size": "0.1"}, "quantity_step": "0.001", "min_quantity": "0.001", "min_notional": "5", "underlying": "btc_usdt"}}]},
 "series": {"binance:future:BTC-USDT:USDT": [
  {"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "src", "value": {
    "id": "binance:future:BTC-USDT:USDT", "venue": "binance", "segment": "usdm", "kind": "future", "contract_type": "linear",
    "base": "BTC", "quote": "USDT", "settle": "USDT", "quantity_unit": "base", "price_ticks": {"size": "0.1"},
    "quantity_step": "0.001", "min_quantity": "0.001", "min_notional": "5", "underlying": "btc_usdt",
    "settlement": "cash", "expiry_time": "08:00"}}]}}`

const refFees = `{"fees": [{"id": "usdm", "tier": "regular", "applies": {"segment": "usdm", "settle": ["USDT"]},
  "terms": [{"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "src", "value": {"maker": "0.0002", "taker": "0.0005", "basis": "notional"}}]}]}`

func TestRulesBackedByReferenceData(t *testing.T) {
	venue, err := refdata.DecodeVenue(map[string][]byte{
		"venue.json": []byte(refVenue), "instruments.json": []byte(refInstruments),
		"fees.json": []byte(refFees)})
	if err != nil {
		t.Fatal(err)
	}
	quarterly := sim.Listing{Series: "binance:future:BTC-USDT:USDT", Symbol: "BTCUSDT_261225", Expiry: binanceQuarterlyExpiry}
	rules, err := sim.NewVenueRules(venue, quarterly)
	if err != nil {
		t.Fatal(err)
	}
	x, err := sim.New(sim.Config{Venue: "binance", Rules: rules, FeeTier: "regular", Fill: nextBar(t, "0"),
		Margin: sim.AssumedMargin("binance"), Balances: usdt})
	if err != nil {
		t.Fatal(err)
	}
	quarterlyID := instrument.ID("binance:future:BTC-USDT:USDT:20261225T0800Z")
	run(t, x, hourBar("binance", perpID, 0, "65000"), hourBar("binance", quarterlyID, 0, "65500"))

	// The perpetual's tick, lot and the regular tier's fees come from the data.
	if ack, _ := submit(t, x, hour(1), limit("off", perpID, order.Buy, "0.01", "65000.05")); sim.ReasonOf(ack.Reason) != sim.ReasonOffTick {
		t.Errorf("ack = %+v", ack)
	}
	submit(t, x, hour(1), market("perp", perpID, order.Buy, "0.01"))
	submit(t, x, hour(1), market("dated", quarterlyID, order.Buy, "0.01"))
	events := run(t, x, hourBar("binance", perpID, 1, "65000"), hourBar("binance", quarterlyID, 1, "65500"))
	fs := fills(events)
	if len(fs) != 2 {
		t.Fatalf("fills = %s", dump(events))
	}
	// Taker 0.0005 × 650 = 0.325 and 0.0005 × 655 = 0.3275.
	if fs[0].Instrument != perpID || fs[0].Fee.String() != "0.325 USDT" || fs[1].Instrument != quarterlyID || fs[1].Fee.String() != "0.3275 USDT" {
		t.Errorf("fills = %s", dump(events))
	}
	// An instrument reference data does not list is refused by the venue.
	ack, _ := submit(t, x, hour(2), market("eth", "binance:perpetual:ETH-USDT:USDT", order.Buy, "1"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonUnknownInstrument {
		t.Errorf("ack = %+v", ack)
	}
	// A listing for a series the venue does not have is a configuration error.
	if _, err := sim.NewVenueRules(venue, sim.Listing{Series: "binance:future:ETH-USDT:USDT", Symbol: "x", Expiry: binanceQuarterlyExpiry}); !errors.Is(err, sim.ErrInvalidConfig) {
		t.Errorf("err = %v", err)
	}
}
