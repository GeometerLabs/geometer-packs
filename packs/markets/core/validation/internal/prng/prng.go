// Package prng is a small, seeded, platform-independent pseudo-random number
// generator for resampling and tests.
//
// Core forbids math/rand and crypto/rand, and a bootstrap must be exactly
// reproducible from a seed on every machine and Go version, so the generator
// is implemented here from its published definition rather than imported.
//
// The generator is xoshiro256** (Blackman and Vigna, "Scrambled Linear
// Pseudorandom Number Generators", ACM TOMS 47(4), 2021), seeded by expanding
// one 64-bit seed with SplitMix64 (Steele, Lea and Flood, "Fast Splittable
// Pseudorandom Number Generators", OOPSLA 2014; the form used here is
// Vigna's public-domain splitmix64.c).
//
// Invariants:
//   - The output stream is a pure function of the seed. It never reads a clock,
//     the environment or any global state, and the package holds no
//     package-level mutable state.
//   - A Source is not safe for concurrent use; give each goroutine its own.
//   - Bounded integers use Lemire's nearly-divisionless method (Lemire, "Fast
//     Random Integer Generation in an Interval", ACM TOMACS 29(1), 2019), so
//     they are exactly uniform and never use a biased modulo.
//   - The generator is not cryptographic and must never be used for secrets.
//
// Floating-point outputs (Float64, NormFloat64) are exact functions of the
// integer stream; NormFloat64 additionally uses math.Log and math.Sqrt, whose
// last-bit results can in principle differ between architectures. Integer
// outputs never do.
package prng

import (
	"math"
	"math/bits"
)

// SplitMix64 is the SplitMix64 generator. It is used here only to expand a
// seed into the larger xoshiro state, but is exported for known-answer tests.
type SplitMix64 struct{ state uint64 }

// NewSplitMix64 returns a SplitMix64 generator whose first output is
// determined by seed.
func NewSplitMix64(seed uint64) *SplitMix64 { return &SplitMix64{state: seed} }

// Next returns the next 64-bit output.
func (s *SplitMix64) Next() uint64 {
	s.state += 0x9e3779b97f4a7c15
	z := s.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// Source is a xoshiro256** generator.
type Source struct{ s [4]uint64 }

// New returns a Source seeded from seed: the four state words are the first
// four SplitMix64 outputs of the seed. Every seed, including zero, is valid.
func New(seed uint64) *Source {
	sm := NewSplitMix64(seed)
	return &Source{s: [4]uint64{sm.Next(), sm.Next(), sm.Next(), sm.Next()}}
}

// FromState returns a Source with exactly the given state words. It exists for
// known-answer tests against the reference implementation. An all-zero state
// is the one invalid xoshiro state (it would emit zeros forever), so it is
// replaced by the state of New(0).
func FromState(s [4]uint64) *Source {
	if s == ([4]uint64{}) {
		return New(0)
	}
	return &Source{s: s}
}

// Uint64 returns the next 64-bit output.
func (r *Source) Uint64() uint64 {
	s := &r.s
	result := bits.RotateLeft64(s[1]*5, 7) * 9
	t := s[1] << 17
	s[2] ^= s[0]
	s[3] ^= s[1]
	s[1] ^= s[2]
	s[0] ^= s[3]
	s[2] ^= t
	s[3] = bits.RotateLeft64(s[3], 45)
	return result
}

// Float64 returns a uniform value in [0, 1) with 53 random bits.
func (r *Source) Float64() float64 {
	return float64(r.Uint64()>>11) * (1.0 / (1 << 53))
}

// Uint64N returns a uniform integer in [0, n). It panics if n is zero.
func (r *Source) Uint64N(n uint64) uint64 {
	if n == 0 {
		panic("prng: Uint64N with n == 0")
	}
	hi, lo := bits.Mul64(r.Uint64(), n)
	if lo < n {
		threshold := -n % n // 2^64 mod n
		for lo < threshold {
			hi, lo = bits.Mul64(r.Uint64(), n)
		}
	}
	return hi
}

// IntN returns a uniform integer in [0, n). It panics if n <= 0.
func (r *Source) IntN(n int) int {
	if n <= 0 {
		panic("prng: IntN with n <= 0")
	}
	return int(r.Uint64N(uint64(n)))
}

// NormFloat64 returns a standard normal variate (mean 0, variance 1) using
// Marsaglia's polar method. It consumes a data-dependent number of outputs,
// but always the same number for the same seed and call history.
func (r *Source) NormFloat64() float64 {
	for {
		u := 2*r.Float64() - 1
		v := 2*r.Float64() - 1
		q := u*u + v*v
		if q > 0 && q < 1 {
			return u * math.Sqrt(-2*math.Log(q)/q)
		}
	}
}
