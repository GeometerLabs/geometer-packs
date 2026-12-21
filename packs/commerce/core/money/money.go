// Ported from markets/core/money/money.go, 6 Dec 2026; changes: module path
// updated to commerce; added multi-currency minor-unit table (INR paisa,
// USD/EUR/GBP/AED/SGD/AUD/CAD cents, JPY 0-decimal) and integer minor-unit
// helpers for exact checkout and margin-floor arithmetic.

// Package money pairs exact decimal values with the currency they are
// denominated in, so amounts in different currencies can never be mixed silently.
package money

import (
	"errors"
	"fmt"

	"github.com/GeometerLabs/commerce/core/decimal"
)

var (
	// ErrAssetMismatch is returned when amounts in different currencies meet.
	ErrAssetMismatch = errors.New("money: currency mismatch")
	// ErrInvalidAsset is wrapped by every currency code validation failure.
	ErrInvalidAsset = errors.New("money: invalid currency")
	// ErrUnknownCurrency is returned when a minor-unit lookup is requested for an unsupported currency.
	ErrUnknownCurrency = errors.New("money: unsupported currency for minor-unit conversion")
)

// Currency (aliased as Asset for compatibility) is a canonical ISO-4217 code
// such as "INR", "USD", "EUR", "GBP", or "JPY".
type Currency = Asset

// Asset is a canonical currency code.
type Asset string

// Common currencies.
const (
	INR Currency = "INR"
	USD Currency = "USD"
	EUR Currency = "EUR"
	GBP Currency = "GBP"
	JPY Currency = "JPY"
	AED Currency = "AED"
	SGD Currency = "SGD"
	AUD Currency = "AUD"
	CAD Currency = "CAD"
)

// minorUnitScales maps ISO-4217 currency codes to their minor-unit decimal places.
var minorUnitScales = map[Currency]int32{
	INR: 2, // 1 INR = 100 paisa
	USD: 2, // 1 USD = 100 cents
	EUR: 2, // 1 EUR = 100 cents
	GBP: 2, // 1 GBP = 100 pence
	JPY: 0, // 1 JPY = 1 yen
	AED: 2, // 1 AED = 100 fils
	SGD: 2, // 1 SGD = 100 cents
	AUD: 2, // 1 AUD = 100 cents
	CAD: 2, // 1 CAD = 100 cents
}

// MinorUnitScale returns the number of minor-unit decimal places for currency c.
func MinorUnitScale(c Currency) (int32, error) {
	s, ok := minorUnitScales[c]
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrUnknownCurrency, string(c))
	}
	return s, nil
}

// Validate checks that a is 1 to 32 characters of upper-case letters and
// digits, optionally joined by single '.', '_' or '-' separators.
func (a Asset) Validate() error {
	if len(a) == 0 || len(a) > 32 {
		return fmt.Errorf("%w: %q must be 1 to 32 characters", ErrInvalidAsset, string(a))
	}
	previousSeparator := true
	for i := 0; i < len(a); i++ {
		c := a[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
			previousSeparator = false
		case c == '.' || c == '_' || c == '-':
			if previousSeparator {
				return fmt.Errorf("%w: %q has a misplaced separator", ErrInvalidAsset, string(a))
			}
			previousSeparator = true
		default:
			return fmt.Errorf("%w: %q may only use A-Z, 0-9 and . _ -", ErrInvalidAsset, string(a))
		}
	}
	if previousSeparator {
		return fmt.Errorf("%w: %q ends with a separator", ErrInvalidAsset, string(a))
	}
	return nil
}

// Amount is an exact value in one currency.
type Amount struct {
	Asset Asset           `json:"currency"`
	Value decimal.Decimal `json:"value"`
}

// New returns value denominated in currency.
func New(currency Currency, value decimal.Decimal) Amount {
	return Amount{Asset: currency, Value: value}
}

// Zero returns a zero amount in currency.
func Zero(currency Currency) Amount { return Amount{Asset: currency} }

// FromMinorUnits converts an exact integer count of minor units (e.g. paisa or
// cents) into an Amount for currency c.
func FromMinorUnits(c Currency, minor int64) (Amount, error) {
	scale, err := MinorUnitScale(c)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Asset: c, Value: decimal.New(minor, scale)}, nil
}

// MustFromMinorUnits panics if c is unsupported.
func MustFromMinorUnits(c Currency, minor int64) Amount {
	a, err := FromMinorUnits(c, minor)
	if err != nil {
		panic(err)
	}
	return a
}

// MinorUnits returns the integer minor-unit count, rounded using mode if needed.
func (a Amount) MinorUnits(mode decimal.RoundingMode) (int64, error) {
	scale, err := MinorUnitScale(a.Asset)
	if err != nil {
		return 0, err
	}
	rounded := a.Value.Round(scale, mode)
	scaled := rounded.Mul(decimal.New(1, -scale))
	v, ok := scaled.Int64()
	if !ok {
		return 0, fmt.Errorf("money: %s overflows int64 minor units", a.String())
	}
	return v, nil
}

// RoundMinor rounds a to the currency's minor-unit precision using mode.
func (a Amount) RoundMinor(mode decimal.RoundingMode) (Amount, error) {
	scale, err := MinorUnitScale(a.Asset)
	if err != nil {
		return Amount{}, err
	}
	return Amount{Asset: a.Asset, Value: a.Value.Round(scale, mode)}, nil
}

func (a Amount) same(b Amount, op string) error {
	if a.Asset != b.Asset {
		return fmt.Errorf("%w: %s %s and %s", ErrAssetMismatch, op, a.Asset, b.Asset)
	}
	return nil
}

// Add returns a + b. Both must be in the same currency.
func (a Amount) Add(b Amount) (Amount, error) {
	if err := a.same(b, "add"); err != nil {
		return Amount{}, err
	}
	return Amount{Asset: a.Asset, Value: a.Value.Add(b.Value)}, nil
}

// Sub returns a - b. Both must be in the same currency.
func (a Amount) Sub(b Amount) (Amount, error) {
	if err := a.same(b, "subtract"); err != nil {
		return Amount{}, err
	}
	return Amount{Asset: a.Asset, Value: a.Value.Sub(b.Value)}, nil
}

// Cmp compares a and b, which must be in the same currency.
func (a Amount) Cmp(b Amount) (int, error) {
	if err := a.same(b, "compare"); err != nil {
		return 0, err
	}
	return a.Value.Cmp(b.Value), nil
}

// Equal reports whether a and b are the same currency and value.
func (a Amount) Equal(b Amount) bool { return a.Asset == b.Asset && a.Value.Equal(b.Value) }

// Mul returns a scaled by a dimensionless factor, in the same currency.
func (a Amount) Mul(factor decimal.Decimal) Amount {
	return Amount{Asset: a.Asset, Value: a.Value.Mul(factor)}
}

// Round returns a rounded by r.
func (a Amount) Round(r decimal.Rounding) Amount {
	return Amount{Asset: a.Asset, Value: r.Apply(a.Value)}
}

// Neg returns -a.
func (a Amount) Neg() Amount { return Amount{Asset: a.Asset, Value: a.Value.Neg()} }

// Abs returns |a|.
func (a Amount) Abs() Amount { return Amount{Asset: a.Asset, Value: a.Value.Abs()} }

// Sign returns -1, 0 or +1.
func (a Amount) Sign() int { return a.Value.Sign() }

// IsZero reports whether the value is zero.
func (a Amount) IsZero() bool { return a.Value.IsZero() }

// String formats a as "<value> <currency>", for example "1499.50 INR".
func (a Amount) String() string {
	if scale, err := MinorUnitScale(a.Asset); err == nil {
		return a.Value.StringFixed(scale) + " " + string(a.Asset)
	}
	return a.Value.String() + " " + string(a.Asset)
}

// Sum adds amounts that must all be in currency; with no amounts it returns zero.
func Sum(currency Currency, amounts ...Amount) (Amount, error) {
	total := Zero(currency)
	for _, amount := range amounts {
		var err error
		if total, err = total.Add(amount); err != nil {
			return Amount{}, err
		}
	}
	return total, nil
}
