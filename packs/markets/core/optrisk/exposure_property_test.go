// From fairstake/trader/pkg/risk/exposure_property_test.go, 5 Dec 2026; changes: package renamed to optrisk.

package optrisk

import (
	"math"
	"math/rand"
	"testing"
)

type inst struct {
	kind   int // 0 call 1 put 2 future 3 equity
	strike float64
}

func payoff(book map[inst]int, s float64) float64 {
	v := 0.0
	for k, q := range book {
		var p float64
		switch k.kind {
		case 0:
			p = math.Max(0, s-k.strike)
		case 1:
			p = math.Max(0, k.strike-s)
		default:
			p = s
		}
		v += float64(q) * p
	}
	return v
}

func legsOf(book map[inst]int) []Leg {
	var out []Leg
	for k, q := range book {
		if q == 0 {
			continue
		}
		l := Leg{Long: q > 0, Units: max(q, -q), Priced: true}
		switch k.kind {
		case 0:
			l.Instrument, l.Call, l.Strike, l.Expiry = Option, true, k.strike, "2026-11-27"
		case 1:
			l.Instrument, l.Strike, l.Expiry = Option, k.strike, "2026-11-27"
		case 2:
			l.Instrument, l.Expiry = Future, "2026-11-27"
		default:
			l.Instrument = Equity
		}
		out = append(out, l)
	}
	return out
}

// noMoreProp: if NoMoreExposure(before, after) is true for a book after an order that strictly
// reduces every contract it trades, the worst payoff on a dense grid must not fall and the
// slope beyond the top strike must not get more negative.
func shapeOf(l []Leg) Result { return shape(l) }

// TestNoMoreExposureNeverWorsensABoundedBook: 200k random books and strictly
// reducing orders; when the book before is bounded and NoMoreExposure says the
// order leaves no more exposure, an independent dense payoff grid must agree
// (worst payoff no lower, slope beyond the top strike no more negative).
// Books that are already unbounded are judged by unit deficits only, by design.
func TestNoMoreExposureNeverWorsensABoundedBook(t *testing.T) { noMoreProp(t, "bounded") }

func noMoreProp(t *testing.T, mode string) {
	rng := rand.New(rand.NewSource(7))
	insts := []inst{{0, 90}, {0, 100}, {0, 110}, {1, 90}, {1, 100}, {1, 110}, {2, 0}, {3, 0}}
	grid := make([]float64, 0, 400)
	for s := 0.0; s <= 300; s += 1 {
		grid = append(grid, s)
	}
	worst := func(b map[inst]int) float64 {
		w := math.Inf(1)
		for _, s := range grid {
			w = math.Min(w, payoff(b, s))
		}
		return w
	}
	slope := func(b map[inst]int) float64 { return payoff(b, 2e6) - payoff(b, 1e6) }
	bad := 0
	for i := 0; i < 200000; i++ {
		before, after := map[inst]int{}, map[inst]int{}
		for _, k := range insts {
			if rng.Intn(3) == 0 {
				continue
			}
			q := rng.Intn(7) - 3
			before[k], after[k] = q, q
		}
		any := false
		for k, q := range before {
			if q == 0 || rng.Intn(2) == 0 {
				continue
			}
			d := 1 + rng.Intn(max(q, -q))
			if q > 0 {
				d = -d
			}
			after[k] = q + d
			any = true
		}
		if !any {
			continue
		}
		if !NoMoreExposure(legsOf(before), legsOf(after)) {
			continue
		}
		if mode == "bounded" && !shapeOf(legsOf(before)).Bounded() {
			continue
		}

		wb, wa := worst(before), worst(after)
		sb, sa := slope(before), slope(after)
		if wa < wb-1e-6 || sa < math.Min(sb, 0)-1e-6 {
			bad++
			if bad <= 5 {
				t.Errorf("NoMoreExposure true but worse: before=%v after=%v worst %v->%v slope %v->%v", before, after, wb, wa, sb, sa)
			}
		}
	}
	t.Logf("violations: %d", bad)
}
