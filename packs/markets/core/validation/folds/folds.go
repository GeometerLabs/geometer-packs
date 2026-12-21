// Package folds builds purged, embargoed validation splits over time-ordered
// observations: walk-forward folds (expanding or rolling) for out-of-sample
// testing, and combinatorial purged cross-validation (CPCV) splits for the
// combinatorially symmetric cross-validation behind the Probability of
// Backtest Overfitting.
//
// An observation is a decision at time At whose outcome (label) is only fully
// known at End, for example the exit of a position. Two observations leak into
// each other when their label intervals [At, End] overlap, so a training
// observation whose label reaches into a test window must be removed (purged),
// and observations right next to a test window are removed as well (embargoed)
// because serially dependent data is not independent across the boundary. This
// package decides which observation indices land in each fold's Train, Test and
// Purged sets; it never reads prices or returns.
//
// Invariants:
//   - Pure and deterministic: for the same observations and configuration the
//     output is byte-for-byte identical. The input is never modified, and no
//     clock, randomness or package-level state is used.
//   - Observations must be sorted by At, non-decreasing (ties are allowed, such
//     as a panel of instruments sharing one timestamp). Unsorted input is an
//     error (ErrUnsorted), never silently re-sorted, because returned indices
//     refer to positions in the caller's slice.
//   - Test windows are half-open [start, end) and every length is an explicit
//     duration. There is no exchange calendar, so 24/7 markets work unchanged;
//     for markets with closures the optional Include filter drops observations
//     (for example the IsOpen method of a core/calendar Calendar).
//   - Label intervals are closed and extended by Purge. An observation's
//     effective label end is max(End, At+Purge), so Purge is a floor on the
//     holding period: set it to at least the longest holding period when
//     observations carry no End, and it acts as an extra safety margin when
//     they do.
//   - After purging and embargoing, for every training observation i and every
//     test observation j of a fold, the closed intervals [At_i, E_i] and
//     [At_j, E_j] are disjoint and separated by MORE than Embargo.
//   - Train, Test and Purged are ascending, mutually disjoint index sets, and
//     together cover every usable observation (those that pass Include and lie
//     before the sample end).
//   - Folds are not silently dropped: a fold with no training or no test
//     observations is an error wrapping ErrInsufficientData.
//
// Embargo: the classic embargo (Lopez de Prado, Advances in Financial Machine
// Learning, 2018, ch. 7) is applied after a test window only. Here it is
// applied symmetrically, on both sides of every test window, which is a
// superset of that rule; in a walk-forward fold the only side that exists is
// the one before the test window.
package folds

import (
	"errors"
	"fmt"
	"sort"
	"time"
)

var (
	// ErrInvalidConfig is wrapped by every configuration error.
	ErrInvalidConfig = errors.New("folds: invalid config")
	// ErrUnsorted is returned when observations are not sorted by At.
	ErrUnsorted = errors.New("folds: observations are not sorted by time")
	// ErrInvalidObservation is returned for an observation whose label ends
	// before it starts.
	ErrInvalidObservation = errors.New("folds: invalid observation")
	// ErrInsufficientData is wrapped when the data cannot support the requested
	// folds: too short a sample, or a fold left without train or test data.
	ErrInsufficientData = errors.New("folds: insufficient observations")
	// ErrTooManySplits is returned when a configuration would produce more
	// folds or splits than the configured cap.
	ErrTooManySplits = errors.New("folds: too many splits")
)

func invalidConfig(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidConfig}, args...)...)
}

// Observation is one decision and the interval over which its label is
// realised.
type Observation struct {
	// At is the decision time and the start of the label interval.
	At time.Time
	// End is when the label is fully known, such as a position's exit. The zero
	// time means the label is known at At; Config.Purge then supplies the
	// horizon.
	End time.Time
	// Group optionally names an entity whose observations must not straddle a
	// train/test boundary (the same event or instrument episode sampled twice).
	// Training observations sharing a non-empty Group with any test observation
	// of the fold are purged, whatever their times. Empty means ungrouped.
	Group string
}

// FromTimes returns observations decided at the given times with no explicit
// label end, so Purge alone supplies the label horizon.
func FromTimes(times []time.Time) []Observation {
	out := make([]Observation, len(times))
	for i, t := range times {
		out[i] = Observation{At: t}
	}
	return out
}

// WithHorizon returns observations decided at the given times whose label
// ends a fixed horizon later.
func WithHorizon(times []time.Time, horizon time.Duration) []Observation {
	out := make([]Observation, len(times))
	for i, t := range times {
		out[i] = Observation{At: t, End: t.Add(horizon)}
	}
	return out
}

// prepared is the validated, filtered view shared by the fold builders.
type prepared struct {
	obs []Observation
	idx []int       // original indices of usable observations, ascending
	eff []time.Time // effective label end of idx[p]
	end time.Time   // exclusive end of the sample
}

// prepare validates obs and selects the usable observations: those passing
// include (if any) and strictly before end (if end is non-zero). A zero end
// means one nanosecond after the last usable observation.
func prepare(obs []Observation, purge time.Duration, end time.Time, include func(time.Time) bool) (*prepared, error) {
	if len(obs) == 0 {
		return nil, fmt.Errorf("%w: no observations", ErrInsufficientData)
	}
	for i, o := range obs {
		if i > 0 && o.At.Before(obs[i-1].At) {
			return nil, fmt.Errorf("%w: observation %d precedes observation %d", ErrUnsorted, i, i-1)
		}
		if !o.End.IsZero() && o.End.Before(o.At) {
			return nil, fmt.Errorf("%w: observation %d ends before it starts", ErrInvalidObservation, i)
		}
	}
	p := &prepared{obs: obs}
	for i, o := range obs {
		if !end.IsZero() && !o.At.Before(end) {
			continue
		}
		if include != nil && !include(o.At) {
			continue
		}
		p.idx = append(p.idx, i)
		p.eff = append(p.eff, effectiveEnd(o, purge))
	}
	if len(p.idx) == 0 {
		return nil, fmt.Errorf("%w: no usable observations", ErrInsufficientData)
	}
	if end.IsZero() {
		p.end = obs[p.idx[len(p.idx)-1]].At.Add(time.Nanosecond)
	} else {
		p.end = end
	}
	return p, nil
}

// effectiveEnd is max(End, At, At+purge).
func effectiveEnd(o Observation, purge time.Duration) time.Time {
	e := o.At
	if !o.End.IsZero() && o.End.After(e) {
		e = o.End
	}
	if p := o.At.Add(purge); p.After(e) {
		e = p
	}
	return e
}

// at returns the decision time of the usable observation at position p.
func (p *prepared) at(pos int) time.Time { return p.obs[p.idx[pos]].At }

// firstAtOrAfter returns the first position whose decision time is not before
// t (len(idx) if none).
func (p *prepared) firstAtOrAfter(t time.Time) int {
	return sort.Search(len(p.idx), func(i int) bool { return !p.at(i).Before(t) })
}

func (p *prepared) group(pos int) string { return p.obs[p.idx[pos]].Group }
