// From dedun/core/sim/internal/num/num.go, 5 Dec 2026; changes: module path renamed.

// Package num holds the exact-arithmetic helpers the simulated exchange
// needs beyond core/decimal: rational cost bases and a decimal square root.
//
// Invariants:
//   - Everything here is exact or rounds once with a caller-named mode and
//     precision; nothing passes through binary floating point.
//   - Rationals are capped (see Cap) so a position scaled in and out
//     thousands of times cannot grow its cost basis without bound.
package num

import (
	"fmt"
	"math/big"

	"github.com/GeometerLabs/markets/core/decimal"
)

// capBits is the denominator size above which Cap rounds a rational.
const capBits = 256

// capPlaces is the precision a capped rational is rounded to.
const capPlaces = 40

// ToDecimal returns r rounded to places fractional digits with mode. It
// rounds on big integers, so r may have any size of numerator and
// denominator; the result must fit decimal.MaxDigits.
func ToDecimal(r *big.Rat, places int32, mode decimal.RoundingMode) (decimal.Decimal, error) {
	if places < 0 || places > decimal.MaxDigits/2 {
		return decimal.Decimal{}, fmt.Errorf("num: %d places out of range", places)
	}
	if !mode.Valid() {
		return decimal.Decimal{}, fmt.Errorf("num: invalid rounding mode %d", mode)
	}
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(places)), nil)
	scaled := new(big.Int).Mul(r.Num(), scale)
	// The denominator is positive, so the quotient truncates toward zero and
	// the remainder has the sign of r.
	quotient, remainder := new(big.Int).QuoRem(scaled, r.Denom(), new(big.Int))
	if remainder.Sign() != 0 {
		sign := int64(r.Sign())
		away := false
		switch mode {
		case decimal.ToZero:
		case decimal.AwayFromZero:
			away = true
		case decimal.ToNegativeInf:
			away = sign < 0
		case decimal.ToPositiveInf:
			away = sign > 0
		case decimal.ToNearestEven, decimal.ToNearestAway:
			twice := new(big.Int).Abs(remainder)
			twice.Lsh(twice, 1)
			switch twice.Cmp(r.Denom()) {
			case 1:
				away = true
			case 0:
				away = mode == decimal.ToNearestAway || quotient.Bit(0) == 1
			}
		}
		if away {
			quotient.Add(quotient, big.NewInt(sign))
		}
	}
	return fromScaled(quotient, places)
}

// fromScaled builds coefficient × 10^-places.
func fromScaled(coefficient *big.Int, places int32) (decimal.Decimal, error) {
	digits := new(big.Int).Abs(coefficient).String()
	for int32(len(digits)) <= places {
		digits = "0" + digits
	}
	text := digits
	if places > 0 {
		text = digits[:len(digits)-int(places)] + "." + digits[len(digits)-int(places):]
	}
	if coefficient.Sign() < 0 {
		text = "-" + text
	}
	d, err := decimal.Parse(text)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("num: result out of range: %w", err)
	}
	return d, nil
}

// Cap returns r unchanged unless its denominator has grown past 256 bits, in
// which case it returns r rounded to 40 places. Position cost bases pass
// through it after every update.
func Cap(r *big.Rat) *big.Rat {
	if r.Denom().BitLen() <= capBits {
		return r
	}
	rounded, err := ToDecimal(r, capPlaces, decimal.ToNearestEven)
	if err != nil {
		// A value this large cannot be a price; keep the exact rational.
		return r
	}
	return rounded.Rat()
}

// Sqrt returns the square root of x truncated to places fractional digits.
// x must not be negative.
func Sqrt(x decimal.Decimal, places int32) (decimal.Decimal, error) {
	if x.IsNegative() {
		return decimal.Decimal{}, fmt.Errorf("num: square root of negative %s", x)
	}
	if places < 0 || places > decimal.MaxDigits/2 {
		return decimal.Decimal{}, fmt.Errorf("num: %d places out of range", places)
	}
	if x.IsZero() {
		return decimal.Zero, nil
	}
	r := x.Rat()
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(2*places)), nil)
	scaled := new(big.Int).Mul(r.Num(), scale)
	scaled.Quo(scaled, r.Denom())
	root := new(big.Int).Sqrt(scaled)
	return fromScaled(root, places)
}
