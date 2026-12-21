// From dedun/core/costs/costs_test.go, 5 Dec 2026; changes: module path renamed; removed funding tests.

package costs

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

var ledger = decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}

func spec(t *testing.T, s instrument.Spec) instrument.Spec {
	t.Helper()
	s.ID = s.CanonicalID()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

func linearPerp(t *testing.T) instrument.Spec {
	return spec(t, instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "usdm", Kind: instrument.Perpetual,
		ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001")}})
}

func inversePerp(t *testing.T) instrument.Spec {
	return spec(t, instrument.Spec{Symbol: "BTC-PERPETUAL", Terms: instrument.Terms{Venue: "deribit", Kind: instrument.Perpetual,
		ContractType: instrument.Inverse, Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: instrument.UnitQuote,
		PriceTicks: instrument.TickRule{Size: d("0.5")}, QuantityStep: d("10"), MinQuantity: d("10")}})
}

func spot(t *testing.T) instrument.Spec {
	return spec(t, instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "spot", Kind: instrument.Spot,
		ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.00001"), MinQuantity: d("0.00001")}})
}

func option(t *testing.T, contractType instrument.ContractType) instrument.Spec {
	terms := instrument.Terms{Venue: "deribit", Kind: instrument.Option, ContractType: contractType, Base: "BTC", Quote: "BTC", Settle: "BTC",
		StrikeAsset: "USD", QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: d("0.0001")},
		QuantityStep: d("0.1"), MinQuantity: d("0.1"), Exercise: instrument.European, Settlement: instrument.Cash}
	if contractType == instrument.Linear {
		terms.Venue, terms.Segment, terms.Quote, terms.Settle, terms.StrikeAsset = "binance", "options", "USDT", "USDT", "USDT"
	}
	return spec(t, instrument.Spec{Symbol: "OPT", Terms: terms, Expiry: time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC), Strike: d("60000"), Right: instrument.Call})
}

func TestTradeFee(t *testing.T) {
	notional := FeeTerms{Maker: d("-0.0001"), Taker: d("0.0005"), Basis: OnNotional}
	received := FeeTerms{Maker: d("0.001"), Taker: d("0.001"), Basis: OnReceived}
	inverseOptionFees := FeeTerms{Maker: d("0.0003"), Taker: d("0.0003"), Basis: OnUnderlying, PremiumCap: dp("0.125")}
	linearOptionFees := FeeTerms{Maker: d("0.0003"), Taker: d("0.0003"), Basis: OnUnderlying, PremiumCap: dp("0.1")}
	tests := []struct {
		name  string
		spec  instrument.Spec
		terms FeeTerms
		fill  Fill
		want  string
	}{
		// 0.002 × 65000.1 = 130.0002 USDT notional; × 0.0005 = 0.0650001.
		{"linear taker", linearPerp(t), notional, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("0.002"), Price: d("65000.1")}, "-0.0650001 USDT"},
		{"linear maker rebate", linearPerp(t), notional, Fill{Side: order.Sell, Liquidity: order.Maker, Size: d("0.002"), Price: d("65000.1")}, "0.01300002 USDT"},
		// 1000 USD at 50000 is 0.02 BTC; × 0.0005 = 0.00001 BTC.
		{"inverse taker", inversePerp(t), notional, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("1000"), Price: d("50000")}, "-0.00001 BTC"},
		// A spot buy is charged in the asset received.
		{"spot buy", spot(t), received, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("0.01"), Price: d("65000")}, "-0.00001 BTC"},
		{"spot sell", spot(t), received, Fill{Side: order.Sell, Liquidity: order.Taker, Size: d("0.01"), Price: d("65000")}, "-0.65 USDT"},
		// 0.0003 BTC on 1 BTC of underlying, below the cap of 12.5% × 0.05 = 0.00625.
		{"inverse option uncapped", option(t, instrument.Inverse), inverseOptionFees, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("1"), Price: d("0.05"), UnderlyingPrice: d("65000")}, "-0.0003 BTC"},
		// A cheap option: the cap 12.5% × 0.0005 = 0.0000625 BTC applies.
		{"inverse option capped", option(t, instrument.Inverse), inverseOptionFees, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("1"), Price: d("0.0005"), UnderlyingPrice: d("65000")}, "-0.0000625 BTC"},
		// 0.5 × 75000 × 0.0003 = 11.25 USDT, capped at 10% of 0.5 × 100 = 5 USDT.
		{"linear option capped", option(t, instrument.Linear), linearOptionFees, Fill{Side: order.Sell, Liquidity: order.Maker, Size: d("0.5"), Price: d("100"), UnderlyingPrice: d("75000")}, "-5 USDT"},
	}
	for _, test := range tests {
		got, err := TradeFee(test.spec, test.terms, test.fill, ledger)
		if err != nil || got.String() != test.want {
			t.Errorf("%s = %s, %v, want %s", test.name, got, err, test.want)
		}
	}
	bad := []struct {
		name  string
		spec  instrument.Spec
		terms FeeTerms
		fill  Fill
	}{
		{"option on notional", option(t, instrument.Inverse), notional, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("1"), Price: d("0.01")}},
		{"perpetual on received", linearPerp(t), received, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("1"), Price: d("1")}},
		{"perpetual on underlying", linearPerp(t), inverseOptionFees, Fill{Side: order.Buy, Liquidity: order.Taker, Size: d("1"), Price: d("1")}},
		{"zero size", linearPerp(t), notional, Fill{Side: order.Buy, Liquidity: order.Taker, Price: d("1")}},
		{"no liquidity", linearPerp(t), notional, Fill{Side: order.Buy, Size: d("1"), Price: d("1")}},
		{"no side", linearPerp(t), notional, Fill{Liquidity: order.Taker, Size: d("1"), Price: d("1")}},
	}
	for _, test := range bad {
		if _, err := TradeFee(test.spec, test.terms, test.fill, ledger); err == nil {
			t.Errorf("%s: accepted", test.name)
		}
	}
}

func TestFeeTermsValidate(t *testing.T) {
	bad := map[string]FeeTerms{
		"percentage typed as a number": {Maker: d("0.02"), Taker: d("0.05"), Basis: OnNotional},
		"unknown basis":                {Maker: d("0.0002"), Taker: d("0.0005"), Basis: "volume"},
		"cap on notional":              {Maker: d("0.0002"), Taker: d("0.0005"), Basis: OnNotional, PremiumCap: dp("0.1")},
		"underlying without cap":       {Maker: d("0.0003"), Taker: d("0.0003"), Basis: OnUnderlying},
		"cap above one":                {Maker: d("0.0003"), Taker: d("0.0003"), Basis: OnUnderlying, PremiumCap: dp("1.5")},
	}
	for name, terms := range bad {
		if err := terms.Validate(); !errors.Is(err, ErrInvalidTerms) {
			t.Errorf("%s: Validate() = %v", name, err)
		}
	}
}
