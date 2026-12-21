// From dedun/core/money/money.go, 5 Dec 2026; changes: module path renamed.

// Package money pairs exact decimal values with the asset they are
// denominated in, so amounts in different assets can never be mixed silently.
//
// Invariants:
//   - Arithmetic and comparison between two amounts require the same asset
//     and return ErrAssetMismatch otherwise. Converting between assets is an
//     explicit step that names a price; this package never converts.
//   - Values are exact (see core/decimal). Rounding to a venue's or ledger's
//     precision happens only where a caller asks for it.
package money

import (
	"errors"
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
)

var (
	// ErrAssetMismatch is returned when amounts in different assets meet.
	ErrAssetMismatch = errors.New("money: asset mismatch")
	// ErrInvalidAsset is wrapped by every asset code validation failure.
	ErrInvalidAsset = errors.New("money: invalid asset")
)

// Asset is a canonical asset code such as "BTC", "USDT" or "USD". Venue
// spellings (for example "XBT") are mapped to canonical codes by reference
// data before they reach this package.
type Asset string

// Validate checks that a is 1 to 32 characters of upper-case letters and
// digits, optionally joined by single '.', '_' or '-' separators.
func (a Asset) Validate() error {
	if len(a) == 0 || len(a) > 32 {
		return fmt.Errorf("%w: %q must be 1 to 32 characters", ErrInvalidAsset, string(a))
	}
	previousSeparator := true // forbids a leading separator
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

// Amount is an exact value in one asset.
type Amount struct {
	Asset Asset           `json:"asset"`
	Value decimal.Decimal `json:"value"`
}

// New returns value denominated in asset.
func New(asset Asset, value decimal.Decimal) Amount { return Amount{Asset: asset, Value: value} }

// Zero returns a zero amount of asset.
func Zero(asset Asset) Amount { return Amount{Asset: asset} }

func (a Amount) same(b Amount, op string) error {
	if a.Asset != b.Asset {
		return fmt.Errorf("%w: %s %s and %s", ErrAssetMismatch, op, a.Asset, b.Asset)
	}
	return nil
}

// Add returns a + b. Both must be in the same asset.
func (a Amount) Add(b Amount) (Amount, error) {
	if err := a.same(b, "add"); err != nil {
		return Amount{}, err
	}
	return Amount{Asset: a.Asset, Value: a.Value.Add(b.Value)}, nil
}

// Sub returns a - b. Both must be in the same asset.
func (a Amount) Sub(b Amount) (Amount, error) {
	if err := a.same(b, "subtract"); err != nil {
		return Amount{}, err
	}
	return Amount{Asset: a.Asset, Value: a.Value.Sub(b.Value)}, nil
}

// Cmp compares a and b, which must be in the same asset.
func (a Amount) Cmp(b Amount) (int, error) {
	if err := a.same(b, "compare"); err != nil {
		return 0, err
	}
	return a.Value.Cmp(b.Value), nil
}

// Equal reports whether a and b are the same asset and value.
func (a Amount) Equal(b Amount) bool { return a.Asset == b.Asset && a.Value.Equal(b.Value) }

// Mul returns a scaled by a dimensionless factor, such as a fee rate or a
// quantity, in the same asset.
func (a Amount) Mul(factor decimal.Decimal) Amount {
	return Amount{Asset: a.Asset, Value: a.Value.Mul(factor)}
}

// Round returns a rounded by r, typically the asset's ledger precision.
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

// String formats a as "<value> <asset>", for example "0.5 BTC".
func (a Amount) String() string { return a.Value.String() + " " + string(a.Asset) }

// Sum adds amounts that must all be in asset; with no amounts it returns
// zero in asset.
func Sum(asset Asset, amounts ...Amount) (Amount, error) {
	total := Zero(asset)
	for _, amount := range amounts {
		var err error
		if total, err = total.Add(amount); err != nil {
			return Amount{}, err
		}
	}
	return total, nil
}
