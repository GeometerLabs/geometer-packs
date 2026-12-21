package contribution

import "math"

// OLS is an ordinary least squares fit of y on regressors with an intercept.
type OLS struct {
	N int
	// Intercept is a, Slopes the coefficients of the regressors in order.
	Intercept float64
	Slopes    []float64
	// ResidualSD is sqrt(SSR / (N - k - 1)), the standard error of the
	// regression; InterceptSE the standard error of a; R2 the share of y's
	// variance the regressors explain.
	ResidualSD  float64
	InterceptSE float64
	R2          float64
}

// Fit regresses y on the columns of x (x[k] is the k-th regressor, as long as
// y) with an intercept. It solves the normal equations of the centred data,
// S b = c with S_kl = sum (x_k - mean x_k)(x_l - mean x_l) and
// c_k = sum (x_k - mean x_k)(y - mean y), by Cholesky decomposition; then
// a = mean y - sum b_k mean x_k and
// Var(a) = s^2 (1/n + xbar' S^-1 xbar) (any econometrics text, e.g.
// Greene, Econometric Analysis, ch. 4). Regressors that are exactly
// collinear (S not positive definite) are an error. It needs more
// observations than coefficients plus one.
func Fit(y []float64, x [][]float64) (OLS, error) {
	n, k := len(y), len(x)
	if n < k+2 {
		return OLS{}, invalid("a regression on %d regressors needs at least %d observations, have %d", k, k+2, n)
	}
	for j, col := range x {
		if len(col) != n {
			return OLS{}, invalid("regressor %d has %d values for %d observations", j, len(col), n)
		}
	}
	for i := range y {
		if !finite(y[i]) {
			return OLS{}, invalid("y[%d] is not finite", i)
		}
		for j := range x {
			if !finite(x[j][i]) {
				return OLS{}, invalid("regressor %d at %d is not finite", j, i)
			}
		}
	}
	ybar := mean(y)
	xbar := make([]float64, k)
	for j := range x {
		xbar[j] = mean(x[j])
	}
	s := make([][]float64, k)
	c := make([]float64, k)
	for a := range k {
		s[a] = make([]float64, k)
		for b := 0; b <= a; b++ {
			var v float64
			for i := range n {
				v += (x[a][i] - xbar[a]) * (x[b][i] - xbar[b])
			}
			s[a][b], s[b][a] = v, v
		}
		for i := range n {
			c[a] += (x[a][i] - xbar[a]) * (y[i] - ybar)
		}
	}
	l, err := cholesky(s)
	if err != nil {
		return OLS{}, err
	}
	slopes := cholSolve(l, c)
	a := ybar
	for j := range k {
		a -= slopes[j] * xbar[j]
	}
	var ssr, sst float64
	for i := range n {
		fit := a
		for j := range k {
			fit += slopes[j] * x[j][i]
		}
		e := y[i] - fit
		ssr += e * e
		sst += (y[i] - ybar) * (y[i] - ybar)
	}
	dof := float64(n - k - 1)
	sd := math.Sqrt(ssr / dof)
	v := cholSolve(l, xbar)
	quad := 0.0
	for j := range k {
		quad += xbar[j] * v[j]
	}
	out := OLS{N: n, Intercept: a, Slopes: slopes, ResidualSD: sd, InterceptSE: sd * math.Sqrt(1/float64(n)+quad)}
	if sst > 0 {
		out.R2 = 1 - ssr/sst
	}
	return out, nil
}

// cholesky returns the lower-triangular L with L L' = s, or an error if s is
// not (numerically) positive definite.
func cholesky(s [][]float64) ([][]float64, error) {
	k := len(s)
	l := make([][]float64, k)
	for i := range k {
		l[i] = make([]float64, k)
		for j := 0; j <= i; j++ {
			sum := s[i][j]
			for m := 0; m < j; m++ {
				sum -= l[i][m] * l[j][m]
			}
			if i == j {
				// A pivot that is a tiny fraction of the diagonal it came from
				// means the regressor is (almost) a combination of the others.
				if !(sum > 1e-12*s[i][i]) || !(s[i][i] > 0) {
					return nil, invalid("the regressors are collinear: regressor %d is a combination of the others", i)
				}
				l[i][i] = math.Sqrt(sum)
			} else {
				l[i][j] = sum / l[j][j]
			}
		}
	}
	return l, nil
}

// cholSolve solves L L' x = b.
func cholSolve(l [][]float64, b []float64) []float64 {
	k := len(l)
	z := make([]float64, k)
	for i := range k {
		v := b[i]
		for m := 0; m < i; m++ {
			v -= l[i][m] * z[m]
		}
		z[i] = v / l[i][i]
	}
	x := make([]float64, k)
	for i := k - 1; i >= 0; i-- {
		v := z[i]
		for m := i + 1; m < k; m++ {
			v -= l[m][i] * x[m]
		}
		x[i] = v / l[i][i]
	}
	return x
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

func mean(x []float64) float64 {
	var s float64
	for _, v := range x {
		s += v
	}
	return s / float64(len(x))
}

// sd is the sample (n-1) standard deviation.
func sd(x []float64) float64 {
	if len(x) < 2 {
		return 0
	}
	m := mean(x)
	var ss float64
	for _, v := range x {
		ss += (v - m) * (v - m)
	}
	return math.Sqrt(ss / float64(len(x)-1))
}

// flat reports whether a series has no variance worth the name: none at all,
// or a spread below a trillionth of its largest value, which is rounding in a
// series that is in truth constant.
func flat(x []float64) bool {
	var big float64
	for _, v := range x {
		big = math.Max(big, math.Abs(v))
	}
	s := sd(x)
	return !(s > 0) || s <= 1e-12*big
}

// correlation is Pearson's correlation, or false when either series has no
// variance.
func correlation(x, y []float64) (float64, bool) {
	if flat(x) || flat(y) {
		return 0, false
	}
	mx, my := mean(x), mean(y)
	var sxy, sxx, syy float64
	for i := range x {
		dx, dy := x[i]-mx, y[i]-my
		sxy += dx * dy
		sxx += dx * dx
		syy += dy * dy
	}
	if !(sxx > 0) || !(syy > 0) {
		return 0, false
	}
	return sxy / math.Sqrt(sxx*syy), true
}

// Correlation is Pearson's correlation of two equally long series, or false
// when they are too short or either has no variance.
func Correlation(x, y []float64) (float64, bool) {
	if len(x) != len(y) || len(x) < 3 {
		return 0, false
	}
	for i := range x {
		if !finite(x[i]) || !finite(y[i]) {
			return 0, false
		}
	}
	return correlation(x, y)
}
