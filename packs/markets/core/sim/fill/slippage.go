// From dedun/core/sim/fill/slippage.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/internal/num"
)

// Slippage prices the cost of taking liquidity that a model cannot see: a
// market order against a bar's open, or the part of a market order beyond
// the displayed size.
//
// The adverse move, as a fraction of the reference price, is
//
//	(FixedBps + ImpactBps × √participation) ÷ 10 000
//
// where participation is the order's size over the reference volume, capped
// at one. ImpactBps is therefore the slippage, in basis points on top of
// FixedBps, of an order as large as the whole reference volume; the square
// root makes small orders pay disproportionately more than linear impact
// would charge, as the square-root impact law observes in real markets.
//
// Assumptions and biases: the impact curve is a stylised law, not a fit to
// any venue, so ImpactBps must be calibrated per instrument; slippage is
// symmetric in side and independent of volatility. A zero or unknown
// reference volume is treated as full participation, the worst case.
type Slippage struct {
	// FixedBps is the slippage of an arbitrarily small order, in basis
	// points. It must not be negative.
	FixedBps decimal.Decimal `json:"fixed_bps"`
	// ImpactBps is the extra slippage at full participation, in basis
	// points. It must not be negative.
	ImpactBps decimal.Decimal `json:"impact_bps"`
}

// sqrtPlaces is the precision of the participation square root.
const sqrtPlaces = 12

// bpsDivisor converts basis points to a fraction.
var bpsDivisor = decimal.FromInt(10000)

// Validate checks that both terms are non-negative.
func (s Slippage) Validate() error {
	if s.FixedBps.IsNegative() || s.ImpactBps.IsNegative() {
		return fmt.Errorf("%w: slippage terms must not be negative", ErrInvalidModel)
	}
	return nil
}

// Fraction returns the adverse move as a fraction of the reference price for
// an order of size against the reference volume.
func (s Slippage) Fraction(size, volume decimal.Decimal) (decimal.Decimal, error) {
	bps := s.FixedBps
	if s.ImpactBps.IsPositive() {
		participation := decimal.FromInt(1)
		if volume.IsPositive() && size.LessThan(volume) {
			ratio, err := size.Quo(volume, 18, decimal.ToNearestEven)
			if err != nil {
				return decimal.Decimal{}, err
			}
			participation = ratio
		}
		root, err := num.Sqrt(participation, sqrtPlaces)
		if err != nil {
			return decimal.Decimal{}, err
		}
		bps = bps.Add(s.ImpactBps.Mul(root))
	}
	return bps.Quo(bpsDivisor, 30, decimal.ToNearestEven)
}

// Price returns the price an order of the given side pays when it takes size
// against reference price ref with the given reference volume: ref moved
// against the order by Fraction, then rounded away from ref to the next
// tick (up for buys, down for sells), so rounding never helps the order.
func (s Slippage) Price(spec instrument.Spec, side order.Side, ref, size, volume decimal.Decimal) (decimal.Decimal, error) {
	fraction, err := s.Fraction(size, volume)
	if err != nil {
		return decimal.Decimal{}, err
	}
	mode := decimal.ToPositiveInf
	moved := ref.Mul(decimal.FromInt(1).Add(fraction))
	if side == order.Sell {
		mode = decimal.ToNegativeInf
		moved = ref.Mul(decimal.FromInt(1).Sub(fraction))
	}
	price, err := spec.PriceTicks.Round(moved, mode)
	if err != nil {
		return decimal.Decimal{}, err
	}
	if !price.IsPositive() {
		return decimal.Decimal{}, fmt.Errorf("%w: slippage moves %s to a non-positive price %s", ErrInvalidModel, ref, price)
	}
	return price, nil
}
