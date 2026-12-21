package folds_test

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/folds"
)

func mustCPCV(t *testing.T, obs []folds.Observation, cfg folds.CPCVConfig) []folds.Split {
	t.Helper()
	s, err := folds.CPCV(obs, cfg)
	if err != nil {
		t.Fatalf("CPCV: %v", err)
	}
	return s
}

func TestSplitAndPathCounts(t *testing.T) {
	for _, c := range []struct{ n, k, splits, paths int }{
		{4, 2, 6, 3}, {6, 2, 15, 5}, {6, 3, 20, 10}, {10, 5, 252, 126}, {16, 8, 12870, 6435}, {5, 1, 5, 1},
	} {
		s, ok := folds.SplitCount(c.n, c.k)
		p, ok2 := folds.PathCount(c.n, c.k)
		if !ok || !ok2 || s != c.splits || p != c.paths {
			t.Fatalf("N=%d k=%d: splits %d paths %d, want %d %d", c.n, c.k, s, p, c.splits, c.paths)
		}
	}
	// phi = k/N * C(N,k) (Lopez de Prado 2018, ch. 12).
	if s, _ := folds.SplitCount(6, 2); s*2/6 != 5 {
		t.Fatal("phi identity")
	}
	if _, ok := folds.SplitCount(200, 100); ok {
		t.Fatal("overflow not detected")
	}
	if _, ok := folds.SplitCount(3, 5); ok {
		t.Fatal("k > n accepted")
	}
}

// 12 daily observations in 4 groups of 3 (days 0-2, 3-5, 6-8, 9-11), Purge 1d,
// no embargo. Labels run [d, d+1d]. Hand-derived splits (test groups in braces):
//
//	{0,1}: test days 0..5, last label ends day 6 -> day 6 is purged; train 7..11.
//	{0,3}: run A is days 0..2 (label ends day 3 -> day 3 purged), run B is days
//	       9..11 (day 8's label ends day 9 -> purged); train 4..7.
//	{1,2}: test days 3..8, day 2's label ends day 3 -> purged; day 9 starts
//	       within the last test label (ends day 9) -> purged; train 0,1,10,11.
func TestCPCVHandComputed(t *testing.T) {
	splits := mustCPCV(t, dailyObs(12), folds.CPCVConfig{Groups: 4, TestGroups: 2, Purge: oneDay})
	if len(splits) != 6 {
		t.Fatalf("%d splits", len(splits))
	}
	byGroups := map[string]folds.Split{}
	for _, s := range splits {
		byGroups[intsKey(s.TestGroups)] = s
	}
	cases := []struct {
		groups              []int
		train, test, purged []int
		windows             []folds.Window
	}{
		{[]int{0, 1}, ints(7, 11), ints(0, 5), []int{6}, []folds.Window{{Start: day(0), End: day(6)}}},
		{[]int{0, 3}, ints(4, 7), append(ints(0, 2), ints(9, 11)...), []int{3, 8}, []folds.Window{{Start: day(0), End: day(3)}, {Start: day(9), End: day(11).Add(time.Nanosecond)}}},
		{[]int{1, 2}, []int{0, 1, 10, 11}, ints(3, 8), []int{2, 9}, []folds.Window{{Start: day(3), End: day(9)}}},
	}
	for _, c := range cases {
		s, ok := byGroups[intsKey(c.groups)]
		if !ok {
			t.Fatalf("no split for %v", c.groups)
		}
		if !slices.Equal(s.Train, c.train) || !slices.Equal(s.Test, c.test) || !slices.Equal(s.Purged, c.purged) {
			t.Fatalf("split %v = train %v test %v purged %v, want %v %v %v", c.groups, s.Train, s.Test, s.Purged, c.train, c.test, c.purged)
		}
		if !reflect.DeepEqual(s.Windows, c.windows) {
			t.Fatalf("split %v windows %v, want %v", c.groups, s.Windows, c.windows)
		}
	}
	// Splits come in lexicographic order of their test groups.
	var order [][]int
	for _, s := range splits {
		order = append(order, s.TestGroups)
		if s.Index != len(order)-1 {
			t.Fatalf("index %d at position %d", s.Index, len(order)-1)
		}
	}
	want := [][]int{{0, 1}, {0, 2}, {0, 3}, {1, 2}, {1, 3}, {2, 3}}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order %v", order)
	}
}

func intsKey(g []int) string {
	b := make([]byte, 0, len(g))
	for _, v := range g {
		b = append(b, byte('0'+v))
	}
	return string(b)
}

func TestCPCVEmbargoIsSymmetric(t *testing.T) {
	// Split {1,2} of the case above with Embargo 1d and no purge floor beyond
	// the 1d label: before the run, days with label end + 1d >= day 3 go (days
	// 1 and 2); after it, days up to hi + 1d = day 10 go (days 9 and 10).
	splits := mustCPCV(t, dailyObs(12), folds.CPCVConfig{Groups: 4, TestGroups: 2, Purge: oneDay, Embargo: oneDay})
	for _, s := range splits {
		if intsKey(s.TestGroups) == "12" {
			if !slices.Equal(s.Train, []int{0, 11}) || !slices.Equal(s.Purged, []int{1, 2, 9, 10}) {
				t.Fatalf("%+v", s)
			}
			return
		}
	}
	t.Fatal("split {1,2} missing")
}

func TestCPCVCoverageAndGroupSizes(t *testing.T) {
	const n, groups, k = 103, 6, 2 // 103 = 17 per group with 1 extra over 5 groups
	splits := mustCPCV(t, dailyObs(n), folds.CPCVConfig{Groups: groups, TestGroups: k})
	if len(splits) != 15 {
		t.Fatalf("%d splits", len(splits))
	}
	tested := make([]int, n)
	groupSize := map[int]int{}
	for _, s := range splits {
		for _, j := range s.Test {
			tested[j]++
		}
		// No purge or embargo: train is everything else.
		if len(s.Train)+len(s.Test) != n || len(s.Purged) != 0 {
			t.Fatalf("split %d: %d train + %d test + %d purged", s.Index, len(s.Train), len(s.Test), len(s.Purged))
		}
	}
	// Every observation is held out in exactly C(N-1,k-1) = 5 splits.
	for i, c := range tested {
		if c != 5 {
			t.Fatalf("observation %d tested %d times, want 5", i, c)
		}
	}
	// Group sizes differ by at most one: infer them from single-group splits.
	single := mustCPCV(t, dailyObs(n), folds.CPCVConfig{Groups: groups, TestGroups: 1})
	for _, s := range single {
		groupSize[s.TestGroups[0]] = len(s.Test)
	}
	lo, hi := n, 0
	for _, v := range groupSize {
		lo, hi = min(lo, v), max(hi, v)
	}
	if hi-lo > 1 || lo < 17 {
		t.Fatalf("group sizes %v", groupSize)
	}
}

func TestCPCVSymmetricSplitsComeInComplementaryPairs(t *testing.T) {
	// For TestGroups = Groups/2 (CSCV), split i and split C-1-i hold out
	// complementary groups, so every split's training set (no purge) is another
	// split's test set.
	splits := mustCPCV(t, dailyObs(80), folds.CPCVConfig{Groups: 8, TestGroups: 4})
	c := len(splits)
	if c != 70 {
		t.Fatalf("%d", c)
	}
	for i, s := range splits {
		other := splits[c-1-i]
		if !slices.Equal(s.Test, other.Train) || !slices.Equal(s.Train, other.Test) {
			t.Fatalf("split %d is not the complement of split %d", i, c-1-i)
		}
	}
}

func TestCPCVPropertiesOnGeneratedData(t *testing.T) {
	for seed := uint64(1); seed <= 8; seed++ {
		obs := genObs(seed, 240, 25, 70, seed%2 == 1) // odd seeds carry tied timestamps
		cfg := folds.CPCVConfig{
			Groups:     6 + int(seed%3),
			TestGroups: 2 + int(seed%2),
			Purge:      time.Duration(int(seed)*4) * time.Minute,
			Embargo:    time.Duration(int(seed)*2) * time.Minute,
		}
		if seed%3 == 0 {
			cfg.Include = func(ts time.Time) bool { return ts.Minute()%9 != 0 }
		}
		got := mustCPCV(t, obs, cfg)
		again := mustCPCV(t, obs, cfg)
		if !reflect.DeepEqual(got, again) {
			t.Fatalf("seed %d: not deterministic", seed)
		}
		wantSplits, _ := folds.SplitCount(cfg.Groups, cfg.TestGroups)
		if len(got) != wantSplits {
			t.Fatalf("seed %d: %d splits, want %d", seed, len(got), wantSplits)
		}
		lc := leakCheck{purge: cfg.Purge, embargo: cfg.Embargo}
		var usable []int
		for i, o := range obs {
			if cfg.Include == nil || cfg.Include(o.At) {
				usable = append(usable, i)
			}
		}
		heldOut := make([]int, len(obs))
		for _, s := range got {
			lc.check(t, "cpcv", obs, usable, s.Train, s.Test, s.Purged)
			// Train, test and purged partition the usable observations.
			all := slices.Concat(s.Train, s.Test, s.Purged)
			slices.Sort(all)
			if !slices.Equal(all, usable) {
				t.Fatalf("seed %d split %d: train+test+purged != usable", seed, s.Index)
			}
			for _, j := range s.Test {
				heldOut[j]++
			}
			// Observations sharing a timestamp are never separated by a group
			// boundary: if one is held out, all of them are.
			testSet := map[int]bool{}
			for _, j := range s.Test {
				testSet[j] = true
			}
			for _, j := range usable {
				for _, i := range usable {
					if obs[i].At.Equal(obs[j].At) && testSet[i] != testSet[j] {
						t.Fatalf("seed %d split %d: tied observations %d and %d split between test and non-test", seed, s.Index, i, j)
					}
				}
			}
			// Windows cover exactly the test observations.
			for _, j := range s.Test {
				covered := false
				for _, w := range s.Windows {
					covered = covered || (!obs[j].At.Before(w.Start) && obs[j].At.Before(w.End))
				}
				if !covered {
					t.Fatalf("test observation %d outside every window", j)
				}
			}
		}
		phi, _ := folds.PathCount(cfg.Groups, cfg.TestGroups)
		for _, i := range usable {
			if heldOut[i] != phi {
				t.Fatalf("seed %d: observation %d held out %d times, want %d", seed, i, heldOut[i], phi)
			}
		}
	}
}

func TestCPCVPurgeMatchesBruteForce(t *testing.T) {
	// The scan stops early using the longest label; compare it with a direct
	// quadratic definition of "overlaps, is within the embargo of, or shares a
	// group with any test observation", in both directions.
	obs := genObs(9, 160, 15, 120, true)
	cfg := folds.CPCVConfig{Groups: 7, TestGroups: 3, Purge: 10 * time.Minute, Embargo: 12 * time.Minute}
	lc := leakCheck{purge: cfg.Purge, embargo: cfg.Embargo}
	for _, s := range mustCPCV(t, obs, cfg) {
		isTest := map[int]bool{}
		for _, j := range s.Test {
			isTest[j] = true
		}
		groups := map[string]bool{}
		for _, j := range s.Test {
			if g := obs[j].Group; g != "" {
				groups[g] = true
			}
		}
		purged := map[int]bool{}
		for _, p := range s.Purged {
			purged[p] = true
		}
		for i := range obs {
			if isTest[i] {
				continue
			}
			conflict := obs[i].Group != "" && groups[obs[i].Group]
			for _, j := range s.Test {
				if conflict {
					break
				}
				ei, ej := lc.eff(obs[i]), lc.eff(obs[j])
				switch {
				case ei.Before(obs[j].At):
					conflict = !(obs[j].At.Sub(ei) > cfg.Embargo)
				case ej.Before(obs[i].At):
					conflict = !(obs[i].At.Sub(ej) > cfg.Embargo)
				default:
					conflict = true
				}
			}
			// The scan-based purge is exact: an observation is purged if and only if
			// it conflicts pairwise with some test observation (label overlap, the
			// embargo gap, or a shared group).
			if conflict != purged[i] {
				t.Fatalf("split %d: observation %d conflicts=%v but purged=%v", s.Index, i, conflict, purged[i])
			}
		}
	}
}

func TestForEachCPCVStopsOnError(t *testing.T) {
	stop := errors.New("stop")
	calls := 0
	err := folds.ForEachCPCV(dailyObs(40), folds.CPCVConfig{Groups: 5, TestGroups: 2}, func(s folds.Split) error {
		calls++
		if calls == 3 {
			return stop
		}
		return nil
	})
	if !errors.Is(err, stop) || calls != 3 {
		t.Fatalf("err %v after %d calls", err, calls)
	}
}

func TestCPCVErrors(t *testing.T) {
	obs := dailyObs(40)
	for name, cfg := range map[string]folds.CPCVConfig{
		"one group":          {Groups: 1, TestGroups: 1},
		"no test groups":     {Groups: 4, TestGroups: 0},
		"all test groups":    {Groups: 4, TestGroups: 4},
		"negative purge":     {Groups: 4, TestGroups: 2, Purge: -1},
		"negative embargo":   {Groups: 4, TestGroups: 2, Embargo: -1},
		"negative max":       {Groups: 4, TestGroups: 2, MaxSplits: -1},
		"cap below C(N,k)":   {Groups: 8, TestGroups: 4, MaxSplits: 69},
		"default cap (huge)": {Groups: 40, TestGroups: 20},
	} {
		if _, err := folds.CPCV(obs, cfg); !errors.Is(err, folds.ErrInvalidConfig) && !errors.Is(err, folds.ErrTooManySplits) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// More groups than distinct decision times.
	ties := folds.FromTimes([]time.Time{day(0), day(0), day(0), day(1), day(1), day(1)})
	if _, err := folds.CPCV(ties, folds.CPCVConfig{Groups: 3, TestGroups: 1}); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("3 groups from 2 distinct times: %v", err)
	}
	// Purge so heavy that nothing is left to train on.
	if _, err := folds.CPCV(obs, folds.CPCVConfig{Groups: 4, TestGroups: 3, Purge: 40 * oneDay}); !errors.Is(err, folds.ErrInsufficientData) {
		t.Errorf("fully purged: %v", err)
	}
	unsorted := dailyObs(10)
	unsorted[0], unsorted[9] = unsorted[9], unsorted[0]
	if _, err := folds.CPCV(unsorted, folds.CPCVConfig{Groups: 4, TestGroups: 2}); !errors.Is(err, folds.ErrUnsorted) {
		t.Errorf("unsorted: %v", err)
	}
}

func TestCPCVExcludesHoldoutEnd(t *testing.T) {
	obs := dailyObs(40)
	for _, s := range mustCPCV(t, obs, folds.CPCVConfig{Groups: 4, TestGroups: 2, End: day(30)}) {
		for _, set := range [][]int{s.Train, s.Test, s.Purged} {
			for _, i := range set {
				if i >= 30 {
					t.Fatalf("split %d uses holdout observation %d", s.Index, i)
				}
			}
		}
		last := s.Windows[len(s.Windows)-1]
		if last.End.After(day(30)) {
			t.Fatalf("window runs past End: %v", last)
		}
	}
}

func TestPaths(t *testing.T) {
	for _, c := range []struct{ n, k int }{{4, 2}, {6, 2}, {6, 3}, {5, 1}, {8, 4}} {
		paths, err := folds.Paths(c.n, c.k)
		if err != nil {
			t.Fatal(err)
		}
		phi, _ := folds.PathCount(c.n, c.k)
		if len(paths) != phi {
			t.Fatalf("N=%d k=%d: %d paths, want %d", c.n, c.k, len(paths), phi)
		}
		// Splits in the same lexicographic order CPCV emits.
		var order [][]int
		forEach(c.n, c.k, func(g []int) { order = append(order, slices.Clone(g)) })
		used := map[[2]int]int{}
		for p, path := range paths {
			if len(path) != c.n {
				t.Fatalf("path %d has %d segments", p, len(path))
			}
			for g, seg := range path {
				if seg.Group != g {
					t.Fatalf("path %d segment %d is group %d", p, g, seg.Group)
				}
				if !slices.Contains(order[seg.Split], g) {
					t.Fatalf("path %d: split %d (%v) does not hold out group %d", p, seg.Split, order[seg.Split], g)
				}
				used[[2]int{g, seg.Split}]++
			}
		}
		// Every (group, holding split) pair is used by exactly one path.
		pairs := 0
		for s, groups := range order {
			for _, g := range groups {
				pairs++
				if used[[2]int{g, s}] != 1 {
					t.Fatalf("N=%d k=%d: (group %d, split %d) used %d times", c.n, c.k, g, s, used[[2]int{g, s}])
				}
			}
		}
		if pairs != len(used) {
			t.Fatalf("pairs %d vs used %d", pairs, len(used))
		}
	}
	// Worked case: N=4, k=2 -> 3 paths; group 0 is held out in splits {0,1},
	// {0,2}, {0,3} (indices 0, 1, 2), one per path.
	paths, _ := folds.Paths(4, 2)
	for p := 0; p < 3; p++ {
		if paths[p][0].Split != p {
			t.Fatalf("group 0 on path %d comes from split %d", p, paths[p][0].Split)
		}
	}
	if _, err := folds.Paths(4, 4); !errors.Is(err, folds.ErrInvalidConfig) {
		t.Fatalf("k == N: %v", err)
	}
}

func forEach(n, k int, f func([]int)) {
	idx := make([]int, k)
	for i := range idx {
		idx[i] = i
	}
	for {
		f(idx)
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

// CPCVGroups gives the groups the splits are made of: every split's test set
// is exactly the union of its test groups, and the groups partition the
// usable observations in order.
func TestCPCVGroupsAreTheSplitsBuildingBlocks(t *testing.T) {
	obs := dailyObs(103)
	cfg := folds.CPCVConfig{Groups: 6, TestGroups: 2, Purge: 24 * time.Hour, Embargo: 48 * time.Hour}
	groups, err := folds.CPCVGroups(obs, cfg)
	if err != nil {
		t.Fatal(err)
	}
	var all []int
	for _, g := range groups {
		all = append(all, g...)
	}
	want := make([]int, 103)
	for i := range want {
		want[i] = i
	}
	if !reflect.DeepEqual(all, want) {
		t.Fatalf("groups do not partition the observations in order: %v", groups)
	}
	for _, s := range mustCPCV(t, obs, cfg) {
		var test []int
		for _, g := range s.TestGroups {
			test = append(test, groups[g]...)
		}
		slices.Sort(test)
		if !reflect.DeepEqual(test, s.Test) {
			t.Fatalf("split %d: test %v is not groups %v", s.Index, s.Test, s.TestGroups)
		}
	}
	if _, err := folds.CPCVGroups(obs, folds.CPCVConfig{Groups: 1, TestGroups: 1}); !errors.Is(err, folds.ErrInvalidConfig) {
		t.Errorf("bad config: %v", err)
	}
}
