package cvpaths

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/GeometerLabs/markets/core/validation/folds"
)

// ErrInvalidInput is wrapped by every error caused by malformed input.
var ErrInvalidInput = errors.New("cvpaths: invalid input")

// Result is the outcome of Build.
type Result struct {
	// Splits is the number of CPCV splits and Paths the number of backtest
	// paths, C(N-1, k-1).
	Splits int `json:"splits"`
	Paths  int `json:"paths"`
	// Choices holds, for each split in order, the column selected on its
	// training groups.
	Choices []int `json:"choices"`
	// PathSharpes holds each path's per-period Sharpe ratio (0 for a flat
	// path), in path order; Sorted holds them ascending.
	PathSharpes []float64 `json:"path_sharpes"`
	Sorted      []float64 `json:"-"`
	// Returns holds each path's stitched returns, in time order.
	Returns [][]float64 `json:"-"`
}

// Quantile returns the q-th quantile of the path Sharpe ratios by linear
// interpolation between order statistics (position q*(P-1), the "type 7"
// definition resample.Distribution.Quantile uses), or NaN for q outside
// [0,1].
func (r Result) Quantile(q float64) float64 {
	s := r.Sorted
	if len(s) == 0 || !(q >= 0 && q <= 1) {
		return math.NaN()
	}
	pos := q * float64(len(s)-1)
	lo, hi := int(math.Floor(pos)), int(math.Ceil(pos))
	return s[lo] + (s[hi]-s[lo])*(pos-float64(lo))
}

// Chosen counts how many splits selected the column.
func (r Result) Chosen(col int) int {
	n := 0
	for _, c := range r.Choices {
		if c == col {
			n++
		}
	}
	return n
}

// Build runs CPCV over returns[t][j] (observation t, candidate j; rows match
// obs one for one) with the configuration cfg: on every split it selects the
// candidate with the highest per-period Sharpe ratio on the split's training
// observations, then stitches, for each path of folds.Paths, the selected
// candidate's returns on each held-out group into one series, and measures
// its Sharpe ratio. A candidate whose training returns have no variance is
// ranked by the sign of its mean, as PBO ranks it.
func Build(returns [][]float64, obs []folds.Observation, cfg folds.CPCVConfig) (Result, error) {
	if len(returns) != len(obs) {
		return Result{}, fmt.Errorf("%w: %d return rows for %d observations", ErrInvalidInput, len(returns), len(obs))
	}
	if len(returns) == 0 {
		return Result{}, fmt.Errorf("%w: no observations", ErrInvalidInput)
	}
	k := len(returns[0])
	if k < 1 {
		return Result{}, fmt.Errorf("%w: no candidates", ErrInvalidInput)
	}
	for t, row := range returns {
		if len(row) != k {
			return Result{}, fmt.Errorf("%w: ragged row %d", ErrInvalidInput, t)
		}
		for _, v := range row {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return Result{}, fmt.Errorf("%w: non-finite return in row %d", ErrInvalidInput, t)
			}
		}
	}
	groups, err := folds.CPCVGroups(obs, cfg)
	if err != nil {
		return Result{}, err
	}
	paths, err := folds.Paths(cfg.Groups, cfg.TestGroups)
	if err != nil {
		return Result{}, err
	}
	var res Result
	col := make([]float64, 0, len(returns))
	err = folds.ForEachCPCV(obs, cfg, func(s folds.Split) error {
		best, bestScore := 0, math.Inf(-1)
		for j := 0; j < k; j++ {
			col = col[:0]
			for _, t := range s.Train {
				col = append(col, returns[t][j])
			}
			if sc := score(col); sc > bestScore || j == 0 {
				best, bestScore = j, sc
			}
		}
		res.Choices = append(res.Choices, best)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	res.Splits, res.Paths = len(res.Choices), len(paths)
	for _, p := range paths {
		var series []float64
		for _, seg := range p {
			c := res.Choices[seg.Split]
			for _, t := range groups[seg.Group] {
				series = append(series, returns[t][c])
			}
		}
		res.Returns = append(res.Returns, series)
		res.PathSharpes = append(res.PathSharpes, sharpe(series))
	}
	res.Sorted = append([]float64(nil), res.PathSharpes...)
	sort.Float64s(res.Sorted)
	return res, nil
}

// score is the selection metric: the per-period Sharpe ratio, with a flat
// series ranked by the sign of its mean (+Inf, -Inf or 0).
func score(x []float64) float64 {
	if len(x) == 0 {
		return math.Inf(-1)
	}
	m, sd := moments(x)
	if !(sd > 0) {
		switch {
		case m > 0:
			return math.Inf(1)
		case m < 0:
			return math.Inf(-1)
		}
		return 0
	}
	return m / sd
}

// sharpe is the per-period Sharpe ratio, 0 for a flat or one-point series.
func sharpe(x []float64) float64 {
	m, sd := moments(x)
	if !(sd > 0) {
		return 0
	}
	return m / sd
}

// moments returns the mean and the sample (n-1) standard deviation.
func moments(x []float64) (mean, sd float64) {
	n := len(x)
	if n == 0 {
		return 0, 0
	}
	for _, v := range x {
		mean += v
	}
	mean /= float64(n)
	if n < 2 {
		return mean, 0
	}
	var ss float64
	for _, v := range x {
		ss += (v - mean) * (v - mean)
	}
	return mean, math.Sqrt(ss / float64(n-1))
}
