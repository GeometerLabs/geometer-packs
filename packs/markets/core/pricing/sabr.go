// From dedun/core/pricing/sabr.go, 6 Dec 2026; changes: none.

package pricing

import (
	"fmt"
	"math"
)

// SABRParams holds calibrated SABR model parameters for a single expiry slice.
// Beta is fixed at 0.5 by the current calibration convention. Stability constraints:
// Alpha > 0, -1 < Rho < 1, Nu > 0.
type SABRParams struct {
	Alpha float64 // vol-of-forward level (> 0)
	Beta  float64 // CEV exponent, fixed at 0.5 by the current calibration convention
	Rho   float64 // forward-vol correlation (-1, 1)
	Nu    float64 // vol-of-vol (> 0)
}

// SABRCalibrationResult wraps calibrated parameters with quality metadata.
type SABRCalibrationResult struct {
	Params    SABRParams
	RMSE      float64 // root mean squared error in IV space
	NumPoints int     // number of market points used
	Converged bool    // true when RMSE < 0.03 or Nelder-Mead converged within tol
}

// SABRImpliedVol returns the implied volatility from Hagan et al. (2002).
// F is the forward price, K the strike, T the time to expiry in years.
// Output is clamped to [0.01, 3.0] to prevent optimizer divergence.
func SABRImpliedVol(F, K, T float64, p SABRParams) float64 {
	if T <= 0 || F <= 0 || K <= 0 || p.Alpha <= 0 || p.Nu <= 0 {
		return 0.01
	}

	alpha := p.Alpha
	beta := p.Beta
	rho := p.Rho
	nu := p.Nu

	oneMBeta := 1.0 - beta
	FKmid := math.Pow(F*K, oneMBeta/2.0) // (FK)^((1-β)/2)
	FKmid2 := FKmid * FKmid

	// Time correction: 1 + (term1 + term2 + term3) × T
	t1 := oneMBeta * oneMBeta * alpha * alpha / (24.0 * FKmid2)
	t2 := rho * beta * nu * alpha / (4.0 * FKmid)
	t3 := (2.0 - 3.0*rho*rho) * nu * nu / 24.0
	timeCorr := 1.0 + (t1+t2+t3)*T

	var sigma float64

	// ATM case: singularity avoided via L'Hôpital limit
	if math.Abs(F-K) < F*1e-7 {
		sigma = alpha / math.Pow(F, oneMBeta) * timeCorr
	} else {
		logFK := math.Log(F / K)
		logFK2 := logFK * logFK
		logFK4 := logFK2 * logFK2

		// z = (ν/α) × (FK)^((1-β)/2) × ln(F/K)
		z := nu / alpha * FKmid * logFK

		// z/x(z) ratio; x(z) = log((√(1-2ρz+z²) + z - ρ) / (1-ρ))
		var zOverX float64
		if math.Abs(z) < 1e-10 {
			zOverX = 1.0
		} else {
			disc := math.Sqrt(1.0 - 2.0*rho*z + z*z)
			numerator := disc + z - rho
			denominator := 1.0 - rho
			if numerator <= 0 || denominator <= 0 {
				zOverX = 1.0
			} else {
				xz := math.Log(numerator / denominator)
				if math.Abs(xz) < 1e-14 {
					zOverX = 1.0
				} else {
					zOverX = z / xz
				}
			}
		}

		oneMBeta2 := oneMBeta * oneMBeta
		den := FKmid * (1.0 + oneMBeta2/24.0*logFK2 + oneMBeta2*oneMBeta2/1920.0*logFK4)
		if den <= 0 {
			return 0.01
		}

		sigma = alpha / den * zOverX * timeCorr
	}

	if sigma < 0.01 {
		return 0.01
	}
	if sigma > 3.0 {
		return 3.0
	}
	return sigma
}

// nelderMead minimises objective using the downhill simplex method.
// Returns (bestPoint, bestValue, converged). Constraint violations should be
// penalised inside objective with a large constant (e.g. +1e6) rather than
// clamping, so the landscape is smooth near boundaries.
//
// Coefficients: reflect=1, expand=2, contract=0.5, shrink=0.5 (standard).
func nelderMead(
	objective func([]float64) float64,
	initial []float64,
	maxIter int,
	tol float64,
) ([]float64, float64, bool) {
	n := len(initial)

	// Build n+1 simplex vertices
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
			v[i-1] = 0.1
		}
		simplex[i] = v
		fvals[i] = objective(v)
	}

	centroid := make([]float64, n)
	reflected := make([]float64, n)
	expanded := make([]float64, n)
	contracted := make([]float64, n)

	for iter := 0; iter < maxIter; iter++ {
		// Sort ascending by function value (insertion sort — n is always 3)
		for i := 0; i < n+1; i++ {
			for j := i + 1; j < n+1; j++ {
				if fvals[j] < fvals[i] {
					fvals[i], fvals[j] = fvals[j], fvals[i]
					simplex[i], simplex[j] = simplex[j], simplex[i]
				}
			}
		}

		// Convergence: max spread in f values across simplex
		spread := 0.0
		for i := 1; i <= n; i++ {
			if d := math.Abs(fvals[i] - fvals[0]); d > spread {
				spread = d
			}
		}
		if spread < tol {
			return simplex[0], fvals[0], true
		}

		// Centroid of all but worst (index n)
		for j := 0; j < n; j++ {
			sum := 0.0
			for i := 0; i < n; i++ {
				sum += simplex[i][j]
			}
			centroid[j] = sum / float64(n)
		}

		// Reflection
		for j := 0; j < n; j++ {
			reflected[j] = centroid[j] + (centroid[j] - simplex[n][j])
		}
		fReflected := objective(reflected)

		if fReflected < fvals[0] {
			// Expansion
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
			// Contraction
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
				// Shrink all toward best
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

// CalibrateSABR fits Alpha, Rho, Nu with Beta fixed at 0.5 to observed market
// implied volatilities. Requires at least 5 valid vol points (IV ∈ (0.01, 3.0)).
// Returns an error for fewer than 5 valid points. Results with RMSE < 0.03 are
// marked Converged=true regardless of Nelder-Mead termination condition.
func CalibrateSABR(F, T float64, marketStrikes, marketIVs []float64) (SABRCalibrationResult, error) {
	if len(marketStrikes) != len(marketIVs) {
		return SABRCalibrationResult{}, fmt.Errorf("sabr: strikes and IVs must have equal length")
	}

	type point struct{ K, IV float64 }
	var valid []point
	for i, K := range marketStrikes {
		iv := marketIVs[i]
		if K > 0 && iv > 0.01 && iv < 3.0 {
			valid = append(valid, point{K, iv})
		}
	}
	if len(valid) < 5 {
		return SABRCalibrationResult{}, fmt.Errorf("sabr: need ≥5 valid vol points, got %d", len(valid))
	}

	const beta = 0.5

	// Seed alpha with the IV of the strike nearest to the forward
	atmIV := valid[0].IV
	bestDist := math.MaxFloat64
	for _, pt := range valid {
		if d := math.Abs(pt.K - F); d < bestDist {
			bestDist = d
			atmIV = pt.IV
		}
	}

	objective := func(x []float64) float64 {
		alpha, rho, nu := x[0], x[1], x[2]
		const pen = 1e6
		if alpha <= 0 {
			return pen * (1.0 + math.Abs(alpha))
		}
		if rho <= -1.0 || rho >= 1.0 {
			return pen
		}
		if nu <= 0 {
			return pen * (1.0 + math.Abs(nu))
		}
		p := SABRParams{Alpha: alpha, Beta: beta, Rho: rho, Nu: nu}
		sse := 0.0
		for _, pt := range valid {
			diff := SABRImpliedVol(F, pt.K, T, p) - pt.IV
			sse += diff * diff
		}
		return sse
	}

	bestX, _, nmConverged := nelderMead(objective, []float64{atmIV, -0.3, 0.4}, 2000, 1e-8)

	alpha := math.Max(bestX[0], 1e-5)
	rho := math.Max(-0.999, math.Min(0.999, bestX[1]))
	nu := math.Max(bestX[2], 1e-5)

	params := SABRParams{Alpha: alpha, Beta: beta, Rho: rho, Nu: nu}

	sse := 0.0
	for _, pt := range valid {
		diff := SABRImpliedVol(F, pt.K, T, params) - pt.IV
		sse += diff * diff
	}
	rmse := math.Sqrt(sse / float64(len(valid)))

	converged := nmConverged || rmse < 0.03

	return SABRCalibrationResult{
		Params:    params,
		RMSE:      rmse,
		NumPoints: len(valid),
		Converged: converged,
	}, nil
}

// sabrTerm holds SABR parameters for a single expiry.
type sabrTerm struct {
	T      float64
	params SABRParams
}

// SABRVolatilitySurface holds calibrated SABR parameters across expiry terms.
// Immutable after construction — safe for concurrent reads.
type SABRVolatilitySurface struct {
	forward float64
	terms   []sabrTerm // sorted ascending by T
}

// NewSABRVolatilitySurface creates a surface for the given forward price.
func NewSABRVolatilitySurface(forward float64) *SABRVolatilitySurface {
	return &SABRVolatilitySurface{forward: forward}
}

// AddTerm registers calibrated params for a given expiry (T in years).
// Must be called before first use; not safe for concurrent mutation.
func (s *SABRVolatilitySurface) AddTerm(T float64, params SABRParams) {
	s.terms = append(s.terms, sabrTerm{T: T, params: params})
	for i := len(s.terms) - 1; i > 0 && s.terms[i].T < s.terms[i-1].T; i-- {
		s.terms[i], s.terms[i-1] = s.terms[i-1], s.terms[i]
	}
}

// GetVolatility returns SABR implied vol at the given strike using the primary
// (first) term's expiry and parameters.
func (s *SABRVolatilitySurface) GetVolatility(strike float64) float64 {
	if len(s.terms) == 0 {
		return 0
	}
	return SABRImpliedVol(s.forward, strike, s.terms[0].T, s.terms[0].params)
}

// GetVolatilityWithDTE returns SABR implied vol at strike for the given DTE,
// interpolating linearly in IV space between bracketing calibrated terms.
func (s *SABRVolatilitySurface) GetVolatilityWithDTE(strike float64, daysToExpiry int) float64 {
	if len(s.terms) == 0 {
		return 0
	}
	T := float64(daysToExpiry) / 365.0

	if len(s.terms) == 1 || T <= s.terms[0].T {
		return SABRImpliedVol(s.forward, strike, T, s.terms[0].params)
	}
	last := s.terms[len(s.terms)-1]
	if T >= last.T {
		return SABRImpliedVol(s.forward, strike, T, last.params)
	}

	for i := 0; i < len(s.terms)-1; i++ {
		lo, hi := s.terms[i], s.terms[i+1]
		if T >= lo.T && T <= hi.T {
			w := (T - lo.T) / (hi.T - lo.T)
			ivLo := SABRImpliedVol(s.forward, strike, T, lo.params)
			ivHi := SABRImpliedVol(s.forward, strike, T, hi.params)
			return ivLo + w*(ivHi-ivLo)
		}
	}

	return SABRImpliedVol(s.forward, strike, T, last.params)
}
