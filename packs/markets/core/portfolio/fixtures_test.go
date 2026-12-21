// From dedun/core/portfolio/fixtures_test.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"fmt"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// The specs mirror real listings as their venues published them on
// 2026-10-13, built like core/instrument's fixtures.

var t0 = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

func withID(s instrument.Spec) instrument.Spec { s.ID = s.CanonicalID(); return s }

// ledgerRounding is every asset at 8 places, to nearest even, like the
// venues' own ledgers. Unknown assets fail, as refdata lookups do.
func ledgerRounding(venue string, asset money.Asset) (decimal.Rounding, error) {
	switch asset {
	case "BTC", "USDT", "BNB":
		return decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}, nil
	}
	return decimal.Rounding{}, fmt.Errorf("no ledger rounding for %s on %s", asset, venue)
}

func spotBTCUSDT() instrument.Spec {
	return withID(instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{
		Venue: "binance", Segment: "spot", Kind: instrument.Spot, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.00001"), MinQuantity: d("0.00001"),
		MaxQuantity: dp("9000"), MinNotional: dp("5"),
	}})
}

// linearPerp is Binance's USDT-margined perpetual, quantity in BTC.
func linearPerp() instrument.Spec {
	return withID(instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{
		Venue: "binance", Segment: "usdm", Kind: instrument.Perpetual, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"),
		MaxQuantity: dp("1000"), MinNotional: dp("50"),
	}})
}

// contractsPerp is Binance's coin-margined perpetual counted in 100 USD contracts.
func contractsPerp() instrument.Spec {
	return withID(instrument.Spec{Symbol: "BTCUSD_PERP", Terms: instrument.Terms{
		Venue: "binance", Segment: "coinm", Kind: instrument.Perpetual, ContractType: instrument.Inverse,
		Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: instrument.UnitContracts,
		ContractSize: d("100"), ContractSizeAsset: "USD",
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("1"), MinQuantity: d("1"),
	}})
}

// faceValuePerp is Deribit's inverse perpetual, quantity in USD face value.
func faceValuePerp() instrument.Spec {
	return withID(instrument.Spec{Symbol: "BTC-PERPETUAL", Terms: instrument.Terms{
		Venue: "deribit", Kind: instrument.Perpetual, ContractType: instrument.Inverse,
		Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: instrument.UnitQuote,
		PriceTicks: instrument.TickRule{Size: d("0.5")}, QuantityStep: d("10"), MinQuantity: d("10"),
		Underlying: "btc_usd",
	}})
}

func inverseOptions() instrument.Series {
	s := instrument.Series{ExpiryTime: "08:00", Terms: instrument.Terms{
		Venue: "deribit", Kind: instrument.Option, ContractType: instrument.Inverse,
		Base: "BTC", Quote: "BTC", Settle: "BTC", StrikeAsset: "USD", QuantityUnit: instrument.UnitBase,
		PriceTicks:   instrument.TickRule{Size: d("0.0001"), Steps: []instrument.TickStep{{Above: d("0.005"), Size: d("0.0005")}}},
		QuantityStep: d("0.1"), MinQuantity: d("0.1"), Underlying: "btc_usd", Exercise: instrument.European, Settlement: instrument.Cash,
	}}
	s.ID = s.CanonicalID()
	return s
}

func linearOptions() instrument.Series {
	s := instrument.Series{ExpiryTime: "08:00", Terms: instrument.Terms{
		Venue: "binance", Segment: "options", Kind: instrument.Option, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", StrikeAsset: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("5")}, QuantityStep: d("0.01"), MinQuantity: d("0.01"),
		Exercise: instrument.European, Settlement: instrument.Cash,
	}}
	s.ID = s.CanonicalID()
	return s
}

func quarterlyFutures() instrument.Series {
	s := instrument.Series{ExpiryTime: "08:00", Terms: instrument.Terms{
		Venue: "binance", Segment: "usdm", Kind: instrument.Future, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"),
		MaxQuantity: dp("500"), MinNotional: dp("5"), Settlement: instrument.Cash,
	}}
	s.ID = s.CanonicalID()
	return s
}

var expiry = time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC)

func mustInstrument(t *testing.T, s instrument.Series, symbol string, at time.Time, strike string, right instrument.Right) instrument.Spec {
	t.Helper()
	k := decimal.Zero
	if strike != "" {
		k = d(strike)
	}
	spec, err := s.Instrument(symbol, at, k, right)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func btcCall73000(t *testing.T) instrument.Spec {
	return mustInstrument(t, inverseOptions(), "BTC-14OCT26-73000-C", expiry, "73000", instrument.Call)
}

func btcPut60000(t *testing.T) instrument.Spec {
	return mustInstrument(t, inverseOptions(), "BTC-14OCT26-60000-P", expiry, "60000", instrument.Put)
}

func decemberFuture(t *testing.T) instrument.Spec {
	return mustInstrument(t, quarterlyFutures(), "BTCUSDT_261225", time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC), "", "")
}

func amt(asset, value string) money.Amount { return money.New(money.Asset(asset), d(value)) }

func newBook(t *testing.T) *Book {
	t.Helper()
	b, err := NewBook(ledgerRounding)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// fill builds a trade fill. fee is "<value> <ASSET>" or "" for none.
func fill(spec instrument.Spec, tradeID string, side order.Side, price, size, fee string) order.Fill {
	f := order.Fill{
		ClientID: order.ClientID("c-" + tradeID), VenueOrderID: "o-" + tradeID, TradeID: tradeID,
		Instrument: spec.ID, Side: side, Price: d(price), Size: d(size),
		Liquidity: order.Taker, Exchange: t0, Received: t0.Add(time.Millisecond),
	}
	if fee != "" {
		var value, asset string
		if _, err := fmt.Sscanf(fee, "%s %s", &value, &asset); err != nil {
			panic(err)
		}
		f.Fee = amt(asset, value)
	}
	return f
}

func venueFill(spec instrument.Spec, kind order.FillKind, tradeID string, side order.Side, price, size, fee string) order.Fill {
	f := fill(spec, tradeID, side, price, size, fee)
	f.Kind = kind
	f.ClientID = ""
	return f
}

func mustFill(t *testing.T, b *Book, spec instrument.Spec, f order.Fill) {
	t.Helper()
	applied, err := b.ApplyFill(spec, f, "dec-"+f.TradeID)
	if err != nil || !applied {
		t.Fatalf("ApplyFill(%s %s %s@%s) = %v, %v", f.TradeID, f.Side, f.Size, f.Price, applied, err)
	}
}

func flow(id string, kind account.CashFlowKind, id2 instrument.ID, a money.Amount) account.CashFlow {
	return account.CashFlow{ID: id, Kind: kind, Instrument: id2, Amount: a, Exchange: t0, Received: t0.Add(time.Millisecond)}
}

func mustFlow(t *testing.T, b *Book, venue string, cf account.CashFlow) {
	t.Helper()
	applied, err := b.ApplyCashFlow(venue, cf)
	if err != nil || !applied {
		t.Fatalf("ApplyCashFlow(%s) = %v, %v", cf.ID, applied, err)
	}
}

func deposit(t *testing.T, b *Book, venue, asset, value string) {
	t.Helper()
	mustFlow(t, b, venue, flow("dep-"+venue+"-"+asset, account.Transfer, "", amt(asset, value)))
}

func wantCash(t *testing.T, b *Book, venue, asset, want string) {
	t.Helper()
	got := b.Cash(venue, money.Asset(asset))
	if got.Asset != money.Asset(asset) || !got.Value.Equal(d(want)) {
		t.Errorf("cash %s %s = %s, want %s", venue, asset, got, want)
	}
}

func wantHolding(t *testing.T, b *Book, id instrument.ID, size, avg string) {
	t.Helper()
	h, ok := b.Holding(id)
	if !ok {
		t.Fatalf("no holding for %s", id)
	}
	if !h.Size.Equal(d(size)) || !h.AvgEntry.Equal(d(avg)) {
		t.Errorf("%s: size %s avg %s, want size %s avg %s", id, h.Size, h.AvgEntry, size, avg)
	}
	if !b.Position(id).Equal(d(size)) {
		t.Errorf("%s: Position = %s, want %s", id, b.Position(id), size)
	}
}

func wantAmount(t *testing.T, what string, got money.Amount, asset, want string) {
	t.Helper()
	if got.Asset != money.Asset(asset) || !got.Value.Equal(d(want)) {
		t.Errorf("%s = %s, want %s %s", what, got, want, asset)
	}
}

// wantBooksBalance checks the ledger's own integrity and that its trial
// balance nets to zero in every asset.
func wantBooksBalance(t *testing.T, b *Book) {
	t.Helper()
	if err := b.Journal().Verify(); err != nil {
		t.Errorf("journal: %v", err)
	}
	for _, line := range b.Journal().TrialBalance() {
		if !line.Net().IsZero() {
			t.Errorf("trial balance in %s is off by %s", line.Asset, line.Net())
		}
	}
}
