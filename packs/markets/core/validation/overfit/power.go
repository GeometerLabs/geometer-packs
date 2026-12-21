package overfit

import (
	"math"
)

// Power, size and the probability that a strategy is real.
//
// Every gate that compares an estimated Sharpe ratio with a number is a
// one-sided test: it passes when the observed per-period Sharpe ratio SR^ is
// at least some critical value c. Under the asymptotic normal law of the
// Sharpe estimator (Lo 2002; Mertens 2002, the law the PSR and the DSR use),
// SR^ ~ N(SR, V(SR)/(t-1)) with V(SR) = 1 - skew*SR + (kurt-1)/4 * SR^2, so
// the chance of passing is a function of the true Sharpe ratio:
//
//	P(pass | SR) = 1 - Phi( (c - SR) * sqrt(t-1) / sqrt(V(SR)) )
//
// At SR = 0 that is the test's size (its false-positive rate); at an
// alternative SR it is its power. A gate run on a short sample has little
// power: a 14-day sample detects a true annual Sharpe ratio of 1 (daily
// returns, 365 a year) about 7% of the time at the 5% level, and 80% power
// takes about 2,258 days (see the tests, which reproduce both numbers).
//
// Power alone does not say how likely a strategy that passed is to be real.
// That needs the share of real strategies among those tested, the base rate
// (Bayes' rule; Ioannidis 2005; Lopez de Prado, Lipton and Zoonekynd 2025,
// "How to use the Sharpe ratio"):
//
//	P(real | pass) = base * power / (base * power + (1 - base) * alpha)
//
// These functions are general: the gauntlet uses them for G2 to G4 and the
// monitoring stage gates can use them for shadow, paper and live samples.
// They assume serially independent returns; for dependent returns pass an
// effective sample size as t.

// zQuantile is Phi^-1(p).
func zQuantile(p float64) float64 { return -math.Sqrt2 * math.Erfcinv(2*p) }

// SharpeCritical is the smallest per-period Sharpe ratio that a one-sided
// test at level alpha takes as evidence that the true ratio exceeds
// benchmark, after t observations:
//
//	c = benchmark + Phi^-1(1-alpha) * sqrt(V(benchmark) / (t-1))
//
// It is the PSR test (Bailey and Lopez de Prado 2012) solved for the
// observed ratio: PSR(c; benchmark) = 1 - alpha.
func SharpeCritical(benchmark float64, t int, skew, kurt, alpha float64) (float64, error) {
	if t < minObservations {
		return 0, invalid("t must be >= %d, got %d", minObservations, t)
	}
	if !(alpha > 0 && alpha < 1) {
		return 0, invalid("alpha must be in (0,1), got %g", alpha)
	}
	v, err := varianceTerm(benchmark, skew, kurt)
	if err != nil {
		return 0, err
	}
	return benchmark + zQuantile(1-alpha)*math.Sqrt(v/float64(t-1)), nil
}

// SharpeExceedProbability is the probability that the Sharpe ratio estimated
// from t observations is at least critical when the true per-period ratio is
// trueSR:
//
//	1 - Phi( (critical - trueSR) * sqrt(t-1) / sqrt(V(trueSR)) )
//
// With trueSR = 0 it is the size of a test that passes above critical; with
// trueSR an alternative, its power.
func SharpeExceedProbability(trueSR, critical float64, t int, skew, kurt float64) (float64, error) {
	if t < minObservations {
		return 0, invalid("t must be >= %d, got %d", minObservations, t)
	}
	if !finite(critical) {
		return 0, invalid("critical value must be finite")
	}
	v, err := varianceTerm(trueSR, skew, kurt)
	if err != nil {
		return 0, err
	}
	return 1 - normCDF((critical-trueSR)*math.Sqrt(float64(t-1))/math.Sqrt(v)), nil
}

// SharpeTestPower is the power of the one-sided test of SR <= benchmark at
// level alpha after t observations, when the true per-period Sharpe ratio is
// trueSR: SharpeExceedProbability(trueSR, SharpeCritical(benchmark, ...)).
func SharpeTestPower(trueSR, benchmark float64, t int, skew, kurt, alpha float64) (float64, error) {
	c, err := SharpeCritical(benchmark, t, skew, kurt, alpha)
	if err != nil {
		return 0, err
	}
	return SharpeExceedProbability(trueSR, c, t, skew, kurt)
}

// SharpeTestLength is the number of observations (fractional; round up) at
// which the one-sided test of SR <= benchmark at level alpha reaches the given
// power against a true per-period ratio trueSR > benchmark:
//
//	t = 1 + ( (Phi^-1(1-alpha) sqrt(V(benchmark)) + Phi^-1(power) sqrt(V(trueSR))) / (trueSR - benchmark) )^2
//
// It is the inverse of SharpeTestPower in t, and generalises
// MinTrackRecordLength, which is the case power = 0.5 seen from the observed
// ratio.
func SharpeTestLength(trueSR, benchmark, skew, kurt, alpha, power float64) (float64, error) {
	if !(alpha > 0 && alpha < 1) || !(power > 0 && power < 1) {
		return 0, invalid("alpha and power must be in (0,1), got %g and %g", alpha, power)
	}
	if !(trueSR > benchmark) {
		return 0, invalid("true Sharpe %g does not exceed the benchmark %g: no sample is long enough", trueSR, benchmark)
	}
	v0, err := varianceTerm(benchmark, skew, kurt)
	if err != nil {
		return 0, err
	}
	v1, err := varianceTerm(trueSR, skew, kurt)
	if err != nil {
		return 0, err
	}
	d := (zQuantile(1-alpha)*math.Sqrt(v0) + zQuantile(power)*math.Sqrt(v1)) / (trueSR - benchmark)
	return 1 + d*d, nil
}

// ProbabilityReal is the probability that a strategy which passed a test is
// real, by Bayes' rule, given the base rate (the prior share of real
// strategies among those tested), the test's power against real ones and its
// false-positive rate alpha:
//
//	base * power / (base * power + (1 - base) * alpha)
//
// A test with no power says nothing (the result is 0 when power is 0), and a
// low base rate makes even a powerful test's passes mostly false: with base
// 0.1, power 0.5 and alpha 0.05 only 53% of passes are real. All three
// arguments are probabilities; base must be in (0,1), power and alpha in
// [0,1] and not both 0.
func ProbabilityReal(baseRate, power, alpha float64) (float64, error) {
	if !(baseRate > 0 && baseRate < 1) {
		return 0, invalid("base rate must be in (0,1), got %g", baseRate)
	}
	if !(power >= 0 && power <= 1) || !(alpha >= 0 && alpha <= 1) {
		return 0, invalid("power and alpha must be in [0,1], got %g and %g", power, alpha)
	}
	num := baseRate * power
	den := num + (1-baseRate)*alpha
	if !(den > 0) {
		return 0, invalid("power and alpha are both zero: the test never passes")
	}
	return num / den, nil
}
