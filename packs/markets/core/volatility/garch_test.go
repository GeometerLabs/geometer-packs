// From dedun/core/volatility/garch_test.go, 6 Dec 2026; changes: none.

package volatility

import (
	"math"
	"math/rand"
	"testing"
	"time"
)

// generateGARCHSeries simulates a GARCH(1,1) return series with known parameters.
func generateGARCHSeries(params GARCHParams, n int, seed int64) []float64 {
	rng := rand.New(rand.NewSource(seed))
	returns := make([]float64, n)
	lrv := params.Omega / (1.0 - params.Alpha - params.Beta)
	sigma2 := lrv
	for t := 0; t < n; t++ {
		z := rng.NormFloat64()
		r := math.Sqrt(sigma2) * z
		returns[t] = r
		sigma2 = params.Omega + params.Alpha*r*r + params.Beta*sigma2
		if sigma2 <= 0 {
			sigma2 = lrv
		}
	}
	return returns
}

// TestFitGARCH_Roundtrip generates synthetic GARCH data and verifies recovered
// alpha and beta are within ±0.08 of the true values (MLE has finite-sample noise).
func TestFitGARCH_Roundtrip(t *testing.T) {
	true_ := GARCHParams{Omega: 0.000002, Alpha: 0.08, Beta: 0.88}
	returns := generateGARCHSeries(true_, 1000, 42)

	fitted, err := FitGARCH(returns)
	if err != nil {
		t.Fatalf("FitGARCH error: %v", err)
	}

	const tol = 0.08
	if math.Abs(fitted.Alpha-true_.Alpha) > tol {
		t.Errorf("Alpha: got %v, want %v ± %v", fitted.Alpha, true_.Alpha, tol)
	}
	if math.Abs(fitted.Beta-true_.Beta) > tol {
		t.Errorf("Beta:  got %v, want %v ± %v", fitted.Beta, true_.Beta, tol)
	}
}

// TestFitGARCH_StationarityGuaranteed verifies Alpha + Beta < 1 for all fits.
func TestFitGARCH_StationarityGuaranteed(t *testing.T) {
	for seed := int64(0); seed < 5; seed++ {
		p := GARCHParams{Omega: 0.000003, Alpha: 0.07, Beta: 0.89}
		returns := generateGARCHSeries(p, 252, seed)
		fitted, err := FitGARCH(returns)
		if err != nil {
			t.Errorf("seed %d: FitGARCH error: %v", seed, err)
			continue
		}
		if fitted.Alpha+fitted.Beta >= 1.0 {
			t.Errorf("seed %d: stationarity violated: alpha+beta = %v", seed, fitted.Alpha+fitted.Beta)
		}
	}
}

// TestFitGARCH_TooFewReturns verifies an error is returned with < 30 returns.
func TestFitGARCH_TooFewReturns(t *testing.T) {
	returns := make([]float64, 29)
	_, err := FitGARCH(returns)
	if err == nil {
		t.Error("expected error for < 30 returns, got nil")
	}
}

// TestFitGARCH_ZeroVariance verifies an error is returned for constant returns.
func TestFitGARCH_ZeroVariance(t *testing.T) {
	returns := make([]float64, 100) // all zeros
	_, err := FitGARCH(returns)
	if err == nil {
		t.Error("expected error for zero-variance series, got nil")
	}
}

// TestForecastVolatility_MeanReversion verifies the forecast converges to LongRunVol
// as the horizon increases.
func TestForecastVolatility_MeanReversion(t *testing.T) {
	params := GARCHParams{Omega: 0.000002, Alpha: 0.07, Beta: 0.89}
	lrv := params.Omega / (1 - params.Alpha - params.Beta)
	longRunVol := math.Sqrt(lrv * DefaultPeriodsPerYear)

	// Elevated conditional variance (2× long-run)
	currentVariance := lrv * 2.0

	volLong := ForecastVolatility(params, currentVariance, 252)
	diff := math.Abs(volLong - longRunVol)
	if diff > 0.005 { // within 50bps at a long horizon
		t.Errorf("long-horizon forecast %v should be near long-run vol %v (diff=%v)", volLong, longRunVol, diff)
	}
}

// TestClassifyRegime verifies all four regime boundaries.
func TestClassifyRegime(t *testing.T) {
	cases := []struct {
		cond, lr float64
		want     string
	}{
		{0.74, 1.0, "low"},
		{0.75, 1.0, "normal"},
		{1.24, 1.0, "normal"},
		{1.25, 1.0, "elevated"},
		{1.74, 1.0, "elevated"},
		{1.75, 1.0, "crisis"},
		{2.00, 1.0, "crisis"},
	}
	for _, tc := range cases {
		got := ClassifyRegime(tc.cond, tc.lr)
		if got != tc.want {
			t.Errorf("ClassifyRegime(%v/%v): got %q, want %q", tc.cond, tc.lr, got, tc.want)
		}
	}
}

// TestGARCHEstimator_LoadAndFit verifies end-to-end load and fit on synthetic data.
func TestGARCHEstimator_LoadAndFit(t *testing.T) {
	p := GARCHParams{Omega: 0.000002, Alpha: 0.07, Beta: 0.89}
	returns := generateGARCHSeries(p, 252, 99)

	asOf := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	est := NewGARCHEstimator("BTC-USD")
	if err := est.LoadReturns(asOf, returns); err != nil {
		t.Fatalf("LoadReturns error: %v", err)
	}

	state := est.GetState()
	if state == nil {
		t.Fatal("state is nil after LoadReturns")
	}
	if !state.AsOf.Equal(asOf) {
		t.Errorf("AsOf = %v, want the latest observation time %v", state.AsOf, asOf)
	}
	if state.ConditionalVol <= 0 {
		t.Errorf("ConditionalVol should be positive, got %v", state.ConditionalVol)
	}
	validRegimes := map[string]bool{"low": true, "normal": true, "elevated": true, "crisis": true}
	if !validRegimes[state.Regime] {
		t.Errorf("unexpected regime: %q", state.Regime)
	}
}

// TestGARCHEstimator_AddReturn_O1 verifies AddReturn completes in < 1ms (O(1)).
func TestGARCHEstimator_AddReturn_O1(t *testing.T) {
	p := GARCHParams{Omega: 0.000002, Alpha: 0.07, Beta: 0.89}
	returns := generateGARCHSeries(p, 252, 7)

	asOf := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	est := NewGARCHEstimator("BTC-USD")
	_ = est.LoadReturns(asOf, returns)

	start := time.Now()
	for i := 0; i < 1000; i++ {
		_ = est.AddReturn(asOf.Add(time.Duration(i+1)*time.Hour), -0.001*float64(i%10))
	}
	elapsed := time.Since(start)

	if elapsed > 10*time.Millisecond { // 1000 calls, 10µs each max
		t.Errorf("AddReturn too slow: 1000 calls took %v", elapsed)
	}
}

// TestFitGARCH_Performance verifies FitGARCH with 252 returns finishes < 5ms.
func TestFitGARCH_Performance(t *testing.T) {
	p := GARCHParams{Omega: 0.000002, Alpha: 0.07, Beta: 0.89}
	returns := generateGARCHSeries(p, 252, 1)

	start := time.Now()
	_, err := FitGARCH(returns)
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("FitGARCH error: %v", err)
	}
	if elapsed > 5*time.Millisecond {
		t.Errorf("FitGARCH too slow: %v (want < 5ms)", elapsed)
	}
}

// TestGARCHEstimator_AddReturnUsesDataTime verifies that state time comes from
// the observations, that bad observations are rejected, and that a published
// state is never modified by later updates.
func TestGARCHEstimator_AddReturnUsesDataTime(t *testing.T) {
	p := GARCHParams{Omega: 0.000002, Alpha: 0.07, Beta: 0.89}
	asOf := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	est := NewGARCHEstimator("BTC-USD")
	if err := est.LoadReturns(asOf, generateGARCHSeries(p, 252, 5)); err != nil {
		t.Fatalf("LoadReturns error: %v", err)
	}
	before := est.GetState()
	snapshot := *before

	next := asOf.Add(24 * time.Hour)
	if err := est.AddReturn(next, 0.05); err != nil {
		t.Fatalf("AddReturn error: %v", err)
	}
	if *before != snapshot {
		t.Fatal("AddReturn modified a previously published state")
	}
	after := est.GetState()
	if !after.AsOf.Equal(next) {
		t.Errorf("AsOf = %v, want %v", after.AsOf, next)
	}
	if after.ConditionalVol == before.ConditionalVol {
		t.Error("a large return should move the conditional volatility")
	}

	for name, add := range map[string]func() error{
		"earlier than the latest observation": func() error { return est.AddReturn(next.Add(-time.Second), 0.01) },
		"zero time":                           func() error { return est.AddReturn(time.Time{}, 0.01) },
		"not a number":                        func() error { return est.AddReturn(next.Add(time.Hour), math.NaN()) },
		"infinite":                            func() error { return est.AddReturn(next.Add(time.Hour), math.Inf(1)) },
	} {
		if err := add(); err == nil {
			t.Errorf("%s: AddReturn accepted a bad observation", name)
		}
	}
	if got := est.GetState(); got != after {
		t.Error("a rejected observation replaced the state")
	}
	if err := est.LoadReturns(time.Time{}, []float64{0.01}); err == nil {
		t.Error("LoadReturns accepted returns without an observation time")
	}
}

// TestFitIncludesTheLastReturn guards against a fitted state that lags the
// window by one return: straight after a fit, the conditional variance must
// be the forecast that folds in the window's last return, as AddReturn does
// for each new one.
func TestFitIncludesTheLastReturn(t *testing.T) {
	p := GARCHParams{Omega: 0.000002, Alpha: 0.07, Beta: 0.89}
	// A sharp but not extreme last day, so the fit keeps a positive alpha.
	window := append(generateGARCHSeries(p, 300, 11), -0.06)
	est := NewGARCHEstimator("BTC-USD")
	if err := est.LoadReturns(time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC), window); err != nil {
		t.Fatal(err)
	}
	fitted := est.GetState()
	params := fitted.Params
	series := computeVarianceSeries(params, window)
	last := window[len(window)-1]
	want := math.Sqrt((params.Omega + params.Alpha*last*last + params.Beta*series[len(series)-1]) * DefaultPeriodsPerYear)
	if math.Abs(fitted.ConditionalVol-want) > 1e-12 {
		t.Fatalf("ConditionalVol = %v, want %v (the forecast after the last return)", fitted.ConditionalVol, want)
	}
	lagged := math.Sqrt(series[len(series)-1] * DefaultPeriodsPerYear)
	if params.Alpha <= 0 {
		t.Fatalf("the fit lost its ARCH term (alpha %v); the test needs a positive one", params.Alpha)
	}
	if fitted.ConditionalVol <= lagged {
		t.Errorf("a sharp last day must raise the fitted volatility above the lagged %v, got %v", lagged, fitted.ConditionalVol)
	}
}
