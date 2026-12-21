// From fairstake/trader/pkg/tca/money.go, 6 Dec 2026; changes: moved into
// core/tca, integrated with core/decimal, core/money, and core/costs/india,
// and added currency-aware minor-unit formatting for global stock markets.
//
// Package tca implements pure, deterministic transaction-cost analysis for
// executed orders: immutable benchmark quotes, arrival- and decision-price
// implementation shortfall decomposed into delay, execution, quoted half-spread,
// execution residual, explicit charges, and opportunity cost, child-order charge
// allocation, broker contract-note reconciliation, and currency-aware summaries.
//
// Invariants:
//   - Pure and deterministic: no files, no network, no system clock, no
//     time.LoadLocation, and no randomness.
//   - Money is held in exact integer minor units (paise for INR, cents for
//     USD/EUR/GBP, yen for JPY) or exact core/decimal values, and prices use
//     exact 1/10000 major-unit integer arithmetic so half-minor-unit mids never
//     pass through binary float arithmetic.
//   - Unknown benchmarks or charges never default to zero; they propagate an
//     explicit reason.
package tca

import (
	"math"
	"strings"

	"github.com/GeometerLabs/markets/core/costs/india"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
)

// ToPaise converts major currency units (rupees, dollars, euros, etc.) to
// integer 1/100 minor units (paise/cents) via half-away-from-zero decimal
// rounding on the shortest round-trip form, never through raw x*100.
func ToPaise(rupees float64) int64 {
	return int64(math.Round(india.Round2(rupees) * 100))
}

// FromPaise converts integer 1/100 minor units back to major units (exact to
// two decimal places).
func FromPaise(p int64) float64 { return float64(p) / 100 }

// ToMinor converts major currency units to integer minor units for currency
// (for example 2 decimals for INR/USD/EUR/GBP, 0 decimals for JPY).
func ToMinor(major float64, currency string) int64 {
	dp := CurrencyDecimals(currency)
	if dp == 0 {
		return int64(math.Round(india.Round(major, 0)))
	}
	scale := math.Pow10(dp)
	return int64(math.Round(india.Round(major, dp) * scale))
}

// FromMinor converts integer minor units to major units for currency.
func FromMinor(minor int64, currency string) float64 {
	dp := CurrencyDecimals(currency)
	if dp == 0 {
		return float64(minor)
	}
	return float64(minor) / math.Pow10(dp)
}

// DecimalToPaise converts an exact decimal major-unit amount to integer paise
// (1/100 minor units), rounding half away from zero.
func DecimalToPaise(d decimal.Decimal) int64 {
	return DecimalToMinor(d, 2)
}

// PaiseToDecimal converts integer 1/100 minor units to an exact Decimal.
func PaiseToDecimal(p int64) decimal.Decimal {
	return decimal.New(p, 2)
}

// DecimalToMinor converts an exact decimal major-unit amount to integer minor
// units with dp fractional digits, rounding half away from zero.
func DecimalToMinor(d decimal.Decimal, dp int32) int64 {
	if dp < 0 {
		dp = 0
	}
	scaled := d.Mul(decimal.New(1, -dp)).Round(0, decimal.ToNearestAway)
	v, _ := scaled.Int64()
	return v
}

// MinorToDecimal converts integer minor units with dp fractional digits to an
// exact Decimal.
func MinorToDecimal(minor int64, dp int32) decimal.Decimal {
	if dp < 0 {
		dp = 0
	}
	return decimal.New(minor, dp)
}

// MinorToMoney converts integer minor units into a Markets money.Amount for
// the given currency asset code.
func MinorToMoney(minor int64, currency string) money.Amount {
	code := normalizeCurrency(currency)
	return money.New(money.Asset(code), MinorToDecimal(minor, int32(CurrencyDecimals(code))))
}

// px4 converts a price to integer 1/10000 major units, the precision prices
// are stored at (DECIMAL(18,4)).
func px4(price float64) int64 {
	return int64(math.Round(india.Round(price, 4) * 10000))
}

// roundDiv divides n by d (d > 0), rounding half away from zero.
func roundDiv(n, d int64) int64 {
	if n >= 0 {
		return (n + d/2) / d
	}
	return -((-n + d/2) / d)
}

// paiseFromTwiceE4 turns an amount held as 2 * 10^4 * major (the exact form
// of units * (2p - (bid+ask)) at 1/10000 major unit) into 1/100 minor units,
// rounding half away from zero once.
func paiseFromTwiceE4(v int64) int64 { return roundDiv(v, 200) }

// CurrencyDecimals returns the number of minor-unit fractional digits for an
// ISO 4217 currency code. Unknown or empty codes default to 2 (INR/USD/EUR/GBP).
func CurrencyDecimals(currency string) int {
	switch normalizeCurrency(currency) {
	case "JPY", "KRW", "VND", "CLP", "ISK", "HUF":
		return 0
	case "KWD", "BHD", "OMR", "JOD", "TND":
		return 3
	default:
		return 2
	}
}

// CurrencySymbol returns the display symbol for common global market currencies,
// or the uppercase ISO code followed by a space for others.
func CurrencySymbol(currency string) string {
	switch normalizeCurrency(currency) {
	case "INR":
		return "₹"
	case "USD":
		return "$"
	case "EUR":
		return "€"
	case "GBP":
		return "£"
	case "JPY":
		return "¥"
	default:
		return normalizeCurrency(currency) + " "
	}
}

// FormatMinor formats an integer minor-unit amount in currency's display form
// (for example "₹128.20", "-$4.50", "€19.05", "£7.80", "¥1250").
func FormatMinor(minor int64, currency string) string {
	code := normalizeCurrency(currency)
	dp := CurrencyDecimals(code)
	return FormatDecimal(MinorToDecimal(minor, int32(dp)), code)
}

// FormatDecimal formats an exact Decimal major-unit amount in currency's
// display form with the currency's standard minor-unit precision.
func FormatDecimal(d decimal.Decimal, currency string) string {
	code := normalizeCurrency(currency)
	dp := int32(CurrencyDecimals(code))
	sym := CurrencySymbol(code)
	rounded := d.Round(dp, decimal.ToNearestAway)
	neg := rounded.IsNegative()
	abs := rounded.Abs()
	formatted := abs.StringFixed(dp)
	if neg {
		return "-" + sym + formatted
	}
	return sym + formatted
}

func normalizeCurrency(currency string) string {
	c := strings.ToUpper(strings.TrimSpace(currency))
	if c == "" {
		return "INR"
	}
	return c
}
