package overfit_test

import (
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/validation/internal/prng"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

func TestPBOAntiPersistentIsOne(t *testing.T) {
	// Strategy 0 earns +1 in the first half and -1 in the second; strategy 1 the
	// reverse. Whatever wins in-sample loses out-of-sample, so every split has
	// the IS-best at OOS rank 1 of 2: w = 1/3, lambda = ln(.5) < 0, PBO = 1.
	rows := make([][]float64, 8)
	for i := range rows {
		if i < 4 {
			rows[i] = []float64{1, -1}
		} else {
			rows[i] = []float64{-1, 1}
		}
	}
	r, err := overfit.PBO(rows, 2, overfit.MetricMean)
	if err != nil {
		t.Fatal(err)
	}
	if r.PBO != 1 || r.Combinations != 2 {
		t.Fatalf("%+v", r)
	}
	for _, l := range r.Logits {
		near(t, "lambda", l, math.Log(0.5), 1e-12)
	}
	if r.Label != overfit.Label {
		t.Fatal("missing diagnostic label")
	}
	// S=4: C(4,2)=6 splits; by symmetry every split is <= 0 (hand: complementary
	// block pairs have opposite sign or tie, ties give w=1/2, lambda=0).
	r4, err := overfit.PBO(rows, 4, overfit.MetricMean)
	if err != nil {
		t.Fatal(err)
	}
	if r4.Combinations != 6 || r4.PBO != 1 {
		t.Fatalf("%+v", r4)
	}
}

func TestPBODominantStrategyIsZero(t *testing.T) {
	// Strategy 0 beats strategy 1 in every block: IS-best is OOS-best,
	// rank 2 of 2, w = 2/3, lambda = ln 2 > 0, PBO = 0.
	rows := make([][]float64, 8)
	for i := range rows {
		rows[i] = []float64{1 + 0.01*float64(i%2), 0}
	}
	for _, m := range []overfit.Metric{overfit.MetricMean, overfit.MetricSharpe} {
		r, err := overfit.PBO(rows, 4, m)
		if err != nil {
			t.Fatal(err)
		}
		if r.PBO != 0 {
			t.Fatalf("%s: %+v", m, r)
		}
		near(t, "lambda", r.Logits[0], math.Log(2), 1e-12)
	}
}

func TestPBOValidation(t *testing.T) {
	rows := [][]float64{{1, 2}, {1, 2}, {1, 2}, {1, 2}}
	if _, err := overfit.PBO(rows, 3, overfit.MetricMean); !errors.Is(err, overfit.ErrInvalidInput) {
		t.Fatalf("odd S accepted: %v", err)
	}
	if _, err := overfit.PBO(rows, 18, overfit.MetricMean); err == nil {
		t.Fatal("S above the cap accepted")
	}
	if _, err := overfit.PBO(rows, 4, overfit.MetricMean); err == nil {
		t.Fatal("too few rows accepted")
	}
	if _, err := overfit.PBO([][]float64{{1}, {1}, {1}, {1}}, 2, overfit.MetricMean); err == nil {
		t.Fatal("single strategy accepted")
	}
	if _, err := overfit.PBO([][]float64{{1, 2}, {1}, {1, 2}, {1, 2}}, 2, overfit.MetricMean); err == nil {
		t.Fatal("ragged accepted")
	}
	if _, err := overfit.PBO([][]float64{{1, 2}, {1, math.NaN()}, {1, 2}, {1, 2}}, 2, overfit.MetricMean); err == nil {
		t.Fatal("NaN accepted")
	}
	if _, err := overfit.PBO(rows, 2, "bogus"); err == nil {
		t.Fatal("bad metric accepted")
	}
}

// Hand-built S=2 case (rows 0-3 are block 0, rows 4-7 block 1), mean metric,
// three columns:
//
//	col0: 0.01 in block 0, 0.03 in block 1
//	col1: 0.01 in block 0, 0.00 in block 1
//	col2: -0.01 throughout
//
// Split IS=block 0: col0 and col1 tie for the in-sample best (0.01); OOS
// (block 1) the means are 0.03, 0.00, -0.01, so their ranks are 3 and 2. The
// tie must not resolve to column 0 (rank 3, w=0.75): the mean rank 2.5 gives
// w = 2.5/4 = 0.625. Split IS=block 1: col0 is the unique best (0.03), OOS
// (block 0) the means are 0.01, 0.01, -0.01, so col0 has tied rank 2.5, w =
// 0.625. Both logits are ln(0.625/0.375). Swapping col0 and col1 must not
// change the result.
func TestPBOTieBreakIsIndexIndependent(t *testing.T) {
	mk := func(swap bool) [][]float64 {
		rows := make([][]float64, 8)
		for i := range rows {
			c0, c1 := 0.01, 0.01
			if i >= 4 {
				c0, c1 = 0.03, 0.00
			}
			if swap {
				c0, c1 = c1, c0
			}
			rows[i] = []float64{c0, c1, -0.01}
		}
		return rows
	}
	want := math.Log(0.625 / 0.375)
	for _, swap := range []bool{false, true} {
		r, err := overfit.PBO(mk(swap), 2, overfit.MetricMean)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Logits) != 2 {
			t.Fatalf("%d splits", len(r.Logits))
		}
		for _, l := range r.Logits {
			if math.Abs(l-want) > 1e-12 {
				t.Fatalf("swap=%v: logits %v, want both %v", swap, r.Logits, want)
			}
		}
	}
}

// Bailey, Borwein, Lopez de Prado and Zhu (2017), Section 2.1: with N = 3
// strategies, in-sample Sharpe ratios R = (0.5, 1.1, 0.7) and out-of-sample
// ratios (0.6, 0.7, 1.3), the rankings are r = (1, 3, 2) and rbar = (1, 2, 3).
// The in-sample best is strategy 2 (rank N = 3); its out-of-sample rank is 2,
// so the relative rank is w = 2/(N+1) = 0.5 and the logit is
// lambda = ln(w/(1-w)) = 0, which PBO counts as overfit (lambda <= 0).
//
// The example is encoded as one S=2 split of a mean-metric matrix whose block
// means are exactly those performances.
func TestPBOPublishedRankingExample(t *testing.T) {
	inSample := []float64{0.5, 1.1, 0.7}
	outSample := []float64{0.6, 0.7, 1.3}
	rows := [][]float64{inSample, inSample, outSample, outSample}
	// S=2: rows 0-1 form block 0 (the paper's in-sample), rows 2-3 block 1.
	r, err := overfit.PBO(rows, 2, overfit.MetricMean)
	if err != nil {
		t.Fatal(err)
	}
	if r.Combinations != 2 || r.Strategies != 3 || r.BlockLength != 2 {
		t.Fatalf("%+v", r)
	}
	// The split with block 0 in-sample is the paper's example: lambda = 0.
	near(t, "paper split lambda", r.Logits[0], 0, 1e-12)
	// The complementary split (block 1 in-sample): strategy 2 (1.3) is best in
	// sample; out of sample it scores 0.7, rank 2 of 3, so lambda is 0 again.
	near(t, "complement lambda", r.Logits[1], 0, 1e-12)
	// lambda <= 0 counts as overfit: both splits count.
	if r.PBO != 1 {
		t.Fatalf("PBO = %g, want 1 (lambda = 0 counts as overfit)", r.PBO)
	}
}

// Section 2.2 of the same paper: C(S, S/2) combinations; for S = 16 the paper
// prints "12,780", but C(16,8) = 12,870 (the figure the implementation
// enumerates), and Figure 1 shows the six combinations for S = 4.
func TestPBOEnumeratesAllSymmetricCombinations(t *testing.T) {
	for _, c := range []struct{ s, want int }{{2, 2}, {4, 6}, {6, 20}, {8, 70}, {10, 252}, {16, 12870}} {
		rows := make([][]float64, c.s*2)
		for i := range rows {
			rows[i] = []float64{0.001 * float64(i%5), 0.001 * float64((i+2)%7), -0.0005}
		}
		r, err := overfit.PBO(rows, c.s, overfit.MetricMean)
		if err != nil {
			t.Fatal(err)
		}
		if r.Combinations != c.want || len(r.Logits) != c.want {
			t.Fatalf("S=%d: %d combinations, want %d", c.s, r.Combinations, c.want)
		}
	}
}

func TestPBORemainderRowsAreDroppedFromTheStart(t *testing.T) {
	// 9 rows, S=2 -> block length 4 and the first row is dropped. A huge
	// outlier in row 0 must not change the answer.
	mk := func(first float64) [][]float64 {
		rows := make([][]float64, 9)
		for i := range rows {
			rows[i] = []float64{0.01 * float64(i%3), 0.02 * float64((i+1)%4), 0.005}
		}
		rows[0] = []float64{first, -first, 0}
		return rows
	}
	a, err := overfit.PBO(mk(0), 2, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := overfit.PBO(mk(1e6), 2, overfit.MetricSharpe)
	if a.BlockLength != 4 || !reflect.DeepEqual(a.Logits, b.Logits) {
		t.Fatalf("%+v vs %+v", a, b)
	}
}

func randomMatrix(seed uint64, t, n int) [][]float64 {
	r := prng.New(seed)
	m := make([][]float64, t)
	for i := range m {
		m[i] = make([]float64, n)
		for j := range m[i] {
			m[i][j] = 0.01 * r.NormFloat64()
		}
	}
	return m
}

func TestPBOInvariances(t *testing.T) {
	m := randomMatrix(3, 240, 12)
	base, err := overfit.PBO(m, 8, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	// Column order does not matter.
	perm := make([][]float64, len(m))
	for i, row := range m {
		p := make([]float64, len(row))
		for j := range row {
			p[(j*5+3)%len(row)] = row[j] // 5 is coprime to 12
		}
		perm[i] = p
	}
	got, _ := overfit.PBO(perm, 8, overfit.MetricSharpe)
	if !reflect.DeepEqual(base.Logits, got.Logits) || base.PBO != got.PBO {
		t.Fatal("column permutation changed PBO")
	}
	// A common positive scale does not change Sharpe ranks.
	scaled := make([][]float64, len(m))
	for i, row := range m {
		scaled[i] = make([]float64, len(row))
		for j, v := range row {
			scaled[i][j] = v * 7
		}
	}
	gs, _ := overfit.PBO(scaled, 8, overfit.MetricSharpe)
	if base.PBO != gs.PBO {
		t.Fatalf("scale changed PBO: %g vs %g", base.PBO, gs.PBO)
	}
	// A common additive shift does not change mean ranks.
	mb, _ := overfit.PBO(m, 8, overfit.MetricMean)
	shifted := make([][]float64, len(m))
	for i, row := range m {
		shifted[i] = make([]float64, len(row))
		for j, v := range row {
			shifted[i][j] = v + 0.5
		}
	}
	gm, _ := overfit.PBO(shifted, 8, overfit.MetricMean)
	if mb.PBO != gm.PBO {
		t.Fatalf("shift changed mean-rank PBO: %g vs %g", mb.PBO, gm.PBO)
	}
	// Determinism.
	again, _ := overfit.PBO(m, 8, overfit.MetricSharpe)
	if !reflect.DeepEqual(base, again) {
		t.Fatal("not deterministic")
	}
	// PBO is a probability and every logit is finite for noisy data.
	if base.PBO < 0 || base.PBO > 1 {
		t.Fatal(base.PBO)
	}
	for _, l := range base.Logits {
		if math.IsNaN(l) || math.IsInf(l, 0) {
			t.Fatalf("logit %v", l)
		}
	}
}

// PBOPartitions on the symmetric block splits reproduces PBO exactly.
func TestPBOPartitionsAgreeWithBlockPBO(t *testing.T) {
	const s, bl = 6, 10
	m := randomMatrix(17, s*bl, 9)
	want, err := overfit.PBO(m, s, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	var parts []overfit.Partition
	for mask := 0; mask < 1<<s; mask++ {
		if popcount(mask) != s/2 {
			continue
		}
		parts = append(parts, blockPartition(mask, s, bl))
	}
	// PBO enumerates in-sample sets in lexicographic order of block indices;
	// order the masks the same way by sorting on the index list.
	parts = lexicographic(parts, bl)
	got, err := overfit.PBOPartitions(m, parts, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	if got.Combinations != want.Combinations || got.PBO != want.PBO {
		t.Fatalf("PBO %g/%d vs %g/%d", got.PBO, got.Combinations, want.PBO, want.Combinations)
	}
	for i := range want.Logits {
		near(t, "logit", got.Logits[i], want.Logits[i], 1e-9)
	}
}

func popcount(x int) int {
	c := 0
	for ; x != 0; x &= x - 1 {
		c++
	}
	return c
}

func blockPartition(mask, s, bl int) overfit.Partition {
	var p overfit.Partition
	for b := 0; b < s; b++ {
		for i := 0; i < bl; i++ {
			if mask>>b&1 == 1 {
				p.InSample = append(p.InSample, b*bl+i)
			} else {
				p.OutOfSample = append(p.OutOfSample, b*bl+i)
			}
		}
	}
	return p
}

// lexicographic orders partitions by the sorted block indices of their
// in-sample sets, the enumeration order of overfit.PBO.
func lexicographic(parts []overfit.Partition, bl int) []overfit.Partition {
	key := func(p overfit.Partition) []int {
		var k []int
		last := -1
		for _, i := range p.InSample {
			if b := i / bl; b != last {
				k = append(k, b)
				last = b
			}
		}
		return k
	}
	less := func(a, b []int) bool {
		for i := range a {
			if a[i] != b[i] {
				return a[i] < b[i]
			}
		}
		return false
	}
	out := append([]overfit.Partition(nil), parts...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && less(key(out[j]), key(out[j-1])); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func TestPBOPartitionsValidation(t *testing.T) {
	m := randomMatrix(1, 20, 3)
	ok := overfit.Partition{InSample: []int{0, 1, 2, 3}, OutOfSample: []int{10, 11, 12}}
	if _, err := overfit.PBOPartitions(m, []overfit.Partition{ok}, overfit.MetricSharpe); err != nil {
		t.Fatal(err)
	}
	bad := map[string]overfit.Partition{
		"empty in":      {InSample: nil, OutOfSample: []int{1, 2}},
		"empty out":     {InSample: []int{1, 2}, OutOfSample: nil},
		"overlap":       {InSample: []int{1, 2}, OutOfSample: []int{2, 3}},
		"out of range":  {InSample: []int{1, 2}, OutOfSample: []int{3, 20}},
		"negative":      {InSample: []int{-1, 2}, OutOfSample: []int{3, 4}},
		"duplicate":     {InSample: []int{1, 1}, OutOfSample: []int{3, 4}},
		"one row (std)": {InSample: []int{1}, OutOfSample: []int{3, 4}},
	}
	for name, p := range bad {
		if _, err := overfit.PBOPartitions(m, []overfit.Partition{p}, overfit.MetricSharpe); !errors.Is(err, overfit.ErrInvalidInput) {
			t.Fatalf("%s accepted: %v", name, err)
		}
	}
	if _, err := overfit.PBOPartitions(m, nil, overfit.MetricSharpe); err == nil {
		t.Fatal("no partitions accepted")
	}
	// One row is enough for the mean metric.
	if _, err := overfit.PBOPartitions(m, []overfit.Partition{{InSample: []int{1}, OutOfSample: []int{3}}}, overfit.MetricMean); err != nil {
		t.Fatal(err)
	}
}

// ---- planted and null sanity checks ------------------------------------------

// trialMatrix is T periods of N independent N(0, 1%) strategies; column
// planted (if >= 0) gets an extra per-period drift.
func trialMatrix(seed uint64, t, n int, drift float64, planted int) [][]float64 {
	r := prng.New(seed)
	m := make([][]float64, t)
	for i := range m {
		m[i] = make([]float64, n)
		for j := range m[i] {
			m[i][j] = 0.01 * r.NormFloat64()
			if j == planted {
				m[i][j] += drift
			}
		}
	}
	return m
}

// selectBest returns the DSR (over all columns as trials) and PBO of the
// best-Sharpe column.
func selectBest(t *testing.T, m [][]float64) (dsr, pbo float64) {
	t.Helper()
	n := len(m[0])
	srs := make([]float64, n)
	best := 0
	for j := range srs {
		sr, err := overfit.Sharpe(column(m, j))
		if err != nil {
			t.Fatal(err)
		}
		srs[j] = sr
		if sr > srs[best] {
			best = j
		}
	}
	d, err := overfit.DeflatedSharpeOf(column(m, best), srs)
	if err != nil {
		t.Fatal(err)
	}
	p, err := overfit.PBO(m, 8, overfit.MetricSharpe)
	if err != nil {
		t.Fatal(err)
	}
	return d.DSR, p.PBO
}

// Null: 100 trials of i.i.d. zero-mean returns. The best of 100 looks
// impressive on its own (PSR against zero is ~0.99) but is exactly what the
// maximum of 100 noise draws looks like, so the DSR hovers near 0.5 (the best
// trial's Sharpe is about SR0) and never approaches 0.95, and the in-sample
// winner is no better than a coin flip out of sample (PBO ~ 0.5).
// Values over seeds 1..10: mean DSR 0.57 (max 0.83), mean PBO 0.49
// (range 0.19 to 0.81).
func TestNullTrialsAreNotSignificant(t *testing.T) {
	var dsrSum, pboSum float64
	const seeds = 10
	for seed := uint64(1); seed <= seeds; seed++ {
		d, p := selectBest(t, trialMatrix(seed, 500, 100, 0, -1))
		if d >= 0.9 {
			t.Errorf("seed %d: null DSR %g reaches 0.9", seed, d)
		}
		if p < 0.1 || p > 0.95 {
			t.Errorf("seed %d: null PBO %g far from 0.5", seed, p)
		}
		dsrSum += d
		pboSum += p
	}
	if m := dsrSum / seeds; !(m > 0.4 && m < 0.75) {
		t.Errorf("mean null DSR %g, want about 0.5-0.6", m)
	}
	if m := pboSum / seeds; !(m > 0.35 && m < 0.65) {
		t.Errorf("mean null PBO %g, want about 0.5", m)
	}
}

// Planted: one of the 100 trials has a strong drift (0.3 per-period Sharpe).
// It is selected, survives deflation even though its presence inflates the
// trial-Sharpe variance and hence SR0, and the in-sample winner stays a winner
// out of sample. Over seeds 1..10 the DSR is >= 0.997 and PBO <= 0.014.
func TestPlantedDriftSurvivesDeflation(t *testing.T) {
	for seed := uint64(1); seed <= 10; seed++ {
		d, p := selectBest(t, trialMatrix(seed, 500, 100, 0.003, 7))
		if d < 0.99 {
			t.Errorf("seed %d: planted DSR %g", seed, d)
		}
		if p > 0.05 {
			t.Errorf("seed %d: planted PBO %g", seed, p)
		}
	}
}

// A weaker plant is separated from the null in distribution: mean DSR and PBO
// sit between the null and the strong plant.
func TestWeakerPlantIsIntermediate(t *testing.T) {
	var dsr, pbo float64
	for seed := uint64(1); seed <= 10; seed++ {
		d, p := selectBest(t, trialMatrix(seed, 500, 100, 0.002, 7))
		dsr += d / 10
		pbo += p / 10
	}
	if !(dsr > 0.85 && dsr < 0.99) || !(pbo > 0.02 && pbo < 0.25) {
		t.Fatalf("mean DSR %g PBO %g", dsr, pbo)
	}
}
