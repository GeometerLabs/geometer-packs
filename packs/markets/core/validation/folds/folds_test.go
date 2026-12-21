package folds_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/folds"
	"github.com/GeometerLabs/markets/core/validation/internal/prng"
)

var epoch = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

func day(n int) time.Time { return epoch.AddDate(0, 0, n) }

const oneDay = 24 * time.Hour

// dailyObs is n observations at day 0..n-1 with no explicit label end.
func dailyObs(n int) []folds.Observation {
	times := make([]time.Time, n)
	for i := range times {
		times[i] = day(i)
	}
	return folds.FromTimes(times)
}

func ints(lo, hi int) []int {
	var out []int
	for i := lo; i <= hi; i++ {
		out = append(out, i)
	}
	return out
}

func mustWF(t *testing.T, obs []folds.Observation, cfg folds.WalkForwardConfig) []folds.Fold {
	t.Helper()
	f, err := folds.WalkForward(obs, cfg)
	if err != nil {
		t.Fatalf("WalkForward: %v", err)
	}
	return f
}

// ---- hand-computed walk-forward geometry -------------------------------------

// 20 daily observations (days 0..19) with a 2-day holding period (Purge 2d). The
// first test window starts at day 0 + TrainLen = day 10.
//
//	fold 0: test days 10..12; a training label [d, d+2d] must end strictly before
//	        day 10, so d+2 < 10: days 0..7 train, days 8 and 9 are purged.
//	fold 1: test days 13..15; d+2 < 13: days 0..10 train; days 11, 12 purged.
//	fold 2: test days 16..18; d+2 < 16: days 0..13 train; days 14, 15 purged.
//	fold 3 would test days 19..21 and does not fit before the sample end.
func TestWalkForwardExpandingHandComputed(t *testing.T) {
	got := mustWF(t, dailyObs(20), folds.WalkForwardConfig{
		Mode: folds.Expanding, TrainLen: 10 * oneDay, TestLen: 3 * oneDay, Purge: 2 * oneDay,
	})
	want := []struct{ train, test, purged []int }{
		{ints(0, 7), ints(10, 12), ints(8, 9)},
		{ints(0, 10), ints(13, 15), ints(11, 12)},
		{ints(0, 13), ints(16, 18), ints(14, 15)},
	}
	if len(got) != len(want) {
		t.Fatalf("%d folds, want %d", len(got), len(want))
	}
	for k, w := range want {
		f := got[k]
		if f.Index != k || !slices.Equal(f.Train, w.train) || !slices.Equal(f.Test, w.test) || !slices.Equal(f.Purged, w.purged) {
			t.Fatalf("fold %d = %+v, want train %v test %v purged %v", k, f, w.train, w.test, w.purged)
		}
		if !f.TestStart.Equal(day(10+3*k)) || !f.TestEnd.Equal(day(13+3*k)) || !f.TrainStart.Equal(day(0)) {
			t.Fatalf("fold %d windows: %v %v %v", k, f.TrainStart, f.TestStart, f.TestEnd)
		}
	}
}

func TestWalkForwardRollingHandComputed(t *testing.T) {
	// Rolling window of 6 days: fold 1 (test from day 13) trains only on days
	// >= 7, then purges labels reaching day 13 (days 11, 12).
	got := mustWF(t, dailyObs(20), folds.WalkForwardConfig{
		Mode: folds.Rolling, TrainLen: 6 * oneDay, TestLen: 3 * oneDay, Purge: 2 * oneDay,
	})
	// First test window starts at day 6: test days 6..8; train days 0..3
	// (d+2 < 6), purged days 4, 5.
	f0 := got[0]
	if !slices.Equal(f0.Test, ints(6, 8)) || !slices.Equal(f0.Train, ints(0, 3)) || !slices.Equal(f0.Purged, ints(4, 5)) {
		t.Fatalf("fold 0 = %+v", f0)
	}
	// Fold 2: test days 12..14; window starts day 6; train days 6..9, purged 10, 11.
	f2 := got[2]
	if !slices.Equal(f2.Test, ints(12, 14)) || !slices.Equal(f2.Train, ints(6, 9)) || !slices.Equal(f2.Purged, ints(10, 11)) || !f2.TrainStart.Equal(day(6)) {
		t.Fatalf("fold 2 = %+v", f2)
	}
	for _, f := range got {
		for _, i := range f.Train {
			if day(i).Before(f.TrainStart) {
				t.Fatalf("fold %d trains on %d before its window start", f.Index, i)
			}
		}
	}
}

func TestWalkForwardEmbargoWidensTheGap(t *testing.T) {
	// Purge 2d + Embargo 1d: retained iff d+2+1 < 10, so days 0..6 train and
	// days 7, 8, 9 are purged.
	got := mustWF(t, dailyObs(20), folds.WalkForwardConfig{
		Mode: folds.Expanding, TrainLen: 10 * oneDay, TestLen: 3 * oneDay, Purge: 2 * oneDay, Embargo: oneDay,
	})
	if f := got[0]; !slices.Equal(f.Train, ints(0, 6)) || !slices.Equal(f.Purged, ints(7, 9)) {
		t.Fatalf("fold 0 = %+v", f)
	}
}

func TestWalkForwardEndAndHoldout(t *testing.T) {
	// End = day 20 (the exclusive end of the last bar) lets a 4-day test window
	// cover days 16..19; without End the last window would stop at day 19+1ns.
	cfg := folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 8 * oneDay, TestLen: 4 * oneDay, End: day(20)}
	got := mustWF(t, dailyObs(20), cfg)
	if len(got) != 3 || !slices.Equal(got[2].Test, ints(16, 19)) {
		t.Fatalf("with End: %d folds, last %+v", len(got), got[len(got)-1])
	}
	cfg.End = time.Time{}
	if got := mustWF(t, dailyObs(20), cfg); len(got) != 2 {
		t.Fatalf("without End: %d folds, want 2 (the last window does not fit)", len(got))
	}
	// A holdout: observations at or after End are ignored everywhere.
	cfg.End = day(16)
	for _, f := range mustWF(t, dailyObs(20), cfg) {
		for _, set := range [][]int{f.Train, f.Test, f.Purged} {
			for _, i := range set {
				if i >= 16 {
					t.Fatalf("fold %d uses holdout observation %d", f.Index, i)
				}
			}
		}
	}
}

// Purging uses the real label interval, not the decision time. Two observations
// decided on day 4 differ only in how long their label runs; with the test
// window starting on day 10 the one whose label ends on day 9 is kept and the
// one whose label ends on day 10 (touching the window) is purged.
func TestWalkForwardPurgesByLabelIntervalNotDecisionTime(t *testing.T) {
	obs := dailyObs(20)
	obs = append(obs[:5], append([]folds.Observation{{At: day(4), End: day(4).Add(5 * oneDay)}, {At: day(4), End: day(4).Add(6 * oneDay)}}, obs[5:]...)...)
	// Sorted: 0,1,2,3,4,(extra day4 x2 at indices 5 and 6),5,...
	// Rebuild: indices 0-4 days 0-4, 5: day4 ends day9, 6: day4 ends day10, 7..: days 5..
	got := mustWF(t, obs, folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 10 * oneDay, TestLen: 3 * oneDay})
	f := got[0]
	if !slices.Contains(f.Train, 5) {
		t.Fatalf("label ending day 9 should be kept: %+v", f)
	}
	if !slices.Contains(f.Purged, 6) {
		t.Fatalf("label ending day 10 should be purged: %+v", f)
	}
}

func TestWalkForwardPurgeIsAFloorOnExplicitLabels(t *testing.T) {
	// An observation on day 7 whose recorded label ends the same day, with Purge
	// 4d: effective end day 11 reaches the test window starting day 10.
	obs := dailyObs(20)
	obs[7].End = day(7)
	f := mustWF(t, obs, folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 10 * oneDay, TestLen: 3 * oneDay, Purge: 4 * oneDay})[0]
	if !slices.Contains(f.Purged, 7) {
		t.Fatalf("%+v", f)
	}
	f = mustWF(t, obs, folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 10 * oneDay, TestLen: 3 * oneDay})[0]
	if !slices.Contains(f.Train, 9) { // no purge: only the closed label touching the window is removed
		t.Fatalf("%+v", f)
	}
}

func TestWalkForwardPurgesSharedGroups(t *testing.T) {
	obs := dailyObs(20)
	obs[2].Group = "event-A"
	obs[11].Group = "event-A" // in fold 0's test window (days 10..12)
	obs[5].Group = "event-B"  // never in a test window of fold 0
	f := mustWF(t, obs, folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 10 * oneDay, TestLen: 3 * oneDay})[0]
	if !slices.Contains(f.Purged, 2) || slices.Contains(f.Train, 2) {
		t.Fatalf("group leaker kept: %+v", f)
	}
	if !slices.Contains(f.Train, 5) {
		t.Fatalf("unrelated group purged: %+v", f)
	}
}

func TestWalkForwardIncludeFilter(t *testing.T) {
	// A weekday-only market: weekends are filtered out of train and test alike.
	weekday := func(ts time.Time) bool { return ts.Weekday() != time.Saturday && ts.Weekday() != time.Sunday }
	obs := dailyObs(60)
	got := mustWF(t, obs, folds.WalkForwardConfig{
		Mode: folds.Expanding, TrainLen: 28 * oneDay, TestLen: 7 * oneDay, Purge: oneDay, Include: weekday,
	})
	if len(got) == 0 {
		t.Fatal("no folds")
	}
	for _, f := range got {
		for _, set := range [][]int{f.Train, f.Test, f.Purged} {
			for _, i := range set {
				if !weekday(obs[i].At) {
					t.Fatalf("fold %d contains weekend observation %d", f.Index, i)
				}
			}
		}
		// A 7-day window of a 5-day week holds 5 observations.
		if len(f.Test) != 5 {
			t.Fatalf("fold %d tests %d observations", f.Index, len(f.Test))
		}
	}
}

func TestWalkForwardErrors(t *testing.T) {
	ok := folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 5 * oneDay, TestLen: 2 * oneDay}
	if _, err := folds.WalkForward(dailyObs(30), ok); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(*folds.WalkForwardConfig){
		"unknown mode":      func(c *folds.WalkForwardConfig) { c.Mode = "sliding" },
		"zero train":        func(c *folds.WalkForwardConfig) { c.TrainLen = 0 },
		"zero test":         func(c *folds.WalkForwardConfig) { c.TestLen = 0 },
		"overlapping tests": func(c *folds.WalkForwardConfig) { c.Step = oneDay },
		"negative purge":    func(c *folds.WalkForwardConfig) { c.Purge = -oneDay },
		"negative embargo":  func(c *folds.WalkForwardConfig) { c.Embargo = -oneDay },
		"negative min":      func(c *folds.WalkForwardConfig) { c.MinTest = -1 },
	}
	for name, mut := range bad {
		c := ok
		mut(&c)
		if _, err := folds.WalkForward(dailyObs(30), c); !errors.Is(err, folds.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := folds.WalkForward(dailyObs(30), folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 40 * oneDay, TestLen: 2 * oneDay}); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("short sample: %v", err)
	}
	if _, err := folds.WalkForward(nil, ok); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("empty: %v", err)
	}
	unsorted := dailyObs(30)
	unsorted[10], unsorted[11] = unsorted[11], unsorted[10]
	if _, err := folds.WalkForward(unsorted, ok); !errors.Is(err, folds.ErrUnsorted) {
		t.Errorf("unsorted: %v", err)
	}
	inverted := dailyObs(30)
	inverted[3].End = day(2)
	if _, err := folds.WalkForward(inverted, ok); !errors.Is(err, folds.ErrInvalidObservation) {
		t.Errorf("label before decision: %v", err)
	}
	// A purge so long that no training data survives is an error, not an empty fold.
	if _, err := folds.WalkForward(dailyObs(30), folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 5 * oneDay, TestLen: 2 * oneDay, Purge: 30 * oneDay}); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("fully purged training set: %v", err)
	}
	// MinTrain / MinTest are enforced.
	c := ok
	c.MinTest = 3
	if _, err := folds.WalkForward(dailyObs(30), c); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("MinTest: %v", err)
	}
	// Too many folds is refused rather than allocated.
	huge := folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: time.Second, TestLen: time.Second}
	obs := folds.FromTimes([]time.Time{epoch, epoch.AddDate(1, 0, 0)})
	if _, err := folds.WalkForward(obs, huge); !errors.Is(err, folds.ErrTooManySplits) {
		t.Errorf("fold cap: %v", err)
	}
}

func TestWalkForwardLeavesInputUntouched(t *testing.T) {
	obs := dailyObs(30)
	obs[4].Group = "g"
	before := slices.Clone(obs)
	mustWF(t, obs, folds.WalkForwardConfig{Mode: folds.Rolling, TrainLen: 9 * oneDay, TestLen: 3 * oneDay, Purge: oneDay})
	if !reflect.DeepEqual(before, obs) {
		t.Fatal("input modified")
	}
}

func TestWithHorizonAndFromTimes(t *testing.T) {
	ts := []time.Time{day(0), day(1)}
	h := folds.WithHorizon(ts, 36*time.Hour)
	if !h[1].End.Equal(day(1).Add(36*time.Hour)) || !h[0].At.Equal(day(0)) {
		t.Fatalf("%+v", h)
	}
	f := folds.FromTimes(ts)
	if !f[1].End.IsZero() {
		t.Fatalf("%+v", f)
	}
}

// ---- generated data -----------------------------------------------------------

// genObs builds n observations at irregular times (gaps of 1..gapMax minutes,
// including occasional ties) with random label lengths up to maxLabel minutes,
// some without an explicit end, and occasional groups.
func genObs(seed uint64, n, gapMax, maxLabel int, ties bool) []folds.Observation {
	r := prng.New(seed)
	obs := make([]folds.Observation, n)
	at := epoch
	for i := range obs {
		gap := 1 + r.IntN(gapMax)
		if ties && r.IntN(4) == 0 {
			gap = 0
		}
		at = at.Add(time.Duration(gap) * time.Minute)
		o := folds.Observation{At: at}
		if r.IntN(5) != 0 { // 80% carry an explicit label end
			o.End = at.Add(time.Duration(r.IntN(maxLabel+1)) * time.Minute)
		}
		if r.IntN(10) == 0 {
			o.Group = string(rune('a' + r.IntN(6)))
		}
		obs[i] = o
	}
	return obs
}

type leakCheck struct {
	purge, embargo time.Duration
}

func (c leakCheck) eff(o folds.Observation) time.Time {
	e := o.At
	if o.End.After(e) {
		e = o.End
	}
	if p := o.At.Add(c.purge); p.After(e) {
		e = p
	}
	return e
}

// check asserts the structural and leakage invariants of one fold/split.
func (c leakCheck) check(t *testing.T, label string, obs []folds.Observation, usable []int, train, test, purged []int) {
	t.Helper()
	for name, set := range map[string][]int{"train": train, "test": test, "purged": purged} {
		if !slices.IsSorted(set) {
			t.Fatalf("%s: %s not ascending", label, name)
		}
	}
	// Disjoint and covering the usable observations.
	seen := map[int]string{}
	for name, set := range map[string][]int{"train": train, "test": test, "purged": purged} {
		for _, i := range set {
			if prev, dup := seen[i]; dup {
				t.Fatalf("%s: index %d in both %s and %s", label, i, prev, name)
			}
			seen[i] = name
		}
	}
	// Train and purged only need to cover the candidates, which differ by mode;
	// the caller checks coverage. Here: no leakage between train and test.
	for _, i := range train {
		for _, j := range test {
			ei, ej := c.eff(obs[i]), c.eff(obs[j])
			switch {
			case ei.Before(obs[j].At):
				if !(obs[j].At.Sub(ei) > c.embargo) {
					t.Fatalf("%s: train %d (ends %v) is within the embargo of test %d (starts %v)", label, i, ei, j, obs[j].At)
				}
			case ej.Before(obs[i].At):
				if !(obs[i].At.Sub(ej) > c.embargo) {
					t.Fatalf("%s: train %d (starts %v) is within the embargo of test %d (ends %v)", label, i, obs[i].At, j, ej)
				}
			default:
				t.Fatalf("%s: train %d [%v,%v] overlaps test %d [%v,%v]", label, i, obs[i].At, ei, j, obs[j].At, ej)
			}
		}
	}
	// Group integrity.
	testGroups := map[string]bool{}
	for _, j := range test {
		if g := obs[j].Group; g != "" {
			testGroups[g] = true
		}
	}
	for _, i := range train {
		if g := obs[i].Group; g != "" && testGroups[g] {
			t.Fatalf("%s: train %d shares group %q with the test set", label, i, g)
		}
	}
	_ = usable
}

func TestWalkForwardPropertiesOnGeneratedData(t *testing.T) {
	sparseFilter := func(ts time.Time) bool { return ts.Minute()%7 != 0 }
	for seed := uint64(1); seed <= 12; seed++ {
		for _, mode := range []folds.Mode{folds.Expanding, folds.Rolling} {
			maxLabel := 90
			obs := genObs(seed, 500, 30, maxLabel, seed%2 == 0)
			cfg := folds.WalkForwardConfig{
				Mode:     mode,
				TrainLen: 24 * time.Hour,
				TestLen:  time.Duration(120+int(seed)*17) * time.Minute,
				Purge:    time.Duration(int(seed)*5) * time.Minute,
				Embargo:  time.Duration(int(seed)*3) * time.Minute,
			}
			if seed%3 == 0 {
				cfg.Include = sparseFilter
			}
			if seed%4 == 0 {
				cfg.Step = cfg.TestLen + 45*time.Minute
			}
			label := string(mode)
			got, err := folds.WalkForward(obs, cfg)
			if err != nil {
				t.Fatalf("seed %d %s: %v", seed, label, err)
			}
			again, _ := folds.WalkForward(obs, cfg)
			if !reflect.DeepEqual(got, again) {
				t.Fatalf("seed %d %s: not deterministic", seed, label)
			}
			lc := leakCheck{purge: cfg.Purge, embargo: cfg.Embargo}
			var prevTrain []int
			var prevEnd time.Time
			for _, f := range got {
				lc.check(t, label, obs, nil, f.Train, f.Test, f.Purged)
				if len(f.Test) == 0 || len(f.Train) == 0 {
					t.Fatalf("empty fold %+v", f)
				}
				step := cfg.Step
				if step == 0 {
					step = cfg.TestLen
				}
				if !f.TestEnd.Equal(f.TestStart.Add(cfg.TestLen)) || (f.Index > 0 && !f.TestStart.Equal(got[0].TestStart.Add(time.Duration(f.Index)*step))) {
					t.Fatalf("fold %d geometry %v..%v", f.Index, f.TestStart, f.TestEnd)
				}
				// Test windows never overlap and each fold tests inside its window.
				if f.Index > 0 && f.TestStart.Before(prevEnd) {
					t.Fatalf("fold %d test window overlaps the previous", f.Index)
				}
				prevEnd = f.TestEnd
				for _, j := range f.Test {
					if obs[j].At.Before(f.TestStart) || !obs[j].At.Before(f.TestEnd) {
						t.Fatalf("test observation outside its window")
					}
					if cfg.Include != nil && !cfg.Include(obs[j].At) {
						t.Fatal("filtered observation in test")
					}
				}
				// Training is strictly in the past; the candidate pool is train+purged.
				for _, i := range append(slices.Clone(f.Train), f.Purged...) {
					if !obs[i].At.Before(f.TestStart) {
						t.Fatalf("candidate %d not before the test window", i)
					}
					if mode == folds.Rolling && obs[i].At.Before(f.TestStart.Add(-cfg.TrainLen)) {
						t.Fatalf("rolling candidate %d older than TrainLen", i)
					}
					if cfg.Include != nil && !cfg.Include(obs[i].At) {
						t.Fatal("filtered observation in train")
					}
				}
				// The pool is complete: every usable observation in range is accounted for.
				lo := time.Time{}
				if mode == folds.Rolling {
					lo = f.TestStart.Add(-cfg.TrainLen)
				}
				var pool []int
				for i, o := range obs {
					if o.At.Before(f.TestStart) && !o.At.Before(lo) && (cfg.Include == nil || cfg.Include(o.At)) {
						pool = append(pool, i)
					}
				}
				cand := append(slices.Clone(f.Train), f.Purged...)
				slices.Sort(cand)
				if !slices.Equal(cand, pool) {
					t.Fatalf("seed %d %s fold %d: train+purged is not the candidate pool", seed, label, f.Index)
				}
				// Expanding folds nest: what survives earlier survives later.
				if mode == folds.Expanding && prevTrain != nil {
					for _, i := range prevTrain {
						if !slices.Contains(f.Train, i) && !slices.Contains(f.Purged, i) {
							t.Fatalf("expanding fold %d lost observation %d", f.Index, i)
						}
					}
				}
				prevTrain = f.Train
			}
		}
	}
}

// With Step == TestLen the test sets tile the tested range exactly: coverage is
// complete and there is no double counting.
func TestWalkForwardTestSetsTileTheSample(t *testing.T) {
	obs := genObs(5, 600, 20, 40, true)
	cfg := folds.WalkForwardConfig{Mode: folds.Expanding, TrainLen: 12 * time.Hour, TestLen: 3 * time.Hour, Purge: 40 * time.Minute}
	got := mustWF(t, obs, cfg)
	count := map[int]int{}
	for _, f := range got {
		for _, j := range f.Test {
			count[j]++
		}
	}
	first, last := got[0].TestStart, got[len(got)-1].TestEnd
	for i, o := range obs {
		inRange := !o.At.Before(first) && o.At.Before(last)
		switch {
		case inRange && count[i] != 1:
			t.Fatalf("observation %d in [%v,%v) tested %d times", i, first, last, count[i])
		case !inRange && count[i] != 0:
			t.Fatalf("observation %d outside the tested range was tested", i)
		}
	}
}
