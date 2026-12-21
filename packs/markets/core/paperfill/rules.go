// Purpose: Exact minor-unit money helpers, tick rounding, circuit-limit price
// bands, adverse spread/slippage modeling, and native core/decimal, core/money,
// and core/order adapters for core/paperfill.
package paperfill

import (
	"errors"
	"fmt"
	"math"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Paise is an exact integer minor-unit monetary value (paise for INR, cents
// for USD/EUR/GBP). Every price and notional in paperfill is represented in
// integer minor units so binary floating-point rounding never enters matching.
type Paise int64

// Decimal returns p as an exact core/decimal major-unit value (2 decimal places).
func (p Paise) Decimal() decimal.Decimal {
	return decimal.New(int64(p), 2)
}

// ToMoney converts p into a Markets money.Amount denominated in asset.
func (p Paise) ToMoney(asset money.Asset) money.Amount {
	return money.New(asset, p.Decimal())
}

// PriceFromDecimal converts an exact core/decimal major-unit price to Paise.
// Prices must be positive, within MaxPrice, and exact whole minor units (no
// sub-paisa fractional digits).
func PriceFromDecimal(d decimal.Decimal) (Paise, bool) {
	if !d.IsPositive() {
		return 0, false
	}
	scaled := d.Mul(decimal.FromInt(100))
	if !scaled.IsInteger() {
		return 0, false
	}
	v, ok := scaled.Int64()
	if !ok || v <= 0 || Paise(v) > MaxPrice {
		return 0, false
	}
	return Paise(v), true
}

// PriceFromRupees converts a quoted major-unit float price to Paise. Every
// exchange price on a 2-decimal tick grid is an exact whole minor unit, so a
// value that is not within float noise of one is refused rather than rounded.
func PriceFromRupees(rupees float64) (Paise, bool) {
	if math.IsNaN(rupees) || math.IsInf(rupees, 0) || rupees <= 0 {
		return 0, false
	}
	d, err := decimal.FromFloat64(rupees)
	if err != nil {
		return 0, false
	}
	scaled := d.Mul(decimal.FromInt(100)).Round(0, decimal.ToNearestEven)
	v, ok := scaled.Int64()
	if !ok || v <= 0 || Paise(v) > MaxPrice {
		return 0, false
	}
	if math.Abs(rupees*100-float64(v)) > 1e-6*math.Max(1, rupees*100) {
		return 0, false
	}
	return Paise(v), true
}

// SideFromOrder converts a core/order.Side into a paperfill.Side.
func SideFromOrder(s order.Side) Side {
	switch s {
	case order.Buy:
		return Buy
	case order.Sell:
		return Sell
	default:
		return Side(s)
	}
}

// KindFromOrder converts a core/order.Type into a paperfill.Kind.
func KindFromOrder(t order.Type) Kind {
	switch t {
	case order.Market:
		return Market
	case order.Limit:
		return Limit
	case order.StopMarket:
		return StopMarket
	default:
		return Kind(t)
	}
}

// IsOnTick reports whether price is an exact positive multiple of tick. When
// tick <= 0, every positive price is accepted.
func IsOnTick(price, tick Paise) bool {
	if tick <= 0 {
		return price > 0
	}
	return price > 0 && price%tick == 0
}

// RoundToTick snaps price to the tick grid conservatively against the order's
// side: buys round up to the next tick, sells round down to the previous tick
// (floored at tick so a price never becomes zero). When tick <= 0, price is
// returned unchanged.
func RoundToTick(price, tick Paise, side Side) Paise {
	if tick <= 0 || price <= 0 {
		return price
	}
	rem := price % tick
	if rem == 0 {
		return price
	}
	if side == Buy {
		rounded := price + (tick - rem)
		if rounded > MaxPrice {
			return (MaxPrice / tick) * tick
		}
		return rounded
	}
	rounded := price - rem
	if rounded < tick {
		return tick
	}
	return rounded
}

// PriceBand is an instrument's exchange circuit limit [Lower, Upper] in Paise.
// Limit and trigger prices outside [Lower, Upper] are rejected; market/sweep
// fills cannot execute past the band.
type PriceBand struct {
	Lower Paise `json:"lower_paise"`
	Upper Paise `json:"upper_paise"`
}

// Validate checks that both bounds are positive, within MaxPrice, and ordered.
func (b PriceBand) Validate() error {
	if b.Lower <= 0 || b.Upper <= 0 || b.Lower > MaxPrice || b.Upper > MaxPrice {
		return fmt.Errorf("paperfill: circuit band [%d, %d] out of range", b.Lower, b.Upper)
	}
	if b.Upper < b.Lower {
		return fmt.Errorf("paperfill: circuit upper %d is below lower %d", b.Upper, b.Lower)
	}
	return nil
}

// Contains reports whether price lies within [Lower, Upper].
func (b PriceBand) Contains(price Paise) bool {
	return price >= b.Lower && price <= b.Upper
}

// Clamp bounds price into [Lower, Upper].
func (b PriceBand) Clamp(price Paise) Paise {
	if price < b.Lower {
		return b.Lower
	}
	if price > b.Upper {
		return b.Upper
	}
	return price
}

// SlippageModel models optional adverse spread and slippage costs in basis
// points (1 bp = 0.01%). A zero SlippageModel applies no adjustment so
// paper-fill-v1 replays remain exact.
type SlippageModel struct {
	// SlippageBps is additional adverse slippage applied to walked fills.
	SlippageBps int64 `json:"slippage_bps,omitempty"`
	// HalfSpreadBps is half-spread widened adversely onto indicative fills
	// (LTP, mid, or reference price).
	HalfSpreadBps int64 `json:"half_spread_bps,omitempty"`
}

// Validate rejects negative or unreasonable (>= 10000 bps = 100%) values.
func (m SlippageModel) Validate() error {
	if m.SlippageBps < 0 || m.SlippageBps >= 10000 {
		return errors.New("paperfill: slippage_bps must be in [0, 10000)")
	}
	if m.HalfSpreadBps < 0 || m.HalfSpreadBps >= 10000 {
		return errors.New("paperfill: half_spread_bps must be in [0, 10000)")
	}
	return nil
}

// ApplySlippage adjusts price adversely by bps basis points (higher for Buy,
// lower for Sell), rounding half away from zero, then snapping to tick if
// tick > 0.
func ApplySlippage(price Paise, side Side, bps int64, tick Paise) Paise {
	if bps <= 0 || price <= 0 {
		return price
	}
	// Exact integer bps delta: round_half_away(price * bps / 10000).
	delta := (int64(price)*bps + 5000) / 10000
	if delta == 0 {
		delta = 1 // non-zero bps always moves at least 1 minor unit adversely
	}
	adjusted := price
	if side == Buy {
		adjusted = min(price+Paise(delta), MaxPrice)
	} else {
		adjusted = max(price-Paise(delta), 1)
	}
	if tick > 0 {
		adjusted = RoundToTick(adjusted, tick, side)
	}
	return adjusted
}
