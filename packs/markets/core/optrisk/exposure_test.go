// From fairstake/trader/pkg/risk/exposure_test.go, 5 Dec 2026; changes: package renamed to optrisk.

package optrisk

import "testing"

// Worked by hand. A 25000/25100 call credit spread is short one 25000 call
// and long one 25100 call: its loss is bounded by the long call. Payoff at
// expiry for the short alone falls without limit as the price rises.
func TestNoMoreExposure(t *testing.T) {
	const e1, e2 = "2026-10-27", "2026-11-24"
	opt := func(call bool, strike float64, long bool, units int, expiry string) Leg {
		return Leg{Instrument: Option, Call: call, Strike: strike, Long: long, Units: units, Expiry: expiry}
	}
	fut := func(long bool, units int, expiry string) Leg {
		return Leg{Instrument: Future, Long: long, Units: units, Expiry: expiry}
	}
	short25000, long25100 := opt(true, 25000, false, 75, e1), opt(true, 25100, true, 75, e1)
	shortPut, longPut := opt(false, 24900, false, 75, e1), opt(false, 24800, true, 75, e1)
	cases := []struct {
		name          string
		before, after []Leg
		want          bool
	}{
		{"buy back the short call of a credit spread", []Leg{short25000, long25100}, []Leg{long25100}, true},
		{"sell the long call of a credit spread", []Leg{short25000, long25100}, []Leg{short25000}, false},
		{"close half of each leg", []Leg{short25000, long25100},
			[]Leg{opt(true, 25000, false, 37, e1), opt(true, 25100, true, 37, e1)}, true},
		{"close half the long only", []Leg{short25000, long25100},
			[]Leg{short25000, opt(true, 25100, true, 37, e1)}, false},
		{"close half the short only", []Leg{short25000, long25100},
			[]Leg{opt(true, 25000, false, 37, e1), long25100}, true},
		{"sell the long put of a put spread", []Leg{shortPut, longPut}, []Leg{shortPut}, false},
		{"close the long call that is not bounding anything", []Leg{long25100, opt(true, 25200, true, 75, e1)},
			[]Leg{long25100}, true},
		// A reversal: short put + short future + long call is bounded (the
		// future covers the put, the call bounds the future). Without the
		// future the put is naked.
		{"buy back the future that covers a put", []Leg{shortPut, fut(false, 75, e1), long25100},
			[]Leg{shortPut, long25100}, false},
		{"move the long to an earlier expiry than the short it bounds",
			[]Leg{opt(true, 25000, false, 75, e2), opt(true, 25100, true, 75, e2)},
			[]Leg{opt(true, 25000, false, 75, e2), opt(true, 25100, true, 75, e1)}, false},
		// Legacy book, unbounded: two 25000 calls sold, one 25100 call bought.
		{"unbounded book: sell its only long", []Leg{opt(true, 25000, false, 150, e1), long25100},
			[]Leg{opt(true, 25000, false, 150, e1)}, false},
		{"unbounded book: buy back one short, still one naked", []Leg{opt(true, 25000, false, 150, e1), long25100},
			[]Leg{opt(true, 25000, false, 75, e1), long25100}, true},
		{"unbounded book: buy back both shorts", []Leg{opt(true, 25000, false, 150, e1), long25100}, []Leg{long25100}, true},
		// Bounded to bounded, worked by hand. Long 25000 / short 25100 call
		// debit spread: payoff 0 below 25000, S-25000 between, 100 above,
		// worst 0. Buying back the short leaves a long call: worst 0, same.
		{"debit spread: buy back the short", []Leg{opt(true, 25000, true, 75, e1), opt(true, 25100, false, 75, e1)},
			[]Leg{opt(true, 25000, true, 75, e1)}, true},
		{"debit spread: sell the long", []Leg{opt(true, 25000, true, 75, e1), opt(true, 25100, false, 75, e1)},
			[]Leg{opt(true, 25100, false, 75, e1)}, false},
		{"everything closed", []Leg{short25000, long25100}, nil, true},
		{"flat legs are skipped", []Leg{short25000, long25100},
			[]Leg{opt(true, 25000, false, 0, e1), long25100}, true},
	}
	for _, c := range cases {
		if got := NoMoreExposure(c.before, c.after); got != c.want {
			t.Errorf("%s: NoMoreExposure = %v, want %v", c.name, got, c.want)
		}
	}
}
