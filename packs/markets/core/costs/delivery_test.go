// From dedun/core/costs/delivery_test.go, 5 Dec 2026; changes: module path renamed.

package costs

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
)

var expiry = time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)

// inverseFuture is a BTC-margined future sized in USD of face value.
func inverseFuture(t *testing.T) instrument.Spec {
	return spec(t, instrument.Spec{Symbol: "BTC-25DEC26", Expiry: expiry, Terms: instrument.Terms{Venue: "deribit", Kind: instrument.Future,
		ContractType: instrument.Inverse, Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: instrument.UnitQuote,
		PriceTicks: instrument.TickRule{Size: d("0.5")}, QuantityStep: d("10"), MinQuantity: d("10"), Settlement: instrument.Cash}})
}

// linearFuture is a USDT-margined quarterly future.
func linearFuture(t *testing.T) instrument.Spec {
	return spec(t, instrument.Spec{Symbol: "BTCUSDT_261225", Expiry: expiry, Terms: instrument.Terms{Venue: "binance", Segment: "usdm", Kind: instrument.Future,
		ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"), Settlement: instrument.Cash}})
}

// optionOf is the 60000 call or put of the helper option, with the strike
// changed.
func optionOf(t *testing.T, contractType instrument.ContractType, right instrument.Right, strike string) instrument.Spec {
	s := option(t, contractType)
	s.Right, s.Strike = right, d(strike)
	return spec(t, s)
}

// TestDeliveryFee checks every case against numbers worked by hand.
func TestDeliveryFee(t *testing.T) {
	futureFee := DeliveryTerms{Rate: d("0.0001"), Basis: DeliveryOnNotional}
	optionFee := DeliveryTerms{Rate: d("0.00015"), Basis: DeliveryOnUnderlying, ValueCap: dp("0.125")}
	tests := []struct {
		name  string
		spec  instrument.Spec
		terms DeliveryTerms
		size  string
		price string
		want  string
	}{
		// 100,000 USD of an inverse future at 64,000 is 1.5625 BTC; × 0.0001.
		{"inverse future long", inverseFuture(t), futureFee, "100000", "64000", "-0.00015625 BTC"},
		// A short pays the same: the fee is on the position, not its side.
		{"inverse future short", inverseFuture(t), futureFee, "-100000", "64000", "-0.00015625 BTC"},
		// 2 BTC of a linear future at 60,000 is 120,000 USDT; × 0.0001 = 12.
		{"linear future", linearFuture(t), futureFee, "2", "60000", "-12 USDT"},

		// An inverse call struck at 60,000 settling at 65,000, 2 options of 1 BTC:
		// the underlying notional is 2 BTC, × 0.00015 = 0.0003 BTC. The position
		// is worth 2 × 5000 ÷ 65000 = 0.153846... BTC, so the cap of 12.5%,
		// 0.0192307... BTC, is not reached.
		{"inverse call in the money", optionOf(t, instrument.Inverse, instrument.Call, "60000"), optionFee, "2", "65000", "-0.0003 BTC"},
		// Settling at 60,010 the position is worth 2 × 10 ÷ 60010 = 0.00033327...
		// BTC; 12.5% of it is 0.0000416597... BTC, below the 0.0003 rate fee, so
		// the cap binds: 0.00004166 BTC at 8 places.
		{"inverse call, cap binds", optionOf(t, instrument.Inverse, instrument.Call, "60000"), optionFee, "2", "60010", "-0.00004166 BTC"},
		// A put settling at 55,000: worth 1 × 5000 ÷ 55000 = 0.0909... BTC; the fee
		// is 1 × 0.00015 = 0.00015 BTC and the cap 0.01136... BTC is far above.
		{"inverse put in the money", optionOf(t, instrument.Inverse, instrument.Put, "60000"), optionFee, "1", "55000", "-0.00015 BTC"},
		// Out of the money (a call settling below its strike): nothing delivered.
		{"inverse call out of the money", optionOf(t, instrument.Inverse, instrument.Call, "60000"), optionFee, "2", "59000", "0 BTC"},
		// At the strike the intrinsic value is zero: out of the money.
		{"inverse call at the strike", optionOf(t, instrument.Inverse, instrument.Call, "60000"), optionFee, "2", "60000", "0 BTC"},
		// A short pays too.
		{"inverse call short", optionOf(t, instrument.Inverse, instrument.Call, "60000"), optionFee, "-2", "65000", "-0.0003 BTC"},
		// A linear call, 3 options struck at 60,000 settling at 62,000: underlying
		// notional 3 × 62,000 = 186,000 USDT, × 0.00015 = 27.9; worth 3 × 2000 =
		// 6000, so a cap of 10% (600) does not bind but a cap of 0.1% (6) does.
		{"linear call uncapped by 10%", optionOf(t, instrument.Linear, instrument.Call, "60000"), DeliveryTerms{Rate: d("0.00015"), Basis: DeliveryOnUnderlying, ValueCap: dp("0.1")}, "3", "62000", "-27.9 USDT"},
		{"linear call capped at 0.1%", optionOf(t, instrument.Linear, instrument.Call, "60000"), DeliveryTerms{Rate: d("0.00015"), Basis: DeliveryOnUnderlying, ValueCap: dp("0.001")}, "3", "62000", "-6 USDT"},
		// No cap: the rate fee alone.
		{"linear call without a cap", optionOf(t, instrument.Linear, instrument.Call, "60000"), DeliveryTerms{Rate: d("0.00015"), Basis: DeliveryOnUnderlying}, "3", "62000", "-27.9 USDT"},
		// A zero rate is a free delivery.
		{"free delivery", linearFuture(t), DeliveryTerms{Rate: d("0"), Basis: DeliveryOnNotional}, "2", "60000", "0 USDT"},
	}
	for _, test := range tests {
		got, err := DeliveryFee(test.spec, test.terms, d(test.size), d(test.price), ledger)
		if err != nil || got.String() != test.want {
			t.Errorf("%s = %s, %v, want %s", test.name, got, err, test.want)
		}
	}
}

func TestDeliveryFeeRefusals(t *testing.T) {
	futureFee := DeliveryTerms{Rate: d("0.0001"), Basis: DeliveryOnNotional}
	optionFee := DeliveryTerms{Rate: d("0.00015"), Basis: DeliveryOnUnderlying, ValueCap: dp("0.125")}
	call := option(t, instrument.Inverse)
	tests := []struct {
		name  string
		spec  instrument.Spec
		terms DeliveryTerms
		size  string
		price string
	}{
		{"option on the notional basis", call, futureFee, "1", "65000"},
		{"future on the underlying basis", inverseFuture(t), optionFee, "1000", "65000"},
		{"a perpetual", inversePerp(t), futureFee, "1000", "65000"},
		{"spot", spot(t), futureFee, "1", "65000"},
		{"a zero position", inverseFuture(t), futureFee, "0", "65000"},
		{"a zero delivery price", inverseFuture(t), futureFee, "1000", "0"},
		{"an invalid rate", inverseFuture(t), DeliveryTerms{Rate: d("0.05"), Basis: DeliveryOnNotional}, "1000", "65000"},
	}
	for _, test := range tests {
		if _, err := DeliveryFee(test.spec, test.terms, d(test.size), d(test.price), ledger); err == nil {
			t.Errorf("%s: accepted", test.name)
		}
	}
}

func TestDeliveryTermsValidate(t *testing.T) {
	bad := map[string]DeliveryTerms{
		"a percentage typed as a number": {Rate: d("0.5"), Basis: DeliveryOnNotional},
		"a negative rate":                {Rate: d("-0.0001"), Basis: DeliveryOnNotional},
		"unknown basis":                  {Rate: d("0.0001"), Basis: "volume"},
		"cap on the notional basis":      {Rate: d("0.0001"), Basis: DeliveryOnNotional, ValueCap: dp("0.1")},
		"cap above one":                  {Rate: d("0.0001"), Basis: DeliveryOnUnderlying, ValueCap: dp("1.5")},
		"zero cap":                       {Rate: d("0.0001"), Basis: DeliveryOnUnderlying, ValueCap: dp("0")},
	}
	for name, terms := range bad {
		if err := terms.Validate(); !errors.Is(err, ErrInvalidTerms) {
			t.Errorf("%s: Validate() = %v", name, err)
		}
	}
	for name, terms := range map[string]DeliveryTerms{
		"futures":                  {Rate: d("0.0001"), Basis: DeliveryOnNotional},
		"options without a cap":    {Rate: d("0.00015"), Basis: DeliveryOnUnderlying},
		"options with a cap":       {Rate: d("0.00015"), Basis: DeliveryOnUnderlying, ValueCap: dp("0.125")},
		"a free delivery":          {Rate: d("0"), Basis: DeliveryOnNotional},
		"a cap of the whole value": {Rate: d("0.00015"), Basis: DeliveryOnUnderlying, ValueCap: dp("1")},
	} {
		if err := terms.Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
