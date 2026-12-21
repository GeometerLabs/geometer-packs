// From dedun/core/sim/position.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"math/big"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/internal/num"
)

// entryPlaces is the precision of the entry price in position statements.
// The exchange keeps the cost basis exact (see holding); only the statement
// rounds.
const entryPlaces = 8

// LinearBasisPlaces is the precision a linear basis is kept to when a fill
// adds to a position. It is the books' (portfolio.AvgEntryPlaces, rounded to
// nearest even), so the simulated venue and the books realise the same P&L
// to the last unit: with an exact basis, a realisation that fell within
// 10^-24 of half a unit rounded one way here and the other way in the books.
const LinearBasisPlaces = 24

// holding is the exchange's book of one position.
//
// Realised P&L is exact until it is rounded once per closing fill to the
// settle asset's ledger precision. For linear contracts and options the basis
// is the size-weighted mean entry price, kept to LinearBasisPlaces as each
// fill adds to the position. For inverse contracts it is the exact
// size-weighted mean of 1 ÷ price, whose reciprocal is the harmonic mean
// entry price: the one average under which a position's P&L,
// size × (1 ÷ entry − 1 ÷ exit), equals the sum of its lots' P&L.
type holding struct {
	size  decimal.Decimal // signed: positive long
	basis *big.Rat
}

// inverse reports whether spec is an inverse perpetual or future, the
// contracts whose P&L runs on 1 ÷ price. Inverse options pay premium in the
// base asset but price linearly in premium, so they use the linear basis.
func inverse(spec instrument.Spec) bool {
	return spec.ContractType == instrument.Inverse && spec.Kind != instrument.Option
}

// priceTerm is the quantity the basis averages for a price.
func priceTerm(spec instrument.Spec, price decimal.Decimal) *big.Rat {
	r := price.Rat()
	if inverse(spec) {
		return new(big.Rat).Inv(r)
	}
	return r
}

// trade applies a fill to the holding and returns the new holding and the
// exact P&L realised by the part of the fill that closes the position. Only
// perpetuals and futures realise P&L this way; for options the cash moved is
// the premium, which the caller books.
func (h holding) trade(spec instrument.Spec, side order.Side, qty, price decimal.Decimal) (holding, *big.Rat) {
	realised := new(big.Rat)
	signed := qty
	if side == order.Sell {
		signed = qty.Neg()
	}
	next := holding{size: h.size.Add(signed)}
	term := priceTerm(spec, price)
	if h.size.IsZero() || h.size.Sign() == signed.Sign() {
		abs := h.size.Abs()
		if h.size.IsZero() {
			next.basis = term
		} else {
			weighted := new(big.Rat).Mul(abs.Rat(), h.basis)
			weighted.Add(weighted, new(big.Rat).Mul(qty.Rat(), term))
			total := abs.Add(qty)
			weighted.Quo(weighted, total.Rat())
			if inverse(spec) {
				next.basis = num.Cap(weighted)
			} else if rounded, err := num.ToDecimal(weighted, LinearBasisPlaces, decimal.ToNearestEven); err == nil {
				next.basis = rounded.Rat()
			} else {
				next.basis = num.Cap(weighted) // too large to be a price; keep it as before
			}
		}
		return next, realised
	}
	closed := decimal.Min(h.size.Abs(), qty)
	if spec.Kind != instrument.Option {
		multiplier, _ := spec.Multiplier()
		exposure := new(big.Rat).Mul(closed.Rat(), multiplier.Rat())
		if h.size.IsNegative() {
			exposure.Neg(exposure)
		}
		var move *big.Rat
		if inverse(spec) {
			move = new(big.Rat).Sub(h.basis, term)
		} else {
			move = new(big.Rat).Sub(term, h.basis)
		}
		realised = exposure.Mul(exposure, move)
	}
	switch {
	case next.size.IsZero():
		next.basis = nil
	case qty.GreaterThan(closed):
		next.basis = term // the position flipped: the rest opens at this price
	default:
		next.basis = h.basis
	}
	return next, realised
}

// entryPrice is the position's average entry price for statements.
func (h holding) entryPrice(spec instrument.Spec) (decimal.Decimal, error) {
	if h.basis == nil || h.basis.Sign() == 0 {
		return decimal.Zero, nil
	}
	basis := h.basis
	if inverse(spec) {
		basis = new(big.Rat).Inv(basis)
	}
	return num.ToDecimal(basis, entryPlaces, decimal.ToNearestEven)
}

// unrealised is the exact P&L of the position at a mark price, for
// perpetuals and futures, in the settle asset.
func (h holding) unrealised(spec instrument.Spec, mark decimal.Decimal) *big.Rat {
	multiplier, _ := spec.Multiplier()
	exposure := new(big.Rat).Mul(h.size.Rat(), multiplier.Rat())
	term := priceTerm(spec, mark)
	var move *big.Rat
	if inverse(spec) {
		move = new(big.Rat).Sub(h.basis, term)
	} else {
		move = new(big.Rat).Sub(term, h.basis)
	}
	return exposure.Mul(exposure, move)
}
