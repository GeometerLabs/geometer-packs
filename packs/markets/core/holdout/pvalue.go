package holdout

import (
	"math"

	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// SharpeTest is the one-sided test of "the true Sharpe ratio is above zero"
// on a sample of daily returns, with the statistics behind it.
type SharpeTest struct {
	// P is the p-value: the probability, if the true Sharpe ratio were zero,
	// of a sample Sharpe ratio at least as large as the one observed.
	P float64 `json:"p_value"`
	// Sharpe is the per-period (daily, not annualised) sample Sharpe ratio;
	// Skew and Kurtosis (raw, normal = 3) are the sample's.
	Sharpe       float64 `json:"sharpe_per_period"`
	Skew         float64 `json:"skew"`
	Kurtosis     float64 `json:"kurtosis"`
	Observations int     `json:"observations"`
}

// TestSharpe computes the p-value of "the Sharpe ratio is above zero" from
// the Probabilistic Sharpe Ratio (Bailey and Lopez de Prado 2012):
//
//	p = 1 - PSR(0) = Phi( -SR * sqrt(T-1) / sqrt(1 - skew*SR + (kurt-1)/4 * SR^2) )
//
// with SR the per-period Sharpe ratio over T returns and the sample's skew and
// raw kurtosis (Mertens 2002 for the variance). It is deterministic and needs
// no seed. It needs at least four returns with some variance, and a variance
// term that is positive; otherwise it is an error and there is no p-value.
func TestSharpe(returns []float64) (SharpeTest, error) {
	s, err := overfit.Summarize(returns)
	if err != nil {
		return SharpeTest{}, invalid("%v", err)
	}
	p, err := PValueAt(s.Sharpe, s.N, s.Skew, s.Kurtosis)
	if err != nil {
		return SharpeTest{}, err
	}
	return SharpeTest{P: p, Sharpe: s.Sharpe, Skew: s.Skew, Kurtosis: s.Kurtosis, Observations: s.N}, nil
}

// PValueAt is TestSharpe's p-value for given statistics: a per-period Sharpe
// ratio sr over t returns with the given skew and raw kurtosis. It is computed
// as Phi(-z) through erfc, so a tiny p-value keeps its precision instead of
// rounding to 1 - 1.
func PValueAt(sr float64, t int, skew, kurt float64) (float64, error) {
	if t < 4 {
		return 0, invalid("a p-value needs at least 4 returns, have %d", t)
	}
	if !isFinite(sr) || !isFinite(skew) || !isFinite(kurt) {
		return 0, invalid("the Sharpe ratio, skew and kurtosis must be finite")
	}
	if !(kurt >= 1+skew*skew-1e-9) {
		return 0, invalid("raw kurtosis %g is below 1 + skew^2", kurt)
	}
	den := 1 - skew*sr + (kurt-1)/4*sr*sr
	if !(den > 0) {
		return 0, invalid("the Sharpe ratio's variance term %g is not positive", den)
	}
	z := sr * math.Sqrt(float64(t-1)) / math.Sqrt(den)
	return 0.5 * math.Erfc(z/math.Sqrt2), nil
}

func isFinite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }
