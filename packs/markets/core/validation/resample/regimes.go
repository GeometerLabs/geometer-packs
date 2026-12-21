package resample

import (
	"sort"
)

// RegimeChain is a first-order Markov chain over regime labels, estimated
// from one labelled series by maximum likelihood: the probability of moving
// from state i to state j is the number of consecutive pairs (i, j) over
// the number of pairs that start in i (Hamilton 1989 takes the regimes as
// hidden; here they are observed labels, so the estimate is the plain count
// ratio).
//
// A state that only ever appears as the last label has no observed move.
// Its row is the marginal frequency of the states instead, so a path that
// reaches it can always go on; Fallback names those states.
type RegimeChain struct {
	// States are the distinct labels, sorted.
	States []string
	// P is the transition matrix in the order of States; every row sums to
	// one.
	P [][]float64
	// Counts are the transitions observed, in the same order.
	Counts [][]int
	// Marginal is each state's share of the labels.
	Marginal []float64
	// Fallback lists the states whose row is the marginal.
	Fallback []string
}

// EstimateChain estimates the regime chain of a labelled series. Any string
// is a label, the empty one included (for periods that have none).
func EstimateChain(labels []string) (RegimeChain, error) {
	if len(labels) < 2 {
		return RegimeChain{}, invalid("need at least 2 labels, have %d", len(labels))
	}
	index := map[string]int{}
	for _, l := range labels {
		index[l] = 0
	}
	c := RegimeChain{}
	for l := range index {
		c.States = append(c.States, l)
	}
	sort.Strings(c.States)
	for i, l := range c.States {
		index[l] = i
	}
	k := len(c.States)
	c.Counts = make([][]int, k)
	c.P = make([][]float64, k)
	c.Marginal = make([]float64, k)
	for i := range c.Counts {
		c.Counts[i] = make([]int, k)
		c.P[i] = make([]float64, k)
	}
	for t, l := range labels {
		c.Marginal[index[l]]++
		if t+1 < len(labels) {
			c.Counts[index[l]][index[labels[t+1]]]++
		}
	}
	for i := range c.Marginal {
		c.Marginal[i] /= float64(len(labels))
	}
	for i, row := range c.Counts {
		total := 0
		for _, n := range row {
			total += n
		}
		if total == 0 {
			copy(c.P[i], c.Marginal)
			c.Fallback = append(c.Fallback, c.States[i])
			continue
		}
		for j, n := range row {
			c.P[i][j] = float64(n) / float64(total)
		}
	}
	return c, nil
}

// categorical draws an index from the probabilities p.
func categorical(p []float64, rng Source) int {
	u := rng.Float64()
	var cum float64
	for i, x := range p {
		cum += x
		if u < cum {
			return i
		}
	}
	// Rounding can leave the sum a hair under one; the last state with any
	// weight takes the remainder.
	for i := len(p) - 1; i >= 0; i-- {
		if p[i] > 0 {
			return i
		}
	}
	return len(p) - 1
}

// RegimeSequence draws a regime-switching block bootstrap of a labelled
// series: an index sequence of the given length from 0..n-1, n the number of
// labels, in which the regimes follow the chain estimated from the labels
// and each regime is filled with blocks of the series' own periods in that
// regime.
//
// The first state is drawn from the marginal frequency of the states. At
// each later step the next state is drawn from the chain. Within one state
// the sequence runs on through consecutive periods of the series (a block),
// starting a new block, at a period drawn uniformly from the periods in the
// state, when the state changes, with probability 1/meanBlock at each step
// (geometric block lengths, as in the stationary bootstrap of Politis and
// Romano 1994), or when the next period of the series is in another state
// or past its end. So every period drawn has the label of the simulated
// state, blocks never cross a regime boundary of the series, and the
// durations of the regimes are those of the chain rather than of the
// sample.
//
// It is for stress paths, never for validation: a path drawn this way has
// the series' regimes in a new order, and nothing more.
func RegimeSequence(labels []string, length int, meanBlock float64, rng Source) ([]int, error) {
	if length < 1 {
		return nil, invalid("length must be >= 1")
	}
	if !(meanBlock >= 1) {
		return nil, invalid("mean block length %.3g must be at least 1", meanBlock)
	}
	chain, err := EstimateChain(labels)
	if err != nil {
		return nil, err
	}
	state := make(map[string]int, len(chain.States))
	for i, s := range chain.States {
		state[s] = i
	}
	pools := make([][]int, len(chain.States))
	for t, l := range labels {
		pools[state[l]] = append(pools[state[l]], t)
	}
	n := len(labels)
	s := categorical(chain.Marginal, rng)
	cur := pools[s][rng.IntN(len(pools[s]))]
	out := make([]int, 0, length)
	out = append(out, cur)
	for len(out) < length {
		next := categorical(chain.P[s], rng)
		renew := next != s || rng.Float64() < 1/meanBlock || cur+1 >= n || state[labels[cur+1]] != next
		s = next
		if renew {
			cur = pools[s][rng.IntN(len(pools[s]))]
		} else {
			cur++
		}
		out = append(out, cur)
	}
	return out, nil
}
