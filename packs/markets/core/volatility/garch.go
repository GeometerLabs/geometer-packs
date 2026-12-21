// From dedun/core/volatility/garch.go, 6 Dec 2026; changes: none.

// Package volatility provides market-neutral volatility regime estimation.
package volatility

import (
	"fmt"
	"math"
	"sync"
	"time"
)

const (
	// DefaultPeriodsPerYear reflects continuous crypto trading. Other markets can
	// provide their own observation calendar through GARCHConfig.
	DefaultPeriodsPerYear = 365.0
	DefaultReturnWindow   = 365
)

// GARCHConfig defines the observation calendar and operational horizons for an
// estimator. It keeps market rules at the boundary instead of hard-coding an
// exchange calendar into the model.
type GARCHConfig struct {
	PeriodsPerYear       float64
	ReturnWindow         int
	ShortForecastPeriods int
	LongForecastPeriods  int
}

// DefaultGARCHConfig returns settings suitable for continuously traded markets.
func DefaultGARCHConfig() GARCHConfig {
	return GARCHConfig{
		PeriodsPerYear:       DefaultPeriodsPerYear,
		ReturnWindow:         DefaultReturnWindow,
		ShortForecastPeriods: 7,
		LongForecastPeriods:  21,
	}
}

func normalizeConfig(config GARCHConfig) GARCHConfig {
	defaults := DefaultGARCHConfig()
	if config.PeriodsPerYear <= 0 {
		config.PeriodsPerYear = defaults.PeriodsPerYear
	}
	if config.ReturnWindow < 30 {
		config.ReturnWindow = defaults.ReturnWindow
	}
	if config.ShortForecastPeriods <= 0 {
		config.ShortForecastPeriods = defaults.ShortForecastPeriods
	}
	if config.LongForecastPeriods <= 0 {
		config.LongForecastPeriods = defaults.LongForecastPeriods
	}
	return config
}

// GARCHParams holds fitted GARCH(1,1) model parameters.
// Stability constraint: Alpha + Beta < 1 (mean-reverting variance).
// Long-run variance = Omega / (1 - Alpha - Beta).
type GARCHParams struct {
	Omega float64 // constant variance term (> 0)
	Alpha float64 // ARCH coefficient — lagged squared return weight (≥ 0)
	Beta  float64 // GARCH coefficient — lagged variance weight (≥ 0)
}

// GARCHState captures the current conditional volatility and regime classification.
type GARCHState struct {
	Params         GARCHParams
	ConditionalVol float64 // sqrt(σ²_t) × sqrt(periods per year), annualised
	LongRunVol     float64 // sqrt(Ω/(1-α-β)) × sqrt(periods per year), annualised
	Regime         string  // "low" | "normal" | "elevated" | "crisis"
	ForecastVol7d  float64 // 7-day ahead annualised vol forecast
	ForecastVol21d float64 // 21-day ahead annualised vol forecast
	// AsOf is the time of the latest observation the state reflects. It is
	// data time, never wall time, so a replay reproduces the same state.
	AsOf time.Time
}

// nelderMeadGARCH is a self-contained Nelder-Mead minimiser for GARCH calibration.
// Duplicate of the one in core/pricing/sabr.go — kept separate to avoid a
// dependency between the pricing and volatility packages.
func nelderMeadGARCH(
	objective func([]float64) float64,
	initial []float64,
	maxIter int,
	tol float64,
) ([]float64, float64, bool) {
	n := len(initial)
	simplex := make([][]float64, n+1)
	fvals := make([]float64, n+1)

	simplex[0] = make([]float64, n)
	copy(simplex[0], initial)
	fvals[0] = objective(simplex[0])

	for i := 1; i <= n; i++ {
		v := make([]float64, n)
		copy(v, initial)
		if v[i-1] != 0 {
			v[i-1] *= 1.1
		} else {
			v[i-1] = 0.00001
		}
		simplex[i] = v
		fvals[i] = objective(v)
	}

	centroid := make([]float64, n)
	reflected := make([]float64, n)
	expanded := make([]float64, n)
	contracted := make([]float64, n)

	for iter := 0; iter < maxIter; iter++ {
		for i := 0; i < n+1; i++ {
			for j := i + 1; j < n+1; j++ {
				if fvals[j] < fvals[i] {
					fvals[i], fvals[j] = fvals[j], fvals[i]
					simplex[i], simplex[j] = simplex[j], simplex[i]
				}
			}
		}

		spread := 0.0
		for i := 1; i <= n; i++ {
			if d := math.Abs(fvals[i] - fvals[0]); d > spread {
				spread = d
			}
		}
		if spread < tol {
			return simplex[0], fvals[0], true
		}

		for j := 0; j < n; j++ {
			sum := 0.0
			for i := 0; i < n; i++ {
				sum += simplex[i][j]
			}
			centroid[j] = sum / float64(n)
		}

		for j := 0; j < n; j++ {
			reflected[j] = centroid[j] + (centroid[j] - simplex[n][j])
		}
		fReflected := objective(reflected)

		if fReflected < fvals[0] {
			for j := 0; j < n; j++ {
				expanded[j] = centroid[j] + 2.0*(reflected[j]-centroid[j])
			}
			fExpanded := objective(expanded)
			if fExpanded < fReflected {
				copy(simplex[n], expanded)
				fvals[n] = fExpanded
			} else {
				copy(simplex[n], reflected)
				fvals[n] = fReflected
			}
		} else if fReflected < fvals[n-1] {
			copy(simplex[n], reflected)
			fvals[n] = fReflected
		} else {
			if fReflected < fvals[n] {
				for j := 0; j < n; j++ {
					contracted[j] = centroid[j] + 0.5*(reflected[j]-centroid[j])
				}
			} else {
				for j := 0; j < n; j++ {
					contracted[j] = centroid[j] + 0.5*(simplex[n][j]-centroid[j])
				}
			}
			fContracted := objective(contracted)
			if fContracted < fvals[n] {
				copy(simplex[n], contracted)
				fvals[n] = fContracted
			} else {
				for i := 1; i <= n; i++ {
					for j := 0; j < n; j++ {
						simplex[i][j] = simplex[0][j] + 0.5*(simplex[i][j]-simplex[0][j])
					}
					fvals[i] = objective(simplex[i])
				}
			}
		}
	}
	return simplex[0], fvals[0], false
}

// computeVarianceSeries evaluates the GARCH(1,1) conditional variance series
// for the given return history. Returns an empty slice on invalid params.
func computeVarianceSeries(params GARCHParams, returns []float64) []float64 {
	n := len(returns)
	if n == 0 {
		return nil
	}
	variances := make([]float64, n)

	// Seed with unconditional variance
	unconditional := params.Omega / math.Max(1.0-params.Alpha-params.Beta, 1e-10)
	variances[0] = unconditional

	for t := 1; t < n; t++ {
		r := returns[t-1]
		variances[t] = params.Omega + params.Alpha*r*r + params.Beta*variances[t-1]
		if variances[t] <= 0 {
			variances[t] = unconditional
		}
	}
	return variances
}

// FitGARCH estimates GARCH(1,1) parameters via maximum likelihood.
// Requires at least 30 log-returns. The caller defines the observation calendar.
// Returns an error when fewer than 30 returns are provided or when the fitted
// parameters violate the stationarity constraint (Alpha + Beta ≥ 1).
func FitGARCH(returns []float64) (GARCHParams, error) {
	if len(returns) < 30 {
		return GARCHParams{}, fmt.Errorf("garch: need at least 30 returns, got %d", len(returns)) // wordcheck:ignore
	}

	// Unconditional variance as seed
	var mean, variance float64
	for _, r := range returns {
		mean += r
	}
	mean /= float64(len(returns))
	for _, r := range returns {
		d := r - mean
		variance += d * d
	}
	variance /= float64(len(returns))
	if variance <= 0 {
		return GARCHParams{}, fmt.Errorf("garch: zero or negative variance in return series")
	}

	// Negative log-likelihood
	objective := func(x []float64) float64 {
		omega, alpha, beta := x[0], x[1], x[2]
		const pen = 1e6
		if omega <= 0 {
			return pen * (1 + math.Abs(omega))
		}
		if alpha < 0 {
			return pen * (1 + math.Abs(alpha))
		}
		if beta < 0 {
			return pen * (1 + math.Abs(beta))
		}
		if alpha+beta >= 1.0 {
			return pen * (1 + alpha + beta)
		}

		p := GARCHParams{Omega: omega, Alpha: alpha, Beta: beta}
		varSeries := computeVarianceSeries(p, returns)

		nll := 0.0
		for t, s2 := range varSeries {
			if s2 <= 0 {
				return pen
			}
			r := returns[t]
			nll += math.Log(s2) + r*r/s2
		}
		return 0.5 * nll
	}

	// Initial guess: common stable GARCH(1,1) parameters.
	initial := []float64{variance * 0.02, 0.05, 0.90}
	bestX, _, _ := nelderMeadGARCH(objective, initial, 3000, 1e-9)

	omega := math.Max(bestX[0], 1e-10)
	alpha := math.Max(bestX[1], 0)
	beta := math.Max(bestX[2], 0)

	// Enforce stationarity
	if alpha+beta >= 1.0 {
		scale := 0.99 / (alpha + beta)
		alpha *= scale
		beta *= scale
	}

	params := GARCHParams{Omega: omega, Alpha: alpha, Beta: beta}
	if params.Alpha+params.Beta >= 1.0 {
		return GARCHParams{}, fmt.Errorf("garch: stationarity constraint violated after fit")
	}
	return params, nil
}

// ForecastVolatility returns the N-day ahead annualised volatility forecast
// using GARCH mean reversion: σ²_{t+h} = LRV + (α+β)^h × (σ²_t - LRV).
// It uses DefaultPeriodsPerYear, which is appropriate for continuous markets.
func ForecastVolatility(params GARCHParams, currentVariance float64, horizon int) float64 {
	return ForecastVolatilityWithPeriods(params, currentVariance, horizon, DefaultPeriodsPerYear)
}

// ForecastVolatilityWithPeriods returns an annualized forecast using the caller's
// observation calendar.
func ForecastVolatilityWithPeriods(params GARCHParams, currentVariance float64, horizon int, periodsPerYear float64) float64 {
	if periodsPerYear <= 0 {
		periodsPerYear = DefaultPeriodsPerYear
	}
	if horizon <= 0 {
		return math.Sqrt(currentVariance * periodsPerYear)
	}
	persistence := params.Alpha + params.Beta
	lrv := params.Omega / math.Max(1.0-persistence, 1e-10)
	forecastVar := lrv + math.Pow(persistence, float64(horizon))*(currentVariance-lrv)
	if forecastVar <= 0 {
		forecastVar = lrv
	}
	return math.Sqrt(forecastVar * periodsPerYear)
}

// AverageForecastVolatility returns the annualised volatility forecast
// averaged over the next days daily returns. nextVariance is the conditional
// variance of the next return (day 1); the variance of day h reverts from it
// to the long-run variance at the rate persistence = alpha+beta, so the mean of
// days 1..days is
//
//	LRV + (nextVariance - LRV) * (1 - p^days) / ((1 - p) * days).
//
// days below one is one day.
func AverageForecastVolatility(params GARCHParams, nextVariance float64, days int, periodsPerYear float64) float64 {
	if periodsPerYear <= 0 {
		periodsPerYear = DefaultPeriodsPerYear
	}
	if days < 1 {
		days = 1
	}
	p := params.Alpha + params.Beta
	lrv := params.Omega / math.Max(1.0-p, 1e-10)
	weight := 1.0
	if gap := 1.0 - p; gap > 1e-10 {
		weight = (1.0 - math.Pow(p, float64(days))) / (gap * float64(days))
	}
	variance := lrv + weight*(nextVariance-lrv)
	if variance <= 0 {
		variance = lrv
	}
	return math.Sqrt(variance * periodsPerYear)
}

// ClassifyRegime returns the volatility regime based on the ratio of conditional
// to long-run volatility.
//
//	ratio < 0.75              → "low"
//	0.75 ≤ ratio < 1.25      → "normal"
//	1.25 ≤ ratio < 1.75      → "elevated"
//	ratio ≥ 1.75             → "crisis"
func ClassifyRegime(conditionalVol, longRunVol float64) string {
	if longRunVol <= 0 {
		return "normal"
	}
	ratio := conditionalVol / longRunVol
	switch {
	case ratio < 0.75:
		return "low"
	case ratio < 1.25:
		return "normal"
	case ratio < 1.75:
		return "elevated"
	default:
		return "crisis"
	}
}

// GARCHEstimator maintains a configurable rolling return window and refits the
// model on the caller's chosen cadence. Safe for concurrent use: writes are
// serialised via a mutex and every update publishes a new state value, so a
// state returned by GetState is never modified afterwards.
// One instance per underlying is recommended.
type GARCHEstimator struct {
	mu         sync.RWMutex
	returns    []float64   // ring buffer, capacity config.ReturnWindow
	lastAt     time.Time   // time of the latest observation in returns
	state      *GARCHState // current state, replaced by AddReturn and Fit
	params     GARCHParams // last fitted params
	lastVar    float64     // last conditional variance (σ²_t)
	lastReturn float64     // last return added
	underlying string
	config     GARCHConfig
}

// NewGARCHEstimator creates an estimator for the named underlying.
func NewGARCHEstimator(underlying string) *GARCHEstimator {
	return NewGARCHEstimatorWithConfig(underlying, DefaultGARCHConfig())
}

// NewGARCHEstimatorWithConfig creates an estimator with explicit market
// observation and forecast settings.
func NewGARCHEstimatorWithConfig(underlying string, config GARCHConfig) *GARCHEstimator {
	return &GARCHEstimator{
		underlying: underlying,
		config:     normalizeConfig(config),
		state:      &GARCHState{Regime: "normal"},
	}
}

// Underlying returns the name the estimator was created for.
func (g *GARCHEstimator) Underlying() string { return g.underlying }

// Fit runs maximum likelihood estimation on the current return window.
// Should be called on the cadence defined by the configured market calendar.
// Safe to call concurrently with GetState — acquires a write lock only after
// fit. The fitted state is stamped with the latest observation's time; the
// caller decides whether and how to log the result.
func (g *GARCHEstimator) Fit() error {
	g.mu.RLock()
	returns := make([]float64, len(g.returns))
	copy(returns, g.returns)
	asOf := g.lastAt
	g.mu.RUnlock()

	params, err := FitGARCH(returns)
	if err != nil {
		return fmt.Errorf("garch fit for %s: %w", g.underlying, err)
	}

	// The series' last element is the variance of the window's last return,
	// given what came before it. The forecast for the next period must also
	// fold in that last return, exactly as AddReturn does for each new one.
	varSeries := computeVarianceSeries(params, returns)
	last := returns[len(returns)-1]
	currentVar := params.Omega + params.Alpha*last*last + params.Beta*varSeries[len(varSeries)-1]
	if currentVar <= 0 {
		currentVar = params.Omega / math.Max(1.0-params.Alpha-params.Beta, 1e-10)
	}

	lrv := params.Omega / math.Max(1.0-params.Alpha-params.Beta, 1e-10)
	condVol := math.Sqrt(currentVar * g.config.PeriodsPerYear)
	lrVol := math.Sqrt(lrv * g.config.PeriodsPerYear)

	state := &GARCHState{
		Params:         params,
		ConditionalVol: condVol,
		LongRunVol:     lrVol,
		Regime:         ClassifyRegime(condVol, lrVol),
		ForecastVol7d:  ForecastVolatilityWithPeriods(params, currentVar, g.config.ShortForecastPeriods, g.config.PeriodsPerYear),
		ForecastVol21d: ForecastVolatilityWithPeriods(params, currentVar, g.config.LongForecastPeriods, g.config.PeriodsPerYear),
		AsOf:           asOf,
	}

	g.mu.Lock()
	g.params = params
	g.lastVar = currentVar
	g.state = state
	g.mu.Unlock()
	return nil
}

// AddReturn appends a log-return observed at time at and performs a
// single-step variance update (no full refit). O(1) — safe to call on each
// configured observation boundary. Observations must arrive in time order and
// be finite; anything else is rejected without changing the estimator.
func (g *GARCHEstimator) AddReturn(at time.Time, r float64) error {
	if math.IsNaN(r) || math.IsInf(r, 0) {
		return fmt.Errorf("garch return for %s at %s is not finite", g.underlying, at.Format(time.RFC3339Nano))
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if at.IsZero() || at.Before(g.lastAt) {
		return fmt.Errorf("garch return for %s at %s is out of order (latest %s)", g.underlying, at.Format(time.RFC3339Nano), g.lastAt.Format(time.RFC3339Nano))
	}

	// Ring buffer: cap at the configured observation window.
	if len(g.returns) >= g.config.ReturnWindow {
		g.returns = g.returns[1:]
	}
	g.returns = append(g.returns, r)
	g.lastReturn = r
	g.lastAt = at

	// Single-step variance update (requires fitted params)
	if g.params.Omega > 0 {
		g.lastVar = g.params.Omega + g.params.Alpha*r*r + g.params.Beta*g.lastVar
		if g.lastVar <= 0 {
			lrv := g.params.Omega / math.Max(1.0-g.params.Alpha-g.params.Beta, 1e-10)
			g.lastVar = lrv
		}

		// Publish an updated copy (cheap — no refit). Readers holding the
		// previous state keep an unchanged value.
		next := *g.state
		condVol := math.Sqrt(g.lastVar * g.config.PeriodsPerYear)
		next.ConditionalVol = condVol
		next.Regime = ClassifyRegime(condVol, next.LongRunVol)
		next.ForecastVol7d = ForecastVolatilityWithPeriods(g.params, g.lastVar, g.config.ShortForecastPeriods, g.config.PeriodsPerYear)
		next.ForecastVol21d = ForecastVolatilityWithPeriods(g.params, g.lastVar, g.config.LongForecastPeriods, g.config.PeriodsPerYear)
		next.AsOf = at
		g.state = &next
	}
	return nil
}

// GetState returns the current GARCH state. Returns a default "normal" state
// when Fit has not been called yet. The estimator never modifies a state after
// publishing it, so the returned pointer is safe to read concurrently; callers
// must not modify it either.
func (g *GARCHEstimator) GetState() *GARCHState {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.state
}

// LoadReturns replaces the internal return window (e.g. on startup from
// historical data) with returns whose latest observation was at asOf.
// Triggers Fit automatically.
func (g *GARCHEstimator) LoadReturns(asOf time.Time, returns []float64) error {
	if asOf.IsZero() {
		return fmt.Errorf("garch returns for %s need the time of their latest observation", g.underlying) // wordcheck:ignore
	}
	for i, r := range returns {
		if math.IsNaN(r) || math.IsInf(r, 0) {
			return fmt.Errorf("garch return %d for %s is not finite", i, g.underlying)
		}
	}
	cap := g.config.ReturnWindow
	if len(returns) > cap {
		returns = returns[len(returns)-cap:]
	}
	g.mu.Lock()
	g.returns = make([]float64, len(returns))
	copy(g.returns, returns)
	g.lastAt = asOf
	g.mu.Unlock()

	return g.Fit()
}
