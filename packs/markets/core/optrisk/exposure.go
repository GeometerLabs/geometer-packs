// From fairstake/trader/pkg/risk/exposure.go, 5 Dec 2026; changes: package renamed to optrisk.

package optrisk

// NoMoreExposure reports whether the positions in after are no riskier than
// those in before, both being the legs of one underlying at the same moment
// (a book before and after a reducing order, or a structure before and after
// a partial close). It is the test of a reduction that is judged on what it
// leaves: removing a long hedge can raise the risk of a short that stays.
//
// It reads contracts and quantities only: no quote, no premium, so it can be
// asked through a feed or broker outage. Every leg is valued at no premium,
// the payoff at expiry alone, because the premium of a leg being closed is a
// cost already paid or received, not exposure the structure keeps.
//
//   - Both bounded (Bounds): after may not have a lower worst payoff than
//     before. Buying back the short leg of a spread leaves the long call
//     (worst 0, from the spread's -width): fine. Selling a long strangle leg
//     leaves the other (worst 0, from 0): fine.
//   - Bounded before, not after: never. Selling the long call of a credit
//     spread, or buying back the future that covers a put sold, leaves a
//     naked short.
//   - Not bounded before (a legacy or share-covered book): after may not
//     have more uncovered upside units (calls and futures sold beyond those
//     bought) or more uncovered put units (puts sold beyond the puts bought
//     and futures sold with a known expiry).
//   - Not bounded after but bounded before is the second case; bounded after
//     and not before is a reduction.
//
// Legs with no units are flat and are skipped.
func NoMoreExposure(before, after []Leg) bool {
	b, a := shape(before), shape(after)
	switch {
	case b.Bounded() && a.Bounded():
		return a.Worst >= b.Worst-1e-9
	case b.Bounded():
		return false
	case a.Bounded():
		return true
	}
	return upsideDeficit(after) <= upsideDeficit(before) && putDeficit(after) <= putDeficit(before)
}

// shape is Bounds on legs valued at no premium.
func shape(legs []Leg) Result {
	flat := make([]Leg, 0, len(legs))
	for _, l := range legs {
		if l.Units == 0 {
			continue
		}
		l.Price, l.Priced = 0, true
		flat = append(flat, l)
	}
	return Bounds(flat)
}

// upsideDeficit is the units by which calls and futures sold exceed those
// bought (shares count as bought): the payoff falls by this much per rupee
// of rise beyond the highest strike.
func upsideDeficit(legs []Leg) int {
	slope := 0
	for _, l := range legs {
		if l.Instrument == Option && !l.Call {
			continue
		}
		if l.Long {
			slope += l.Units
		} else {
			slope -= l.Units
		}
	}
	return max(0, -slope)
}

// putDeficit is the units of puts sold beyond the puts bought and the
// futures sold with a known expiry (nakedShortPut's count).
func putDeficit(legs []Leg) int {
	cover, short := 0, 0
	for _, l := range legs {
		switch {
		case l.Instrument == Option && !l.Call && l.Long, l.Instrument == Future && !l.Long && l.Expiry != "":
			cover += l.Units
		case l.Instrument == Option && !l.Call:
			short += l.Units
		}
	}
	return max(0, short-cover)
}
