package gauntlet

import (
	"errors"
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/validation/folds"
)

// Fold is one walk-forward test window and how the strategy did in it.
type Fold struct {
	Index int       `json:"index"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
	Days  int       `json:"days"`
	// Sharpe is annualised (PeriodsPerYear); 0 for a window with no variation.
	Sharpe float64 `json:"sharpe"`
}

// WalkForwardResult is gate G2's evidence.
type WalkForwardResult struct {
	Folds []Fold `json:"folds"`
	// Pooled is the annualised Sharpe ratio of the test windows' returns laid
	// end to end.
	Pooled float64 `json:"pooled_sharpe"`
	// Returns are those pooled returns.
	Returns []float64 `json:"-"`
}

// WalkForward slices one run's daily returns into the test windows of an
// expanding walk-forward and measures each.
//
// Specs have no fitted parameters, so the strategy is run once over the whole
// research period and its returns are sliced afterwards; nothing is rerun per
// fold and no training data is used. What the folds test is whether the edge
// is there through time rather than in one stretch of it. Protection from
// parameters chosen on the data comes from the other gates (selection bias in
// G3, perturbation in G4 and the holdout in G5), not from here.
//
// The first test window starts where the series does: the series begins after
// the strategy's warm-up, and TrainLen is the time from anchor (the start of
// the research data) to that first day, so the warm-up is the training. Test
// windows are testLen long, back to back, and the last must end by the seal;
// a shorter tail is not evaluated.
func WalkForward(s Series, anchor, seal time.Time, testLen time.Duration) (WalkForwardResult, error) {
	if s.Len() == 0 {
		return WalkForwardResult{}, errors.New("gauntlet: walk-forward: no returns")
	}
	if testLen < Day {
		return WalkForwardResult{}, fmt.Errorf("gauntlet: walk-forward: test windows of %s are shorter than a day", testLen)
	}
	obs := make([]folds.Observation, 0, s.Len()+1)
	rets := make([]float64, 0, s.Len()+1)
	trainLen := s.Days[0].Sub(anchor)
	if trainLen >= Day {
		// One zero-return observation at the anchor marks where the research
		// data begins. It is only ever in the training set.
		obs = append(obs, folds.Observation{At: anchor})
		rets = append(rets, 0)
	} else {
		trainLen = Day
	}
	for i, d := range s.Days {
		obs = append(obs, folds.Observation{At: d})
		rets = append(rets, s.Returns[i])
	}
	fs, err := folds.WalkForward(obs, folds.WalkForwardConfig{
		Mode: folds.Expanding, TrainLen: trainLen, TestLen: testLen, Step: testLen, End: seal,
	})
	if err != nil {
		return WalkForwardResult{}, fmt.Errorf("gauntlet: walk-forward: %w", err)
	}
	var out WalkForwardResult
	for _, f := range fs {
		window := make([]float64, len(f.Test))
		for i, idx := range f.Test {
			window[i] = rets[idx]
		}
		out.Folds = append(out.Folds, Fold{Index: f.Index, Start: f.TestStart, End: f.TestEnd, Days: len(window), Sharpe: AnnualSharpe(window)})
		out.Returns = append(out.Returns, window...)
	}
	out.Pooled = AnnualSharpe(out.Returns)
	return out, nil
}
