package overfit

import (
	"math"
)

// EquivalentColumns finds the columns of a T x K return matrix (returns[t][k])
// that are, within tol, positive multiples of an earlier column, so that the
// caller can rank strategies without counting one strategy several times.
//
// Why it matters. Rankings by Sharpe ratio, such as PBO's combinatorially
// symmetric cross-validation, assume the columns are different strategies.
// Two columns that are positive multiples of each other (a volatility target
// moved by 20% scales every position, so its returns are the baseline's times
// a constant, up to rounding and compounding) have the same Sharpe ratio in
// every subsample. Which of them ranks first is then decided by rounding
// noise, and because the two halves of a split share the full sample, the
// copy luckiest in sample tends to be unluckiest out of sample: the in-sample
// winner lands at or below the median of its copies, and PBO counts that as
// overfitting when it is not. With the baseline and two such copies alone,
// PBO is 0.7 to 0.8 whatever the strategy (see the tests). Copies distort
// PBO the other way too: among many different variants, copies of a strong
// baseline crowd the top ranks and pull PBO down (ADR 0015 has measurements).
// Collapsing the copies to one column removes both distortions without
// hiding anything: the copies are not different choices, so nothing was
// selected among them.
//
// The test is the uncentred correlation (the cosine of the angle between two
// columns as vectors), which is 1 exactly for positive multiples. Column j is
// equivalent to an earlier kept column i when
//
//	1 - cos^2(r_i, r_j) <= tol   and   cos(r_i, r_j) > 0,
//
// that is when scaling column i explains all but a share tol of column j's
// sum of squares (the R^2 of a regression through the origin). Two all-zero
// columns are equivalent; an all-zero column and any other are not. Columns
// are compared in order, each with the kept columns before it, so the first
// of a group is kept (put the strategy being judged first).
//
// keep lists the kept columns in ascending order; of[j] is the kept column
// that column j was folded into (of[i] = i for a kept column). tol must be in
// [0, 1).
func EquivalentColumns(returns [][]float64, tol float64) (keep []int, of []int, err error) {
	if !(tol >= 0 && tol < 1) {
		return nil, nil, invalid("tolerance must be in [0,1), got %g", tol)
	}
	if len(returns) == 0 {
		return nil, nil, invalid("empty return matrix")
	}
	k := len(returns[0])
	for i, row := range returns {
		if len(row) != k {
			return nil, nil, invalid("ragged row %d: %d columns, want %d", i, len(row), k)
		}
		if err := checkFinite(row); err != nil {
			return nil, nil, invalid("row %d: %v", i, err)
		}
	}
	norm := make([]float64, k)
	for j := 0; j < k; j++ {
		for _, row := range returns {
			norm[j] += row[j] * row[j]
		}
	}
	of = make([]int, k)
	for j := 0; j < k; j++ {
		of[j] = j
		for _, i := range keep {
			if equivalent(returns, i, j, norm, tol) {
				of[j] = i
				break
			}
		}
		if of[j] == j {
			keep = append(keep, j)
		}
	}
	return keep, of, nil
}

func equivalent(returns [][]float64, i, j int, norm []float64, tol float64) bool {
	if norm[i] == 0 || norm[j] == 0 {
		return norm[i] == 0 && norm[j] == 0
	}
	var dot float64
	for _, row := range returns {
		dot += row[i] * row[j]
	}
	if !(dot > 0) {
		return false
	}
	cos2 := dot * dot / (norm[i] * norm[j])
	return 1-math.Min(cos2, 1) <= tol
}
