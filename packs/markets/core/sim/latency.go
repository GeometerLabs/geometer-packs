// From dedun/core/sim/latency.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"
	"math/bits"
	"slices"
	"time"
)

// MaxDelayQuantiles bounds the points of a Delay's quantile function. A
// thousand points describe any measured distribution far more finely than
// the samples behind it, and the bound keeps the sampling arithmetic exact
// in 64 bits.
const MaxDelayQuantiles = 1001

// Delay is a delay distribution, given by its quantile function at evenly
// spaced probabilities: Quantiles[i] is the delay at probability
// i/(len-1), and the function is linear in between. One point is a fixed
// delay, two points a uniform one, and more points an empirical
// distribution, such as CalibrateLatency fits from measured delays. The
// zero value is no delay.
type Delay struct {
	Quantiles []time.Duration `json:"quantiles"`
}

// FixedDelay is always d.
func FixedDelay(d time.Duration) Delay { return Delay{Quantiles: []time.Duration{d}} }

// UniformDelay is uniform on [lo, hi].
func UniformDelay(lo, hi time.Duration) Delay { return Delay{Quantiles: []time.Duration{lo, hi}} }

// Validate checks that the quantiles are not negative, never decrease and
// are at most MaxDelayQuantiles.
func (d Delay) Validate() error {
	if len(d.Quantiles) > MaxDelayQuantiles {
		return fmt.Errorf("%w: a delay has %d quantiles, at most %d", ErrInvalidConfig, len(d.Quantiles), MaxDelayQuantiles)
	}
	for i, q := range d.Quantiles {
		if q < 0 {
			return fmt.Errorf("%w: delay quantile %d is negative (%s)", ErrInvalidConfig, i, q)
		}
		if i > 0 && q < d.Quantiles[i-1] {
			return fmt.Errorf("%w: delay quantiles must not decrease (%s after %s)", ErrInvalidConfig, q, d.Quantiles[i-1])
		}
	}
	return nil
}

// unitBits is the resolution of a draw: a uniform integer in [0, 2^53).
const unitBits = 53

// at returns the delay at the uniform draw u in [0, 2^unitBits): the
// quantile function at u/2^53, interpolated in exact integer arithmetic so
// the same draw gives the same delay on every machine.
func (d Delay) at(u uint64) time.Duration {
	switch n := len(d.Quantiles); n {
	case 0:
		return 0
	case 1:
		return d.Quantiles[0]
	default:
		pos := u * uint64(n-1) // < 2^53 × 2^10: no overflow
		i := pos >> unitBits
		frac := pos & (1<<unitBits - 1)
		lo, hi := d.Quantiles[i], d.Quantiles[i+1]
		// (hi-lo) × frac / 2^53, exactly: the product is below 2^116, so its
		// high word is below the divisor.
		h, l := bits.Mul64(uint64(hi-lo), frac)
		step, _ := bits.Div64(h, l, 1<<unitBits)
		return lo + time.Duration(step)
	}
}

// LatencyModel draws feed, order and response delays from distributions,
// seeded, so a run is deterministic and a different seed is a different run.
//
// Each request (order, cancel or cancel-all) reaches the matching engine
// Latency.Submit + a Feed draw + an Order draw after it was sent. The feed
// delay stands for the strategy seeing the market late: in a backtest and in
// shadow mode the venue and the runtime see each market event at the same
// instant, so a request decided on an event effectively reaches the venue
// Feed + Order after the market moved, which is what matching is sensitive
// to. Requests still reach the engine in the order they were sent, as on one
// connection: a request whose draw would overtake the one before it arrives
// with it instead. Every emitted event and acknowledgement is received
// Latency.Report + a Response draw after the venue stamped it; Received times
// are not forced into order, as a venue's REST answers and stream messages
// are not. Statements (Positions, Balances, Wallets, OpenOrders,
// OpeningBalances) are stamped with Latency.Report alone, so reading them
// never moves the draws: a shadow run, which reads statements to fence every
// call, draws exactly as the backtest of the same events does.
//
// Draws are counter-based: the k-th draw of a stream is the k-th output of
// SplitMix64 (Steele, Lea and Flood, OOPSLA 2014, as in Vigna's public-domain
// splitmix64.c) from a state derived from Seed and the stream. A draw is
// therefore a pure function of the seed and of how many requests, or emitted
// events, came before it.
type LatencyModel struct {
	Seed     uint64 `json:"seed"`
	Feed     Delay  `json:"feed"`
	Order    Delay  `json:"order"`
	Response Delay  `json:"response"`
}

// Validate checks the three distributions.
func (m LatencyModel) Validate() error {
	for name, d := range map[string]Delay{"feed": m.Feed, "order": m.Order, "response": m.Response} {
		if err := d.Validate(); err != nil {
			return fmt.Errorf("%w (%s latency)", err, name)
		}
	}
	return nil
}

// Latency draw streams.
const (
	streamFeed = iota
	streamOrder
	streamResponse
	streams
)

// splitmixGamma is SplitMix64's increment, the odd integer nearest 2^64/φ.
const splitmixGamma = 0x9e3779b97f4a7c15

// mix64 is SplitMix64's output function (Stafford's Mix13 variant).
func mix64(z uint64) uint64 {
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// splitmixAt is output k (from 0) of SplitMix64 started at state s.
func splitmixAt(s, k uint64) uint64 { return mix64(s + (k+1)*splitmixGamma) }

// latencyState is the exchange's draw counters and FIFO bound.
type latencyState struct {
	draws [streams]uint64
	// lastArrival is the latest arrival given to a request, which the next
	// one may not precede.
	lastArrival time.Time
}

// draw returns the next delay of one stream.
func (x *Exchange) draw(stream int, d Delay) time.Duration {
	m := x.cfg.Latency.Model
	state := mix64(m.Seed + uint64(stream+1)*0xd1b54a32d192ed03)
	u := splitmixAt(state, x.lat.draws[stream]) >> (64 - unitBits)
	x.lat.draws[stream]++
	return d.at(u)
}

// arrival is when a request sent at at reaches the matching engine.
func (x *Exchange) arrival(at time.Time) time.Time {
	arrival := at.UTC().Add(x.cfg.Latency.Submit)
	if m := x.cfg.Latency.Model; m != nil {
		arrival = arrival.Add(x.draw(streamFeed, m.Feed) + x.draw(streamOrder, m.Order))
		if arrival.Before(x.lat.lastArrival) {
			arrival = x.lat.lastArrival
		}
		x.lat.lastArrival = arrival
	}
	return arrival
}

// stamp is a statement's receive time for a venue time t: the fixed report
// delay only, so reading statements never consumes draws.
func (x *Exchange) stamp(t time.Time) time.Time { return t.Add(x.cfg.Latency.Report) }

// LatencySamples are measured delays, one list per component, from paper or
// live trading:
//
//   - Feed: market events' Received minus Exchange time;
//   - Order: a request's arrival at the venue (the venue's time on its first
//     answer or event for it) minus the time the engine sent it;
//   - Response: execution events' Received minus Exchange time.
//
// Venue and local clocks differ by the measured clock skew; subtract it
// before calibrating, or the skew is read as latency.
type LatencySamples struct {
	Feed, Order, Response []time.Duration
}

// CalibrateLatency fits a LatencyModel to measured delays: each component
// becomes the empirical distribution of its samples, described by points
// quantiles at evenly spaced probabilities (Hyndman and Fan's type 7, the
// linear interpolation of the order statistics, in exact integer
// arithmetic). Two points give the samples' range as a uniform distribution;
// 11 or 21 keep the shape of a skewed delay. The seed is the caller's.
//
// A component with no samples, or with a negative one, is an error: an
// unmeasured or skewed delay must not become a zero.
func CalibrateLatency(s LatencySamples, points int, seed uint64) (LatencyModel, error) {
	if points < 2 || points > MaxDelayQuantiles {
		return LatencyModel{}, fmt.Errorf("%w: %d quantile points; between 2 and %d", ErrInvalidConfig, points, MaxDelayQuantiles)
	}
	fit := func(name string, samples []time.Duration) (Delay, error) {
		if len(samples) == 0 {
			return Delay{}, fmt.Errorf("%w: no %s latency samples", ErrInvalidConfig, name)
		}
		sorted := slices.Clone(samples)
		slices.Sort(sorted)
		if sorted[0] < 0 {
			return Delay{}, fmt.Errorf("%w: a negative %s latency sample (%s): correct for clock skew first", ErrInvalidConfig, name, sorted[0])
		}
		return Delay{Quantiles: empiricalQuantiles(sorted, points)}, nil
	}
	m := LatencyModel{Seed: seed}
	var err error
	if m.Feed, err = fit("feed", s.Feed); err != nil {
		return LatencyModel{}, err
	}
	if m.Order, err = fit("order", s.Order); err != nil {
		return LatencyModel{}, err
	}
	if m.Response, err = fit("response", s.Response); err != nil {
		return LatencyModel{}, err
	}
	return m, nil
}

// empiricalQuantiles returns the type 7 sample quantiles of sorted at the
// probabilities j/(points-1): with h = (n-1)·p, the order statistic
// x[floor h] plus the fraction of h of the step to the next one, rounded
// toward zero to the nanosecond.
func empiricalQuantiles(sorted []time.Duration, points int) []time.Duration {
	n := len(sorted)
	out := make([]time.Duration, points)
	den := uint64(points - 1)
	for j := range out {
		num := uint64(n-1) * uint64(j)
		i, rem := num/den, num%den
		q := sorted[i]
		if rem > 0 {
			h, l := bits.Mul64(uint64(sorted[i+1]-sorted[i]), rem)
			step, _ := bits.Div64(h, l, den)
			q += time.Duration(step)
		}
		out[j] = q
	}
	return out
}
