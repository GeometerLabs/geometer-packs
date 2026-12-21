// From dedun/core/risk/emergency.go, 5 Dec 2026; changes: module path renamed.

package risk

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

// The emergency reduce-only lane (T2).
//
// Check already exempts a risk-reducing order from the state layer, so stale
// data, a disconnect or skew never block an exit there. What still could, when
// it matters most, is the rest: the 50 bps collar around a mark the market has
// left, the ordinary order-rate budget a busy strategy has used up, and the
// preconditions, which refuse a whole State with a missing mark or an
// unpriced book (equity reads zero) before any check runs. CheckEmergency is a
// second entry point for orders that only cut exposure, with its own short
// list of checks:
//
//  1. Minimal preconditions: the check time, the spec, the reporting asset,
//     the kill mode, the strategy's name and the order flow, and a valid
//     request. A missing mark, quote rate, equity or volatility does not
//     refuse: none of them is needed to prove an order only shrinks a
//     position.
//  2. The kill switch, Halted only (see below).
//  3. Eligibility (emergency_ineligible): the order must provably shrink a
//     position on the venue that holds it. It reduces the strategy's position
//     (the same classification Check uses), opposes the account's position at
//     the venue, is no larger than what that position has left once resting
//     reducing orders are counted, so it cannot flip it, and the venue itself
//     stops it adding: a derivative order is flagged reduce-only, a spot order
//     is a sale, which a spot venue refuses past the free balance.
//  4. The notional cap, when the order can be valued (its price or the mark,
//     and the quote rate, known); an unvalued exit is bounded by the position
//     it closes.
//  5. The collar: order.emergency.collar_bps around the mark, wider than the
//     ordinary one, or the ordinary collar when the lane has no limits of its
//     own. A market order has no price to collar. A limit order with no mark
//     is refused (the planner sends a market order then).
//  6. The rate: the lane's own budget, counted over emergency orders only, or
//     the ordinary budget when the lane has none.
//
// Halted still refuses. Halted is the hands-off stop a human or a strategy
// loss limit engages, documented as "nothing but cancels"; a lane that
// overrode it would make that promise false exactly when someone relied on
// it. The exit is not blocked when it matters: a human who wants out of a
// halted scope engages Flatten (Engage replaces the mode up or down), and
// Flatten's orders go through this lane.
//
// Only this gate constructs the Approved, which carries the emergency flag
// (Approved.Emergency). An emergency approval is always reducing.

// CheckEmergency decides one order through the emergency reduce-only lane.
// It returns the Approved to submit, or the first refusal in the order the
// lane's documentation lists.
func (g Gate) CheckEmergency(req order.Request, s State) (Approved, *Refusal) {
	if pre := emergencyPreconditions(string(g.reporting), req, s); len(pre) > 0 {
		return Approved{}, &pre[0]
	}
	c := newEvalCtx(g.limits, req, s)
	for _, chk := range emergencyCheckList() {
		if r := chk(c); r != nil {
			return Approved{}, r
		}
	}
	a := g.approve(req, s.Now, true)
	a.emergency = true
	return a, nil
}

// emergencyCheckList is the lane's fixed order after its preconditions.
func emergencyCheckList() []func(*evalCtx) *Refusal {
	return []func(*evalCtx) *Refusal{
		checkKill,
		checkEmergencyEligible,
		checkEmergencyNotional,
		checkEmergencyCollar,
		checkEmergencyRate,
	}
}

// emergencyPreconditions are the lane's preconditions: the State fields the
// eligibility proof and the order-layer checks read, and a valid request.
func emergencyPreconditions(reporting string, req order.Request, s State) []Refusal {
	var out []Refusal
	bad := func(field, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		out = append(out, Refusal{
			Code: CodeStateInvalid, Layer: LayerInput, Limit: field, Detail: msg,
			Message: fmt.Sprintf("state.%s: %s", field, msg),
		})
	}
	nonNegative := func(field string, d decimal.Decimal) {
		if d.IsNegative() {
			bad(field, "must not be negative, got %s", d)
		}
	}
	if s.Now.IsZero() {
		bad("now", "the check time is required")
	}
	if err := s.Spec.Validate(); err != nil {
		bad("spec", "%v", err)
	}
	if string(s.Reporting) != reporting {
		bad("reporting", "is %q, the limits are in %q", s.Reporting, reporting)
	}
	if !s.Kill.Valid() {
		bad("kill", "unknown mode %q", s.Kill)
	}
	if !plainName(s.Strategy.Name) {
		bad("strategy.name", "is required, without whitespace")
	}
	nonNegative("mark", s.Mark)
	nonNegative("quote_rate", s.QuoteRate)
	if s.Orders.Open < 0 {
		bad("orders.open", "must not be negative, got %d", s.Orders.Open)
	}
	nonNegative("orders.resting_reduce_qty", s.Orders.RestingReduceQty)
	if s.Structure != nil {
		nonNegative("structure.before.max_loss", s.Structure.Before.MaxLoss)
		nonNegative("structure.after.max_loss", s.Structure.After.MaxLoss)
	}
	if len(out) > 0 {
		return out
	}
	if err := req.Validate(s.Spec); err != nil {
		return []Refusal{{
			Code: CodeRequestInvalid, Layer: LayerInput, Limit: "order.request", Detail: err.Error(),
			Message: fmt.Sprintf("request %s is not a valid order for %s: %v", req.ClientID, s.Spec.ID, err),
		}}
	}
	return nil
}

// checkEmergencyEligible admits only an order that provably shrinks a
// position on the venue that holds it (see the lane's documentation).
func checkEmergencyEligible(c *evalCtx) *Refusal {
	why := ""
	switch {
	case !c.reducing:
		why = c.notReducing
	case c.apos.IsZero() || c.signed.Sign() == c.apos.Sign():
		why = "the order does not oppose the account's position at the venue"
	case c.req.Size.GreaterThan(abs(c.apos).Sub(c.s.Orders.RestingReduceQty)):
		why = "the order is larger than the account's position not already claimed by resting reducing orders"
	case c.s.Spec.Kind == instrument.Spot && c.req.Side != order.Sell:
		why = "a spot order shrinks a holding only by selling it"
	case c.s.Spec.Kind != instrument.Spot && !c.req.ReduceOnly:
		why = "the order is not flagged reduce-only, so the venue would not stop it adding to the position"
	default:
		return nil
	}
	return refuseDetail(CodeEmergencyIneligible, LayerOrder, "order.emergency", why,
		"order %s cannot use the emergency lane: %s", c.req.ClientID, why)
}

// checkEmergencyNotional applies the notional cap when the order can be
// valued.
func checkEmergencyNotional(c *evalCtx) *Refusal {
	if c.l.Order.MaxNotional == nil || !c.orderUnit.IsPositive() {
		return nil
	}
	return checkOrderNotional(c)
}

// checkEmergencyCollar collars a limit order around the mark at the lane's
// own width, or the ordinary one.
func checkEmergencyCollar(c *evalCtx) *Refusal {
	if c.req.Type != order.Limit {
		return nil
	}
	bps, limit := c.l.Order.PriceCollarBPS, "order.price_collar_bps"
	if e := c.l.Order.Emergency; e != nil {
		bps, limit = e.CollarBPS, "order.emergency.collar_bps"
	}
	if !c.s.Mark.IsPositive() {
		return refuseDetail(CodePriceCollar, LayerOrder, limit, "no mark",
			"an emergency limit order needs a mark to be collared against; with none, the lane takes a market order")
	}
	return collar(c, bps, limit)
}

// checkEmergencyRate counts the lane's own budget, or the ordinary one.
func checkEmergencyRate(c *evalCtx) *Refusal {
	if e := c.l.Order.Emergency; e != nil {
		return rateExceeded(c.s.Now, e.Rate, c.s.Orders.EmergencyRecent, CodeOrderRate, "order.emergency.rate", "emergency orders")
	}
	if r := c.l.Order.Rate; r != nil {
		return rateExceeded(c.s.Now, *r, c.s.Orders.Recent, CodeOrderRate, "order.rate", "orders")
	}
	return nil
}

// CheckCancel decides whether one more cancel may be sent at now, given the
// send times of the cancels already sent (in any order; older ones are
// ignored), under order.cancel_rate. It is nil when the cancel may go, and
// always nil when the limit is off.
//
// A cancel never adds risk, so this is not about exposure: it stops a loop
// that cancels and replaces without end from hammering the venue, whose own
// limits would then ban the key, and with it every exit. The caller decides
// which cancels to ask about; the runtime asks for the cancels a decision's
// replan or a passive order's deadline cause, and never for the kill
// switch's, which must not wait.
func (g Gate) CheckCancel(now time.Time, recent []time.Time) *Refusal {
	r := g.limits.Order.CancelRate
	if r == nil {
		return nil
	}
	return rateExceeded(now, *r, recent, CodeCancelRate, "order.cancel_rate", "cancels")
}
