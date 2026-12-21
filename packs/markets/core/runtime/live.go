// From dedun/core/runtime/live.go, 5 Dec 2026; changes: module path renamed; removed Protective field from OrderView.

package runtime

import (
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// This file holds what a driver of a long-running engine needs beyond a
// replay: a warm-up that rebuilds the strategy's state without trading, a
// kill-switch evaluation for timers and commands, a lower allocation when the
// platform cuts a capital cap, read-only views of working orders, and the
// risk baselines a restart must not reset. A replay never calls any of it,
// so backtests are unchanged.

// ErrLive is returned by the calls that are only valid before the first
// OnMarket: WarmUp and RestoreBaselines.
var ErrLive = errors.New("runtime: the engine is already live")

// WarmUp folds one historical event into the market view and the strategy
// without trading. When the strategy is due it decides, and the decision
// takes the next sequence number exactly as it would under OnMarket, so a
// warm-up over the same events from the same origin leaves the strategy's
// state and the decision sequence where a replay would. Nothing else
// happens: no orders are planned or sent, the kill switch is not evaluated,
// equity is not revalued and the decision is not added to Decisions. The
// decision is returned for the driver to record, or nil when the strategy
// was not due.
//
// Strategies decide from the View's marks, terms and allocation, not from
// the book, so a warm-up decision is what a replay would have decided
// whatever the book holds. WarmUp is refused once OnMarket has been called.
func (e *Engine) WarmUp(ev marketdata.Event) (*Decision, error) {
	if e.live {
		return nil, ErrLive
	}
	e.market.Update(ev)
	if err := e.cfg.Strategy.OnMarket(ev); err != nil {
		return nil, fmt.Errorf("runtime: strategy %s: %w", e.cfg.Strategy.Name(), err)
	}
	now := e.market.Now()
	if !e.cfg.Strategy.Due(now) {
		return nil, nil
	}
	targets, err := e.cfg.Strategy.Decide(view{e: e, now: now})
	if err != nil {
		return nil, fmt.Errorf("runtime: strategy %s decide: %w", e.cfg.Strategy.Name(), err)
	}
	e.seq++
	return &Decision{ID: decisionID(e.cfg.Strategy.Name(), now, e.seq), At: now, Targets: targets}, nil
}

// Live reports whether OnMarket has been called.
func (e *Engine) Live() bool { return e.live }

// Evaluate runs the kill switch at the market's current time and returns the
// actions its modes require, as OnMarket would. A live driver calls it on a
// timer and after every command or health change, so a disconnect or a
// human's Flatten takes effect without waiting for the next market event.
// Time still comes only from events: the switch sees the market's time.
// Backtests and shadow use it.
func (e *Engine) Evaluate() []Action {
	now := e.market.Now()
	return e.kill(now, now)
}

// EvaluateAt is Evaluate for a driver that verifies approvals against its
// own clock before sending them (paper and live). The switch is still judged
// at the market's time, but the orders a Flatten plan places are approved at
// clock when it is later, so they verify even when market data has stopped
// and market time stands still; at the market's time they would be older
// than the approval TTL and never sent.
//
// Only those orders change, and only within what the gate allows an order
// that reduces exposure (see risk.Gate): each must be judged reducing by the
// gate and flagged reduce-only, or it is dropped, so it can neither add nor
// flip exposure. The gate's checks for reducing orders still apply in full,
// among them the price collar around the last mark the runtime saw (the
// largest slippage it accepts) and the order rate, which counts every order
// sent, whichever time it was approved at. The plan's client IDs come from
// clock, so a flattening order that expired unfilled or was refused is
// replaced at the next evaluation; while one is open the gate refuses a
// second beside it.
func (e *Engine) EvaluateAt(clock time.Time) []Action {
	now := e.market.Now()
	at := now
	if clock.After(now) {
		at = clock
	}
	return e.kill(now, at)
}

// SetAllocation changes the capital the strategy may risk, in the reporting
// asset, from the next decision and order check on. It must be positive; a
// strategy that may risk nothing is stopped by its driver, not sized to zero.
func (e *Engine) SetAllocation(allocation decimal.Decimal) error {
	if !allocation.IsPositive() {
		return fmt.Errorf("%w: the allocation must be positive", ErrConfig)
	}
	e.cfg.Allocation = allocation
	return nil
}

// Allocation returns the capital the strategy may risk.
func (e *Engine) Allocation() decimal.Decimal { return e.cfg.Allocation }

// OrderView is a read-only copy of one order the runtime is working.
type OrderView struct {
	Request    order.Request   `json:"request"`
	DecisionID string          `json:"decision_id"`
	ApprovalID string          `json:"approval_id"`
	Leg        int             `json:"leg"`
	Attempt    int             `json:"attempt"`
	SentAt     time.Time       `json:"sent_at"`
	Deadline   time.Time       `json:"deadline,omitzero"`
	Filled     decimal.Decimal `json:"filled"`
	Status     order.Status    `json:"status"`
	CancelSent bool            `json:"cancel_sent,omitempty"`
	// Crossed is true once the runtime owns the order's unfilled remainder:
	// it has taken it into an aggressive follow-up order, after a passive
	// order's deadline, or will on the instrument's next market event, after
	// the venue ended a post-only order itself (rejected because it would
	// have taken, or expired). The follow-up is a new order, with the next
	// attempt number in its client ID, and is judged on its own: the gate may
	// refuse it, which is recorded on the decision, and the venue may refuse
	// it, which is that order's Rejected status.
	Crossed bool `json:"crossed,omitempty"`
}

// Orders returns the runtime's unfinished orders in client ID order.
func (e *Engine) Orders() []OrderView {
	open := e.orders.openAll("")
	out := make([]OrderView, 0, len(open))
	for _, w := range open {
		out = append(out, OrderView{
			Request: w.request, DecisionID: w.decisionID, ApprovalID: w.approved.DecisionID(),
			Leg: w.leg, Attempt: w.attempt, SentAt: w.sentAt, Deadline: w.deadline,
			Filled: w.filled, Status: w.status, CancelSent: w.cancelSent, Crossed: w.crossed,
		})
	}
	return out
}

// Order returns one order the runtime has sent, finished or not.
func (e *Engine) Order(id order.ClientID) (OrderView, bool) {
	w, ok := e.orders.byClient[id]
	if !ok {
		return OrderView{}, false
	}
	return OrderView{
		Request: w.request, DecisionID: w.decisionID, ApprovalID: w.approved.DecisionID(),
		Leg: w.leg, Attempt: w.attempt, SentAt: w.sentAt, Deadline: w.deadline,
		Filled: w.filled, Status: w.status, CancelSent: w.cancelSent, Crossed: w.crossed,
	}, true
}

// Baselines are what the risk limits measure against that the book alone
// cannot rebuild: the risk day and its starting equity, the high-water mark
// and the losing streak. A driver that restarts saves them and restores
// them, so a restart neither resets the daily loss and drawdown limits nor
// forgets a streak.
//
// HighWater is the account's high-water mark: the book holds the account's
// whole capital, so its equity is the account's. The strategy's drawdown
// tiers and the account's drawdown cushion (T9) both measure against it,
// which is why it must survive a restart. InstrumentLosses keeps each
// instrument's losing streak for the instrument lock.
type Baselines struct {
	Day              time.Time             `json:"day,omitzero"`
	DayStartEquity   decimal.Decimal       `json:"day_start_equity"`
	HighWater        decimal.Decimal       `json:"high_water"`
	LosingStreak     int                   `json:"losing_streak"`
	LastLossAt       time.Time             `json:"last_loss_at,omitzero"`
	InstrumentLosses map[instrument.ID]int `json:"instrument_losses,omitempty"`
}

// Baselines returns the current risk baselines.
func (e *Engine) Baselines() Baselines {
	b := Baselines{Day: e.day, DayStartEquity: e.dayStartEquity, HighWater: e.highWater, LosingStreak: e.streak, LastLossAt: e.lastLossAt}
	if len(e.instrumentStreak) > 0 {
		b.InstrumentLosses = maps.Clone(e.instrumentStreak)
	}
	return b
}

// Equal reports whether two baselines hold the same values.
func (b Baselines) Equal(o Baselines) bool {
	return b.Day.Equal(o.Day) && b.DayStartEquity.Equal(o.DayStartEquity) && b.HighWater.Equal(o.HighWater) &&
		b.LosingStreak == o.LosingStreak && b.LastLossAt.Equal(o.LastLossAt) && maps.Equal(b.InstrumentLosses, o.InstrumentLosses)
}

// RestoreBaselines puts back baselines saved before a restart. It is only
// valid before the first OnMarket. The high-water mark never falls: the
// larger of the saved one and the current one is kept. The saved day and its
// starting equity apply while the market is still in that day; the first
// event of a later day starts a new one, as it always does.
func (e *Engine) RestoreBaselines(b Baselines) error {
	if e.live {
		return ErrLive
	}
	if b.LosingStreak < 0 {
		return fmt.Errorf("%w: a losing streak cannot be negative", ErrConfig)
	}
	if !b.Day.IsZero() {
		e.day, e.dayStartEquity = b.Day.UTC(), b.DayStartEquity
	}
	e.highWater = decimal.Max(e.highWater, b.HighWater)
	e.streak, e.lastLossAt = b.LosingStreak, b.LastLossAt
	for id, n := range b.InstrumentLosses {
		if n < 0 {
			return fmt.Errorf("%w: a losing streak cannot be negative (%s)", ErrConfig, id)
		}
		e.instrumentStreak[id] = n
	}
	return nil
}

// Seq is the number of decisions taken so far, warm-up decisions included.
func (e *Engine) Seq() uint64 { return e.seq }
