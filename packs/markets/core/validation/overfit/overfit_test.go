package overfit_test

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.Abs(got-want) > tol {
		t.Fatalf("%s = %.12g, want %.12g (tol %g)", name, got, want, tol)
	}
}

// column extracts column j of a T x N matrix.
func column(m [][]float64, j int) []float64 {
	out := make([]float64, len(m))
	for i := range m {
		out[i] = m[i][j]
	}
	return out
}

// ---- Sharpe estimators -------------------------------------------------------

func TestSharpeStatsByHand(t *testing.T) {
	// r = 1,2,3,4: mean 2.5, sample sd sqrt(5/3), SR = 2.5/1.29099 = 1.936492;
	// population m2 = 1.25, m4 = 2.5625 -> kurtosis 1.64; skew 0.
	sr, sk, ku, err := overfit.SharpeStats([]float64{1, 2, 3, 4})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "sr", sr, 2.5/math.Sqrt(5.0/3), 1e-12)
	near(t, "skew", sk, 0, 1e-12)
	near(t, "kurt", ku, 1.64, 1e-12)
}

func TestSummarizeAgainstIndependentComputation(t *testing.T) {
	// python3 -I, plain loops over r = [.01,-.02,.03,.015,-.005,.02]:
	// mean .00833333, sample sd .0180739222823, population skew/kurtosis.
	r := []float64{0.01, -0.02, 0.03, 0.015, -0.005, 0.02}
	s, err := overfit.Summarize(r)
	if err != nil {
		t.Fatal(err)
	}
	if s.N != 6 {
		t.Fatal(s.N)
	}
	near(t, "mean", s.Mean, 0.008333333333333333, 1e-15)
	near(t, "sd", s.StdDev, 0.01807392228230128, 1e-14)
	near(t, "sharpe", s.Sharpe, 0.46106944597707344, 1e-12)
	near(t, "skew", s.Skew, -0.48446091422401943, 1e-12)
	near(t, "kurt", s.Kurtosis, 2.0622657226155767, 1e-12)
	sh, err := overfit.Sharpe(r)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "Sharpe == Summarize.Sharpe", sh, s.Sharpe, 1e-14)
}

func TestAnnualisationTakesThePeriodsPerYearAsAParameter(t *testing.T) {
	r := []float64{0.01, -0.02, 0.03, 0.015, -0.005, 0.02}
	per, _ := overfit.Sharpe(r)
	// The same per-period series read as daily (365) and as minute (525600)
	// bars scales by sqrt of the stated periods per year; nothing is built in.
	daily, err := overfit.SharpeAnnualized(r, 365)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "daily", daily, 8.808719396993299, 1e-9)
	near(t, "daily == per*sqrt(365)", daily, per*math.Sqrt(365), 1e-12)
	minute, _ := overfit.SharpeAnnualized(r, 525600)
	near(t, "minute", minute, 334.26739876564545, 1e-7)
	back, err := overfit.PerPeriod(daily, 365)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "round trip", back, per, 1e-12)
	for _, bad := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		if _, err := overfit.Annualize(1, bad); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Fatalf("periodsPerYear %v accepted: %v", bad, err)
		}
		if _, err := overfit.PerPeriod(1, bad); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Fatalf("periodsPerYear %v accepted: %v", bad, err)
		}
	}
}

func TestSharpeRejectsDegenerateInput(t *testing.T) {
	if _, err := overfit.Sharpe([]float64{1}); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("one return: %v", err)
	}
	if _, err := overfit.Sharpe([]float64{0.01, 0.01, 0.01}); !errors.Is(err, overfit.ErrZeroVariance) {
		t.Fatalf("constant series: %v", err)
	}
	if _, err := overfit.Sharpe([]float64{0.01, math.NaN(), 0.02}); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("NaN: %v", err)
	}
	if _, err := overfit.Sharpe([]float64{0.01, math.Inf(1), 0.02}); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("Inf: %v", err)
	}
	if _, _, _, err := overfit.SharpeStats([]float64{1, 2, 3}); err == nil {
		t.Fatal("three returns accepted")
	}
	if _, _, _, err := overfit.SharpeStats([]float64{1, 1, 1, 1}); !errors.Is(err, overfit.ErrZeroVariance) {
		t.Fatalf("constant: %v", err)
	}
}

func TestVarianceOfIsOrderIndependent(t *testing.T) {
	a := []float64{0.3, -0.1, 0.25, 0.0, 0.7, -0.4}
	b := []float64{0.7, 0.0, -0.4, 0.3, 0.25, -0.1}
	if overfit.VarianceOf(a) != overfit.VarianceOf(b) {
		t.Fatal("order dependent")
	}
	near(t, "var", overfit.VarianceOf([]float64{1, 2, 3, 4}), 5.0/3, 1e-15)
	if overfit.VarianceOf([]float64{1}) != 0 || overfit.VarianceOf(nil) != 0 {
		t.Fatal("short input")
	}
}

func TestSharpeVarianceAgainstIndependentComputation(t *testing.T) {
	// python3 -I: den = 1 - skew*sr + (kurt-1)/4*sr^2 = 1.0575 for sr=.1,
	// skew=-.5, kurt=4; variance = den/(T-1) with T=252.
	v, err := overfit.SharpeVariance(0.1, 252, -0.5, 4)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "var", v, 0.004213147410358566, 1e-15)
	se, _ := overfit.SharpeStdErr(0.1, 252, -0.5, 4)
	near(t, "se", se, 0.06490876220017268, 1e-14)
	// Normal returns reduce to the Lo (2002) form (1 + SR^2/2)/(T-1).
	n, _ := overfit.SharpeVariance(0.2, 100, 0, 3)
	near(t, "normal", n, (1+0.2*0.2/2)/99, 1e-15)
}

// ---- PSR / DSR ---------------------------------------------------------------

func TestDeflatedSharpeAgainstIndependentComputation(t *testing.T) {
	// python3 -I with statistics.NormalDist().inv_cdf / cdf, Bailey and Lopez de
	// Prado (2014) formulas:
	//   SR0 = sqrt(V)*((1-g)*Z^-1(1-1/N) + g*Z^-1(1-1/(N e)))
	//   DSR = Z((SR-SR0) sqrt(T-1) / sqrt(1 - skew SR + (kurt-1)/4 SR^2))
	r, err := overfit.DeflatedSharpe(overfit.DSRInput{SR: 0.1, T: 252, Skew: -0.5, Kurtosis: 4, Trials: 50, TrialSRVariance: 0.0004})
	if err != nil {
		t.Fatal(err)
	}
	near(t, "SR0", r.ExpectedMaxSR, 0.04552606186840696, 1e-9)
	near(t, "DSR", r.DSR, 0.7993322821797879, 1e-9)
	near(t, "PSR", r.PSRvsZero, 0.9382958442347666, 1e-9)
	if r.Label != overfit.Label || !strings.Contains(r.Label, "not_repair") {
		t.Fatal("result must carry the diagnostic label")
	}

	r, _ = overfit.DeflatedSharpe(overfit.DSRInput{SR: 0.2, T: 500, Skew: 0, Kurtosis: 3, Trials: 10, TrialSRVariance: 0.01})
	near(t, "SR0 b", r.ExpectedMaxSR, 0.15745983013457499, 1e-9)
	near(t, "DSR b", r.DSR, 0.8266252428924559, 1e-9)

	// One trial: no deflation, DSR == PSR vs zero.
	one, _ := overfit.DeflatedSharpe(overfit.DSRInput{SR: 0.1, T: 252, Skew: -0.5, Kurtosis: 4, Trials: 1})
	if one.ExpectedMaxSR != 0 || one.DSR != one.PSRvsZero {
		t.Fatalf("%+v", one)
	}
}

func TestProbabilisticSharpeAgainstBenchmark(t *testing.T) {
	// python3 -I: Z((.1-.05)*sqrt(251)/sqrt(1.0575)) = 0.779442587286349.
	p, err := overfit.ProbabilisticSharpe(0.1, 0.05, 252, -0.5, 4)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "psr", p, 0.779442587286349, 1e-12)
	// Exactly at the benchmark the probability is one half.
	half, _ := overfit.ProbabilisticSharpe(0.1, 0.1, 252, -0.5, 4)
	near(t, "at benchmark", half, 0.5, 1e-15)
}

// Bailey and Lopez de Prado (2014), "A numerical example". A strategist
// reports an annualised Sharpe ratio of 2.5 over T = 1250 daily observations
// (five years, 250 observations per year), returns with skewness -3 and
// kurtosis 10, selected as the best of N = 100 independent trials whose annual
// Sharpe variance is 1/2. The paper's conclusions, reproduced here:
//   - the investor finds "only a 90% chance that the true SR ... is greater
//     than zero" (the DSR, 0.90, below the 95% bar);
//   - had the strategist run only N = 46 trials the DSR would be 0.9505, above
//     the 95% bar (and N = 47 falls below it);
//   - had the returns been Normal (skew 0, kurtosis 3), the 95% bar holds up
//     to N = 88 trials (N = 89 falls below it).
//
// The 250 below is the paper's observations-per-year parameter, not a
// constant of this package.
func TestDeflatedSharpePublishedExample(t *testing.T) {
	const paperPeriodsPerYear = 250
	sr, err := overfit.PerPeriod(2.5, paperPeriodsPerYear)
	if err != nil {
		t.Fatal(err)
	}
	variance := 0.5 / paperPeriodsPerYear // annual variance of trial Sharpes, per period
	run := func(n int, skew, kurt float64) overfit.DSRResult {
		t.Helper()
		r, err := overfit.DeflatedSharpe(overfit.DSRInput{SR: sr, T: 1250, Skew: skew, Kurtosis: kurt, Trials: n, TrialSRVariance: variance})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}

	base := run(100, -3, 10)
	near(t, "SR0 (per period)", base.ExpectedMaxSR, 0.1132, 1e-4)
	annualSR0, _ := overfit.Annualize(base.ExpectedMaxSR, paperPeriodsPerYear)
	near(t, "SR0 (annualised)", annualSR0, 1.7894, 1e-3)
	// The paper's "90% chance": DSR = 0.9004, reproduced by an independent
	// python3 -I computation to 0.9003968344493902.
	near(t, "DSR(N=100)", base.DSR, 0.9003968344493902, 1e-9)
	if !(base.DSR >= 0.89 && base.DSR < 0.95) {
		t.Fatalf("DSR(N=100) = %g, want about 0.90 and below the 0.95 bar", base.DSR)
	}
	// Not deflating makes the same record look significant: PSR against zero.
	if !(base.PSRvsZero > 0.9999) {
		t.Fatalf("PSR vs 0 = %g", base.PSRvsZero)
	}

	if d := run(46, -3, 10).DSR; !(d >= 0.95) {
		t.Fatalf("DSR(N=46) = %g, want >= 0.95", d)
	} else {
		near(t, "DSR(N=46)", d, 0.9505017068755787, 1e-9) // paper: 0.9505
	}
	if d := run(47, -3, 10).DSR; !(d < 0.95) {
		t.Fatalf("DSR(N=47) = %g, want < 0.95", d)
	}
	if d := run(88, 0, 3).DSR; !(d >= 0.95) {
		t.Fatalf("normal DSR(N=88) = %g, want >= 0.95", d)
	}
	if d := run(89, 0, 3).DSR; !(d < 0.95) {
		t.Fatalf("normal DSR(N=89) = %g, want < 0.95", d)
	}
}

func TestExpectedMaxSharpeTracksExactExpectedMaximum(t *testing.T) {
	// Exact E[max of N standard normals] by Simpson integration of
	// x N phi(x) Phi(x)^(N-1) (python3 -I, 200000 intervals). The published
	// approximation overstates slightly, by under 3% for N >= 10, and
	// converges as N grows.
	exact := map[int]float64{10: 1.538752730835089, 100: 2.5075936364414586, 1000: 3.241435769133231}
	for n, want := range exact {
		got, err := overfit.ExpectedMaxSharpe(1, n)
		if err != nil {
			t.Fatal(err)
		}
		if !(got >= want && got <= want*1.03) {
			t.Fatalf("N=%d: approximation %g vs exact %g", n, got, want)
		}
	}
	a10, _ := overfit.ExpectedMaxSharpe(1, 10)
	near(t, "N=10 approx", a10, 1.5745983013457499, 1e-9)
	// Scales with the square root of the variance.
	a, _ := overfit.ExpectedMaxSharpe(0.25, 100)
	b, _ := overfit.ExpectedMaxSharpe(1, 100)
	near(t, "scaling", a, b/2, 1e-12)
	// Strictly increasing in N.
	prev := -1.0
	for _, n := range []int{1, 2, 3, 5, 10, 100, 10000, 1000000} {
		v, err := overfit.ExpectedMaxSharpe(1, n)
		if err != nil {
			t.Fatal(err)
		}
		if !(v > prev) && n > 1 {
			t.Fatalf("not increasing at N=%d: %g after %g", n, v, prev)
		}
		prev = v
	}
}

func TestDeflatedSharpeMonotone(t *testing.T) {
	prev := 2.0
	for _, n := range []int{2, 10, 100, 1000, 100000} {
		r, err := overfit.DeflatedSharpe(overfit.DSRInput{SR: 0.15, T: 500, Kurtosis: 3, Trials: n, TrialSRVariance: 0.005})
		if err != nil {
			t.Fatal(err)
		}
		if !(r.DSR < prev) {
			t.Fatalf("DSR did not fall as trials rose: %d -> %g (prev %g)", n, r.DSR, prev)
		}
		prev = r.DSR
	}
	// Rises with the observed Sharpe ratio and with the sample length.
	prev = -1
	for _, sr := range []float64{0.05, 0.1, 0.15, 0.2, 0.3} {
		r, _ := overfit.DeflatedSharpe(overfit.DSRInput{SR: sr, T: 500, Kurtosis: 3, Trials: 20, TrialSRVariance: 0.005})
		if !(r.DSR > prev) {
			t.Fatalf("DSR did not rise with SR at %g", sr)
		}
		prev = r.DSR
	}
	prev = -1
	for _, tt := range []int{50, 100, 400, 1600} {
		r, _ := overfit.DeflatedSharpe(overfit.DSRInput{SR: 0.2, T: tt, Kurtosis: 3, Trials: 20, TrialSRVariance: 0.005})
		if !(r.DSR > prev) {
			t.Fatalf("DSR did not rise with T at %d", tt)
		}
		prev = r.DSR
	}
}

func TestDeflatedSharpeRejectsBadInputs(t *testing.T) {
	good := overfit.DSRInput{SR: 0.1, T: 100, Kurtosis: 3, Trials: 5, TrialSRVariance: 0.001}
	if _, err := overfit.DeflatedSharpe(good); err != nil {
		t.Fatal(err)
	}
	for name, mut := range map[string]func(*overfit.DSRInput){
		"no trials":       func(i *overfit.DSRInput) { i.Trials = 0 },
		"short":           func(i *overfit.DSRInput) { i.T = 2 },
		"excess kurtosis": func(i *overfit.DSRInput) { i.Kurtosis = 0 },
		"no variance":     func(i *overfit.DSRInput) { i.TrialSRVariance = 0 },
		// Skew 1 with kurtosis 2 is the boundary kurtosis = 1 + skew^2 (a
		// two-point distribution); at SR = 2 the variance term is exactly 0.
		"zero variance term": func(i *overfit.DSRInput) { i.Skew = 1; i.Kurtosis = 2; i.SR = 2 },
		"nan sr":             func(i *overfit.DSRInput) { i.SR = math.NaN() },
		"inf variance":       func(i *overfit.DSRInput) { i.TrialSRVariance = math.Inf(1) },
	} {
		in := good
		mut(&in)
		if _, err := overfit.DeflatedSharpe(in); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Fatalf("%s accepted or wrong error: %v", name, err)
		}
	}
}

// Raw kurtosis must be at least 1 + skew^2; kurtosis 1.5 with skew 1 is
// impossible for any distribution.
func TestDSRRejectsImpossibleKurtosisSkewPair(t *testing.T) {
	if _, err := overfit.DeflatedSharpe(overfit.DSRInput{SR: 0.1, T: 100, Skew: 1, Kurtosis: 1.5, Trials: 1}); err == nil {
		t.Fatal("kurtosis below 1+skew^2 accepted")
	}
}

func TestDeflatedSharpeOfMatchesManualInputs(t *testing.T) {
	rng := prng.New(31)
	sel := make([]float64, 400)
	for i := range sel {
		sel[i] = 0.002 + 0.01*rng.NormFloat64()
	}
	srs := []float64{0.01, 0.03, -0.02, 0.05, 0.0, 0.08}
	got, err := overfit.DeflatedSharpeOf(sel, srs)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := overfit.Summarize(sel)
	want, _ := overfit.DeflatedSharpe(overfit.DSRInput{SR: s.Sharpe, T: s.N, Skew: s.Skew, Kurtosis: s.Kurtosis, Trials: 6, TrialSRVariance: overfit.VarianceOf(srs)})
	if got != want {
		t.Fatalf("%+v vs %+v", got, want)
	}
	if _, err := overfit.DeflatedSharpeOf(sel, nil); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("no trials: %v", err)
	}
	if _, err := overfit.DeflatedSharpeOf(sel, []float64{0.1, math.NaN()}); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("NaN trial: %v", err)
	}
}

// ---- minimum track record length ---------------------------------------------

func TestMinTrackRecordLength(t *testing.T) {
	// python3 -I: 1 + den*(Z^-1(c)/(sr-b))^2.
	got, err := overfit.MinTrackRecordLength(0.1, 0, -0.5, 4, 0.95)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "mintrl a", got, 287.1112202705897, 1e-8)
	got, _ = overfit.MinTrackRecordLength(0.15, 0.05, 0, 3, 0.99)
	near(t, "mintrl b", got, 548.2778243403702, 1e-8)

	// Defining identity: at T = MinTRL the PSR against the benchmark equals the
	// confidence level; one observation fewer is short of it.
	for _, c := range []struct{ sr, b, sk, ku, conf float64 }{
		{0.1, 0, -0.5, 4, 0.95}, {0.15, 0.05, 0, 3, 0.99}, {0.3, 0.1, 0.4, 6, 0.9}, {0.05, 0, 0, 3, 0.975},
	} {
		m, err := overfit.MinTrackRecordLength(c.sr, c.b, c.sk, c.ku, c.conf)
		if err != nil {
			t.Fatal(err)
		}
		n := int(math.Ceil(m))
		hi, err := overfit.ProbabilisticSharpe(c.sr, c.b, n, c.sk, c.ku)
		if err != nil {
			t.Fatal(err)
		}
		lo, _ := overfit.ProbabilisticSharpe(c.sr, c.b, n-1, c.sk, c.ku)
		if !(hi >= c.conf-1e-12 && lo < c.conf) {
			t.Fatalf("%+v: PSR(ceil)=%g PSR(ceil-1)=%g", c, hi, lo)
		}
	}
	// Longer when the edge is smaller or confidence higher; fatter tails need
	// more data when the ratio is positive and skew negative.
	a, _ := overfit.MinTrackRecordLength(0.2, 0, 0, 3, 0.95)
	b, _ := overfit.MinTrackRecordLength(0.1, 0, 0, 3, 0.95)
	c, _ := overfit.MinTrackRecordLength(0.2, 0, 0, 3, 0.99)
	d, _ := overfit.MinTrackRecordLength(0.2, 0, -1, 8, 0.95)
	if !(b > a && c > a && d > a) {
		t.Fatalf("ordering broken: %g %g %g %g", a, b, c, d)
	}
	if _, err := overfit.MinTrackRecordLength(0.1, 0.1, 0, 3, 0.95); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("sr == benchmark: %v", err)
	}
	if _, err := overfit.MinTrackRecordLength(0.1, 0, 0, 3, 1); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("confidence 1: %v", err)
	}
}
