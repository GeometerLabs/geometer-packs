// From dedun/core/portfolio/position.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

// step is what one trade does to a position.
type step struct {
	// Size and Avg are the position after the trade.
	Size, Avg decimal.Decimal
	// Closed is the part of the old position the trade closed, signed like
	// the old position; zero if the trade only opened or increased.
	Closed decimal.Decimal
	// Opened is the unsigned quantity the trade opened: the whole trade when
	// it opened or increased, the remainder past zero when it flipped.
	Opened decimal.Decimal
}

// harmonic reports whether the instrument's average entry is the harmonic
// mean. It is the same condition instrument.Spec.PnL uses for its inverse
// formula: inverse perpetuals and futures, but not options, whose premium is
// quoted per unit like a linear price.
func harmonic(spec instrument.Spec) bool {
	return spec.ContractType == instrument.Inverse && spec.Kind != instrument.Option
}

// advance applies a trade of qty (unsigned) at price on the given side sign
// (+1 buy, -1 sell) to a position of size at average entry avg. Prices and
// qty must be positive; size and avg are the book's.
func advance(spec instrument.Spec, size, avg decimal.Decimal, sign int, qty, price decimal.Decimal) (step, error) {
	delta := signed(sign, qty)
	switch {
	case size.IsZero():
		return step{Size: delta, Avg: price, Opened: qty}, nil
	case size.Sign() == sign:
		blended, err := blend(spec, size.Abs(), avg, qty, price)
		if err != nil {
			return step{}, err
		}
		return step{Size: size.Add(delta), Avg: blended, Opened: qty}, nil
	}
	held := size.Abs()
	switch qty.Cmp(held) {
	case -1: // reduces, average unchanged
		return step{Size: size.Add(delta), Avg: avg, Closed: signed(size.Sign(), qty)}, nil
	case 0: // closes
		return step{Closed: size}, nil
	}
	remainder := qty.Sub(held) // flips: closes everything, opens the rest at the fill price
	return step{Size: signed(sign, remainder), Avg: price, Closed: size, Opened: remainder}, nil
}

// blend returns the average entry after adding qty at price to a position of
// held (unsigned) at avg, as one division rounded to AvgEntryPlaces.
//
// Volume-weighted:  (held*avg + qty*price) / (held + qty).
// Harmonic:         total face / sum(face / price)
//
//	= (held+qty) / (held/avg + qty/price)
//	= (held+qty)*avg*price / (held*price + qty*avg).
func blend(spec instrument.Spec, held, avg, qty, price decimal.Decimal) (decimal.Decimal, error) {
	var numerator, denominator decimal.Decimal
	if harmonic(spec) {
		numerator = held.Add(qty).Mul(avg).Mul(price)
		denominator = held.Mul(price).Add(qty.Mul(avg))
	} else {
		numerator = held.Mul(avg).Add(qty.Mul(price))
		denominator = held.Add(qty)
	}
	return numerator.Quo(denominator, AvgEntryPlaces, decimal.ToNearestEven)
}

func signed(sign int, v decimal.Decimal) decimal.Decimal {
	if sign < 0 {
		return v.Neg()
	}
	return v
}

// adjustSize moves a position's size by delta without trading, as a base-asset
// fee on a spot fill does. A position that ends flat has no average; one that
// crosses zero (a fee larger than the holding) restarts at price.
func adjustSize(size, avg, delta, price decimal.Decimal) (newSize, newAvg decimal.Decimal) {
	next := size.Add(delta)
	switch {
	case next.IsZero():
		return decimal.Zero, decimal.Zero
	case size.IsZero() || next.Sign() != size.Sign():
		return next, price
	}
	return next, avg
}

// resetEntry returns the average entry after a venue settles settled (in the
// settle asset, positive received) of the open position's unrealised P&L into
// cash. Venues reset the entry price to the settlement price at that moment,
// so the settled amount is not realised again when the position closes. With
// exposure e = size times multiplier (signed) and settlement price S:
//
// Linear:  settled = e*(S - avg)          so S = (avg*e + settled) / e.
// Inverse: settled = e*(1/avg - 1/S)      so S = e*avg / (e - settled*avg).
//
// The price is inferred from the amount because the cash flow carries none.
func resetEntry(h Holding, settled decimal.Decimal) (decimal.Decimal, error) {
	if settled.IsZero() {
		return h.AvgEntry, nil
	}
	multiplier, _ := h.Spec.Multiplier()
	exposure := h.Size.Mul(multiplier)
	var numerator, denominator decimal.Decimal
	if harmonic(h.Spec) {
		numerator = exposure.Mul(h.AvgEntry)
		denominator = exposure.Sub(settled.Mul(h.AvgEntry))
	} else {
		numerator = h.AvgEntry.Mul(exposure).Add(settled)
		denominator = exposure
	}
	if denominator.IsZero() {
		return decimal.Zero, fmt.Errorf("settling %s of a position of %s at %s implies an infinite price", settled, h.Size, h.AvgEntry)
	}
	avg, err := numerator.Quo(denominator, AvgEntryPlaces, decimal.ToNearestEven)
	if err != nil {
		return decimal.Zero, err
	}
	if !avg.IsPositive() {
		return decimal.Zero, fmt.Errorf("settling %s of a position of %s at %s implies a price of %s", settled, h.Size, h.AvgEntry, avg)
	}
	return avg, nil
}
