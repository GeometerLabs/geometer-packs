package overfit

import (
	"math"
)

// eulerGamma is the Euler-Mascheroni constant.
const eulerGamma = 0.5772156649015329

// minObservations is the shortest sample the Sharpe-ratio tests accept.
const minObservations = 3

// checkMoments validates the skewness/kurtosis pair that drives the Sharpe
// estimator's variance.
func checkMoments(skew, kurt float64) error {
	if !finite(skew) || !finite(kurt) {
		return invalid("skew and kurtosis must be finite")
	}
	// Raw kurtosis of any distribution is at least 1 + skew^2 (Pearson 1916).
	if !(kurt >= 1+skew*skew-1e-9) {
		return invalid("kurtosis is raw kurtosis (normal = 3) and must be >= 1 + skew^2 = %g, got %g", 1+skew*skew, kurt)
	}
	return nil
}

// varianceTerm is the numerator of the asymptotic variance of the Sharpe
// estimator, 1 - skew*sr + (kurt-1)/4 * sr^2 (Mertens 2002).
func varianceTerm(sr, skew, kurt float64) (float64, error) {
	if !finite(sr) {
		return 0, invalid("Sharpe ratio must be finite")
	}
	if err := checkMoments(skew, kurt); err != nil {
		return 0, err
	}
	den := 1 - skew*sr + (kurt-1)/4*sr*sr
	if !(den > 0) {
		return 0, invalid("Sharpe variance term %g is not positive for these skew/kurtosis/SR", den)
	}
	return den, nil
}

// SharpeVariance is the asymptotic variance of the per-period Sharpe estimator
// from t observations (Mertens 2002; used for the PSR in Bailey and Lopez de Prado 2012):
//
//	Var(SR) = (1 - skew*SR + (kurt-1)/4 * SR^2) / (t-1)
//
// with raw kurtosis. For normal returns (skew 0, kurtosis 3) it reduces to the
// familiar (1 + SR^2/2)/(t-1) of Lo (2002). The formula assumes serially
// independent returns; for dependent returns pass an effective sample size
// as t.
func SharpeVariance(sr float64, t int, skew, kurt float64) (float64, error) {
	if t < minObservations {
		return 0, invalid("t must be >= %d, got %d", minObservations, t)
	}
	den, err := varianceTerm(sr, skew, kurt)
	if err != nil {
		return 0, err
	}
	return den / float64(t-1), nil
}

// SharpeStdErr is the square root of SharpeVariance.
func SharpeStdErr(sr float64, t int, skew, kurt float64) (float64, error) {
	v, err := SharpeVariance(sr, t, skew, kurt)
	if err != nil {
		return 0, err
	}
	return math.Sqrt(v), nil
}

// ProbabilisticSharpe is the Probabilistic Sharpe Ratio (Bailey and Lopez de
// Prado 2012): the probability that the true per-period Sharpe ratio exceeds
// benchmark, given an observed ratio sr over t observations with the given
// skewness and raw kurtosis:
//
//	PSR = Phi( (sr - benchmark) * sqrt(t-1) / sqrt(1 - skew*sr + (kurt-1)/4 * sr^2) )
//
// sr and benchmark must be in the same (per-period) unit.
func ProbabilisticSharpe(sr, benchmark float64, t int, skew, kurt float64) (float64, error) {
	if t < minObservations {
		return 0, invalid("t must be >= %d, got %d", minObservations, t)
	}
	if !finite(benchmark) {
		return 0, invalid("benchmark must be finite")
	}
	den, err := varianceTerm(sr, skew, kurt)
	if err != nil {
		return 0, err
	}
	return normCDF((sr - benchmark) * math.Sqrt(float64(t-1)) / math.Sqrt(den)), nil
}

// ExpectedMaxSharpe is the Sharpe ratio expected from the best of trials
// skill-less strategies whose Sharpe ratios have the given variance (Bailey and
// Lopez de Prado 2014, Eq. (1) and Appendix A.1, whose reference snippet
// getExpMaxSR this matches), the deflation benchmark SR0:
//
//	SR0 = sqrt(V) * ( (1-g) * Phi^-1(1 - 1/N) + g * Phi^-1(1 - 1/(N e)) )
//
// with g the Euler-Mascheroni constant. It is an approximation to the expected
// maximum of N normal draws, accurate to a few percent for N >= 10. With one
// trial there is no selection and the result is 0. trialVariance is in squared
// per-period Sharpe units and must be positive when trials > 1.
func ExpectedMaxSharpe(trialVariance float64, trials int) (float64, error) {
	if trials < 1 {
		return 0, invalid("trials must be >= 1 (log every search variant), got %d", trials)
	}
	if trials == 1 {
		return 0, nil
	}
	if !(trialVariance > 0) || !finite(trialVariance) {
		return 0, invalid("trial Sharpe variance must be positive and finite when trials > 1, got %g", trialVariance)
	}
	n := float64(trials)
	return math.Sqrt(trialVariance) * ((1-eulerGamma)*normUpper(1/n) + eulerGamma*normUpper(1/(n*math.E))), nil
}

// DSRInput are the inputs of the Deflated Sharpe Ratio (Bailey and Lopez de
// Prado 2014). All Sharpe ratios are PER OBSERVATION PERIOD (not annualised),
// in the same unit as T. An annualised trial variance divides by the
// periods-per-year to become per-period (see PerPeriod).
//
// Assumptions: returns are stationary and serially independent enough that the
// Sharpe estimator's variance formula (which uses Skew and Kurtosis) holds; the
// N trials are exchangeable draws whose Sharpe ratios have variance
// TrialSRVariance, so the expected maximum of N such draws is the deflation
// benchmark. Correlated trials mean N overstates the effective number of
// independent trials; pass an effective N if one is known, and say so.
type DSRInput struct {
	SR              float64 // observed Sharpe of the selected strategy, per period
	T               int     // number of return observations behind SR
	Skew            float64 // skewness of the selected strategy's returns
	Kurtosis        float64 // RAW kurtosis (normal = 3), not excess
	Trials          int     // number of independent trials searched (N)
	TrialSRVariance float64 // variance of the trial Sharpe ratios (per-period units)
}

// DSRResult is the Deflated Sharpe Ratio.
type DSRResult struct {
	ExpectedMaxSR float64 // SR0: Sharpe expected from the best of N skill-less trials
	PSRvsZero     float64 // probabilistic Sharpe vs 0 (no deflation)
	DSR           float64 // probability the true Sharpe exceeds SR0
	Label         string
}

// DeflatedSharpe computes the Deflated Sharpe Ratio: the PSR evaluated against
// the benchmark SR0 = ExpectedMaxSharpe(TrialSRVariance, Trials) instead of 0.
// With one trial it equals PSRvsZero.
func DeflatedSharpe(in DSRInput) (DSRResult, error) {
	if in.T < minObservations {
		return DSRResult{}, invalid("T must be >= %d, got %d", minObservations, in.T)
	}
	if err := checkMoments(in.Skew, in.Kurtosis); err != nil {
		return DSRResult{}, err
	}
	sr0, err := ExpectedMaxSharpe(in.TrialSRVariance, in.Trials)
	if err != nil {
		return DSRResult{}, err
	}
	p0, err := ProbabilisticSharpe(in.SR, 0, in.T, in.Skew, in.Kurtosis)
	if err != nil {
		return DSRResult{}, err
	}
	d, err := ProbabilisticSharpe(in.SR, sr0, in.T, in.Skew, in.Kurtosis)
	if err != nil {
		return DSRResult{}, err
	}
	return DSRResult{ExpectedMaxSR: sr0, PSRvsZero: p0, DSR: d, Label: Label}, nil
}

// DeflatedSharpeOf is the common call: selected holds the per-period excess
// returns of the chosen strategy and trialSharpes the per-period Sharpe ratios
// of every trial searched, including the chosen one. The number of trials is
// len(trialSharpes) and their variance is VarianceOf(trialSharpes). When the
// trials are not independent, build a DSRInput with an effective trial count
// instead.
func DeflatedSharpeOf(selected, trialSharpes []float64) (DSRResult, error) {
	s, err := Summarize(selected)
	if err != nil {
		return DSRResult{}, err
	}
	if len(trialSharpes) < 1 {
		return DSRResult{}, invalid("need at least one trial Sharpe ratio")
	}
	if err := checkFinite(trialSharpes); err != nil {
		return DSRResult{}, err
	}
	return DeflatedSharpe(DSRInput{
		SR: s.Sharpe, T: s.N, Skew: s.Skew, Kurtosis: s.Kurtosis,
		Trials: len(trialSharpes), TrialSRVariance: VarianceOf(trialSharpes),
	})
}

// MinTrackRecordLength is the minimum number of observations needed for the
// observed per-period Sharpe ratio sr to exceed benchmark with the given
// confidence (Bailey and Lopez de Prado 2012):
//
//	MinTRL = 1 + (1 - skew*sr + (kurt-1)/4 * sr^2) * ( Phi^-1(confidence) / (sr - benchmark) )^2
//
// The result is a (fractional) count of observation periods; round up. It
// requires sr > benchmark, since otherwise no track record is long enough. At
// t = MinTRL the PSR against benchmark equals confidence exactly.
func MinTrackRecordLength(sr, benchmark, skew, kurt, confidence float64) (float64, error) {
	if !(confidence > 0 && confidence < 1) {
		return 0, invalid("confidence must be in (0,1), got %g", confidence)
	}
	if !finite(benchmark) {
		return 0, invalid("benchmark must be finite")
	}
	den, err := varianceTerm(sr, skew, kurt)
	if err != nil {
		return 0, err
	}
	if !(sr > benchmark) {
		return 0, invalid("sr %g does not exceed benchmark %g: no finite track record suffices", sr, benchmark)
	}
	z := -math.Sqrt2 * math.Erfcinv(2*confidence) // Phi^-1(confidence)
	d := z / (sr - benchmark)
	return 1 + den*d*d, nil
}
