// From dedun/core/pricing/black76.go, 6 Dec 2026; changes: none.

// Package pricing provides market-neutral options pricing models and Greeks.
package pricing

import (
	"fmt"
	"math"
	"sync"
)

// Black76Model implements the Black-76 model for futures options pricing.
// Black-76 is appropriate for options on futures and forwards, including
// derivatives commonly traded on centralized and decentralized venues.
type Black76Model struct {
	riskFreeRate float64
}

// NewBlack76Model creates a new Black76 pricing model.
func NewBlack76Model(riskFreeRate float64) *Black76Model {
	return &Black76Model{
		riskFreeRate: riskFreeRate,
	}
}

// Black76Params contains parameters for Black76 calculation.
type Black76Params struct {
	FuturesPrice float64 // Forward/Futures price
	Strike       float64 // Strike price
	TimeToExpiry float64 // Time to expiry in years
	Volatility   float64 // Implied volatility (annualized)
	RiskFreeRate float64 // Risk-free rate (annualized)
	IsCall       bool    // True for call, false for put
}

// Greeks contains all calculated Greek values.
type Greeks struct {
	Delta float64 // Rate of change of option price with respect to underlying
	Gamma float64 // Rate of change of delta with respect to underlying
	Theta float64 // Rate of change of option price with respect to time (per day)
	Vega  float64 // Rate of change of option price with respect to volatility (per 1%)
	Rho   float64 // Rate of change of option price with respect to risk-free rate

	// Additional derived Greeks
	Vanna float64 // Rate of change of delta with respect to volatility
	Charm float64 // Rate of change of delta with respect to time
	Vomma float64 // Rate of change of vega with respect to volatility

	// Efficiency metrics
	DeltaPerDollar float64 // Delta per dollar of premium
	GammaPerDollar float64 // Gamma per dollar of premium
	ThetaPerDollar float64 // Theta per dollar of premium (absolute)
}

// Price calculates the option price using Black76 model.
func (m *Black76Model) Price(params Black76Params) float64 {
	// Use params.RiskFreeRate if provided, otherwise fall back to model rate
	effectiveRate := params.RiskFreeRate
	if effectiveRate == 0 {
		effectiveRate = m.riskFreeRate
	}

	// Handle zero/negative time or zero volatility: return discounted intrinsic
	if params.TimeToExpiry <= 0 || params.Volatility <= 0 {
		discountFactor := math.Exp(-effectiveRate * math.Max(params.TimeToExpiry, 0))
		if params.IsCall {
			return discountFactor * math.Max(params.FuturesPrice-params.Strike, 0)
		}
		return discountFactor * math.Max(params.Strike-params.FuturesPrice, 0)
	}

	d1, d2 := m.calculateD1D2(params)
	discountFactor := math.Exp(-effectiveRate * params.TimeToExpiry)

	if params.IsCall {
		// Call price: e^(-rT) * [F * N(d1) - K * N(d2)]
		return discountFactor * (params.FuturesPrice*NormalCDF(d1) - params.Strike*NormalCDF(d2))
	}

	// Put price: e^(-rT) * [K * N(-d2) - F * N(-d1)]
	return discountFactor * (params.Strike*NormalCDF(-d2) - params.FuturesPrice*NormalCDF(-d1))
}

// CalculateGreeks calculates all Greeks for the given parameters.
func (m *Black76Model) CalculateGreeks(params Black76Params) Greeks {
	// Use params.RiskFreeRate if provided, otherwise fall back to model rate
	effectiveRate := params.RiskFreeRate
	if effectiveRate == 0 {
		effectiveRate = m.riskFreeRate
	}

	// Guard against invalid inputs
	if params.TimeToExpiry <= 0 || params.Volatility <= 0 || params.FuturesPrice <= 0 || params.Strike <= 0 {
		return Greeks{}
	}

	d1, d2 := m.calculateD1D2(params)
	sqrtT := math.Sqrt(params.TimeToExpiry)
	discountFactor := math.Exp(-effectiveRate * params.TimeToExpiry)

	premium := m.Price(params)

	greeks := Greeks{}

	// Delta
	if params.IsCall {
		greeks.Delta = discountFactor * NormalCDF(d1)
	} else {
		greeks.Delta = discountFactor * (NormalCDF(d1) - 1)
	}

	// Gamma (same for calls and puts)
	greeks.Gamma = discountFactor * NormalPDF(d1) / (params.FuturesPrice * params.Volatility * sqrtT)

	// Vega (per 1% change in volatility)
	greeks.Vega = discountFactor * params.FuturesPrice * NormalPDF(d1) * sqrtT / 100.0

	// Theta (per day)
	firstTerm := -discountFactor * params.FuturesPrice * NormalPDF(d1) * params.Volatility / (2 * sqrtT)
	if params.IsCall {
		secondTerm := effectiveRate * params.FuturesPrice * discountFactor * NormalCDF(d1)
		thirdTerm := effectiveRate * params.Strike * discountFactor * NormalCDF(d2)
		greeks.Theta = (firstTerm - secondTerm + thirdTerm) / 365.0
	} else {
		secondTerm := effectiveRate * params.FuturesPrice * discountFactor * NormalCDF(-d1)
		thirdTerm := effectiveRate * params.Strike * discountFactor * NormalCDF(-d2)
		greeks.Theta = (firstTerm + secondTerm - thirdTerm) / 365.0
	}

	// Rho (per 1% change in interest rate) — Black-76 correct formula.
	if params.IsCall {
		greeks.Rho = -params.TimeToExpiry * discountFactor * params.Strike * NormalCDF(d2) / 100.0
	} else {
		greeks.Rho = params.TimeToExpiry * discountFactor * params.Strike * NormalCDF(-d2) / 100.0
	}

	// Advanced Greeks
	greeks.Vanna = m.calculateVanna(params, d1, d2)
	greeks.Charm = m.calculateCharm(params, d1, d2)
	greeks.Vomma = m.calculateVomma(params, d1)

	// Efficiency metrics
	if premium > 0 {
		greeks.DeltaPerDollar = math.Abs(greeks.Delta) / premium
		greeks.GammaPerDollar = greeks.Gamma / premium
		greeks.ThetaPerDollar = math.Abs(greeks.Theta) / premium
	}

	return greeks
}

// calculateD1D2 calculates d1 and d2 for Black76 model.
func (m *Black76Model) calculateD1D2(params Black76Params) (float64, float64) {
	if params.TimeToExpiry <= 0 || params.Volatility <= 0 {
		return 0, 0
	}

	sqrtT := math.Sqrt(params.TimeToExpiry)
	volSqrtT := params.Volatility * sqrtT

	d1 := (math.Log(params.FuturesPrice/params.Strike) + (params.Volatility*params.Volatility/2)*params.TimeToExpiry) / volSqrtT
	d2 := d1 - volSqrtT

	return d1, d2
}

// calculateVanna calculates Vanna (dDelta/dVol).
func (m *Black76Model) calculateVanna(params Black76Params, d1, d2 float64) float64 {
	discountFactor := math.Exp(-params.RiskFreeRate * params.TimeToExpiry)
	return -discountFactor * NormalPDF(d1) * d2 / params.Volatility
}

// calculateCharm calculates Charm (dDelta/dTime).
func (m *Black76Model) calculateCharm(params Black76Params, d1, d2 float64) float64 {
	effectiveRate := params.RiskFreeRate
	if effectiveRate == 0 {
		effectiveRate = m.riskFreeRate
	}

	if params.TimeToExpiry <= 0 || params.Volatility <= 0 {
		return 0
	}

	discountFactor := math.Exp(-effectiveRate * params.TimeToExpiry)
	sqrtT := math.Sqrt(params.TimeToExpiry)

	term2 := discountFactor * NormalPDF(d1) * (2*effectiveRate*params.TimeToExpiry - d2*params.Volatility*sqrtT) / (2 * params.TimeToExpiry * params.Volatility * sqrtT)

	if params.IsCall {
		term1 := effectiveRate * discountFactor * NormalCDF(d1)
		return (-term1 - term2) / 365.0
	}

	term1 := effectiveRate * discountFactor * NormalCDF(-d1)
	return (term1 - term2) / 365.0
}

// calculateVomma calculates Vomma (dVega/dVol).
func (m *Black76Model) calculateVomma(params Black76Params, d1 float64) float64 {
	discountFactor := math.Exp(-params.RiskFreeRate * params.TimeToExpiry)
	sqrtT := math.Sqrt(params.TimeToExpiry)

	_, d2 := m.calculateD1D2(params)

	return discountFactor * params.FuturesPrice * NormalPDF(d1) * sqrtT * d1 * d2 / (params.Volatility * 100.0)
}

// ImpliedVolatility calculates implied volatility using Newton-Raphson method.
func (m *Black76Model) ImpliedVolatility(params Black76Params, marketPrice float64, maxIterations int, tolerance float64) float64 {
	// Initial guess using Brenner-Subrahmanyam approximation
	sqrtT := math.Sqrt(params.TimeToExpiry)
	iv := marketPrice * math.Sqrt(2*math.Pi) / (params.FuturesPrice * sqrtT)

	if iv <= 0 {
		iv = 0.2 // Default to 20% if approximation fails
	}

	for i := 0; i < maxIterations; i++ {
		params.Volatility = iv

		calculatedPrice := m.Price(params)
		vega := m.CalculateGreeks(params).Vega * 100.0 // Convert to per 100% change

		priceDiff := calculatedPrice - marketPrice
		if math.Abs(priceDiff) < tolerance {
			return iv
		}

		if vega < 1e-10 {
			break
		}

		// Newton-Raphson update
		iv = iv - priceDiff/vega

		if iv < 0.01 {
			iv = 0.01
		} else if iv > 5.0 {
			iv = 5.0
		}
	}

	return iv
}

// NormalCDF calculates the cumulative distribution function for standard normal distribution.
func NormalCDF(x float64) float64 {
	return 0.5 * (1.0 + math.Erf(x/math.Sqrt2))
}

// NormalPDF calculates the probability density function for standard normal distribution.
func NormalPDF(x float64) float64 {
	return math.Exp(-x*x/2.0) / math.Sqrt(2.0*math.Pi)
}

// FastBlack76Calculator provides optimized batch calculation of Greeks.
// It is safe for concurrent use from multiple goroutines.
type FastBlack76Calculator struct {
	model *Black76Model
	mu    sync.RWMutex
	cache map[string]*Greeks
}

// NewFastBlack76Calculator creates a calculator with caching.
func NewFastBlack76Calculator(riskFreeRate float64) *FastBlack76Calculator {
	return &FastBlack76Calculator{
		model: NewBlack76Model(riskFreeRate),
		cache: make(map[string]*Greeks),
	}
}

// BatchCalculateGreeks calculates Greeks for multiple options.
// Results are returned in the same order as paramsList.
func (c *FastBlack76Calculator) BatchCalculateGreeks(paramsList []Black76Params, useCache bool) []Greeks {
	results := make([]Greeks, len(paramsList))

	for i, params := range paramsList {
		if useCache {
			key := c.generateCacheKey(params)
			c.mu.RLock()
			cached, exists := c.cache[key]
			c.mu.RUnlock()
			if exists {
				results[i] = *cached
				continue
			}
		}

		greeks := c.model.CalculateGreeks(params)
		results[i] = greeks

		if useCache {
			key := c.generateCacheKey(params)
			g := greeks
			c.mu.Lock()
			c.cache[key] = &g
			c.mu.Unlock()
		}
	}

	return results
}

// generateCacheKey creates a unique key for caching.
func (c *FastBlack76Calculator) generateCacheKey(params Black76Params) string {
	return fmt.Sprintf("%.4f_%.4f_%.6f_%.6f_%t_%.6f",
		params.FuturesPrice, params.Strike, params.TimeToExpiry, params.Volatility, params.IsCall, params.RiskFreeRate)
}

// ClearCache clears the Greeks cache.
func (c *FastBlack76Calculator) ClearCache() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache = make(map[string]*Greeks)
}
