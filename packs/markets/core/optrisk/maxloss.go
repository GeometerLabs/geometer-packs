// From fairstake/trader/pkg/risk/maxloss.go, 5 Dec 2026; changes: package renamed to optrisk.

// Package optrisk holds pre-trade option and derivative structure risk
// arithmetic (worst-case payoff bounds, defined-risk eligibility policy, and
// exposure-reduction checks) that more than one path must agree on.
//
// Bounds is a structure's worst and best case at expiry. All functions in this
// package are pure standard-library calculations with no clock, filesystem, or
// network access.
package optrisk

import (
	"math"
	"slices"
	"time"
)

// Instrument is what a leg trades.
type Instrument string

const (
	Option Instrument = "option"
	Future Instrument = "future"
	Equity Instrument = "equity"
)

// Leg is one leg of a structure, in exchange units.
type Leg struct {
	Instrument Instrument
	// Call is true for a CE and false for a PE; options only.
	Call   bool
	Strike float64 // options only
	// Expiry is the contract's expiry as an IST calendar date (YYYY-MM-DD),
	// or "" when it is not known. Equity has none.
	Expiry string
	Long   bool
	// Units is the quantity the exchange receives: lots × lot size.
	Units int
	// Price is per unit: the premium for an option, the contract or share
	// price otherwise. It is only read when Priced is true.
	Price  float64
	Priced bool
}

// Result is a structure's worst and best case at its earliest expiry.
type Result struct {
	// MaxLoss is the largest loss in rupees, never negative, and MaxProfit
	// the largest gain. Both are only meaningful when Bounded; MaxProfit also
	// needs !ProfitUnbounded.
	MaxLoss   float64
	MaxProfit float64
	// Worst is the lowest payoff net of premiums, in rupees, not clamped:
	// negative is a loss (MaxLoss is max(0, -Worst)) and positive a gain the
	// structure keeps whatever the price does. Meaningful only when Bounded.
	Worst float64
	// LossUnbounded: the loss has no bound (see Bounds).
	LossUnbounded bool
	// ProfitUnbounded: the gain grows without limit as the price rises.
	ProfitUnbounded bool
	// Unpriceable lists the 0-based legs with no price, or without the
	// contract fields the payoff needs (a strike, a known instrument, a
	// positive quantity).
	Unpriceable []int
}

// Bounded reports whether MaxLoss is a usable figure.
func (r Result) Bounded() bool { return !r.LossUnbounded && len(r.Unpriceable) == 0 }

// PutDiscountRate is the annual rate at which a later-expiry long put's
// strike is discounted to value it at the earliest expiry (see Bounds). It is
// set above the 6.5% T-bill rate so the discount is never understated.
const PutDiscountRate = 0.08

// Bounds returns the most negative and most positive payoff of legs, net of
// premiums, at the earliest expiry among its options and futures.
//
// The payoff is piecewise linear in the underlying price with kinks only at
// strikes, so the worst case is found exactly at price 0, at each strike, and
// from the slope beyond the highest strike. The loss is unbounded when:
//   - that slope is negative (more calls and futures sold than bought);
//   - a short put has no cover: more put units sold than put units bought
//     plus future units sold. The payoff at price 0 is finite, but a naked
//     short put is not a defined-risk structure and the guard never treats
//     it as one. A short future covers a put because it gains what the put
//     loses as the price falls; what it loses as the price rises is the
//     slope rule's to judge, so a short put and a short future alone (a
//     synthetic short call) stay unbounded, and a reversal (adding a long
//     call) is bounded. A future covers a put only when its expiry is known:
//     nothing shows that one of unknown expiry outlives the put. A future
//     expiring before the put is itself the earliest expiry, and the put is
//     then a short expiring after it (below), so only a future expiring with
//     the put or later leaves it bounded;
//   - a short option expires after the earliest expiry. Nothing bounds what
//     it costs to buy back then.
//
// A long option that expires after the earliest expiry is valued at the
// lower bound of what it is worth then, and covers shorts like a
// same-expiry long:
//   - a call at its intrinsic value, max(0, S − K);
//   - a put at max(0, K·e^(−r·Δt) − S), with r = PutDiscountRate and Δt the
//     years between the two expiries: NSE options are European, so a deep
//     in-the-money put can trade below its intrinsic value, never below the
//     discounted strike less the price.
//
// So a long calendar is bounded at about its net debit (a put calendar adds
// the discount, which is largest with the price at 0) and a diagonal adds
// the strikes' gap. Futures and equity are linear in the price whatever
// their expiry. When no leg has a known expiry every option is taken to
// expire together; when some do, an option with an unknown expiry is treated
// as expiring later: a long one is worth nothing, a short one unbounded.
//
// The best case is taken the same way and reported only when the loss is
// bounded; it is unbounded when the slope beyond the highest strike is
// positive. Valuing later longs at their lower bound makes it a lower bound
// on the best case, which only ever raises a break-even probability.
func Bounds(legs []Leg) Result {
	var res Result
	earliest := ""
	for i, l := range legs {
		if !legUsable(l) {
			res.Unpriceable = append(res.Unpriceable, i)
		}
		if (l.Instrument == Option || l.Instrument == Future) && l.Expiry != "" && (earliest == "" || l.Expiry < earliest) {
			earliest = l.Expiry
		}
	}

	var (
		slope            float64 // ₹ per ₹1 rise in the price, beyond the highest strike
		longPut, shortPt int
		shortFut         int // future units sold with a known expiry: put cover (see above)
		points           = []float64{0}
		options          []valuedOption
		linear           []Leg // futures and equity
		fixed            float64
	)
	for _, l := range legs {
		units := float64(l.Units)
		sign := 1.0
		if !l.Long {
			sign = -1
		}
		switch l.Instrument {
		case Option:
			later := earliest != "" && l.Expiry != earliest
			if later && !l.Long {
				res.LossUnbounded = true
				continue
			}
			fixed -= sign * l.Price * units
			strike := l.Strike
			if later {
				years, ok := yearsBetween(earliest, l.Expiry)
				if !ok {
					continue // unknown expiry: worth nothing, premium lost
				}
				if !l.Call {
					strike *= math.Exp(-PutDiscountRate * years)
				}
			}
			options = append(options, valuedOption{call: l.Call, strike: strike, units: sign * units})
			points = append(points, strike)
			switch {
			case l.Call:
				slope += sign * units
			case l.Long:
				longPut += l.Units
			default:
				shortPt += l.Units
			}
		case Future, Equity:
			fixed -= sign * l.Price * units
			linear = append(linear, l)
			slope += sign * units
			if l.Instrument == Future && !l.Long && l.Expiry != "" {
				shortFut += l.Units
			}
		}
	}
	if slope < 0 || shortPt > longPut+shortFut {
		res.LossUnbounded = true
	}
	if !res.Bounded() {
		return res
	}

	worst, best := math.Inf(1), math.Inf(-1)
	for _, s := range slices.Compact(slices.Sorted(slices.Values(points))) {
		v := fixed
		for _, o := range options {
			value := math.Max(0, o.strike-s)
			if o.call {
				value = math.Max(0, s-o.strike)
			}
			v += o.units * value
		}
		for _, l := range linear {
			v += signed(l) * s * float64(l.Units)
		}
		worst = math.Min(worst, v)
		best = math.Max(best, v)
	}
	if math.IsNaN(worst) || math.IsInf(worst, 0) || math.IsNaN(best) || math.IsInf(best, 0) {
		res.LossUnbounded = true
		return res
	}
	res.Worst = worst
	res.MaxLoss = math.Max(0, -worst)
	res.MaxProfit = math.Max(0, best)
	res.ProfitUnbounded = slope > 0
	return res
}

// valuedOption is an option's value at the earliest expiry: its intrinsic
// value against strike (a later put's strike already discounted), times
// signed units.
type valuedOption struct {
	call   bool
	strike float64
	units  float64
}

// yearsBetween is the time from one expiry date to a later one, in years of
// 365 days.
func yearsBetween(from, to string) (float64, bool) {
	a, err1 := time.Parse(time.DateOnly, from)
	b, err2 := time.Parse(time.DateOnly, to)
	if err1 != nil || err2 != nil || b.Before(a) {
		return 0, false
	}
	return b.Sub(a).Hours() / 24 / 365, true
}

func signed(l Leg) float64 {
	if l.Long {
		return 1
	}
	return -1
}

func legUsable(l Leg) bool {
	if !l.Priced || l.Units <= 0 || l.Price < 0 || math.IsNaN(l.Price) || math.IsInf(l.Price, 0) {
		return false
	}
	switch l.Instrument {
	case Option:
		return !math.IsNaN(l.Strike) && !math.IsInf(l.Strike, 0) && l.Strike > 0
	case Future, Equity:
		return true
	}
	return false
}
