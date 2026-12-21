// From dedun/core/sim/fixtures_test.go, 5 Dec 2026; changes: module path renamed; removed funding rules and fundingEvent helper.

package sim_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

// t0 is midnight UTC on the day the fixtures start.
var t0 = time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)

// hour returns t0 plus n hours.
func hour(n int) time.Time { return t0.Add(time.Duration(n) * time.Hour) }

var (
	ledger8 = decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
)

func validated(t testing.TB, s instrument.Spec) instrument.Spec {
	t.Helper()
	s.ID = s.CanonicalID()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// binanceQuarterlyExpiry is the last Friday of December 2026 at 08:00 UTC.
var binanceQuarterlyExpiry = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

// deribitOptionExpiry is the Wednesday after t0 at 08:00 UTC.
var deribitOptionExpiry = time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC)

// binanceSpot is the BTC-USDT spot pair: tick 0.01, lot 0.00001 BTC, and a 5
// USDT minimum notional.
func binanceSpot(t testing.TB) instrument.Spec {
	return validated(t, instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "spot",
		Kind: instrument.Spot, ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT",
		QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: d("0.01")},
		QuantityStep: d("0.00001"), MinQuantity: d("0.00001"), MinNotional: dp("5")}})
}

// binancePerp is the USDT-margined BTC perpetual: tick 0.1, lot 0.001, and a
// 100 USDT minimum notional.
func binancePerp(t testing.TB) instrument.Spec {
	return validated(t, instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "usdm",
		Kind: instrument.Perpetual, ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT",
		QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: d("0.1")},
		QuantityStep: d("0.001"), MinQuantity: d("0.001"), MinNotional: dp("100"), Underlying: "btc_usdt"}})
}

// binanceQuarterly is the USDT-margined BTC quarterly future.
func binanceQuarterly(t testing.TB) instrument.Spec {
	return validated(t, instrument.Spec{Symbol: "BTCUSDT_261225", Expiry: binanceQuarterlyExpiry, Terms: instrument.Terms{
		Venue: "binance", Segment: "usdm", Kind: instrument.Future, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"),
		Underlying: "btc_usdt", Settlement: instrument.Cash}})
}

// binanceCoinM is the BTC-margined inverse perpetual, in contracts of 100 USD.
func binanceCoinM(t testing.TB) instrument.Spec {
	return validated(t, instrument.Spec{Symbol: "BTCUSD_PERP", Terms: instrument.Terms{Venue: "binance", Segment: "coinm",
		Kind: instrument.Perpetual, ContractType: instrument.Inverse, Base: "BTC", Quote: "USD", Settle: "BTC",
		QuantityUnit: instrument.UnitContracts, ContractSize: d("100"), ContractSizeAsset: "USD",
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("1"), MinQuantity: d("1"), Underlying: "btc_usd"}})
}

// deribitPerp is the inverse BTC perpetual, sized in USD of face value.
func deribitPerp(t testing.TB) instrument.Spec {
	return validated(t, instrument.Spec{Symbol: "BTC-PERPETUAL", Terms: instrument.Terms{Venue: "deribit",
		Kind: instrument.Perpetual, ContractType: instrument.Inverse, Base: "BTC", Quote: "USD", Settle: "BTC",
		QuantityUnit: instrument.UnitQuote, PriceTicks: instrument.TickRule{Size: d("0.5")},
		QuantityStep: d("10"), MinQuantity: d("10"), Underlying: "btc_usd"}})
}

// deribitOption is an inverse BTC call: strike 60000 USD, premium in BTC,
// expiring deribitOptionExpiry.
func deribitOption(t testing.TB, right instrument.Right, strike string) instrument.Spec {
	return validated(t, instrument.Spec{Symbol: "BTC-14OCT26", Expiry: deribitOptionExpiry, Strike: d(strike), Right: right,
		Terms: instrument.Terms{Venue: "deribit", Kind: instrument.Option, ContractType: instrument.Inverse,
			Base: "BTC", Quote: "BTC", Settle: "BTC", StrikeAsset: "USD", QuantityUnit: instrument.UnitBase,
			PriceTicks:   instrument.TickRule{Size: d("0.0001"), Steps: []instrument.TickStep{{Above: d("0.005"), Size: d("0.0005")}}},
			QuantityStep: d("0.1"), MinQuantity: d("0.1"), Underlying: "btc_usd",
			Exercise: instrument.European, Settlement: instrument.Cash}})
}

var (
	// binanceSpotFees charge 0.1% of what the fill delivers.
	binanceSpotFees   = costs.FeeTerms{Maker: d("0.001"), Taker: d("0.001"), Basis: costs.OnReceived}
	binanceFees       = costs.FeeTerms{Maker: d("0.0002"), Taker: d("0.0005"), Basis: costs.OnNotional}
	deribitFutureFees = costs.FeeTerms{Maker: d("0.00015"), Taker: d("0.00035"), Basis: costs.OnNotional}
	deribitOptionFees = costs.FeeTerms{Maker: d("0.0003"), Taker: d("0.0003"), Basis: costs.OnUnderlying, PremiumCap: dp("0.125")}
	_                 = deribitFutureFees
	_                 = deribitOptionFees
)

// Venue-level rules for the tests: one regular tier.
const tier = "regular"

// binanceRules lists the Binance perpetual and quarterly with their fees and
// the perpetual's periodic funding rule.
func binanceRules(t testing.TB) *sim.StaticRules {
	r := sim.NewStaticRules()
	for _, s := range []instrument.Spec{binancePerp(t), binanceQuarterly(t), binanceCoinM(t)} {
		must(t, r.AddInstrument(s))
		must(t, r.SetFees(tier, s.ID, binanceFees))
	}
	must(t, r.AddInstrument(binanceSpot(t)))
	must(t, r.SetFees(tier, binanceSpot(t).ID, binanceSpotFees))
	must(t, r.SetLedger("USDT", ledger8))
	must(t, r.SetLedger("BTC", ledger8))
	return r
}

// deribitRules lists the Deribit perpetual and an option with Deribit's fees
// and the perpetual's continuous funding rule.
func deribitRules(t testing.TB, options ...instrument.Spec) *sim.StaticRules {
	r := sim.NewStaticRules()
	must(t, r.AddInstrument(deribitPerp(t)))
	must(t, r.SetFees(tier, deribitPerp(t).ID, deribitFutureFees))
	for _, o := range options {
		must(t, r.AddInstrument(o))
		must(t, r.SetFees(tier, o.ID, deribitOptionFees))
	}
	must(t, r.SetLedger("BTC", ledger8))
	return r
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// exchange builds an Exchange for tests.
func exchange(t testing.TB, rules sim.Rules, venue string, model fill.Model, latency sim.Latency, balances map[money.Asset]decimal.Decimal) *sim.Exchange {
	t.Helper()
	x, err := sim.New(sim.Config{Venue: venue, Rules: rules, FeeTier: tier, Fill: model, Latency: latency,
		Margin: sim.AssumedMargin(venue), Balances: balances})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func nextBar(t testing.TB, fixedBps string) fill.Model {
	m, err := fill.NewNextBar(fill.NextBarConfig{Slippage: fill.Slippage{FixedBps: d(fixedBps)}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func atTouch(t testing.TB, fixedBps, impactBps string) fill.Model {
	m, err := fill.NewAtTouch(fill.AtTouchConfig{Slippage: fill.Slippage{FixedBps: d(fixedBps), ImpactBps: d(impactBps)}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func bookWalk(t testing.TB, fixedBps, impactBps string) fill.Model {
	m, err := fill.NewBookWalk(fill.BookWalkConfig{Slippage: fill.Slippage{FixedBps: d(fixedBps), ImpactBps: d(impactBps)}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

var usdt = map[money.Asset]decimal.Decimal{"USDT": d("10000")}

// Market event builders. A bar is stamped at its close.

func times(at time.Time) marketdata.Times { return marketdata.Times{Exchange: at, Received: at} }

func barEvent(venue string, id instrument.ID, start time.Time, interval time.Duration, o, h, l, c, vol string) marketdata.Event {
	end := start.Add(interval)
	return marketdata.Event{Kind: marketdata.KindBar, Venue: venue, Bar: &marketdata.Bar{
		Instrument: id, Start: start, Interval: interval, Open: d(o), High: d(h), Low: d(l), Close: d(c), Volume: d(vol), Times: times(end)}}
}

func markEvent(venue string, id instrument.ID, at time.Time, price string) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindMark, Venue: venue, Mark: &marketdata.MarkPrice{Instrument: id, Price: d(price), Times: times(at)}}
}

func indexEvent(venue, name string, at time.Time, price string) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindIndex, Venue: venue, Index: &marketdata.IndexPrice{Index: name, Price: d(price), Times: times(at)}}
}

func quoteEvent(venue string, id instrument.ID, at time.Time, bid, bidSize, ask, askSize string) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindQuote, Venue: venue, Quote: &marketdata.Quote{
		Instrument: id, Bid: d(bid), BidSize: d(bidSize), Ask: d(ask), AskSize: d(askSize), Times: times(at)}}
}

func tradeEvent(venue string, id instrument.ID, at time.Time, price, size string, aggressor marketdata.Aggressor) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindTrade, Venue: venue, Trade: &marketdata.Trade{
		Instrument: id, ID: at.Format(time.RFC3339Nano), Price: d(price), Size: d(size), Aggressor: aggressor, Times: times(at)}}
}

func levels(pairs ...string) []marketdata.Level {
	var out []marketdata.Level
	for i := 0; i+1 < len(pairs); i += 2 {
		out = append(out, marketdata.Level{Price: d(pairs[i]), Size: d(pairs[i+1])})
	}
	return out
}

func bookEvent(venue string, id instrument.ID, at time.Time, bids, asks []marketdata.Level) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindBook, Venue: venue, Book: &marketdata.Book{Instrument: id, Bids: bids, Asks: asks, Times: times(at)}}
}

func deltaEvent(venue string, id instrument.ID, at time.Time, bids, asks []marketdata.Level) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindBookDelta, Venue: venue, BookDelta: &marketdata.BookDelta{Instrument: id, Bids: bids, Asks: asks, Times: times(at)}}
}

func optionTicker(venue string, id instrument.ID, at time.Time, bid, ask, mark, underlying string) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindOptionTicker, Venue: venue, OptionTicker: &marketdata.OptionTicker{
		Instrument: id, Bid: d(bid), BidSize: d("100"), Ask: d(ask), AskSize: d("100"), Mark: d(mark), UnderlyingPrice: d(underlying), Times: times(at)}}
}

// Order builders.

func market(client string, id instrument.ID, side order.Side, size string) order.Request {
	return order.Request{ClientID: order.ClientID(client), Instrument: id, Side: side, Type: order.Market, Size: d(size)}
}

func limit(client string, id instrument.ID, side order.Side, size, price string) order.Request {
	return order.Request{ClientID: order.ClientID(client), Instrument: id, Side: side, Type: order.Limit, Size: d(size),
		Price: d(price), TimeInForce: order.GoodTillCancel}
}

// Event inspection.

func fills(events []order.Event) []order.Fill {
	var out []order.Fill
	for _, e := range events {
		if e.Fill != nil {
			out = append(out, *e.Fill)
		}
	}
	return out
}

func updates(events []order.Event) []order.Update {
	var out []order.Update
	for _, e := range events {
		if e.Update != nil {
			out = append(out, *e.Update)
		}
	}
	return out
}

func cashFlows(events []order.Event) []order.Event {
	var out []order.Event
	for _, e := range events {
		if e.CashFlow != nil {
			out = append(out, e)
		}
	}
	return out
}

// onlyFill asserts exactly one fill and returns it.
func onlyFill(t testing.TB, events []order.Event) order.Fill {
	t.Helper()
	f := fills(events)
	if len(f) != 1 {
		t.Fatalf("want exactly one fill, got %d in %s", len(f), dump(events))
	}
	return f[0]
}

func dump(events []order.Event) string {
	data, _ := json.Marshal(events)
	return string(data)
}

// balance returns the statement for one asset.
func balance(t testing.TB, x *sim.Exchange, asset money.Asset) (total, available string) {
	t.Helper()
	bs, err := x.Balances()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bs {
		if b.Asset == asset {
			return b.Total.String(), b.Available.String()
		}
	}
	t.Fatalf("no balance for %s", asset)
	return "", ""
}

// position returns "size@entry" for an instrument, or "flat".
func position(t testing.TB, x *sim.Exchange, id instrument.ID) string {
	t.Helper()
	ps, err := x.Positions()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ps {
		if p.Instrument == id {
			return p.Size.String() + "@" + p.EntryPrice.String()
		}
	}
	return "flat"
}

// run feeds events to the exchange and returns everything emitted.
func run(t testing.TB, x *sim.Exchange, events ...marketdata.Event) []order.Event {
	t.Helper()
	var out []order.Event
	for _, e := range events {
		got, err := x.OnMarket(e)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, got...)
	}
	return out
}

func submit(t testing.TB, x *sim.Exchange, at time.Time, req order.Request) (order.Ack, []order.Event) {
	t.Helper()
	ack, events, err := x.Submit(at, req)
	if err != nil {
		t.Fatal(err)
	}
	return ack, events
}

const deribitPerpID = "deribit:perpetual:BTC-USD:BTC"

// binanceFlat is a NextBar exchange with no slippage, so fills are at the
// bar's open.
func binanceFlat(t testing.TB) *sim.Exchange {
	return exchange(t, binanceRules(t), "binance", nextBar(t, "0"), sim.Latency{},
		map[money.Asset]decimal.Decimal{"USDT": d("10000")})
}

// deribitFlat is a NextBar Deribit exchange with no slippage and 1 BTC.
func deribitFlat(t testing.TB) *sim.Exchange {
	return exchange(t, deribitRules(t), "deribit", nextBar(t, "0"), sim.Latency{},
		map[money.Asset]decimal.Decimal{"BTC": d("1")})
}

func hourBar(venue string, id instrument.ID, start int, price string) marketdata.Event {
	return barEvent(venue, id, hour(start), time.Hour, price, price, price, price, "1000")
}
