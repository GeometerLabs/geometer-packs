// From dedun/core/risk/helpers_test.go, 5 Dec 2026; changes: module path renamed; removed DailyVolatility from AccountState fixture.

package risk_test

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

func ip(n int) *int { return &n }

var now = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)

// ---- Instruments -----------------------------------------------------------------

func withID(s instrument.Spec) instrument.Spec { s.ID = s.CanonicalID(); return s }

// perp is a USDT-margined BTC perpetual quantified in BTC: tick 0.1, step 0.001.
func perp() instrument.Spec {
	return withID(instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{
		Venue: "binance", Segment: "usdm", Kind: instrument.Perpetual, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"),
		MaxQuantity: dp("1000"), MinNotional: dp("5"),
	}})
}

// ethPerp is a second linear perpetual, for gross and net exposure across
// instruments.
func ethPerp() instrument.Spec {
	return withID(instrument.Spec{Symbol: "ETHUSDT", Terms: instrument.Terms{
		Venue: "binance", Segment: "usdm", Kind: instrument.Perpetual, ContractType: instrument.Linear,
		Base: "ETH", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.01"), MinQuantity: d("0.01"),
		MaxQuantity: dp("5000"), MinNotional: dp("5"),
	}})
}

// inversePerp is a coin-margined perpetual whose amount is USD face value.
func inversePerp() instrument.Spec {
	return withID(instrument.Spec{Symbol: "BTC-PERPETUAL", Terms: instrument.Terms{
		Venue: "deribit", Kind: instrument.Perpetual, ContractType: instrument.Inverse,
		Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: instrument.UnitQuote,
		PriceTicks: instrument.TickRule{Size: d("0.5")}, QuantityStep: d("10"), MinQuantity: d("10"),
		Underlying: "btc_usd",
	}})
}

// option is a linear (USDT-settled) BTC call, 72500 strike.
func option(strike string, right instrument.Right) instrument.Spec {
	s := instrument.Series{ExpiryTime: "08:00", Terms: instrument.Terms{
		Venue: "binance", Segment: "options", Kind: instrument.Option, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", StrikeAsset: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("5")}, QuantityStep: d("0.01"), MinQuantity: d("0.01"),
		Exercise: instrument.European, Settlement: instrument.Cash,
	}}
	s.ID = s.CanonicalID()
	spec, err := s.Instrument("BTC-261014-"+strike, time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC), d(strike), right)
	if err != nil {
		panic(err)
	}
	return spec
}

// ---- Limits and state ---------------------------------------------------------------

// limits are the plan's defaults with the limits the plan leaves to the
// deployment filled in.
func limits() risk.Limits {
	l := risk.DefaultLimits()
	l.Order.MaxNotional = dp("50000")
	l.Order.MaxOpenOrders = ip(5)
	l.Order.Rate = &risk.RateLimit{MaxOrders: 5, Window: risk.Duration(time.Second)}
	l.Instrument.MaxPositionShare = dp("1")
	l.Strategy.MaxGrossExposure = dp("2")
	l.Strategy.OptionMaxLoss = dp("0.05")
	l.Account.MaxGrossLeverage = dp("3")
	l.Account.MaxNetLeverage = dp("2")
	l.Venue.MaxCapitalShare = dp("0.5")
	return l
}

const version = "limits-test-1"

func gate(t testing.TB, l risk.Limits) risk.Gate {
	t.Helper()
	g, err := risk.NewGate(version, "USD", l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// state is a healthy desk: flat, armed, fresh data, nothing near a limit.
func state() risk.State {
	return risk.State{
		Now: now, Spec: perp(), Mark: d("70000"), Index: d("70000"), Volume24h: d("1000"),
		Reporting: "USD", QuoteRate: d("1"),
		Strategy: risk.StrategyState{
			Name: "funding", Allocation: d("100000"), Equity: d("100000"), HighWater: d("100000"),
		},
		Account: risk.AccountState{
			Equity: d("500000"), DayStartEquity: d("500000"), MarginRate: d("0.1"),
		},
		Venue: risk.VenueState{Equity: d("500000"), FundEquity: d("2000000")},
		Health: risk.Health{
			LastMarketData: now.Add(-time.Second), Connection: risk.ConnConnected,
			Reconciliation: risk.ReconClean, Regime: risk.RegimeNormal,
		},
		Kill: risk.Armed,
	}
}

// buy is a limit buy of size at price on the test perpetual.
func buy(size, price string) order.Request { return limitOrder(order.Buy, size, price) }

func sell(size, price string) order.Request { return limitOrder(order.Sell, size, price) }

func limitOrder(side order.Side, size, price string) order.Request {
	return order.Request{
		ClientID: "c1", Instrument: perp().ID, Side: side, Type: order.Limit,
		Size: d(size), Price: d(price), TimeInForce: order.GoodTillCancel,
	}
}

func marketOrder(side order.Side, size string) order.Request {
	return order.Request{
		ClientID: "c1", Instrument: perp().ID, Side: side, Type: order.Market,
		Size: d(size), TimeInForce: order.ImmediateOrCancel,
	}
}

// long returns s holding position qty in the test perpetual, strategy and account.
func long(s risk.State, qty string) risk.State {
	s.Strategy.Position = d(qty)
	s.Account.Position = d(qty)
	return s
}

// ---- Result helpers -----------------------------------------------------------------

func codes(rs []risk.Refusal) []risk.Code {
	out := make([]risk.Code, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Code)
	}
	return out
}

// wantRefused checks that Check refuses with code and that CheckAll agrees
// with Check about the first refusal.
func wantRefused(t *testing.T, g risk.Gate, req order.Request, s risk.State, code risk.Code) *risk.Refusal {
	t.Helper()
	a, r := g.Check(req, s)
	if r == nil {
		t.Fatalf("approved, want %s", code)
	}
	if a.Valid() {
		t.Fatalf("a refusal came with a valid Approved")
	}
	if r.Code != code {
		t.Fatalf("refused with %s (%s), want %s", r.Code, r.Message, code)
	}
	all := g.CheckAll(req, s)
	if len(all) == 0 || all[0].Code != r.Code {
		t.Fatalf("CheckAll = %v, want it to start with %s", codes(all), r.Code)
	}
	return r
}

func wantApproved(t *testing.T, g risk.Gate, req order.Request, s risk.State) risk.Approved {
	t.Helper()
	a, r := g.Check(req, s)
	if r != nil {
		t.Fatalf("refused with %s: %s", r.Code, r.Message)
	}
	if !a.Valid() {
		t.Fatal("approved but the Approved is not valid")
	}
	if all := g.CheckAll(req, s); len(all) != 0 {
		t.Fatalf("Check approved but CheckAll = %v", codes(all))
	}
	return a
}

// golden compares v, as indented JSON, with testdata/name.golden.json.
func golden(t *testing.T, name string, v any) {
	t.Helper()
	got, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	path := filepath.Join("testdata", name+".golden.json")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the tests with -update to create it)", err)
	}
	if string(got) != string(want) {
		t.Fatalf("%s differs from the golden file; run with -update if the change is intended.\ngot:\n%s\nwant:\n%s", name, got, want)
	}
}
