package gauntlet

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// TrialContext is what the deflation needs to know about the search the
// strategy came out of.
type TrialContext struct {
	// N is the number of strategies the deflated Sharpe ratio is deflated
	// for: Counted, inflated by the complexity penalty (Penalise).
	N int `json:"n"`
	// Counted is the number of strategies tried as counted, before the
	// complexity penalty; ComplexityFactor is the factor N was inflated by
	// (1 when there is no penalty).
	Counted          int     `json:"counted"`
	ComplexityFactor float64 `json:"complexity_factor"`
	// Variance is the variance of the trials' per-period Sharpe ratios, after
	// the floor.
	Variance float64 `json:"variance"`
	// VarianceSource says where Variance came from: "family" when it is the
	// variance of the family's recorded Sharpe ratios, or "floor" when that
	// was smaller than the floor (or there were too few to have one).
	VarianceSource string `json:"variance_source"`
	// Floor is the smallest Variance allowed, 1/T.
	Floor float64 `json:"floor"`
	// Recorded is how many Sharpe ratios the family variance was taken over.
	Recorded int `json:"recorded"`
}

// NewTrialContext builds the context from the family's recorded baseline
// per-period Sharpe ratios (one per distinct spec, including this one) and the
// number of observations behind the Sharpe ratio being judged.
//
// The variance is floored at 1/T, the variance of a Sharpe ratio estimated
// from T observations of a strategy with no edge. A family that has tried few
// strategies has a variance that says almost nothing, and could be near zero
// by luck; the floor keeps it from making the deflation cheap.
func NewTrialContext(n int, familySharpes []float64, t int) (TrialContext, error) {
	if n < 1 || t < 2 {
		return TrialContext{}, fmt.Errorf("gauntlet: trial context needs at least one trial and two observations, got %d and %d", n, t)
	}
	floor := 1 / float64(t)
	v := overfit.VarianceOf(familySharpes)
	tc := TrialContext{N: n, Counted: n, ComplexityFactor: 1, Variance: v, VarianceSource: "family", Floor: floor, Recorded: len(familySharpes)}
	if !(v >= floor) {
		tc.Variance, tc.VarianceSource = floor, "floor"
	}
	return tc, nil
}

// maxPenalisedTrials bounds the inflated trial count; the expected maximum of
// N draws grows like sqrt(2 ln N), so nothing is lost by stopping here.
const maxPenalisedTrials = 1 << 40

// Penalise inflates the trial count for the spec's complexity (research
// upgrade R6): N becomes ceil(Counted * (1 + perDegree * degrees)), where
// degrees is the strategy's degrees of freedom (StrategyMeta.EffectiveDegrees). Every
// degree of freedom is a dial the researcher could have turned while looking
// at the history; each such look is a trial whether or not anyone counted
// it, so each degree is taken to stand for perDegree uncounted trials per
// counted one. The deflated Sharpe ratio then deflates a spec with more dials
// harder. It is a prior, not a measurement: the trials it adds were not
// observed. perDegree 0 leaves N as counted.
func (tc TrialContext) Penalise(degrees int, perDegree float64) (TrialContext, error) {
	if degrees < 0 || !(perDegree >= 0) || math.IsInf(perDegree, 0) {
		return TrialContext{}, fmt.Errorf("gauntlet: the complexity penalty needs degrees >= 0 and a finite rate >= 0, got %d and %g", degrees, perDegree)
	}
	factor := 1 + perDegree*float64(degrees)
	n := math.Ceil(float64(tc.Counted) * factor)
	tc.N, tc.ComplexityFactor = int(math.Min(n, maxPenalisedTrials)), factor
	return tc, nil
}

// DeflatedSharpe is gate G3's first measure.
type DeflatedSharpe struct {
	DSR float64 `json:"dsr"`
	// PSR is the probabilistic Sharpe ratio against zero: the same test with
	// no deflation.
	PSR float64 `json:"psr"`
	// SR0 is the per-period Sharpe ratio the best of N strategies with no
	// edge is expected to show, which the observed one must beat.
	SR0 float64 `json:"expected_max_sharpe"`
	// SR is the per-period Sharpe ratio judged; Skew and Kurtosis (raw) and T
	// are its sample moments and length.
	SR       float64 `json:"sharpe_per_period"`
	Skew     float64 `json:"skew"`
	Kurtosis float64 `json:"kurtosis"`
	T        int     `json:"observations"`
}

// Deflate computes the Deflated Sharpe Ratio of a daily return series against
// the trial context. T is the number of days, not an effective sample size:
// the autocorrelation-aware check is the block bootstrap of G4.
func Deflate(returns []float64, tc TrialContext) (DeflatedSharpe, error) {
	s, err := overfit.Summarize(returns)
	if err != nil {
		return DeflatedSharpe{}, err
	}
	r, err := overfit.DeflatedSharpe(overfit.DSRInput{
		SR: s.Sharpe, T: s.N, Skew: s.Skew, Kurtosis: s.Kurtosis, Trials: tc.N, TrialSRVariance: tc.Variance,
	})
	if err != nil {
		return DeflatedSharpe{}, err
	}
	return DeflatedSharpe{DSR: r.DSR, PSR: r.PSRvsZero, SR0: r.ExpectedMaxSR, SR: s.Sharpe, Skew: s.Skew, Kurtosis: s.Kurtosis, T: s.N}, nil
}

// Column is one strategy's daily series in the matrix PBO ranks.
type Column struct {
	Name   string
	Series Series
}

// Overfitting is gate G3's second measure.
type Overfitting struct {
	PBO float64 `json:"pbo"`
	// Partitions is S, the number of blocks the rows are cut into.
	Partitions int `json:"partitions"`
	// Rows is the number of days used; Columns names the strategies ranked.
	Rows    int      `json:"rows"`
	Columns []string `json:"columns"`
	// Excluded names the strategies left out because their series does not
	// cover every row.
	Excluded []string `json:"excluded,omitempty"`
	// Folded maps each strategy left out as a scale-equivalent copy of an
	// earlier one (overfit.EquivalentColumns) to the one it was folded into.
	Folded map[string]string `json:"folded,omitempty"`
}

// ErrOverfitting is wrapped when the matrix cannot be built.
var ErrOverfitting = errors.New("gauntlet: probability of backtest overfitting")

// ProbabilityOfOverfitting runs combinatorially symmetric cross-validation
// over the daily returns of the baseline (column 0) and the other strategies,
// ranked by Sharpe ratio, on the days of the baseline. A column whose series
// does not cover every one of those days is left out and named, not padded
// with zeros. A column that is a positive multiple of an earlier one within
// tol (overfit.EquivalentColumns) is folded into it and named: copies tie up
// to rounding noise and would make PBO count a robust strategy as overfit.
// S is 16, or the largest even number for which there are at least two days
// per block per side.
func ProbabilityOfOverfitting(days []time.Time, columns []Column, maxPartitions int, tol float64) (Overfitting, error) {
	if len(columns) < 2 {
		return Overfitting{}, fmt.Errorf("%w: need at least two strategies, have %d", ErrOverfitting, len(columns))
	}
	s := maxPartitions
	for s > 2 && len(days) < 2*s {
		s -= 2
	}
	if s < 4 || len(days) < 2*s {
		return Overfitting{}, fmt.Errorf("%w: %d days are too few to cross-validate", ErrOverfitting, len(days))
	}
	var used []Column
	var cols [][]float64
	var excluded []string
	for _, c := range columns {
		r, err := c.Series.ReturnsOn(days)
		if err != nil {
			excluded = append(excluded, c.Name)
			continue
		}
		used = append(used, c)
		cols = append(cols, r)
	}
	if len(used) < 2 || used[0].Name != columns[0].Name {
		return Overfitting{}, fmt.Errorf("%w: fewer than two strategies cover the baseline's days", ErrOverfitting)
	}
	used, cols, folded, err := foldEquivalent(days, used, cols, tol)
	if err != nil {
		return Overfitting{}, fmt.Errorf("%w: %v", ErrOverfitting, err)
	}
	if len(used) < 2 {
		return Overfitting{}, fmt.Errorf("%w: fewer than two different strategies remain once scale-equivalent copies are folded (%d folded)", ErrOverfitting, len(folded))
	}
	matrix := make([][]float64, len(days))
	for t := range days {
		matrix[t] = make([]float64, len(cols))
		for j := range cols {
			matrix[t][j] = cols[j][t]
		}
	}
	res, err := overfit.PBO(matrix, s, overfit.MetricSharpe)
	if err != nil {
		return Overfitting{}, fmt.Errorf("%w: %v", ErrOverfitting, err)
	}
	out := Overfitting{PBO: res.PBO, Partitions: s, Rows: len(days), Excluded: excluded, Folded: folded}
	for _, c := range used {
		out.Columns = append(out.Columns, c.Name)
	}
	if math.IsNaN(out.PBO) {
		return Overfitting{}, fmt.Errorf("%w: undefined", ErrOverfitting)
	}
	return out, nil
}

// foldEquivalent removes the columns that are scale-equivalent copies of an
// earlier column (overfit.EquivalentColumns with tol) and returns the kept
// columns, their returns and a map from each folded name to the kept one.
// cols[j] holds column j's returns on days.
func foldEquivalent(days []time.Time, used []Column, cols [][]float64, tol float64) ([]Column, [][]float64, map[string]string, error) {
	if len(used) == 0 {
		return used, cols, nil, nil
	}
	matrix := make([][]float64, len(days))
	for t := range days {
		matrix[t] = make([]float64, len(cols))
		for j := range cols {
			matrix[t][j] = cols[j][t]
		}
	}
	keep, of, err := overfit.EquivalentColumns(matrix, tol)
	if err != nil {
		return nil, nil, nil, err
	}
	var folded map[string]string
	for j, k := range of {
		if k != j {
			if folded == nil {
				folded = map[string]string{}
			}
			folded[used[j].Name] = used[k].Name
		}
	}
	outUsed := make([]Column, len(keep))
	outCols := make([][]float64, len(keep))
	for i, j := range keep {
		outUsed[i], outCols[i] = used[j], cols[j]
	}
	return outUsed, outCols, folded, nil
}
