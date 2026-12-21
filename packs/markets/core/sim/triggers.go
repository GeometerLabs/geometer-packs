// From dedun/core/sim/triggers.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// Trigger orders and good-till-date expiry.
//
// A trigger order (order.StopMarket, order.TakeProfitMarket) is held by the
// exchange outside the matching engine until it fires, as Binance's Algo
// Service and Deribit's untriggered orders are: the fill model never sees it,
// it reserves no margin, and it is listed by OpenOrders and cancelled by
// Cancel and CancelAll like any resting order.
//
// The rules, chosen to be conservative for a protective stop:
//
//   - On arrival the order is refused (ReasonWouldTrigger) if the price the
//     exchange values the instrument at (the mark, else the latest trade or
//     quote) already satisfies its trigger: Binance answers such an order
//     with -2021 "Order would immediately trigger". With no price yet it is
//     accepted.
//   - It fires on the first market event for its instrument whose price
//     satisfies order.Request.Triggers: a mark price, a trade, or a trade or
//     mark bar's low or high (a bar that trades through the trigger fires it,
//     whichever way the bar closed). Quotes, books and index prices never
//     fire it. A bar fires it at the bar's close, when the bar is known, so
//     bar data fires a stop later than the venue would: the error is at most
//     one bar, and its cost is whatever the price did meanwhile.
//   - A fired order reaches the matching engine at once as a market order
//     (immediate-or-cancel) under its own client ID, venue order ID and
//     arrival time, and the fill model executes it as it would any market
//     order: NextBar at the next bar's open, AtTouch at the touch. A
//     reduce-only one with nothing left to reduce is refused there
//     (ReasonReduceOnly), as Binance rejects a triggered reduce-only order
//     whose position has gone. An untriggered reduce-only order is not
//     cancelled when its position closes (pruneReduceOnly leaves it): it
//     waits, and its owner cancels it on exit.
//   - Firing emits no event of its own: the order stays Open until the fill
//     model fills it or the engine refuses it.
//   - A liquidation cancels the pool's trigger orders with its other orders.
//
// An order with ExpireAt (a good-till-date) is cancelled by the venue at that
// instant if it is still resting, triggered or not: an Update with status
// Expired and ReasonGoodTillDate, stamped at ExpireAt, processed in time
// order with the other scheduled items (after settlements and expiries of
// the same instant, before requests). One whose ExpireAt is not after its
// arrival is refused at Submit (ReasonInvalidRequest).

// triggerArrive handles a trigger order reaching the matching engine: it
// rests in the trigger book, or is refused if it would fire at once. sync is
// as for arrive.
func (x *Exchange) triggerArrive(o *orderState, sync bool) []order.Event {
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
		return refuse(ReasonInstrumentExpired, "")
	}
	if price, ok := x.market.price(o.spec.ID); ok && o.req.Triggers(price) {
		return refuse(ReasonWouldTrigger, "the price "+price.String()+" is already through the trigger "+o.req.TriggerPrice.String())
	}
	x.triggers[o.id] = o
	return []order.Event{x.orderUpdate(o, "")}
}

// fireTriggers fires the trigger orders on the event's instrument that its
// prices satisfy, in arrival then client ID order, and returns what the
// matching engine made of them.
func (x *Exchange) fireTriggers(e marketdata.Event) ([]order.Event, error) {
	if len(x.triggers) == 0 {
		return nil, nil
	}
	id, prices := triggerPrices(e)
	if id == "" {
		return nil, nil
	}
	var events []order.Event
	for _, o := range sortOrders(x.triggers) {
		if o.req.Instrument != id || !fires(o.req, prices) {
			continue
		}
		delete(x.triggers, o.id)
		more, err := x.arrive(o, false)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}

// fires reports whether any of prices satisfies the order's trigger.
func fires(req order.Request, prices []decimal.Decimal) bool {
	for _, p := range prices {
		if req.Triggers(p) {
			return true
		}
	}
	return false
}

// triggerPrices are the prices an event shows for its instrument that can
// fire a trigger order: a mark, a trade, or a trade or mark bar's range.
func triggerPrices(e marketdata.Event) (instrument.ID, []decimal.Decimal) {
	switch {
	case e.Mark != nil:
		return e.Mark.Instrument, []decimal.Decimal{e.Mark.Price}
	case e.Trade != nil:
		return e.Trade.Instrument, []decimal.Decimal{e.Trade.Price}
	case e.Bar != nil && (e.Bar.Source == marketdata.BarOfTrades || e.Bar.Source == marketdata.BarOfMark):
		return e.Bar.Instrument, []decimal.Decimal{e.Bar.Low, e.Bar.High}
	}
	return "", nil
}

// sortOrders returns orders by arrival time, then client ID, the order
// every walk over resting orders uses.
func sortOrders(m map[string]*orderState) []*orderState {
	out := make([]*orderState, 0, len(m))
	for _, o := range m {
		out = append(out, o)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].arrival.Equal(out[j].arrival) {
			return out[i].arrival.Before(out[j].arrival)
		}
		return out[i].req.ClientID < out[j].req.ClientID
	})
	return out
}

// sortedResting returns every resting order, in the matching engine or
// waiting for its trigger, by arrival time then client ID.
func (x *Exchange) sortedResting() []*orderState {
	if len(x.triggers) == 0 {
		return x.sortedLive()
	}
	all := make(map[string]*orderState, len(x.live)+len(x.triggers))
	for id, o := range x.live {
		all[id] = o
	}
	for id, o := range x.triggers {
		all[id] = o
	}
	return sortOrders(all)
}

// nextOrderExpiry is the earliest resting order whose good-till-date falls
// strictly before hi, if any.
func (x *Exchange) nextOrderExpiry(hi time.Time) (*orderState, bool) {
	var best *orderState
	for _, o := range x.sortedResting() {
		if o.req.ExpireAt.IsZero() || !o.req.ExpireAt.Before(hi) {
			continue
		}
		if best == nil || o.req.ExpireAt.Before(best.req.ExpireAt) {
			best = o
		}
	}
	return best, best != nil
}

// expireOrder cancels a resting order whose good-till-date has come.
func (x *Exchange) expireOrder(o *orderState) []order.Event {
	if o.status.Terminal() {
		return nil
	}
	o.status = order.Expired
	x.leave(o)
	return []order.Event{x.orderUpdate(o, string(ReasonGoodTillDate))}
}

// effectiveType is the type the matching engine works an order as: a fired
// trigger order is a market order.
func effectiveType(req order.Request) order.Type {
	if req.Type.Trigger() {
		return order.Market
	}
	return req.Type
}
