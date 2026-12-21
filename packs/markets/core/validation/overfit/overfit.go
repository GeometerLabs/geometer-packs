// Package overfit implements multiple-testing diagnostics for strategy
// searches: Sharpe ratio estimators, the Probabilistic Sharpe Ratio, the
// Deflated Sharpe Ratio, the minimum track record length and the Probability
// of Backtest Overfitting.
//
// These are diagnostics, not repairs. They estimate how much of an apparent
// edge could be the best of many tries. They do not fix look-ahead,
// survivorship, unrealistic fills or costs, and a high DSR or low PBO on
// contaminated returns is still contaminated. Every DSR and PBO result carries
// the Label constant so a report cannot quote it without the caveat.
//
// Invariants:
//   - Everything is a pure function of its arguments: no clock, no randomness,
//     no I/O, no package-level mutable state.
//   - Returns are EXCESS returns per observation period (net of any financing
//     or risk-free leg and of costs). The package does not subtract a
//     risk-free rate.
//   - Units are explicit. Sharpe, SharpeStats, Summarize, ProbabilisticSharpe,
//     DeflatedSharpe, ExpectedMaxSharpe and MinTrackRecordLength work in
//     PER-PERIOD Sharpe ratios (mean over sample standard deviation of one
//     observation period) and observation counts in the same period. Annualise
//     only for display or for gates stated per year, with Annualize and an
//     explicit periods-per-year argument (252 for daily equity bars, 365 for
//     calendar-day bars, and so on). No periods-per-year value is built in.
//   - Raw kurtosis is used throughout (a normal distribution has 3), never
//     excess kurtosis.
//   - Malformed or non-finite input is an error wrapping ErrInvalidInput; a
//     degenerate series (zero variance) wraps ErrZeroVariance. Nothing is
//     silently defaulted.
//
// References:
//   - Lo, A. (2002). The Statistics of Sharpe Ratios. Financial Analysts
//     Journal 58(4).
//   - Mertens, E. (2002). Comments on variance of the IID estimator in Lo
//     (2002). Working paper.
//   - Bailey, D. and Lopez de Prado, M. (2012). The Sharpe Ratio Efficient
//     Frontier. Journal of Risk 15(2).
//   - Bailey, D. and Lopez de Prado, M. (2014). The Deflated Sharpe Ratio:
//     Correcting for Selection Bias, Backtest Overfitting and Non-Normality.
//     Journal of Portfolio Management 40(5).
//   - Bailey, D., Borwein, J., Lopez de Prado, M. and Zhu, Q. (2017). The
//     Probability of Backtest Overfitting. Journal of Computational Finance
//     20(4).
package overfit

import (
	"errors"
	"fmt"
	"math"
	"sort"
)

// Label must accompany every DSR and PBO figure that is displayed or stored.
const Label = "diagnostic_not_repair: estimates selection-bias risk under stated assumptions; does not correct look-ahead, survivorship, fills or costs"

var (
	// ErrInvalidInput is wrapped by every error caused by malformed, too short
	// or non-finite input, or by parameters outside their domain.
	ErrInvalidInput = errors.New("overfit: invalid input")
	// ErrZeroVariance is wrapped when a Sharpe ratio is requested for a series
	// whose standard deviation is zero, where the ratio is undefined.
	ErrZeroVariance = errors.New("overfit: zero-variance returns")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func checkFinite(r []float64) error {
	for i, v := range r {
		if !finite(v) {
			return invalid("non-finite return at index %d", i)
		}
	}
	return nil
}

// Summary holds the sample statistics that feed the Sharpe-ratio tests. Mean
// and Sharpe use the sample (n-1) standard deviation; Skew and Kurtosis use
// population (divide by n) central moments, as in the published DSR formula.
type Summary struct {
	N        int
	Mean     float64
	StdDev   float64 // sample standard deviation
	Sharpe   float64 // per-period: Mean / StdDev
	Skew     float64
	Kurtosis float64 // raw, normal = 3
}

// Summarize returns the Summary of r. It needs at least 4 finite returns and
// a non-zero variance.
func Summarize(r []float64) (Summary, error) {
	if len(r) < 4 {
		return Summary{}, invalid("need at least 4 returns, have %d", len(r))
	}
	if err := checkFinite(r); err != nil {
		return Summary{}, err
	}
	n := float64(len(r))
	m := mean(r)
	var m2, m3, m4 float64
	for _, v := range r {
		d := v - m
		d2 := d * d
		m2 += d2
		m3 += d2 * d
		m4 += d2 * d2
	}
	m2, m3, m4 = m2/n, m3/n, m4/n
	if !(m2 > 0) {
		return Summary{}, ErrZeroVariance
	}
	sd := math.Sqrt(m2 * n / (n - 1))
	return Summary{
		N: len(r), Mean: m, StdDev: sd, Sharpe: m / sd,
		Skew: m3 / math.Pow(m2, 1.5), Kurtosis: m4 / (m2 * m2),
	}, nil
}

// SharpeStats returns the per-period Sharpe ratio, skewness and raw kurtosis of
// a return series: the three inputs of the Deflated Sharpe Ratio.
func SharpeStats(r []float64) (sr, skew, kurt float64, err error) {
	s, err := Summarize(r)
	if err != nil {
		return 0, 0, 0, err
	}
	return s.Sharpe, s.Skew, s.Kurtosis, nil
}

// Sharpe returns the per-period Sharpe ratio of excess returns r: the mean
// divided by the sample (n-1) standard deviation. It needs at least 2 finite
// returns.
func Sharpe(r []float64) (float64, error) {
	if len(r) < 2 {
		return 0, invalid("need at least 2 returns, have %d", len(r))
	}
	if err := checkFinite(r); err != nil {
		return 0, err
	}
	m := mean(r)
	var ss float64
	for _, v := range r {
		ss += (v - m) * (v - m)
	}
	if !(ss > 0) {
		return 0, ErrZeroVariance
	}
	return m / math.Sqrt(ss/float64(len(r)-1)), nil
}

// SharpeAnnualized returns the Sharpe ratio of r scaled to a year by
// sqrt(periodsPerYear). The scaling assumes serially uncorrelated returns.
func SharpeAnnualized(r []float64, periodsPerYear float64) (float64, error) {
	sr, err := Sharpe(r)
	if err != nil {
		return 0, err
	}
	return Annualize(sr, periodsPerYear)
}

// Annualize converts a per-period Sharpe ratio to an annual one:
// sr * sqrt(periodsPerYear). periodsPerYear must be positive and finite; there
// is no default.
func Annualize(sr, periodsPerYear float64) (float64, error) {
	if !(periodsPerYear > 0) || !finite(periodsPerYear) {
		return 0, invalid("periodsPerYear must be positive and finite, got %g", periodsPerYear)
	}
	return sr * math.Sqrt(periodsPerYear), nil
}

// PerPeriod converts an annual Sharpe ratio to a per-period one:
// annual / sqrt(periodsPerYear). The variance of annual Sharpe ratios divides
// by periodsPerYear.
func PerPeriod(annual, periodsPerYear float64) (float64, error) {
	if !(periodsPerYear > 0) || !finite(periodsPerYear) {
		return 0, invalid("periodsPerYear must be positive and finite, got %g", periodsPerYear)
	}
	return annual / math.Sqrt(periodsPerYear), nil
}

// VarianceOf returns the sample (n-1) variance of xs, for example the
// TrialSRVariance of a set of trial Sharpe ratios. It returns 0 for fewer than
// two values. The sum is taken in sorted order so the result does not depend on
// the order of xs.
func VarianceOf(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	c := append([]float64(nil), xs...)
	sort.Float64s(c)
	m := mean(c)
	var s float64
	for _, v := range c {
		s += (v - m) * (v - m)
	}
	return s / float64(len(c)-1)
}

func mean(xs []float64) float64 {
	var s float64
	for _, v := range xs {
		s += v
	}
	return s / float64(len(xs))
}

// normCDF is the standard normal distribution function.
func normCDF(z float64) float64 { return 0.5 * math.Erfc(-z/math.Sqrt2) }

// normUpper returns z such that P(Z > z) = q, that is Phi^-1(1-q), accurately
// for small q.
func normUpper(q float64) float64 { return math.Sqrt2 * math.Erfcinv(2*q) }
