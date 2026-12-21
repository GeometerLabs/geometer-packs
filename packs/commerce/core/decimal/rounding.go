// From dedun/core/decimal/rounding.go, 5 Dec 2026; changes: module path renamed.

package decimal

import "fmt"

// RoundingMode chooses how a result that falls between two representable
// values is resolved. The zero value is invalid on purpose: every rounding
// site must name its mode.
type RoundingMode uint8

// Rounding modes, named as in math/big.
const (
	_             RoundingMode = iota
	ToNearestEven              // nearest; ties to the even neighbour (banker's rounding)
	ToNearestAway              // nearest; ties away from zero
	ToZero                     // truncate toward zero
	AwayFromZero               // away from zero
	ToNegativeInf              // floor
	ToPositiveInf              // ceiling
)

var roundingModeNames = map[RoundingMode]string{
	ToNearestEven: "to_nearest_even",
	ToNearestAway: "to_nearest_away",
	ToZero:        "to_zero",
	AwayFromZero:  "away_from_zero",
	ToNegativeInf: "to_negative_inf",
	ToPositiveInf: "to_positive_inf",
}

// Valid reports whether m is one of the defined modes.
func (m RoundingMode) Valid() bool {
	_, ok := roundingModeNames[m]
	return ok
}

func (m RoundingMode) mustBeValid() {
	if !m.Valid() {
		panic(fmt.Sprintf("decimal: invalid rounding mode %d", m))
	}
}

// String returns the mode's data name, such as "to_nearest_even".
func (m RoundingMode) String() string {
	if name, ok := roundingModeNames[m]; ok {
		return name
	}
	return fmt.Sprintf("RoundingMode(%d)", m)
}

// MarshalText encodes m by its data name; an invalid mode is an error.
func (m RoundingMode) MarshalText() ([]byte, error) {
	if !m.Valid() {
		return nil, fmt.Errorf("decimal: invalid rounding mode %d", m)
	}
	return []byte(m.String()), nil
}

// UnmarshalText decodes a data name such as "to_zero".
func (m *RoundingMode) UnmarshalText(text []byte) error {
	for mode, name := range roundingModeNames {
		if name == string(text) {
			*m = mode
			return nil
		}
	}
	return fmt.Errorf("decimal: unknown rounding mode %q", clip(string(text)))
}

// Rounding names a result precision and rounding mode together, for values
// that must be rounded to a venue's or ledger's precision.
type Rounding struct {
	Places int32        `json:"places"`
	Mode   RoundingMode `json:"mode"`
}

// Validate reports whether r can be applied.
func (r Rounding) Validate() error {
	if r.Places < 0 || r.Places > MaxDigits {
		return fmt.Errorf("%w: %d places", ErrRange, r.Places)
	}
	if !r.Mode.Valid() {
		return fmt.Errorf("decimal: invalid rounding mode %d", r.Mode)
	}
	return nil
}

// Apply returns d rounded by r. It panics if r is invalid; validate data
// before use.
func (r Rounding) Apply(d Decimal) Decimal {
	if err := r.Validate(); err != nil {
		panic(err)
	}
	return d.Round(r.Places, r.Mode)
}

// Quo returns n ÷ d rounded by r.
func (r Rounding) Quo(n, d Decimal) (Decimal, error) {
	if err := r.Validate(); err != nil {
		return Decimal{}, err
	}
	return n.Quo(d, r.Places, r.Mode)
}
