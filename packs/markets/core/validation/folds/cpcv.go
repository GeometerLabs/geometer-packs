package folds

import (
	"fmt"
	"time"
)

// DefaultMaxSplits is the split cap used when CPCVConfig.MaxSplits is zero.
// C(16,8) = 12870 symmetric splits fit comfortably.
const DefaultMaxSplits = 50000

// CPCVConfig parameterises combinatorial purged cross-validation
// (Lopez de Prado, Advances in Financial Machine Learning, 2018, ch. 12).
//
// The usable observations are cut into Groups contiguous groups of (nearly)
// equal size, counted in distinct decision times so that observations sharing a
// timestamp are never separated. Every choice of TestGroups groups is one
// split, held out as the test set. TestGroups = Groups/2 gives the symmetric
// splits of combinatorially symmetric cross-validation, where each split's
// complement is also a split.
type CPCVConfig struct {
	Groups     int
	TestGroups int
	// Purge, Embargo, End and Include are as in WalkForwardConfig. Embargo is
	// applied on both sides of every contiguous run of test groups.
	Purge   time.Duration
	Embargo time.Duration
	End     time.Time
	Include func(time.Time) bool
	// MaxSplits caps C(Groups, TestGroups); zero means DefaultMaxSplits.
	MaxSplits int
}

func (c *CPCVConfig) validate() (maxSplits int, err error) {
	if c.Groups < 2 {
		return 0, invalidConfig("Groups must be >= 2, got %d", c.Groups)
	}
	if c.TestGroups < 1 || c.TestGroups >= c.Groups {
		return 0, invalidConfig("TestGroups must be in [1, Groups-1], got %d of %d", c.TestGroups, c.Groups)
	}
	if c.Purge < 0 || c.Embargo < 0 {
		return 0, invalidConfig("Purge and Embargo must not be negative")
	}
	maxSplits = c.MaxSplits
	if maxSplits == 0 {
		maxSplits = DefaultMaxSplits
	}
	if maxSplits < 0 {
		return 0, invalidConfig("MaxSplits must not be negative")
	}
	n, ok := SplitCount(c.Groups, c.TestGroups)
	if !ok || n > maxSplits {
		return 0, fmt.Errorf("%w: C(%d,%d) exceeds the cap of %d", ErrTooManySplits, c.Groups, c.TestGroups, maxSplits)
	}
	return maxSplits, nil
}

// SplitCount is C(groups, testGroups), the number of CPCV splits. ok is false
// if the count overflows.
func SplitCount(groups, testGroups int) (n int, ok bool) {
	if groups < 0 || testGroups < 0 || testGroups > groups {
		return 0, false
	}
	k := testGroups
	if groups-k < k {
		k = groups - k
	}
	r := uint64(1)
	for i := 1; i <= k; i++ {
		num := uint64(groups - k + i)
		// r*num is divisible by i because r = C(groups-k+i-1, i-1).
		if r > (^uint64(0)>>1)/num {
			return 0, false
		}
		r = r * num / uint64(i)
	}
	if r > uint64(^uint(0)>>1) {
		return 0, false
	}
	return int(r), true
}

// PathCount is the number of backtest paths phi = C(groups-1, testGroups-1)
// that CPCV assembles: every group is held out in exactly that many splits.
func PathCount(groups, testGroups int) (int, bool) {
	if groups < 1 || testGroups < 1 {
		return 0, false
	}
	return SplitCount(groups-1, testGroups-1)
}

// Window is a half-open time range [Start, End).
type Window struct{ Start, End time.Time }

// Split is one CPCV split. Train, Test and Purged hold indices into the
// observation slice, ascending.
type Split struct {
	Index int
	// TestGroups are the held-out group numbers, ascending.
	TestGroups []int
	// Windows are the contiguous held-out time ranges (adjacent test groups
	// merge into one window).
	Windows []Window
	Train   []int
	Test    []int
	Purged  []int
}

// CPCV returns every split in lexicographic order of TestGroups. It holds all
// splits in memory (each carries index lists the size of the sample); for large
// samples or many groups use ForEachCPCV.
func CPCV(obs []Observation, cfg CPCVConfig) ([]Split, error) {
	var out []Split
	err := ForEachCPCV(obs, cfg, func(s Split) error {
		out = append(out, s)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ForEachCPCV calls fn with each split in lexicographic order of TestGroups,
// stopping at the first error from fn. Every Split passed to fn owns its
// slices.
func ForEachCPCV(obs []Observation, cfg CPCVConfig, fn func(Split) error) error {
	if _, err := cfg.validate(); err != nil {
		return err
	}
	pr, err := prepare(obs, cfg.Purge, cfg.End, cfg.Include)
	if err != nil {
		return err
	}
	bounds, err := pr.groupBounds(cfg.Groups)
	if err != nil {
		return err
	}
	var maxSpan time.Duration // longest effective label length
	for pos := range pr.idx {
		if d := pr.eff[pos].Sub(pr.at(pos)); d > maxSpan {
			maxSpan = d
		}
	}
	var runErr error
	index := 0
	forEachCombination(cfg.Groups, cfg.TestGroups, func(groups []int) bool {
		s, err := pr.cpcvSplit(index, groups, bounds, cfg.Embargo, maxSpan)
		if err == nil {
			err = fn(s)
		}
		if err != nil {
			runErr = err
			return false
		}
		index++
		return true
	})
	return runErr
}

// CPCVGroups returns the observation indices of each of the cfg.Groups
// groups that CPCV and ForEachCPCV cut the usable observations into, in group
// order, each ascending. A split's held-out set is the union of its test
// groups, so these are what a caller needs to take a split's out-of-sample
// result apart by group when stitching backtest paths (see Paths).
func CPCVGroups(obs []Observation, cfg CPCVConfig) ([][]int, error) {
	if _, err := cfg.validate(); err != nil {
		return nil, err
	}
	pr, err := prepare(obs, cfg.Purge, cfg.End, cfg.Include)
	if err != nil {
		return nil, err
	}
	bounds, err := pr.groupBounds(cfg.Groups)
	if err != nil {
		return nil, err
	}
	out := make([][]int, cfg.Groups)
	for g := range out {
		out[g] = append([]int(nil), pr.idx[bounds[g]:bounds[g+1]]...)
	}
	return out, nil
}

// groupBounds splits the usable positions into g contiguous groups by distinct
// decision time and returns g+1 position boundaries: group i covers positions
// [bounds[i], bounds[i+1]).
func (p *prepared) groupBounds(g int) ([]int, error) {
	// Positions at which a new distinct decision time starts.
	starts := []int{0}
	for pos := 1; pos < len(p.idx); pos++ {
		if !p.at(pos).Equal(p.at(pos - 1)) {
			starts = append(starts, pos)
		}
	}
	d := len(starts)
	if d < g {
		return nil, fmt.Errorf("%w: %d distinct decision times cannot form %d groups", ErrInsufficientData, d, g)
	}
	bounds := make([]int, g+1)
	base, extra := d/g, d%g
	at := 0 // index into starts
	for i := 0; i < g; i++ {
		bounds[i] = starts[at]
		at += base
		if i < extra {
			at++
		}
	}
	bounds[g] = len(p.idx)
	return bounds, nil
}

func (p *prepared) cpcvSplit(index int, groups []int, bounds []int, embargo, maxSpan time.Duration) (Split, error) {
	s := Split{Index: index, TestGroups: append([]int(nil), groups...)}
	isTest := make([]bool, len(p.idx))
	testGroupNames := map[string]bool{}
	type run struct {
		first, last int // positions, inclusive
		hi          time.Time
	}
	var runs []run
	for i := 0; i < len(groups); {
		j := i
		for j+1 < len(groups) && groups[j+1] == groups[j]+1 {
			j++
		}
		r := run{first: bounds[groups[i]], last: bounds[groups[j]+1] - 1}
		r.hi = p.eff[r.first]
		for pos := r.first; pos <= r.last; pos++ {
			isTest[pos] = true
			s.Test = append(s.Test, p.idx[pos])
			if e := p.eff[pos]; e.After(r.hi) {
				r.hi = e
			}
			if g := p.group(pos); g != "" {
				testGroupNames[g] = true
			}
		}
		runs = append(runs, r)
		end := p.end
		if groups[j]+1 < len(bounds)-1 {
			end = p.at(bounds[groups[j]+1])
		}
		s.Windows = append(s.Windows, Window{Start: p.at(r.first), End: end})
		i = j + 1
	}
	purged := make([]bool, len(p.idx))
	for _, r := range runs {
		a := p.at(r.first)
		// Before the run: purge whose label (plus embargo) reaches the run. Labels
		// cannot be longer than maxSpan, so the scan stops once decisions are
		// older than a - maxSpan - embargo.
		for pos := r.first - 1; pos >= 0; pos-- {
			if p.at(pos).Before(a.Add(-maxSpan - embargo)) {
				break
			}
			if !isTest[pos] && !p.eff[pos].Add(embargo).Before(a) {
				purged[pos] = true
			}
		}
		// Ties at the run's first time can sit in the previous group; they are
		// caught above because their label end is at least a. After the run:
		// purge decisions up to the run's latest label end plus the embargo.
		limit := r.hi.Add(embargo)
		for pos := r.last + 1; pos < len(p.idx); pos++ {
			if p.at(pos).After(limit) {
				break
			}
			if !isTest[pos] {
				purged[pos] = true
			}
		}
	}
	for pos := range p.idx {
		if isTest[pos] {
			continue
		}
		if g := p.group(pos); g != "" && testGroupNames[g] {
			purged[pos] = true
		}
		if purged[pos] {
			s.Purged = append(s.Purged, p.idx[pos])
		} else {
			s.Train = append(s.Train, p.idx[pos])
		}
	}
	if len(s.Train) == 0 {
		return Split{}, fmt.Errorf("%w: split %d (test groups %v) has no training observations after purge and embargo", ErrInsufficientData, index, groups)
	}
	return s, nil
}

// forEachCombination calls f with every k-subset of 0..n-1 in lexicographic
// order until f returns false. The slice passed to f is reused.
func forEachCombination(n, k int, f func([]int) bool) {
	idx := make([]int, k)
	for i := range idx {
		idx[i] = i
	}
	for {
		if !f(idx) {
			return
		}
		i := k - 1
		for i >= 0 && idx[i] == n-k+i {
			i--
		}
		if i < 0 {
			return
		}
		idx[i]++
		for j := i + 1; j < k; j++ {
			idx[j] = idx[j-1] + 1
		}
	}
}

// PathSegment says that, on its path, group Group's out-of-sample result comes
// from split Split (an Index of CPCV).
type PathSegment struct{ Group, Split int }

// Path is one backtest path: for every group in ascending order, the split
// whose held-out result represents it. Stitching those held-out results gives
// one full-length out-of-sample history in which every observation was
// predicted by a model that never trained on it.
type Path []PathSegment

// Paths assembles the PathCount(groups, testGroups) backtest paths of CPCV.
// Path p takes, for each group, the p-th split (in split order) that holds that
// group out, so every (group, split) pair is used by exactly one path and every
// path covers every group exactly once.
func Paths(groups, testGroups int) ([]Path, error) {
	if groups < 2 || testGroups < 1 || testGroups >= groups {
		return nil, invalidConfig("need 1 <= testGroups < groups, got %d of %d", testGroups, groups)
	}
	n, ok := SplitCount(groups, testGroups)
	if !ok || n > DefaultMaxSplits {
		return nil, fmt.Errorf("%w: C(%d,%d) exceeds the cap of %d", ErrTooManySplits, groups, testGroups, DefaultMaxSplits)
	}
	phi, _ := PathCount(groups, testGroups)
	holds := make([][]int, groups) // holds[g]: splits that hold group g out, ascending
	i := 0
	forEachCombination(groups, testGroups, func(c []int) bool {
		for _, g := range c {
			holds[g] = append(holds[g], i)
		}
		i++
		return true
	})
	paths := make([]Path, phi)
	for p := range paths {
		paths[p] = make(Path, groups)
		for g := 0; g < groups; g++ {
			paths[p][g] = PathSegment{Group: g, Split: holds[g][p]}
		}
	}
	return paths, nil
}
