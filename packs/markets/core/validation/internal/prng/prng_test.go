package prng

import (
	"math"
	"testing"
)

// Known answers below were produced by compiling a line-for-line transcription
// of the public-domain reference implementations by Blackman and Vigna
// (splitmix64.c and xoshiro256starstar.c) and printing the outputs; an
// independent Python transcription of the same algorithms agrees with them.
// The SplitMix64 outputs for seed 0 (0xe220a8397b1dcdaf, ...) and the
// xoshiro256** outputs for the explicit state {1, 2, 3, 4} (11520, 0,
// 1509978240, ...) are the commonly quoted reference streams.

func TestSplitMix64KnownAnswers(t *testing.T) {
	cases := []struct {
		seed uint64
		want []uint64
	}{
		{0, []uint64{0xe220a8397b1dcdaf, 0x6e789e6aa1b965f4, 0x06c45d188009454f, 0xf88bb8a8724c81ec, 0x1b39896a51a8749b}},
		{1234567, []uint64{0x599ed017fb08fc85, 0x2c73f08458540fa5, 0x883ebce5a3f27c77, 0x3fbef740e9177b3f, 0xe3b8346708cb5ecd}},
		{0xdeadbeefcafef00d, []uint64{0x901d4f652fb472cb, 0xa7ce246440f74527, 0x19b40bbbb9380d34, 0xe7a86dc5be618392, 0x7366ce945d00e82c}},
	}
	for _, c := range cases {
		sm := NewSplitMix64(c.seed)
		for i, want := range c.want {
			if got := sm.Next(); got != want {
				t.Fatalf("seed %#x output %d = %#016x, want %#016x", c.seed, i, got, want)
			}
		}
	}
}

func TestXoshiro256StarStarKnownAnswersExplicitState(t *testing.T) {
	r := FromState([4]uint64{1, 2, 3, 4})
	want := []uint64{
		11520, 0, 1509978240, 1215971899390074240, 1216172134540287360,
		607988272756665600, 16172922978634559625, 8476171486693032832,
		10595114339597558777, 2904607092377533576,
	}
	for i, w := range want {
		if got := r.Uint64(); got != w {
			t.Fatalf("output %d = %d, want %d", i, got, w)
		}
	}
}

func TestSeededStreamKnownAnswers(t *testing.T) {
	cases := []struct {
		seed uint64
		want []uint64
	}{
		{0, []uint64{0x99ec5f36cb75f2b4, 0xbf6e1f784956452a, 0x1a5f849d4933e6e0, 0x6aa594f1262d2d2c, 0xbba5ad4a1f842e59}},
		{1234567, []uint64{0x30a3a1c363600467, 0x19405f0f579929ca, 0x115beaac046ddbd9, 0xeb17caf48f27d7f6, 0xa0c94fe1cce9d136}},
		{0xdeadbeefcafef00d, []uint64{0x9e32cfb5bb93eebb, 0x16006bd9d4ac0014, 0x8ada5d6d34b6538e, 0x7c327ca32346a238, 0xc43a6d6a3492ced2}},
	}
	for _, c := range cases {
		r := New(c.seed)
		for i, want := range c.want {
			if got := r.Uint64(); got != want {
				t.Fatalf("seed %#x output %d = %#016x, want %#016x", c.seed, i, got, want)
			}
		}
	}
	// The seeded state is the first four SplitMix64 outputs.
	r := New(1234567)
	want := [4]uint64{0x599ed017fb08fc85, 0x2c73f08458540fa5, 0x883ebce5a3f27c77, 0x3fbef740e9177b3f}
	if r.s != want {
		t.Fatalf("state = %#x, want %#x", r.s, want)
	}
}

// Bounded draws are part of the reproducibility contract: the reference is a
// transcription of Lemire's nearly-divisionless algorithm over the same stream.
func TestBoundedKnownAnswers(t *testing.T) {
	r := New(42)
	ranges := []uint64{10, 7, 1000000007, 3, 1, 12345678901234567}
	want := []uint64{
		0, 2, 680043415, 2, 0, 9502956216130707,
		7, 5, 761374386, 1, 0, 3588614310470886,
		8, 2, 711149949, 2, 0, 10510988591021835,
	}
	for i, w := range want {
		if got := r.Uint64N(ranges[i%len(ranges)]); got != w {
			t.Fatalf("draw %d (range %d) = %d, want %d", i, ranges[i%len(ranges)], got, w)
		}
	}
}

func TestFloat64KnownAnswers(t *testing.T) {
	r := New(7)
	want := []float64{0.7005764821796896, 0.27875122947378428, 0.83962746187641979, 0.98109772501493508}
	for i, w := range want {
		if got := r.Float64(); got != w {
			t.Fatalf("output %d = %.17g, want %.17g", i, got, w)
		}
	}
}

func TestZeroStateIsReplaced(t *testing.T) {
	r := FromState([4]uint64{})
	if r.s == ([4]uint64{}) {
		t.Fatal("all-zero state kept")
	}
	if got, want := r.Uint64(), New(0).Uint64(); got != want {
		t.Fatalf("replacement state differs from New(0): %#x vs %#x", got, want)
	}
	// Every seed, including zero, yields a live generator.
	for _, seed := range []uint64{0, 1, math.MaxUint64} {
		r := New(seed)
		var or uint64
		for i := 0; i < 8; i++ {
			or |= r.Uint64()
		}
		if or == 0 {
			t.Fatalf("seed %d produced only zeros", seed)
		}
	}
}

func TestDeterministicAndIndependentOfCallOrder(t *testing.T) {
	a, b := New(99), New(99)
	for i := 0; i < 1000; i++ {
		if a.Uint64() != b.Uint64() {
			t.Fatalf("streams diverge at %d", i)
		}
	}
	c := New(100)
	same := 0
	d := New(99)
	for i := 0; i < 100; i++ {
		if c.Uint64() == d.Uint64() {
			same++
		}
	}
	if same > 0 {
		t.Fatalf("adjacent seeds share %d of 100 outputs", same)
	}
}

func TestIntNIsUniform(t *testing.T) {
	// 7 does not divide 2^64, so a plain modulo would be biased; chi-square on
	// 70000 draws has 6 degrees of freedom and a 0.999 quantile of 22.46.
	const n, draws = 7, 70000
	r := New(2024)
	var count [n]float64
	for i := 0; i < draws; i++ {
		v := r.IntN(n)
		if v < 0 || v >= n {
			t.Fatalf("out of range: %d", v)
		}
		count[v]++
	}
	var chi float64
	exp := float64(draws) / n
	for _, c := range count {
		chi += (c - exp) * (c - exp) / exp
	}
	if chi > 22.46 {
		t.Fatalf("chi-square %.2f over 6 df exceeds the 0.999 quantile", chi)
	}
}

func TestFloat64RangeAndMean(t *testing.T) {
	r := New(5)
	var sum float64
	const n = 100000
	for i := 0; i < n; i++ {
		v := r.Float64()
		if v < 0 || v >= 1 {
			t.Fatalf("Float64 = %v outside [0,1)", v)
		}
		sum += v
	}
	// sd of the mean is sqrt(1/12/n) = 0.000913; 5 sd is 0.0046.
	if m := sum / n; math.Abs(m-0.5) > 0.0046 {
		t.Fatalf("mean %v", m)
	}
}

func TestNormFloat64Moments(t *testing.T) {
	r := New(11)
	const n = 200000
	var s1, s2, s3, s4 float64
	for i := 0; i < n; i++ {
		v := r.NormFloat64()
		s1 += v
		s2 += v * v
		s3 += v * v * v
		s4 += v * v * v * v
	}
	mean := s1 / n
	variance := s2/n - mean*mean
	if math.Abs(mean) > 5/math.Sqrt(n) {
		t.Fatalf("mean %v", mean)
	}
	if math.Abs(variance-1) > 5*math.Sqrt(2.0/n) {
		t.Fatalf("variance %v", variance)
	}
	if skew := s3 / n; math.Abs(skew) > 5*math.Sqrt(15.0/n) {
		t.Fatalf("third moment %v", skew)
	}
	if k := s4 / n; math.Abs(k-3) > 5*math.Sqrt(96.0/n) {
		t.Fatalf("fourth moment %v", k)
	}
}

func TestPanicsOnBadBounds(t *testing.T) {
	for name, f := range map[string]func(){
		"IntN(0)":    func() { New(1).IntN(0) },
		"IntN(-1)":   func() { New(1).IntN(-1) },
		"Uint64N(0)": func() { New(1).Uint64N(0) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s did not panic", name)
				}
			}()
			f()
		}()
	}
}
