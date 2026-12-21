// From fairstake/trader/pkg/charges/round.go, 5 Dec 2026; changes: moved into
// core/costs/india, added exact core/decimal paisa rounding helpers matching
// half-away-from-zero semantics.
//
// Purpose: Provide deterministic half-away-from-zero rounding to the paisa
// (₹0.01) for exact Decimal values and float64 parity fixtures.

package india

import (
	"math"
	"strconv"
	"strings"

	"github.com/GeometerLabs/markets/core/decimal"
)

// PaisaRounding rounds INR amounts to 2 decimal places (₹0.01) half away from
// zero, matching Indian brokerage and statutory contract-note rounding and
// Fair's shared fixtures.
var PaisaRounding = decimal.Rounding{
	Places: 2,
	Mode:   decimal.ToNearestAway,
}

// RoundPaisa rounds d to the nearest paisa (2 decimal places), half away from
// zero.
func RoundPaisa(d decimal.Decimal) decimal.Decimal {
	return d.Round(2, decimal.ToNearestAway)
}

// RoundDecimal rounds d to dp decimal places, half away from zero.
func RoundDecimal(d decimal.Decimal, dp int32) decimal.Decimal {
	return d.Round(dp, decimal.ToNearestAway)
}

// Round rounds x to dp decimal places, half away from zero, on the number's
// shortest round-trip decimal form. Rounding the decimal form rather than
// x*10^dp ensures values such as 1.005 round to 1.01 rather than suffering
// binary float representation error.
func Round(x float64, dp int) float64 {
	if x == 0 || math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	s := strconv.FormatFloat(math.Abs(x), 'f', -1, 64)
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) <= dp {
		return x
	}
	// A prefix of the shortest form has at most 17 significant digits, so it
	// always fits in a uint64.
	scaled, _ := strconv.ParseUint(whole+frac[:dp], 10, 64)
	if frac[dp] >= '5' {
		scaled++
	}
	r := float64(scaled) / math.Pow10(dp)
	if x < 0 {
		return -r
	}
	return r
}

// Round2 rounds a float64 rupee amount to paise using Round.
func Round2(x float64) float64 { return Round(x, 2) }
