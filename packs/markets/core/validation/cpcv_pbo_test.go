package validation_test

import (
	"math"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/folds"
	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// CPCV with half the groups held out and no purge is exactly the symmetric
// split of CSCV, so feeding its splits to PBOPartitions reproduces PBO. The
// matrix has exactly groups*blockLength rows, because PBO drops leading
// remainder rows whereas CPCV spreads extra rows over its groups.
//
// CPCV enumerates test sets in lexicographic order and PBO enumerates
// in-sample sets, so the two logit sequences are mirror images: the PBO values
// and the sorted logits are compared.
func TestCPCVSplitsReproduceBlockPBO(t *testing.T) {
	const groups, blockLength, strategies = 8, 25, 15
	rows := groups * blockLength
	r := prng.New(41)
	m := make([][]float64, rows)
	times := make([]time.Time, rows)
	for i := range m {
		times[i] = start.AddDate(0, 0, i)
		m[i] = make([]float64, strategies)
		for j := range m[i] {
			m[i][j] = 0.01*r.NormFloat64() + 0.0004*float64(j)/strategies
		}
	}
	want, err := overfit.PBO(m, groups, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	splits, err := folds.CPCV(folds.FromTimes(times), folds.CPCVConfig{Groups: groups, TestGroups: groups / 2})
	if err != nil {
		t.Fatal(err)
	}
	parts := make([]overfit.Partition, len(splits))
	for i, s := range splits {
		parts[i] = overfit.Partition{InSample: s.Train, OutOfSample: s.Test}
	}
	got, err := overfit.PBOPartitions(m, parts, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	if got.Combinations != want.Combinations || got.PBO != want.PBO {
		t.Fatalf("PBO %g over %d splits, want %g over %d", got.PBO, got.Combinations, want.PBO, want.Combinations)
	}
	a, b := slices.Clone(got.Logits), slices.Clone(want.Logits)
	slices.Sort(a)
	slices.Sort(b)
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9 {
			t.Fatalf("sorted logit %d: %g vs %g", i, a[i], b[i])
		}
	}
	// The enumerations mirror each other: CPCV split i holds out the groups that
	// PBO's split (C-1-i) uses in-sample.
	for i := range got.Logits {
		if math.Abs(got.Logits[i]-want.Logits[len(want.Logits)-1-i]) > 1e-9 {
			t.Fatalf("logit %d does not mirror PBO's %d", i, len(want.Logits)-1-i)
		}
	}
}

// Purged splits feed PBO as well: the training side is smaller, the logits
// stay finite and PBO is a probability. On pure noise the answer is not
// degenerate.
func TestPurgedCPCVSplitsFeedPBO(t *testing.T) {
	const groups, rows, strategies = 8, 400, 20
	r := prng.New(8)
	m := make([][]float64, rows)
	times := make([]time.Time, rows)
	for i := range m {
		times[i] = start.AddDate(0, 0, i)
		m[i] = make([]float64, strategies)
		for j := range m[i] {
			m[i][j] = 0.01 * r.NormFloat64()
		}
	}
	splits, err := folds.CPCV(folds.WithHorizon(times, 3*24*time.Hour), folds.CPCVConfig{
		Groups: groups, TestGroups: groups / 2, Purge: 3 * 24 * time.Hour, Embargo: 24 * time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	parts := make([]overfit.Partition, len(splits))
	purged := 0
	for i, s := range splits {
		parts[i] = overfit.Partition{InSample: s.Train, OutOfSample: s.Test}
		purged += len(s.Purged)
	}
	if purged == 0 {
		t.Fatal("nothing was purged")
	}
	res, err := overfit.PBOPartitions(m, parts, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	if res.PBO < 0 || res.PBO > 1 || res.Combinations != 70 {
		t.Fatalf("%+v", res)
	}
	for _, l := range res.Logits {
		if math.IsNaN(l) || math.IsInf(l, 0) {
			t.Fatalf("logit %v", l)
		}
	}
	if res.PBO < 0.1 || res.PBO > 0.9 {
		t.Fatalf("noise PBO %g is degenerate", res.PBO)
	}
}
