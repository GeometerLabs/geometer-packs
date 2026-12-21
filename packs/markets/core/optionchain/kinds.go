// From dedun/core/optionchain/kinds.go, 6 Dec 2026; changes: module path renamed.

package optionchain

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/instrument"
)

// Anchor says which strike target a leg sits at.
type Anchor uint8

// Anchors.
const (
	// AtMoney is the listed strike nearest the underlying's price, shared by
	// every leg anchored there.
	AtMoney Anchor = iota
	// AtShort is the strike of the request's Short target.
	AtShort
	// AtLong is the strike of the request's Long target.
	AtLong
)

// LegSpec is one row of a kind: a leg of the structure, in the order the
// structure lists its legs.
type LegSpec struct {
	Right instrument.Right
	// Sign is +1 for a long leg and -1 for a short one, and Qty its size in
	// units of the structure (a butterfly's body is two).
	Sign, Qty int
	At        Anchor
	// Upper puts the leg on the call side of the money: the target is
	// mirrored, so a delta d means the strike where an out-of-the-money call
	// has delta d, and a moneyness m means the strike at 2-m times the
	// underlying. A leg that is not Upper sits below the money, at the strike
	// of a put with delta d (a call there has delta 1-d) and at m times the
	// underlying. A leg at the money ignores it.
	Upper bool
}

// Kind is one structure kind: a row per leg, and whether the structure takes
// a credit or pays a debit. Everything that depends on the kind -- which
// strike targets it needs, their ordering, the contracts chosen, the premium
// it must have and its maximum loss -- is read from these rows, so a kind is
// data and not a code path.
type Kind struct {
	Name string
	// Credit is true for a structure that must take a net credit at the bid
	// and ask, and false for one that must pay a net debit.
	Credit bool
	Legs   []LegSpec
}

// Uses reports whether any leg sits at the anchor.
func (k Kind) Uses(a Anchor) bool {
	for _, l := range k.Legs {
		if l.At == a {
			return true
		}
	}
	return false
}

// UsesShort reports whether the kind takes a Short target.
func (k Kind) UsesShort() bool { return k.Uses(AtShort) }

// UsesLong reports whether the kind takes a Long target.
func (k Kind) UsesLong() bool { return k.Uses(AtLong) }

// TwoSided reports whether the kind has strikes on both sides of the money
// that are chosen by a target: a second choice for its author, which the
// complexity measure counts.
func (k Kind) TwoSided() bool {
	var below, above bool
	for _, l := range k.Legs {
		if l.At == AtMoney {
			continue
		}
		if l.Upper {
			above = true
		} else {
			below = true
		}
	}
	return below && above
}

// LongNearer reports whether the Long target must be nearer the money than the
// Short one: a debit spread buys the near strike and sells the far one, and a
// credit spread does the reverse. It means nothing for a kind that does not
// use both targets.
func (k Kind) LongNearer() bool { return !k.Credit }

// Structure kinds.
const (
	// PutSpread is a short put and a long put at a lower strike: a credit
	// spread that wins when the underlying stays above the short strike.
	PutSpread = "put_spread"
	// IronCondor is a put spread and a call spread around the underlying: a
	// short put and a long lower put, a short call and a long higher call.
	IronCondor = "iron_condor"
	// CallSpread is a short call and a long call at a higher strike: the
	// mirror of PutSpread.
	CallSpread = "call_spread"
	// BullCallSpread is a long call and a short call at a higher strike: a
	// debit spread that wins when the underlying rises.
	BullCallSpread = "bull_call_spread"
	// BearPutSpread is a long put and a short put at a lower strike: a debit
	// spread that wins when the underlying falls.
	BearPutSpread = "bear_put_spread"
	// IronButterfly is a short put and a short call at the money with a long
	// put below and a long call above: a credit structure that wins when the
	// underlying stays put.
	IronButterfly = "iron_butterfly"
	// Butterfly is a long call below the money, two short calls at the money
	// and a long call above: a debit structure that wins when the underlying
	// stays put.
	Butterfly = "butterfly"
	// LongStraddle is a long call and a long put at the money.
	LongStraddle = "long_straddle"
	// LongStrangle is a long put below the money and a long call above.
	LongStrangle = "long_strangle"
)

// kinds is the table. The order of the rows of a kind is the order of the legs
// of the structures chosen.
var kinds = []Kind{
	{PutSpread, true, []LegSpec{
		{instrument.Put, -1, 1, AtShort, false}, {instrument.Put, +1, 1, AtLong, false}}},
	{IronCondor, true, []LegSpec{
		{instrument.Put, -1, 1, AtShort, false}, {instrument.Put, +1, 1, AtLong, false},
		{instrument.Call, -1, 1, AtShort, true}, {instrument.Call, +1, 1, AtLong, true}}},
	{CallSpread, true, []LegSpec{
		{instrument.Call, -1, 1, AtShort, true}, {instrument.Call, +1, 1, AtLong, true}}},
	{BullCallSpread, false, []LegSpec{
		{instrument.Call, +1, 1, AtLong, true}, {instrument.Call, -1, 1, AtShort, true}}},
	{BearPutSpread, false, []LegSpec{
		{instrument.Put, +1, 1, AtLong, false}, {instrument.Put, -1, 1, AtShort, false}}},
	{IronButterfly, true, []LegSpec{
		{instrument.Put, -1, 1, AtMoney, false}, {instrument.Call, -1, 1, AtMoney, false},
		{instrument.Put, +1, 1, AtLong, false}, {instrument.Call, +1, 1, AtLong, true}}},
	{Butterfly, false, []LegSpec{
		{instrument.Call, +1, 1, AtLong, false}, {instrument.Call, -1, 2, AtMoney, false},
		{instrument.Call, +1, 1, AtLong, true}}},
	{LongStraddle, false, []LegSpec{
		{instrument.Call, +1, 1, AtMoney, false}, {instrument.Put, +1, 1, AtMoney, false}}},
	{LongStrangle, false, []LegSpec{
		{instrument.Put, +1, 1, AtLong, false}, {instrument.Call, +1, 1, AtLong, true}}},
}

// Lookup returns the kind of the name.
func Lookup(name string) (Kind, bool) {
	for _, k := range kinds {
		if k.Name == name {
			return k, true
		}
	}
	return Kind{}, false
}

// Kinds lists the kind names, in table order.
func Kinds() []string {
	out := make([]string, len(kinds))
	for i, k := range kinds {
		out[i] = k.Name
	}
	return out
}

// Nearer reports whether target a is nearer the money than b: a larger delta,
// or a moneyness closer to 1. Both must be given the same way.
func Nearer(a, b Target) bool {
	if a.Moneyness > 0 {
		return a.Moneyness > b.Moneyness
	}
	return a.Delta > b.Delta
}

// check reports why the request's targets do not fit the kind, or "".
func (k Kind) check(req Request) string {
	set := func(t Target) bool { return t.Delta != 0 || t.Moneyness != 0 }
	for _, a := range []struct {
		name string
		used bool
		t    Target
	}{{"short", k.UsesShort(), req.Short}, {"long", k.UsesLong(), req.Long}} {
		switch {
		case a.used && !set(a.t):
			return fmt.Sprintf("a %s needs a %s strike target", k.Name, a.name)
		case !a.used && set(a.t):
			return fmt.Sprintf("a %s takes no %s strike target", k.Name, a.name)
		case a.used && a.t.Delta != 0 && a.t.Moneyness != 0:
			return fmt.Sprintf("the %s strike target is both a delta and a moneyness", a.name)
		}
	}
	if k.UsesShort() && k.UsesLong() {
		if (req.Short.Delta != 0) != (req.Long.Delta != 0) {
			return "the short and long targets are not both deltas or both moneyness"
		}
		if k.LongNearer() != Nearer(req.Long, req.Short) || req.Long == req.Short {
			if k.LongNearer() {
				return fmt.Sprintf("a %s buys the strike nearer the money: the long target must be nearer than the short one", k.Name)
			}
			return fmt.Sprintf("a %s buys the strike further out of the money: the long target must be further than the short one", k.Name)
		}
	}
	return ""
}
