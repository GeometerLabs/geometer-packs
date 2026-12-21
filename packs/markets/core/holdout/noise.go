package holdout

import (
	"math"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

// Laplace returns one draw from the Laplace distribution with location 0 and
// the given scale b (density exp(-|x|/b) / 2b, mean absolute value b), made
// from the seed by the inverse distribution function of one uniform draw:
//
//	U uniform on [-1/2, 1/2),  X = -b * sign(U) * ln(1 - 2|U|)
//
// The same seed always gives the same value, so a question asked twice gets
// the same noisy answer and cannot be averaged out by asking again. A scale
// that is not positive gives 0 (no noise).
func Laplace(seed uint64, scale float64) float64 {
	if !(scale > 0) || math.IsInf(scale, 0) {
		return 0
	}
	u := resample.NewSource(seed).Float64() - 0.5
	a := 1 - 2*math.Abs(u)
	if a <= 0 { // u = -1/2 exactly, one draw in 2^53
		a = math.SmallestNonzeroFloat64
	}
	d := -scale * math.Log(a)
	if u < 0 {
		return -d
	}
	return d
}
