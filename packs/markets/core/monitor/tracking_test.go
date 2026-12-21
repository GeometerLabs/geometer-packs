package monitor_test

import (
	"errors"
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

func trackingCfg() monitor.TrackingConfig { return monitor.DefaultThresholds().Tracking }

func track(t *testing.T, in monitor.TrackingInput, cfg monitor.TrackingConfig) monitor.TrackingReport {
	t.Helper()
	rep, err := monitor.Track(in, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func seq(from, to float64) []float64 {
	var out []float64
	for x := from; x <= to; x++ {
		out = append(out, x)
	}
	return out
}

func TestConformalQuantile(t *testing.T) {
	scores := seq(1, 9) // nine scores; signs do not matter
	scores[3] = -scores[3]
	for _, c := range []struct {
		level   float64
		want    float64
		bounded bool
	}{
		{0.5, 5, true},   // ceil(0.5 x 10) = 5th smallest
		{0.2, 8, true},   // ceil(0.8 x 10) = 8
		{0.1, 9, true},   // ceil(0.9 x 10) = 9: the largest
		{0.05, 0, false}, // ceil(0.95 x 10) = 10 > 9: no upper end
		{0, 0, false},
		{-0.2, 0, false},
		{1, -1, true}, // the empty band
		{1.3, -1, true},
		{0.99999, 1, true}, // rank rounds up to at least 1
	} {
		got, bounded := monitor.ConformalQuantile(scores, c.level)
		if bounded != c.bounded || (bounded && got != c.want) {
			t.Errorf("level %g: %g %v, want %g %v", c.level, got, bounded, c.want, c.bounded)
		}
	}
}

// A band worked by hand: reference residuals 1 to 30 (so 30 scores), level
// 0.9: the band's half width is the ceil(0.9 x 31) = 28th score, 28. A live
// residual of -28 is inside (inclusive); 29 is outside, and joins the
// calibration, which drops the oldest beyond calibration_days.
func TestConformalBandByHand(t *testing.T) {
	cfg := trackingCfg()
	cfg.CalibrationDays, cfg.MinCalibrationDays = 30, 30
	rep := track(t, monitor.TrackingInput{Live: []float64{-28, 29, 0}, Expected: []float64{0, 0, 0}, Reference: seq(1, 30)}, cfg)
	b := rep.PnL
	if b.Judged != 3 || b.Calibrating != 0 || b.Misses != 1 || b.Unbounded != 0 {
		t.Fatalf("band = %+v", b)
	}
	d := b.PerDays
	alpha := 1 - cfg.Level
	if d[0].State != monitor.BandInside || d[0].HalfWidth != 28 || d[0].Level != alpha {
		t.Fatalf("day 1 = %+v", d[0])
	}
	// After a hit the level rises by gamma x alpha; after a miss it falls by gamma x (1 - alpha).
	l2 := alpha + cfg.Gamma*alpha
	near(t, "level on day 2", d[1].Level, l2, 1e-15)
	if d[1].State != monitor.BandOutside {
		t.Fatalf("day 2 = %+v", d[1])
	}
	// Day 2's calibration is 2..30 and |-28|: still 30 scores, rank ceil((1 - l2) x 31) = 28.
	if d[1].HalfWidth != 28 {
		t.Fatalf("day 2 half width %g", d[1].HalfWidth)
	}
	near(t, "level on day 3", d[2].Level, l2-cfg.Gamma*(1-alpha), 1e-15)
	near(t, "final level", b.FinalLevel, l2-cfg.Gamma*(1-alpha)+cfg.Gamma*alpha, 1e-15)
	near(t, "rms", b.RMS, math.Sqrt(9455.0/30), 1e-12) // sum of squares 1..30 = 9455
	if b.WindowJudged != 3 || b.WindowMisses != 1 || b.Alarmed {
		t.Fatalf("window = %+v", b)
	}
}

func TestBandCalibratesOnTheFirstLiveDaysWithoutAReference(t *testing.T) {
	cfg := trackingCfg()
	live := normals(6, 100, 0, 1)
	rep := track(t, monitor.TrackingInput{Live: live, Expected: make([]float64, 100)}, cfg)
	if rep.PnL.Calibrating != cfg.MinCalibrationDays || rep.PnL.Judged != 100-cfg.MinCalibrationDays {
		t.Fatalf("band = calibrating %d, judged %d", rep.PnL.Calibrating, rep.PnL.Judged)
	}
	for i, d := range rep.PnL.PerDays {
		if (i < cfg.MinCalibrationDays) != (d.State == monitor.BandCalibrating) {
			t.Fatalf("day %d state %s", i+1, d.State)
		}
	}
	// The slippage band with no days is not evaluated, and nothing alarms.
	if rep.Slippage.Evaluated || rep.Slippage.Days != 0 || len(rep.Alarms) != 0 {
		t.Fatalf("slippage = %+v, alarms %+v", rep.Slippage, rep.Alarms)
	}
	// The CUSUM runs on the judged days only.
	if !rep.CUSUM.Evaluated || rep.CUSUM.Days != rep.PnL.Judged {
		t.Fatalf("cusum = %+v", rep.CUSUM)
	}
}

// Gibbs and Candès (2021), Proposition 4.1: whatever the residuals, the
// adaptive band's miss rate over T days is within (max(alpha, 1 - alpha) +
// gamma) / (gamma T) of alpha. Tried on residuals whose scale jumps fivefold
// and back, which a fixed band would get badly wrong.
func TestAdaptiveBandKeepsItsLongRunMissRateWhateverHappens(t *testing.T) {
	cfg := trackingCfg()
	cfg.Gamma = 0.02
	rng := resample.NewSource(8)
	var live []float64
	for _, seg := range []struct {
		n     int
		scale float64
	}{{400, 1}, {600, 5}, {400, 0.2}, {600, 1}} {
		for i := 0; i < seg.n; i++ {
			live = append(live, seg.scale*rng.NormFloat64())
		}
	}
	rep := track(t, monitor.TrackingInput{Live: live, Expected: make([]float64, len(live)), Reference: normals(9, 250, 0, 1)}, cfg)
	outside := 0
	for _, d := range rep.PnL.PerDays {
		if d.State == monitor.BandOutside {
			outside++
		}
	}
	alpha := 1 - cfg.Level
	T := float64(rep.PnL.Judged)
	bound := (math.Max(alpha, 1-alpha) + cfg.Gamma) / (cfg.Gamma * T)
	rate := float64(outside) / T
	t.Logf("miss rate %.4f over %.0f days, target %.2f, bound %.4f; final level %.4f", rate, T, alpha, bound, rep.PnL.FinalLevel)
	if math.Abs(rate-alpha) > bound {
		t.Fatalf("miss rate %.4f is further than %.4f from %.2f", rate, bound, alpha)
	}
}

func TestTrackRefusesBadInput(t *testing.T) {
	cfg := trackingCfg()
	for name, in := range map[string]monitor.TrackingInput{
		"lengths differ":    {Live: []float64{1, 2}, Expected: []float64{1}},
		"nan live":          {Live: []float64{math.NaN()}, Expected: []float64{0}},
		"inf reference":     {Live: []float64{0}, Expected: []float64{0}, Reference: []float64{math.Inf(1)}},
		"nan slippage":      {SlippageExcess: []float64{math.NaN()}},
		"nan slippage refs": {SlippageReference: []float64{math.NaN()}},
	} {
		if _, err := monitor.Track(in, cfg); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v", name, err)
		}
	}
	bad := cfg
	bad.Level = 1
	if _, err := monitor.Track(monitor.TrackingInput{}, bad); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Fatalf("bad config: %v", err)
	}
}

// The three alarms, each soft, in a fixed order, and only on a full window.
func TestTrackingAlarms(t *testing.T) {
	cfg := trackingCfg()
	ref := normals(11, 250, 0, 1)
	// 56 live days of which the last 20 run 4 deviations below expectation: the band
	// misses them all, and the CUSUM sees the shortfall.
	live := normals(12, 56, 0, 1)
	for i := 36; i < 56; i++ {
		live[i] -= 4
	}
	slip := normals(13, 56, 0, 1)
	for i := 30; i < 56; i++ {
		slip[i] *= 6
	}
	rep := track(t, monitor.TrackingInput{Live: live, Expected: make([]float64, 56), Reference: ref, SlippageExcess: slip, SlippageReference: ref}, cfg)
	codes := []monitor.Code{}
	for _, a := range rep.Alarms {
		if a.Severity != monitor.SeveritySoft {
			t.Fatalf("alarm %+v is not soft", a)
		}
		codes = append(codes, a.Code)
	}
	want := []monitor.Code{monitor.CodeTrackingPnLOutsideBand, monitor.CodeTrackingSlippageOutsideBand, monitor.CodeTrackingCUSUM}
	if len(codes) != 3 || codes[0] != want[0] || codes[1] != want[1] || codes[2] != want[2] {
		t.Fatalf("alarms = %+v", rep.Alarms)
	}
	if a := rep.Alarms[0]; a.Observed != float64(rep.PnL.WindowMisses) || a.Threshold != 13 || a.Op != monitor.OpAtMost {
		t.Fatalf("band alarm = %+v", a)
	}
	if a := rep.Alarms[2]; a.Day <= 36 || a.Day > 56 || a.Day != rep.CUSUM.AlarmDay {
		t.Fatalf("cusum alarm = %+v (cusum %+v)", a, rep.CUSUM)
	}
	// The same misses in a window that is not yet full do not alarm.
	rep = track(t, monitor.TrackingInput{Live: live[20:], Expected: make([]float64, 36), Reference: ref}, cfg)
	if rep.PnL.Alarmed || rep.PnL.WindowJudged != 36 || rep.PnL.WindowMisses <= rep.PnL.MissBound {
		t.Fatalf("a short window: %+v", rep.PnL)
	}
}

// ---- simulations ------------------------------------------------------------------

// windowAlarmEver reports whether any full trailing window of a band's judged
// days held more misses than bound: the band looked at every day.
func windowAlarmEver(b monitor.BandReport, window, bound int) bool {
	var misses []bool
	for _, d := range b.PerDays {
		if d.State == monitor.BandCalibrating {
			continue
		}
		misses = append(misses, d.State != monitor.BandInside)
		if len(misses) < window {
			continue
		}
		k := 0
		for _, m := range misses[len(misses)-window:] {
			if m {
				k++
			}
		}
		if k > bound {
			return true
		}
	}
	return false
}

// A version that tracks as it did on paper rarely alarms, though it is
// looked at every day: over a year of daily looks the band alarms about one
// time in a hundred and the CUSUM a few times in a hundred (more with a short
// reference, whose scale is estimated from fewer days).
func TestSimTrackingFalseAlarmsOverAYearOfDailyLooks(t *testing.T) {
	t.Parallel()
	cfg := trackingCfg()
	bound := monitor.BinomialMissBound(cfg.WindowDays, 1-cfg.Level, cfg.MissSignificance)
	const runs, days = 800, 365
	for i, refN := range []int{30, 250} {
		rng := resample.NewSource(uint64(3100 + i))
		band, cusum := 0, 0
		var miss float64
		for r := 0; r < runs; r++ {
			ref := make([]float64, refN)
			for k := range ref {
				ref[k] = rng.NormFloat64()
			}
			live := make([]float64, days)
			for k := range live {
				live[k] = rng.NormFloat64()
			}
			rep := track(t, monitor.TrackingInput{Live: live, Expected: make([]float64, days), Reference: ref}, cfg)
			miss += rep.PnL.MissRate
			if windowAlarmEver(rep.PnL, cfg.WindowDays, bound) {
				band++
			}
			if rep.CUSUM.Alarmed {
				cusum++
			}
		}
		pb, pc := float64(band)/runs, float64(cusum)/runs
		t.Logf("reference of %d days: miss rate %.4f; P(band alarm in a year of daily looks) %.4f, P(CUSUM alarm) %.4f", refN, miss/runs, pb, pc)
		if pb > 0.03 || pc > 0.1 {
			t.Errorf("reference %d: band %.4f, CUSUM %.4f", refN, pb, pc)
		}
	}
}

// And it sees a version that stopped tracking: residuals twice as wide as on
// paper are caught by the band within the eight-week window, and a shortfall
// of one standard deviation a day by the CUSUM within weeks.
func TestSimTrackingSeesAVersionThatStoppedTracking(t *testing.T) {
	t.Parallel()
	cfg := trackingCfg()
	const runs = 500
	rng := resample.NewSource(3201)
	band, cusum := 0, 0
	var delay float64
	for r := 0; r < runs; r++ {
		ref := make([]float64, 250)
		for k := range ref {
			ref[k] = rng.NormFloat64()
		}
		wide, short := make([]float64, cfg.WindowDays), make([]float64, cfg.WindowDays)
		for k := range wide {
			wide[k] = 2 * rng.NormFloat64()
			short[k] = rng.NormFloat64() - 1
		}
		if track(t, monitor.TrackingInput{Live: wide, Expected: make([]float64, len(wide)), Reference: ref}, cfg).PnL.Alarmed {
			band++
		}
		rep := track(t, monitor.TrackingInput{Live: short, Expected: make([]float64, len(short)), Reference: ref}, cfg)
		if rep.CUSUM.Alarmed {
			cusum++
			delay += float64(rep.CUSUM.AlarmDay)
		}
	}
	pb, pc := float64(band)/runs, float64(cusum)/runs
	t.Logf("residuals twice as wide: band alarm at %d days %.3f; shortfall of 1 sd: CUSUM alarm %.3f, mean day %.1f", cfg.WindowDays, pb, pc, delay/math.Max(1, float64(cusum)))
	if pb < 0.8 || pc < 0.95 {
		t.Errorf("band %.3f, CUSUM %.3f", pb, pc)
	}
}
