// From dedun/core/sim/fill/queue.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"fmt"
	"strconv"

	"github.com/GeometerLabs/markets/core/decimal"
)

// CancelRule names where BookWalk takes a decrease in a level's displayed
// size that no trade explains: a cancellation somewhere in the queue.
type CancelRule string

// Cancel rules.
const (
	// CancelBack takes every unexplained decrease from the back of the
	// queue, behind the exchange's orders, so cancellations never move an
	// order forward. It is the pessimistic reading and the default (the
	// zero QueueModel); hftbacktest calls it the risk-averse queue model.
	CancelBack CancelRule = "back"
	// CancelPower spreads an unexplained decrease over the runs of public
	// volume in the queue (the volume ahead of, between and behind the
	// exchange's orders) in proportion to f(run) = run^Power. With one
	// order, a front run F and a back run B, the share cancelled ahead of it
	// is F^n / (F^n + B^n): hftbacktest's probabilistic queue model with its
	// power function (ProbQueueModel with PowerProbQueueFunc; after the
	// position estimate in Rigtorp, "Estimating order queue position", and
	// quant.stackexchange question 3782). Power 1 is pro rata: every run
	// shrinks by the same fraction. A larger power puts more of the
	// cancellation on the larger run.
	CancelPower CancelRule = "power"
)

// MaxQueuePower bounds QueueModel.Power. Powers beyond a few make the larger
// run take essentially everything, which CancelBack or a power of 4 already
// express; the bound keeps the exact decimal powers small.
const MaxQueuePower = 4

// QueueModel is BookWalk's cancel-ahead assumption: how an order's place in
// the queue at its price moves when public orders cancel. A trade at the
// level always consumes the queue from the front, whatever the model; only
// decreases that no trade explains are attributed by the rule.
//
// The zero value is CancelBack, BookWalk's original behaviour.
type QueueModel struct {
	Rule CancelRule `json:"rule"`
	// Power is n in f(x) = x^n for CancelPower, 1 to MaxQueuePower. It
	// must be zero for CancelBack.
	Power int `json:"power,omitempty"`
}

// Validate checks the rule and its power.
func (q QueueModel) Validate() error {
	switch q.Rule {
	case "", CancelBack:
		if q.Power != 0 {
			return fmt.Errorf("%w: the %s cancel rule takes no power", ErrInvalidModel, CancelBack)
		}
	case CancelPower:
		if q.Power < 1 || q.Power > MaxQueuePower {
			return fmt.Errorf("%w: cancel power %d must be in [1, %d]", ErrInvalidModel, q.Power, MaxQueuePower)
		}
	default:
		return fmt.Errorf("%w: unknown cancel rule %q", ErrInvalidModel, q.Rule)
	}
	return nil
}

// back reports whether the model is CancelBack.
func (q QueueModel) back() bool { return q.Rule == "" || q.Rule == CancelBack }

// String names the model in reports and configuration IDs: "back" or
// "power:<n>".
func (q QueueModel) String() string {
	if q.back() {
		return string(CancelBack)
	}
	return string(q.Rule) + ":" + strconv.Itoa(q.Power)
}

// weight is f(x) = x^Power, exact.
func (q QueueModel) weight(x decimal.Decimal) decimal.Decimal {
	w := decimal.FromInt(1)
	for i := 0; i < q.Power; i++ {
		w = w.Mul(x)
	}
	return w
}

// shareDivPlaces is the precision of a run's share before it is rounded to
// the quantity step.
const shareDivPlaces = 30

// split divides cut, an unexplained decrease, among public runs of the given
// sizes (front first) by the model's weights, and returns how much each run
// loses. It never takes more than a run holds: a run whose weighted share
// exceeds its size is emptied and the rest is split again among the others
// (water-filling), as hftbacktest moves the overflow of the back run to the
// front. Shares are rounded toward zero to step (when positive) and the
// residue goes to the back-most run that can take it, so the result sums to
// cut exactly, stays on the quantity grid when the sizes and cut are on it,
// and rounding never moves an order forward.
//
// cut must not exceed the sum of sizes; the caller guarantees it.
func (q QueueModel) split(sizes []decimal.Decimal, cut decimal.Decimal, step decimal.Decimal) ([]decimal.Decimal, error) {
	out := make([]decimal.Decimal, len(sizes))
	active := make([]bool, len(sizes))
	for i, s := range sizes {
		active[i] = s.IsPositive()
	}
	remaining := cut
	for remaining.IsPositive() {
		total := decimal.Zero
		for i, s := range sizes {
			if active[i] {
				total = total.Add(q.weight(s))
			}
		}
		if !total.IsPositive() {
			return nil, fmt.Errorf("fill: queue split of %s with no public volume left", remaining)
		}
		// Empty every run whose share would reach its size, then split again.
		emptied := false
		for i, s := range sizes {
			if !active[i] {
				continue
			}
			share, err := remaining.Mul(q.weight(s)).Quo(total, shareDivPlaces, decimal.ToZero)
			if err != nil {
				return nil, err
			}
			if share.GreaterThanOrEqual(s) {
				out[i], active[i], emptied = s, false, true
			}
		}
		if emptied {
			remaining = cut
			for _, o := range out {
				remaining = remaining.Sub(o)
			}
			continue
		}
		last := -1
		for i := range sizes {
			if active[i] {
				last = i
			}
		}
		taken := decimal.Zero
		for i, s := range sizes {
			if !active[i] || i == last {
				continue
			}
			share, err := remaining.Mul(q.weight(s)).Quo(total, shareDivPlaces, decimal.ToZero)
			if err != nil {
				return nil, err
			}
			if step.IsPositive() {
				if share, err = share.RoundToStep(step, decimal.ToZero); err != nil {
					return nil, err
				}
			}
			out[i] = share
			taken = taken.Add(share)
		}
		out[last] = remaining.Sub(taken)
		// Rounding residue the back-most run cannot hold goes to the runs
		// in front of it, back first. (Only the back-most run can be over:
		// the others were rounded down from shares below their sizes.)
		if excess := out[last].Sub(sizes[last]); excess.IsPositive() {
			out[last] = sizes[last]
			for j := last - 1; j >= 0 && excess.IsPositive(); j-- {
				if room := sizes[j].Sub(out[j]); room.IsPositive() {
					take := decimal.Min(room, excess)
					out[j], excess = out[j].Add(take), excess.Sub(take)
				}
			}
		}
		break
	}
	return out, nil
}
