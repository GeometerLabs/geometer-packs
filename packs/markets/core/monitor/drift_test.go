package monitor_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// normals draws n returns from N(mu, sigma) with the seeded generator.
func normals(seed uint64, n int, mu, sigma float64) []float64 {
	rng := resample.NewSource(seed)
	out := make([]float64, n)
	for i := range out {
		out[i] = mu + sigma*rng.NormFloat64()
	}
	return out
}

func driftCfg() monitor.DriftConfig { return monitor.DefaultThresholds().Drift }

func mustSharpe(t *testing.T, r []float64, ppy float64) float64 {
	t.Helper()
	sr, err := overfit.SharpeAnnualized(r, ppy)
	if err != nil {
		t.Fatal(err)
	}
	return sr
}

// ---- MaxDrawdown ----------------------------------------------------------------

func TestMaxDrawdown(t *testing.T) {
	tests := []struct {
		name string
		r    []float64
		want float64
	}{
		{"empty", nil, 0},
		{"only gains", []float64{0.1, 0.2, 0.05}, 0},
		// Equity 1.1, 0.88, 0.924, 0.8316 from a peak of 1.1: 1 - 0.8316/1.1.
		{"fall and part recovery", []float64{0.1, -0.2, 0.05, -0.1}, 0.244},
		// 1 -> 0.5 is half the peak; the later gain to 1.0 does not undo the maximum.
		{"halved then recovered", []float64{-0.5, 1.0}, 0.5},
		// The trough that counts is the largest from any earlier peak: 1.2 -> 0.6.
		{"later peak", []float64{0.2, -0.5, 0.5, 0.1}, 0.5},
		{"a total loss", []float64{0.1, -1}, 1},
		{"worse than total loss", []float64{0.1, -1.5, 0.3}, 1},
	}
	for _, tc := range tests {
		got, err := monitor.MaxDrawdown(tc.r)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		near(t, tc.name, got, tc.want, 1e-12)
	}
	for _, bad := range [][]float64{{math.NaN()}, {0.1, math.Inf(1)}, {-1, math.NaN()}} {
		if _, err := monitor.MaxDrawdown(bad); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Fatalf("MaxDrawdown(%v) error %v, want ErrInvalidInput", bad, err)
		}
	}
}

// ---- CUSUM ----------------------------------------------------------------------

// The statistic is S(t) = max(0, S(t-1) - z(t) - k). With mean 0 and sd 1 the
// returns are the z-values, and every value below is a dyadic fraction, so the
// arithmetic is exact and the strict comparison with h can be pinned.
func TestCUSUMByHand(t *testing.T) {
	live := []float64{-1, -1.5, 0.25, -3, 0}
	// k = 0.5: S = 0.5, 1.5, 0.75, 3.25, 2.75.
	res, err := monitor.CUSUM(live, 0, 1, 0.5, 3)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Evaluated || res.Days != 5 || !res.Alarmed || res.AlarmDay != 4 || res.AtAlarm != 3.25 || res.Max != 3.25 || res.Final != 2.75 {
		t.Fatalf("result = %+v", res)
	}
	if res.K != 0.5 || res.H != 3 || res.Mean != 0 || res.SD != 1 {
		t.Fatalf("parameters echoed wrongly: %+v", res)
	}
	// The statistic must EXCEED h: reaching it is not an alarm.
	res, _ = monitor.CUSUM(live, 0, 1, 0.5, 3.25)
	if res.Alarmed || res.AlarmDay != 0 || res.AtAlarm != 0 || res.Max != 3.25 {
		t.Fatalf("at h: result = %+v", res)
	}
	// The first crossing is reported, not the largest value.
	res, _ = monitor.CUSUM([]float64{-4, 4, -4, 0, 0}, 0, 1, 0.5, 3)
	if res.AlarmDay != 1 || res.AtAlarm != 3.5 {
		t.Fatalf("first crossing: result = %+v", res)
	}
}

func TestCUSUMIsReflectedAtZeroAndWatchesDownwardOnly(t *testing.T) {
	// A long run above the mean never builds a negative balance to pay back.
	up := make([]float64, 100)
	for i := range up {
		up[i] = 5
	}
	res, _ := monitor.CUSUM(up, 0, 1, 0.5, 10)
	if res.Alarmed || res.Max != 0 || res.Final != 0 {
		t.Fatalf("rising returns: %+v", res)
	}
	// After the climb, a fall starts from 0, not from a credit.
	res, _ = monitor.CUSUM(append(up, -4), 0, 1, 0.5, 3)
	if !res.Alarmed || res.AlarmDay != 101 || res.AtAlarm != 3.5 {
		t.Fatalf("fall after a climb: %+v", res)
	}
	// A return inside the reference band (less than k below the mean) only
	// decays the statistic: 2 - 0.5 = 1.5, then 1.5 + 0.25 - 0.5 = 1.25, then 1.
	res, _ = monitor.CUSUM([]float64{-2, -0.25, -0.25}, 0, 1, 0.5, 100)
	if res.Final != 1 || res.Max != 1.5 {
		t.Fatalf("inside the band: %+v", res)
	}
}

func TestCUSUMStandardises(t *testing.T) {
	// r = 0.001 + 0.02 z with z = -1: S = 1 - 0.05 per day.
	live := []float64{-0.019, -0.019, -0.019}
	res, err := monitor.CUSUM(live, 0.001, 0.02, 0.05, 10)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "final", res.Final, 3*0.95, 1e-9)
	if res.Mean != 0.001 || res.SD != 0.02 {
		t.Fatalf("result = %+v", res)
	}
}

func TestCUSUMEmptyAndInvalid(t *testing.T) {
	res, err := monitor.CUSUM(nil, 0, 1, 0.5, 5)
	if err != nil || res.Evaluated || res.Alarmed || res.Days != 0 {
		t.Fatalf("empty record: %+v, %v", res, err)
	}
	for name, call := range map[string]func() error{
		"zero sd":      func() error { _, e := monitor.CUSUM([]float64{0}, 0, 0, 0.5, 5); return e },
		"nan sd":       func() error { _, e := monitor.CUSUM([]float64{0}, 0, nan(), 0.5, 5); return e },
		"nan mean":     func() error { _, e := monitor.CUSUM([]float64{0}, nan(), 1, 0.5, 5); return e },
		"zero k":       func() error { _, e := monitor.CUSUM([]float64{0}, 0, 1, 0, 5); return e },
		"negative h":   func() error { _, e := monitor.CUSUM([]float64{0}, 0, 1, 0.5, -1); return e },
		"nan live":     func() error { _, e := monitor.CUSUM([]float64{0, nan()}, 0, 1, 0.5, 5); return e },
		"infinite h":   func() error { _, e := monitor.CUSUM([]float64{0}, 0, 1, 0.5, math.Inf(1)); return e },
		"infinite sd":  func() error { _, e := monitor.CUSUM([]float64{0}, 0, math.Inf(1), 0.5, 5); return e },
		"infinite ret": func() error { _, e := monitor.CUSUM([]float64{math.Inf(-1)}, 0, 1, 0.5, 5); return e },
	} {
		if err := call(); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
}

func TestSiegmundARL(t *testing.T) {
	// k = 0.5 and h = 5 is the published one-sided in-control ARL of 938.
	arl, err := monitor.SiegmundARL(0.5, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "ARL0(0.5, 5)", arl, 938.2, 0.1)
	// The defaults k = 0.1, h = 25: b = 26.166, D = -0.1, (exp(5.2332) - 5.2332 - 1) / 0.02.
	arl, _ = monitor.SiegmundARL(0.1, 25, 0)
	near(t, "ARL0 of the defaults", arl, 9057.9, 0.1)
	// A fall of 2 in annual Sharpe is 2/sqrt(365) = 0.1047 sd a day; D = 0.0047.
	arl, _ = monitor.SiegmundARL(0.1, 25, 2/math.Sqrt(365))
	near(t, "ARL1 for a Sharpe fall of 2", arl, 632.0, 0.1)
	arl, _ = monitor.SiegmundARL(0.1, 25, 4/math.Sqrt(365))
	near(t, "ARL1 for a Sharpe fall of 4", arl, 197.6, 0.1)
	// The previous candidate k = 0.05, h = 30 is faster and false-alarms 2.5 times as often.
	arl, _ = monitor.SiegmundARL(0.05, 30, 0)
	near(t, "ARL0 of k = 0.05, h = 30", arl, 3690.6, 0.1)
	arl, _ = monitor.SiegmundARL(0.05, 30, 2/math.Sqrt(365))
	near(t, "ARL1 of k = 0.05, h = 30 for a Sharpe fall of 2", arl, 408.25, 0.05)
	// A shift equal to k is the D = 0 limit: b squared.
	arl, _ = monitor.SiegmundARL(0.25, 4, 0.25)
	near(t, "ARL at D = 0", arl, 5.166*5.166, 1e-9)
	// Larger shifts are caught sooner; larger h waits longer.
	slow, _ := monitor.SiegmundARL(0.05, 30, 0.1)
	fast, _ := monitor.SiegmundARL(0.05, 30, 0.3)
	short, _ := monitor.SiegmundARL(0.05, 20, 0)
	long, _ := monitor.SiegmundARL(0.05, 30, 0)
	if !(fast < slow) || !(short < long) {
		t.Fatalf("ARLs not monotone: %g %g, %g %g", fast, slow, short, long)
	}
	// Out of float range is +Inf, not NaN.
	arl, err = monitor.SiegmundARL(0.05, 20000, 0)
	if err != nil || !math.IsInf(arl, 1) {
		t.Fatalf("overflowing ARL = %g, %v", arl, err)
	}
	for _, bad := range [][3]float64{{0, 5, 0}, {0.5, 0, 0}, {-1, 5, 0}, {0.5, 5, nan()}, {nan(), 5, 0}} {
		if _, err := monitor.SiegmundARL(bad[0], bad[1], bad[2]); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("SiegmundARL(%v) error %v, want ErrInvalidInput", bad, err)
		}
	}
}

func TestFalseAlarmsPerYear(t *testing.T) {
	got, err := monitor.FalseAlarmsPerYear(0.1, 25, 365)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "defaults", got, 365/9057.915, 1e-6)
	got, _ = monitor.FalseAlarmsPerYear(0.05, 30, 365)
	near(t, "k=0.05 h=30", got, 365/3690.58, 1e-5)
	got, _ = monitor.FalseAlarmsPerYear(0.5, 5, 365)
	near(t, "k=0.5 h=5", got, 365/938.2, 1e-4)
	if _, err := monitor.FalseAlarmsPerYear(0.05, 30, 0); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Fatalf("zero periods: %v", err)
	}
	if _, err := monitor.FalseAlarmsPerYear(0, 30, 365); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Fatalf("zero k: %v", err)
	}
}

// ---- volatility -----------------------------------------------------------------

func TestVolatilityDriftByHand(t *testing.T) {
	cfg := driftCfg()
	// Returns +-1%: mean 0, sum of squares 4e-4, sample variance 4e-4/3.
	live := []float64{0.01, -0.01, 0.01, -0.01}
	res, err := monitor.VolatilityDrift(0.01, live, cfg)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "live sd", res.Live, math.Sqrt(4e-4/3), 1e-15)
	near(t, "ratio", res.Ratio, math.Sqrt(4e-4/3)/0.01, 1e-12)
	if !res.Evaluated || res.Days != 4 || res.Expected != 0.01 || res.Severity != monitor.SeverityNone {
		t.Fatalf("result = %+v", res)
	}
}

func TestVolatilityDriftBandEdges(t *testing.T) {
	live := []float64{0.01, -0.01, 0.01, -0.01}
	ref, _ := monitor.VolatilityDrift(0.01, live, driftCfg())
	r := ref.Ratio

	// A ratio equal to either bound is inside the band; one ulp beyond is out.
	cfg := driftCfg()
	cfg.VolatilityMaxRatio = r
	res, _ := monitor.VolatilityDrift(0.01, live, cfg)
	if res.Severity != monitor.SeverityNone {
		t.Fatalf("ratio at the upper bound: %+v", res)
	}
	cfg.VolatilityMaxRatio = math.Nextafter(r, 0)
	res, _ = monitor.VolatilityDrift(0.01, live, cfg)
	if res.Severity != monitor.SeveritySoft {
		t.Fatalf("ratio just above the upper bound: %+v", res)
	}
	cfg = driftCfg()
	cfg.VolatilityMinRatio = 1 // the lower bound can be as high as 1
	cfg.VolatilityMaxRatio = 2
	res, _ = monitor.VolatilityDrift(0.01, live, cfg) // ratio 1.1547 is inside [1, 2]
	if res.Severity != monitor.SeverityNone {
		t.Fatalf("inside [1, 2]: %+v", res)
	}
	// Too quiet: expected 0.05 against a live deviation of 0.0115 is a ratio of 0.23.
	res, _ = monitor.VolatilityDrift(0.05, live, driftCfg())
	if res.Severity != monitor.SeveritySoft {
		t.Fatalf("too quiet: %+v", res)
	}
	// Too loud: expected 0.005 gives a ratio of 2.3.
	res, _ = monitor.VolatilityDrift(0.005, live, driftCfg())
	if res.Severity != monitor.SeveritySoft {
		t.Fatalf("too loud: %+v", res)
	}
}

func TestVolatilityDriftRejectsBadInput(t *testing.T) {
	cfg := driftCfg()
	for name, call := range map[string]func() error{
		"zero expected": func() error { _, e := monitor.VolatilityDrift(0, []float64{1, 2}, cfg); return e },
		"nan expected":  func() error { _, e := monitor.VolatilityDrift(nan(), []float64{1, 2}, cfg); return e },
		"one return":    func() error { _, e := monitor.VolatilityDrift(1, []float64{1}, cfg); return e },
		"nan return":    func() error { _, e := monitor.VolatilityDrift(1, []float64{1, nan()}, cfg); return e },
	} {
		if err := call(); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
}

// ---- Sharpe in band -------------------------------------------------------------

// ascending returns n values spaced step apart, with values[at] equal to v.
func ascending(v float64, at, n int, step float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = v + float64(i-at)*step
	}
	return out
}

func TestSharpeBandAssessByHand(t *testing.T) {
	live := []float64{1, 3} // mean 2, sd sqrt(2): Sharpe sqrt(2) with one period a year
	sr := mustSharpe(t, live, 1)
	near(t, "live sharpe", sr, math.Sqrt2, 1e-12)

	// 101 replicates 0.01 apart with the soft cut (5th percentile, index 5)
	// exactly the live Sharpe and the hard cut (1st percentile, index 1) 0.04 below.
	band := func(shift float64) monitor.SharpeBand {
		b, err := monitor.NewSharpeBand(resample.Distribution{Stats: ascending(sr+shift, 5, 101, 0.01)}, 2, 1, 0.05, 0.01)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	res, err := band(0).Assess(live)
	if err != nil {
		t.Fatal(err)
	}
	// Live equal to the soft cut is not below it: no alarm. The comparison is strict.
	if res.Severity != monitor.SeverityNone || res.SoftCut != sr || !res.Evaluated || res.Days != 2 || res.Replicates != 101 {
		t.Fatalf("live at the soft cut: %+v", res)
	}
	near(t, "hard cut", res.HardCut, sr-0.04, 1e-12)
	// Five replicates are below, one is equal and counts half.
	near(t, "percentile", res.Percentile, 5.5/101, 1e-12)
	if res.Live != sr || res.Degenerate {
		t.Fatalf("live = %g degenerate %v", res.Live, res.Degenerate)
	}
	// Move the whole distribution up by a hair: live is now below the soft cut but above the hard one.
	res, _ = band(1e-9).Assess(live)
	if res.Severity != monitor.SeveritySoft {
		t.Fatalf("live just below the soft cut: %+v", res)
	}
	// Further up, below the hard cut too (cut 1 = sr + 0.05 - 0.04 = sr + 0.01).
	res, _ = band(0.05).Assess(live)
	if res.Severity != monitor.SeverityHard {
		t.Fatalf("live below the hard cut: %+v", res)
	}
	// Live equal to the hard cut: soft, not hard (strictly below).
	res, _ = band(0.04).Assess(live)
	if res.Severity != monitor.SeveritySoft || res.HardCut != sr {
		t.Fatalf("live at the hard cut: %+v", res)
	}
	// Moving the distribution down puts live comfortably above both cuts.
	res, _ = band(-1).Assess(live)
	if res.Severity != monitor.SeverityNone || res.Percentile < 0.99 {
		t.Fatalf("live well inside the band: %+v", res)
	}
}

func TestSharpeBandAssessAlarmsAreTheLowerTail(t *testing.T) {
	// A symmetric distribution: a Sharpe far above the median is no alarm.
	stats := ascending(0, 50, 101, 0.1) // -5 .. 5
	b, err := monitor.NewSharpeBand(resample.Distribution{Stats: stats}, 2, 1, 0.05, 0.01)
	if err != nil {
		t.Fatal(err)
	}
	// Soft cut is index 5 = -4.5, hard cut index 1 = -4.9.
	for _, tc := range []struct {
		live []float64
		want monitor.Severity
	}{
		{[]float64{1, 3}, monitor.SeverityNone},    // Sharpe 1.41
		{[]float64{0, 1e-6}, monitor.SeverityNone}, // tiny positive is not an alarm
	} {
		res, err := b.Assess(tc.live)
		if err != nil || res.Severity != tc.want {
			t.Fatalf("Assess(%v) = %+v, %v", tc.live, res, err)
		}
	}
	// A Sharpe of -4.7 sits between the two cuts: soft.
	// live {a, b} has Sharpe (a+b)/(sqrt2 |a-b|); a+b = -4.7*sqrt2*|a-b|. With a-b = 1: a+b = -6.646.
	a, bb := (-6.6468037+1)/2, (-6.6468037-1)/2
	res, _ := b.Assess([]float64{a, bb})
	near(t, "constructed sharpe", res.Live, -4.7, 1e-6)
	if res.Severity != monitor.SeveritySoft {
		t.Fatalf("Sharpe -4.7: %+v", res)
	}
}

func TestSharpeBandDegenerateLiveRecord(t *testing.T) {
	stats := ascending(0, 50, 101, 0.1)
	b, _ := monitor.NewSharpeBand(resample.Distribution{Stats: stats}, 3, 1, 0.05, 0.01)
	// A strategy that has not traded has no variance and no Sharpe ratio: it is
	// valued 0, as the bootstrap values such replicates, and flagged.
	res, err := b.Assess([]float64{0, 0, 0})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Degenerate || res.Live != 0 || res.Severity != monitor.SeverityNone {
		t.Fatalf("result = %+v", res)
	}
	// Valued 0 it is below a band that sits wholly above 0.
	up, _ := monitor.NewSharpeBand(resample.Distribution{Stats: ascending(5, 0, 101, 0.1)}, 3, 1, 0.05, 0.01)
	res, _ = up.Assess([]float64{0.01, 0.01, 0.01})
	if !res.Degenerate || res.Severity != monitor.SeverityHard {
		t.Fatalf("a flat record under a positive band: %+v", res)
	}
}

func TestSharpeBandRejectsBadInput(t *testing.T) {
	good := resample.Distribution{Stats: ascending(0, 50, 101, 0.1)}
	for name, call := range map[string]func() error{
		"length 1": func() error { _, e := monitor.NewSharpeBand(good, 1, 365, 0.05, 0.01); return e },
		"one replicate": func() error {
			_, e := monitor.NewSharpeBand(resample.Distribution{Stats: []float64{1}}, 5, 365, 0.05, 0.01)
			return e
		},
		"unsorted": func() error {
			_, e := monitor.NewSharpeBand(resample.Distribution{Stats: []float64{2, 1, 3}}, 5, 365, 0.05, 0.01)
			return e
		},
		"nan replicate": func() error {
			_, e := monitor.NewSharpeBand(resample.Distribution{Stats: []float64{1, nan(), 3}}, 5, 365, 0.05, 0.01)
			return e
		},
		"zero periods":    func() error { _, e := monitor.NewSharpeBand(good, 5, 0, 0.05, 0.01); return e },
		"hard above soft": func() error { _, e := monitor.NewSharpeBand(good, 5, 365, 0.01, 0.05); return e },
		"soft at half":    func() error { _, e := monitor.NewSharpeBand(good, 5, 365, 0.5, 0.01); return e },
		"zero hard":       func() error { _, e := monitor.NewSharpeBand(good, 5, 365, 0.05, 0); return e },
	} {
		if err := call(); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
	b, _ := monitor.NewSharpeBand(good, 3, 365, 0.05, 0.01)
	if _, err := b.Assess([]float64{1, 2}); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("wrong length: %v", err)
	}
	if _, err := b.Assess([]float64{1, 2, nan()}); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("non-finite: %v", err)
	}
}

func TestBootstrapSharpeBandIsSeededAndCentred(t *testing.T) {
	cfg := driftCfg()
	oos := normals(11, 600, 0.001, 0.01)
	a, err := monitor.BootstrapSharpeBand(oos, 30, cfg, 5)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := monitor.BootstrapSharpeBand(oos, 30, cfg, 5)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the same seed gave different bands")
	}
	c, _ := monitor.BootstrapSharpeBand(oos, 30, cfg, 6)
	if reflect.DeepEqual(a.Dist.Stats, c.Dist.Stats) {
		t.Fatal("different seeds gave the same band")
	}
	if a.Length != 30 || len(a.Dist.Stats) != cfg.BootstrapReplicates || a.PeriodsPerYear != 365 || a.SoftLevel != 0.05 || a.HardLevel != 0.01 {
		t.Fatalf("band = length %d, %d replicates", a.Length, len(a.Dist.Stats))
	}
	// 30-day annualised Sharpe ratios of an iid series centre on the series' own Sharpe
	// with a spread a little above sqrt(365/30) = 3.5 (the deviation is estimated
	// from 30 days, and blocks of days are drawn together).
	point := mustSharpe(t, oos, 365)
	near(t, "band centre", a.Dist.Quantile(0.5), point, 0.3)
	near(t, "band spread", a.Dist.SE(), math.Sqrt(365.0/30), 0.5)
	near(t, "point is the full-series Sharpe", a.Dist.Point, point, 1e-12)
}

func TestBootstrapSharpeBandRejectsBadInput(t *testing.T) {
	cfg := driftCfg()
	if _, err := monitor.BootstrapSharpeBand(make([]float64, 100), 30, cfg, 1); err == nil {
		t.Fatal("a constant out-of-sample series has no Sharpe ratio and must fail")
	}
	if _, err := monitor.BootstrapSharpeBand(normals(1, 100, 0, 1), 1, cfg, 1); err == nil {
		t.Fatal("a band of one day must fail")
	}
}

// ---- live Sharpe interval --------------------------------------------------------

func TestLiveSharpeInterval(t *testing.T) {
	cfg := driftCfg()
	live := normals(21, 120, 0.002, 0.01) // an annual Sharpe near 3.8
	a, err := monitor.LiveSharpeInterval(live, 0.90, cfg, 9)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := monitor.LiveSharpeInterval(live, 0.90, cfg, 9)
	if a != b {
		t.Fatal("the same seed gave different intervals")
	}
	point := mustSharpe(t, live, 365)
	near(t, "point", a.Point, point, 1e-12)
	if a.Level != 0.90 || a.Days != 120 || a.Replicates != cfg.BootstrapReplicates || a.Degenerate {
		t.Fatalf("interval = %+v", a)
	}
	if !(a.Lo < point && point < a.Hi) {
		t.Fatalf("interval [%g, %g] does not hold the point %g", a.Lo, a.Hi, point)
	}
	// Annual Sharpe error of 120 days is about sqrt(365/120) = 1.74; a 90% interval is +-1.645 of that.
	near(t, "half width", (a.Hi-a.Lo)/2, 1.645*math.Sqrt(365.0/120), 0.8)
	// A wider level gives a wider interval.
	w, _ := monitor.LiveSharpeInterval(live, 0.99, cfg, 9)
	if !(w.Lo < a.Lo && w.Hi > a.Hi) {
		t.Fatalf("99%% interval [%g, %g] does not contain the 90%% one [%g, %g]", w.Lo, w.Hi, a.Lo, a.Hi)
	}
}

func TestLiveSharpeIntervalOfARecordWithNoVariance(t *testing.T) {
	// A strategy that has not traded has no Sharpe ratio: the interval is 0 and says so.
	iv, err := monitor.LiveSharpeInterval(make([]float64, 60), 0.9, driftCfg(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !iv.Degenerate || iv.Lo != 0 || iv.Hi != 0 || iv.Point != 0 || iv.Days != 60 {
		t.Fatalf("interval = %+v", iv)
	}
}

func TestLiveSharpeIntervalRejectsBadInput(t *testing.T) {
	cfg := driftCfg()
	for name, call := range map[string]func() error{
		"level 0":    func() error { _, e := monitor.LiveSharpeInterval(normals(1, 50, 0, 1), 0, cfg, 1); return e },
		"level 1":    func() error { _, e := monitor.LiveSharpeInterval(normals(1, 50, 0, 1), 1, cfg, 1); return e },
		"level nan":  func() error { _, e := monitor.LiveSharpeInterval(normals(1, 50, 0, 1), nan(), cfg, 1); return e },
		"one return": func() error { _, e := monitor.LiveSharpeInterval([]float64{1}, 0.9, cfg, 1); return e },
		"nan return": func() error { _, e := monitor.LiveSharpeInterval([]float64{1, 2, nan()}, 0.9, cfg, 1); return e },
	} {
		if err := call(); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
	bad := cfg
	bad.CUSUMK = 0
	if _, err := monitor.LiveSharpeInterval(normals(1, 50, 0, 1), 0.9, bad, 1); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Errorf("invalid config: %v", err)
	}
}

// ---- drawdown -------------------------------------------------------------------

func TestDrawdownBandAssessByHand(t *testing.T) {
	live := []float64{0.1, -0.2} // equity 1.1 then 0.88: a drawdown of 0.2
	liveDD, err := monitor.MaxDrawdown(live)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "live drawdown", liveDD, 0.2, 1e-12)

	// 101 replicates 0.001 apart with the 95th percentile (index 95) exactly the live drawdown.
	band := func(shift float64) monitor.DrawdownBand {
		b, err := monitor.NewDrawdownBand(resample.Distribution{Stats: ascending(liveDD+shift, 95, 101, 0.001)}, 2, 0.95)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// Baseline 0.4, multiple 1.5: hard limit 0.6, far from the live drawdown.
	res, err := band(0).Assess(live, 0.4, 1.5)
	if err != nil {
		t.Fatal(err)
	}
	// Live equal to the soft cut is not above it: strict.
	if res.Severity != monitor.SeverityNone || !res.Evaluated || res.Days != 2 || res.SoftCut != liveDD {
		t.Fatalf("live at the soft cut: %+v", res)
	}
	near(t, "hard limit", res.HardLimit, 0.6, 1e-12)
	near(t, "baseline", res.Backtest, 0.4, 0)
	res, _ = band(-1e-9).Assess(live, 0.4, 1.5)
	if res.Severity != monitor.SeveritySoft {
		t.Fatalf("live just above the soft cut: %+v", res)
	}
	// The hard limit is a multiple of the baseline: 0.1 * 1.5 = 0.15 < 0.2 is hard even
	// when the band says soft or nothing.
	res, _ = band(0.5).Assess(live, 0.1, 1.5)
	if res.Severity != monitor.SeverityHard {
		t.Fatalf("live beyond the hard limit: %+v", res)
	}
	// Live exactly at the hard limit is not beyond it: a multiple of 1 on a baseline equal
	// to the live drawdown leaves the soft check to decide.
	res, _ = band(-1e-9).Assess(live, liveDD, 1)
	if res.HardLimit != liveDD || res.Severity != monitor.SeveritySoft {
		t.Fatalf("live at the hard limit: %+v", res)
	}
	res, _ = band(0.5).Assess(live, liveDD, 1)
	if res.Severity != monitor.SeverityNone {
		t.Fatalf("live at the hard limit under a high band: %+v", res)
	}
}

func TestDrawdownBandTotalLossIsAHardAlarm(t *testing.T) {
	b, err := monitor.NewDrawdownBand(resample.Distribution{Stats: ascending(0.1, 95, 101, 0.001)}, 3, 0.95)
	if err != nil {
		t.Fatal(err)
	}
	res, err := b.Assess([]float64{0.01, -1, 0.5}, 0.3, 1.5)
	if err != nil {
		t.Fatalf("a total loss must be assessed, not refused: %v", err)
	}
	if res.Live != 1 || res.Severity != monitor.SeverityHard {
		t.Fatalf("result = %+v", res)
	}
}

func TestDrawdownBandRejectsBadInput(t *testing.T) {
	good := resample.Distribution{Stats: ascending(0.2, 95, 101, 0.001)}
	for name, call := range map[string]func() error{
		"length 1": func() error { _, e := monitor.NewDrawdownBand(good, 1, 0.95); return e },
		"one replicate": func() error {
			_, e := monitor.NewDrawdownBand(resample.Distribution{Stats: []float64{0.1}}, 5, 0.95)
			return e
		},
		"unsorted": func() error {
			_, e := monitor.NewDrawdownBand(resample.Distribution{Stats: []float64{0.3, 0.1, 0.2}}, 5, 0.95)
			return e
		},
		"negative": func() error {
			_, e := monitor.NewDrawdownBand(resample.Distribution{Stats: []float64{-0.1, 0.1}}, 5, 0.95)
			return e
		},
		"above one": func() error {
			_, e := monitor.NewDrawdownBand(resample.Distribution{Stats: []float64{0.1, 1.1}}, 5, 0.95)
			return e
		},
		"nan": func() error {
			_, e := monitor.NewDrawdownBand(resample.Distribution{Stats: []float64{0.1, nan()}}, 5, 0.95)
			return e
		},
		"level 1":   func() error { _, e := monitor.NewDrawdownBand(good, 5, 1); return e },
		"level 0.4": func() error { _, e := monitor.NewDrawdownBand(good, 5, 0.4); return e },
	} {
		if err := call(); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
	b, _ := monitor.NewDrawdownBand(good, 2, 0.95)
	live := []float64{0.1, -0.2}
	for name, call := range map[string]func() error{
		"wrong length":      func() error { _, e := b.Assess([]float64{0.1}, 0.3, 1.5); return e },
		"zero baseline":     func() error { _, e := b.Assess(live, 0, 1.5); return e },
		"baseline above 1":  func() error { _, e := b.Assess(live, 1.5, 1.5); return e },
		"multiple below 1":  func() error { _, e := b.Assess(live, 0.3, 0.9); return e },
		"multiple infinite": func() error { _, e := b.Assess(live, 0.3, math.Inf(1)); return e },
		"nan return":        func() error { _, e := b.Assess([]float64{0.1, nan()}, 0.3, 1.5); return e },
	} {
		if err := call(); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
}

func TestBootstrapDrawdownBandIsSeededAndSensible(t *testing.T) {
	cfg := driftCfg()
	oos := normals(31, 500, 0.0008, 0.01)
	a, err := monitor.BootstrapDrawdownBand(oos, 60, cfg, 3)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := monitor.BootstrapDrawdownBand(oos, 60, cfg, 3)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the same seed gave different bands")
	}
	if a.Length != 60 || a.Level != 0.95 || len(a.Dist.Stats) != cfg.BootstrapReplicates {
		t.Fatalf("band = %+v", a)
	}
	// Drawdowns of 60 days at 1% a day: the median is a few percent and the 95th percentile
	// several percent more, all inside [0, 0.5].
	med, top := a.Dist.Quantile(0.5), a.Dist.Quantile(0.95)
	if !(0.01 < med && med < top && top < 0.25) {
		t.Fatalf("median %g and 95th percentile %g of 60-day drawdowns", med, top)
	}
	whole, _ := monitor.MaxDrawdown(oos)
	near(t, "point is the series' own drawdown", a.Dist.Point, whole, 1e-12)
	// A longer window can only have larger drawdowns.
	long, _ := monitor.BootstrapDrawdownBand(oos, 240, cfg, 3)
	if !(long.Dist.Quantile(0.95) > top) {
		t.Fatalf("240-day 95th percentile %g not above the 60-day %g", long.Dist.Quantile(0.95), top)
	}
}

func TestDrawdownCheckEndToEnd(t *testing.T) {
	cfg := driftCfg()
	oos := normals(31, 500, 0.0008, 0.01)
	base, _ := monitor.MaxDrawdown(oos)
	// Thirty days at -1.5% a day: a drawdown of 1 - 0.985^30 = 0.365, far beyond the bootstrap
	// band and beyond 1.5 times the baseline (0.15 to 0.3).
	crash := make([]float64, 30)
	for i := range crash {
		crash[i] = -0.015
	}
	res, err := monitor.DrawdownCheck(oos, oos, crash, cfg, 7)
	if err != nil {
		t.Fatal(err)
	}
	near(t, "live drawdown", res.Live, 1-math.Pow(0.985, 30), 1e-12)
	near(t, "baseline", res.Backtest, base, 1e-12)
	near(t, "hard limit", res.HardLimit, 1.5*base, 1e-12)
	if res.Severity != monitor.SeverityHard && res.Severity != monitor.SeveritySoft {
		t.Fatalf("a 36%% drawdown in 30 days raised no alarm: %+v", res)
	}
	if res.Live <= res.SoftCut {
		t.Fatalf("live drawdown %g not beyond the soft cut %g", res.Live, res.SoftCut)
	}
	// Quiet days: no alarm.
	calm := normals(32, 30, 0.0008, 0.01)
	res, _ = monitor.DrawdownCheck(oos, oos, calm, cfg, 7)
	if res.Severity != monitor.SeverityNone {
		t.Fatalf("calm record: %+v", res)
	}
	// Bad inputs.
	if _, err := monitor.DrawdownCheck(oos, oos, []float64{0.1}, cfg, 7); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("one live day: %v", err)
	}
	flat := make([]float64, 100)
	for i := range flat {
		flat[i] = 0.001
	}
	if _, err := monitor.DrawdownCheck(oos, flat, calm, cfg, 7); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("a baseline with no drawdown: %v", err)
	}
}

// ---- Drift ----------------------------------------------------------------------

func driftInput(seed uint64, live []float64) monitor.DriftInput {
	oos := normals(seed, 500, 0.001, 0.01)
	return monitor.DriftInput{OOS: oos, Baseline: oos, Live: live, Seed: 17}
}

func TestDriftOfALiveRecordLikeTheEvaluation(t *testing.T) {
	in := driftInput(41, nil)
	in.Live = in.OOS[200:230] // a stretch of the reference itself
	rep, err := monitor.Drift(in, driftCfg())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Alarmed() || len(rep.Alarms) != 0 || rep.Alarms == nil || !rep.FullyEvaluated() || rep.Days != 30 {
		t.Fatalf("report = %+v", rep)
	}
	if len(rep.Hard()) != 0 || len(rep.Soft()) != 0 {
		t.Fatalf("hard %v soft %v", rep.Hard(), rep.Soft())
	}
	if !rep.Sharpe.Evaluated || !rep.Drawdown.Evaluated || !rep.Volatility.Evaluated || !rep.CUSUM.Evaluated {
		t.Fatalf("not every check ran: %+v", rep)
	}
	// The CUSUM is standardised with the out-of-sample moments.
	near(t, "cusum mean", rep.CUSUM.Mean, 0.001, 0.002)
	near(t, "cusum sd", rep.CUSUM.SD, 0.01, 0.001)
}

func TestDriftIsSeededAndDeterministic(t *testing.T) {
	in := driftInput(41, nil)
	in.Live = normals(42, 40, 0.001, 0.01)
	a, err := monitor.Drift(in, driftCfg())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := monitor.Drift(in, driftCfg())
	if !reflect.DeepEqual(a, b) {
		t.Fatal("two runs of the same input differ")
	}
	in.Seed++
	c, _ := monitor.Drift(in, driftCfg())
	if a.Sharpe.SoftCut == c.Sharpe.SoftCut {
		t.Fatal("the seed has no effect on the Sharpe band")
	}
}

func TestDriftOfACollapse(t *testing.T) {
	in := driftInput(41, nil)
	// Thirty days at -1.5% a day with the usual 1% spread: 1.6 standard deviations
	// below the mean, so the CUSUM gains about 1.5 a day and passes 25 near day 17.
	in.Live = normals(43, 30, -0.015, 0.01)
	rep, err := monitor.Drift(in, driftCfg())
	if err != nil {
		t.Fatal(err)
	}
	codes := map[monitor.Code]monitor.Severity{}
	for _, a := range rep.Alarms {
		codes[a.Code] = a.Severity
	}
	if codes[monitor.CodeDriftSharpeBelowBand] != monitor.SeverityHard {
		t.Fatalf("no hard Sharpe alarm: %+v", rep.Alarms)
	}
	if codes[monitor.CodeDriftCUSUM] != monitor.SeverityHard {
		t.Fatalf("no CUSUM alarm: %+v", rep.Alarms)
	}
	if !rep.CUSUM.Alarmed || rep.CUSUM.AlarmDay < 12 || rep.CUSUM.AlarmDay > 25 {
		t.Fatalf("CUSUM alarm day %d", rep.CUSUM.AlarmDay)
	}
	if len(rep.Hard()) < 2 || !rep.Alarmed() {
		t.Fatalf("hard alarms: %+v", rep.Hard())
	}
	// Alarms come in the fixed order Sharpe, CUSUM, drawdown, volatility.
	order := map[monitor.Check]int{monitor.CheckSharpeBand: 0, monitor.CheckCUSUM: 1, monitor.CheckDrawdown: 2, monitor.CheckVolatility: 3}
	for i := 1; i < len(rep.Alarms); i++ {
		if order[rep.Alarms[i-1].Check] >= order[rep.Alarms[i].Check] {
			t.Fatalf("alarms out of order: %+v", rep.Alarms)
		}
	}
	// An alarm renders as a reason with its requirement stated.
	for _, a := range rep.Alarms {
		r := a.Reason(monitor.IDG6)
		if r.Gate != monitor.IDG6 || r.Code != a.Code || r.Metric != a.Metric || r.Op != a.Op || r.Threshold != a.Threshold || r.Observed != a.Observed ||
			r.Detail != string(a.Severity)+" alarm" {
			t.Fatalf("reason %+v from alarm %+v", r, a)
		}
	}
}

func TestDriftBelowMinimumDaysRunsOnlyTheCUSUM(t *testing.T) {
	in := driftInput(41, nil)
	in.Live = normals(44, 13, 0.001, 0.01) // MinDays is 14
	rep, err := monitor.Drift(in, driftCfg())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Sharpe.Evaluated || rep.Drawdown.Evaluated || rep.Volatility.Evaluated || !rep.CUSUM.Evaluated || rep.FullyEvaluated() {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Days != 13 || rep.Sharpe.Days != 13 {
		t.Fatalf("days = %d, %d", rep.Days, rep.Sharpe.Days)
	}
	in.Live = in.Live[:0]
	rep, err = monitor.Drift(in, driftCfg())
	if err != nil || rep.CUSUM.Evaluated || rep.Days != 0 || rep.Alarmed() {
		t.Fatalf("no live days: %+v, %v", rep, err)
	}
	// At the minimum everything runs.
	in.Live = normals(44, 14, 0.001, 0.01)
	rep, err = monitor.Drift(in, driftCfg())
	if err != nil || !rep.FullyEvaluated() {
		t.Fatalf("14 days: %+v, %v", rep, err)
	}
}

func TestDriftRejectsBadInput(t *testing.T) {
	cfg := driftCfg()
	good := driftInput(41, normals(45, 20, 0.001, 0.01))
	if _, err := monitor.Drift(good, cfg); err != nil {
		t.Fatal(err)
	}
	mutate := func(f func(*monitor.DriftInput)) error {
		in := good
		in.OOS, in.Baseline, in.Live = append([]float64(nil), good.OOS...), append([]float64(nil), good.Baseline...), append([]float64(nil), good.Live...)
		f(&in)
		_, err := monitor.Drift(in, cfg)
		return err
	}
	for name, f := range map[string]func(*monitor.DriftInput){
		"short out-of-sample": func(in *monitor.DriftInput) { in.OOS = in.OOS[:364] },
		"short baseline":      func(in *monitor.DriftInput) { in.Baseline = in.Baseline[:364] },
		"nan out-of-sample":   func(in *monitor.DriftInput) { in.OOS[3] = nan() },
		"nan baseline":        func(in *monitor.DriftInput) { in.Baseline[3] = nan() },
		"nan live":            func(in *monitor.DriftInput) { in.Live[3] = nan() },
		"flat out-of-sample": func(in *monitor.DriftInput) {
			for i := range in.OOS {
				in.OOS[i] = 0.001
			}
		},
		"baseline without drawdown": func(in *monitor.DriftInput) {
			for i := range in.Baseline {
				in.Baseline[i] = 0.001
			}
		},
	} {
		if err := mutate(f); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v, want ErrInvalidInput", name, err)
		}
	}
	bad := cfg
	bad.BootstrapReplicates = 10
	if _, err := monitor.Drift(good, bad); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Errorf("invalid config: %v", err)
	}
	// The reference minimum is the configured one, not a constant.
	short := cfg
	short.MinReferenceDays = 100
	in := good
	in.OOS, in.Baseline = good.OOS[:200], good.Baseline[:200]
	if _, err := monitor.Drift(in, short); err != nil {
		t.Errorf("200 reference days with a minimum of 100: %v", err)
	}
	if _, err := monitor.Drift(in, cfg); !errors.Is(err, monitor.ErrInvalidInput) {
		t.Errorf("200 reference days with the default minimum: %v", err)
	}
}

func TestDriftTotalLossIsAHardAlarmNotAnError(t *testing.T) {
	in := driftInput(41, nil)
	live := normals(46, 20, 0.001, 0.01)
	live[10] = -1 // the account is wiped out
	in.Live = live
	rep, err := monitor.Drift(in, driftCfg())
	if err != nil {
		t.Fatalf("a total loss must raise an alarm, not an error: %v", err)
	}
	if rep.Drawdown.Live != 1 || rep.Drawdown.Severity != monitor.SeverityHard {
		t.Fatalf("drawdown = %+v", rep.Drawdown)
	}
}
