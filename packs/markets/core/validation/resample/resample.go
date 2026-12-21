// Package resample provides seed-stable, dependence-aware resampling of return
// series: circular and stationary block bootstraps, cluster bootstraps,
// percentile confidence intervals for the mean and the Sharpe ratio, and
// effective-sample-size estimates. RegimeSequence adds a regime-switching
// block bootstrap (Markov regimes, blocks drawn within each regime), which
// builds stress paths and is never used to judge a strategy.
//
// Observations that are close in time are not independent: overlapping
// holding periods, volatility clustering and many fills from one event are
// one observation's worth of information. Resample whole time blocks or whole
// clusters, never individual observations of a dependent series.
//
// Invariants:
//   - Every result is a pure function of its inputs and the Config seed.
//     Randomness comes from the package's own xoshiro256** generator, so
//     results are identical on every machine and Go version. Nothing reads a
//     clock or a global source, and there is no package-level mutable state.
//   - Configuration errors (unknown scheme, block length outside [1, n], too
//     few observations or replicates, level outside (0,1)) are errors that wrap
//     ErrInvalidInput; nothing is silently clamped.
//   - A non-finite statistic in any replicate is an error (ErrNonFinite), not a
//     dropped replicate, so an interval is never computed from a quietly
//     filtered sample. The one exception is documented on SharpeDistribution:
//     zero-variance Sharpe replicates are valued 0 and counted.
//   - Intervals are plain percentile intervals (no bias correction).
package resample

import (
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

var (
	// ErrInvalidInput is wrapped by every configuration or argument error.
	ErrInvalidInput = errors.New("resample: invalid input")
	// ErrNonFinite is wrapped when a statistic evaluates to NaN or infinity on
	// the original sample or on a replicate.
	ErrNonFinite = errors.New("resample: non-finite statistic")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}

// Source is the random-number source resampling draws from. NewSource returns
// the package's deterministic generator; tests may supply their own.
type Source interface {
	// IntN returns a uniform integer in [0, n).
	IntN(n int) int
	// Float64 returns a uniform value in [0, 1).
	Float64() float64
}

// Generator is the deterministic generator returned by NewSource: a Source that
// can also draw raw 64-bit words and standard normal variates.
type Generator interface {
	Source
	// Uint64 returns the next 64-bit output of the stream.
	Uint64() uint64
	// NormFloat64 returns a standard normal variate.
	NormFloat64() float64
}

// NewSource returns the deterministic generator for a seed (xoshiro256**
// seeded through SplitMix64). The same seed gives the same stream on every
// platform.
func NewSource(seed uint64) Generator { return prng.New(seed) }

// Scheme is a time-series block bootstrap variant.
type Scheme string

// Block bootstrap schemes.
const (
	// CircularBlock draws blocks of fixed length round(BlockLen) from a series
	// wrapped into a circle (Politis and Romano 1992), so every observation is
	// equally likely to appear.
	CircularBlock Scheme = "circular_block"
	// StationaryBlock (Politis and Romano 1994) draws blocks of geometric
	// length with mean BlockLen, which keeps the resampled series stationary.
	StationaryBlock Scheme = "stationary_block"
)

// Config selects the scheme and its seed. BlockLen should be chosen to cover
// the series' dependence, for example at least the longest holding period in
// observations; it has no default.
type Config struct {
	Scheme   Scheme
	BlockLen float64
	Seed     uint64
}

// Validate reports whether the configuration can resample a series of n
// observations.
func (c Config) Validate(n int) error {
	if n < 2 {
		return invalid("need at least 2 observations, have %d", n)
	}
	if !(c.BlockLen >= 1) || c.BlockLen > float64(n) {
		return invalid("block length %.3g must be in [1, n=%d]", c.BlockLen, n)
	}
	switch c.Scheme {
	case CircularBlock, StationaryBlock:
		return nil
	}
	return invalid("unknown scheme %q", c.Scheme)
}

// Indices draws one bootstrap resample of 0..n-1 (length n).
func Indices(n int, c Config, rng Source) ([]int, error) { return Sequence(n, n, c, rng) }

// Sequence draws a block-resampled index sequence of the given length from
// 0..n-1 (length may differ from n, for example a forecast horizon).
func Sequence(n, length int, c Config, rng Source) ([]int, error) {
	if err := c.Validate(n); err != nil {
		return nil, err
	}
	if length < 1 {
		return nil, invalid("length must be >= 1")
	}
	out := make([]int, 0, length)
	switch c.Scheme {
	case CircularBlock:
		l := int(math.Round(c.BlockLen))
		for len(out) < length {
			s := rng.IntN(n)
			for k := 0; k < l && len(out) < length; k++ {
				out = append(out, (s+k)%n)
			}
		}
	case StationaryBlock:
		p := 1 / c.BlockLen
		cur := rng.IntN(n)
		out = append(out, cur)
		for len(out) < length {
			if rng.Float64() < p {
				cur = rng.IntN(n)
			} else {
				cur = (cur + 1) % n
			}
			out = append(out, cur)
		}
	}
	return out, nil
}

// Clusters groups observation indices by cluster id (a day, an event), in
// order of first appearance.
func Clusters(ids []string) [][]int {
	pos := map[string]int{}
	var out [][]int
	for i, id := range ids {
		j, ok := pos[id]
		if !ok {
			j = len(out)
			pos[id] = j
			out = append(out, nil)
		}
		out[j] = append(out[j], i)
	}
	return out
}

// ClusterIndices resamples whole clusters with replacement and returns the
// concatenated observation indices.
func ClusterIndices(clusters [][]int, rng Source) []int {
	var out []int
	for range clusters {
		out = append(out, clusters[rng.IntN(len(clusters))]...)
	}
	return out
}

// Interval is a percentile bootstrap interval.
type Interval struct {
	Point, SE, Lo, Hi float64
	Level             float64
	Replicates        int
	// Degenerate counts replicates that were valued by the zero-variance
	// convention (see SharpeDistribution); 0 for other statistics.
	Degenerate int
}

// Distribution is the bootstrap distribution of a statistic: its value on the
// original sample and the sorted values on the replicates.
type Distribution struct {
	Point      float64
	Stats      []float64 // replicate values, ascending
	Degenerate int       // replicates valued by the zero-variance convention
}

// Replicates is the number of bootstrap replicates.
func (d Distribution) Replicates() int { return len(d.Stats) }

// Quantile returns the q-th quantile of the replicates (0 <= q <= 1) by linear
// interpolation between order statistics (the "type 7" definition: position
// q*(B-1)). It returns NaN for q outside [0,1] or an empty distribution.
func (d Distribution) Quantile(q float64) float64 {
	if len(d.Stats) == 0 || !(q >= 0 && q <= 1) {
		return math.NaN()
	}
	pos := q * float64(len(d.Stats)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return d.Stats[lo] + (d.Stats[hi]-d.Stats[lo])*(pos-float64(lo))
}

// SE is the sample standard deviation of the replicates (the bootstrap
// standard error). It needs at least two replicates.
func (d Distribution) SE() float64 {
	if len(d.Stats) < 2 {
		return math.NaN()
	}
	m := meanOf(d.Stats)
	var ss float64
	for _, v := range d.Stats {
		ss += (v - m) * (v - m)
	}
	return math.Sqrt(ss / float64(len(d.Stats)-1))
}

// Interval returns the equal-tailed percentile interval at the given level:
// the (1-level)/2 and 1-(1-level)/2 quantiles. A one-sided 5th percentile is
// the Lo of a 0.90 interval.
func (d Distribution) Interval(level float64) (Interval, error) {
	if !(level > 0 && level < 1) {
		return Interval{}, invalid("level must be in (0,1), got %g", level)
	}
	if len(d.Stats) < 2 {
		return Interval{}, invalid("need at least 2 replicates")
	}
	return Interval{
		Point: d.Point, SE: d.SE(),
		Lo: d.Quantile((1 - level) / 2), Hi: d.Quantile(1 - (1-level)/2),
		Level: level, Replicates: len(d.Stats), Degenerate: d.Degenerate,
	}, nil
}

func meanOf(x []float64) float64 {
	var s float64
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

func newDistribution(point float64, stats []float64, degenerate int) (Distribution, error) {
	if math.IsNaN(point) || math.IsInf(point, 0) {
		return Distribution{}, fmt.Errorf("%w: original sample", ErrNonFinite)
	}
	for i, v := range stats {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return Distribution{}, fmt.Errorf("%w: replicate %d", ErrNonFinite, i)
		}
	}
	s := append([]float64(nil), stats...)
	sort.Float64s(s)
	return Distribution{Point: point, Stats: s, Degenerate: degenerate}, nil
}

func identity(n int) []int {
	id := make([]int, n)
	for i := range id {
		id[i] = i
	}
	return id
}

// BootstrapDistribution runs b block-bootstrap replicates of stat over a
// series of n time-ordered observations. stat receives a resampled index list
// (and the identity list for the original sample) and must not retain it.
func BootstrapDistribution(n int, c Config, b int, stat func(idx []int) float64) (Distribution, error) {
	if err := c.Validate(n); err != nil {
		return Distribution{}, err
	}
	if b < 2 {
		return Distribution{}, invalid("need at least 2 replicates, got %d", b)
	}
	rng := NewSource(c.Seed)
	stats := make([]float64, b)
	for i := range stats {
		idx, err := Indices(n, c, rng)
		if err != nil {
			return Distribution{}, err
		}
		stats[i] = stat(idx)
	}
	return newDistribution(stat(identity(n)), stats, 0)
}

// Bootstrap is BootstrapDistribution summarised as a percentile Interval.
func Bootstrap(n int, c Config, b int, level float64, stat func(idx []int) float64) (Interval, error) {
	if !(level > 0 && level < 1) {
		return Interval{}, invalid("level must be in (0,1), got %g", level)
	}
	d, err := BootstrapDistribution(n, c, b, stat)
	if err != nil {
		return Interval{}, err
	}
	return d.Interval(level)
}

// BootstrapClusters is the event/cluster bootstrap: whole clusters (all
// observations of one day or event) are drawn together.
func BootstrapClusters(ids []string, seed uint64, b int, level float64, stat func(idx []int) float64) (Interval, error) {
	cl := Clusters(ids)
	if len(cl) < 2 {
		return Interval{}, invalid("need at least 2 clusters, have %d", len(cl))
	}
	if b < 2 {
		return Interval{}, invalid("need at least 2 replicates, got %d", b)
	}
	if !(level > 0 && level < 1) {
		return Interval{}, invalid("level must be in (0,1), got %g", level)
	}
	rng := NewSource(seed)
	stats := make([]float64, b)
	for i := range stats {
		stats[i] = stat(ClusterIndices(cl, rng))
	}
	d, err := newDistribution(stat(identity(len(ids))), stats, 0)
	if err != nil {
		return Interval{}, err
	}
	return d.Interval(level)
}

// SharpeDistribution is the block-bootstrap distribution of the Sharpe ratio
// of a return series, scaled by sqrt(periodsPerYear) (pass 1 for the
// per-period ratio; there is no default). Returns are excess returns per
// observation period. Each replicate has the same length as the series, so the
// distribution describes the sampling variability of a Sharpe ratio estimated
// from that many observations; for a sample of a different length, such as a
// short holdout, use SharpeDistributionLen.
//
// A resample can have zero variance, for example an all-flat stretch of a
// strategy that trades rarely. The Sharpe ratio is undefined there; rather
// than failing the whole bootstrap, or dropping the replicate (which would
// bias the lower quantiles upward for sparse strategies), such a replicate is
// valued 0 (no demonstrated edge) and counted in Distribution.Degenerate. The
// original series must itself have a defined Sharpe ratio, or the call fails
// with an error wrapping overfit.ErrZeroVariance.
func SharpeDistribution(returns []float64, c Config, b int, periodsPerYear float64) (Distribution, error) {
	return SharpeDistributionLen(returns, len(returns), c, b, periodsPerYear)
}

// SharpeDistributionLen is SharpeDistribution with replicates of the given
// length (at least 2) drawn from returns. The Sharpe ratio of a sample of
// length L has a standard error that shrinks like 1/sqrt(L), so an interval
// meant to say what a holdout of L observations should look like must be
// drawn at length L, not at the length of the series it was resampled from.
// Distribution.Point is still the Sharpe ratio of the full original series.
func SharpeDistributionLen(returns []float64, length int, c Config, b int, periodsPerYear float64) (Distribution, error) {
	if !(periodsPerYear > 0) || math.IsInf(periodsPerYear, 0) {
		return Distribution{}, invalid("periodsPerYear must be positive and finite, got %g", periodsPerYear)
	}
	point, err := overfit.SharpeAnnualized(returns, periodsPerYear)
	if err != nil {
		return Distribution{}, fmt.Errorf("resample: original series: %w", err)
	}
	n := len(returns)
	if err := c.Validate(n); err != nil {
		return Distribution{}, err
	}
	if length < 2 {
		return Distribution{}, invalid("replicate length must be >= 2, got %d", length)
	}
	if b < 2 {
		return Distribution{}, invalid("need at least 2 replicates, got %d", b)
	}
	scale := math.Sqrt(periodsPerYear)
	rng := NewSource(c.Seed)
	stats := make([]float64, b)
	degenerate := 0
	for i := range stats {
		idx, err := Sequence(n, length, c, rng)
		if err != nil {
			return Distribution{}, err
		}
		m, ss := momentsAt(returns, idx)
		if !(ss > 0) {
			degenerate++
			continue // stats[i] stays 0
		}
		stats[i] = m / math.Sqrt(ss/float64(length-1)) * scale
	}
	return newDistribution(point, stats, degenerate)
}

// SharpeInterval is the percentile Interval of SharpeDistribution.
func SharpeInterval(returns []float64, c Config, b int, level, periodsPerYear float64) (Interval, error) {
	if !(level > 0 && level < 1) {
		return Interval{}, invalid("level must be in (0,1), got %g", level)
	}
	d, err := SharpeDistribution(returns, c, b, periodsPerYear)
	if err != nil {
		return Interval{}, err
	}
	return d.Interval(level)
}

// MeanInterval is the percentile Interval of the mean return under the block
// bootstrap.
func MeanInterval(returns []float64, c Config, b int, level float64) (Interval, error) {
	n := len(returns)
	return Bootstrap(n, c, b, level, func(idx []int) float64 {
		var s float64
		for _, i := range idx {
			s += returns[i]
		}
		return s / float64(len(idx))
	})
}

// momentsAt returns the mean and the sum of squared deviations of
// returns[idx[0]], returns[idx[1]], ...
func momentsAt(returns []float64, idx []int) (mean, ss float64) {
	for _, i := range idx {
		mean += returns[i]
	}
	mean /= float64(len(idx))
	for _, i := range idx {
		d := returns[i] - mean
		ss += d * d
	}
	return mean, ss
}
