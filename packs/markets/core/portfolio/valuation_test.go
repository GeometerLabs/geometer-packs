// From dedun/core/portfolio/valuation_test.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// twoVenueBook has, at Binance, 10000 USDT and 0.5 BTC in the wallet and a
// long of 1 BTC on the USDT perpetual at 60000; at Deribit, 1 BTC and a long
// of 10000 USD on the inverse perpetual at 50000.
func twoVenueBook(t *testing.T) (*Book, instrument.Spec, instrument.Spec) {
	t.Helper()
	b := newBook(t)
	perp, inverse := linearPerp(), faceValuePerp()
	deposit(t, b, "binance", "USDT", "10000")
	deposit(t, b, "binance", "BTC", "0.5")
	deposit(t, b, "deribit", "BTC", "1")
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "1", ""))
	mustFill(t, b, inverse, fill(inverse, "1", order.Buy, "50000", "10000", ""))
	return b, perp, inverse
}

func TestEquityWithConversions(t *testing.T) {
	b, perp, inverse := twoVenueBook(t)
	marks := func(id instrument.ID) (decimal.Decimal, bool) {
		switch id {
		case perp.ID:
			return d("61000"), true
		case inverse.ID:
			return d("55000"), true
		}
		return decimal.Zero, false
	}
	prices := func(asset money.Asset) (decimal.Decimal, bool) {
		switch asset {
		case "USDT":
			return d("1"), true
		case "BTC":
			return d("55000"), true
		}
		return decimal.Zero, false
	}
	// In USD at BTC = 55000 and USDT = 1:
	//   cash:  10000 USDT + (0.5 + 1) BTC * 55000     = 10000 + 82500
	//   perp:  1 * (61000 - 60000) = 1000 USDT        = 1000
	//   inverse perp: 10000 * (1/50000 - 1/55000) = 0.0181818181... -> 0.01818182
	//          BTC, * 55000                           = 1000.0001
	// = 10000 + 82500 + 1000 + 1000.0001 = 94500.0001.
	got, err := b.Equity("USD", prices, marks)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity in USD", got, "USD", "94500.0001")
	if again, _ := b.Equity("USD", prices, marks); !again.Equal(got) {
		t.Error("equity is not deterministic")
	}

	// In USDT only BTC needs a price (USDT is the reporting asset itself).
	onlyBTC := func(asset money.Asset) (decimal.Decimal, bool) { return d("55000"), asset == "BTC" }
	got, err = b.Equity("USDT", onlyBTC, marks)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity in USDT", got, "USDT", "94500.0001")

	// In BTC the inverse perpetual needs no conversion at all, but USDT does.
	onlyUSDT := func(asset money.Asset) (decimal.Decimal, bool) { return d("0.00002"), asset == "USDT" }
	got, err = b.Equity("BTC", onlyUSDT, marks)
	if err != nil {
		t.Fatal(err)
	}
	// 10000 USDT + 1000 USDT = 11000 * 0.00002 = 0.22, + 1.5 BTC + 0.01818182.
	wantAmount(t, "equity in BTC", got, "BTC", "1.73818182")
}

func TestEquityNeverConvertsSilently(t *testing.T) {
	b, perp, inverse := twoVenueBook(t)
	marks := func(id instrument.ID) (decimal.Decimal, bool) {
		return d("55000"), true
	}
	full := func(asset money.Asset) (decimal.Decimal, bool) { return d("2"), true }
	if _, err := b.Equity("USD", full, marks); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		report money.Asset
		prices Prices
		marks  Marks
		want   error
	}{
		{"no prices at all", "USD", nil, marks, ErrNoPrice},
		{"no BTC price", "USD", func(a money.Asset) (decimal.Decimal, bool) { return d("1"), a == "USDT" }, marks, ErrNoPrice},
		{"no USDT price: not 1:1", "USD", func(a money.Asset) (decimal.Decimal, bool) { return d("55000"), a == "BTC" }, marks, ErrNoPrice},
		{"zero price", "USD", func(a money.Asset) (decimal.Decimal, bool) { return decimal.Zero, true }, marks, ErrNoPrice},
		{"negative price", "USD", func(a money.Asset) (decimal.Decimal, bool) { return d("-1"), true }, marks, ErrNoPrice},
		{"reporting asset is not USDT", "BTC", func(a money.Asset) (decimal.Decimal, bool) { return d("1"), a == "BTC" }, marks, ErrNoPrice},
		{"no marks", "USD", full, nil, ErrNoMark},
		{"no mark for the inverse perp", "USD", full, func(id instrument.ID) (decimal.Decimal, bool) { return d("55000"), id == perp.ID }, ErrNoMark},
		{"no mark for the perp", "USD", full, func(id instrument.ID) (decimal.Decimal, bool) { return d("55000"), id == inverse.ID }, ErrNoMark},
	}
	for _, test := range tests {
		if got, err := b.Equity(test.report, test.prices, test.marks); !errors.Is(err, test.want) {
			t.Errorf("%s: Equity = %v, %v; want %v", test.name, got, err, test.want)
		}
	}
	// A non-positive mark is refused by Spec.PnL rather than valued as zero.
	if _, err := b.Equity("USD", full, func(instrument.ID) (decimal.Decimal, bool) { return decimal.Zero, true }); err == nil {
		t.Error("a zero mark should be an error")
	}
	if _, err := b.Equity("usd", full, marks); err == nil {
		t.Error("an invalid reporting asset should be an error")
	}
}

func TestEquityIgnoresZeroBalancesAndFlatPositions(t *testing.T) {
	b := newBook(t)
	spot := spotBTCUSDT()
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.1", ""))
	mustFill(t, b, spot, fill(spot, "2", order.Sell, "60000", "0.1", ""))
	// BTC cash is back to exactly zero: it needs no price, and the flat spot
	// holding needs no mark.
	got, err := b.Equity("USDT", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity", got, "USDT", "10000")
}

// TestEquityCountsSpotOnce: the BTC bought is in the wallet, so valuing the
// holding as well as the wallet would count its cost twice.
func TestEquityCountsSpotOnce(t *testing.T) {
	b := newBook(t)
	spot := spotBTCUSDT()
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.1", ""))
	btc65 := func(a money.Asset) (decimal.Decimal, bool) { return d("65000"), a == "BTC" }
	// 4000 USDT + 0.1 BTC * 65000 = 10500 = deposit + unrealised 500.
	got, err := b.Equity("USDT", btc65, nil) // spot needs no mark
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity", got, "USDT", "10500")
	if u, err := b.Unrealised(spot.ID, d("65000")); err != nil {
		t.Fatal(err)
	} else {
		wantAmount(t, "unrealised", u, "USDT", "500")
	}
}

func TestUnrealised(t *testing.T) {
	b, perp, inverse := twoVenueBook(t)
	// 1 * (59000 - 60000) = -1000 USDT.
	if u, err := b.Unrealised(perp.ID, d("59000")); err != nil {
		t.Fatal(err)
	} else {
		wantAmount(t, "linear unrealised", u, "USDT", "-1000")
	}
	// 10000 * (1/50000 - 1/40000) = 10000 * -0.000005 = -0.05 BTC.
	if u, err := b.Unrealised(inverse.ID, d("40000")); err != nil {
		t.Fatal(err)
	} else {
		wantAmount(t, "inverse unrealised", u, "BTC", "-0.05")
	}
	if _, err := b.Unrealised("binance:perpetual:ETH-USDT:USDT", d("1")); !errors.Is(err, ErrUnknownInstrument) {
		t.Errorf("unknown instrument: %v", err)
	}
	if _, err := b.Unrealised(perp.ID, d("0")); !errors.Is(err, instrument.ErrPriceNotPositive) {
		t.Errorf("zero mark: %v", err)
	}
}
