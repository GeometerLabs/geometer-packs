package validation_test

import (
	"math"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/cvpaths"
	"github.com/GeometerLabs/markets/core/validation/folds"
	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
	"github.com/GeometerLabs/markets/core/validation/robustness"
	"github.com/GeometerLabs/markets/core/validation/superiority"
)

// The statistics compose into the gauntlet's evidence. A search over 60
// strategies on 1000 daily observations is run twice: once where every strategy
// is noise (the best of them is selected) and once where one strategy carries a
// real drift. The null selection must be stopped by G3 (and say why); the
// planted drift must clear G2, G3 and G4 end to end.
const (
	days           = 1000
	trialCount     = 60
	periodsPerYear = 365.0 // daily bars of a 24/7 market
)

var start = time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)

func search(seed uint64, drift float64, planted int) (times []time.Time, m [][]float64) {
	r := prng.New(seed)
	times = make([]time.Time, days)
	m = make([][]float64, days)
	for i := range m {
		times[i] = start.AddDate(0, 0, i)
		m[i] = make([]float64, trialCount)
		for j := range m[i] {
			m[i][j] = 0.01 * r.NormFloat64()
			if j == planted {
				m[i][j] += drift
			}
		}
	}
	return times, m
}

func column(m [][]float64, j int) []float64 {
	out := make([]float64, len(m))
	for i := range m {
		out[i] = m[i][j]
	}
	return out
}

// unitVol divides a series by its sample standard deviation.
func unitVol(x []float64) []float64 {
	var mean, ss float64
	for _, v := range x {
		mean += v / float64(len(x))
	}
	for _, v := range x {
		ss += (v - mean) * (v - mean)
	}
	sd := math.Sqrt(ss / float64(len(x)-1))
	out := make([]float64, len(x))
	for i, v := range x {
		out[i] = v / sd
	}
	return out
}

// evidence runs the pipeline for the best-Sharpe strategy of a search.
func evidence(t *testing.T, times []time.Time, m [][]float64) gates.Metrics {
	t.Helper()
	trialSharpes := make([]float64, trialCount)
	best := 0
	for j := range trialSharpes {
		sr, err := overfit.Sharpe(column(m, j))
		if err != nil {
			t.Fatal(err)
		}
		trialSharpes[j] = sr
		if sr > trialSharpes[best] {
			best = j
		}
	}
	ret := column(m, best)
	var met gates.Metrics

	// G1: expectancy and evidence volume. Independent bets come from the
	// effective sample size of the P&L series.
	sum := 0.0
	for _, v := range ret {
		sum += v
	}
	met.Expectancy = gates.F(sum / float64(len(ret)))
	met.Trades = gates.N(len(ret))
	met.IndependentBets = gates.F(resample.EffectiveSampleSize(ret, 0))

	// G2: purged walk-forward with a 5-day label horizon.
	fs, err := folds.WalkForward(folds.FromTimes(times), folds.WalkForwardConfig{
		Mode: folds.Expanding, TrainLen: 250 * 24 * time.Hour, TestLen: 125 * 24 * time.Hour,
		Purge: 5 * 24 * time.Hour, Embargo: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	var pooled []float64
	for _, f := range fs {
		oos := make([]float64, len(f.Test))
		for k, i := range f.Test {
			oos[k] = ret[i]
		}
		sr, err := overfit.Sharpe(oos)
		if err != nil {
			t.Fatal(err)
		}
		met.FoldOOSSharpes = append(met.FoldOOSSharpes, sr)
		pooled = append(pooled, oos...)
	}
	pooledSR, err := overfit.SharpeAnnualized(pooled, periodsPerYear)
	if err != nil {
		t.Fatal(err)
	}
	met.PooledOOSSharpe = gates.F(pooledSR)
	met.SharpePeriodsPerYear = gates.F(periodsPerYear)

	// G2: combinatorial purged cross-validation of the selection itself:
	// on each split the search picks its best strategy on the training
	// groups, and the held-out groups say how that choice did.
	paths, err := cvpaths.Build(m, folds.FromTimes(times), folds.CPCVConfig{Groups: 10, TestGroups: 2, Purge: 5 * 24 * time.Hour, Embargo: 24 * time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	met.CPCVPathSharpe = &gates.Quantile{Level: 0.1, Value: paths.Quantile(0.1) * math.Sqrt(periodsPerYear)}

	// G3: deflate by the whole search, and measure overfitting across it.
	dsr, err := overfit.DeflatedSharpeOf(ret, trialSharpes)
	if err != nil {
		t.Fatal(err)
	}
	pbo, err := overfit.PBO(m, 8, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	met.DSR, met.PBO = gates.F(dsr.DSR), gates.F(pbo.PBO)

	// G3: superiority over a benchmark market with no drift, with every
	// strategy of the search in the test, and the haircut for 60 trials.
	mkt := prng.New(77)
	bench := make([]float64, days)
	for i := range bench {
		bench[i] = 0.02 * mkt.NormFloat64()
	}
	zb := unitVol(bench)
	zs := make([][]float64, trialCount)
	for j := range zs {
		zs[j] = unitVol(column(m, j))
	}
	d := make([][]float64, days)
	for i := range d {
		d[i] = make([]float64, trialCount)
		for j := range d[i] {
			d[i][j] = zs[j][i] - zb[i]
		}
	}
	sup, err := superiority.Test(d, superiority.Bootstrap{Replicates: 500, BlockLen: 5, Seed: 2})
	if err != nil {
		t.Fatal(err)
	}
	met.SPAPValue, met.StepMPValue = gates.F(sup.PValues.Consistent), gates.F(sup.StepM[best])
	tstat, err := superiority.TStat(ret)
	if err != nil {
		t.Fatal(err)
	}
	met.TStat = gates.F(tstat)
	annual, _ := overfit.SharpeAnnualized(ret, periodsPerYear)
	curve, err := superiority.HaircutCurve(superiority.HaircutInput{Sharpe: annual, Observations: days, PeriodsPerYear: periodsPerYear, Tests: trialCount, Simulations: 300, Seed: 3},
		[]float64{0.2, 0.5, 0.8})
	if err != nil {
		t.Fatal(err)
	}
	worst := 0.0
	for _, h := range curve {
		worst = math.Max(worst, h.BHY.PValue)
	}
	met.BHYPValue = gates.F(worst)

	// G4: bootstrap lower tail, concentration, cost stress, perturbation.
	dist, err := resample.SharpeDistribution(ret, resample.Config{Scheme: resample.StationaryBlock, BlockLen: 5, Seed: 1}, 1000, periodsPerYear)
	if err != nil {
		t.Fatal(err)
	}
	met.BootstrapSharpe = &gates.Quantile{Level: 0.05, Value: dist.Quantile(0.05)}
	month, err := robustness.ByMonth(times, ret)
	if err != nil {
		met.MaxMonthShare = nil // total P&L not positive: no share is defined
	} else {
		met.MaxMonthShare = gates.F(month.Largest.Share)
	}
	labels := make([]string, days)
	for i := range labels {
		labels[i] = []string{"regime-a", "regime-b", "regime-c", "regime-d"}[i*4/days]
	}
	if reg, err := robustness.ByLabel(ret, labels); err == nil {
		met.MaxRegimeShare = gates.F(reg.Largest.Share)
	}
	costRun := func(multiplier float64) robustness.CostRun {
		net := make([]float64, len(ret))
		var total float64
		for i, v := range ret {
			net[i] = v - 0.0002*multiplier
			total += net[i]
		}
		sr, err := overfit.SharpeAnnualized(net, periodsPerYear)
		if err != nil {
			t.Fatal(err)
		}
		return robustness.CostRun{Multiplier: multiplier, NetPnL: total, Sharpe: sr}
	}
	cc, err := robustness.CostMultiplierCheck(costRun(1), costRun(2))
	if err != nil {
		t.Fatal(err)
	}
	met.CostFactor, met.NetPnLAtCostFactor = gates.F(cc.Factor), gates.F(cc.Stressed.NetPnL)
	// Perturbed reruns: the parameter that sets the position size moves by
	// plus and minus 20%, scaling the return stream.
	lo, hi, _ := robustness.Perturb(1, 0.2)
	base, _ := overfit.SharpeAnnualized(ret, periodsPerYear)
	scaledSharpe := func(k float64) float64 {
		r := make([]float64, len(ret))
		for i, v := range ret {
			r[i] = v*k - 0.0001*(k-1)*(k-1) // a mild cost of mis-sizing
		}
		sr, _ := overfit.SharpeAnnualized(r, periodsPerYear)
		return sr
	}
	if rt, err := robustness.SharpeRetention(base, map[string]float64{"size-20%": scaledSharpe(lo), "size+20%": scaledSharpe(hi)}); err == nil {
		met.ParameterPerturbation = gates.F(0.2)
		met.ParameterSharpeRetention = gates.F(rt.Min.Ratio)
	}
	audit(&met, ret, base)
	return met
}

// audit adds the memorisation audit and the negative controls of G4 for a
// strategy's daily returns. Here the strategy is its return stream, so the
// stand-ins are: perturbed data adds noise of a fifth of the returns'
// spread to each day; a random walk is two fresh noise columns of the same
// spread with no drift (what the strategy would earn with nothing to find);
// and each of nine controls flips the sign of every day's return by a fair
// coin, which keeps the spread and removes the drift. The rank p-value is
// (1 + controls at or above the real Sharpe) / (1 + controls).
func audit(met *gates.Metrics, ret []float64, base float64) {
	r := prng.New(17)
	sd := 0.0
	for _, v := range ret {
		sd += v * v
	}
	sd = math.Sqrt(sd / float64(len(ret)))
	noisy := make([]float64, len(ret))
	for i, v := range ret {
		noisy[i] = v + 0.2*sd*r.NormFloat64()
	}
	if sr, err := overfit.SharpeAnnualized(noisy, periodsPerYear); err == nil && base > 0 {
		met.PerturbedSharpeRetention = gates.F(sr / base)
	}
	var walk float64
	for k := 0; k < 2; k++ {
		col := make([]float64, len(ret))
		for i := range col {
			col[i] = sd * r.NormFloat64()
		}
		sr, _ := overfit.SharpeAnnualized(col, periodsPerYear)
		walk += sr / 2
	}
	met.RandomWalkSharpe = gates.F(walk)
	const controls = 9
	above := 0
	for k := 0; k < controls; k++ {
		flipped := make([]float64, len(ret))
		for i, v := range ret {
			if r.Float64() < 0.5 {
				v = -v
			}
			flipped[i] = v
		}
		if sr, _ := overfit.SharpeAnnualized(flipped, periodsPerYear); sr >= base {
			above++
		}
	}
	met.NegativeControls = gates.N(controls)
	met.NegativeControlP = gates.F(float64(1+above) / float64(1+controls))
}

func TestGauntletStopsTheBestOfNoise(t *testing.T) {
	times, m := search(5, 0, -1)
	met := evidence(t, times, m)
	th := gates.DefaultThresholds()
	r := gates.Evaluate(th.G3, met)
	if r.Passed {
		t.Fatalf("the best of %d noise strategies passed G3: DSR %.3f PBO %.3f", trialCount, *met.DSR, *met.PBO)
	}
	found := false
	for _, rs := range r.Reasons {
		found = found || rs.Code == gates.CodeDSRBelowMinimum
	}
	if !found {
		t.Fatalf("G3 failed without citing the DSR: %v", r.Reasons)
	}
	for _, rs := range r.Reasons {
		t.Log(rs.String())
	}
}

func TestGauntletPassesAPlantedDrift(t *testing.T) {
	times, m := search(5, 0.0035, 7)
	met := evidence(t, times, m)
	for _, g := range gates.DefaultThresholds().Gates() {
		if g.ID() == gates.IDG5 {
			continue // no holdout in this synthetic run
		}
		if r := gates.Evaluate(g, met); !r.Passed {
			for _, rs := range r.Reasons {
				t.Log(rs.String())
			}
			t.Fatalf("%s failed on a planted drift", g.ID())
		}
	}
}

func TestEvidenceIsReproducible(t *testing.T) {
	times, m := search(3, 0.003, 4)
	a := evidence(t, times, m)
	b := evidence(t, times, m)
	if *a.DSR != *b.DSR || *a.PBO != *b.PBO || a.BootstrapSharpe.Value != b.BootstrapSharpe.Value || *a.PooledOOSSharpe != *b.PooledOOSSharpe {
		t.Fatal("pipeline output differs between identical runs")
	}
}
