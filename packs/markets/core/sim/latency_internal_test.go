// From dedun/core/sim/latency_internal_test.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"testing"
	"time"
)

// TestSplitMixKnownAnswers checks the draw generator against the published
// SplitMix64 outputs (Vigna's splitmix64.c; the same vectors pin
// core/validation's generator).
func TestSplitMixKnownAnswers(t *testing.T) {
	cases := []struct {
		seed uint64
		want []uint64
	}{
		{0, []uint64{0xe220a8397b1dcdaf, 0x6e789e6aa1b965f4, 0x06c45d188009454f, 0xf88bb8a8724c81ec, 0x1b39896a51a8749b}},
		{1234567, []uint64{0x599ed017fb08fc85, 0x2c73f08458540fa5, 0x883ebce5a3f27c77, 0x3fbef740e9177b3f, 0xe3b8346708cb5ecd}},
	}
	for _, c := range cases {
		for k, want := range c.want {
			if got := splitmixAt(c.seed, uint64(k)); got != want {
				t.Errorf("seed %d output %d = %#x, want %#x", c.seed, k, got, want)
			}
		}
	}
}

func TestDelayQuantileFunction(t *testing.T) {
	ms := time.Millisecond
	top := uint64(1)<<unitBits - 1
	half := uint64(1) << (unitBits - 1)
	cases := []struct {
		d    Delay
		u    uint64
		want time.Duration
	}{
		{Delay{}, half, 0},
		{FixedDelay(7 * ms), top, 7 * ms},
		{UniformDelay(10*ms, 30*ms), 0, 10 * ms},
		{UniformDelay(10*ms, 30*ms), half, 20 * ms},
		// Just below 1: 30ms less one part in 2^53 of 20ms, truncated.
		{UniformDelay(10*ms, 30*ms), top, 30*ms - 1},
		// Three points: the median is the middle quantile, a quarter is
		// halfway up the first segment.
		{Delay{Quantiles: []time.Duration{0, 10 * ms, 100 * ms}}, half, 10 * ms},
		{Delay{Quantiles: []time.Duration{0, 10 * ms, 100 * ms}}, half / 2, 5 * ms},
		{Delay{Quantiles: []time.Duration{0, 10 * ms, 100 * ms}}, half + half/2, 55 * ms},
	}
	for _, c := range cases {
		if got := c.d.at(c.u); got != c.want {
			t.Errorf("%v at %d = %s, want %s", c.d.Quantiles, c.u, got, c.want)
		}
	}
}

// TestEmpiricalQuantilesType7 checks against the type 7 definition worked by
// hand: for 1..10 ms, h = 9p, so p = 1/4 is 3.25 ms and p = 3/4 is 7.75 ms.
func TestEmpiricalQuantilesType7(t *testing.T) {
	var sorted []time.Duration
	for i := 1; i <= 10; i++ {
		sorted = append(sorted, time.Duration(i)*time.Millisecond)
	}
	got := empiricalQuantiles(sorted, 5)
	want := []time.Duration{1000000, 3250000, 5500000, 7750000, 10000000}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("quantiles %v, want %v", got, want)
		}
	}
	if one := empiricalQuantiles([]time.Duration{4}, 3); one[0] != 4 || one[2] != 4 {
		t.Errorf("one sample: %v", one)
	}
}
