package monitor_test

import (
	"math"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// moments returns the mean and sample deviation of xs.
func moments(xs []float64) (mean, sd float64) {
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	var ss float64
	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}
	return mean, math.Sqrt(ss / float64(len(xs)-1))
}

// A mean fall halfway through the record is detected, and in the expected
// time. The detection delay of a CUSUM that has been running for 300 days is
// at most its zero-start ARL1 (Siegmund's figure), because the statistic is
// already part of the way to h when the fall starts; runs that alarmed
// before the fall are false alarms and are counted apart.
func TestSimCUSUMDetectsAShiftHalfwayThrough(t *testing.T) {
	t.Parallel()
	const (
		runs  = 800
		pre   = 300
		post  = 1200
		shift = 0.3
	)
	d := driftCfg()
	arl1, err := monitor.SiegmundARL(d.CUSUMK, d.CUSUMH, shift)
	if err != nil {
		t.Fatal(err)
	}
	rng := resample.NewSource(55)
	z := make([]float64, pre+post)
	var delays []float64
	early, missed := 0, 0
	for r := 0; r < runs; r++ {
		for i := range z {
			z[i] = rng.NormFloat64()
			if i >= pre {
				z[i] -= shift
			}
		}
		res, err := monitor.CUSUM(z, 0, 1, d.CUSUMK, d.CUSUMH)
		if err != nil {
			t.Fatal(err)
		}
		switch {
		case !res.Alarmed:
			missed++
		case res.AlarmDay <= pre:
			early++
		default:
			delays = append(delays, float64(res.AlarmDay-pre))
		}
	}
	mean, se := meanSE(delays)
	t.Logf("shift %.2f sd: zero-start ARL1 %.1f; mean delay %.1f (se %.1f) over %d runs; %d false alarms before the shift, %d missed", shift, arl1, mean, se, len(delays), early, missed)
	if missed != 0 {
		t.Errorf("%d of %d runs never detected a fall that lasted %d days", missed, runs, post)
	}
	// About 2% of runs raise a false alarm in the first 300 days.
	if p := float64(early) / runs; p > 0.05 {
		t.Errorf("false alarms before the shift: %.3f of runs, want about 0.02", p)
	}
	if mean > arl1+3.5*se {
		t.Errorf("mean delay %.1f exceeds the zero-start ARL1 %.1f", mean, arl1)
	}
	if mean < 0.4*arl1 {
		t.Errorf("mean delay %.1f is implausibly short against ARL1 %.1f", mean, arl1)
	}
}

// Drift end to end: a reference of two years, a live record that follows it
// for 100 days and then falls by half a standard deviation a day.
func TestSimDriftReportsTheAlarmDayOfAMeanShift(t *testing.T) {
	t.Parallel()
	oos := normals(61, 730, 0.0008, 0.01)
	live := append(normals(62, 100, 0.0008, 0.01), normals(63, 200, 0.0008-0.005, 0.01)...)
	rep, err := monitor.Drift(monitor.DriftInput{OOS: oos, Baseline: oos, Live: live, Seed: 3}, driftCfg())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.CUSUM.Alarmed {
		t.Fatalf("no CUSUM alarm: %+v", rep.CUSUM)
	}
	d := driftCfg()
	arl1, _ := monitor.SiegmundARL(d.CUSUMK, d.CUSUMH, 0.5)
	delay := rep.CUSUM.AlarmDay - 100
	t.Logf("alarm on day %d, %d days after the shift (ARL1 %.0f)", rep.CUSUM.AlarmDay, delay, arl1)
	if delay <= 0 || float64(delay) > 3*arl1 {
		t.Errorf("alarm day %d is not within 3 ARL1 (%.0f days) of the shift on day 100", rep.CUSUM.AlarmDay, arl1)
	}
	var found bool
	for _, a := range rep.Hard() {
		if a.Code == monitor.CodeDriftCUSUM && a.Day == rep.CUSUM.AlarmDay && a.Check == monitor.CheckCUSUM {
			found = true
		}
	}
	if !found {
		t.Errorf("the CUSUM alarm is not among the hard alarms: %+v", rep.Alarms)
	}
}

// The standardisation uses the reference mean and deviation, which are
// estimated. Their error adds to the false-alarm rate, more so the shorter the
// reference; this is the reason for min_reference_days. The figures are the
// chance of any alarm in a year from a fresh start.
func TestSimShortReferenceInflatesCUSUMFalseAlarms(t *testing.T) {
	t.Parallel()
	const mu, sigma, days, runs = 0.0008, 0.01, 365, 4000
	d := driftCfg()
	rate := func(seed uint64, reference int) (p, se float64) {
		rng := resample.NewSource(seed)
		alarms := 0
		for r := 0; r < runs; r++ {
			m, s := mu, sigma
			if reference > 0 {
				oos := make([]float64, reference)
				for i := range oos {
					oos[i] = mu + sigma*rng.NormFloat64()
				}
				m, s = moments(oos)
			}
			live := make([]float64, days)
			for i := range live {
				live[i] = mu + sigma*rng.NormFloat64()
			}
			res, err := monitor.CUSUM(live, m, s, d.CUSUMK, d.CUSUMH)
			if err != nil {
				t.Fatal(err)
			}
			if res.Alarmed {
				alarms++
			}
		}
		p = float64(alarms) / runs
		return p, math.Sqrt(p * (1 - p) / runs)
	}
	known, kse := rate(71, 0)
	r250, se250 := rate(72, 250)
	r365, se365 := rate(73, d.MinReferenceDays)
	r730, se730 := rate(74, 730)
	t.Logf("P(alarm in %d days): known moments %.4f, reference 250 days %.4f, %d days %.4f, 730 days %.4f (se %.4f %.4f %.4f %.4f)",
		days, known, r250, d.MinReferenceDays, r365, r730, kse, se250, se365, se730)
	if !(r250 > r730 && r730 > known) {
		t.Errorf("false-alarm probability does not fall with the length of the reference: %.4f %.4f %.4f", r250, r730, known)
	}
	if r250 < 2*known {
		t.Errorf("a 250-day reference gives %.4f, not at least twice the known-moments %.4f", r250, known)
	}
	// The default minimum reference keeps the first-year chance under 8.5%.
	if r365 > 0.085 {
		t.Errorf("a %d-day reference gives a first-year false-alarm probability of %.4f", d.MinReferenceDays, r365)
	}
}

// Serially correlated daily returns raise the CUSUM's false-alarm rate, which
// Siegmund's independent-normal figure does not know about. The test pins the
// direction and the size quoted in ADR 0008 for a first-order autocorrelation
// of 0.1.
func TestSimSerialCorrelationRaisesCUSUMFalseAlarms(t *testing.T) {
	t.Parallel()
	const phi, days, runs = 0.1, 365, 4000
	d := driftCfg()
	rng := resample.NewSource(81)
	z := make([]float64, days)
	alarms := 0
	for r := 0; r < runs; r++ {
		prev := 0.0
		for i := range z {
			// Unit-variance AR(1): the marginal distribution is the same as the independent case.
			prev = phi*prev + math.Sqrt(1-phi*phi)*rng.NormFloat64()
			z[i] = prev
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
	t.Logf("P(alarm in %d days) with autocorrelation %.1f: %.4f (independent: 0.026)", days, phi, p)
	if p < 0.045 {
		t.Errorf("autocorrelation %.1f gave a first-year false-alarm probability of %.4f, not clearly above the independent 0.026", phi, p)
	}
}
