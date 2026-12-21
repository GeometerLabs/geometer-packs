// From dedun/core/runtime/openorders.go, 5 Dec 2026; changes: module path renamed.

package runtime

import (
	"errors"
	"fmt"
)

// ErrOpenOrders is wrapped by CheckOpenOrders' refusals.
var ErrOpenOrders = errors.New("runtime: a decision over this many legs would exceed the risk limit on open orders")

// CheckOpenOrders reports whether a decision that moves legs instruments at
// once can be sent under a limit of maxOpen resting orders. Every moved leg is
// an order the risk gate counts as open until the venue reports it done: a
// passive order rests until its max_wait, and under next-bar fills even an
// aggressive one is open until the bar after the decision. The gate refuses
// the orders past the limit, and the runtime withdraws a whole exposure-adding
// decision when it refuses one of its legs (so that a hedged pair is never
// opened with a leg missing). A book of 24 legs entered at its first decision
// is 24 orders against the backtests' limit of 20: with passive_first and
// with aggressive execution alike, the decision is withdrawn, or the book is
// held with legs missing. A book can move every leg at a decision (entry,
// renewal at its time barrier, a rebalance), so the book is judged by its
// number of legs.
//
// maxOpen below 1 means no limit and legs below 1 means nothing to judge;
// both return nil.
func CheckOpenOrders(legs, maxOpen int) error {
	if legs < 1 || maxOpen < 1 || legs <= maxOpen {
		return nil
	}
	return fmt.Errorf("%w: a book of %d legs can move all %d at a decision, which would put %d orders open against a limit of %d; "+
		"the legs past the limit are refused and the decision withdrawn, whatever the execution style; use at most %d legs (the book's \"legs\" may name a subset of the universe) or have the limit raised",
		ErrOpenOrders, legs, legs, legs, maxOpen, maxOpen)
}
