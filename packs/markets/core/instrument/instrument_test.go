// From dedun/core/instrument/instrument_test.go, 5 Dec 2026; changes: module path renamed; added Indian exchange segment validation test.

package instrument

import (
	"encoding/json"
	"errors"
	"math/big"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
)

// The fixtures mirror real listings as their venues published them on
// 2026-10-13, so the model is tested against the shapes it must carry.

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

var ledger = decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}

func withID(s Spec) Spec { s.ID = s.CanonicalID(); return s }

// spotBTCUSDT: quantity in BTC, tick 0.01, minimum order value 5 USDT.
func spotBTCUSDT() Spec {
	return withID(Spec{Symbol: "BTCUSDT", Terms: Terms{
		Venue: "binance", Segment: "spot", Kind: Spot, ContractType: Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: UnitBase,
		PriceTicks: TickRule{Size: d("0.01")}, QuantityStep: d("0.00001"), MinQuantity: d("0.00001"),
		MaxQuantity: dp("9000"), MinNotional: dp("5"),
	}})
}

// linearPerp: USDT-margined perpetual, quantity in BTC.
func linearPerp() Spec {
	return withID(Spec{Symbol: "BTCUSDT", Terms: Terms{
		Venue: "binance", Segment: "usdm", Kind: Perpetual, ContractType: Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: UnitBase,
		PriceTicks: TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"),
		MaxQuantity: dp("1000"), MinNotional: dp("50"),
	}})
}

// contractsPerp: coin-margined perpetual counted in 100 USD contracts.
func contractsPerp() Spec {
	return withID(Spec{Symbol: "BTCUSD_PERP", Terms: Terms{
		Venue: "binance", Segment: "coinm", Kind: Perpetual, ContractType: Inverse,
		Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: UnitContracts,
		ContractSize: d("100"), ContractSizeAsset: "USD",
		PriceTicks: TickRule{Size: d("0.1")}, QuantityStep: d("1"), MinQuantity: d("1"),
	}})
}

// faceValuePerp: inverse perpetual whose amount is USD face value in 10 USD steps.
func faceValuePerp() Spec {
	return withID(Spec{Symbol: "BTC-PERPETUAL", Terms: Terms{
		Venue: "deribit", Kind: Perpetual, ContractType: Inverse,
		Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: UnitQuote,
		PriceTicks: TickRule{Size: d("0.5")}, QuantityStep: d("10"), MinQuantity: d("10"),
		Underlying: "btc_usd",
	}})
}

// inverseOptions: premium in BTC per 1 BTC, strike in USD, tick widening above 0.005.
func inverseOptions() Series {
	s := Series{ExpiryTime: "08:00", Terms: Terms{
		Venue: "deribit", Kind: Option, ContractType: Inverse,
		Base: "BTC", Quote: "BTC", Settle: "BTC", StrikeAsset: "USD", QuantityUnit: UnitBase,
		PriceTicks:   TickRule{Size: d("0.0001"), Steps: []TickStep{{Above: d("0.005"), Size: d("0.0005")}}},
		QuantityStep: d("0.1"), MinQuantity: d("0.1"), Underlying: "btc_usd", Exercise: European, Settlement: Cash,
	}}
	s.ID = s.CanonicalID()
	return s
}

// linearOptions: premium and settlement in USDT.
func linearOptions() Series {
	s := Series{ExpiryTime: "08:00", Terms: Terms{
		Venue: "binance", Segment: "options", Kind: Option, ContractType: Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", StrikeAsset: "USDT", QuantityUnit: UnitBase,
		PriceTicks: TickRule{Size: d("5")}, QuantityStep: d("0.01"), MinQuantity: d("0.01"), Exercise: European, Settlement: Cash,
	}}
	s.ID = s.CanonicalID()
	return s
}

// quarterlyFutures: USDT-margined quarterly futures.
func quarterlyFutures() Series {
	s := Series{ExpiryTime: "08:00", Terms: Terms{
		Venue: "binance", Segment: "usdm", Kind: Future, ContractType: Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: UnitBase,
		PriceTicks: TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"),
		MaxQuantity: dp("500"), MinNotional: dp("5"), Settlement: Cash,
	}}
	s.ID = s.CanonicalID()
	return s
}

var expiry = time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC)

func mustInstrument(t *testing.T, s Series, symbol string, at time.Time, strike string, right Right) Spec {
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

func TestCanonicalIDs(t *testing.T) {
	tests := []struct {
		spec Spec
		want ID
	}{
		{spotBTCUSDT(), "binance:spot:BTC-USDT"},
		{linearPerp(), "binance:perpetual:BTC-USDT:USDT"},
		{contractsPerp(), "binance:perpetual:BTC-USD:BTC"},
		{faceValuePerp(), "deribit:perpetual:BTC-USD:BTC"},
		{mustInstrument(t, quarterlyFutures(), "BTCUSDT_261225", time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC), "", ""), "binance:future:BTC-USDT:USDT:20261225T0800Z"},
		{mustInstrument(t, inverseOptions(), "BTC-14OCT26-73000-C", expiry, "73000", Call), "deribit:option:BTC-USD:BTC:20261014T0800Z:73000:C"},
		{mustInstrument(t, inverseOptions(), "BTC-14OCT26-60000-P", expiry, "60000", Put), "deribit:option:BTC-USD:BTC:20261014T0800Z:60000:P"},
		{mustInstrument(t, linearOptions(), "BTC-261014-72500-C", expiry, "72500", Call), "binance:option:BTC-USDT:USDT:20261014T0800Z:72500:C"},
	}
	for _, test := range tests {
		if test.spec.ID != test.want {
			t.Errorf("ID = %s, want %s", test.spec.ID, test.want)
		}
		if err := test.spec.Validate(); err != nil {
			t.Errorf("Validate(%s) = %v", test.spec.ID, err)
		}
	}
	if inverseOptions().ID != "deribit:option:BTC-USD:BTC" || quarterlyFutures().ID != "binance:future:BTC-USDT:USDT" {
		t.Errorf("series IDs = %s, %s", inverseOptions().ID, quarterlyFutures().ID)
	}
}

func TestSeriesInstrumentRejectsWrongListings(t *testing.T) {
	options := inverseOptions()
	if _, err := options.Instrument("X", expiry.Add(time.Hour), d("73000"), Call); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("expiry off the series time: %v", err)
	}
	if _, err := options.Instrument("X", expiry, decimal.Zero, Call); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("option without strike: %v", err)
	}
	if _, err := options.Instrument("X", expiry, d("73000"), "straddle"); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("option with unknown right: %v", err)
	}
	if _, err := quarterlyFutures().Instrument("X", expiry, d("1"), ""); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("future with strike: %v", err)
	}
	if _, err := options.Instrument(" ", expiry, d("73000"), Call); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("blank symbol: %v", err)
	}
	perpetuals := Series{ID: "binance:perpetual:BTC-USDT:USDT", Terms: linearPerp().Terms, ExpiryTime: "08:00"}
	if err := perpetuals.Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("perpetual series: %v", err)
	}
	badTime := options
	badTime.ExpiryTime = "8:00am"
	if err := badTime.Validate(); !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("bad expiry time: %v", err)
	}
}

func TestValidateRejectsInconsistentTerms(t *testing.T) {
	option := mustInstrument(t, inverseOptions(), "BTC-14OCT26-73000-C", expiry, "73000", Call)
	tests := []struct {
		name   string
		base   Spec
		mutate func(*Spec)
	}{
		{"ID out of date", linearPerp(), func(s *Spec) { s.Quote = "USDC"; s.Settle = "USDC" }},
		{"inverse spot", spotBTCUSDT(), func(s *Spec) { s.ContractType = Inverse }},
		{"spot settling in base", spotBTCUSDT(), func(s *Spec) { s.Settle = "BTC" }},
		{"linear perp settling in base", linearPerp(), func(s *Spec) { s.Settle = "BTC" }},
		{"inverse perp settling in quote", faceValuePerp(), func(s *Spec) { s.Settle = "USD" }},
		{"same base and quote", linearPerp(), func(s *Spec) { s.Quote = "BTC"; s.Settle = "BTC" }},
		{"lower-case asset", linearPerp(), func(s *Spec) { s.Base = "btc" }},
		{"upper-case venue", linearPerp(), func(s *Spec) { s.Venue = "Binance" }},
		{"segment with trailing dash", linearPerp(), func(s *Spec) { s.Segment = "usdm-" }},
		{"unknown kind", linearPerp(), func(s *Spec) { s.Kind = "swap" }},
		{"unknown contract type", linearPerp(), func(s *Spec) { s.ContractType = "quanto" }},
		{"linear quantity in quote", linearPerp(), func(s *Spec) { s.QuantityUnit = UnitQuote }},
		{"inverse quantity in base", faceValuePerp(), func(s *Spec) { s.QuantityUnit = UnitBase }},
		{"contracts without size", contractsPerp(), func(s *Spec) { s.ContractSize = decimal.Zero }},
		{"contract size in wrong asset", contractsPerp(), func(s *Spec) { s.ContractSizeAsset = "BTC" }},
		{"size without contracts", faceValuePerp(), func(s *Spec) { s.ContractSize = d("10"); s.ContractSizeAsset = "USD" }},
		{"zero tick", linearPerp(), func(s *Spec) { s.PriceTicks.Size = decimal.Zero }},
		{"zero lot step", linearPerp(), func(s *Spec) { s.QuantityStep = decimal.Zero }},
		{"minimum off step", linearPerp(), func(s *Spec) { s.MinQuantity = d("0.0015") }},
		{"maximum below minimum", linearPerp(), func(s *Spec) { s.MaxQuantity = dp("0.0001") }},
		{"zero minimum notional", linearPerp(), func(s *Spec) { s.MinNotional = dp("0") }},
		{"perpetual with expiry", linearPerp(), func(s *Spec) { s.Expiry = expiry }},
		{"perpetual with settlement", linearPerp(), func(s *Spec) { s.Settlement = Cash }},
		{"perpetual with strike", linearPerp(), func(s *Spec) { s.Strike = d("1") }},
		{"spot with underlying", spotBTCUSDT(), func(s *Spec) { s.Underlying = "btc_usd" }},
		{"option expiry with seconds", option, func(s *Spec) { s.Expiry = expiry.Add(time.Second) }},
		{"option expiry not UTC", option, func(s *Spec) { s.Expiry = expiry.In(time.FixedZone("x", 3600)) }},
		{"option without exercise style", option, func(s *Spec) { s.Exercise = "" }},
		{"inverse option premium in USD", option, func(s *Spec) { s.Quote = "USD" }},
		{"option without strike asset", option, func(s *Spec) { s.StrikeAsset = "" }},
		{"strike asset on a perpetual", linearPerp(), func(s *Spec) { s.StrikeAsset = "USDT" }},
		{"empty symbol", linearPerp(), func(s *Spec) { s.Symbol = "" }},
	}
	for _, test := range tests {
		spec := test.base
		test.mutate(&spec)
		if test.name != "ID out of date" {
			spec.ID = spec.CanonicalID()
		}
		if err := spec.Validate(); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidSpec", test.name, err)
		}
	}
}

func TestTickRule(t *testing.T) {
	rule := inverseOptions().PriceTicks
	valid := []string{"0.0001", "0.0049", "0.005", "0.0055", "0.1"}
	invalidPrices := []string{"0.00015", "0.0051", "0.0052", "0.00525"}
	for _, p := range valid {
		if !rule.IsValid(d(p)) {
			t.Errorf("%s should be valid", p)
		}
	}
	for _, p := range invalidPrices {
		if rule.IsValid(d(p)) {
			t.Errorf("%s should be invalid", p)
		}
	}
	// The venue documents the wider tick as applying to prices strictly above
	// the boundary; the boundary itself keeps the finer tick.
	if got := rule.SizeAt(d("0.005")); got.String() != "0.0001" {
		t.Errorf("SizeAt(boundary) = %s, want the finer tick", got)
	}
	if got := rule.SizeAt(d("0.00501")); got.String() != "0.0005" {
		t.Errorf("SizeAt(above the boundary) = %s, want the wider tick", got)
	}
	rounds := []struct {
		price string
		mode  decimal.RoundingMode
		want  string
	}{
		{"0.00512", decimal.ToNegativeInf, "0.005"},
		{"0.00512", decimal.ToPositiveInf, "0.0055"},
		{"0.00497", decimal.ToPositiveInf, "0.005"},
		{"0.00526", decimal.ToNearestEven, "0.0055"},
		{"0.00524", decimal.ToNearestEven, "0.005"},
		{"0.00013", decimal.ToNearestEven, "0.0001"},
	}
	for _, test := range rounds {
		if got, err := rule.Round(d(test.price), test.mode); err != nil || got.String() != test.want {
			t.Errorf("Round(%s, %s) = %s, %v, want %s", test.price, test.mode, got, err, test.want)
		}
	}
	bad := []TickRule{
		{Size: decimal.Zero},
		{Size: d("0.0001"), Steps: []TickStep{{Above: d("0.005"), Size: d("0.00025")}}},  // not a multiple of the base tick
		{Size: d("0.0001"), Steps: []TickStep{{Above: d("0.00525"), Size: d("0.0005")}}}, // boundary off the wider grid
		{Size: d("0.0001"), Steps: []TickStep{{Above: d("0.005"), Size: d("0.0001")}}},   // does not widen
		{Size: d("0.0001"), Steps: []TickStep{{Above: d("0.01"), Size: d("0.001")}, {Above: d("0.005"), Size: d("0.01")}}},
	}
	for i, rule := range bad {
		if err := rule.Validate(); !errors.Is(err, ErrInvalidSpec) {
			t.Errorf("bad rule %d: Validate() = %v", i, err)
		}
	}
}

// TestTickRoundingAlwaysLandsOnTheGrid checks the guarantee Validate exists
// for: rounding with any mode yields a valid price within one tick.
func TestTickRoundingAlwaysLandsOnTheGrid(t *testing.T) {
	rule := TickRule{Size: d("0.0001"), Steps: []TickStep{{Above: d("0.005"), Size: d("0.0005")}, {Above: d("0.1"), Size: d("0.005")}}}
	if err := rule.Validate(); err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(3, 4))
	for range 20000 {
		price := decimal.New(rng.Int64N(300000)+1, 6) // 0.000001 to 0.3
		floor, err1 := rule.Round(price, decimal.ToNegativeInf)
		ceiling, err2 := rule.Round(price, decimal.ToPositiveInf)
		if err1 != nil || err2 != nil {
			t.Fatal(err1, err2)
		}
		for _, mode := range []decimal.RoundingMode{decimal.ToNearestEven, decimal.ToNearestAway, decimal.ToZero, decimal.AwayFromZero, decimal.ToNegativeInf, decimal.ToPositiveInf} {
			got, err := rule.Round(price, mode)
			if err != nil || (got.IsPositive() && !rule.IsValid(got)) {
				t.Fatalf("Round(%s, %s) = %s, %v is off the grid", price, mode, got, err)
			}
			if got.LessThan(floor) || got.GreaterThan(ceiling) {
				t.Fatalf("Round(%s, %s) = %s is outside [%s, %s]", price, mode, got, floor, ceiling)
			}
		}
		if floor.GreaterThan(price) || ceiling.LessThan(price) || ceiling.Sub(floor).GreaterThan(rule.SizeAt(price)) {
			t.Fatalf("bracket [%s, %s] around %s is wrong", floor, ceiling, price)
		}
	}
}

func TestContractArithmetic(t *testing.T) {
	call := mustInstrument(t, inverseOptions(), "BTC-14OCT26-60000-C", expiry, "60000", Call)
	put := mustInstrument(t, inverseOptions(), "BTC-14OCT26-60000-P", expiry, "60000", Put)
	linearCall := mustInstrument(t, linearOptions(), "BTC-261014-60000-C", expiry, "60000", Call)
	type calc func() (money.Amount, error)
	tests := []struct {
		name string
		got  calc
		want string
	}{
		// Linear: 0.5 × (61000.5 − 60000) = 500.25 USDT, exact.
		{"linear long", func() (money.Amount, error) { return linearPerp().PnL(d("0.5"), d("60000"), d("61000.5"), ledger) }, "500.25 USDT"},
		{"linear short", func() (money.Amount, error) { return linearPerp().PnL(d("-0.5"), d("60000"), d("61000.5"), ledger) }, "-500.25 USDT"},
		{"linear notional", func() (money.Amount, error) { return linearPerp().Notional(d("0.5"), d("61000.5"), ledger) }, "30500.25 USDT"},
		// Inverse: 1000 USD × (1/50000 − 1/55000) = 1000 × 5000 / 2.75e9 = 0.0018181818… BTC.
		{"face value long", func() (money.Amount, error) { return faceValuePerp().PnL(d("1000"), d("50000"), d("55000"), ledger) }, "0.00181818 BTC"},
		{"face value short", func() (money.Amount, error) { return faceValuePerp().PnL(d("-1000"), d("50000"), d("55000"), ledger) }, "-0.00181818 BTC"},
		{"face value loss", func() (money.Amount, error) { return faceValuePerp().PnL(d("1000"), d("55000"), d("50000"), ledger) }, "-0.00181818 BTC"},
		{"face value notional", func() (money.Amount, error) { return faceValuePerp().Notional(d("1000"), d("50000"), ledger) }, "0.02 BTC"},
		// Ten 100 USD contracts are the same 1000 USD of face value.
		{"contracts long", func() (money.Amount, error) { return contractsPerp().PnL(d("10"), d("50000"), d("55000"), ledger) }, "0.00181818 BTC"},
		{"contracts notional", func() (money.Amount, error) { return contractsPerp().Notional(d("10"), d("50000"), ledger) }, "0.02 BTC"},
		// Inverse call: max(S − K, 0) / S per 1 BTC.
		{"inverse call ITM", func() (money.Amount, error) { return call.Payoff(d("1"), d("75000"), ledger) }, "0.2 BTC"},
		{"inverse call repeating", func() (money.Amount, error) { return call.Payoff(d("1"), d("70000"), ledger) }, "0.14285714 BTC"},
		{"inverse call half", func() (money.Amount, error) { return call.Payoff(d("0.5"), d("75000"), ledger) }, "0.1 BTC"},
		{"inverse call short", func() (money.Amount, error) { return call.Payoff(d("-1"), d("75000"), ledger) }, "-0.2 BTC"},
		{"inverse call OTM", func() (money.Amount, error) { return call.Payoff(d("1"), d("50000"), ledger) }, "0 BTC"},
		{"inverse put ITM", func() (money.Amount, error) { return put.Payoff(d("1"), d("50000"), ledger) }, "0.2 BTC"},
		{"inverse put OTM", func() (money.Amount, error) { return put.Payoff(d("1"), d("75000"), ledger) }, "0 BTC"},
		{"inverse premium", func() (money.Amount, error) { return call.Premium(d("0.3"), d("0.0125"), ledger) }, "0.00375 BTC"},
		{"inverse option PnL", func() (money.Amount, error) { return call.PnL(d("1"), d("0.01"), d("0.015"), ledger) }, "0.005 BTC"},
		{"inverse underlying", func() (money.Amount, error) { return call.UnderlyingNotional(d("0.5"), d("75000"), ledger) }, "0.5 BTC"},
		// Linear call: max(S − K, 0) in USDT per 1 BTC.
		{"linear call", func() (money.Amount, error) { return linearCall.Payoff(d("0.5"), d("75000"), ledger) }, "7500 USDT"},
		{"linear underlying", func() (money.Amount, error) { return linearCall.UnderlyingNotional(d("0.5"), d("75000"), ledger) }, "37500 USDT"},
		{"linear premium", func() (money.Amount, error) { return linearCall.Premium(d("0.5"), d("1500"), ledger) }, "750 USDT"},
	}
	for _, test := range tests {
		got, err := test.got()
		if err != nil || got.String() != test.want {
			t.Errorf("%s = %s, %v, want %s", test.name, got, err, test.want)
		}
	}
	errorCases := []struct {
		name string
		got  calc
		want error
	}{
		{"option notional", func() (money.Amount, error) { return call.Notional(d("1"), d("1"), ledger) }, ErrNotApplicable},
		{"perpetual payoff", func() (money.Amount, error) { return linearPerp().Payoff(d("1"), d("1"), ledger) }, ErrNotApplicable},
		{"perpetual premium", func() (money.Amount, error) { return linearPerp().Premium(d("1"), d("1"), ledger) }, ErrNotApplicable},
		{"zero price", func() (money.Amount, error) { return faceValuePerp().Notional(d("1"), decimal.Zero, ledger) }, ErrPriceNotPositive},
		{"negative entry", func() (money.Amount, error) { return linearPerp().PnL(d("1"), d("-1"), d("1"), ledger) }, ErrPriceNotPositive},
		{"negative premium", func() (money.Amount, error) { return call.Premium(d("1"), d("-0.1"), ledger) }, ErrPriceNotPositive},
	}
	for _, test := range errorCases {
		if _, err := test.got(); !errors.Is(err, test.want) {
			t.Errorf("%s error = %v, want %v", test.name, err, test.want)
		}
	}
	if _, err := linearPerp().PnL(d("1"), d("1"), d("2"), decimal.Rounding{Places: 2}); err == nil {
		t.Error("an invalid rounding was accepted")
	}
}

// TestInversePnLMatchesExactRationals checks inverse PnL against exact rational
// arithmetic, and that it is antisymmetric in the position's sign.
func TestInversePnLMatchesExactRationals(t *testing.T) {
	spec := faceValuePerp()
	rng := rand.New(rand.NewPCG(5, 6))
	for range 5000 {
		qty := decimal.New((rng.Int64N(10000)+1)*10, 0)
		entry := decimal.New(rng.Int64N(20_000_000)+1_000_000, 1) // 100000.0 to 2100000.0 tenths
		exit := decimal.New(rng.Int64N(20_000_000)+1_000_000, 1)
		got, err := spec.PnL(qty, entry, exit, ledger)
		if err != nil {
			t.Fatal(err)
		}
		exact := new(big.Rat).Mul(qty.Rat(), new(big.Rat).Sub(new(big.Rat).Inv(entry.Rat()), new(big.Rat).Inv(exit.Rat())))
		diff := new(big.Rat).Sub(got.Value.Rat(), exact)
		if diff.Abs(diff).Cmp(big.NewRat(1, 2*100_000_000)) > 0 {
			t.Fatalf("PnL(%s, %s, %s) = %s, exact %s", qty, entry, exit, got, exact.FloatString(12))
		}
		short, _ := spec.PnL(qty.Neg(), entry, exit, ledger)
		if !short.Value.Equal(got.Value.Neg()) {
			t.Fatalf("short PnL %s is not the negation of %s", short, got)
		}
	}
}

func TestOrderChecks(t *testing.T) {
	tests := []struct {
		name        string
		spec        Spec
		price, size string
		want        error
	}{
		{"linear ok", linearPerp(), "65000.1", "0.001", nil},
		{"linear off tick", linearPerp(), "65000.15", "0.001", ErrOffTick},
		{"linear off step", linearPerp(), "65000.1", "0.0015", ErrOffLotStep},
		{"linear below min notional", linearPerp(), "40000", "0.001", ErrBelowMinimumNotional},
		{"linear above max", linearPerp(), "65000", "1000.001", ErrAboveMaximumQuantity},
		{"linear zero size", linearPerp(), "65000", "0", ErrQuantityNotPositive},
		{"linear zero price", linearPerp(), "0", "0.001", ErrPriceNotPositive},
		{"spot below min notional", spotBTCUSDT(), "65000.01", "0.00001", ErrBelowMinimumNotional},
		{"spot ok", spotBTCUSDT(), "65000.01", "0.0001", nil},
		{"face value ok", faceValuePerp(), "50000.5", "10", nil},
		{"face value off step", faceValuePerp(), "50000.5", "15", ErrOffLotStep},
		{"face value below min", faceValuePerp(), "50000.5", "0", ErrQuantityNotPositive},
		{"contracts ok", contractsPerp(), "50000.1", "3", nil},
		{"contracts fractional", contractsPerp(), "50000.1", "2.5", ErrOffLotStep},
	}
	for _, test := range tests {
		err := test.spec.CheckOrder(d(test.price), d(test.size))
		if (test.want == nil && err != nil) || (test.want != nil && !errors.Is(err, test.want)) {
			t.Errorf("%s: CheckOrder = %v, want %v", test.name, err, test.want)
		}
	}
	option := mustInstrument(t, inverseOptions(), "BTC-14OCT26-73000-C", expiry, "73000", Call)
	if err := option.CheckOrder(d("0.0051"), d("0.1")); !errors.Is(err, ErrOffTick) {
		t.Errorf("option above the tick boundary: %v", err)
	}
	if err := option.CheckOrder(d("0.0049"), d("0.1")); err != nil {
		t.Errorf("option below the tick boundary: %v", err)
	}
	if err := option.CheckOrder(d("0.0049"), d("0.05")); !errors.Is(err, ErrOffLotStep) {
		t.Errorf("option under the lot step: %v", err)
	}
}

func TestSpecJSONRoundTrip(t *testing.T) {
	specs := []Spec{linearPerp(), contractsPerp(), faceValuePerp(), mustInstrument(t, inverseOptions(), "BTC-14OCT26-73000-C", expiry, "73000", Call)}
	for _, spec := range specs {
		spec.Extensions = map[string]string{"venue_flag": "x"}
		data, err := json.Marshal(spec)
		if err != nil {
			t.Fatal(err)
		}
		var decoded Spec
		if err := json.Unmarshal(data, &decoded); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		again, _ := json.Marshal(decoded)
		if string(again) != string(data) {
			t.Errorf("round trip changed\n%s\n%s", data, again)
		}
		if err := decoded.Validate(); err != nil {
			t.Errorf("decoded %s: %v", spec.ID, err)
		}
		if spec.Kind == Perpetual && (strings.Contains(string(data), `"expiry"`) || strings.Contains(string(data), `"strike"`)) {
			t.Errorf("perpetual JSON carries option fields: %s", data)
		}
	}
}

func TestIndianExchangeSegments(t *testing.T) {
	for _, seg := range []Segment{SegmentNSEEQ, SegmentNSEFO, SegmentBSEEQ, SegmentBSEFO} {
		if !seg.Valid() {
			t.Errorf("%q should be a valid segment", seg)
		}
	}
	if Segment("MCX").Valid() {
		t.Error("undefined segment should not report Valid")
	}
	eq := Spec{
		Symbol: "RELIANCE",
		Terms: Terms{
			Venue: "nse", Segment: SegmentNSEEQ, Kind: Spot, ContractType: Linear,
			Base: "RELIANCE", Quote: "INR", Settle: "INR", QuantityUnit: UnitBase,
			PriceTicks: TickRule{Size: d("0.05")}, QuantityStep: d("1"), MinQuantity: d("1"),
		},
	}
	eq.ID = eq.CanonicalID()
	if err := eq.Validate(); err != nil {
		t.Fatalf("NSE equity spec: %v", err)
	}
	fut := Spec{
		Symbol: "NIFTY26DEC26FUT",
		Terms: Terms{
			Venue: "nse", Segment: SegmentNSEFO, Kind: Future, ContractType: Linear,
			Base: "NIFTY", Quote: "INR", Settle: "INR", QuantityUnit: UnitContracts,
			ContractSize: d("75"), ContractSizeAsset: "NIFTY",
			PriceTicks: TickRule{Size: d("0.05")}, QuantityStep: d("1"), MinQuantity: d("1"),
			Settlement: Cash,
		},
		Expiry: time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC),
	}
	fut.ID = fut.CanonicalID()
	if err := fut.Validate(); err != nil {
		t.Fatalf("NSE future spec: %v", err)
	}
}
