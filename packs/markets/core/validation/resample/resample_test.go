package resample_test

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %.12g, want %.12g (tol %g)", name, got, want, tol)
	}
}

func TestCircularBlockStructureAndSeedStability(t *testing.T) {
	cfg := resample.Config{Scheme: resample.CircularBlock, BlockLen: 3, Seed: 5}
	a, err := resample.Indices(10, cfg, resample.NewSource(cfg.Seed))
	if err != nil || len(a) != 10 {
		t.Fatal(err, a)
	}
	// Structure: each aligned run of 3 consists of consecutive indices mod 10.
	for s := 0; s < 10; s += 3 {
		for k := 1; k < 3 && s+k < 10; k++ {
			if a[s+k] != (a[s+k-1]+1)%10 {
				t.Fatalf("block starting at %d is not contiguous: %v", s, a)
			}
		}
	}
	b, _ := resample.Indices(10, cfg, resample.NewSource(cfg.Seed))
	c, _ := resample.Indices(10, cfg, resample.NewSource(cfg.Seed+1))
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Fatal("same seed, different resample")
	}
	if fmt.Sprint(a) == fmt.Sprint(c) {
		t.Fatal("different seeds, identical resample")
	}
}

// The whole pipeline (seed expansion, bounded draws, block assembly) is pinned
// so a refactor cannot silently change every stored bootstrap result.
func TestIndicesRegression(t *testing.T) {
	circ, _ := resample.Indices(12, resample.Config{Scheme: resample.CircularBlock, BlockLen: 4, Seed: 2024}, resample.NewSource(2024))
	stat, _ := resample.Indices(12, resample.Config{Scheme: resample.StationaryBlock, BlockLen: 4, Seed: 2024}, resample.NewSource(2024))
	wantCirc := goldenCircular
	wantStat := goldenStationary
	if !reflect.DeepEqual(circ, wantCirc) {
		t.Fatalf("circular = %v, want %v", circ, wantCirc)
	}
	if !reflect.DeepEqual(stat, wantStat) {
		t.Fatalf("stationary = %v, want %v", stat, wantStat)
	}
}

func TestIndicesRangeAndLength(t *testing.T) {
	for _, scheme := range []resample.Scheme{resample.CircularBlock, resample.StationaryBlock} {
		for _, n := range []int{2, 7, 50} {
			for _, bl := range []float64{1, 2.5, float64(n)} {
				if bl > float64(n) {
					continue
				}
				cfg := resample.Config{Scheme: scheme, BlockLen: bl, Seed: 1}
				rng := resample.NewSource(1)
				for rep := 0; rep < 20; rep++ {
					idx, err := resample.Indices(n, cfg, rng)
					if err != nil {
						t.Fatal(err)
					}
					if len(idx) != n {
						t.Fatalf("len %d", len(idx))
					}
					for _, v := range idx {
						if v < 0 || v >= n {
							t.Fatalf("%s n=%d bl=%g: index %d out of range", scheme, n, bl, v)
						}
					}
				}
				seq, err := resample.Sequence(n, 3*n+1, cfg, rng)
				if err != nil || len(seq) != 3*n+1 {
					t.Fatal(err, len(seq))
				}
			}
		}
	}
}

func TestStationaryBlockMeanLength(t *testing.T) {
	// Expected number of runs: a new block starts with probability 1/L per step,
	// so about n/L runs; with L=10 and n=20000, runs ~ 2000 (+1 for the first).
	cfg := resample.Config{Scheme: resample.StationaryBlock, BlockLen: 10, Seed: 1}
	idx, err := resample.Indices(20000, cfg, resample.NewSource(1))
	if err != nil {
		t.Fatal(err)
	}
	breaks := 0
	for i := 1; i < len(idx); i++ {
		if idx[i] != (idx[i-1]+1)%20000 {
			breaks++
		}
	}
	if breaks < 1800 || breaks > 2200 {
		t.Fatalf("restarts = %d, want about 2000", breaks)
	}
}

func TestBootstrapSEMatchesIIDTheory(t *testing.T) {
	// 1..100: population sd = sqrt((100^2-1)/12) = 28.8661; iid bootstrap SE of
	// the mean = sd/sqrt(100) = 2.88661 (hand).
	x := make([]float64, 100)
	for i := range x {
		x[i] = float64(i + 1)
	}
	mean := func(idx []int) float64 {
		var s float64
		for _, i := range idx {
			s += x[i]
		}
		return s / float64(len(idx))
	}
	iv, err := resample.Bootstrap(100, resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 9}, 4000, 0.95, mean)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(iv.Point-50.5) > 1e-12 || math.Abs(iv.SE-2.88661)/2.88661 > 0.05 {
		t.Fatalf("%+v", iv)
	}
	if !(iv.Lo < 50.5 && 50.5 < iv.Hi) {
		t.Fatalf("interval excludes the point: %+v", iv)
	}
	if iv.Replicates != 4000 || iv.Level != 0.95 {
		t.Fatalf("%+v", iv)
	}
	again, _ := resample.Bootstrap(100, resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 9}, 4000, 0.95, mean)
	if again != iv {
		t.Fatal("bootstrap not seed-stable")
	}
	// A trending series has strong dependence: block bootstrap SE exceeds iid SE.
	blk, _ := resample.Bootstrap(100, resample.Config{Scheme: resample.CircularBlock, BlockLen: 20, Seed: 9}, 4000, 0.95, mean)
	if !(blk.SE > 1.5*iv.SE) {
		t.Fatalf("block SE %g not larger than iid SE %g on a trend", blk.SE, iv.SE)
	}
}

func TestInvalidConfigs(t *testing.T) {
	rng := resample.NewSource(1)
	good := resample.Config{Scheme: resample.CircularBlock, BlockLen: 2}
	for name, c := range map[string]resample.Config{
		"block < 1":     {Scheme: resample.CircularBlock, BlockLen: 0.5},
		"block > n":     {Scheme: resample.CircularBlock, BlockLen: 11},
		"NaN block":     {Scheme: resample.CircularBlock, BlockLen: math.NaN()},
		"unknown":       {Scheme: "bogus", BlockLen: 2},
		"empty scheme":  {BlockLen: 2},
		"zero block":    {Scheme: resample.StationaryBlock},
		"negative size": {Scheme: resample.StationaryBlock, BlockLen: -3},
	} {
		if _, err := resample.Indices(10, c, rng); !errors.Is(err, resample.ErrInvalidInput) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
	if _, err := resample.Indices(1, good, rng); !errors.Is(err, resample.ErrInvalidInput) {
		t.Fatal("n=1 accepted")
	}
	if _, err := resample.Sequence(10, 0, good, rng); err == nil {
		t.Fatal("zero length accepted")
	}
	stat := func([]int) float64 { return 0 }
	if _, err := resample.BootstrapClusters([]string{"a", "a"}, 1, 100, 0.9, stat); err == nil {
		t.Fatal("single cluster accepted")
	}
	if _, err := resample.Bootstrap(10, good, 1, 0.9, stat); err == nil {
		t.Fatal("one replicate accepted")
	}
	for _, lvl := range []float64{0, 1, -0.1, 1.5, math.NaN()} {
		if _, err := resample.Bootstrap(10, good, 10, lvl, stat); err == nil {
			t.Fatalf("level %v accepted", lvl)
		}
	}
	if _, err := resample.Bootstrap(10, good, 10, 0.9, func([]int) float64 { return math.NaN() }); !errors.Is(err, resample.ErrNonFinite) {
		t.Fatalf("NaN statistic: %v", err)
	}
	// A statistic that is finite on the original sample but not on a replicate
	// is an error, not a silently dropped replicate. (An iid resample of 10 is
	// the identity with probability 10^-10, so with a fixed seed this is
	// deterministic.)
	isIdentity := func(idx []int) bool {
		for i, v := range idx {
			if v != i {
				return false
			}
		}
		return true
	}
	iid := resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 3}
	if _, err := resample.Bootstrap(10, iid, 10, 0.9, func(idx []int) float64 {
		if isIdentity(idx) {
			return 1
		}
		return math.Inf(1)
	}); !errors.Is(err, resample.ErrNonFinite) {
		t.Fatalf("Inf replicate: %v", err)
	}
}

func TestClusterBootstrapKeepsClustersWhole(t *testing.T) {
	ids := []string{"d1", "d1", "d1", "d2", "d2", "d3"}
	cl := resample.Clusters(ids)
	if len(cl) != 3 || len(cl[0]) != 3 || len(cl[1]) != 2 || len(cl[2]) != 1 {
		t.Fatalf("%v", cl)
	}
	rng := resample.NewSource(2)
	for i := 0; i < 50; i++ {
		got := resample.ClusterIndices(cl, rng)
		// Index 0 appears iff cluster d1 was drawn, and then with 1 and 2 beside it.
		count := map[int]int{}
		for _, j := range got {
			count[j]++
		}
		if count[0] != count[1] || count[1] != count[2] || count[3] != count[4] {
			t.Fatalf("cluster split apart: %v", got)
		}
	}
}

func TestQuantileAndIntervalByHand(t *testing.T) {
	d := resample.Distribution{Point: 3, Stats: []float64{1, 2, 3, 4, 5}}
	near(t, "median", d.Quantile(0.5), 3, 1e-15)
	near(t, "q25", d.Quantile(0.25), 2, 1e-15)
	near(t, "q10", d.Quantile(0.1), 1.4, 1e-12) // 1 + 0.4*(2-1)
	near(t, "min", d.Quantile(0), 1, 0)
	near(t, "max", d.Quantile(1), 5, 0)
	if !math.IsNaN(d.Quantile(1.1)) || !math.IsNaN(d.Quantile(-0.1)) || !math.IsNaN(resample.Distribution{}.Quantile(0.5)) {
		t.Fatal("out-of-range quantile should be NaN")
	}
	near(t, "SE", d.SE(), math.Sqrt(2.5), 1e-12)
	iv, err := d.Interval(0.5) // quartiles
	if err != nil {
		t.Fatal(err)
	}
	near(t, "lo", iv.Lo, 2, 1e-12)
	near(t, "hi", iv.Hi, 4, 1e-12)
	if iv.Replicates != 5 || iv.Point != 3 || iv.Level != 0.5 {
		t.Fatalf("%+v", iv)
	}
	if _, err := d.Interval(1); err == nil {
		t.Fatal("level 1 accepted")
	}
}

// ---- Sharpe and mean intervals ----------------------------------------------

func gaussianReturns(seed uint64, n int, mu, sigma float64) []float64 {
	rng := resample.NewSource(seed)
	r := make([]float64, n)
	for i := range r {
		r[i] = mu + sigma*rng.NormFloat64()
	}
	return r
}

func TestSharpeIntervalMatchesAsymptoticTheoryOnIID(t *testing.T) {
	// iid N(mu, sigma): the per-period Sharpe has standard error close to
	// sqrt((1 + SR^2/2)/(T-1)) (Lo 2002). With T=2000 and SR~0.1 that is 0.0224.
	r := gaussianReturns(11, 2000, 0.001, 0.01)
	sr, _ := overfit.Sharpe(r)
	cfg := resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 3}
	iv, err := resample.SharpeInterval(r, cfg, 3000, 0.9, 1)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "point", iv.Point, sr, 1e-12)
	se, _ := overfit.SharpeStdErr(sr, len(r), 0, 3)
	if math.Abs(iv.SE-se)/se > 0.12 {
		t.Fatalf("bootstrap SE %g vs theory %g", iv.SE, se)
	}
	if !(iv.Lo < iv.Point && iv.Point < iv.Hi) {
		t.Fatalf("%+v", iv)
	}
	// The 90% interval is about +-1.645 SE wide.
	near(t, "half width", (iv.Hi-iv.Lo)/2, 1.645*se, 0.2*1.645*se)
	if iv.Degenerate != 0 {
		t.Fatalf("degenerate = %d", iv.Degenerate)
	}
}

func TestSharpeIntervalScalesWithPeriodsPerYear(t *testing.T) {
	r := gaussianReturns(12, 500, 0.001, 0.01)
	cfg := resample.Config{Scheme: resample.StationaryBlock, BlockLen: 5, Seed: 8}
	per, err := resample.SharpeInterval(r, cfg, 500, 0.9, 1)
	if err != nil {
		t.Fatal(err)
	}
	ann, err := resample.SharpeInterval(r, cfg, 500, 0.9, 365)
	if err != nil {
		t.Fatal(err)
	}
	k := math.Sqrt(365)
	near(t, "point", ann.Point, per.Point*k, 1e-9)
	near(t, "lo", ann.Lo, per.Lo*k, 1e-9)
	near(t, "hi", ann.Hi, per.Hi*k, 1e-9)
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if _, err := resample.SharpeInterval(r, cfg, 100, 0.9, bad); !errors.Is(err, resample.ErrInvalidInput) {
			t.Fatalf("periodsPerYear %v: %v", bad, err)
		}
	}
}

func TestSharpeLowerBoundSeparatesNullFromEdge(t *testing.T) {
	cfg := resample.Config{Scheme: resample.CircularBlock, BlockLen: 5, Seed: 21}
	// No edge: the 5th percentile (Lo of a 90% interval) is below zero.
	null := gaussianReturns(5, 1000, 0, 0.01)
	d, err := resample.SharpeDistribution(null, cfg, 2000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !(d.Quantile(0.05) < 0) {
		t.Fatalf("null 5th percentile %g", d.Quantile(0.05))
	}
	// Strong edge (per-period Sharpe 0.25): the 5th percentile is positive.
	edge := gaussianReturns(5, 1000, 0.0025, 0.01)
	d, err = resample.SharpeDistribution(edge, cfg, 2000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !(d.Quantile(0.05) > 0) {
		t.Fatalf("edge 5th percentile %g", d.Quantile(0.05))
	}
	iv, _ := d.Interval(0.9)
	near(t, "Lo is the 5th percentile", iv.Lo, d.Quantile(0.05), 0)
	near(t, "Hi is the 95th percentile", iv.Hi, d.Quantile(0.95), 0)
}

func TestSharpeIntervalDeterministicBySeed(t *testing.T) {
	r := gaussianReturns(2, 300, 0.0005, 0.01)
	cfg := resample.Config{Scheme: resample.StationaryBlock, BlockLen: 4, Seed: 77}
	a, _ := resample.SharpeInterval(r, cfg, 400, 0.95, 1)
	b, _ := resample.SharpeInterval(r, cfg, 400, 0.95, 1)
	if a != b {
		t.Fatal("same seed, different interval")
	}
	cfg.Seed = 78
	c, _ := resample.SharpeInterval(r, cfg, 400, 0.95, 1)
	if a == c {
		t.Fatal("different seeds, identical interval")
	}
	// Wider level, wider interval.
	w, _ := resample.SharpeInterval(r, resample.Config{Scheme: resample.StationaryBlock, BlockLen: 4, Seed: 77}, 400, 0.99, 1)
	if !(w.Lo <= a.Lo && w.Hi >= a.Hi) {
		t.Fatalf("99%% %+v does not contain 95%% %+v", w, a)
	}
}

func TestSharpeDegenerateReplicatesAreCountedNotDropped(t *testing.T) {
	// A strategy that is flat on 97 of 100 periods and wins on 3: an iid
	// resample of 100 draws is all-flat with probability 0.97^100 = 4.8%.
	r := make([]float64, 100)
	r[10], r[40], r[70] = 0.02, 0.01, 0.03
	cfg := resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 4}
	d, err := resample.SharpeDistribution(r, cfg, 2000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if d.Replicates() != 2000 {
		t.Fatalf("replicates = %d, want all 2000 kept", d.Replicates())
	}
	// Binomial(2000, 0.048): mean 96, sd 9.6.
	if d.Degenerate < 60 || d.Degenerate > 135 {
		t.Fatalf("degenerate = %d, want about 96", d.Degenerate)
	}
	iv, _ := d.Interval(0.9)
	if iv.Degenerate != d.Degenerate {
		t.Fatalf("interval does not report degenerate replicates: %+v", iv)
	}
	if math.IsNaN(iv.Lo) || math.IsInf(iv.Lo, 0) {
		t.Fatalf("%+v", iv)
	}
	// Degenerate replicates are zero, and zero is not a demonstrated edge: the
	// 4.8% mass at zero lies below the 5th percentile only marginally, so the
	// lower tail is not pushed above zero by dropping them.
	zeros := 0
	for _, v := range d.Stats {
		if v == 0 {
			zeros++
		}
	}
	if zeros < d.Degenerate {
		t.Fatalf("%d zeros < %d degenerate", zeros, d.Degenerate)
	}
	// An all-flat original series has no Sharpe ratio: an error, not zero.
	if _, err := resample.SharpeDistribution(make([]float64, 50), cfg, 100, 1); !errors.Is(err, overfit.ErrZeroVariance) {
		t.Fatalf("flat original: %v", err)
	}
}

func TestMeanIntervalAndBlockWidening(t *testing.T) {
	// AR(1) returns with positive autocorrelation: the mean's true SE exceeds
	// the iid SE, so block-bootstrap intervals are wider than iid ones.
	rng := resample.NewSource(6)
	r := make([]float64, 2000)
	for i := 1; i < len(r); i++ {
		r[i] = 0.7*r[i-1] + rng.NormFloat64()
	}
	iid, err := resample.MeanInterval(r, resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 1}, 2000, 0.95)
	if err != nil {
		t.Fatal(err)
	}
	blk, _ := resample.MeanInterval(r, resample.Config{Scheme: resample.StationaryBlock, BlockLen: 25, Seed: 1}, 2000, 0.95)
	if !(blk.SE > 1.5*iid.SE) {
		t.Fatalf("block SE %g vs iid %g", blk.SE, iid.SE)
	}
	// Theory for AR(1) mean: sd/sqrt(n) * sqrt((1+phi)/(1-phi)).
	var m, v float64
	for _, x := range r {
		m += x
	}
	m /= float64(len(r))
	for _, x := range r {
		v += (x - m) * (x - m)
	}
	sd := math.Sqrt(v / float64(len(r)-1))
	theory := sd / math.Sqrt(float64(len(r))) * math.Sqrt(1.7/0.3)
	if math.Abs(blk.SE-theory)/theory > 0.25 {
		t.Fatalf("block SE %g vs AR(1) theory %g", blk.SE, theory)
	}
	near(t, "point", blk.Point, m, 1e-12)
}

// ---- effective sample size ---------------------------------------------------

func TestEffectiveSampleSize(t *testing.T) {
	// AR(1) rho=.5, n=20000: theory ESS/n = (1-rho)/(1+rho) = 1/3.
	rng := resample.NewSource(4)
	x := make([]float64, 20000)
	for i := 1; i < len(x); i++ {
		x[i] = 0.5*x[i-1] + rng.NormFloat64()
	}
	ratio := resample.EffectiveSampleSize(x, 0) / float64(len(x))
	if math.Abs(ratio-1.0/3) > 0.05 {
		t.Fatalf("ESS ratio %g, want about 0.333", ratio)
	}
	// iid noise: ESS close to n.
	for i := range x {
		x[i] = rng.NormFloat64()
	}
	if r := resample.EffectiveSampleSize(x, 0) / float64(len(x)); r < 0.9 {
		t.Fatalf("iid ratio %g", r)
	}
	// Cap: never more than n.
	alt := make([]float64, 1000)
	for i := range alt {
		alt[i] = float64(1 - 2*(i%2))
	}
	if e := resample.EffectiveSampleSize(alt, 0); e > 1000 {
		t.Fatalf("ESS %g exceeds n", e)
	}
	// Tiny and constant inputs.
	if resample.EffectiveSampleSize([]float64{1, 2}, 0) != 2 || resample.EffectiveSampleSize(make([]float64, 10), 0) != 10 {
		t.Fatal("degenerate inputs")
	}
}

func TestClusterESSManyFillsOneDay(t *testing.T) {
	// 20 days x 50 fills; every fill of a day has the day's value, so there are
	// only 20 independent observations (hand: n/(1+(m-1)*1) = 1000/50).
	var vals []float64
	var ids []string
	for d := 0; d < 20; d++ {
		for k := 0; k < 50; k++ {
			vals = append(vals, float64(d%7)+0.1*float64(d))
			ids = append(ids, fmt.Sprintf("day%02d", d))
		}
	}
	ess, icc, err := resample.ClusterESS(vals, ids)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(ess-20) > 1e-9 || math.Abs(icc-1) > 1e-12 {
		t.Fatalf("ess=%g icc=%g, want 20 and 1", ess, icc)
	}
	// No within-day structure at all (independent noise): ESS near n.
	rng := resample.NewSource(8)
	for i := range vals {
		vals[i] = rng.NormFloat64()
	}
	ess, _, _ = resample.ClusterESS(vals, ids)
	if ess < 600 {
		t.Fatalf("independent noise ESS %g", ess)
	}
	if _, _, err := resample.ClusterESS([]float64{1, 2}, []string{"a", "b"}); err == nil {
		t.Fatal("n < 3 accepted")
	}
	if _, _, err := resample.ClusterESS([]float64{1, 2, 3}, []string{"a", "b"}); err == nil {
		t.Fatal("length mismatch accepted")
	}
}

// Reference: the variance of the mean of a stationary AR(1) with coefficient
// phi is (sigma2/(1-phi^2)) / n * (1+phi)/(1-phi), so the analytic ESS is
// n(1-phi)/(1+phi) (Python cross-check: 500*0.2/1.8 = 55.6 for phi 0.8).
// Averaged over 200 seeded series the estimate must be within 35% of that; a
// fixed n^(1/3)-lag Bartlett default overstated it by 90% (106 vs 56 at phi
// 0.8) and 215% (83 vs 26 at phi 0.9).
func TestEffectiveSampleSizeTracksAR1Theory(t *testing.T) {
	const n, reps = 500, 200
	for _, phi := range []float64{0.5, 0.8, 0.9} {
		var sum float64
		for seed := 0; seed < reps; seed++ {
			rng := resample.NewSource(uint64(seed + 1))
			x := make([]float64, n)
			for i := 1; i < n; i++ {
				x[i] = phi*x[i-1] + rng.NormFloat64()
			}
			sum += resample.EffectiveSampleSize(x, 0)
		}
		got, want := sum/reps, float64(n)*(1-phi)/(1+phi)
		if got < 0.65*want || got > 1.35*want {
			t.Errorf("phi=%.1f: mean ESS %.1f, analytic %.1f (outside +-35%%)", phi, got, want)
		}
		t.Logf("phi=%.1f mean ESS %.1f analytic %.1f", phi, got, want)
	}
}

// A replicate length other than n describes samples of that length: the
// standard error shrinks like 1/sqrt(L) (iid returns, block length 1), and a
// length equal to n reproduces SharpeDistribution exactly.
func TestSharpeDistributionLenScalesWithSampleLength(t *testing.T) {
	r := gaussianReturns(14, 4000, 0.0008, 0.01)
	cfg := resample.Config{Scheme: resample.CircularBlock, BlockLen: 1, Seed: 5}
	full, err := resample.SharpeDistribution(r, cfg, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	same, err := resample.SharpeDistributionLen(r, len(r), cfg, 1000, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(full, same) {
		t.Fatal("length n differs from SharpeDistribution")
	}
	short, err := resample.SharpeDistributionLen(r, 250, cfg, 3000, 1)
	if err != nil {
		t.Fatal(err)
	}
	long, _ := resample.SharpeDistributionLen(r, 1000, cfg, 3000, 1)
	// SE(250)/SE(1000) = sqrt(1000/250) = 2.
	if ratio := short.SE() / long.SE(); math.Abs(ratio-2) > 0.2 {
		t.Fatalf("SE ratio %g, want about 2", ratio)
	}
	near(t, "point is the full-series Sharpe", short.Point, full.Point, 1e-12)
	// Theory for the short sample: sqrt((1+SR^2/2)/(L-1)) at the sample's SR.
	sr, _ := overfit.Sharpe(r)
	se, _ := overfit.SharpeStdErr(sr, 250, 0, 3)
	if math.Abs(short.SE()-se)/se > 0.12 {
		t.Fatalf("SE %g vs theory %g", short.SE(), se)
	}
	if _, err := resample.SharpeDistributionLen(r, 1, cfg, 100, 1); !errors.Is(err, resample.ErrInvalidInput) {
		t.Fatalf("length 1: %v", err)
	}
}
