// From dedun/core/runtime/nextbar.go, 5 Dec 2026; changes: module path renamed; removed Scheduled execution check.

package runtime

import (
	"errors"
	"fmt"
	"time"
)

// ErrNextBarExecution is wrapped by CheckNextBarExecution's refusals.
var ErrNextBarExecution = errors.New("runtime: execution style cannot complete under next-bar fills")

// CheckNextBarExecution reports whether orders worked in style can finish
// before the strategy's next scheduled decision when the venue fills an
// order only at the close of the first bar that opens at or after the order
// arrives: the simulator's next-bar fill model (core/sim/fill.NextBar), which
// backtests on bars and the shadow engine use. bar is the strategy's bar
// interval and rebalance its decision cadence.
//
// A passive_first order sent at a decision at T rests until T + max_wait,
// when the runtime cancels it and crosses the remainder at the first event
// on the instrument at or after the deadline. That cross arrives inside the
// bar holding the deadline, at or after T + ceil(max_wait / bar) bars, so it
// fills at the close of the next bar: T + (ceil(max_wait / bar) + 1) bars.
// The decision at T + rebalance replans the instrument and cancels every
// order still open on it. So unless
//
//	rebalance >= (ceil(max_wait / bar) + 1) × bar
//
// the crossed remainder is cancelled before it can fill, every time. With
// max_wait under a bar and a decision every bar nothing fills at all, since
// the passive order is cancelled at its deadline before its own bar is
// matched. The strategy then never trades, silently; this check makes that
// a refusal. Aggressive orders fill at the close of the bar after the
// decision, within any cadence the spec allows (at least one bar). An exit
// condition that fires between scheduled decisions can still cancel a
// crossing order; the check covers the schedule only.
//
// It returns nil when there is nothing to judge (no bars, no cadence).
func CheckNextBarExecution(style ExecutionStyle, bar, rebalance time.Duration) error {
	if style.Kind != PassiveFirst || bar <= 0 || rebalance <= 0 {
		return nil
	}
	if style.MaxWait <= 0 {
		return fmt.Errorf("%w: passive_first needs a positive max_wait", ErrNextBarExecution)
	}
	bars := (style.MaxWait + bar - 1) / bar
	need := (bars + 1) * bar
	if rebalance < need {
		fix := fmt.Sprintf("rebalance at least every %s, or use aggressive execution", need)
		if mw := maxWaitFor(bar, rebalance); mw > 0 {
			fix = fmt.Sprintf("rebalance at least every %s, use a max_wait of at most %s, or use aggressive execution", need, mw)
		}
		return fmt.Errorf("%w: a passive_first order's crossed remainder fills %s after its decision (max_wait %s rounds up to %d bar(s) of %s, plus the bar it fills in), "+
			"but the strategy decides again after %s and that decision cancels it first, so its orders would never complete; %s",
			ErrNextBarExecution, need, style.MaxWait, bars, bar, rebalance, fix)
	}
	return nil
}

// maxWaitFor is the longest max_wait a cadence allows under next-bar fills,
// or 0 when even the shortest cannot complete.
func maxWaitFor(bar, rebalance time.Duration) time.Duration {
	bars := rebalance/bar - 1
	if bars < 1 {
		return 0
	}
	return bars * bar
}
