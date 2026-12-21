package resample

import (
	"math"
)

// BlockLength is the Politis-White automatic block length of a series: the
// mean block length of the stationary bootstrap and the fixed block length of
// the circular block bootstrap that minimise the asymptotic mean squared error
// of the bootstrap variance of the sample mean.
type BlockLength struct {
	// Stationary is b*_SB, the mean block length for StationaryBlock.
	Stationary float64
	// Circular is b*_CB, the block length for CircularBlock (round it).
	Circular float64
	// MHat is the chosen lag after which the autocorrelations are
	// insignificant (0 when no such lag was found within the search), and
	// Bandwidth is M, the lag window of the flat-top kernel (2*MHat, capped).
	MHat, Bandwidth int
	// Max is the cap both lengths were held to, ceil(min(3*sqrt(n), n/3)).
	Max float64
	// Capped is true when either length was cut to Max.
	Capped bool
}

// pwCriticalScale is the c of the Politis-White rule: an autocorrelation is
// significant when |rho(k)| >= c * sqrt(log10(n)/n). Politis and White (2004)
// suggest c = 2, as do Patton's reference program and the arch package.
const pwCriticalScale = 2.0

// OptimalBlockLength estimates the block lengths of the stationary and of the
// circular block bootstrap for a series (Politis and White 2004, with the
// correction of Patton, Politis and White 2009):
//
//	b*_SB = (2 G^2 / D_SB)^(1/3) n^(1/3),  D_SB = 2 g(0)^2
//	b*_CB = (2 G^2 / D_CB)^(1/3) n^(1/3),  D_CB = (4/3) g(0)^2
//	G     = sum_{k=-M..M} lambda(k/M) |k| R(k)
//	g(0)  = sum_{k=-M..M} lambda(k/M) R(k)
//
// with R(k) the sample autocovariance n^-1 sum_{t>k} (x_t - mean)(x_{t-k} -
// mean), and lambda the flat-top (trapezoid) kernel: 1 for |t| <= 1/2,
// 2(1-|t|) for 1/2 < |t| <= 1. The bandwidth follows the paper's empirical
// rule: MHat is the smallest lag j >= 1 such that the K_N autocorrelations
// rho(j), ..., rho(j+K_N-1) are all inside +-2 sqrt(log10(n)/n), with
// K_N = max(5, ceil(sqrt(log10 n))); M = min(2*MHat, m_max) with
// m_max = ceil(sqrt(n)) + K_N, and M = m_max when no such lag exists within
// m_max. Both lengths are capped at ceil(min(3 sqrt(n), n/3)), as in Patton's
// reference program.
//
// The correction of 2009 is to D_SB: the original paper's expression had an
// extra term; the corrected one is 2 g(0)^2, used here. The result matches the
// arch package's optimal_block_length (see the package tests), which uses the
// same tuning constants.
//
// The estimate can be below 1 for a series with little or negative
// dependence; the caller clamps it to what its bootstrap accepts. The
// function is pure and deterministic. It needs at least 8 finite
// observations with non-zero variance; anything else is ErrInvalidInput.
func OptimalBlockLength(x []float64) (BlockLength, error) {
	n := len(x)
	if n < 8 {
		return BlockLength{}, invalid("need at least 8 observations for a block length, have %d", n)
	}
	var mean float64
	for i, v := range x {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return BlockLength{}, invalid("non-finite observation at index %d", i)
		}
		mean += v
	}
	mean /= float64(n)
	nf := float64(n)
	kn := int(math.Max(5, math.Ceil(math.Sqrt(math.Log10(nf)))))
	mMax := int(math.Ceil(math.Sqrt(nf))) + kn
	if mMax > n-1 {
		mMax = n - 1
	}
	acv := make([]float64, mMax+1)
	for k := 0; k <= mMax; k++ {
		var s float64
		for t := k; t < n; t++ {
			s += (x[t] - mean) * (x[t-k] - mean)
		}
		acv[k] = s / nf
	}
	if !(acv[0] > 0) {
		return BlockLength{}, invalid("the series has zero variance")
	}
	cut := pwCriticalScale * math.Sqrt(math.Log10(nf)/nf)
	mHat := 0
	for j := 1; j+kn-1 <= mMax; j++ {
		quiet := true
		for i := 0; i < kn; i++ {
			if math.Abs(acv[j+i]/acv[0]) >= cut {
				quiet = false
				break
			}
		}
		if quiet {
			mHat = j
			break
		}
	}
	m := mMax
	if mHat > 0 && 2*mHat < mMax {
		m = 2 * mHat
	}
	var g, lr float64
	lr = acv[0]
	for k := 1; k <= m; k++ {
		lam := 1.0
		if t := float64(k) / float64(m); t > 0.5 {
			lam = 2 * (1 - t)
		}
		g += 2 * lam * float64(k) * acv[k]
		lr += 2 * lam * acv[k]
	}
	out := BlockLength{MHat: mHat, Bandwidth: m, Max: math.Ceil(math.Min(3*math.Sqrt(nf), nf/3))}
	if lr == 0 {
		// The kernel estimate of the long-run variance vanished (strong
		// negative dependence); there is no finite optimum, so the smallest
		// block is the honest answer and the caller's floor applies.
		return out, nil
	}
	cube := math.Cbrt(nf)
	out.Stationary = math.Cbrt(2*g*g/(2*lr*lr)) * cube
	out.Circular = math.Cbrt(2*g*g/(4.0/3.0*lr*lr)) * cube
	if out.Stationary > out.Max {
		out.Stationary, out.Capped = out.Max, true
	}
	if out.Circular > out.Max {
		out.Circular, out.Capped = out.Max, true
	}
	return out, nil
}

// ClampBlock holds a block length to [lo, hi] and to at most n, the length of
// the series it will resample (a bootstrap block cannot be longer than the
// series). lo must be at least 1.
func ClampBlock(b, lo, hi float64, n int) float64 {
	if math.IsNaN(b) {
		b = lo
	}
	b = math.Max(lo, math.Min(hi, b))
	return math.Min(b, float64(n))
}
