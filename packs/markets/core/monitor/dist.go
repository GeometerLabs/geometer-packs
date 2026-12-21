package monitor

import "math"

// The distribution functions the stage-gate statistics need: Student's t (for
// the equivalence tests), the standard normal (for the e-processes) and the
// binomial upper tail (for the tracking band's miss count). They are written
// out here because core takes no third-party code; each is checked against
// published values in dist_test.go.

// normCDF is the standard normal distribution function.
func normCDF(x float64) float64 { return 0.5 * math.Erfc(-x/math.Sqrt2) }

// logNormCDF is log(normCDF(x)), accurate in the far lower tail where
// normCDF underflows: below -30 it uses the asymptotic series of Mills' ratio,
// log Phi(x) = -x^2/2 - log(-x) - log(2 pi)/2 + log(1 - 1/x^2 + 3/x^4 - 15/x^6),
// whose relative error there is below 1e-9 (Abramowitz and Stegun 26.2.12).
func logNormCDF(x float64) float64 {
	if x > -30 {
		return math.Log(normCDF(x))
	}
	x2 := x * x
	series := 1 - 1/x2 + 3/(x2*x2) - 15/(x2*x2*x2)
	return -x2/2 - math.Log(-x) - 0.5*math.Log(2*math.Pi) + math.Log(series)
}

// regIncBeta is the regularised incomplete beta function I_x(a, b) for a, b
// > 0 and x in [0, 1], by the continued fraction of Numerical Recipes (Press
// et al., 3rd ed., section 6.4) evaluated with the modified Lentz method,
// using the symmetry I_x(a, b) = 1 - I_{1-x}(b, a) where the fraction
// converges slowly.
func regIncBeta(a, b, x float64) float64 {
	switch {
	case x <= 0:
		return 0
	case x >= 1:
		return 1
	}
	lbeta := lgamma(a+b) - lgamma(a) - lgamma(b)
	front := math.Exp(lbeta + a*math.Log(x) + b*math.Log1p(-x))
	if x < (a+1)/(a+b+2) {
		return front * betaCF(a, b, x) / a
	}
	return 1 - front*betaCF(b, a, 1-x)/b
}

func lgamma(x float64) float64 {
	v, _ := math.Lgamma(x)
	return v
}

// betaCF evaluates the continued fraction of the incomplete beta function.
func betaCF(a, b, x float64) float64 {
	const (
		maxIter = 10000
		eps     = 1e-15
		tiny    = 1e-300
	)
	qab, qap, qam := a+b, a+1, a-1
	c, d := 1.0, 1-qab*x/qap
	if math.Abs(d) < tiny {
		d = tiny
	}
	d = 1 / d
	h := d
	for m := 1; m <= maxIter; m++ {
		fm := float64(m)
		m2 := 2 * fm
		aa := fm * (b - fm) * x / ((qam + m2) * (a + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		h *= d * c
		aa = -(a + fm) * (qab + fm) * x / ((a + m2) * (qap + m2))
		d = 1 + aa*d
		if math.Abs(d) < tiny {
			d = tiny
		}
		c = 1 + aa/c
		if math.Abs(c) < tiny {
			c = tiny
		}
		d = 1 / d
		del := d * c
		h *= del
		if math.Abs(del-1) < eps {
			break
		}
	}
	return h
}

// studentTCDF is P(T <= t) for Student's t distribution with df > 0 degrees
// of freedom: with x = df / (df + t^2), P(|T| > |t|) = I_x(df/2, 1/2).
func studentTCDF(t, df float64) float64 {
	if math.IsInf(t, 1) {
		return 1
	}
	if math.IsInf(t, -1) {
		return 0
	}
	tail := 0.5 * regIncBeta(df/2, 0.5, df/(df+t*t))
	if t > 0 {
		return 1 - tail
	}
	return tail
}

// studentTQuantile is the p quantile of Student's t with df > 0 degrees of
// freedom, for p in (0, 1): the t with studentTCDF(t, df) = p, found by
// bisection to a relative precision of about 1e-13. The distribution is
// symmetric, so the lower half is the negated upper half.
func studentTQuantile(p, df float64) float64 {
	switch {
	case p == 0.5:
		return 0
	case p < 0.5:
		return -studentTQuantile(1-p, df)
	}
	lo, hi := 0.0, 1.0
	for studentTCDF(hi, df) < p {
		lo, hi = hi, 2*hi
		if hi > 1e300 {
			return math.Inf(1)
		}
	}
	for i := 0; i < 200 && hi-lo > 1e-13*math.Max(1, hi); i++ {
		mid := lo + (hi-lo)/2
		if studentTCDF(mid, df) < p {
			lo = mid
		} else {
			hi = mid
		}
	}
	return lo + (hi-lo)/2
}

// binomialUpperTail is P(X >= k) for X ~ Binomial(n, p), summed exactly in
// log space from the probability mass function.
func binomialUpperTail(k, n int, p float64) float64 {
	switch {
	case k <= 0:
		return 1
	case k > n:
		return 0
	case p <= 0:
		return 0
	case p >= 1:
		return 1
	}
	lp, lq := math.Log(p), math.Log1p(-p)
	lnf := lgamma(float64(n) + 1)
	sum := 0.0
	for i := k; i <= n; i++ {
		fi := float64(i)
		sum += math.Exp(lnf - lgamma(fi+1) - lgamma(float64(n)-fi+1) + fi*lp + (float64(n)-fi)*lq)
	}
	return math.Min(sum, 1)
}

// binomialMissBound is the largest count of misses in n days that is not
// significant at level sig when each day misses with probability p: the
// smallest b with P(X > b) <= sig, X ~ Binomial(n, p). More misses than b
// reject "the band covers as it should" at level sig.
func binomialMissBound(n int, p, sig float64) int {
	for b := 0; b <= n; b++ {
		if binomialUpperTail(b+1, n, p) <= sig {
			return b
		}
	}
	return n
}
