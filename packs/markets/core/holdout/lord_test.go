package holdout

import (
	"errors"
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

func lord(alpha, w0 float64, h int) LORD {
	return LORD{TargetFDR: alpha, InitialWealth: w0, Horizon: h, MinLevel: 1e-4}
}

func mustAccount(t *testing.T, c LORD) *Account {
	t.Helper()
	a, err := NewAccount(c)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

// The shape is the one Javanmard and Montanari give, normalised over the
// horizon: non-increasing, summing to 1, zero outside the horizon.
func TestGammaIsTheNormalisedJavanmardMontanariShape(t *testing.T) {
	// s_1 = ln 2 (log j is 0 at j = 1, so the exponential is 1) and
	// s_2 = ln 2 / (2 e^sqrt(ln 2)).
	if !near(lordShape(1), math.Ln2, 1e-15) || !near(lordShape(2), math.Ln2/(2*math.Exp(math.Sqrt(math.Ln2))), 1e-15) {
		t.Fatalf("shape %g %g", lordShape(1), lordShape(2))
	}
	// With the published constant the infinite sequence sums to 1. It gets
	// there very slowly (the tail decays like exp(-sqrt(log j))), which is
	// why a finite horizon is used here: a partial sum is well below 1.
	var partial float64
	for j := 1; j <= 200000; j++ {
		partial += 0.07720838 * lordShape(j)
	}
	if !(partial > 0.4 && partial < 1) {
		t.Errorf("partial sum of the published sequence %g", partial)
	}
	for _, h := range []int{1, 2, 5, 20, 1000} {
		c := lord(0.1, 0.05, h)
		var sum float64
		for j := 1; j <= h; j++ {
			sum += c.Gamma(j)
			if j > 1 && c.Gamma(j) > c.Gamma(j-1) {
				t.Fatalf("H=%d: gamma increases at %d", h, j)
			}
		}
		if !near(sum, 1, 1e-12) {
			t.Errorf("H=%d: gamma sums to %.15g", h, sum)
		}
		if c.Gamma(0) != 0 || c.Gamma(h+1) != 0 || c.Gamma(-3) != 0 {
			t.Errorf("H=%d: gamma outside the horizon is not zero", h)
		}
	}
	// H=20: the first test gets about 38% of the initial wealth.
	if g := lord(0.1, 0.05, 20).Gamma(1); !(g > 0.37 && g < 0.39) {
		t.Errorf("gamma_1 at H=20 is %g", g)
	}
}

// With no discovery each level is gamma_t W0, together they spend exactly
// W0 over the horizon, and the account is then exhausted.
func TestWithoutDiscoveriesTheAccountSpendsW0OverItsHorizon(t *testing.T) {
	c := lord(0.1, 0.05, 6)
	a := mustAccount(t, c)
	var spent float64
	for i := 1; i <= c.Horizon; i++ {
		if a.Exhausted() {
			t.Fatalf("exhausted before test %d", i)
		}
		l := a.Level()
		if !near(l, c.Gamma(i)*c.InitialWealth, 1e-15) {
			t.Fatalf("test %d: level %g, want %g", i, l, c.Gamma(i)*c.InitialWealth)
		}
		spent += l
		a.Record(l, false)
	}
	if !near(spent, c.InitialWealth, 1e-12) || a.Wealth() > 1e-12 || a.Level() != 0 || !a.Exhausted() {
		t.Errorf("spent %g, wealth %g, next level %g", spent, a.Wealth(), a.Level())
	}
}

// Levels after discoveries follow the LORD++ formula term by term.
func TestLevelsAfterDiscoveriesFollowTheFormula(t *testing.T) {
	alpha, w0 := 0.1, 0.04
	c := lord(alpha, w0, 4)
	g := c.Gamma
	a := mustAccount(t, c)
	steps := []struct {
		discovery bool
		want      float64
	}{
		{true, g(1) * w0},                               // t=1
		{false, g(2)*w0 + (alpha-w0)*g(1)},              // t=2: the first discovery's reward starts
		{true, g(3)*w0 + (alpha-w0)*g(2)},               // t=3
		{false, g(4)*w0 + (alpha-w0)*g(3) + alpha*g(1)}, // t=4: the second earns alpha
		{false, 0*w0 + (alpha-w0)*g(4) + alpha*g(2)},    // t=5: past the horizon for W0
		{false, (alpha-w0)*0 + alpha*g(3)},              // t=6
	}
	for i, s := range steps {
		got := a.Level()
		if !near(got, s.want, 1e-15) {
			t.Fatalf("test %d: level %.17g, want %.17g", i+1, got, s.want)
		}
		a.Record(got, s.discovery)
	}
	if a.Discoveries() != 2 || a.Tests() != 6 || !near(a.Earned(), alpha-w0+alpha, 1e-15) {
		t.Errorf("discoveries %d, tests %d, earned %g", a.Discoveries(), a.Tests(), a.Earned())
	}
}

// Whatever the outcomes, the account never spends more than it had and
// earned, and a level never exceeds the wealth.
func TestWealthIsNeverOverspent(t *testing.T) {
	rng := resample.NewSource(11)
	for trial := 0; trial < 500; trial++ {
		c := lord(0.05+0.2*rng.Float64(), 0, 1+rng.IntN(40))
		c.InitialWealth = c.TargetFDR * (0.1 + 0.9*rng.Float64())
		a := mustAccount(t, c)
		for i := 0; i < 80; i++ {
			l := a.Level()
			if l < 0 || l > a.Wealth()+1e-15 {
				t.Fatalf("level %g with wealth %g", l, a.Wealth())
			}
			a.Record(l, rng.Float64() < 0.3)
			if a.Spent() > c.InitialWealth+a.Earned()+1e-12 {
				t.Fatalf("spent %g of %g + %g", a.Spent(), c.InitialWealth, a.Earned())
			}
		}
	}
}

// The false discovery rate stays at the target under independence, measured
// by simulation: 20 tests an account, a fifth of them real effects.
func TestFalseDiscoveryRateIsControlledUnderIndependence(t *testing.T) {
	const (
		accounts = 20000
		tests    = 20
		alpha    = 0.1
	)
	c := LORD{TargetFDR: alpha, InitialWealth: alpha / 2, Horizon: tests, MinLevel: 1e-6}
	rng := resample.NewSource(20251010)
	var fdpSum float64
	var realFound, realTotal int
	for range accounts {
		a := mustAccount(t, c)
		var falseD, allD int
		for range tests {
			real := rng.Float64() < 0.2
			var p float64
			if real {
				// A one-sided z-test of an effect three standard errors large.
				z := rng.NormFloat64() + 3
				p = 0.5 * math.Erfc(z/math.Sqrt2)
				realTotal++
			} else {
				p = rng.Float64()
			}
			l := a.Level()
			d := p <= l
			a.Record(l, d)
			if d {
				allD++
				if real {
					realFound++
				} else {
					falseD++
				}
			}
		}
		if allD > 0 {
			fdpSum += float64(falseD) / float64(allD)
		}
	}
	fdr := fdpSum / accounts
	// The FDP of one account is in [0, 1], so the standard error of the mean
	// is at most 0.5/sqrt(accounts) = 0.0035.
	if fdr > alpha+3*0.5/math.Sqrt(accounts) {
		t.Errorf("FDR %.4f above the target %.2f", fdr, alpha)
	}
	power := float64(realFound) / float64(realTotal)
	t.Logf("FDR %.4f (target %.2f), power %.3f", fdr, alpha, power)
	if power < 0.2 {
		t.Errorf("power %.3f: the account is not testing at all", power)
	}
}

func TestSettingsAreValidated(t *testing.T) {
	for name, c := range map[string]LORD{
		"alpha 0":          {TargetFDR: 0, InitialWealth: 0.01, Horizon: 10, MinLevel: 1e-4},
		"alpha 1":          {TargetFDR: 1, InitialWealth: 0.01, Horizon: 10, MinLevel: 1e-4},
		"w0 above alpha":   {TargetFDR: 0.1, InitialWealth: 0.2, Horizon: 10, MinLevel: 1e-4},
		"w0 zero":          {TargetFDR: 0.1, InitialWealth: 0, Horizon: 10, MinLevel: 1e-4},
		"no horizon":       {TargetFDR: 0.1, InitialWealth: 0.05, Horizon: 0, MinLevel: 1e-4},
		"huge horizon":     {TargetFDR: 0.1, InitialWealth: 0.05, Horizon: MaxHorizon + 1, MinLevel: 1e-4},
		"no minimum":       {TargetFDR: 0.1, InitialWealth: 0.05, Horizon: 10, MinLevel: 0},
		"minimum above w0": {TargetFDR: 0.1, InitialWealth: 0.05, Horizon: 10, MinLevel: 0.06},
		"nan":              {TargetFDR: math.NaN(), InitialWealth: 0.05, Horizon: 10, MinLevel: 1e-4},
	} {
		if _, err := NewAccount(c); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A discovery recorded at a level of zero earns nothing: nothing can be
// below a level of zero.
func TestADiscoveryAtLevelZeroIsNotOne(t *testing.T) {
	a := mustAccount(t, lord(0.1, 0.05, 2))
	a.Record(0, true)
	if a.Discoveries() != 0 || a.Earned() != 0 || a.Tests() != 1 {
		t.Errorf("%+v", a)
	}
}
