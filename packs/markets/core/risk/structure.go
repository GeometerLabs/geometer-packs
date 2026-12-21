// From dedun/core/risk/structure.go, 5 Dec 2026; changes: module path renamed.

package risk

import (
	"slices"

	"github.com/GeometerLabs/markets/core/decimal"
)

// LegKind is what a structure leg trades.
type LegKind string

// Leg kinds.
const (
	LegCall LegKind = "call"
	LegPut  LegKind = "put"
	// LegLinear is a spot, perpetual or future position, whose value moves one
	// for one with the underlying.
	LegLinear LegKind = "linear"
)

// Leg is one leg of an option structure, in the underlying's terms.
//
// StructureBounds handles single-expiry structures on linear contracts: every
// option expires together and pays in the quote asset (a linear option's
// payoff is the intrinsic value per unit of the underlying). Calendars and
// diagonals, and inverse options, whose payoff in the base asset is
// intrinsic ÷ price and so not piecewise linear in price, are out of scope: the
// caller must size them by other means and supply the result in State.
type Leg struct {
	Kind LegKind
	// Strike is the option's strike; zero for LegLinear.
	Strike decimal.Decimal
	Long   bool
	// Quantity is the leg's size in units of the underlying (instrument
	// quantity × multiplier), positive.
	Quantity decimal.Decimal
	// Price is per unit of the underlying: the premium paid or received for an
	// option, the entry price for a linear leg.
	Price decimal.Decimal
}

// Bounds are a structure's worst and best payoff at expiry, net of premiums,
// in the quote asset.
type Bounds struct {
	// MaxLoss is the largest loss, never negative, and MaxProfit the largest
	// gain. MaxLoss is meaningful only when Bounded, and MaxProfit also needs
	// !ProfitUnbounded.
	MaxLoss   decimal.Decimal
	MaxProfit decimal.Decimal
	// Worst is the lowest payoff itself: negative is a loss and positive a gain
	// the structure keeps whatever the price does.
	Worst decimal.Decimal
	// Floor is the lowest payoff at expiry ignoring premiums and entry prices:
	// the exposure the structure keeps. Premium is a cost already paid or
	// received, so a reduction is judged on Floor, not on MaxLoss (see
	// NoMoreExposure). Meaningful only when Bounded.
	Floor decimal.Decimal
	// LossUnbounded: the loss has no bound (see StructureBounds).
	LossUnbounded bool
	// ProfitUnbounded: the gain grows without limit as the price rises.
	ProfitUnbounded bool
	// Unusable lists the 0-based legs that cannot be valued: an unknown kind, a
	// non-positive quantity, a negative price or an option without a strike.
	Unusable []int
}

// Bounded reports whether MaxLoss is a usable figure.
func (b Bounds) Bounded() bool { return !b.LossUnbounded && len(b.Unusable) == 0 }

// Risk converts the bounds into the loss profile State carries, in the
// reporting asset, with quoteRate the value of one unit of the quote asset in
// it.
func (b Bounds) Risk(quoteRate decimal.Decimal) RiskOf {
	if !b.Bounded() {
		return RiskOf{}
	}
	return RiskOf{Defined: true, MaxLoss: b.MaxLoss.Mul(quoteRate), Floor: b.Floor.Mul(quoteRate)}
}

// StructureBounds returns the most negative and most positive payoff of legs at
// expiry, net of premiums.
//
// The payoff is piecewise linear in the underlying's price with kinks only at
// strikes, so the extremes are found exactly at price 0, at each strike, and
// from the slope beyond the highest strike. The loss is unbounded when:
//   - that slope is negative (more calls and linear legs sold than bought);
//   - a short put has no cover: more put units sold than put units bought plus
//     linear units sold. A short linear leg gains what the put loses as the
//     price falls; what it loses as the price rises is the slope rule's to
//     judge, so a short put with a short future alone (a synthetic short call)
//     stays unbounded, while a reversal (adding a long call) is bounded. The
//     payoff at price 0 is finite, but a naked short put is not a
//     defined-risk structure.
func StructureBounds(legs []Leg) Bounds {
	var res Bounds
	for i, l := range legs {
		if !legUsable(l) {
			res.Unusable = append(res.Unusable, i)
		}
	}
	if len(res.Unusable) > 0 {
		return res
	}

	var (
		slope                          decimal.Decimal
		longPut, shortPut, shortLinear decimal.Decimal
		points                         = []decimal.Decimal{decimal.Zero}
	)
	for _, l := range legs {
		sign := decimal.FromInt(1)
		if !l.Long {
			sign = decimal.FromInt(-1)
		}
		switch l.Kind {
		case LegCall:
			slope = slope.Add(sign.Mul(l.Quantity))
			points = append(points, l.Strike)
		case LegPut:
			points = append(points, l.Strike)
			if l.Long {
				longPut = longPut.Add(l.Quantity)
			} else {
				shortPut = shortPut.Add(l.Quantity)
			}
		case LegLinear:
			slope = slope.Add(sign.Mul(l.Quantity))
			if !l.Long {
				shortLinear = shortLinear.Add(l.Quantity)
			}
		}
	}
	if slope.IsNegative() || shortPut.GreaterThan(longPut.Add(shortLinear)) {
		res.LossUnbounded = true
		return res
	}

	slices.SortFunc(points, decimal.Decimal.Cmp)
	points = slices.CompactFunc(points, decimal.Decimal.Equal)
	worst, best := extremes(legs, points, true)
	floor, _ := extremes(legs, points, false)
	res.Worst = worst
	res.Floor = floor
	res.MaxLoss = decimal.Max(decimal.Zero, worst.Neg())
	res.MaxProfit = decimal.Max(decimal.Zero, best)
	res.ProfitUnbounded = slope.IsPositive()
	return res
}

// extremes returns the lowest and highest payoff of legs over the candidate
// prices, with or without the premiums and entry prices.
func extremes(legs []Leg, points []decimal.Decimal, withPrices bool) (worst, best decimal.Decimal) {
	for i, s := range points {
		var v decimal.Decimal
		for _, l := range legs {
			sign := decimal.FromInt(1)
			if !l.Long {
				sign = decimal.FromInt(-1)
			}
			var value decimal.Decimal
			switch l.Kind {
			case LegCall:
				value = decimal.Max(decimal.Zero, s.Sub(l.Strike))
			case LegPut:
				value = decimal.Max(decimal.Zero, l.Strike.Sub(s))
			case LegLinear:
				value = s
			}
			if withPrices {
				value = value.Sub(l.Price)
			}
			v = v.Add(sign.Mul(l.Quantity).Mul(value))
		}
		if i == 0 || v.LessThan(worst) {
			worst = v
		}
		if i == 0 || v.GreaterThan(best) {
			best = v
		}
	}
	return worst, best
}

func legUsable(l Leg) bool {
	if !l.Quantity.IsPositive() || l.Price.IsNegative() {
		return false
	}
	switch l.Kind {
	case LegCall, LegPut:
		return l.Strike.IsPositive()
	case LegLinear:
		return true
	}
	return false
}

// NoMoreExposure reports whether a structure after an order is no riskier than
// before it, judged on what it leaves: removing a long hedge can raise the risk
// of a short that stays. Two defined structures compare by Floor, the lowest
// payoff ignoring premiums: buying back the short leg of a spread leaves the
// long call, whose floor is no lower, while selling the long leg of a credit
// spread leaves a naked short. An undefined structure that becomes defined is a
// reduction; a defined one that becomes undefined is never one; and one that
// stays undefined cannot be shown to be smaller, so it is not a reduction.
// Premium is a cost already paid or received, not exposure the structure keeps,
// so MaxLoss is not compared.
func NoMoreExposure(before, after RiskOf) bool {
	switch {
	case before.Defined && after.Defined:
		return !after.Floor.LessThan(before.Floor)
	case !before.Defined && after.Defined:
		return true
	}
	return false
}
