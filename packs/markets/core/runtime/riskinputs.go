// From dedun/core/runtime/riskinputs.go, 5 Dec 2026; changes: module path renamed; removed peg, collateral, and liquidation-distance helpers.

package runtime

import (
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/risk"
)

// This file computes the State inputs of the gate's upgrade controls (ADR
// 0019) from the book, the market view and the optional Config fields. Each
// is pure over what the engine has seen, so a replay computes the same.

// since returns the times after now − window, later ones included, as
// orders.recent does for send times.
func since(times []time.Time, now time.Time, window time.Duration) []time.Time {
	cutoff := now.Add(-window)
	var out []time.Time
	for _, t := range times {
		if t.After(cutoff) {
			out = append(out, t)
		}
	}
	return out
}

// bps is |a − b| ÷ b in basis points, rounded up to six places so a value
// over a limit is never shown on it; zero when b is not positive.
func bps(a, b decimal.Decimal) decimal.Decimal {
	if !b.IsPositive() {
		return decimal.Zero
	}
	q, err := a.Sub(b).Abs().Mul(decimal.FromInt(10000)).Quo(b, 6, decimal.ToPositiveInf)
	if err != nil {
		return decimal.Zero
	}
	return q
}

// markDivergence measures an instrument's mark against its independent
// references (T5): the venue's index for it (Config.IndexOf, else its
// Underlying) when that index was seen within maxAge, and the driver's
// Reference, such as a cross-venue median. It returns the largest divergence
// in basis points of the reference and the reference's name, zero when
// nothing is known. An option's mark is a premium and has no such reference.
func (e *Engine) markDivergence(spec instrument.Spec, mark decimal.Decimal, maxAge time.Duration) (decimal.Decimal, string) {
	if spec.Kind == instrument.Option || !mark.IsPositive() {
		return decimal.Zero, ""
	}
	worst, name := decimal.Zero, ""
	consider := func(ref decimal.Decimal, label string) {
		if d := bps(mark, ref); d.GreaterThan(worst) {
			worst, name = d, label
		}
	}
	index := e.cfg.IndexOf[spec.ID]
	if index == "" {
		index = spec.Underlying
	}
	if index != "" {
		if p, at, ok := e.market.IndexAt(index); ok && p.IsPositive() && e.market.Now().Sub(at).Abs() <= maxAge {
			consider(p, "the index "+index)
		}
	}
	if e.cfg.Reference != nil {
		if p, label, ok := e.cfg.Reference(spec.ID); ok && p.IsPositive() {
			consider(p, label)
		}
	}
	return worst, name
}

// sizeScale is the factor the runtime applies to a decision's targets: the
// strategy's drawdown tier (risk.AllocationScale) times the account's
// drawdown cushion (risk.CushionScale), so the strategy trades the smaller
// allocation the tiers leave it. It is 1 while equity is unknown and when
// the controls are off. The decision records the strategy's own targets;
// only the orders toward them shrink, so a warm-up decides exactly as the
// journal says.
func (e *Engine) sizeScale() decimal.Decimal {
	one := decimal.FromInt(1)
	if !e.equityOK {
		return one
	}
	l := e.cfg.Gate.Limits()
	hw := decimal.Max(e.highWater, e.equity)
	f := risk.AllocationScale(l, risk.StrategyState{Equity: e.equity, HighWater: hw})
	return f.Mul(risk.CushionScale(l, risk.AccountState{Equity: e.equity, HighWater: hw}))
}
