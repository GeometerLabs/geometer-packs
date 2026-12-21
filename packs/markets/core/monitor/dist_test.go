package monitor_test

import (
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
)

// Student t quantiles from standard tables (Abramowitz and Stegun, table
// 26.10; R's qt to 9 digits).
func TestStudentTQuantileMatchesTables(t *testing.T) {
	cases := []struct {
		p, df, want float64
	}{
		{0.975, 1, 12.706204736},
		{0.95, 1, 6.313751515},
		{0.95, 2, 2.919985580},
		{0.95, 5, 2.015048373},
		{0.975, 5, 2.570581836},
		{0.95, 10, 1.812461123},
		{0.95, 29, 1.699127027},
		{0.975, 30, 2.042272456},
		{0.99, 20, 2.527977003},
		{0.9, 3, 1.637744354},
		{0.5, 7, 0},
		{0.05, 10, -1.812461123},
	}
	for _, c := range cases {
		got := monitor.StudentTQuantile(c.p, c.df)
		near(t, "t quantile", got, c.want, 1e-8*math.Max(1, math.Abs(c.want)))
		// The quantile inverts the distribution function.
		near(t, "t cdf at the quantile", monitor.StudentTCDF(got, c.df), c.p, 1e-10)
	}
	near(t, "t quantile, 0.995 at 60", monitor.StudentTQuantile(0.995, 60), 2.660283, 1e-6)
	// With many degrees of freedom t is normal: z(0.95) = 1.644853627.
	near(t, "t quantile, df 1e7", monitor.StudentTQuantile(0.95, 1e7), 1.644853627, 1e-6)
}

func TestStudentTCDFClosedForms(t *testing.T) {
	// df = 1 is Cauchy: F(t) = 1/2 + atan(t)/pi. df = 2: F(t) = 1/2 + t / (2 sqrt(2 + t^2)).
	for _, x := range []float64{-7, -1, -0.3, 0, 0.5, 1, 3, 40} {
		near(t, "cauchy", monitor.StudentTCDF(x, 1), 0.5+math.Atan(x)/math.Pi, 1e-12)
		near(t, "df 2", monitor.StudentTCDF(x, 2), 0.5+x/(2*math.Sqrt(2+x*x)), 1e-12)
	}
	if monitor.StudentTCDF(math.Inf(1), 3) != 1 || monitor.StudentTCDF(math.Inf(-1), 3) != 0 {
		t.Fatal("infinite arguments")
	}
}

func TestRegularisedIncompleteBeta(t *testing.T) {
	for _, x := range []float64{0, 0.1, 0.37, 0.5, 0.9, 1} {
		near(t, "I_x(1,1) = x", monitor.RegIncBeta(1, 1, x), x, 1e-13)
		near(t, "I_x(3,1) = x^3", monitor.RegIncBeta(3, 1, x), x*x*x, 1e-13)
		near(t, "I_x(1,4) = 1-(1-x)^4", monitor.RegIncBeta(1, 4, x), 1-math.Pow(1-x, 4), 1e-13)
	}
	near(t, "I_1/2(a,a) = 1/2", monitor.RegIncBeta(7.5, 7.5, 0.5), 0.5, 1e-13)
}

func TestLogNormCDFIsAccurateInTheFarTail(t *testing.T) {
	// The direct and asymptotic forms meet at -30 to well within their errors.
	direct := math.Log(0.5 * math.Erfc(30/math.Sqrt2))
	near(t, "log Phi(-30)", monitor.LogNormCDF(-30), direct, 1e-9)
	// log Phi(-40) = -800 - log 40 - log(2 pi)/2 + log(1 - 1/40^2 + 3/40^4 - 15/40^6) = -804.6084420...
	near(t, "log Phi(-40)", monitor.LogNormCDF(-40), -800-math.Log(40)-0.5*math.Log(2*math.Pi)+math.Log(1-1.0/1600+3.0/(1600*1600)-15.0/(1600*1600*1600)), 1e-10)
	if v := monitor.LogNormCDF(-1e5); math.IsInf(v, 0) || math.IsNaN(v) {
		t.Fatalf("log Phi(-1e5) = %g", v)
	}
	near(t, "log Phi(0)", monitor.LogNormCDF(0), math.Log(0.5), 1e-15)
}

func TestBinomialTail(t *testing.T) {
	near(t, "P(X>=1), n 10, p .1", monitor.BinomialUpperTail(1, 10, 0.1), 1-math.Pow(0.9, 10), 1e-12)
	near(t, "P(X>=3), n 5, p .5", monitor.BinomialUpperTail(3, 5, 0.5), 0.5, 1e-12)
	near(t, "P(X>=0)", monitor.BinomialUpperTail(0, 5, 0.3), 1, 0)
	near(t, "P(X>=6) of 5", monitor.BinomialUpperTail(6, 5, 0.3), 0, 0)
	// The miss bound is the smallest b with P(X > b) <= sig.
	for _, c := range []struct {
		n      int
		p, sig float64
	}{{56, 0.1, 0.001}, {56, 0.1, 0.01}, {200, 0.05, 0.01}, {10, 0.1, 0.05}} {
		b := monitor.BinomialMissBound(c.n, c.p, c.sig)
		if monitor.BinomialUpperTail(b+1, c.n, c.p) > c.sig || (b > 0 && monitor.BinomialUpperTail(b, c.n, c.p) <= c.sig) {
			t.Errorf("bound %d for n %d p %g sig %g is not the smallest", b, c.n, c.p, c.sig)
		}
	}
	if b := monitor.BinomialMissBound(56, 0.1, 0.001); b != 13 {
		t.Fatalf("56 days at 10%%, significance 0.001: bound %d, want 13", b)
	}
}
