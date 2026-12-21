// From dedun/core/runtime/optionrisk.go, 5 Dec 2026; changes: module path renamed.

package runtime

import (
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/risk"
)

// The risk gate never infers cover for a short option: the caller supplies the
// structure the order belongs to (risk.State.Structure). The engine supplies
// it for every order on an option, one structure per expiry of an underlying's
// series, as the legs the strategy's targets are moving toward:
//
//   - Before is the structure the book holds now;
//   - After is the structure of the targets: for each option of the expiry,
//     the position the latest decision asks for, or, for an option no target
//     names, the position held.
//
// Judging After by the targets rather than by the one order is what lets the
// legs of one decision be sent together. They are sent at the same instant,
// before any of them fills, so the order that sells the short put of a spread
// is checked while the long put that covers it is still an order; the engine
// withdraws the whole decision when any of its legs is refused (atomic), so a
// short is not left uncovered by a refusal. A leg the venue then fails to fill
// is not covered by this check; the simulated venue reports such a leg as an
// expiry of the order and the reconciliation shows the position.
//
// The payoff is judged in the strike asset (USD for Deribit's BTC options),
// where a spread's loss is bounded. An inverse option's payoff in its settle
// asset is the intrinsic value over the settlement price, which is not
// piecewise linear in the price, so the gate's StructureBounds is applied to
// the intrinsic values with premiums converted at the index, and the result is
// converted to the reporting asset at the index now (RiskOf's MaxLoss and
// Floor are then the USD figures at today's price). A spread's loss in the
// settle asset grows as the price falls, without a bound at price zero; the
// bound is a bound in the strike asset.

// optionStructure builds the structure an order on spec belongs to, and the
// maximum loss of the strategy's structures in other expiries. It returns nil
// when a leg cannot be priced, which the gate treats as no structure supplied.
func (e *Engine) optionStructure(spec instrument.Spec) (*risk.OptionStructure, decimal.Decimal, bool) {
	index, ok := e.market.Index(spec.Underlying)
	if !ok || !index.IsPositive() {
		return nil, decimal.Zero, false
	}
	// The value of one unit of the strike asset in the reporting asset, and
	// the premium's conversion to the strike asset.
	strikeRate, ok := e.price(spec.StrikeAsset)
	if !ok {
		return nil, decimal.Zero, false
	}
	seriesOf := func(t instrument.Terms) instrument.ID { return instrument.Series{Terms: t}.CanonicalID() }
	series := seriesOf(spec.Terms)

	type slot struct{ before, after []risk.Leg }
	byExpiry := map[time.Time]*slot{}
	priced := true
	leg := func(o instrument.Spec, size decimal.Decimal) (risk.Leg, bool) {
		mark, ok := e.market.Mark(o.ID)
		if !ok {
			return risk.Leg{}, false
		}
		multiplier, _ := o.Multiplier()
		price := mark
		if o.ContractType == instrument.Inverse {
			price = mark.Mul(index) // premium is in the settle asset; the payoff in the strike asset
		}
		kind := risk.LegCall
		if o.Right == instrument.Put {
			kind = risk.LegPut
		}
		return risk.Leg{Kind: kind, Strike: o.Strike, Long: size.IsPositive(), Quantity: size.Abs().Mul(multiplier), Price: price}, true
	}
	slotOf := func(t time.Time) *slot {
		s, ok := byExpiry[t]
		if !ok {
			s = &slot{}
			byExpiry[t] = s
		}
		return s
	}
	specs := map[instrument.ID]instrument.Spec{}
	add := func(o instrument.Spec) { specs[o.ID] = o }
	for _, h := range e.book.Holdings() {
		if !h.Flat() && h.Spec.Kind == instrument.Option && seriesOf(h.Spec.Terms) == series {
			add(h.Spec)
		}
	}
	for id := range e.targets {
		if d, ok := instrument.SplitDated(id); ok && d.Kind == instrument.Option && d.Series == series {
			if o, err := e.cfg.Specs(id, e.market.Now()); err == nil {
				add(o)
			}
		}
	}
	ids := make([]instrument.ID, 0, len(specs))
	for id := range specs {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		o := specs[id]
		held := e.book.Position(id)
		wanted := held
		if t, ok := e.targets[id]; ok {
			wanted = t
		}
		if !held.IsZero() {
			l, ok := leg(o, held)
			priced = priced && ok
			s := slotOf(o.Expiry)
			s.before = append(s.before, l)
		}
		if !wanted.IsZero() {
			l, ok := leg(o, wanted)
			priced = priced && ok
			s := slotOf(o.Expiry)
			s.after = append(s.after, l)
		}
	}
	if !priced {
		return nil, decimal.Zero, false
	}
	// Bounds are in the strike asset; one unit of it is worth strikeRate in the
	// reporting asset.
	riskOf := func(legs []risk.Leg) risk.RiskOf {
		if len(legs) == 0 {
			return risk.RiskOf{Defined: true}
		}
		return risk.StructureBounds(legs).Risk(strikeRate)
	}
	var others decimal.Decimal
	var mine *risk.OptionStructure
	for expiry, s := range byExpiry {
		before, after := riskOf(s.before), riskOf(s.after)
		if expiry.Equal(spec.Expiry) {
			mine = &risk.OptionStructure{Before: before, After: after}
			continue
		}
		if before.Defined {
			others = others.Add(before.MaxLoss)
		}
	}
	if mine == nil {
		return nil, others, false
	}
	return mine, others, true
}
