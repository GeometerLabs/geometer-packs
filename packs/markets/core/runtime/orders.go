// From dedun/core/runtime/orders.go, 5 Dec 2026; changes: module path renamed; removed protective order flag.

package runtime

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// working is one order the runtime has sent and the venue has not finished.
type working struct {
	approved   risk.Approved
	request    order.Request
	decisionID string
	// leg and attempt make the order's client ID; a retry of the same leg
	// is attempt+1.
	leg, attempt int
	sentAt       time.Time
	// deadline is when a passive order gives up and crosses; zero for orders
	// that rest until filled or cancelled.
	deadline   time.Time
	filled     decimal.Decimal
	status     order.Status
	cancelSent bool
	// crossAfterCancel asks for the unfilled remainder to be sent as an
	// aggressive order once the venue confirms the cancel of a passive order
	// that reached its deadline; followUps sends it as soon as the order is
	// finished.
	crossAfterCancel bool
	// crossOnMarket asks for the same of a post-only order the venue ended
	// itself (see endedByVenue), but waits for the instrument's next market
	// event to send it.
	crossOnMarket bool
	// crossed records that the runtime owns the unfilled remainder of this
	// order: it was, or on the instrument's next market event will be, taken
	// into an aggressive follow-up order. The follow-up may be refused by the
	// gate, which is recorded as a refusal on the decision. A driver that
	// watches for legs that failed can leave this order's end to the
	// follow-up and the refusal.
	crossed bool
	// flattening marks an order the kill switch's Flatten plan placed: an
	// immediate-or-cancel, reduce-only order that the venue fills or expires
	// on its own. Neither a later Flatten plan nor a replan cancels it; only
	// Halted, the hands-off stop, does.
	flattening bool
}

func (w *working) remaining() decimal.Decimal { return w.request.Size.Sub(w.filled) }

// signedRemaining is the remaining size signed by side.
func (w *working) signedRemaining() decimal.Decimal {
	if w.request.Side == order.Sell {
		return w.remaining().Neg()
	}
	return w.remaining()
}

// orders tracks the runtime's orders through their lifecycle. Every order
// is joined to the decision that produced it.
type orders struct {
	byClient map[order.ClientID]*working
	// decisionOf keeps the decision of every order ever sent, so a late fill
	// on a finished order still joins to its decision.
	decisionOf map[order.ClientID]string
	sent       []time.Time
	// emergencySent holds the send times of the emergency lane's orders,
	// intents the times intents arrived and cancels the send times of
	// cancels, for the gate's emergency rate, orders-per-intent and cancel
	// rate limits. All are pruned with sent.
	emergencySent []time.Time
	intents       []time.Time
	cancels       []time.Time
	// awaitingCross holds the finished post-only orders whose remainder waits
	// for the instrument's next market event (working.crossOnMarket): usually
	// none, so that event does not scan every order ever sent.
	awaitingCross map[order.ClientID]*working
	// live holds the orders whose status is not terminal, and crossing those
	// with crossAfterCancel set, so that openAll and followUps, which run on
	// every event, look at the few orders still working rather than at every
	// order ever sent. byClient keeps them all, for late fills and updates.
	// track and markCross keep both in step with the orders' fields.
	live     map[order.ClientID]*working
	crossing map[order.ClientID]*working
}

func newOrders() *orders {
	return &orders{byClient: map[order.ClientID]*working{}, decisionOf: map[order.ClientID]string{},
		live: map[order.ClientID]*working{}, crossing: map[order.ClientID]*working{}}
}

// track files an order under live by its status: after every change of it.
func (o *orders) track(w *working) {
	if w.status.Terminal() {
		delete(o.live, w.request.ClientID)
	} else {
		o.live[w.request.ClientID] = w
	}
}

// markCross sets an order's crossAfterCancel and files it under crossing.
func (o *orders) markCross(w *working) {
	w.crossAfterCancel = true
	o.crossing[w.request.ClientID] = w
}

func (o *orders) add(a risk.Approved, decisionID string, leg, attempt int, at, deadline time.Time) {
	req := a.Request()
	w := &working{approved: a, request: req, decisionID: decisionID, leg: leg, attempt: attempt, sentAt: at, deadline: deadline, status: order.Open}
	o.byClient[req.ClientID] = w
	o.track(w)
	o.decisionOf[req.ClientID] = decisionID
	o.sent = append(o.sent, at)
	if a.Emergency() {
		o.emergencySent = append(o.emergencySent, at)
	}
}

// intent records that an intent arrived at at: a leg of a decision, or a
// placement the kill switch's plan asked for.
func (o *orders) intent(at time.Time) { o.intents = append(o.intents, at) }

// cancelled records that a cancel was sent at at.
func (o *orders) cancelled(at time.Time) { o.cancels = append(o.cancels, at) }

// open returns the unfinished orders working toward the strategy's targets on
// an instrument (all instruments when id is empty), in client ID order.
func (o *orders) open(id instrument.ID) []*working {
	return o.openAll(id)
}

// openAll returns every unfinished order on an instrument (all instruments
// when id is empty), protective orders included, in client ID order.
func (o *orders) openAll(id instrument.ID) []*working {
	var out []*working
	for _, w := range o.live {
		if !w.status.Terminal() && (id == "" || w.request.Instrument == id) {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b *working) int {
		switch {
		case a.request.ClientID < b.request.ClientID:
			return -1
		case a.request.ClientID > b.request.ClientID:
			return 1
		}
		return 0
	})
	return out
}

// reducingQty is the unfilled size of open reduce-only orders on an
// instrument, which the gate must not count twice. A Flatten plan's order
// counts even without the flag: on spot it is sent without one (spot venues
// refuse it), and it only ever reduces. Protective orders do not count (see
// protect.go): they are untriggered, and when one fires the venue's
// reduce-only flag caps it at what is left.
func (o *orders) reducingQty(id instrument.ID) decimal.Decimal {
	total := decimal.Zero
	for _, w := range o.open(id) {
		if w.request.ReduceOnly || w.flattening {
			total = total.Add(w.remaining())
		}
	}
	return total
}

// recent returns the send times after now - window, later ones included: an
// order approved ahead of the market's time (see Engine.EvaluateAt) still
// counts against a check at an earlier time. It changes nothing; prune does.
func (o *orders) recent(now time.Time, window time.Duration) []time.Time {
	cutoff := now.Add(-window)
	var out []time.Time
	for _, t := range o.sent {
		if t.After(cutoff) {
			out = append(out, t)
		}
	}
	return out
}

// prune forgets the send times at or before cutoff. The runtime prunes by
// the market's time only, so a check at a later clock never drops a send
// that a later check at market time must still count.
func (o *orders) prune(cutoff time.Time) {
	o.sent = pruneTimes(o.sent, cutoff)
	o.emergencySent = pruneTimes(o.emergencySent, cutoff)
	o.intents = pruneTimes(o.intents, cutoff)
	o.cancels = pruneTimes(o.cancels, cutoff)
}

func pruneTimes(times []time.Time, cutoff time.Time) []time.Time {
	keep := times[:0]
	for _, t := range times {
		if t.After(cutoff) {
			keep = append(keep, t)
		}
	}
	return keep
}

// ack records the venue's answer to a placement.
func (o *orders) ack(a order.Ack) {
	if w, ok := o.byClient[a.ClientID]; ok {
		prev := w.status
		w.status = a.Status
		o.track(w)
		o.awaitCross(w, prev)
	}
}

// awaitCross applies working.endedByVenue to a status change and remembers an
// order that now waits for its crossing.
func (o *orders) awaitCross(w *working, prev order.Status) {
	w.endedByVenue(prev)
	if w.crossOnMarket {
		if o.awaitingCross == nil {
			o.awaitingCross = map[order.ClientID]*working{}
		}
		o.awaitingCross[w.request.ClientID] = w
	}
}

// update records an order state change from the execution stream.
func (o *orders) update(u order.Update) *working {
	w, ok := o.byClient[u.ClientID]
	if !ok {
		return nil
	}
	prev := w.status
	w.status = u.Status
	o.track(w)
	if u.Filled.GreaterThan(w.filled) {
		w.filled = u.Filled
	}
	o.awaitCross(w, prev)
	return w
}

// endedByVenue hands the remainder of a post-only order to the runtime when
// the venue has just ended the order itself with size unfilled: it refused it
// (Rejected: it would have taken liquidity, or the venue would not take it)
// or expired it (Expired, with no cancel of the runtime's behind it). prev is
// the status before the change; only the move from unfinished to finished
// counts, so the acknowledgement and the stream saying the same thing do not
// cross twice.
//
// Crossing is the order's own contract: a passive-first order waits at the
// touch for MaxWait and then takes the rest, and an order the venue ended
// early has simply run out of waiting. The remainder goes through the gate
// like any order (Engine.crossEnded sends it by Engine.send), so a hold, a
// limit or a stale approval refuses it as it would any other. It is a market
// order, not post-only, so it cannot be ended by the same refusal and cross
// again: there is at most one crossing per passive order. If the venue
// refused the order for another reason (a balance, a halted symbol), the
// crossing is refused for it too, and the driver sees a failed leg as before.
//
// The crossing waits for the instrument's next market event instead of going
// out with the venue's answer, as a cancelled passive order's does. A
// simulated venue answers a next-bar order when the bar arrives, before the
// runtime has seen the bar, so the market the runtime would judge the order
// on is a bar old and the approval would be too, and the driver that sends it
// would find it expired. After the event the runtime's view is current. A live
// venue answers while market events are flowing, so the wait is the gap to
// the instrument's next one.
func (w *working) endedByVenue(prev order.Status) {
	if !w.request.PostOnly || w.flattening || w.cancelSent || prev.Terminal() {
		return
	}
	if w.status != order.Rejected && w.status != order.Expired {
		return
	}
	if w.remaining().IsPositive() {
		w.crossOnMarket, w.crossed = true, true
	}
}

// fill records a fill and returns the decision it joins to.
func (o *orders) fill(f order.Fill) string {
	if w, ok := o.byClient[f.ClientID]; ok {
		w.filled = w.filled.Add(f.Size)
		if !w.filled.LessThan(w.request.Size) {
			w.status = order.Filled
			o.track(w)
		}
	}
	return o.decisionOf[f.ClientID]
}

// clientID derives an order's idempotency key from its decision, leg and
// attempt: the same decision always produces the same IDs, and a retry is a
// new attempt rather than a duplicate. IDs are at most 36 characters.
func clientID(decisionID string, leg, attempt int) order.ClientID {
	return order.ClientID(fmt.Sprintf("%s-%d-%d", decisionID, leg, attempt))
}

// freshAttempt returns attempt, or the first later one whose client ID was
// never sent. A client ID names one request for good: a venue refuses it for
// any other (core/sim answers ErrClientIDConflict). A replan of a leg whose
// order was cancelled, or a second remainder of it, is a new order and so a
// new attempt of that leg.
func (o *orders) freshAttempt(decisionID string, leg, attempt int) int {
	for {
		if _, used := o.decisionOf[clientID(decisionID, leg, attempt)]; !used {
			return attempt
		}
		attempt++
	}
}

// decisionID derives a decision's identifier from the strategy, the decision
// time and a sequence number.
func decisionID(strategy string, at time.Time, seq uint64) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%d", strategy, at.UnixNano(), seq))
	return "d" + hex.EncodeToString(sum[:])[:16]
}

// withdraw forgets an order that was approved but never sent.
func (o *orders) withdraw(id order.ClientID) {
	delete(o.byClient, id)
	delete(o.live, id)
	delete(o.crossing, id)
	delete(o.decisionOf, id)
	if n := len(o.sent); n > 0 {
		o.sent = o.sent[:n-1]
	}
}
