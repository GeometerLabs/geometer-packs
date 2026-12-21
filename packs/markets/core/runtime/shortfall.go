// From dedun/core/runtime/shortfall.go, 5 Dec 2026; changes: module path renamed.

package runtime

import (
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

// arrivals keeps the arrival price of every order the runtime sends: the
// benchmark its fills' implementation shortfall is measured against
// (Perold, 1988), which the book posts as a memo with each fill
// (portfolio.Context.Arrival).
//
// The arrival price is the instrument's mark when the decision first sent
// an order for it. Every later order of the same decision on the same
// instrument, a passive order's aggressive remainder or a slice of a
// schedule, keeps that price, so the shortfall of the whole decision is
// measured from the moment it was taken, delay included. A kill-switch plan
// is its own decision, priced when it acts. An instrument with no mark yet
// has no arrival price, and its fills post no shortfall.
type arrivals struct {
	byDecision map[decisionLeg]decimal.Decimal
	byOrder    map[order.ClientID]decimal.Decimal
}

type decisionLeg struct {
	decision   string
	instrument instrument.ID
}

// noteArrival records the arrival price of an order sent for a decision.
func (e *Engine) noteArrival(decision string, id instrument.ID, client order.ClientID) {
	if e.arrivals == nil {
		e.arrivals = &arrivals{byDecision: map[decisionLeg]decimal.Decimal{}, byOrder: map[order.ClientID]decimal.Decimal{}}
	}
	key := decisionLeg{decision, id}
	price, ok := e.arrivals.byDecision[key]
	if !ok {
		mark, known := e.market.Mark(id)
		if !known || !mark.IsPositive() {
			return
		}
		price = mark
		e.arrivals.byDecision[key] = price
	}
	e.arrivals.byOrder[client] = price
}

// arrivalOf is the arrival price of an order, zero when none is known
// (venue-initiated fills, orders of an earlier session).
func (e *Engine) arrivalOf(client order.ClientID) decimal.Decimal {
	if e.arrivals == nil || client == "" {
		return decimal.Zero
	}
	return e.arrivals.byOrder[client]
}

// FillBasis is what a fill's cost is judged against: the decision its order
// belonged to, when that decision was taken, and the arrival price.
type FillBasis struct {
	DecisionID string
	DecisionAt time.Time
	Arrival    decimal.Decimal
}

// FillBasis returns the basis of the fills of an order the runtime sent in
// this session. It reports false for an order it does not know (a
// venue-initiated fill, an order of an earlier session) and for one with no
// arrival price, because a basis made up would be worse than none.
//
// A kill-switch order is its own decision, timed when it was sent.
func (e *Engine) FillBasis(client order.ClientID) (FillBasis, bool) {
	if client == "" || e.orders == nil {
		return FillBasis{}, false
	}
	id, ok := e.orders.decisionOf[client]
	if !ok || id == "" {
		return FillBasis{}, false
	}
	arrival := e.arrivalOf(client)
	if !arrival.IsPositive() {
		return FillBasis{}, false
	}
	var at time.Time
	for i := len(e.decisions) - 1; i >= 0; i-- {
		if e.decisions[i].ID == id {
			at = e.decisions[i].At
			break
		}
	}
	if at.IsZero() {
		w, found := e.orders.byClient[client]
		if !found {
			return FillBasis{}, false
		}
		at = w.sentAt
	}
	return FillBasis{DecisionID: id, DecisionAt: at.UTC(), Arrival: arrival}, true
}
