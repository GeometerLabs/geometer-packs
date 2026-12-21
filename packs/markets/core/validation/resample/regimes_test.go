package resample_test

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

// By hand: a a b b b a has the pairs aa, ab, bb, bb, ba, so from a half go
// to a and half to b, and from b one third to a and two thirds to b. The
// marginal is a 1/2, b 1/2. Only the last label could be a dead end, and a
// has moves, so no row falls back.
func TestEstimateChainByHand(t *testing.T) {
	c, err := resample.EstimateChain(strings.Split("a a b b b a", " "))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.States, []string{"a", "b"}) || !reflect.DeepEqual(c.Counts, [][]int{{1, 1}, {1, 2}}) {
		t.Fatalf("chain = %+v", c)
	}
	near(t, "P(a->a)", c.P[0][0], 0.5, 1e-15)
	near(t, "P(b->a)", c.P[1][0], 1.0/3, 1e-15)
	near(t, "P(b->b)", c.P[1][1], 2.0/3, 1e-15)
	near(t, "marginal a", c.Marginal[0], 0.5, 1e-15)
	if len(c.Fallback) != 0 {
		t.Errorf("fallback = %v", c.Fallback)
	}
	// c appears only at the end: its row is the marginal (a 2/5, b 2/5, c 1/5).
	c2, err := resample.EstimateChain(strings.Split("a b a b c", " "))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c2.Fallback, []string{"c"}) || !reflect.DeepEqual(c2.P[2], c2.Marginal) {
		t.Errorf("dead end: %+v", c2)
	}
}

// labelled builds a series of n periods in regimes of the given run lengths,
// cycling through the states.
func labelled(n int, states []string, runs []int) []string {
	out := make([]string, 0, n)
	for k := 0; len(out) < n; k++ {
		for j := 0; j < runs[k%len(runs)] && len(out) < n; j++ {
			out = append(out, states[k%len(states)])
		}
	}
	return out
}

// Every period drawn has the label of the state the chain is in, so the
// labels of the drawn sequence are a path of the chain: over a long draw,
// its transition frequencies match the estimated matrix, and its state
// shares the chain's stationary distribution. Blocks run through consecutive
// periods of one regime and break with probability 1/meanBlock.
func TestRegimeSequenceFollowsTheChainWithBlocksInsideRegimes(t *testing.T) {
	labels := labelled(3000, []string{"bull", "chop", "bear", "chop"}, []int{40, 15, 30, 25})
	chain, err := resample.EstimateChain(labels)
	if err != nil {
		t.Fatal(err)
	}
	const length, meanBlock = 400000, 8.0
	idx, err := resample.RegimeSequence(labels, length, meanBlock, resample.NewSource(11))
	if err != nil {
		t.Fatal(err)
	}
	if len(idx) != length {
		t.Fatalf("%d indices", len(idx))
	}
	pos := map[string]int{}
	for i, s := range chain.States {
		pos[s] = i
	}
	k := len(chain.States)
	counts := make([][]float64, k)
	for i := range counts {
		counts[i] = make([]float64, k)
	}
	continued, eligible := 0, 0
	for t := 0; t+1 < len(idx); t++ {
		a, b := labels[idx[t]], labels[idx[t+1]]
		counts[pos[a]][pos[b]]++
		if a == b && idx[t]+1 < len(labels) && labels[idx[t]+1] == a {
			eligible++
			if idx[t+1] == idx[t]+1 {
				continued++
			}
		}
	}
	for i := range counts {
		var total float64
		for _, x := range counts[i] {
			total += x
		}
		for j := range counts[i] {
			// Each row has tens of thousands of steps: a binomial standard
			// error under 0.005.
			near(t, "P("+chain.States[i]+"->"+chain.States[j]+")", counts[i][j]/total, chain.P[i][j], 0.01)
		}
	}
	// A step that stays in the regime with the next period available goes on
	// with probability 1 - 1/meanBlock, plus the 1/meanBlock x 1/|pool|
	// chance that a fresh draw lands there anyway (pools hold hundreds).
	near(t, "share of blocks going on", float64(continued)/float64(eligible), 1-1/meanBlock, 0.01)
}

func TestRegimeSequenceIsSeedStable(t *testing.T) {
	labels := labelled(500, []string{"x", "y"}, []int{20, 30})
	a, err := resample.RegimeSequence(labels, 300, 5, resample.NewSource(3))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := resample.RegimeSequence(labels, 300, 5, resample.NewSource(3))
	c, _ := resample.RegimeSequence(labels, 300, 5, resample.NewSource(4))
	if !reflect.DeepEqual(a, b) {
		t.Error("the same seed gave different sequences")
	}
	if reflect.DeepEqual(a, c) {
		t.Error("different seeds gave the same sequence")
	}
	// Pinned: the first draws of seed 3, so that a change to the algorithm
	// or the generator is seen. Labels 300-319 are x and 320-349 y: the
	// sequence runs through a block of y, jumps, and so on.
	if want := []int{332, 333, 334, 335, 477, 478, 479, 74, 75, 76, 474, 475}; !reflect.DeepEqual(a[:12], want) {
		t.Errorf("first draws %v, want %v", a[:12], want)
	}
}

func TestRegimeSequenceRejectsBadInput(t *testing.T) {
	ok := []string{"a", "b", "a"}
	for name, f := range map[string]func() error{
		"one label": func() error {
			_, err := resample.RegimeSequence([]string{"a"}, 5, 2, resample.NewSource(1))
			return err
		},
		"length 0":  func() error { _, err := resample.RegimeSequence(ok, 0, 2, resample.NewSource(1)); return err },
		"block 0.5": func() error { _, err := resample.RegimeSequence(ok, 5, 0.5, resample.NewSource(1)); return err },
		"block NaN": func() error { _, err := resample.RegimeSequence(ok, 5, math.NaN(), resample.NewSource(1)); return err },
		"no labels": func() error { _, err := resample.EstimateChain(nil); return err },
	} {
		if err := f(); !errors.Is(err, resample.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
