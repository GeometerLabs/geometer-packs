package gauntlet

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/GeometerLabs/markets/core/validation/resample"
	"github.com/GeometerLabs/markets/core/validation/superiority"
)

// Benchmark names.
const (
	// BenchmarkBuyAndHold is holding the market benchmark instrument long.
	BenchmarkBuyAndHold = "benchmark_buy_and_hold"
	// BenchmarkBestNull is the best strategy of the null suite: the luckiest
	// of many random-timing strategies on the same market.
	BenchmarkBestNull = "best_null_spec"
)

// NullSuiteSeedVersion stands in for a version ID in the null suite's seed:
// the suite is the same for every strategy, so its seed is not derived from
// the version being judged.
const NullSuiteSeedVersion = "geometer-null-suite/1"

// Benchmark is a daily return series a strategy must beat at G3.
type Benchmark struct {
	Name string
	// Source says what the series is (for example the instrument).
	Source string
	Series Series
}

// SuperioritySettings configures G3's superiority tests and haircut.
type SuperioritySettings struct {
	// Benchmarks are the series to beat. The first is also the market the
	// null suite trades.
	Benchmarks []Benchmark
	// NullSuiteMaxSize and NullSuiteMeanHoldDays define the null suite (see
	// BestNullStrategy). The suite is as large as the search the strategy
	// came out of, the counted trial count, up to NullSuiteMaxSize; a maximum
	// of 0 leaves the best-null benchmark out.
	NullSuiteMaxSize      int
	NullSuiteMeanHoldDays float64
	// HaircutCorrelations are the average correlations among trials the
	// Harvey-Liu haircut is computed at; HaircutSimulations the number of
	// simulated populations behind its Holm and BHY adjustments.
	HaircutCorrelations []float64
	HaircutSimulations  int
}

// SuperiorityResult is G3's evidence against benchmarks and the haircut.
type SuperiorityResult struct {
	Days int `json:"days"`
	// Models are the strategies tested, the baseline first: the baseline,
	// its variants and the family's earlier trials, as PBO ranks them, with
	// scale-equivalent copies folded and those not covering every day left
	// out.
	Models   []string          `json:"models"`
	Folded   map[string]string `json:"folded,omitempty"`
	Excluded []string          `json:"excluded,omitempty"`
	// The bootstrap behind SPA and StepM: its replicates and mean block
	// length, chosen from the baseline's returns like G4's.
	Replicates         int             `json:"replicates"`
	BlockMode          string          `json:"block_mode"`
	BlockDays          float64         `json:"mean_block_days"`
	EstimatedBlockDays *float64        `json:"estimated_block_days,omitempty"`
	Benchmarks         []BenchmarkTest `json:"benchmarks"`
	// TStat is the t-statistic of the baseline's mean daily return.
	TStat   *float64       `json:"t_stat,omitempty"`
	Haircut *HaircutResult `json:"haircut,omitempty"`
}

// BenchmarkTest is the outcome of the tests against one benchmark.
type BenchmarkTest struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	// Sharpe is the benchmark's annualised Sharpe ratio over the days.
	Sharpe       float64                `json:"sharpe"`
	SPAStatistic float64                `json:"spa_statistic"`
	SPA          superiority.SPAPValues `json:"spa_pvalues"`
	// BaselineStepM is the baseline's StepM adjusted p-value; Superior names
	// the models StepM finds better than the benchmark at the gate's level.
	BaselineStepM float64  `json:"baseline_stepm_pvalue"`
	Superior      []string `json:"superior"`
	Seed          uint64   `json:"seed"`
}

// HaircutResult is the Harvey-Liu haircut of the baseline's Sharpe ratio
// swept over the assumed correlation among trials.
type HaircutResult struct {
	// Tests is the number of trials adjusted for: the family's count, before
	// any complexity penalty (that penalty belongs to the deflated Sharpe
	// ratio, and applying it twice would count the same prior twice).
	Tests           int                   `json:"tests"`
	Autocorrelation float64               `json:"autocorrelation"`
	Curve           []superiority.Haircut `json:"curve"`
	// Conservative is the correlation whose BHY-adjusted p-value is the
	// largest, and BHYPValue that p-value: the figure G3 judges.
	Conservative float64 `json:"conservative_correlation"`
	BHYPValue    float64 `json:"bhy_pvalue"`
	Seed         uint64  `json:"seed"`
}

// assessSuperiority measures G3's tests against benchmarks (Hansen's SPA
// and Romano-Wolf StepM), the t-statistic floor and the Harvey-Liu haircut.
//
// Every series is put on the same footing first: each strategy and each
// benchmark is divided by its own standard deviation over the days, so that
// a differential's mean is a difference of Sharpe ratios (comparing means of
// returns at different leverage would reward or punish leverage, not skill;
// a benchmark can be levered to any volatility at no cost). The differential
// of model k against benchmark b on day t is r_kt/s_k - b_t/s_b.
func (a *Assessment) assessSuperiority(in Input) {
	base := in.Baseline.Series
	set := in.Superiority
	sup := &SuperiorityResult{Days: base.Len(), Replicates: in.Bootstrap.Replicates}
	a.Superiority = sup

	if t, err := superiority.TStat(base.Returns); err != nil {
		a.Notes["t_stat"] = err.Error()
	} else {
		sup.TStat = &t
		a.Metrics.TStat = &t
	}
	a.assessHaircut(in, sup)

	missing := func(why string) {
		a.Notes["spa_pvalue"], a.Notes["stepm_pvalue"] = why, why
	}
	if len(set.Benchmarks) == 0 {
		missing("no benchmark was supplied")
		return
	}
	columns := []Column{{Name: in.Baseline.Label, Series: base}}
	for _, p := range in.Perturbed {
		columns = append(columns, Column{Name: p.Label, Series: p.Series})
	}
	columns = append(columns, in.Prior...)
	var used []Column
	var cols [][]float64
	for _, c := range columns {
		r, err := c.Series.ReturnsOn(base.Days)
		if err != nil {
			sup.Excluded = append(sup.Excluded, c.Name)
			continue
		}
		used, cols = append(used, c), append(cols, r)
	}
	if len(used) == 0 || used[0].Name != columns[0].Name || base.Len() < 10 {
		missing("the baseline has too few days to test")
		return
	}
	used, cols, folded, err := foldEquivalent(base.Days, used, cols, in.EquivalenceTolerance)
	if err != nil {
		missing(err.Error())
		return
	}
	sup.Folded = folded
	for _, c := range used {
		sup.Models = append(sup.Models, c.Name)
		standardise(cols[len(sup.Models)-1])
	}
	blk, err := in.Bootstrap.blockFor(base.Returns)
	if err != nil {
		missing(err.Error())
		return
	}
	sup.BlockMode, sup.BlockDays, sup.EstimatedBlockDays = blk.Mode, blk.Days, blk.Estimated

	benchmarks, err := benchmarksOn(base.Days, set, min(max(in.Trials.Counted, 1), set.NullSuiteMaxSize))
	if err != nil {
		missing(err.Error())
		return
	}
	level := in.Thresholds.G3.MaxStepMPValue
	worstSPA, worstStepM := 0.0, 0.0
	for _, b := range benchmarks {
		bench := append([]float64(nil), b.returns...)
		sharpe := AnnualSharpe(bench)
		standardise(bench)
		d := make([][]float64, base.Len())
		for t := range d {
			d[t] = make([]float64, len(cols))
			for k := range cols {
				d[t][k] = cols[k][t] - bench[t]
			}
		}
		seed := Seed(in.VersionID, "g3-superiority:"+b.name)
		r, err := superiority.Test(d, superiority.Bootstrap{Replicates: in.Bootstrap.Replicates, BlockLen: blk.Days, Seed: seed})
		if err != nil {
			missing(fmt.Sprintf("the test against %s: %v", b.name, err))
			sup.Benchmarks = nil
			return
		}
		bt := BenchmarkTest{Name: b.name, Source: b.source, Sharpe: sharpe, SPAStatistic: r.SPA, SPA: r.PValues, BaselineStepM: r.StepM[0], Superior: []string{}, Seed: seed}
		for _, k := range r.Superior(level) {
			bt.Superior = append(bt.Superior, sup.Models[k])
		}
		sup.Benchmarks = append(sup.Benchmarks, bt)
		worstSPA = math.Max(worstSPA, r.PValues.Consistent)
		worstStepM = math.Max(worstStepM, r.StepM[0])
	}
	a.Metrics.SPAPValue = ptr(worstSPA)
	a.Metrics.StepMPValue = ptr(worstStepM)
}

// assessHaircut computes the Harvey-Liu haircut curve of the baseline.
func (a *Assessment) assessHaircut(in Input, sup *SuperiorityResult) {
	const metric = "bhy_pvalue"
	set := in.Superiority
	base := in.Baseline.Series
	if len(set.HaircutCorrelations) == 0 {
		a.Notes[metric] = "no correlation to compute the haircut at"
		return
	}
	rho, err := lagOneAutocorrelation(base.Returns)
	if err != nil {
		a.Notes[metric] = err.Error()
		return
	}
	seed := Seed(in.VersionID, "g3-haircut")
	tests := max(in.Trials.Counted, 1)
	curve, err := superiority.HaircutCurve(superiority.HaircutInput{
		Sharpe: AnnualSharpe(base.Returns), Observations: base.Len(), PeriodsPerYear: PeriodsPerYear, Autocorrelation: rho,
		Tests: tests, Simulations: set.HaircutSimulations, Seed: seed,
	}, set.HaircutCorrelations)
	if err != nil {
		a.Notes[metric] = err.Error()
		return
	}
	h := &HaircutResult{Tests: tests, Autocorrelation: rho, Curve: curve, Seed: seed, BHYPValue: -1}
	for _, c := range curve {
		if c.BHY.PValue > h.BHYPValue {
			h.BHYPValue, h.Conservative = c.BHY.PValue, c.Correlation
		}
	}
	sup.Haircut = h
	a.Metrics.BHYPValue = ptr(h.BHYPValue)
}

// benchmark is one benchmark's returns on the baseline's days.
type benchmark struct {
	name, source string
	returns      []float64
}

// benchmarksOn takes the configured benchmarks' returns on the days, and adds
// the best strategy of a null suite of the given size on the first
// benchmark's market. A benchmark that does not cover every day is an error:
// the tests compare day by day and no day is invented.
//
// The suite is as large as the strategy's own search (its counted trials):
// the strategy is the best of N tries by someone looking at this market, the
// benchmark the best of N tries with no skill at all. A larger suite would
// ask a single idea to beat the luckiest of many monkeys, a selection the
// strategy never had; a smaller one would let a long search pass for skill.
func benchmarksOn(days []time.Time, set SuperioritySettings, size int) ([]benchmark, error) {
	var out []benchmark
	for _, b := range set.Benchmarks {
		r, err := b.Series.ReturnsOn(days)
		if err != nil {
			return nil, fmt.Errorf("benchmark %s does not cover the strategy's days: %v", b.Name, err)
		}
		out = append(out, benchmark{name: b.Name, source: b.Source, returns: r})
	}
	if set.NullSuiteMaxSize > 0 && size > 0 && len(out) > 0 {
		seed := Seed(NullSuiteSeedVersion, "g3-null-suite")
		best, err := BestNullStrategy(out[0].returns, size, set.NullSuiteMeanHoldDays, seed)
		if err != nil {
			return nil, err
		}
		src := fmt.Sprintf("the best by Sharpe ratio (number %d, annualised %.3g) of %d random-timing strategies on %s with a mean holding of %g days, seed %d",
			best.Index, best.Sharpe, size, out[0].source, set.NullSuiteMeanHoldDays, seed)
		out = append(out, benchmark{name: BenchmarkBestNull, source: src, returns: best.Returns})
	}
	return out, nil
}

// NullStrategy is the best strategy of a null suite.
type NullStrategy struct {
	Index   int
	Sharpe  float64 // annualised
	Returns []float64
}

// BestNullStrategy runs a null suite on a market's daily returns and returns
// its best strategy by Sharpe ratio: size strategies, each long or short the
// market one unit, starting on a random side and switching side at the start
// of each day with probability 1/meanHold (so holds are geometric with mean
// meanHold days), all drawn from one generator seeded with seed. None has
// any skill; the best is what luck alone makes of this market over these
// days, which is what a strategy chosen from a search must beat. The null
// pays no costs, which only makes it harder to beat.
//
// It is the cheap, deterministic stand-in for the best spec of the null
// suite run on real data (1,000 random specs; see the research plan): the
// same market, the same days, random timing, the luckiest kept.
func BestNullStrategy(market []float64, size int, meanHold float64, seed uint64) (NullStrategy, error) {
	if size < 1 || !(meanHold >= 1) || len(market) < 2 {
		return NullStrategy{}, errors.New("gauntlet: the null suite needs at least one strategy, a mean hold of at least a day and two days of market returns")
	}
	rng := resample.NewSource(seed)
	p := 1 / meanHold
	best := NullStrategy{Index: -1, Sharpe: math.Inf(-1)}
	r := make([]float64, len(market))
	for i := 0; i < size; i++ {
		side := 1.0
		if rng.IntN(2) == 0 {
			side = -1
		}
		for t, m := range market {
			if t > 0 && rng.Float64() < p {
				side = -side
			}
			r[t] = side * m
		}
		if s := AnnualSharpe(r); s > best.Sharpe {
			best = NullStrategy{Index: i, Sharpe: s, Returns: append([]float64(nil), r...)}
		}
	}
	return best, nil
}

// standardise divides x in place by its sample standard deviation (a flat
// series stays flat).
func standardise(x []float64) {
	n := len(x)
	if n < 2 {
		return
	}
	var m float64
	for _, v := range x {
		m += v
	}
	m /= float64(n)
	var ss float64
	for _, v := range x {
		ss += (v - m) * (v - m)
	}
	sd := math.Sqrt(ss / float64(n-1))
	if !(sd > 0) {
		for i := range x {
			x[i] = 0
		}
		return
	}
	for i := range x {
		x[i] /= sd
	}
}

// lagOneAutocorrelation is the first-order sample autocorrelation (divisor n,
// demeaned).
func lagOneAutocorrelation(x []float64) (float64, error) {
	n := len(x)
	if n < 3 {
		return 0, errors.New("fewer than three daily returns")
	}
	var m float64
	for _, v := range x {
		m += v
	}
	m /= float64(n)
	var c0, c1 float64
	for t, v := range x {
		c0 += (v - m) * (v - m)
		if t > 0 {
			c1 += (v - m) * (x[t-1] - m)
		}
	}
	if !(c0 > 0) {
		return 0, errors.New("the returns have no variance")
	}
	r := c1 / c0
	if !(r > -1 && r < 1) {
		return 0, fmt.Errorf("the autocorrelation %g is degenerate", r)
	}
	return r, nil
}

// BuyAndHold is the daily return series of holding an instrument, from its
// daily closes (ascending): for each day whose previous calendar day also
// has a close, close / previous close - 1. A day without the previous day's
// close gets no return; none is invented. P&L is the return (a unit stake).
func BuyAndHold(closes []DailyClose) (Series, error) {
	var days []time.Time
	var rets []float64
	for i := 1; i < len(closes); i++ {
		prev, cur := closes[i-1], closes[i]
		if !cur.Day.Equal(prev.Day.Add(Day)) || !(prev.Close > 0) {
			continue
		}
		days = append(days, cur.Day)
		rets = append(rets, cur.Close/prev.Close-1)
	}
	if len(days) == 0 {
		return Series{}, fmt.Errorf("%w: no two consecutive daily closes", ErrSeries)
	}
	return NewSeries(days, rets, append([]float64(nil), rets...))
}
