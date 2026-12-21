// From dedun/core/sim/fill/queuefit.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// QueueCase is one passive order seen in paper or live trading, with the
// public market data of its instrument while it rested: the evidence a
// cancel-ahead assumption is fitted to.
type QueueCase struct {
	// Order is the order as it rested: spec, side, limit price, size and the
	// time it reached the venue's matching engine. It must be a
	// good-till-cancel limit order that did not cross on arrival.
	Order Order
	// Events are the instrument's book snapshots, deltas and public trades
	// in marketdata.Compare order, starting before the order's arrival with
	// at least one snapshot. Events after End are ignored.
	Events []marketdata.Event
	// Filled is when the venue reported the order completely filled; zero
	// when it had not filled by End.
	Filled time.Time
	// End is when observation stopped: the order was cancelled, or the
	// window closed.
	End time.Time
	// FeedShowsOrder says the book events include the order itself, as a
	// venue's own feed does for an order that really rested there. The
	// replay then takes the order's unfilled size out of its level in every
	// book event after its arrival, because BookWalk reads displayed size as
	// public volume only. Leave it false for a feed that never saw the order
	// (a shadow run's recorded market data).
	FeedShowsOrder bool
}

// QueueScore is how well one cancel-ahead assumption reproduced the cases.
type QueueScore struct {
	Model QueueModel `json:"model"`
	// Cases counts the cases replayed. Agree counts those where the model
	// and the venue agree on whether the order filled by End.
	Cases int `json:"cases"`
	Agree int `json:"agree"`
	// MeanError is the mean absolute difference between the predicted and
	// the observed time of the complete fill. When only one side filled, the
	// error is the time from that fill to End: a fill the other never saw is
	// at least that far off.
	MeanError time.Duration `json:"mean_error"`
}

// QueueFit is the result of CalibrateQueue.
type QueueFit struct {
	// Best is the candidate with the smallest MeanError; ties go to the
	// earlier candidate, so list the more conservative assumptions first.
	Best QueueModel `json:"best"`
	// Scores has one entry per candidate, in the order given.
	Scores []QueueScore `json:"scores"`
}

// CalibrateQueue fits BookWalk's cancel-ahead assumption to observed passive
// fills. Each case is replayed through a fresh BookWalk under each candidate:
// the events before the order's arrival build the book, the order arrives
// and rests, and the events up to End are observed and matched until the
// model fills the order completely. The candidate whose predicted fill times
// are closest to the observed ones, in mean absolute error, wins.
//
// It is offline and pure: no clock, no randomness, results in a fixed order.
// Selection is among the candidates only (a grid, not a continuous fit),
// which keeps every fitted model one the simulator can run exactly.
//
// A case whose order is not a resting good-till-cancel limit order, whose
// events are out of order, or that the model cannot replay (the order
// crosses on arrival) is an error naming the case: calibration evidence that
// does not fit the model must not be dropped quietly.
func CalibrateQueue(cases []QueueCase, candidates []QueueModel) (QueueFit, error) {
	if len(cases) == 0 || len(candidates) == 0 {
		return QueueFit{}, fmt.Errorf("%w: calibration needs cases and candidates", ErrInvalidModel)
	}
	fit := QueueFit{Scores: make([]QueueScore, len(candidates))}
	for ci, cand := range candidates {
		if err := cand.Validate(); err != nil {
			return QueueFit{}, err
		}
		score := QueueScore{Model: cand}
		var total time.Duration
		for i, c := range cases {
			predicted, err := replayQueueCase(c, cand)
			if err != nil {
				return QueueFit{}, fmt.Errorf("fill: queue case %d: %w", i, err)
			}
			score.Cases++
			switch {
			case predicted.IsZero() && c.Filled.IsZero():
				score.Agree++
			case predicted.IsZero():
				total += c.End.Sub(c.Filled)
			case c.Filled.IsZero():
				total += c.End.Sub(predicted)
			default:
				score.Agree++
				diff := predicted.Sub(c.Filled)
				if diff < 0 {
					diff = -diff
				}
				total += diff
			}
		}
		score.MeanError = total / time.Duration(score.Cases)
		fit.Scores[ci] = score
		if ci == 0 || score.MeanError < fit.Scores[indexOf(candidates, fit.Best)].MeanError {
			fit.Best = cand
		}
	}
	return fit, nil
}

// indexOf finds a model in the candidate list.
func indexOf(candidates []QueueModel, m QueueModel) int {
	for i, c := range candidates {
		if c == m {
			return i
		}
	}
	return 0
}

// replayQueueCase returns when the model fills the case's order completely,
// or the zero time if it does not by End.
func replayQueueCase(c QueueCase, model QueueModel) (time.Time, error) {
	o := c.Order
	switch {
	case o.Type != order.Limit || o.immediate():
		return time.Time{}, fmt.Errorf("%w: the order must be a good-till-cancel limit order", ErrInvalidModel)
	case !o.Remaining.IsPositive() || !o.Limit.IsPositive():
		return time.Time{}, fmt.Errorf("%w: the order needs a positive size and limit", ErrInvalidModel)
	case o.Arrival.IsZero() || c.End.Before(o.Arrival):
		return time.Time{}, fmt.Errorf("%w: the order must arrive before End", ErrInvalidModel)
	case !c.Filled.IsZero() && (c.Filled.Before(o.Arrival) || c.Filled.After(c.End)):
		return time.Time{}, fmt.Errorf("%w: the observed fill is outside [arrival, End]", ErrInvalidModel)
	}
	m, err := NewBookWalk(BookWalkConfig{Queue: model})
	if err != nil {
		return time.Time{}, err
	}
	var last time.Time
	arrived := false
	remaining := o.Remaining
	for _, e := range c.Events {
		at := e.AvailableAt()
		if at.After(c.End) {
			break
		}
		if at.Before(last) {
			return time.Time{}, fmt.Errorf("%w: events out of order at %s", ErrInvalidModel, at.UTC().Format(time.RFC3339Nano))
		}
		last = at
		if !arrived && !at.Before(o.Arrival) {
			if err := arriveResting(m, o); err != nil {
				return time.Time{}, err
			}
			arrived = true
		}
		if arrived && c.FeedShowsOrder {
			e = withoutOwn(e, o, remaining)
		}
		m.Observe(e)
		if !arrived {
			continue
		}
		working := o
		working.Remaining = remaining
		results, err := m.Match(e, []Order{working})
		if err != nil {
			return time.Time{}, err
		}
		for _, r := range results {
			for _, ex := range r.Executions {
				remaining = remaining.Sub(ex.Size)
			}
		}
		if !remaining.IsPositive() {
			return at, nil
		}
	}
	if !arrived {
		if err := arriveResting(m, o); err != nil {
			return time.Time{}, err
		}
	}
	return time.Time{}, nil
}

// withoutOwn returns a book event with the order's unfilled size taken out of
// its level (never below zero). Other events are returned as they are; the
// level slices are copied, so the case's events are not changed.
func withoutOwn(e marketdata.Event, o Order, remaining decimal.Decimal) marketdata.Event {
	adjust := func(levels []marketdata.Level) []marketdata.Level {
		out := append([]marketdata.Level(nil), levels...)
		for i, l := range out {
			if l.Price.Equal(o.Limit) {
				out[i].Size = decimal.Max(decimal.Zero, l.Size.Sub(remaining))
			}
		}
		return out
	}
	switch {
	case e.Book != nil && e.Book.Instrument == o.Spec.ID:
		b := *e.Book
		if o.isBuy() {
			b.Bids = adjust(b.Bids)
		} else {
			b.Asks = adjust(b.Asks)
		}
		e.Book = &b
	case e.BookDelta != nil && e.BookDelta.Instrument == o.Spec.ID:
		b := *e.BookDelta
		if o.isBuy() {
			b.Bids = adjust(b.Bids)
		} else {
			b.Asks = adjust(b.Asks)
		}
		e.BookDelta = &b
	}
	return e
}

// arriveResting places the case's order and requires it to rest untouched.
func arriveResting(m *BookWalk, o Order) error {
	r, err := m.Arrive(o)
	if err != nil {
		return err
	}
	if len(r.Executions) > 0 || r.After != Rest {
		return fmt.Errorf("%w: the order crossed or was refused on arrival (%s); only resting orders say anything about the queue", ErrInvalidModel, r.Reason)
	}
	return nil
}
