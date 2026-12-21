// From dedun/core/sim/orders.go, 5 Dec 2026; changes: module path renamed; removed funding rule requirement for perpetuals.

package sim

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// orderState is the exchange's record of one order.
type orderState struct {
	req       order.Request
	spec      instrument.Spec
	id        string
	status    order.Status
	filled    decimal.Decimal
	remaining decimal.Decimal
	arrival   time.Time
	ack       order.Ack
}

// sameRequest reports whether two requests are the same order.
func sameRequest(a, b order.Request) bool {
	return a.ClientID == b.ClientID && a.Instrument == b.Instrument && a.Side == b.Side && a.Type == b.Type &&
		a.Size.Equal(b.Size) && a.Price.Equal(b.Price) && a.TimeInForce == b.TimeInForce &&
		a.PostOnly == b.PostOnly && a.ReduceOnly == b.ReduceOnly &&
		a.TriggerPrice.Equal(b.TriggerPrice) && a.ExpireAt.Equal(b.ExpireAt) && a.SelfTrade == b.SelfTrade &&
		a.Product == b.Product
}

// reasonFor maps a validation failure to its typed reason.
func reasonFor(err error) Reason {
	switch {
	case errors.Is(err, instrument.ErrOffTick):
		return ReasonOffTick
	case errors.Is(err, instrument.ErrOffLotStep):
		return ReasonOffLotStep
	case errors.Is(err, instrument.ErrQuantityNotPositive):
		return ReasonQuantityNotPositive
	case errors.Is(err, instrument.ErrPriceNotPositive):
		return ReasonPriceNotPositive
	case errors.Is(err, instrument.ErrBelowMinimumQuantity):
		return ReasonBelowMinQuantity
	case errors.Is(err, instrument.ErrAboveMaximumQuantity):
		return ReasonAboveMaxQuantity
	case errors.Is(err, instrument.ErrBelowMinimumNotional):
		return ReasonBelowMinNotional
	}
	return ReasonInvalidRequest
}

// Submit sends an order to the venue at time at, which must not be before the
// exchange's clock (a later time first advances the clock, as Advance does
// but without closing the books on the instant itself).
//
// It returns the venue's Ack, the execution events that happened as a result,
// and an error only for misuse or unusable reference data.
//
// Static checks happen at once: the request must validate against the
// instrument's spec in force at at (tick, lot, minimum notional), the
// instrument must be a derivative that has not expired, and the order is
// idempotent on its ClientID. A request that fails is answered with a
// Rejected Ack carrying a typed Reason; resubmitting a ClientID returns the
// original Ack and never a second order. A ClientID reused for a different
// request returns the original Ack together with ErrClientIDConflict, so the
// caller sees the conflict without reading the Ack as a dead order.
//
// The rest happens when the order reaches the matching engine, after
// Latency.Submit: post-only would-cross, reduce-only, initial margin and
// matching. With no submit latency that is inside this call, and the Ack
// reflects it (a Rejected Ack carries the reason, with no Update event). With
// latency the Ack only says the request was accepted for processing, and
// anything the engine then refuses arrives later as an Update with status
// Rejected. Ack.Received and every event's Received include Latency.Report.
func (x *Exchange) Submit(at time.Time, req order.Request) (order.Ack, []order.Event, error) {
	if err := x.guard(); err != nil {
		return order.Ack{}, nil, err
	}
	events, err := x.moveTo(at, false)
	if err != nil {
		return order.Ack{}, nil, err
	}
	at = at.UTC()
	if existing, ok := x.orders[req.ClientID]; ok {
		if !sameRequest(existing.req, req) {
			return existing.ack, events, fmt.Errorf("%w: %s", ErrClientIDConflict, req.ClientID)
		}
		return existing.ack, events, nil
	}
	arrival := x.arrival(at)
	received := x.received(arrival)
	refuse := func(reason Reason, detail string) (order.Ack, []order.Event, error) {
		ack := order.Ack{ClientID: req.ClientID, Status: order.Rejected, Reason: reason.withDetail(detail), Received: received}
		if req.ClientID.Validate() == nil {
			x.orders[req.ClientID] = &orderState{req: req, status: order.Rejected, ack: ack}
		}
		return ack, events, nil
	}
	if x.haltedAt(at) {
		x.refuseHalted()
		return refuse(ReasonVenueHalted, "trading is halted")
	}

	spec, err := x.cfg.Rules.Spec(req.Instrument, at)
	switch {
	case errors.Is(err, ErrUnknownInstrument):
		return refuse(ReasonUnknownInstrument, err.Error())
	case err != nil:
		return order.Ack{}, events, err
	}
	if spec.Kind.Expires() && !at.Before(spec.Expiry) {
		return refuse(ReasonInstrumentExpired, spec.Expiry.Format(time.RFC3339))
	}
	if err := req.Validate(spec); err != nil {
		if x.india.enabled && errors.Is(err, instrument.ErrOffTick) {
			return refuse(ReasonInvalidTickSize, err.Error())
		}
		return refuse(reasonFor(err), err.Error())
	}
	if reason, detail := x.checkPriceBand(req); reason != "" {
		return refuse(reason, detail)
	}
	if x.india.enabled && x.isIntradayCutoff(at) && x.isOpeningIntraday(req) {
		return refuse(ReasonIntradayCutoff, fmt.Sprintf("new intraday orders refused at or after %02d:%02d IST", x.india.cutoffHour, x.india.cutoffMinute))
	}
	if spec.Kind == instrument.Spot && req.ReduceOnly {
		return refuse(ReasonInvalidRequest, "reduce-only does not apply to spot")
	}
	if spec.Kind == instrument.Spot && req.Type.Trigger() {
		return refuse(ReasonInvalidRequest, "trigger orders are for derivatives")
	}
	if !req.ExpireAt.IsZero() && !req.ExpireAt.After(arrival) {
		return refuse(ReasonInvalidRequest, "the order expires before it reaches the matching engine")
	}
	if err := x.checkData(spec, at); err != nil {
		return order.Ack{}, events, err
	}

	x.orderSeq++
	o := &orderState{
		req: req, spec: spec, id: "O" + strconv.FormatUint(x.orderSeq, 10), status: order.Open,
		remaining: req.Size,
	}
	o.ack = order.Ack{ClientID: req.ClientID, VenueOrderID: o.id, Status: order.Open, Received: received}
	x.orders[req.ClientID] = o
	x.specs[spec.ID] = spec
	if arrival.After(x.now) {
		x.arrivalSeq++
		x.inflight = append(x.inflight, &pending{kind: pendSubmit, arrival: arrival, seq: x.arrivalSeq, order: o})
		return o.ack, events, nil
	}
	if req.Type.Trigger() {
		return o.ack, append(events, x.triggerArrive(o, true)...), nil
	}
	more, err := x.arrive(o, true)
	if err != nil {
		return order.Ack{}, events, x.fail(err)
	}
	return o.ack, append(events, more...), nil
}

// checkData makes sure everything needed to trade the instrument can be
// looked up now, so that no lookup can fail halfway through a fill.
func (x *Exchange) checkData(spec instrument.Spec, at time.Time) error {
	for _, asset := range []money.Asset{spec.Settle, spec.Base} {
		if asset == spec.Base && spec.Kind != instrument.Spot {
			continue
		}
		if _, err := x.ledger(asset); err != nil {
			return err
		}
	}
	if _, err := x.cfg.Rules.Fees(spec, x.cfg.FeeTier, at); err != nil {
		return fmt.Errorf("sim: %w", err)
	}
	if spec.Kind == instrument.Spot {
		return nil
	}
	if _, err := x.cfg.Margin.Params(spec); err != nil {
		return err
	}
	return nil
}

// Cancel asks the venue to cancel an order. The cancel reaches the matching
// engine after Latency.Submit, so an order can fill in the meantime.
//
// With no latency the Ack is final: Canceled, or Rejected with ReasonUnknownOrder
// for an order the venue has never seen, or the order's own terminal status
// with ReasonNotOpen if it is already done. With latency the Ack carries the
// order's current status and ReasonCancelPending; the outcome is then an
// Update with status Canceled, or the fill that beat the cancel. A cancel that
// arrives too late is dropped without an event.
func (x *Exchange) Cancel(at time.Time, id instrument.ID, client order.ClientID) (order.Ack, []order.Event, error) {
	if err := x.guard(); err != nil {
		return order.Ack{}, nil, err
	}
	events, err := x.moveTo(at, false)
	if err != nil {
		return order.Ack{}, nil, err
	}
	at = at.UTC()
	arrival := x.arrival(at)
	received := x.received(arrival)
	o := x.orders[client]
	switch {
	case o == nil || o.req.Instrument != id:
		return order.Ack{ClientID: client, Status: order.Rejected, Reason: string(ReasonUnknownOrder), Received: received}, events, nil
	case o.status.Terminal():
		return order.Ack{ClientID: client, VenueOrderID: o.id, Status: o.status, Reason: string(ReasonNotOpen), Received: received}, events, nil
	case arrival.After(x.now):
		x.arrivalSeq++
		x.inflight = append(x.inflight, &pending{kind: pendCancel, arrival: arrival, seq: x.arrivalSeq, client: client})
		return order.Ack{ClientID: client, VenueOrderID: o.id, Status: o.status, Reason: string(ReasonCancelPending), Received: received}, events, nil
	}
	more, err := x.cancelOrder(o, "")
	if err != nil {
		return order.Ack{}, events, x.fail(err)
	}
	return order.Ack{ClientID: client, VenueOrderID: o.id, Status: order.Canceled, Received: received}, append(events, more...), nil
}

// CancelAll cancels every open order on an instrument, or on every
// instrument when id is empty, and returns the resulting updates. Like Cancel
// it reaches the engine after Latency.Submit.
func (x *Exchange) CancelAll(at time.Time, id instrument.ID) ([]order.Event, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	events, err := x.moveTo(at, false)
	if err != nil {
		return nil, err
	}
	arrival := x.arrival(at)
	if arrival.After(x.now) {
		x.arrivalSeq++
		x.inflight = append(x.inflight, &pending{kind: pendCancelAll, arrival: arrival, seq: x.arrivalSeq, instrument: id})
		return events, nil
	}
	more, err := x.cancelAll(id)
	if err != nil {
		return nil, x.fail(err)
	}
	return append(events, more...), nil
}

// OpenOrders lists the orders resting at the venue, oldest first, trigger
// orders waiting to fire included. Orders still in flight to the engine are
// not open yet.
func (x *Exchange) OpenOrders() []order.Update {
	live := x.sortedResting()
	out := make([]order.Update, 0, len(live))
	for _, o := range live {
		// A statement: stamped without a latency draw (see LatencyModel).
		out = append(out, x.updateOf(o, "", x.stamp(x.now)))
	}
	return out
}

// sortedLive returns the live orders by arrival time, then client ID.
func (x *Exchange) sortedLive() []*orderState {
	live := make([]*orderState, 0, len(x.live))
	for _, o := range x.live {
		live = append(live, o)
	}
	sort.Slice(live, func(i, j int) bool {
		if !live[i].arrival.Equal(live[j].arrival) {
			return live[i].arrival.Before(live[j].arrival)
		}
		return live[i].req.ClientID < live[j].req.ClientID
	})
	return live
}

// handleRequest processes a request reaching the matching engine.
func (x *Exchange) handleRequest(p *pending) ([]order.Event, error) {
	switch p.kind {
	case pendSubmit:
		if p.order.req.Type.Trigger() {
			return x.triggerArrive(p.order, false), nil
		}
		return x.arrive(p.order, false)
	case pendCancel:
		o := x.orders[p.client]
		if o == nil || o.status.Terminal() {
			return nil, nil
		}
		return x.cancelOrder(o, "")
	default:
		return x.cancelAll(p.instrument)
	}
}

func (x *Exchange) cancelAll(id instrument.ID) ([]order.Event, error) {
	var events []order.Event
	for _, o := range x.sortedResting() {
		if id != "" && o.req.Instrument != id {
			continue
		}
		more, err := x.cancelOrder(o, "")
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}

// cancelOrder cancels a live order. An order that has not arrived yet (a
// cancel that overtakes nothing, so only reachable through internal use) is
// cancelled where it stands.
func (x *Exchange) cancelOrder(o *orderState, reason Reason) ([]order.Event, error) {
	if o.status.Terminal() {
		return nil, nil
	}
	o.status = order.Canceled
	x.leave(o)
	return []order.Event{x.orderUpdate(o, string(reason))}, nil
}

// pruneReduceOnly cancels the resting reduce-only orders on an instrument
// that no longer have a position to reduce, as venues do when a position
// closes under them. skip is the order whose fill caused the change.
func (x *Exchange) pruneReduceOnly(id instrument.ID, skip *orderState) []order.Event {
	var events []order.Event
	for _, o := range x.sortedLive() {
		if o != skip && o.req.Instrument == id && o.req.ReduceOnly && x.reduceCapacity(o).IsZero() {
			o.status = order.Canceled
			x.leave(o)
			events = append(events, x.orderUpdate(o, string(ReasonReduceOnly)))
		}
	}
	return events
}

// leave takes an order out of the working set, or out of the trigger book.
func (x *Exchange) leave(o *orderState) {
	delete(x.live, o.id)
	delete(x.triggers, o.id)
	x.cfg.Fill.Forget(o.id)
}

// orderUpdate builds the Update event for an order's current state.
func (x *Exchange) orderUpdate(o *orderState, reason string) order.Event {
	u := x.updateOf(o, reason, x.received(x.now))
	return order.Event{Update: &u}
}

// updateOf is an order's current state, received at the given time.
func (x *Exchange) updateOf(o *orderState, reason string, received time.Time) order.Update {
	return order.Update{
		ClientID: o.req.ClientID, VenueOrderID: o.id, Instrument: o.req.Instrument, Status: o.status,
		Filled: o.filled, Remaining: o.remaining, Reason: reason,
		Exchange: x.now, Received: received,
	}
}

// fillOrder converts an order to the form fill models see.
func fillOrder(o *orderState) fill.Order {
	return fill.Order{
		ID: o.id, Client: o.req.ClientID, Spec: o.spec, Side: o.req.Side, Type: effectiveType(o.req),
		Limit: o.req.Price, TimeInForce: effectiveTIF(o.req), PostOnly: o.req.PostOnly,
		Remaining: o.remaining, Arrival: o.arrival,
	}
}

// arrive handles an order reaching the matching engine. sync says the caller
// is still answering the request, so a refusal goes in the Ack and not in an
// Update.
func (x *Exchange) arrive(o *orderState, sync bool) ([]order.Event, error) {
	o.arrival = x.now
	refuse := func(reason Reason, detail string) []order.Event {
		o.status = order.Rejected
		o.ack.Status, o.ack.Reason = order.Rejected, reason.withDetail(detail)
		if sync {
			return nil
		}
		return []order.Event{x.orderUpdate(o, o.ack.Reason)}
	}
	if o.spec.Kind.Expires() && !x.now.Before(o.spec.Expiry) {
		return refuse(ReasonInstrumentExpired, ""), nil
	}
	if x.india.enabled && x.isIntradayCutoff(x.now) && x.isOpeningIntraday(o.req) {
		return refuse(ReasonIntradayCutoff, ""), nil
	}
	reason, err := x.admit(o)
	if err != nil {
		return nil, err
	}
	if reason != "" {
		return refuse(reason, ""), nil
	}
	res, err := x.cfg.Fill.Arrive(fillOrder(o))
	if err != nil {
		return nil, err
	}
	if res.After == fill.Reject && len(res.Executions) == 0 {
		return refuse(Reason(res.Reason), ""), nil
	}
	x.live[o.id] = o
	events := []order.Event{x.orderUpdate(o, "")}
	more, err := x.applyResult(o, res)
	if err != nil {
		return nil, err
	}
	return append(events, more...), nil
}

// applyResult applies a model's decision for one order: its executions, then
// what becomes of the remainder.
func (x *Exchange) applyResult(o *orderState, res fill.Result) ([]order.Event, error) {
	var events []order.Event
	for _, ex := range res.Executions {
		more, err := x.fillOrder(o, ex)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
		if o.status.Terminal() {
			return events, nil
		}
	}
	switch {
	case res.After == fill.Rest && len(res.Executions) > 0 && effectiveTIF(o.req) != order.GoodTillCancel:
		// An immediate order's execution was cut short (a reduce-only cap):
		// what is left must not rest.
		res.Reason = string(ReasonImmediateUnfilled)
	case res.After == fill.Rest:
		return events, nil
	}
	o.status = order.Expired
	if res.After == fill.Reject && o.filled.IsZero() {
		o.status = order.Rejected
	}
	x.leave(o)
	return append(events, x.orderUpdate(o, res.Reason)), nil
}

// matchWorking asks the fill model what the event just observed does to the
// working orders and applies it.
func (x *Exchange) matchWorking(e marketdata.Event) ([]order.Event, error) {
	if len(x.live) == 0 {
		return nil, nil
	}
	live := x.sortedLive()
	working := make([]fill.Order, len(live))
	for i, o := range live {
		working[i] = fillOrder(o)
	}
	results, err := x.cfg.Fill.Match(e, working)
	if err != nil {
		return nil, err
	}
	var events []order.Event
	for _, r := range results {
		o := x.live[r.OrderID]
		if o == nil {
			continue
		}
		more, err := x.applyResult(o, r)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}
