package overfit

import (
	"math"
)

// Metric ranks strategies inside PBO.
type Metric string

// Ranking metrics.
const (
	MetricMean   Metric = "mean"
	MetricSharpe Metric = "sharpe" // mean / sample stdev, per period
)

func (m Metric) valid() bool { return m == MetricMean || m == MetricSharpe }

// PBOResult is the CSCV Probability of Backtest Overfitting.
type PBOResult struct {
	PBO          float64   // fraction of splits where the in-sample best ranks at or below the OOS median (lambda <= 0)
	Logits       []float64 // lambda per split: ln(w/(1-w)), w = OOS relative rank of the IS best
	Combinations int
	Strategies   int
	BlockLength  int // rows per block (leading remainder rows are dropped); 0 for PBOPartitions
	Label        string
}

// MaxPartitions bounds the S of PBO to keep C(S, S/2) work finite
// (C(16,8) = 12870).
const MaxPartitions = 16

// PBO runs Combinatorially Symmetric Cross-Validation (Bailey, Borwein, Lopez
// de Prado and Zhu 2017, Algorithm 2.3). returns[t][n] is strategy n's return
// in period t (rows are time-ordered, all strategies share the same periods).
// Rows are cut into S equal contiguous blocks (S even, at most MaxPartitions;
// any remainder is dropped from the start so the latest data are kept). For
// every choice of S/2 blocks as in-sample, the in-sample-best strategy n* has
// OOS relative rank w = rank(n*)/(N+1) (1 = worst, ties averaged), the logit is
// lambda = ln(w/(1-w)), and PBO = P(lambda <= 0): the share of splits in which
// the in-sample winner lands at or below the out-of-sample median.
//
// Assumptions: the N columns are the COMPLETE set of variants tried; blocks
// are exchangeable (no regime break between blocks that favours one half); and
// performance is measured the same way in and out of sample. Dropping losing
// variants before calling PBO invalidates it. Splits are enumerated in
// lexicographic order of their in-sample block sets.
func PBO(returns [][]float64, s int, metric Metric) (PBOResult, error) {
	if s < 2 || s%2 != 0 || s > MaxPartitions {
		return PBOResult{}, invalid("S must be even and in [2,%d], got %d", MaxPartitions, s)
	}
	t := len(returns)
	if t < s*2 {
		return PBOResult{}, invalid("need at least %d rows for S=%d, have %d", s*2, s, t)
	}
	n, err := checkMatrix(returns, metric)
	if err != nil {
		return PBOResult{}, err
	}
	bl := t / s
	rows := returns[t-bl*s:]
	blocks := make([][]moments, s) // [block][strategy]
	for b := 0; b < s; b++ {
		blocks[b] = make([]moments, n)
		for j := 0; j < n; j++ {
			col := make([]float64, bl)
			for i := range col {
				col[i] = rows[b*bl+i][j]
			}
			blocks[b][j] = momentsOf(col)
		}
	}
	scoreBlocks := func(chosen []int) []float64 {
		out := make([]float64, n)
		for j := 0; j < n; j++ {
			var acc moments
			for _, b := range chosen {
				acc = acc.merge(blocks[b][j])
			}
			out[j] = acc.score(metric)
		}
		return out
	}

	res := PBOResult{Strategies: n, BlockLength: bl, Label: Label}
	half := s / 2
	var le int
	forEachCombination(s, half, func(isB []int) {
		in := make([]bool, s)
		for _, b := range isB {
			in[b] = true
		}
		oosB := make([]int, 0, half)
		for b := 0; b < s; b++ {
			if !in[b] {
				oosB = append(oosB, b)
			}
		}
		lam := logit(scoreBlocks(isB), scoreBlocks(oosB))
		res.Logits = append(res.Logits, lam)
		if lam <= 0 {
			le++
		}
		res.Combinations++
	})
	res.PBO = float64(le) / float64(res.Combinations)
	return res, nil
}

// Partition is one in-sample/out-of-sample split of the rows of a return
// matrix, given as row indices. The two sets must be disjoint and non-empty.
// Rows in neither set (purged or embargoed observations) are simply unused.
type Partition struct {
	InSample    []int
	OutOfSample []int
}

// PBOPartitions is PBO for caller-supplied splits, for example purged
// combinatorial cross-validation splits from the folds package. returns[t][n]
// is as in PBO. Each partition ranks the strategies in-sample, then looks up
// the winner's rank out-of-sample exactly as PBO does. For the symmetric
// block partitions of PBO the two functions agree (see the package tests).
// Result.BlockLength is 0.
func PBOPartitions(returns [][]float64, parts []Partition, metric Metric) (PBOResult, error) {
	if len(parts) == 0 {
		return PBOResult{}, invalid("need at least one partition")
	}
	n, err := checkMatrix(returns, metric)
	if err != nil {
		return PBOResult{}, err
	}
	t := len(returns)
	minRows := 1
	if metric == MetricSharpe {
		minRows = 2
	}
	side := func(p int, name string, idx []int, mark []int8, tag int8) ([]int, error) {
		if len(idx) < minRows {
			return nil, invalid("partition %d: %s has %d rows, need at least %d", p, name, len(idx), minRows)
		}
		for _, i := range idx {
			if i < 0 || i >= t {
				return nil, invalid("partition %d: %s row %d out of range [0,%d)", p, name, i, t)
			}
			if mark[i] != 0 {
				return nil, invalid("partition %d: row %d appears twice or in both sets", p, i)
			}
			mark[i] = tag
		}
		return idx, nil
	}
	res := PBOResult{Strategies: n, Label: Label}
	var le int
	mark := make([]int8, t)
	for p, part := range parts {
		for i := range mark {
			mark[i] = 0
		}
		isRows, err := side(p, "in-sample", part.InSample, mark, 1)
		if err != nil {
			return PBOResult{}, err
		}
		oosRows, err := side(p, "out-of-sample", part.OutOfSample, mark, 2)
		if err != nil {
			return PBOResult{}, err
		}
		score := func(rows []int) []float64 {
			out := make([]float64, n)
			col := make([]float64, len(rows))
			for j := 0; j < n; j++ {
				for k, i := range rows {
					col[k] = returns[i][j]
				}
				out[j] = momentsOf(col).score(metric)
			}
			return out
		}
		lam := logit(score(isRows), score(oosRows))
		res.Logits = append(res.Logits, lam)
		if lam <= 0 {
			le++
		}
		res.Combinations++
	}
	res.PBO = float64(le) / float64(res.Combinations)
	return res, nil
}

// checkMatrix validates a T x N return matrix and the metric, returning N.
func checkMatrix(returns [][]float64, metric Metric) (int, error) {
	if !metric.valid() {
		return 0, invalid("unknown metric %q", metric)
	}
	if len(returns) == 0 {
		return 0, invalid("empty return matrix")
	}
	n := len(returns[0])
	if n < 2 {
		return 0, invalid("need at least 2 strategies, have %d", n)
	}
	for i, row := range returns {
		if len(row) != n {
			return 0, invalid("ragged row %d: %d columns, want %d", i, len(row), n)
		}
		for _, v := range row {
			if !finite(v) {
				return 0, invalid("non-finite return in row %d", i)
			}
		}
	}
	return n, nil
}

// logit finds the in-sample best strategy and returns the logit of its
// out-of-sample relative rank. Ties for the in-sample best must not resolve
// to the lowest index: it takes the mean OOS rank over every tied best (the
// expected rank of a uniformly chosen tied winner).
func logit(isScore, oosScore []float64) float64 {
	n := len(isScore)
	best := 0
	for j := 1; j < n; j++ {
		if isScore[j] > isScore[best] {
			best = j
		}
	}
	var rankSum, tied float64
	for j := 0; j < n; j++ {
		if isScore[j] == isScore[best] {
			rankSum += avgRank(oosScore, j)
			tied++
		}
	}
	w := rankSum / tied / float64(n+1)
	return math.Log(w / (1 - w))
}

// avgRank returns the 1-based ascending rank of v[i] with ties averaged.
func avgRank(v []float64, i int) float64 {
	below, equal := 0, 0
	for _, x := range v {
		if x < v[i] {
			below++
		} else if x == v[i] {
			equal++
		}
	}
	return float64(below) + float64(equal+1)/2
}

// moments are the count, mean and sum of squared deviations of a sample; two
// of them merge without the cancellation of the sum-of-squares shortcut
// (Chan, Golub and LeVeque 1979).
type moments struct{ n, mean, m2 float64 }

func momentsOf(x []float64) moments {
	if len(x) == 0 {
		return moments{}
	}
	m := mean(x)
	var m2 float64
	for _, v := range x {
		m2 += (v - m) * (v - m)
	}
	return moments{n: float64(len(x)), mean: m, m2: m2}
}

func (a moments) merge(b moments) moments {
	if a.n == 0 {
		return b
	}
	if b.n == 0 {
		return a
	}
	n := a.n + b.n
	d := b.mean - a.mean
	return moments{n: n, mean: a.mean + d*b.n/n, m2: a.m2 + b.m2 + d*d*a.n*b.n/n}
}

// score is the ranking metric. A zero-variance series has no defined Sharpe
// ratio: it is treated as an extreme value of the sign of its mean (and as 0
// when the mean is 0), so it ranks above or below every noisy competitor and
// ties among identical flat series are handled by rank averaging.
func (a moments) score(metric Metric) float64 {
	if metric == MetricMean {
		return a.mean
	}
	if a.n < 2 || !(a.m2 > 0) {
		switch {
		case a.mean > 0:
			return math.Inf(1)
		case a.mean < 0:
			return math.Inf(-1)
		}
		return 0
	}
	return a.mean / math.Sqrt(a.m2/(a.n-1))
}

// forEachCombination calls f with every k-subset of 0..n-1 in lexicographic
// order. The slice passed to f is reused between calls.
func forEachCombination(n, k int, f func([]int)) {
	idx := make([]int, k)
	for i := range idx {
		idx[i] = i
	}
	for {
		f(idx)
		i := k - 1
		for i >= 0 && idx[i] == n-k+i {
			i--
		}
		if i < 0 {
			return
		}
		idx[i]++
		for j := i + 1; j < k; j++ {
			idx[j] = idx[j-1] + 1
		}
	}
}
