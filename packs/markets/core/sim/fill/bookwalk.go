// From dedun/core/sim/fill/bookwalk.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/internal/lob"
)

// BookWalk matches orders against order book snapshots and deltas and public
// trades, the highest-fidelity model: it prices depth and queue position.
//
// On arrival, against the book as observed:
//   - Market and marketable limit orders walk the opposite side's displayed
//     levels from the best price, taking each level's displayed size at that
//     level's price, as taker, up to the limit price if there is one. The
//     size taken is removed from the model's copy of the book until the
//     venue next reports that level, so a second order does not reuse it.
//   - A market order's remainder beyond the displayed depth is priced by the
//     slippage model from the last level reached, with the total displayed
//     depth as the reference volume, so a market order fills in full unless
//     the side is empty (then it is rejected).
//   - A marketable limit order's remainder rests (good-till-cancel) or is
//     cancelled (immediate-or-cancel); a fill-or-kill order the displayed
//     depth cannot fill in full is cancelled unfilled.
//   - A post-only order that would be marketable is rejected.
//   - A non-marketable good-till-cancel order rests at the back of the
//     queue at its price.
//
// Queue model. At each price level where the exchange has working orders the
// model keeps a first-in-first-out queue made of public volume (the level's
// displayed size, which does not include the exchange's own orders) and the
// exchange's orders. Public volume joins at the back; when the venue reports
// a smaller displayed size without a trade to explain it, the difference is
// taken to be cancellations, by default at the back of the queue, which is
// the pessimistic reading for an order near the front. A trade at the level's
// price consumes the queue from the front: an order fills, as maker at its
// limit, only once the volume ahead of it has traded.
//
// The cancel-ahead assumption is configurable (BookWalkConfig.Queue, see
// QueueModel). Under the default, CancelBack, every unexplained decrease is
// taken from the back, as above. Under CancelPower it is spread over the runs
// of public volume in the queue by the rule, so orders ahead of the
// exchange's order are taken to cancel too and its fill share advances.
// Because a feed reports a trade's book change and the trade itself in either
// order within one instant, a decrease is attributed only when the instant is
// over (the next event or arrival at a later time): the part the instant's
// trades at the level did not consume from the front is then attributed, by
// the rule, over the queue as it stands after those trades. The volume a
// trade consumed is never also counted as a cancellation, so the order does
// not advance twice for one trade.
//
// A trade strictly through the level (below a buy level, above a sell level),
// or a book that shows the opposite side strictly through the level, means
// the whole level has traded: every exchange order there fills in full at
// its limit price, limited, for a book cross, to the displayed size through
// the level.
//
// Known biases:
//   - CancelPower spreads each decrease by its expected share rather than
//     drawing where it happened, so the model is a deterministic estimate of
//     queue position, not a sample of it.
//   - Passive fills need trade events. A book-only feed never consumes the
//     queue, so resting orders fill only when the book crosses them; this
//     under-fills, which is the conservative direction.
//   - Aggressor side is used only to decide whether a trade at the level's
//     price hit the bid or the offer; trades with an unknown aggressor count
//     for either.
//   - Depth beyond what the venue shows is a stylised slippage cost.
//   - The queue is exact for the displayed book only; hidden and iceberg
//     liquidity are not modelled.
type BookWalk struct {
	slippage Slippage
	model    QueueModel
	books    map[instrument.ID]*lob.Book
	queues   map[queueKey]*queue
	byOrder  map[string]queueKey
	// now is the time of the latest event observed: the instant whose
	// unexplained decreases are still waiting to be attributed.
	now time.Time
}

// BookWalkConfig configures a BookWalk model.
type BookWalkConfig struct {
	// Slippage prices a market order's remainder beyond the displayed depth.
	Slippage Slippage
	// Queue is the cancel-ahead assumption. The zero value is CancelBack.
	Queue QueueModel
}

// NewBookWalk returns a BookWalk model.
func NewBookWalk(cfg BookWalkConfig) (*BookWalk, error) {
	if err := cfg.Slippage.Validate(); err != nil {
		return nil, err
	}
	if err := cfg.Queue.Validate(); err != nil {
		return nil, err
	}
	return &BookWalk{
		slippage: cfg.Slippage,
		model:    cfg.Queue,
		books:    map[instrument.ID]*lob.Book{},
		queues:   map[queueKey]*queue{},
		byOrder:  map[string]queueKey{},
	}, nil
}

// Name implements Model.
func (m *BookWalk) Name() string { return "book_walk" }

// queueKey identifies a price level on one side of one instrument. The
// price is held in canonical string form so the key is comparable.
type queueKey struct {
	instrument instrument.ID
	buy        bool
	price      string
}

// segment is a run of the queue: public volume (order empty) or one of the
// exchange's orders.
type segment struct {
	order string
	size  decimal.Decimal
}

// queue is the first-in-first-out queue at one level.
type queue struct {
	price    decimal.Decimal
	segments []segment
	// step is the instrument's quantity step, which cancellation shares are
	// rounded to; displayed is the level's displayed size as last reported.
	step      decimal.Decimal
	displayed decimal.Decimal
	// unexplained marks a decrease in displayed size, under CancelPower,
	// that has not been attributed yet: public volume above displayed waits
	// for the instant to end (see BookWalk.settle).
	unexplained bool
}

func keyFor(instr instrument.ID, buy bool, price decimal.Decimal) queueKey {
	return queueKey{instrument: instr, buy: buy, price: price.String()}
}

// sortedKeys returns the queue keys in a fixed order.
func (m *BookWalk) sortedKeys() []queueKey {
	keys := make([]queueKey, 0, len(m.queues))
	for k := range m.queues {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.instrument != b.instrument {
			return a.instrument < b.instrument
		}
		if a.buy != b.buy {
			return !a.buy
		}
		return a.price < b.price
	})
	return keys
}

// Observe implements Model.
func (m *BookWalk) Observe(e marketdata.Event) {
	if at := e.AvailableAt(); at.After(m.now) {
		m.settle()
		m.now = at
	}
	switch {
	case e.Book != nil:
		b := &lob.Book{}
		b.Snapshot(e.Book.Bids, e.Book.Asks)
		m.books[e.Book.Instrument] = b
		m.syncQueues(e.Book.Instrument, b)
	case e.BookDelta != nil:
		b := m.books[e.BookDelta.Instrument]
		if b == nil {
			b = &lob.Book{}
			m.books[e.BookDelta.Instrument] = b
		}
		b.Delta(e.BookDelta.Bids, e.BookDelta.Asks)
		m.syncQueues(e.BookDelta.Instrument, b)
	}
}

// syncQueues reconciles the public volume of every queue on an instrument
// with the displayed size now reported.
func (m *BookWalk) syncQueues(instr instrument.ID, b *lob.Book) {
	for _, k := range m.sortedKeys() {
		if k.instrument != instr {
			continue
		}
		q := m.queues[k]
		displayed := b.Displayed(k.buy, q.price)
		q.displayed = displayed
		if !displayed.LessThan(q.publicTotal()) {
			q.syncPublic(displayed)
			continue
		}
		// A decrease waits for the end of the instant: a trade in the same
		// instant may yet explain it (see settle).
		q.unexplained = true
	}
}

// settle attributes, by the cancel rule, the decreases of the instant that
// just ended: whatever public volume each queue still holds above its
// displayed size is cancellation that no trade explained. It runs before
// anything at a later time is observed or arrives.
func (m *BookWalk) settle() {
	for _, k := range m.sortedKeys() {
		q := m.queues[k]
		if !q.unexplained {
			continue
		}
		q.unexplained = false
		cut := q.publicTotal().Sub(q.displayed)
		if !cut.IsPositive() {
			continue
		}
		if m.model.back() {
			q.syncPublic(q.displayed)
			continue
		}
		// split never fails for a cut within the public volume, which this
		// is; should it, the decrease is taken from the back as CancelBack
		// would, the conservative reading.
		if err := q.cancelByRule(m.model, cut); err != nil {
			q.syncPublic(q.displayed)
		}
	}
}

// cancelByRule removes cut from the queue's public volume, split over its
// runs (public volume between the exchange's orders) by the model. Within a
// run the cut is taken from the back.
func (q *queue) cancelByRule(model QueueModel, cut decimal.Decimal) error {
	// runs[i] lists the indexes of the public segments of run i.
	var runs [][]int
	var sizes []decimal.Decimal
	open := false
	for i, s := range q.segments {
		if s.order != "" {
			open = false
			continue
		}
		if !open {
			runs, sizes, open = append(runs, nil), append(sizes, decimal.Zero), true
		}
		r := len(runs) - 1
		runs[r] = append(runs[r], i)
		sizes[r] = sizes[r].Add(s.size)
	}
	shares, err := model.split(sizes, cut, q.step)
	if err != nil {
		return err
	}
	for r, idx := range runs {
		left := shares[r]
		for j := len(idx) - 1; j >= 0 && left.IsPositive(); j-- {
			take := decimal.Min(q.segments[idx[j]].size, left)
			q.segments[idx[j]].size = q.segments[idx[j]].size.Sub(take)
			left = left.Sub(take)
		}
	}
	q.compact()
	return nil
}

// publicTotal sums the queue's public volume.
func (q *queue) publicTotal() decimal.Decimal {
	total := decimal.Zero
	for _, s := range q.segments {
		if s.order == "" {
			total = total.Add(s.size)
		}
	}
	return total
}

// syncPublic makes the queue's public volume equal displayed: growth joins
// at the back; shrinkage is taken from the back-most public volume.
func (q *queue) syncPublic(displayed decimal.Decimal) {
	diff := displayed.Sub(q.publicTotal())
	switch {
	case diff.IsPositive():
		if n := len(q.segments); n > 0 && q.segments[n-1].order == "" {
			q.segments[n-1].size = q.segments[n-1].size.Add(diff)
		} else {
			q.segments = append(q.segments, segment{size: diff})
		}
	case diff.IsNegative():
		cut := diff.Neg()
		for i := len(q.segments) - 1; i >= 0 && cut.IsPositive(); i-- {
			if q.segments[i].order != "" {
				continue
			}
			take := decimal.Min(q.segments[i].size, cut)
			q.segments[i].size = q.segments[i].size.Sub(take)
			cut = cut.Sub(take)
		}
		q.compact()
	}
}

// compact drops empty public segments.
func (q *queue) compact() {
	kept := q.segments[:0]
	for _, s := range q.segments {
		if s.order != "" || s.size.IsPositive() {
			kept = append(kept, s)
		}
	}
	q.segments = kept
}

// owns reports whether the queue still holds any of the exchange's orders.
func (q *queue) owns() bool {
	for _, s := range q.segments {
		if s.order != "" {
			return true
		}
	}
	return false
}

// consume trades v from the front of the queue and returns the executions of
// the exchange's orders it reached, keyed by order ID in queue order.
func (q *queue) consume(v decimal.Decimal) []fillAt {
	var fills []fillAt
	for i := range q.segments {
		if !v.IsPositive() {
			break
		}
		take := decimal.Min(q.segments[i].size, v)
		q.segments[i].size = q.segments[i].size.Sub(take)
		v = v.Sub(take)
		if q.segments[i].order != "" && take.IsPositive() {
			fills = append(fills, fillAt{q.segments[i].order, take})
		}
	}
	q.compact()
	return fills
}

// clear fills every order in the queue in full and empties it.
func (q *queue) clear() []fillAt {
	var fills []fillAt
	for _, s := range q.segments {
		if s.order != "" {
			fills = append(fills, fillAt{s.order, s.size})
		}
	}
	q.segments = nil
	return fills
}

type fillAt struct {
	order string
	size  decimal.Decimal
}

// Forget implements Model.
func (m *BookWalk) Forget(orderID string) {
	key, ok := m.byOrder[orderID]
	if !ok {
		return
	}
	delete(m.byOrder, orderID)
	q := m.queues[key]
	if q == nil {
		return
	}
	for i, s := range q.segments {
		if s.order == orderID {
			q.segments = append(q.segments[:i], q.segments[i+1:]...)
			break
		}
	}
	m.dropIfEmpty(key)
}

func (m *BookWalk) dropIfEmpty(key queueKey) {
	if q := m.queues[key]; q != nil && !q.owns() {
		delete(m.queues, key)
	}
}

// Arrive implements Model.
func (m *BookWalk) Arrive(o Order) (Result, error) {
	if o.Arrival.After(m.now) {
		m.settle()
	}
	b := m.books[o.Spec.ID]
	var levels []marketdata.Level
	if b != nil {
		levels = b.Side(o.isBuy())
	}
	if len(levels) == 0 && b == nil && o.Type == order.Market {
		return Result{OrderID: o.ID, After: Reject, Reason: ReasonNoMarketData}, nil
	}
	if len(levels) == 0 && o.Type == order.Market {
		return Result{OrderID: o.ID, After: Reject, Reason: ReasonNoLiquidity}, nil
	}
	marketable := len(levels) > 0 && o.marketable(levels[0].Price)
	if !marketable {
		if o.immediate() {
			return restOrExpire(o), nil
		}
		m.rest(o, b)
		return Result{OrderID: o.ID, After: Rest}, nil
	}
	if o.PostOnly {
		return Result{OrderID: o.ID, After: Reject, Reason: ReasonPostOnlyWouldCross}, nil
	}
	eligible := decimal.Zero
	depth := decimal.Zero
	for _, l := range levels {
		depth = depth.Add(l.Size)
		if o.marketable(l.Price) {
			eligible = eligible.Add(l.Size)
		}
	}
	if o.TimeInForce == order.FillOrKill && o.Remaining.GreaterThan(eligible) {
		return Result{OrderID: o.ID, After: Expire, Reason: ReasonFillOrKillUnfilled}, nil
	}
	r := Result{OrderID: o.ID, After: Rest}
	remaining := o.Remaining
	last := levels[0].Price
	for _, l := range levels {
		if !remaining.IsPositive() || !o.marketable(l.Price) {
			break
		}
		take := decimal.Min(remaining, l.Size)
		r.Executions = append(r.Executions, taker(o, l.Price, take))
		remaining = remaining.Sub(take)
		last = l.Price
	}
	m.deplete(o, r.Executions)
	switch {
	case !remaining.IsPositive():
	case o.Type == order.Market:
		slipped, err := m.slippage.Price(o.Spec, o.Side, last, remaining, depth)
		if err != nil {
			return Result{}, err
		}
		r.Executions = append(r.Executions, taker(o, slipped, remaining))
	case o.TimeInForce == order.ImmediateOrCancel:
		r.After, r.Reason = Expire, ReasonImmediateUnfilled
	default:
		rest := o
		rest.Remaining = remaining
		m.rest(rest, b)
	}
	return r, nil
}

// deplete removes the size an order took from the model's copy of the book.
func (m *BookWalk) deplete(o Order, executions []Execution) {
	b := m.books[o.Spec.ID]
	if b == nil {
		return
	}
	for _, ex := range executions {
		b.Take(o.isBuy(), ex.Price, ex.Size)
	}
}

// rest places the order at the back of the queue at its limit price.
func (m *BookWalk) rest(o Order, b *lob.Book) {
	key := keyFor(o.Spec.ID, o.isBuy(), o.Limit)
	q := m.queues[key]
	if q == nil {
		q = &queue{price: o.Limit, step: o.Spec.QuantityStep}
		if b != nil {
			if displayed := b.Displayed(o.isBuy(), o.Limit); displayed.IsPositive() {
				q.segments = append(q.segments, segment{size: displayed})
				q.displayed = displayed
			}
		}
		m.queues[key] = q
	}
	q.segments = append(q.segments, segment{order: o.ID, size: o.Remaining})
	m.byOrder[o.ID] = key
}

// Match implements Model.
func (m *BookWalk) Match(e marketdata.Event, working []Order) ([]Result, error) {
	executions := map[string][]Execution{}
	byID := map[string]Order{}
	for _, o := range working {
		byID[o.ID] = o
	}
	add := func(key queueKey, fills []fillAt) {
		for _, f := range fills {
			o, ok := byID[f.order]
			if !ok || !f.size.IsPositive() {
				continue
			}
			executions[f.order] = append(executions[f.order], maker(o, m.queues[key].price, f.size))
		}
	}
	switch {
	case e.Trade != nil:
		t := e.Trade
		for _, k := range m.sortedKeys() {
			if k.instrument != t.Instrument {
				continue
			}
			q := m.queues[k]
			var fills []fillAt
			switch {
			case k.buy && t.Price.LessThan(q.price), !k.buy && t.Price.GreaterThan(q.price):
				fills = q.clear()
			case t.Price.Equal(q.price) && ((k.buy && t.Aggressor != marketdata.Buy) || (!k.buy && t.Aggressor != marketdata.Sell)):
				fills = q.consume(t.Size)
			}
			add(k, fills)
		}
	case e.Book != nil || e.BookDelta != nil:
		instr := instrumentOf(e)
		b := m.books[instr]
		if b == nil {
			break
		}
		for _, k := range m.sortedKeys() {
			if k.instrument != instr {
				continue
			}
			q := m.queues[k]
			liquidity := decimal.Zero
			if k.buy {
				for _, l := range b.Asks {
					if l.Price.LessThan(q.price) {
						liquidity = liquidity.Add(l.Size)
					}
				}
			} else {
				for _, l := range b.Bids {
					if l.Price.GreaterThan(q.price) {
						liquidity = liquidity.Add(l.Size)
					}
				}
			}
			if !liquidity.IsPositive() {
				continue
			}
			var fills []fillAt
			for i := range q.segments {
				if q.segments[i].order == "" || !liquidity.IsPositive() {
					continue
				}
				take := decimal.Min(q.segments[i].size, liquidity)
				liquidity = liquidity.Sub(take)
				q.segments[i].size = q.segments[i].size.Sub(take)
				fills = append(fills, fillAt{q.segments[i].order, take})
			}
			q.compact()
			add(k, fills)
		}
	default:
		return nil, nil
	}
	var results []Result
	for _, o := range working {
		if ex, ok := executions[o.ID]; ok {
			results = append(results, Result{OrderID: o.ID, Executions: ex, After: Rest})
		}
	}
	// Drop queues that no longer hold an order: filled or cancelled.
	for _, k := range m.sortedKeys() {
		m.dropIfEmpty(k)
	}
	return results, nil
}

func instrumentOf(e marketdata.Event) instrument.ID {
	if e.Book != nil {
		return e.Book.Instrument
	}
	return e.BookDelta.Instrument
}
