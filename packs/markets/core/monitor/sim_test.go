package monitor_test

import (
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// The simulations here are seeded: they draw from resample.NewSource, so every
// number is the same on every run and machine. Each states the rate it expects
// and the tolerance, in standard errors of the simulation, it allows.

// meanSE returns the mean and its standard error of xs.
func meanSE(xs []float64) (mean, se float64) {
	var ss float64
	mean, sd := moments(xs)
	ss = sd * sd
	return mean, math.Sqrt(ss / float64(len(xs)))
}

// runLength draws standard normal observations whose mean is lowered by shift
// until the exported CUSUM (mean 0, sd 1) alarms, and returns the alarm day.
// The series is grown in chunks and scanned from its start each time, so the
// answer is the true first passage, not a restarted one.
func runLength(t *testing.T, rng resample.Generator, z []float64, k, h, shift float64, chunk int) int {
	t.Helper()
	z = z[:0]
	for {
		for i := 0; i < chunk; i++ {
			z = append(z, rng.NormFloat64()-shift)
		}
		res, err := monitor.CUSUM(z, 0, 1, k, h)
		if err != nil {
			t.Fatal(err)
		}
		if res.Alarmed {
			return res.AlarmDay
		}
	}
}

func meanRunLength(t *testing.T, seed uint64, runs int, k, h, shift float64, chunk int) (mean, se float64) {
	t.Helper()
	rng := resample.NewSource(seed)
	lens := make([]float64, runs)
	buf := make([]float64, 0, 4*chunk)
	for i := range lens {
		lens[i] = float64(runLength(t, rng, buf, k, h, shift, chunk))
	}
	return meanSE(lens)
}

// With known mean and deviation and independent normal returns, the run
// length of the CUSUM is what Siegmund's approximation says. Tolerance: 3.5
// standard errors of the simulated mean plus 1% for the approximation.
func TestSimCUSUMRunLengthsMatchSiegmund(t *testing.T) {
	t.Parallel()
	d := driftCfg()
	cases := []struct {
		name  string
		k, h  float64
		shift float64
		runs  int
		chunk int
	}{
		{"published k=0.5 h=5, in control", 0.5, 5, 0, 1500, 500},
		{"default, in control", d.CUSUMK, d.CUSUMH, 0, 400, 4000},
		{"default, annual Sharpe falls by 2", d.CUSUMK, d.CUSUMH, 2 / math.Sqrt(365), 800, 300},
		{"default, annual Sharpe falls by 4", d.CUSUMK, d.CUSUMH, 4 / math.Sqrt(365), 1200, 100},
		{"default, falls by 0.5 sd", d.CUSUMK, d.CUSUMH, 0.5, 1500, 40},
		{"k=0.05 h=30, in control", 0.05, 30, 0, 400, 2000},
	}
	for i, tc := range cases {
		want, err := monitor.SiegmundARL(tc.k, tc.h, tc.shift)
		if err != nil {
			t.Fatal(err)
		}
		mean, se := meanRunLength(t, uint64(100+i), tc.runs, tc.k, tc.h, tc.shift, tc.chunk)
		t.Logf("%s: simulated %.1f (se %.1f), Siegmund %.1f", tc.name, mean, se, want)
		if math.Abs(mean-want) > 3.5*se+0.01*want {
			t.Errorf("%s: simulated run length %.1f (se %.1f) departs from Siegmund's %.1f", tc.name, mean, se, want)
		}
	}
}

// The long-run rate 365/ARL0 counts alarms of a CUSUM restarted at each one.
// From a fresh start the chance of any alarm in the first year is lower,
// because the statistic must climb to h: about 2.6% for the defaults, not the
// 3.9% of 1 - exp(-0.040).
func TestSimCUSUMFirstYearFromAFreshStart(t *testing.T) {
	t.Parallel()
	d := driftCfg()
	const runs, days = 6000, 365
	rng := resample.NewSource(7)
	alarms := 0
	z := make([]float64, days)
	for r := 0; r < runs; r++ {
		for i := range z {
			z[i] = rng.NormFloat64()
		}
		res, err := monitor.CUSUM(z, 0, 1, d.CUSUMK, d.CUSUMH)
		if err != nil {
			t.Fatal(err)
		}
		if res.Alarmed {
			alarms++
		}
	}
	p := float64(alarms) / runs
	se := math.Sqrt(p * (1 - p) / runs)
	rate, _ := d.ExpectedFalseAlarmsPerYear()
	t.Logf("P(alarm in the first %d days) = %.4f (se %.4f); long-run rate %.4f a year", days, p, se, rate)
	if math.Abs(p-0.026) > 3.5*se+0.003 {
		t.Errorf("first-year false-alarm probability %.4f, want about 0.026", p)
	}
	if bound := 1 - math.Exp(-rate); p > bound {
		t.Errorf("first-year probability %.4f is not below 1 - exp(-rate) = %.4f", p, bound)
	}
}
