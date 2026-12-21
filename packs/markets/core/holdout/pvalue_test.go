package holdout

import (
	"errors"
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// The p-value is one minus the Probabilistic Sharpe Ratio against zero, worked
// out here from the closed form.
func TestPValueIsOneMinusThePSR(t *testing.T) {
	cases := []struct{ sr, skew, kurt float64 }{
		{0.1, 0, 3}, {0.05, -0.4, 5}, {-0.08, 0.3, 4}, {0.2, -1, 9}, {0, 0, 3},
	}
	for _, c := range cases {
		const n = 181
		p, err := PValueAt(c.sr, n, c.skew, c.kurt)
		if err != nil {
			t.Fatal(err)
		}
		den := 1 - c.skew*c.sr + (c.kurt-1)/4*c.sr*c.sr
		z := c.sr * math.Sqrt(n-1) / math.Sqrt(den)
		want := 0.5 * math.Erfc(z/math.Sqrt2)
		psr, err := overfit.ProbabilisticSharpe(c.sr, 0, n, c.skew, c.kurt)
		if err != nil {
			t.Fatal(err)
		}
		if !near(p, want, 1e-15) || !near(p, 1-psr, 1e-12) {
			t.Errorf("%+v: p %.17g, closed form %.17g, 1-PSR %.17g", c, p, want, 1-psr)
		}
	}
	// A worked number: SR 0.1 a day over 101 days of normal returns is z =
	// 1/sqrt(1.005) = 0.99751, p = 0.15926.
	p, _ := PValueAt(0.1, 101, 0, 3)
	if !near(p, 0.159260, 5e-6) {
		t.Errorf("p = %.6f", p)
	}
	if p0, _ := PValueAt(0, 50, 0, 3); p0 != 0.5 {
		t.Errorf("a Sharpe ratio of zero has p %g, want 0.5", p0)
	}
}

// A very strong result keeps a tiny but positive p-value instead of rounding
// to zero.
func TestTinyPValuesKeepTheirPrecision(t *testing.T) {
	p, err := PValueAt(0.5, 1000, 0, 3)
	if err != nil || !(p > 0 && p < 1e-40) {
		t.Fatalf("p = %g, %v", p, err)
	}
}

func TestTestSharpeUsesTheSampleMoments(t *testing.T) {
	r := []float64{0.01, -0.004, 0.006, 0.012, -0.009, 0.003, 0.007, -0.001, 0.004, 0.002}
	got, err := TestSharpe(r)
	if err != nil {
		t.Fatal(err)
	}
	s, _ := overfit.Summarize(r)
	want, _ := PValueAt(s.Sharpe, s.N, s.Skew, s.Kurtosis)
	if got.P != want || got.Sharpe != s.Sharpe || got.Observations != 10 || got.Kurtosis != s.Kurtosis {
		t.Errorf("%+v", got)
	}
}

// Under the null the p-value is close to uniform: about 5% of no-edge
// samples of 181 days fall at or below 0.05; with an edge far more do.
func TestPValueIsCalibratedUnderTheNull(t *testing.T) {
	const sims, days = 4000, 181
	rng := resample.NewSource(7)
	count := func(mean float64) float64 {
		n := 0
		for range sims {
			r := make([]float64, days)
			for i := range r {
				r[i] = mean + 0.02*rng.NormFloat64()
			}
			st, err := TestSharpe(r)
			if err != nil {
				t.Fatal(err)
			}
			if st.P <= 0.05 {
				n++
			}
		}
		return float64(n) / sims
	}
	se := math.Sqrt(0.05 * 0.95 / sims)
	if f := count(0); math.Abs(f-0.05) > 4*se {
		t.Errorf("null rejection rate %.4f, want 0.05 +- %.4f", f, 4*se)
	}
	// A daily Sharpe ratio of 0.15 (2.9 a year) over 181 days: z about 2,
	// power about 0.64.
	if f := count(0.003); f < 0.5 {
		t.Errorf("power %.3f with an edge", f)
	}
}

func TestPValueRefusesWhatItCannotTest(t *testing.T) {
	if _, err := PValueAt(0.1, 3, 0, 3); !errors.Is(err, ErrInvalid) {
		t.Error("three returns")
	}
	if _, err := PValueAt(1, 100, 2, 5); !errors.Is(err, ErrInvalid) { // 1 - 2*1 + (5-1)/4*1 = 0
		t.Error("a variance term of zero")
	}
	if _, err := PValueAt(math.NaN(), 100, 0, 3); !errors.Is(err, ErrInvalid) {
		t.Error("NaN")
	}
	if _, err := PValueAt(0.1, 100, 1, 1.5); !errors.Is(err, ErrInvalid) {
		t.Error("kurtosis below 1 + skew^2")
	}
	if _, err := TestSharpe([]float64{0.01, 0.01, 0.01, 0.01}); !errors.Is(err, ErrInvalid) {
		t.Error("no variance")
	}
}
