// From dedun/core/sim/fill/queue_internal_test.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
)

func dec(s string) decimal.Decimal { return decimal.MustParse(s) }

func decs(ss ...string) []decimal.Decimal {
	out := make([]decimal.Decimal, len(ss))
	for i, s := range ss {
		out[i] = dec(s)
	}
	return out
}

// hftFront is hftbacktest's ProbQueueModel update of the volume ahead of one
// order (models/queue.rs, depth()):
//
//	prob      = f(back) / (f(back) + f(front))
//	est_front = front - (1 - prob) × chg + min(back - prob × chg, 0)
//
// computed here in exact rationals for a power function, as the reference
// the decimal split must match.
func hftFront(t *testing.T, front, back, chg decimal.Decimal, power int) decimal.Decimal {
	t.Helper()
	m := QueueModel{Rule: CancelPower, Power: power}
	fb, ff := m.weight(back), m.weight(front)
	prob, err := fb.Quo(fb.Add(ff), 40, decimal.ToNearestEven)
	if err != nil {
		t.Fatal(err)
	}
	est := front.Sub(decimal.FromInt(1).Sub(prob).Mul(chg))
	if over := back.Sub(prob.Mul(chg)); over.IsNegative() {
		est = est.Add(over)
	}
	return est
}

func TestSplitMatchesTheHftbacktestUpdate(t *testing.T) {
	cases := []struct {
		front, back, chg string
		power            int
	}{
		{"5", "1", "3", 1},     // pro rata: 2.5 ahead, 0.5 behind
		{"3", "1", "2", 2},     // 9:1 weights: 1.8 ahead
		{"1", "10", "10.5", 2}, // the back run overflows into the front
		{"4", "4", "6", 3},
		{"0.7", "2.6", "1.3", 1},
	}
	for _, c := range cases {
		m := QueueModel{Rule: CancelPower, Power: c.power}
		got, err := m.split(decs(c.front, c.back), dec(c.chg), decimal.Zero)
		if err != nil {
			t.Fatal(err)
		}
		front := dec(c.front).Sub(got[0])
		want := hftFront(t, dec(c.front), dec(c.back), dec(c.chg), c.power)
		if diff := front.Sub(want).Abs(); diff.GreaterThan(dec("0.0000000000000000000000001")) {
			t.Errorf("front %s back %s cut %s power %d: front left %s, hftbacktest %s", c.front, c.back, c.chg, c.power, front, want)
		}
		if sum := got[0].Add(got[1]); !sum.Equal(dec(c.chg)) {
			t.Errorf("shares %v sum to %s, want %s", got, sum, c.chg)
		}
	}
}

func TestSplitRoundsToTheStepAndKeepsOrdersBack(t *testing.T) {
	cases := []struct {
		name  string
		sizes []string
		cut   string
		want  []string
	}{
		// 4 over three equal runs is 1.33 each: the front two take 1, the
		// back-most takes the residue 2.
		{"residue to the back", []string{"5", "5", "5"}, "4", []string{"1", "1", "2"}},
		// 5 over 3, 2, 1 is 2.5, 1.67, 0.83: rounded 2 and 1, and the back
		// run (1) cannot hold the residue 2, so 1 moves to the run in front.
		{"residue overflow", []string{"3", "2", "1"}, "5", []string{"2", "2", "1"}},
		{"whole queue", []string{"3", "2"}, "5", []string{"3", "2"}},
		{"empty run skipped", []string{"0", "4"}, "3", []string{"0", "3"}},
	}
	m := QueueModel{Rule: CancelPower, Power: 1}
	for _, c := range cases {
		got, err := m.split(decs(c.sizes...), dec(c.cut), dec("1"))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		for i := range got {
			if !got[i].Equal(dec(c.want[i])) {
				t.Errorf("%s: shares %v, want %v", c.name, got, c.want)
				break
			}
		}
	}
}

// TestSplitInvariants checks, over a grid of queues, that a split sums to the
// cut, never takes more than a run holds, never goes negative and stays on
// the quantity grid.
func TestSplitInvariants(t *testing.T) {
	step := dec("0.001")
	sizes := []string{"0", "0.001", "0.37", "1", "2.5", "13.004"}
	for _, model := range []QueueModel{{Rule: CancelPower, Power: 1}, {Rule: CancelPower, Power: 2}, {Rule: CancelPower, Power: 4}} {
		for _, a := range sizes {
			for _, b := range sizes {
				for _, c := range sizes {
					runs := decs(a, b, c)
					total := runs[0].Add(runs[1]).Add(runs[2])
					for _, frac := range []string{"0.001", "0.25", "0.5", "0.999", "1"} {
						cut, _ := total.Mul(dec(frac)).RoundToStep(step, decimal.ToZero)
						if !cut.IsPositive() {
							continue
						}
						got, err := model.split(runs, cut, step)
						if err != nil {
							t.Fatalf("%s %v cut %s: %v", model, runs, cut, err)
						}
						sum := decimal.Zero
						for i, s := range got {
							if s.IsNegative() || s.GreaterThan(runs[i]) || !s.IsMultipleOf(step) {
								t.Fatalf("%s %v cut %s: share %d = %s", model, runs, cut, i, s)
							}
							sum = sum.Add(s)
						}
						if !sum.Equal(cut) {
							t.Fatalf("%s %v cut %s: shares %v sum to %s", model, runs, cut, got, sum)
						}
					}
				}
			}
		}
	}
}

func TestQueueModelValidate(t *testing.T) {
	for _, ok := range []QueueModel{{}, {Rule: CancelBack}, {Rule: CancelPower, Power: 1}, {Rule: CancelPower, Power: MaxQueuePower}} {
		if err := ok.Validate(); err != nil {
			t.Errorf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []QueueModel{{Rule: CancelBack, Power: 2}, {Rule: CancelPower}, {Rule: CancelPower, Power: MaxQueuePower + 1}, {Rule: "front"}} {
		if err := bad.Validate(); err == nil {
			t.Errorf("%+v validated", bad)
		}
	}
	if (QueueModel{}).String() != "back" || (QueueModel{Rule: CancelPower, Power: 2}).String() != "power:2" {
		t.Error("names")
	}
}
