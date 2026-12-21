package superiority

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

// ErrInvalidInput is wrapped by every error caused by malformed input.
var ErrInvalidInput = errors.New("superiority: invalid input")

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// Bootstrap configures the stationary bootstrap behind Test.
type Bootstrap struct {
	// Replicates is the number of bootstrap samples (at least 100).
	Replicates int
	// BlockLen is the mean block length of the stationary bootstrap, in
	// observations (at least 1, at most the sample length).
	BlockLen float64
	// Seed seeds the generator; every index sequence is drawn from it.
	Seed uint64
}

// SPAPValues are the three p-values of Hansen's test, by how the bootstrap
// distribution is recentred: Lower never recentres a model that is worse
// than the benchmark below zero (a lower bound on the p-value), Upper never
// recentres at all (White's reality check, an upper bound), Consistent
// recentres only models that are significantly worse (Hansen's test).
type SPAPValues struct {
	Lower      float64 `json:"lower"`
	Consistent float64 `json:"consistent"`
	Upper      float64 `json:"upper"`
}

// Result is the outcome of Test.
type Result struct {
	// Observations and Models are the matrix's size.
	Observations int `json:"observations"`
	Models       int `json:"models"`
	// Mean is each model's mean differential and Omega the square root of
	// the long-run variance of sqrt(n) times it (Hansen's omega-hat); Stat is
	// the studentised statistic sqrt(n) * Mean / Omega (0 for a model whose
	// differential has no variance).
	Mean  []float64 `json:"mean"`
	Omega []float64 `json:"omega"`
	Stat  []float64 `json:"stat"`
	// SPA is Hansen's statistic, max(0, max_k Stat_k), and its p-values.
	SPA     float64    `json:"spa_statistic"`
	PValues SPAPValues `json:"spa_pvalues"`
	// StepM holds each model's Romano-Wolf step-down adjusted p-value for
	// "this model does not beat the benchmark".
	StepM []float64 `json:"stepm_pvalues"`
	// Replicates, BlockLen and Seed are the bootstrap's settings.
	Replicates int     `json:"replicates"`
	BlockLen   float64 `json:"block_length"`
	Seed       uint64  `json:"seed"`
}

// Superior returns the models whose StepM adjusted p-value is at most alpha,
// in ascending order: the models found to beat the benchmark with the
// family-wise error rate controlled at alpha.
func (r Result) Superior(alpha float64) []int {
	var out []int
	for k, p := range r.StepM {
		if p <= alpha {
			out = append(out, k)
		}
	}
	return out
}

// Test runs Hansen's SPA test and Romano and Wolf's StepM on the
// differentials d[t][k] (model k minus the benchmark at time t, so positive is
// better), from one set of stationary-bootstrap index sequences shared by all
// models so that their dependence on each other is kept.
//
// With n observations, mean differential dbar_k and omega_k^2 the stationary
// bootstrap's own estimate of the variance of sqrt(n) dbar_k (Hansen 2005,
// eq. for omega-hat; the kernel is the one of Politis and Romano 1994,
// kappa(n,i) = (1 - i/n)(1-q)^i + (i/n)(1-q)^(n-i), q = 1/BlockLen):
//
//   - SPA. T = max(0, max_k sqrt(n) dbar_k / omega_k). Each replicate b gives
//     T*_b = max(0, max_k sqrt(n) (dbar*_kb - mu_k) / omega_k), with mu_k = dbar_k
//     (upper), max(dbar_k, 0) (lower), or dbar_k when sqrt(n) dbar_k / omega_k
//     >= -sqrt(2 log log n) and 0 otherwise (consistent). The p-value is the
//     share of replicates with T*_b > T. When no model beats the benchmark in
//     sample (T = 0) there is no evidence at all and every p-value is 1.
//   - StepM. With t_k = sqrt(n) dbar_k / omega_k and null replicates
//     T*_kb = sqrt(n) (dbar*_kb - dbar_k) / omega_k, order the models by t,
//     largest first: r_1, ..., r_K. The adjusted p-value of r_j is the
//     largest over i <= j of the share of replicates in which
//     max over the models r_i..r_K of T*_kb is at least t_(r_i) (Romano and
//     Wolf 2016, Algorithm 4.1). Rejecting the models with adjusted p-value
//     at most alpha is the StepM procedure at level alpha.
//
// The same omega_k studentises the bootstrap statistics (as the arch package
// does); a nested bootstrap per replicate would be more exact and far more
// expensive. A model whose differential is constant has omega 0: its
// statistic is 0, it is never superior (adjusted p-value 1) and it does not
// enter the maxima.
func Test(d [][]float64, b Bootstrap) (Result, error) {
	n := len(d)
	if n < 10 {
		return Result{}, invalid("need at least 10 observations, have %d", n)
	}
	k := len(d[0])
	if k < 1 {
		return Result{}, invalid("need at least one model")
	}
	for t, row := range d {
		if len(row) != k {
			return Result{}, invalid("ragged row %d: %d models, want %d", t, len(row), k)
		}
		for _, v := range row {
			if !finite(v) {
				return Result{}, invalid("non-finite differential in row %d", t)
			}
		}
	}
	if b.Replicates < 100 {
		return Result{}, invalid("need at least 100 replicates, got %d", b.Replicates)
	}
	cfg := resample.Config{Scheme: resample.StationaryBlock, BlockLen: b.BlockLen, Seed: b.Seed}
	if err := cfg.Validate(n); err != nil {
		return Result{}, invalid("bootstrap: %v", err)
	}

	nf := float64(n)
	sq := math.Sqrt(nf)
	res := Result{Observations: n, Models: k, Mean: make([]float64, k), Omega: make([]float64, k), Stat: make([]float64, k),
		Replicates: b.Replicates, BlockLen: b.BlockLen, Seed: b.Seed}
	q := 1 / b.BlockLen
	col := make([]float64, n)
	for j := 0; j < k; j++ {
		for t := range d {
			col[t] = d[t][j]
		}
		var m float64
		for _, v := range col {
			m += v
		}
		m /= nf
		res.Mean[j] = m
		res.Omega[j] = math.Sqrt(math.Max(0, stationaryVariance(col, m, q)))
		if res.Omega[j] > 0 {
			res.Stat[j] = sq * m / res.Omega[j]
		}
	}
	active := func(j int) bool { return res.Omega[j] > 0 }

	// The recentring of each model for the lower, consistent and upper SPA
	// distributions.
	bound := -math.Sqrt(2 * math.Log(math.Log(nf)))
	var mu [3][]float64
	for i := range mu {
		mu[i] = make([]float64, k)
	}
	for j := 0; j < k; j++ {
		m := res.Mean[j]
		mu[0][j] = math.Max(m, 0)
		if res.Stat[j] >= bound {
			mu[1][j] = m
		}
		mu[2][j] = m
	}
	for j := 0; j < k; j++ {
		if active(j) && res.Stat[j] > res.SPA {
			res.SPA = res.Stat[j]
		}
	}

	// StepM order: by statistic, largest first; ties by index.
	order := make([]int, 0, k)
	for j := 0; j < k; j++ {
		if active(j) {
			order = append(order, j)
		}
	}
	sort.SliceStable(order, func(a, c int) bool { return res.Stat[order[a]] > res.Stat[order[c]] })

	rng := resample.NewSource(b.Seed)
	var exceed [3]int
	stepCount := make([]int, len(order)) // replicates whose max over order[i:] reaches Stat[order[i]]
	means := make([]float64, k)
	nullStat := make([]float64, len(order))
	for r := 0; r < b.Replicates; r++ {
		idx, err := resample.Sequence(n, n, cfg, rng)
		if err != nil {
			return Result{}, err
		}
		for j := range means {
			means[j] = 0
		}
		for _, t := range idx {
			row := d[t]
			for j, v := range row {
				means[j] += v
			}
		}
		for j := range means {
			means[j] /= nf
		}
		for i := range mu {
			tStar := 0.0
			for j := 0; j < k; j++ {
				if !active(j) {
					continue
				}
				if s := sq * (means[j] - mu[i][j]) / res.Omega[j]; s > tStar {
					tStar = s
				}
			}
			if tStar > res.SPA {
				exceed[i]++
			}
		}
		// The running maximum of the null statistics from the weakest model
		// up gives, for each step, the maximum over the models still in play.
		for i, j := range order {
			nullStat[i] = sq * (means[j] - res.Mean[j]) / res.Omega[j]
		}
		running := math.Inf(-1)
		for i := len(order) - 1; i >= 0; i-- {
			running = math.Max(running, nullStat[i])
			if running >= res.Stat[order[i]] {
				stepCount[i]++
			}
		}
	}
	if res.SPA > 0 {
		B := float64(b.Replicates)
		res.PValues = SPAPValues{Lower: float64(exceed[0]) / B, Consistent: float64(exceed[1]) / B, Upper: float64(exceed[2]) / B}
	} else {
		res.PValues = SPAPValues{Lower: 1, Consistent: 1, Upper: 1}
	}
	res.StepM = make([]float64, k)
	for j := range res.StepM {
		res.StepM[j] = 1
	}
	prev := 0.0
	for i, j := range order {
		p := math.Max(prev, float64(stepCount[i])/float64(b.Replicates))
		res.StepM[j], prev = p, p
	}
	return res, nil
}

// stationaryVariance is the stationary bootstrap's estimate of the variance
// of sqrt(n) times the mean of x (Politis and Romano 1994, eq. 3.2; Hansen
// 2005): gamma_0 + 2 sum_{i=1}^{n-1} kappa(n,i) gamma_i, with gamma_i the
// sample autocovariance at lag i (divisor n) and
// kappa(n,i) = (1 - i/n)(1-q)^i + (i/n)(1-q)^(n-i).
func stationaryVariance(x []float64, mean, q float64) float64 {
	n := len(x)
	nf := float64(n)
	gamma := func(i int) float64 {
		var s float64
		for t := i; t < n; t++ {
			s += (x[t] - mean) * (x[t-i] - mean)
		}
		return s / nf
	}
	v := gamma(0)
	for i := 1; i < n; i++ {
		fi := float64(i)
		kappa := (1-fi/nf)*math.Pow(1-q, fi) + (fi/nf)*math.Pow(1-q, nf-fi)
		if kappa < 1e-300 {
			continue
		}
		v += 2 * kappa * gamma(i)
	}
	return v
}

// TStat is the t-statistic of the mean of x: mean / (s / sqrt(n)) with s the
// sample standard deviation, which for a return series is the per-period
// Sharpe ratio times sqrt(n). Harvey, Liu and Zhu (2016) argue that a new
// factor needs t above 3, not 2, given how many have been tried. It needs at
// least two observations and non-zero variance.
func TStat(x []float64) (float64, error) {
	n := len(x)
	if n < 2 {
		return 0, invalid("need at least 2 observations, have %d", n)
	}
	var m float64
	for i, v := range x {
		if !finite(v) {
			return 0, invalid("non-finite value at index %d", i)
		}
		m += v
	}
	m /= float64(n)
	var ss float64
	for _, v := range x {
		ss += (v - m) * (v - m)
	}
	if !(ss > 0) {
		return 0, invalid("zero variance")
	}
	return m / math.Sqrt(ss/float64(n-1)) * math.Sqrt(float64(n)), nil
}
