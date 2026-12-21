// From dedun/core/pricing/black76_test.go, 6 Dec 2026; changes: none.

package pricing

import (
	"math"
	"sync"
	"testing"
)

// TestNewBlack76Model tests the creation of a new Black76 model
func TestNewBlack76Model(t *testing.T) {
	riskFreeRate := 0.05
	model := NewBlack76Model(riskFreeRate)

	if model == nil {
		t.Fatal("NewBlack76Model returned nil")
	}

	if model.riskFreeRate != riskFreeRate {
		t.Errorf("Expected risk-free rate %f, got %f", riskFreeRate, model.riskFreeRate)
	}
}

// TestBlack76Price tests the Price method with various scenarios
func TestBlack76Price(t *testing.T) {
	model := NewBlack76Model(0.05)

	tests := []struct {
		name      string
		params    Black76Params
		expected  float64
		tolerance float64
	}{
		{
			name: "ITM Call",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       95.0,
				TimeToExpiry: 0.25,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			expected:  6.80, // Approximate value
			tolerance: 1.0,
		},
		{
			name: "OTM Call",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       105.0,
				TimeToExpiry: 0.25,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			expected:  2.17, // Approximate value
			tolerance: 1.0,
		},
		{
			name: "ITM Put",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       105.0,
				TimeToExpiry: 0.25,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       false,
			},
			expected:  6.98, // Approximate value
			tolerance: 1.0,
		},
		{
			name: "ATM Call",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       100.0,
				TimeToExpiry: 0.25,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			expected:  3.94, // Approximate value
			tolerance: 0.5,
		},
		{
			name: "Zero Time to Expiry - ITM Call",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       95.0,
				TimeToExpiry: 0.0,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			expected:  5.0, // Intrinsic value
			tolerance: 0.01,
		},
		{
			name: "Zero Time to Expiry - OTM Call",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       105.0,
				TimeToExpiry: 0.0,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			expected:  0.0, // No value
			tolerance: 0.01,
		},
		{
			name: "Zero Volatility - ITM Call",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       95.0,
				TimeToExpiry: 0.25,
				Volatility:   0.0,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			expected:  4.94, // Discounted intrinsic value: 5 * e^(-0.05*0.25)
			tolerance: 0.1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			price := model.Price(tt.params)
			if math.Abs(price-tt.expected) > tt.tolerance {
				t.Errorf("Price(%+v) = %f, expected %f (tolerance %f)",
					tt.params, price, tt.expected, tt.tolerance)
			}
		})
	}
}

// TestCalculateGreeks tests the Greek calculations
func TestCalculateGreeks(t *testing.T) {
	model := NewBlack76Model(0.05)

	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	greeks := model.CalculateGreeks(params)

	// Test Delta (should be around 0.5 for ATM call)
	if greeks.Delta < 0.4 || greeks.Delta > 0.6 {
		t.Errorf("Delta = %f, expected around 0.5 for ATM call", greeks.Delta)
	}

	// Test Gamma (should be positive)
	if greeks.Gamma <= 0 {
		t.Errorf("Gamma = %f, expected positive value", greeks.Gamma)
	}

	// Test Vega (should be positive)
	if greeks.Vega <= 0 {
		t.Errorf("Vega = %f, expected positive value", greeks.Vega)
	}

	// Test Theta (should be negative for long options)
	if greeks.Theta >= 0 {
		t.Errorf("Theta = %f, expected negative value for long option", greeks.Theta)
	}
}

// TestGreeksForPut tests Greek calculations for put options
func TestGreeksForPut(t *testing.T) {
	model := NewBlack76Model(0.05)

	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       false,
	}

	greeks := model.CalculateGreeks(params)

	// Test Delta (should be around -0.5 for ATM put)
	if greeks.Delta > -0.4 || greeks.Delta < -0.6 {
		t.Errorf("Delta = %f, expected around -0.5 for ATM put", greeks.Delta)
	}

	// Test Gamma (should be positive and same as call)
	if greeks.Gamma <= 0 {
		t.Errorf("Gamma = %f, expected positive value", greeks.Gamma)
	}

	// Test Vega (should be positive and same as call)
	if greeks.Vega <= 0 {
		t.Errorf("Vega = %f, expected positive value", greeks.Vega)
	}
}

// TestGreeksEdgeCases tests Greek calculations with edge cases
func TestGreeksEdgeCases(t *testing.T) {
	model := NewBlack76Model(0.05)

	tests := []struct {
		name   string
		params Black76Params
	}{
		{
			name: "Zero Time to Expiry",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       100.0,
				TimeToExpiry: 0.0,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
		},
		{
			name: "Zero Volatility",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       100.0,
				TimeToExpiry: 0.25,
				Volatility:   0.0,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
		},
		{
			name: "Zero Strike",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       0.0,
				TimeToExpiry: 0.25,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
		},
		{
			name: "Zero Futures Price",
			params: Black76Params{
				FuturesPrice: 0.0,
				Strike:       100.0,
				TimeToExpiry: 0.25,
				Volatility:   0.20,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Should not panic
			greeks := model.CalculateGreeks(tt.params)
			_ = greeks // Use the result
		})
	}
}

// TestEfficiencyMetrics tests the efficiency metric calculations
func TestEfficiencyMetrics(t *testing.T) {
	model := NewBlack76Model(0.05)

	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	greeks := model.CalculateGreeks(params)
	premium := model.Price(params)

	if premium > 0 {
		// Test DeltaPerDollar
		expectedDeltaPerDollar := math.Abs(greeks.Delta) / premium
		if math.Abs(greeks.DeltaPerDollar-expectedDeltaPerDollar) > 0.0001 {
			t.Errorf("DeltaPerDollar = %f, expected %f", greeks.DeltaPerDollar, expectedDeltaPerDollar)
		}

		// Test GammaPerDollar
		expectedGammaPerDollar := greeks.Gamma / premium
		if math.Abs(greeks.GammaPerDollar-expectedGammaPerDollar) > 0.0001 {
			t.Errorf("GammaPerDollar = %f, expected %f", greeks.GammaPerDollar, expectedGammaPerDollar)
		}

		// Test ThetaPerDollar
		expectedThetaPerDollar := math.Abs(greeks.Theta) / premium
		if math.Abs(greeks.ThetaPerDollar-expectedThetaPerDollar) > 0.0001 {
			t.Errorf("ThetaPerDollar = %f, expected %f", greeks.ThetaPerDollar, expectedThetaPerDollar)
		}
	}
}

// TestImpliedVolatility tests the implied volatility calculation
func TestImpliedVolatility(t *testing.T) {
	model := NewBlack76Model(0.05)

	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	// Calculate the theoretical price at 20% volatility
	theoreticalPrice := model.Price(params)

	// Now try to back out the implied volatility
	params.Volatility = 0.0 // Reset volatility
	iv := model.ImpliedVolatility(params, theoreticalPrice, 100, 0.0001)

	// Should recover approximately 20% volatility
	if math.Abs(iv-0.20) > 0.01 {
		t.Errorf("ImpliedVolatility = %f, expected 0.20", iv)
	}
}

// TestImpliedVolatilityEdgeCases tests implied volatility with edge cases
func TestImpliedVolatilityEdgeCases(t *testing.T) {
	model := NewBlack76Model(0.05)

	tests := []struct {
		name        string
		params      Black76Params
		marketPrice float64
	}{
		{
			name: "Very Low Price",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       100.0,
				TimeToExpiry: 0.25,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			marketPrice: 0.01,
		},
		{
			name: "Very High Price",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       100.0,
				TimeToExpiry: 0.25,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			marketPrice: 50.0,
		},
		{
			name: "Zero Market Price",
			params: Black76Params{
				FuturesPrice: 100.0,
				Strike:       150.0,
				TimeToExpiry: 0.25,
				RiskFreeRate: 0.05,
				IsCall:       true,
			},
			marketPrice: 0.0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Should not panic and should return a reasonable value
			iv := model.ImpliedVolatility(tt.params, tt.marketPrice, 100, 0.0001)
			if iv < 0.01 || iv > 5.0 {
				t.Errorf("ImpliedVolatility = %f, expected value between 0.01 and 5.0", iv)
			}
		})
	}
}

// TestNormalCDF tests the normal cumulative distribution function
func TestNormalCDF(t *testing.T) {
	tests := []struct {
		x         float64
		expected  float64
		tolerance float64
	}{
		{0.0, 0.5, 0.0001},
		{1.0, 0.8413, 0.001},
		{-1.0, 0.1587, 0.001},
		{2.0, 0.9772, 0.001},
		{-2.0, 0.0228, 0.001},
	}

	for _, tt := range tests {
		result := NormalCDF(tt.x)
		if math.Abs(result-tt.expected) > tt.tolerance {
			t.Errorf("NormalCDF(%f) = %f, expected %f", tt.x, result, tt.expected)
		}
	}
}

// TestNormalPDF tests the normal probability density function
func TestNormalPDF(t *testing.T) {
	tests := []struct {
		x         float64
		expected  float64
		tolerance float64
	}{
		{0.0, 0.3989, 0.001},
		{1.0, 0.2420, 0.001},
		{-1.0, 0.2420, 0.001},
		{2.0, 0.0540, 0.001},
	}

	for _, tt := range tests {
		result := NormalPDF(tt.x)
		if math.Abs(result-tt.expected) > tt.tolerance {
			t.Errorf("NormalPDF(%f) = %f, expected %f", tt.x, result, tt.expected)
		}
	}
}

// TestFastBlack76Calculator tests the fast calculator with caching
func TestFastBlack76Calculator(t *testing.T) {
	calc := NewFastBlack76Calculator(0.05)

	if calc == nil {
		t.Fatal("NewFastBlack76Calculator returned nil")
	}

	if calc.model == nil {
		t.Fatal("FastBlack76Calculator model is nil")
	}

	if calc.cache == nil {
		t.Fatal("FastBlack76Calculator cache is nil")
	}
}

// TestBatchCalculateGreeks tests batch Greek calculations
func TestBatchCalculateGreeks(t *testing.T) {
	calc := NewFastBlack76Calculator(0.05)

	paramsList := []Black76Params{
		{
			FuturesPrice: 100.0,
			Strike:       95.0,
			TimeToExpiry: 0.25,
			Volatility:   0.20,
			RiskFreeRate: 0.05,
			IsCall:       true,
		},
		{
			FuturesPrice: 100.0,
			Strike:       100.0,
			TimeToExpiry: 0.25,
			Volatility:   0.20,
			RiskFreeRate: 0.05,
			IsCall:       true,
		},
		{
			FuturesPrice: 100.0,
			Strike:       105.0,
			TimeToExpiry: 0.25,
			Volatility:   0.20,
			RiskFreeRate: 0.05,
			IsCall:       true,
		},
	}

	// Test without cache
	results := calc.BatchCalculateGreeks(paramsList, false)
	if len(results) != len(paramsList) {
		t.Errorf("Expected %d results, got %d", len(paramsList), len(results))
	}

	// Verify results are reasonable
	for i, greeks := range results {
		if greeks.Delta == 0 && greeks.Gamma == 0 {
			t.Errorf("Result %d has zero Greeks", i)
		}
	}
}

// TestBatchCalculateGreeksWithCache tests batch calculations with caching
func TestBatchCalculateGreeksWithCache(t *testing.T) {
	calc := NewFastBlack76Calculator(0.05)

	paramsList := []Black76Params{
		{
			FuturesPrice: 100.0,
			Strike:       100.0,
			TimeToExpiry: 0.25,
			Volatility:   0.20,
			RiskFreeRate: 0.05,
			IsCall:       true,
		},
	}

	// First call - should populate cache
	results1 := calc.BatchCalculateGreeks(paramsList, true)

	// Second call - should use cache
	results2 := calc.BatchCalculateGreeks(paramsList, true)

	// Results should be identical
	if results1[0].Delta != results2[0].Delta {
		t.Errorf("Cached results differ: Delta %f vs %f", results1[0].Delta, results2[0].Delta)
	}

	// Clear cache
	calc.ClearCache()

	// Cache should be empty
	if len(calc.cache) != 0 {
		t.Errorf("Cache not cleared, size = %d", len(calc.cache))
	}
}

// TestGenerateCacheKey tests cache key generation
func TestGenerateCacheKey(t *testing.T) {
	calc := NewFastBlack76Calculator(0.05)

	params1 := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	params2 := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	params3 := Black76Params{
		FuturesPrice: 100.0,
		Strike:       101.0, // Different strike
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	key1 := calc.generateCacheKey(params1)
	key2 := calc.generateCacheKey(params2)
	key3 := calc.generateCacheKey(params3)

	// Same parameters should generate same key
	if key1 != key2 {
		t.Errorf("Same parameters generated different keys: %s vs %s", key1, key2)
	}

	// Different parameters should generate different keys
	if key1 == key3 {
		t.Errorf("Different parameters generated same key: %s", key1)
	}
}

// TestPutCallParity tests put-call parity relationship
func TestPutCallParity(t *testing.T) {
	model := NewBlack76Model(0.05)

	futuresPrice := 100.0
	strike := 100.0
	timeToExpiry := 0.25
	volatility := 0.20
	riskFreeRate := 0.05

	callParams := Black76Params{
		FuturesPrice: futuresPrice,
		Strike:       strike,
		TimeToExpiry: timeToExpiry,
		Volatility:   volatility,
		RiskFreeRate: riskFreeRate,
		IsCall:       true,
	}

	putParams := Black76Params{
		FuturesPrice: futuresPrice,
		Strike:       strike,
		TimeToExpiry: timeToExpiry,
		Volatility:   volatility,
		RiskFreeRate: riskFreeRate,
		IsCall:       false,
	}

	callPrice := model.Price(callParams)
	putPrice := model.Price(putParams)

	// Put-Call Parity for Black76: C - P = e^(-rT) * (F - K)
	discountFactor := math.Exp(-riskFreeRate * timeToExpiry)
	expectedDifference := discountFactor * (futuresPrice - strike)
	actualDifference := callPrice - putPrice

	tolerance := 0.01
	if math.Abs(actualDifference-expectedDifference) > tolerance {
		t.Errorf("Put-Call Parity violated: C - P = %f, expected %f",
			actualDifference, expectedDifference)
	}
}

// BenchmarkPrice benchmarks the Price method
func BenchmarkPrice(b *testing.B) {
	model := NewBlack76Model(0.05)
	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = model.Price(params)
	}
}

// BenchmarkCalculateGreeks benchmarks the CalculateGreeks method
func BenchmarkCalculateGreeks(b *testing.B) {
	model := NewBlack76Model(0.05)
	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		Volatility:   0.20,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = model.CalculateGreeks(params)
	}
}

// BenchmarkBatchCalculateGreeks benchmarks batch Greek calculations
func BenchmarkBatchCalculateGreeks(b *testing.B) {
	calc := NewFastBlack76Calculator(0.05)

	paramsList := make([]Black76Params, 100)
	for i := 0; i < 100; i++ {
		paramsList[i] = Black76Params{
			FuturesPrice: 100.0,
			Strike:       float64(90 + i),
			TimeToExpiry: 0.25,
			Volatility:   0.20,
			RiskFreeRate: 0.05,
			IsCall:       true,
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = calc.BatchCalculateGreeks(paramsList, false)
	}
}

// TestBatchCalculateGreeksConcurrent verifies the cache is safe for concurrent use.
// Run with: go test -race ./pricing/...
func TestBatchCalculateGreeksConcurrent(t *testing.T) {
	calc := NewFastBlack76Calculator(0.05)
	params := []Black76Params{
		{FuturesPrice: 100.0, Strike: 100.0, TimeToExpiry: 0.25, Volatility: 0.20, RiskFreeRate: 0.05, IsCall: true},
		{FuturesPrice: 100.0, Strike: 105.0, TimeToExpiry: 0.25, Volatility: 0.22, RiskFreeRate: 0.05, IsCall: true},
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results := calc.BatchCalculateGreeks(params, true)
			if len(results) != 2 {
				t.Errorf("expected 2 results, got %d", len(results))
			}
		}()
	}
	wg.Wait()
}

// BenchmarkImpliedVolatility benchmarks the ImpliedVolatility method
func BenchmarkImpliedVolatility(b *testing.B) {
	model := NewBlack76Model(0.05)
	params := Black76Params{
		FuturesPrice: 100.0,
		Strike:       100.0,
		TimeToExpiry: 0.25,
		RiskFreeRate: 0.05,
		IsCall:       true,
	}
	marketPrice := 4.0

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = model.ImpliedVolatility(params, marketPrice, 100, 0.0001)
	}
}
