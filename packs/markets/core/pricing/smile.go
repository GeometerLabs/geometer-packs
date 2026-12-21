// From dedun/core/pricing/smile.go, 6 Dec 2026; changes: none.

package pricing

import "math"

// VolPoint is a single calibration point for volatility smile fitting.
type VolPoint struct {
	Moneyness float64 // log(K/S) — log-moneyness
	IV        float64 // implied volatility (e.g. 0.20 for 20%)
}

// FitQuadraticSmile fits IV = a + b*m + c*m^2 to the given points using
// ordinary least squares. It returns a closure that evaluates the fitted smile
// at any moneyness value (clamped to [0.05, 2.0]). Returns nil if fewer than
// 3 valid points are provided.
func FitQuadraticSmile(points []VolPoint) func(moneyness float64) float64 {
	// Filter out degenerate points
	valid := points[:0:0]
	for _, p := range points {
		if p.IV > 0.01 && p.IV < 2.0 {
			valid = append(valid, p)
		}
	}
	if len(valid) < 3 {
		return nil
	}

	a, b, c := fitQuadraticCoeffs(valid)
	return func(moneyness float64) float64 {
		iv := a + b*moneyness + c*moneyness*moneyness
		if iv < 0.05 {
			return 0.05
		}
		if iv > 2.0 {
			return 2.0
		}
		return iv
	}
}

// fitQuadraticCoeffs returns coefficients a, b, c for IV = a + b*m + c*m^2
// using Cramer's rule on the 3×3 normal equations.
func fitQuadraticCoeffs(points []VolPoint) (a, b, c float64) {
	n := float64(len(points))
	if n < 3 {
		return 0, 0, 0
	}

	var sumX, sumX2, sumX3, sumX4 float64
	var sumY, sumXY, sumX2Y float64

	for _, pt := range points {
		x := pt.Moneyness
		y := pt.IV
		x2 := x * x
		x3 := x2 * x
		x4 := x2 * x2

		sumX += x
		sumX2 += x2
		sumX3 += x3
		sumX4 += x4
		sumY += y
		sumXY += x * y
		sumX2Y += x2 * y
	}

	// Solve the 3×3 normal equations using Cramer's rule:
	// [n     sumX   sumX2 ] [a]   [sumY  ]
	// [sumX  sumX2  sumX3 ] [b] = [sumXY ]
	// [sumX2 sumX3  sumX4 ] [c]   [sumX2Y]

	det := n*(sumX2*sumX4-sumX3*sumX3) -
		sumX*(sumX*sumX4-sumX3*sumX2) +
		sumX2*(sumX*sumX3-sumX2*sumX2)

	if math.Abs(det) < 1e-10 {
		// Degenerate: return constant at average IV
		return sumY / n, 0, 0
	}

	a = (sumY*(sumX2*sumX4-sumX3*sumX3) -
		sumX*(sumXY*sumX4-sumX3*sumX2Y) +
		sumX2*(sumXY*sumX3-sumX2*sumX2Y)) / det

	b = (n*(sumXY*sumX4-sumX3*sumX2Y) -
		sumY*(sumX*sumX4-sumX3*sumX2) +
		sumX2*(sumX*sumX2Y-sumXY*sumX2)) / det

	c = (n*(sumX2*sumX2Y-sumXY*sumX3) -
		sumX*(sumX*sumX2Y-sumXY*sumX2) +
		sumY*(sumX*sumX3-sumX2*sumX2)) / det

	return a, b, c
}
