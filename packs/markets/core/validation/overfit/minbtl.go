package overfit

import (
	"math"
)

// MinBacktestLength is the minimum backtest length, in years, below which the
// best of `trials` independent strategies with no edge is expected to show an
// annualised in-sample Sharpe ratio of at least targetSharpe (Bailey,
// Borwein, Lopez de Prado and Zhu 2014, "Pseudo-mathematics and financial
// charlatanism: the effects of backtest overfitting on out-of-sample
// performance", Notices of the AMS 61(5), eq. for MinBTL):
//
//	MinBTL = ( ((1-g) Phi^-1(1 - 1/N) + g Phi^-1(1 - 1/(N e))) / E[max_N] )^2
//
// with g the Euler-Mascheroni constant and E[max_N] = targetSharpe. The
// numerator is the expected maximum of N standard normal draws, the same
// approximation ExpectedMaxSharpe uses; the annualised Sharpe ratio of a
// skill-less strategy over y years has a standard deviation of about
// 1/sqrt(y), so over MinBTL years the luckiest of N such strategies is
// expected to reach targetSharpe. A search of N strategies on a shorter
// history can be expected to find one that looks that good by luck alone.
//
// With one trial there is no selection and the result is 0. Five years
// support about 45 independent trials at a target of 1 (see the tests).
// Trials that are correlated are fewer independent ones, so counting every
// trial overstates the search, which errs on the safe side.
func MinBacktestLength(trials int, targetSharpe float64) (float64, error) {
	if !(targetSharpe > 0) || !finite(targetSharpe) {
		return 0, invalid("target Sharpe must be positive and finite, got %g", targetSharpe)
	}
	e, err := ExpectedMaxSharpe(1, trials)
	if err != nil {
		return 0, err
	}
	r := e / targetSharpe
	return r * r, nil
}

// maxTrialsSearch bounds MaxTrialsForBacktest: beyond about a trillion trials
// the normal approximation is meaningless and the answer is "unbounded for
// any practical purpose".
const maxTrialsSearch = 1 << 40

// MaxTrialsForBacktest is the largest number of independent trials N >= 1
// whose minimum backtest length at targetSharpe is at most years: the most a
// search can try on that much history before its best result is expected to
// reach targetSharpe by luck. It inverts MinBacktestLength, which increases
// with N. The answer is capped at 2^40.
func MaxTrialsForBacktest(years, targetSharpe float64) (int, error) {
	if !(years >= 0) || !finite(years) {
		return 0, invalid("years must be finite and not negative, got %g", years)
	}
	ok := func(n int) (bool, error) {
		l, err := MinBacktestLength(n, targetSharpe)
		return l <= years, err
	}
	if _, err := ok(1); err != nil {
		return 0, err
	}
	lo, hi := 1, 2 // ok(lo) holds; find hi with !ok(hi)
	for {
		good, err := ok(hi)
		if err != nil {
			return 0, err
		}
		if !good {
			break
		}
		lo = hi
		if hi >= maxTrialsSearch {
			return maxTrialsSearch, nil
		}
		hi = int(math.Min(float64(hi)*2, maxTrialsSearch))
	}
	for hi-lo > 1 {
		mid := lo + (hi-lo)/2
		good, err := ok(mid)
		if err != nil {
			return 0, err
		}
		if good {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo, nil
}
