// Ported from markets/core/decimal/decimal.go, 6 Dec 2026; changes: module path only.

// Package decimal implements exact base-10 numbers for prices, quantities and
// money.
//
// Invariants:
//   - A Decimal is immutable. Every operation returns a new value and never
//     modifies its receiver or arguments, so values are safe to share.
//   - The zero value is 0 and is ready to use.
//   - Values are normalised: there are no trailing zeros after the decimal
//     point. Equal numbers therefore have identical String forms, which makes
//     String safe for hashing and map keys. Compare values with Cmp or Equal,
//     never with ==.
//   - Addition, subtraction and multiplication are exact. Division and
//     rounding always take an explicit scale and rounding mode; nothing rounds
//     implicitly.
//   - Parsing, formatting and arithmetic never pass through binary floating
//     point. Float64 and FromFloat64 are the only float conversions and exist
//     for model boundaries (pricing and volatility work in float64), never for
//     money.
package decimal

import (
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// MaxDigits bounds the integer digits and the fractional digits that Parse and
// ParseLenient accept, and the places Quo can produce. It keeps untrusted
// input such as "1e999999999" from allocating without limit.
const MaxDigits = 128

var (
	// ErrSyntax is wrapped by every parse failure caused by malformed input.
	ErrSyntax = errors.New("decimal: invalid syntax")
	// ErrRange is wrapped when a value or requested scale exceeds MaxDigits,
	// or a float is not finite.
	ErrRange = errors.New("decimal: out of range")
	// ErrDivisionByZero is returned by Quo for a zero divisor.
	ErrDivisionByZero = errors.New("decimal: division by zero")
	// ErrStep is returned when a rounding step is zero or negative.
	ErrStep = errors.New("decimal: step must be positive")
)

// Decimal is an exact base-10 number: coef × 10^-scale.
type Decimal struct {
	coef  *big.Int // nil means zero; never modified after construction
	scale int32    // digits after the point; 0 <= scale, and coef%10 != 0 when scale > 0
}

// Zero is the additive identity, provided for readability at call sites.
var Zero = Decimal{}

var bigTen = big.NewInt(10)

// pow10Table holds 10^0 .. 10^(2*MaxDigits). Entries are shared and must never
// be modified; they are only ever used as operands.
var pow10Table = func() []*big.Int {
	table := make([]*big.Int, 2*MaxDigits+1)
	table[0] = big.NewInt(1)
	for i := 1; i < len(table); i++ {
		table[i] = new(big.Int).Mul(table[i-1], bigTen)
	}
	return table
}()

// pow10 returns 10^k for k >= 0. The result must not be modified.
func pow10(k int32) *big.Int {
	if k < 0 {
		panic("decimal: negative power of ten")
	}
	if int(k) < len(pow10Table) {
		return pow10Table[k]
	}
	return new(big.Int).Exp(bigTen, big.NewInt(int64(k)), nil)
}

// normalize builds a Decimal from coef × 10^-scale, taking ownership of coef.
// A negative scale multiplies coef by the matching power of ten.
func normalize(coef *big.Int, scale int32) Decimal {
	if coef.Sign() == 0 {
		return Decimal{}
	}
	if scale < 0 {
		coef.Mul(coef, pow10(-scale))
		return Decimal{coef: coef}
	}
	var quotient, remainder big.Int
	for scale > 0 {
		quotient.QuoRem(coef, bigTen, &remainder)
		if remainder.Sign() != 0 {
			break
		}
		coef.Set(&quotient)
		scale--
	}
	return Decimal{coef: coef, scale: scale}
}

// New returns unscaled × 10^-scale; a negative scale multiplies by a power of
// ten. New panics if |scale| > MaxDigits, which is a programming error.
func New(unscaled int64, scale int32) Decimal {
	if scale > MaxDigits || scale < -MaxDigits {
		panic(fmt.Sprintf("decimal: scale %d outside ±%d", scale, MaxDigits))
	}
	return normalize(big.NewInt(unscaled), scale)
}

// FromInt returns i as a Decimal.
func FromInt(i int64) Decimal { return normalize(big.NewInt(i), 0) }

// MustParse is Parse for constants known to be valid; it panics on error.
func MustParse(s string) Decimal {
	d, err := Parse(s)
	if err != nil {
		panic(err)
	}
	return d
}

// Parse reads the canonical contract form: an optional '-', an integer part
// without leading zeros, and an optional '.' followed by at least one digit,
// matching ^-?(0|[1-9][0-9]*)(\.[0-9]+)?$. Trailing fractional zeros are
// accepted and normalised away. No sign '+', exponent, whitespace or
// separators are accepted. Use ParseLenient for venue payloads.
func Parse(s string) (Decimal, error) { return parse(s, false) }

// ParseLenient reads the looser forms venues emit: an optional sign ('+' or
// '-'), leading zeros, a missing integer or fractional part ("5.", ".5") and
// an exponent ("7.3E+4", "1e-8"). It still rejects whitespace, separators,
// NaN and infinities, and enforces MaxDigits after applying the exponent.
func ParseLenient(s string) (Decimal, error) { return parse(s, true) }

func parse(input string, lenient bool) (Decimal, error) {
	fail := func() (Decimal, error) { return Decimal{}, fmt.Errorf("%w: %q", ErrSyntax, clip(input)) }
	if len(input) == 0 || len(input) > 4*MaxDigits {
		if len(input) > 4*MaxDigits {
			return Decimal{}, fmt.Errorf("%w: %d characters", ErrRange, len(input))
		}
		return fail()
	}
	s := input
	negative := false
	switch s[0] {
	case '-':
		negative = true
		s = s[1:]
	case '+':
		if !lenient {
			return fail()
		}
		s = s[1:]
	}
	mantissa, exponent := s, int64(0)
	if lenient {
		if i := strings.IndexAny(s, "eE"); i >= 0 {
			mantissa = s[:i]
			e, ok := parseExponent(s[i+1:])
			if !ok {
				return fail()
			}
			exponent = e
		}
	}
	integer, fraction, hasPoint := strings.Cut(mantissa, ".")
	if !allDigits(integer) || !allDigits(fraction) {
		return fail()
	}
	if lenient {
		if integer == "" && fraction == "" {
			return fail()
		}
	} else if integer == "" || (len(integer) > 1 && integer[0] == '0') || (hasPoint && fraction == "") {
		return fail()
	}

	digits := strings.TrimLeft(integer+fraction, "0")
	if digits == "" {
		return Decimal{}, nil
	}
	scale := int64(len(fraction)) - exponent
	trimmed := strings.TrimRight(digits, "0")
	scale -= int64(len(digits) - len(trimmed))
	digits = trimmed
	integerDigits := int64(len(digits)) - scale
	if scale > MaxDigits || integerDigits > MaxDigits {
		return Decimal{}, fmt.Errorf("%w: %q", ErrRange, clip(input))
	}
	coef, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return fail()
	}
	if negative {
		coef.Neg(coef)
	}
	return normalize(coef, int32(scale)), nil
}

// parseExponent reads an optionally signed run of digits. Exponents beyond
// nine digits are rejected outright; MaxDigits catches the rest.
func parseExponent(s string) (int64, bool) {
	negative := false
	if s != "" && (s[0] == '+' || s[0] == '-') {
		negative = s[0] == '-'
		s = s[1:]
	}
	if s == "" || len(s) > 9 || !allDigits(s) {
		return 0, false
	}
	e, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	if negative {
		e = -e
	}
	return e, true
}

func allDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func clip(s string) string {
	if len(s) > 40 {
		return s[:40] + "…"
	}
	return s
}

// String returns the canonical plain form: no exponent, no trailing
// fractional zeros, "0" for zero and a leading "0." for magnitudes below one.
func (d Decimal) String() string {
	if d.coef == nil {
		return "0"
	}
	digits := d.coef.String()
	negative := digits[0] == '-'
	if negative {
		digits = digits[1:]
	}
	if scale := int(d.scale); scale > 0 {
		if len(digits) <= scale {
			digits = strings.Repeat("0", scale-len(digits)+1) + digits
		}
		digits = digits[:len(digits)-scale] + "." + digits[len(digits)-scale:]
	}
	if negative {
		return "-" + digits
	}
	return digits
}

// StringFixed formats d with exactly places fractional digits, rounding half
// to even when d has more. It is for display and venue fields that demand a
// fixed width; round explicitly with Round before formatting money. Negative
// places are treated as zero.
func (d Decimal) StringFixed(places int32) string {
	if places < 0 {
		places = 0
	}
	s := d.Round(places, ToNearestEven).String()
	if places == 0 {
		return s
	}
	point := strings.IndexByte(s, '.')
	if point < 0 {
		return s + "." + strings.Repeat("0", int(places))
	}
	return s + strings.Repeat("0", int(places)-(len(s)-point-1))
}

// MarshalJSON encodes d as a JSON string in canonical form, as the contracts
// require for every decimal value.
func (d Decimal) MarshalJSON() ([]byte, error) {
	return []byte(`"` + d.String() + `"`), nil
}

// UnmarshalJSON accepts only a JSON string in the strict Parse form. Bare JSON
// numbers and null are rejected: contract decimals are strings, and an
// optional decimal is a *Decimal. Venue adapters decode venue numbers with
// ParseLenient instead.
func (d *Decimal) UnmarshalJSON(data []byte) error {
	if len(data) < 2 || data[0] != '"' || data[len(data)-1] != '"' {
		return fmt.Errorf("%w: decimal must be a JSON string, got %s", ErrSyntax, clip(string(data)))
	}
	v, err := Parse(string(data[1 : len(data)-1]))
	if err != nil {
		return err
	}
	*d = v
	return nil
}

// MarshalText encodes d in canonical form.
func (d Decimal) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText accepts only the strict Parse form.
func (d *Decimal) UnmarshalText(text []byte) error {
	v, err := Parse(string(text))
	if err != nil {
		return err
	}
	*d = v
	return nil
}

// align returns fresh copies of the coefficients of a and b at their common
// scale.
func align(a, b Decimal) (*big.Int, *big.Int, int32) {
	scale := max(a.scale, b.scale)
	return scaled(a, scale), scaled(b, scale), scale
}

// scaled returns a fresh coefficient of d expressed at scale >= d.scale.
func scaled(d Decimal, scale int32) *big.Int {
	if d.coef == nil {
		return new(big.Int)
	}
	if scale == d.scale {
		return new(big.Int).Set(d.coef)
	}
	return new(big.Int).Mul(d.coef, pow10(scale-d.scale))
}

// Add returns d + e exactly.
func (d Decimal) Add(e Decimal) Decimal {
	if d.coef == nil {
		return e
	}
	if e.coef == nil {
		return d
	}
	a, b, scale := align(d, e)
	return normalize(a.Add(a, b), scale)
}

// Sub returns d - e exactly.
func (d Decimal) Sub(e Decimal) Decimal {
	if e.coef == nil {
		return d
	}
	a, b, scale := align(d, e)
	return normalize(a.Sub(a, b), scale)
}

// Mul returns d × e exactly. The result's scale is at most the sum of the
// operands' scales.
func (d Decimal) Mul(e Decimal) Decimal {
	if d.coef == nil || e.coef == nil {
		return Decimal{}
	}
	return normalize(new(big.Int).Mul(d.coef, e.coef), d.scale+e.scale)
}

// Neg returns -d.
func (d Decimal) Neg() Decimal {
	if d.coef == nil {
		return d
	}
	return Decimal{coef: new(big.Int).Neg(d.coef), scale: d.scale}
}

// Abs returns |d|.
func (d Decimal) Abs() Decimal {
	if d.Sign() < 0 {
		return d.Neg()
	}
	return d
}

// Quo returns d ÷ e rounded to places fractional digits with mode. places
// must be in [0, MaxDigits]. It returns ErrDivisionByZero for a zero divisor.
func (d Decimal) Quo(e Decimal, places int32, mode RoundingMode) (Decimal, error) {
	mode.mustBeValid()
	if places < 0 || places > MaxDigits {
		return Decimal{}, fmt.Errorf("%w: %d places", ErrRange, places)
	}
	if e.coef == nil {
		return Decimal{}, ErrDivisionByZero
	}
	if d.coef == nil {
		return Decimal{}, nil
	}
	// d/e × 10^places = d.coef × 10^(e.scale+places) / (e.coef × 10^d.scale)
	numerator := new(big.Int).Mul(d.coef, pow10(e.scale+places))
	denominator := new(big.Int).Mul(e.coef, pow10(d.scale))
	return normalize(roundQuotient(numerator, denominator, mode), places), nil
}

// Round returns d rounded to places fractional digits with mode. A negative
// places rounds to a power of ten (-2 rounds to hundreds). It panics on an
// invalid mode or places below -MaxDigits, which are programming errors.
func (d Decimal) Round(places int32, mode RoundingMode) Decimal {
	mode.mustBeValid()
	if places < -MaxDigits {
		panic(fmt.Sprintf("decimal: round to %d places", places))
	}
	if d.coef == nil || d.scale <= places {
		return d
	}
	quotient := roundQuotient(new(big.Int).Set(d.coef), pow10(d.scale-places), mode)
	return normalize(quotient, places)
}

// RoundToStep returns the multiple of step nearest to d under mode, for
// snapping prices to a tick or quantities to a lot step. step must be
// positive.
func (d Decimal) RoundToStep(step Decimal, mode RoundingMode) (Decimal, error) {
	mode.mustBeValid()
	if step.Sign() <= 0 {
		return Decimal{}, fmt.Errorf("%w: %s", ErrStep, step)
	}
	multiple, err := d.Quo(step, 0, mode)
	if err != nil {
		return Decimal{}, err
	}
	return multiple.Mul(step), nil
}

// IsMultipleOf reports whether d is an exact integer multiple of step. It is
// false when step is not positive.
func (d Decimal) IsMultipleOf(step Decimal) bool {
	if step.Sign() <= 0 {
		return false
	}
	if d.coef == nil {
		return true
	}
	numerator := new(big.Int).Mul(d.coef, pow10(step.scale))
	denominator := new(big.Int).Mul(step.coef, pow10(d.scale))
	return new(big.Int).Rem(numerator, denominator).Sign() == 0
}

// roundQuotient returns numerator ÷ denominator rounded to an integer with
// mode. It may modify numerator but never denominator.
func roundQuotient(numerator, denominator *big.Int, mode RoundingMode) *big.Int {
	if denominator.Sign() < 0 {
		numerator.Neg(numerator)
		denominator = new(big.Int).Neg(denominator)
	}
	quotient, remainder := new(big.Int).QuoRem(numerator, denominator, new(big.Int))
	if remainder.Sign() == 0 {
		return quotient
	}
	sign := int64(numerator.Sign()) // sign of the exact result; quotient truncated toward zero
	away := false
	switch mode {
	case ToZero:
	case AwayFromZero:
		away = true
	case ToNegativeInf:
		away = sign < 0
	case ToPositiveInf:
		away = sign > 0
	case ToNearestEven, ToNearestAway:
		twice := remainder.Abs(remainder)
		twice.Lsh(twice, 1)
		switch twice.Cmp(denominator) {
		case 1:
			away = true
		case 0:
			away = mode == ToNearestAway || quotient.Bit(0) == 1
		}
	}
	if away {
		quotient.Add(quotient, big.NewInt(sign))
	}
	return quotient
}

// Sign returns -1, 0 or +1.
func (d Decimal) Sign() int {
	if d.coef == nil {
		return 0
	}
	return d.coef.Sign()
}

// IsZero reports whether d == 0.
func (d Decimal) IsZero() bool { return d.coef == nil }

// IsPositive reports whether d > 0.
func (d Decimal) IsPositive() bool { return d.Sign() > 0 }

// IsNegative reports whether d < 0.
func (d Decimal) IsNegative() bool { return d.Sign() < 0 }

// IsInteger reports whether d has no fractional part.
func (d Decimal) IsInteger() bool { return d.scale == 0 }

// Cmp returns -1, 0 or +1 as d is less than, equal to or greater than e.
func (d Decimal) Cmp(e Decimal) int {
	if ds, es := d.Sign(), e.Sign(); ds != es || ds == 0 {
		return compareInts(ds, es)
	}
	if d.scale == e.scale {
		return d.coef.Cmp(e.coef)
	}
	a, b, _ := align(d, e)
	return a.Cmp(b)
}

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Equal reports whether d and e are the same number.
func (d Decimal) Equal(e Decimal) bool { return d.Cmp(e) == 0 }

// LessThan reports whether d < e.
func (d Decimal) LessThan(e Decimal) bool { return d.Cmp(e) < 0 }

// LessThanOrEqual reports whether d <= e.
func (d Decimal) LessThanOrEqual(e Decimal) bool { return d.Cmp(e) <= 0 }

// GreaterThan reports whether d > e.
func (d Decimal) GreaterThan(e Decimal) bool { return d.Cmp(e) > 0 }

// GreaterThanOrEqual reports whether d >= e.
func (d Decimal) GreaterThanOrEqual(e Decimal) bool { return d.Cmp(e) >= 0 }

// Scale returns the number of digits after the decimal point in normalised
// form: 0 for integers, 2 for 0.25.
func (d Decimal) Scale() int32 { return d.scale }

// Int64 returns d as an int64 when d is an integer that fits.
func (d Decimal) Int64() (int64, bool) {
	if d.coef == nil {
		return 0, true
	}
	if d.scale != 0 || !d.coef.IsInt64() {
		return 0, false
	}
	return d.coef.Int64(), true
}

// Rat returns d as a new exact rational.
func (d Decimal) Rat() *big.Rat {
	if d.coef == nil {
		return new(big.Rat)
	}
	return new(big.Rat).SetFrac(d.coef, pow10(d.scale))
}

// Float64 returns the float64 nearest to d. It is a model-boundary and display
// conversion; never feed the result back into money arithmetic.
func (d Decimal) Float64() float64 {
	f, _ := strconv.ParseFloat(d.String(), 64)
	return f
}

// FromFloat64 returns the shortest decimal that round-trips to f, so 0.1
// becomes exactly 0.1. It is the model-to-order boundary (a model price that
// is about to be snapped to a tick); never use it for money. NaN and
// infinities return ErrRange, as do magnitudes beyond MaxDigits.
func FromFloat64(f float64) (Decimal, error) {
	s := strconv.FormatFloat(f, 'g', -1, 64)
	switch s {
	case "NaN", "+Inf", "-Inf":
		return Decimal{}, fmt.Errorf("%w: %s", ErrRange, s)
	}
	return ParseLenient(s)
}

// Sum returns the exact sum of values.
func Sum(values ...Decimal) Decimal {
	var total Decimal
	for _, v := range values {
		total = total.Add(v)
	}
	return total
}

// Min returns the smallest of first and rest.
func Min(first Decimal, rest ...Decimal) Decimal {
	for _, v := range rest {
		if v.LessThan(first) {
			first = v
		}
	}
	return first
}

// Max returns the largest of first and rest.
func Max(first Decimal, rest ...Decimal) Decimal {
	for _, v := range rest {
		if v.GreaterThan(first) {
			first = v
		}
	}
	return first
}
