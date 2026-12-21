package folds

import (
	"fmt"
	"time"
)

// Mode is the training-window policy of a walk-forward.
type Mode string

// Walk-forward modes.
const (
	// Expanding trains on everything from the start of the sample up to the
	// test window (less purge and embargo).
	Expanding Mode = "expanding"
	// Rolling trains only on the TrainLen before the test window.
	Rolling Mode = "rolling"
)

// MaxFolds caps the number of walk-forward folds a configuration may produce.
const MaxFolds = 100000

// WalkForwardConfig parameterises WalkForward. All lengths are durations on
// the observations' own clock.
type WalkForwardConfig struct {
	Mode Mode
	// TrainLen is the length of the training window before the first test
	// window: the minimum history for Expanding, the fixed window for Rolling.
	TrainLen time.Duration
	// TestLen is the length of every test window.
	TestLen time.Duration
	// Step is the distance between consecutive test-window starts. Zero means
	// TestLen. It must be at least TestLen so test windows never overlap, which
	// keeps pooled out-of-sample statistics from double-counting.
	Step time.Duration
	// Purge is a floor on every observation's label horizon: its effective
	// label end is max(End, At+Purge). Set it to at least the longest holding
	// period.
	Purge time.Duration
	// Embargo is the extra gap that must separate a training observation's
	// effective label end from the test window's start.
	Embargo time.Duration
	// End is the exclusive end of the sample. Observations at or after End are
	// ignored entirely, which is how a sealed holdout is kept out of
	// walk-forward. Zero means one nanosecond after the last usable
	// observation. A test window must fit before End.
	End time.Time
	// Include, if non-nil, is a filter on decision times; observations for which
	// it returns false are ignored (a trading-hours or maintenance calendar,
	// for example cal.IsOpen).
	Include func(time.Time) bool
	// MinTrain and MinTest are the fewest training and test observations a fold
	// may have; zero means 1. A fold below either is an error.
	MinTrain, MinTest int
}

func (c *WalkForwardConfig) validate() (step time.Duration, minTrain, minTest int, err error) {
	switch c.Mode {
	case Expanding, Rolling:
	default:
		return 0, 0, 0, invalidConfig("unknown mode %q", c.Mode)
	}
	if c.TrainLen <= 0 || c.TestLen <= 0 {
		return 0, 0, 0, invalidConfig("TrainLen and TestLen must be positive")
	}
	step = c.Step
	if step == 0 {
		step = c.TestLen
	}
	if step < c.TestLen {
		return 0, 0, 0, invalidConfig("Step %s is shorter than TestLen %s: test windows would overlap", step, c.TestLen)
	}
	if c.Purge < 0 || c.Embargo < 0 {
		return 0, 0, 0, invalidConfig("Purge and Embargo must not be negative")
	}
	minTrain, minTest = c.MinTrain, c.MinTest
	if minTrain < 0 || minTest < 0 {
		return 0, 0, 0, invalidConfig("MinTrain and MinTest must not be negative")
	}
	if minTrain == 0 {
		minTrain = 1
	}
	if minTest == 0 {
		minTest = 1
	}
	return step, minTrain, minTest, nil
}

// Fold is one walk-forward split. Train, Test and Purged hold indices into the
// observation slice passed to WalkForward, ascending.
type Fold struct {
	Index int
	// TrainStart is the nominal start of the training window: the first
	// observation time for Expanding, TestStart-TrainLen for Rolling.
	TrainStart time.Time
	// TestStart and TestEnd bound the test window, half-open [TestStart, TestEnd).
	TestStart, TestEnd time.Time
	// Train are the surviving training observations.
	Train []int
	// Test are the observations decided inside the test window.
	Test []int
	// Purged are the training candidates removed because their label
	// (extended by Embargo) reaches the test window or because they share a
	// Group with a test observation.
	Purged []int
}

// WalkForward builds purged, embargoed walk-forward folds. Fold k tests on
// [t0+TrainLen+k*Step, +TestLen), where t0 is the first usable observation, and
// trains on the usable observations decided before that window whose effective
// label end plus Embargo is strictly before the window start (and, for Rolling,
// that lie within TrainLen of it). Folds continue while the test window fits
// before the sample end; a shorter tail is not evaluated.
//
// The returned folds are independent of how the observations are stored: for
// the same times, labels and configuration the result is identical.
func WalkForward(obs []Observation, cfg WalkForwardConfig) ([]Fold, error) {
	step, minTrain, minTest, err := cfg.validate()
	if err != nil {
		return nil, err
	}
	pr, err := prepare(obs, cfg.Purge, cfg.End, cfg.Include)
	if err != nil {
		return nil, err
	}
	t0 := pr.at(0)
	var folds []Fold
	testStart := t0.Add(cfg.TrainLen)
	// Refuse absurd fold counts up front (a one-second window over years of
	// data) instead of building them.
	if span := pr.end.Sub(testStart); span >= cfg.TestLen && (span-cfg.TestLen)/step >= MaxFolds {
		return nil, fmt.Errorf("%w: more than %d walk-forward folds", ErrTooManySplits, MaxFolds)
	}
	for k := 0; ; k++ {
		testEnd := testStart.Add(cfg.TestLen)
		if testEnd.After(pr.end) {
			break
		}
		f, err := pr.walkForwardFold(k, cfg, testStart, testEnd, minTrain, minTest)
		if err != nil {
			return nil, err
		}
		folds = append(folds, f)
		testStart = testStart.Add(step)
	}
	if len(folds) == 0 {
		return nil, fmt.Errorf("%w: sample from %s to %s is too short for TrainLen %s plus TestLen %s",
			ErrInsufficientData, t0.UTC().Format(time.RFC3339), pr.end.UTC().Format(time.RFC3339), cfg.TrainLen, cfg.TestLen)
	}
	return folds, nil
}

func (p *prepared) walkForwardFold(k int, cfg WalkForwardConfig, testStart, testEnd time.Time, minTrain, minTest int) (Fold, error) {
	f := Fold{Index: k, TestStart: testStart, TestEnd: testEnd}
	trainFirst := 0
	f.TrainStart = p.at(0)
	if cfg.Mode == Rolling {
		f.TrainStart = testStart.Add(-cfg.TrainLen)
		trainFirst = p.firstAtOrAfter(f.TrainStart)
	}
	testFirst := p.firstAtOrAfter(testStart)
	testLast := p.firstAtOrAfter(testEnd)
	groups := map[string]bool{}
	for pos := testFirst; pos < testLast; pos++ {
		f.Test = append(f.Test, p.idx[pos])
		if g := p.group(pos); g != "" {
			groups[g] = true
		}
	}
	for pos := trainFirst; pos < testFirst; pos++ {
		// Retained only if the label, plus the embargo, ends strictly before the
		// test window starts and the observation shares no group with the test set.
		leaks := !p.eff[pos].Add(cfg.Embargo).Before(testStart)
		if g := p.group(pos); g != "" && groups[g] {
			leaks = true
		}
		if leaks {
			f.Purged = append(f.Purged, p.idx[pos])
		} else {
			f.Train = append(f.Train, p.idx[pos])
		}
	}
	if len(f.Test) < minTest {
		return Fold{}, fmt.Errorf("%w: fold %d has %d test observations in [%s, %s), need %d",
			ErrInsufficientData, k, len(f.Test), testStart.UTC().Format(time.RFC3339), testEnd.UTC().Format(time.RFC3339), minTest)
	}
	if len(f.Train) < minTrain {
		return Fold{}, fmt.Errorf("%w: fold %d has %d training observations after purge and embargo, need %d",
			ErrInsufficientData, k, len(f.Train), minTrain)
	}
	return f, nil
}
