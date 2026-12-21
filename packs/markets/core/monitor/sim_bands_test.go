package monitor_test

import (
	"math"
	"strconv"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// The process the null simulations draw from: independent normal daily returns
// with an annual Sharpe ratio of about 1.5, as an evaluated strategy might have.
const (
	simMu    = 0.0008
	simSigma = 0.01
)

// binomialWithin fails the test unless the observed share of hits among trials
// is within tol standard errors (of the expected share) plus slack of want.
func binomialWithin(t *testing.T, name string, hits, trials int, want, tol, slack float64) {
	t.Helper()
	p := float64(hits) / float64(trials)
	se := math.Sqrt(want * (1 - want) / float64(trials))
	t.Logf("%s: %.4f (%d of %d), expected %.4f (se %.4f)", name, p, hits, trials, want, se)
	if math.Abs(p-want) > tol*se+slack {
		t.Errorf("%s: %.4f departs from the expected %.4f by more than %.1f se + %.4f", name, p, want, tol, slack)
	}
}

// Null: live returns drawn from the process the reference came from. The
// share of live records the Sharpe band calls soft-or-worse is the soft
// quantile (5%) and the share it calls hard is the hard quantile (1%); the
// reference here is long enough (20000 days) that its own estimation error is
// negligible, so what is tested is the band's mechanics. A short reference
// adds error of its own (ADR 0008).
func TestSimSharpeBandNullRates(t *testing.T) {
	t.Parallel()
	cfg := driftCfg()
	oos := normals(201, 20000, simMu, simSigma)
	for _, n := range []int{14, 56} {
		band, err := monitor.BootstrapSharpeBand(oos, n, cfg, 5)
		if err != nil {
			t.Fatal(err)
		}
		rng := resample.NewSource(uint64(300 + n))
		const trials = 4000
		live := make([]float64, n)
		soft, hard := 0, 0
		for i := 0; i < trials; i++ {
			for j := range live {
				live[j] = simMu + simSigma*rng.NormFloat64()
			}
			res, err := band.Assess(live)
			if err != nil {
				t.Fatal(err)
			}
			if res.Severity != monitor.SeverityNone {
				soft++
			}
			if res.Severity == monitor.SeverityHard {
				hard++
			}
		}
		binomialWithin(t, "Sharpe soft-or-worse, n="+strconv.Itoa(n), soft, trials, cfg.SharpeSoftQuantile, 3.5, 0.006)
		binomialWithin(t, "Sharpe hard, n="+strconv.Itoa(n), hard, trials, cfg.SharpeHardQuantile, 3.5, 0.003)
	}
}

// Null: the share of live records whose maximum drawdown is beyond the
// bootstrap band's 95th percentile is 5%.
func TestSimDrawdownBandNullRate(t *testing.T) {
	t.Parallel()
	cfg := driftCfg()
	oos := normals(202, 20000, simMu, simSigma)
	for _, n := range []int{14, 56} {
		band, err := monitor.BootstrapDrawdownBand(oos, n, cfg, 6)
		if err != nil {
			t.Fatal(err)
		}
		rng := resample.NewSource(uint64(400 + n))
		const trials = 4000
		live := make([]float64, n)
		beyond := 0
		for i := 0; i < trials; i++ {
			for j := range live {
				live[j] = simMu + simSigma*rng.NormFloat64()
			}
			// A baseline of 0.9 puts the hard limit out of reach, leaving the band's cut.
			res, err := band.Assess(live, 0.9, 1)
			if err != nil {
				t.Fatal(err)
			}
			if res.Severity != monitor.SeverityNone {
				beyond++
			}
		}
		binomialWithin(t, "drawdown beyond the 95th percentile, n="+strconv.Itoa(n), beyond, trials, 1-cfg.DrawdownSoftQuantile, 3.5, 0.006)
	}
}

// gammaP is the regularised lower incomplete gamma function P(a, x), by its
// power series, which converges for x not far above a.
func gammaP(a, x float64) float64 {
	if x <= 0 {
		return 0
	}
	lg, _ := math.Lgamma(a + 1)
	term := 1.0
	sum := 1.0
	for k := 1; k < 2000; k++ {
		term *= x / (a + float64(k))
		sum += term
		if term < 1e-16*sum {
			break
		}
	}
	return math.Exp(a*math.Log(x) - x - lg + math.Log(sum))
}

// volatilityBandMiss is the probability that the sample deviation of n normal
// returns falls outside [lo, hi] times the true one: (n-1) s^2 / sigma^2 is
// chi-square with n-1 degrees of freedom, whose CDF is gammaP(nu/2, c/2).
func volatilityBandMiss(n int, lo, hi float64) float64 {
	nu := float64(n - 1)
	below := gammaP(nu/2, nu*lo*lo/2)
	above := 1 - gammaP(nu/2, nu*hi*hi/2)
	return below + above
}

func TestChiSquareHelperHandCheck(t *testing.T) {
	// Chi-square with 2 degrees of freedom is exponential with mean 2: P(X < c) = 1 - exp(-c/2).
	near(t, "chi2(2) at 3", gammaP(1, 1.5), 1-math.Exp(-1.5), 1e-12)
	// With 4 degrees of freedom P(X < c) = 1 - exp(-c/2)(1 + c/2).
	near(t, "chi2(4) at 6", gammaP(2, 3), 1-math.Exp(-3)*(1+3), 1e-12)
	// The 99.5th percentile of chi-square(13) is 29.82 and the 0.5th is 3.565.
	near(t, "chi2(13) upper", 1-gammaP(6.5, 29.819/2), 0.005, 2e-5)
	near(t, "chi2(13) lower", gammaP(6.5, 3.565/2), 0.005, 2e-5)
}

// Null: a live record from the reference process leaves the volatility band
// [0.5, 1.5] with the probability the chi-square distribution gives. At 14
// days that is about 0.9%; at 56 days it is negligible.
func TestSimVolatilityBandNullRate(t *testing.T) {
	t.Parallel()
	cfg := driftCfg()
	for _, n := range []int{14, 28, 56} {
		want := volatilityBandMiss(n, cfg.VolatilityMinRatio, cfg.VolatilityMaxRatio)
		rng := resample.NewSource(uint64(500 + n))
		const trials = 40000
		live := make([]float64, n)
		out := 0
		for i := 0; i < trials; i++ {
			for j := range live {
				live[j] = simMu + simSigma*rng.NormFloat64()
			}
			res, err := monitor.VolatilityDrift(simSigma, live, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if res.Severity != monitor.SeverityNone {
				out++
			}
		}
		binomialWithin(t, "volatility outside the band, n="+strconv.Itoa(n), out, trials, want, 4, 0.0003)
	}
	near(t, "chi-square theory at 14 days", volatilityBandMiss(14, 0.5, 1.5), 0.0088, 0.0005)
}

// The chance that a strategy behaving exactly like its evaluation raises some
// drift alarm at a single evaluation: the four checks together.
func TestSimJointFalseAlarmRatePerEvaluation(t *testing.T) {
	t.Parallel()
	cfg := driftCfg()
	oos := normals(203, 20000, simMu, simSigma)
	baselineDD, err := monitor.MaxDrawdown(oos[:730]) // the baseline backtest: two years
	if err != nil {
		t.Fatal(err)
	}
	mean, sd := moments(oos)
	for _, n := range []int{14, 56} {
		sharpe, err := monitor.BootstrapSharpeBand(oos, n, cfg, 5)
		if err != nil {
			t.Fatal(err)
		}
		dd, err := monitor.BootstrapDrawdownBand(oos, n, cfg, 6)
		if err != nil {
			t.Fatal(err)
		}
		rng := resample.NewSource(uint64(600 + n))
		const trials = 4000
		live := make([]float64, n)
		any, hard := 0, 0
		for i := 0; i < trials; i++ {
			for j := range live {
				live[j] = simMu + simSigma*rng.NormFloat64()
			}
			a, _ := sharpe.Assess(live)
			b, _ := dd.Assess(live, baselineDD, cfg.DrawdownHardMultiple)
			c, _ := monitor.VolatilityDrift(sd, live, cfg)
			e, _ := monitor.CUSUM(live, mean, sd, cfg.CUSUMK, cfg.CUSUMH)
			if a.Severity != "" || b.Severity != "" || c.Severity != "" || e.Alarmed {
				any++
			}
			if a.Severity == monitor.SeverityHard || b.Severity == monitor.SeverityHard || e.Alarmed {
				hard++
			}
		}
		t.Logf("n=%d: some drift alarm %.4f of evaluations, a hard one %.4f", n, float64(any)/trials, float64(hard)/trials)
		if p := float64(any) / trials; p < 0.05 || p > 0.14 {
			t.Errorf("n=%d: the joint false-alarm rate is %.4f, outside the 5%% to 14%% the single checks imply", n, p)
		}
		if p := float64(hard) / trials; p > 0.03 {
			t.Errorf("n=%d: hard alarms in %.4f of null evaluations", n, p)
		}
	}
}

// Repeated evaluation: the Sharpe check is a per-evaluation test, and a
// running version is evaluated again as its record grows. Looking weekly for
// 24 weeks (12 looks, from 14 to 168 days) a version with no drift is called
// hard-low far more often than the 1% of a single look.
func TestSimRepeatedLooksRaiseTheFalseAlarmRate(t *testing.T) {
	t.Parallel()
	cfg := driftCfg()
	oos := normals(204, 20000, simMu, simSigma)
	var lengths []int
	for n := 14; n <= 168; n += 14 {
		lengths = append(lengths, n)
	}
	bands := make([]monitor.SharpeBand, len(lengths))
	for i, n := range lengths {
		b, err := monitor.BootstrapSharpeBand(oos, n, cfg, uint64(n))
		if err != nil {
			t.Fatal(err)
		}
		bands[i] = b
	}
	rng := resample.NewSource(800)
	const trials = 1500
	live := make([]float64, lengths[len(lengths)-1])
	anyAlarm, anyHard, firstLook := 0, 0, 0
	for i := 0; i < trials; i++ {
		for j := range live {
			live[j] = simMu + simSigma*rng.NormFloat64()
		}
		alarmed, hard := false, false
		for k, b := range bands {
			res, err := b.Assess(live[:lengths[k]])
			if err != nil {
				t.Fatal(err)
			}
			if res.Severity != monitor.SeverityNone {
				alarmed = true
				if k == 0 {
					firstLook++
				}
			}
			if res.Severity == monitor.SeverityHard {
				hard = true
			}
		}
		if alarmed {
			anyAlarm++
		}
		if hard {
			anyHard++
		}
	}
	t.Logf("%d weekly looks: Sharpe soft-or-worse at some look in %.4f of null versions (%.4f at the first look), hard at some look in %.4f",
		len(lengths), float64(anyAlarm)/trials, float64(firstLook)/trials, float64(anyHard)/trials)
	if p := float64(anyHard) / trials; p < 0.025 || p > 0.12 {
		t.Errorf("hard Sharpe alarm at some look: %.4f, want clearly above the single-look 1%% and below 12%%", p)
	}
	if p := float64(anyAlarm) / trials; p < 0.12 || p > 0.45 {
		t.Errorf("soft-or-worse Sharpe alarm at some look: %.4f, want clearly above the single-look 5%%", p)
	}
}
