package resample

import (
	"math"
)

// EffectiveSampleSize estimates the number of independent observations in a
// time series, n / (1 + 2*sum_k w_k rho_k), the ratio of the variance of the
// mean to the iid value. It is the natural estimate of how many independent
// bets a serially dependent P&L series contains.
//
// maxLag > 0 uses exactly that many lags with Bartlett weights
// (1-k/(maxLag+1)). maxLag <= 0 chooses the truncation automatically (Politis
// and White 2004): the smallest m after which K consecutive autocorrelations
// are insignificant (|rho| < 2 sqrt(log10 n / n)), summed to lag 2m with the
// flat-top trapezoid kernel (1 up to m, then linearly down to 0), which is
// nearly unbiased for slowly decaying dependence where a fixed n^(1/3) lag with
// Bartlett taper truncates the sum early and overstates the ESS by 25% to 200%
// on AR(1) with rho 0.5 to 0.9. The result is capped to [1, n]: negative
// autocorrelation is not allowed to claim more information than n independent
// draws. A series with fewer than 3 points or zero variance returns n.
func EffectiveSampleSize(x []float64, maxLag int) float64 {
	n := len(x)
	if n < 3 {
		return float64(n)
	}
	var mean float64
	for _, v := range x {
		mean += v
	}
	mean /= float64(n)
	var c0 float64
	for _, v := range x {
		c0 += (v - mean) * (v - mean)
	}
	if c0 == 0 {
		return float64(n)
	}
	rho := func(k int) float64 {
		var ck float64
		for i := k; i < n; i++ {
			ck += (x[i] - mean) * (x[i-k] - mean)
		}
		return ck / c0
	}
	sum := 0.0
	if maxLag > 0 {
		if maxLag > n-2 {
			maxLag = n - 2
		}
		for k := 1; k <= maxLag; k++ {
			sum += (1 - float64(k)/float64(maxLag+1)) * rho(k)
		}
	} else {
		kn := int(math.Max(5, math.Sqrt(math.Log10(float64(n)))))
		limit := n - 2
		maxLagSearch := int(math.Ceil(math.Sqrt(float64(n)))) + kn
		if maxLagSearch > limit {
			maxLagSearch = limit
		}
		cut := 2 * math.Sqrt(math.Log10(float64(n))/float64(n))
		acf := make([]float64, maxLagSearch+1)
		for k := 1; k <= maxLagSearch; k++ {
			acf[k] = rho(k)
		}
		m := maxLagSearch - kn
		if m < 0 {
			m = 0
		}
		for cand := 0; cand+kn <= maxLagSearch; cand++ {
			quiet := true
			for j := 1; j <= kn; j++ {
				if math.Abs(acf[cand+j]) >= cut {
					quiet = false
					break
				}
			}
			if quiet {
				m = cand
				break
			}
		}
		bandwidth := 2 * m
		if bandwidth > limit {
			bandwidth = limit
		}
		for k := 1; k <= bandwidth; k++ {
			w := 1.0
			if t := float64(k) / float64(bandwidth); t > 0.5 {
				w = 2 * (1 - t)
			}
			if k <= maxLagSearch {
				sum += w * acf[k]
			} else {
				sum += w * rho(k)
			}
		}
	}
	d := 1 + 2*sum
	if d <= 1 {
		return float64(n)
	}
	return math.Max(1, float64(n)/d)
}

// ClusterESS returns the design-effect effective sample size for clustered
// observations (many fills per day or event): n / (1 + (mbar-1)*icc), with icc
// the one-way ANOVA intraclass correlation clamped to [0,1] and mbar the
// size-weighted mean cluster size. Identical values within each cluster give
// ESS equal to the number of clusters.
func ClusterESS(values []float64, ids []string) (ess, icc float64, err error) {
	if len(values) != len(ids) || len(values) < 3 {
		return 0, 0, invalid("need matching values and ids with n >= 3")
	}
	cl := Clusters(ids)
	k := len(cl)
	n := float64(len(values))
	if k < 2 {
		return 1, 1, nil
	}
	var grand float64
	for _, v := range values {
		grand += v
	}
	grand /= n
	var ssb, ssw, sumM2 float64
	for _, idx := range cl {
		m := float64(len(idx))
		var cm float64
		for _, i := range idx {
			cm += values[i]
		}
		cm /= m
		ssb += m * (cm - grand) * (cm - grand)
		for _, i := range idx {
			ssw += (values[i] - cm) * (values[i] - cm)
		}
		sumM2 += m * m
	}
	if n-float64(k) <= 0 {
		return n, 0, nil // one observation per cluster: clusters are the observations
	}
	msb := ssb / float64(k-1)
	msw := ssw / (n - float64(k))
	m0 := (n - sumM2/n) / float64(k-1)
	if msb+(m0-1)*msw == 0 {
		return n, 0, nil
	}
	icc = (msb - msw) / (msb + (m0-1)*msw)
	icc = math.Min(1, math.Max(0, icc))
	mbar := sumM2 / n
	return math.Min(n, math.Max(1, n/(1+(mbar-1)*icc))), icc, nil
}
