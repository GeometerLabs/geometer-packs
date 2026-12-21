// From dedun/core/sim/exchange.go, 5 Dec 2026; changes: module path renamed; removed perpetual funding hooks and state.

package sim

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Exchange simulates one venue.
//
// It is driven by calls, not by a clock: OnMarket feeds it the venue's market
// events in marketdata.Compare order, Submit, Cancel and CancelAll send it
// requests, and every call returns the execution events a real venue's stream
// would have emitted. An Exchange is not safe for concurrent use.
type Exchange struct {
	cfg     Config
	now     time.Time
	started bool
	halted  error

	// counters make every ID deterministic.
	orderSeq, tradeSeq, arrivalSeq uint64
	// lat counts latency draws (see LatencyModel).
	lat latencyState

	orders   map[order.ClientID]*orderState
	live     map[string]*orderState // arrived and not terminal, by venue order ID
	triggers map[string]*orderState // trigger orders waiting to fire, by venue order ID (triggers.go)
	inflight []*pending             // sent and not yet arrived, in arrival order

	wallet    map[money.Asset]decimal.Decimal // derivatives wallet (and the shared one)
	spot      map[money.Asset]decimal.Decimal // spot wallet, when not shared
	positions map[instrument.ID]holding
	specs     map[instrument.ID]instrument.Spec
	rounding  map[money.Asset]decimal.Rounding

	market     *marketView
	expired    map[instrument.ID]bool
	delivery   map[instrument.ID]decimal.Decimal
	shortfalls []Shortfall
	// lastTraded is the latest instrument whose position changed in each
	// settle asset's pool, which names the insurance credit's instrument.
	lastTraded map[money.Asset]instrument.ID
	// opening are the starting balances, in asset order.
	opening []opening
	// transfers are the wallet transfers made, by caller-chosen ID.
	transfers map[string]transfer
	// shocks are the stress shocks configured, nil when there are none.
	shocks *shockState
	// deleveraged records every auto-deleveraging, shocks' and injected.
	deleveraged []Deleveraging
	// india holds Indian market simulation state (T+1 delivery, intraday
	// square-off, circuit price bands); see india.go.
	india indiaState
}

// Shortfall records a loss the venue absorbed because a liquidated account's
// balance could not cover it. The exchange credits it back to the balance
// with a Settlement cash flow whose ID starts "insurance:", so the balance is
// never negative and the loss is never silent. A real venue pays it from its
// insurance fund, or socialises it through auto-deleveraging; neither is
// modelled.
type Shortfall struct {
	Asset  money.Asset
	Amount decimal.Decimal
	At     time.Time
}

// New returns an Exchange with the configured starting balances.
func New(cfg Config) (*Exchange, error) {
	derivatives, spot, err := cfg.validate()
	if err != nil {
		return nil, err
	}
	shocks, err := validateShocks(cfg.Shocks)
	if err != nil {
		return nil, err
	}
	india, err := initIndia(cfg.India)
	if err != nil {
		return nil, err
	}
	x := &Exchange{
		cfg:       cfg,
		orders:    map[order.ClientID]*orderState{},
		live:      map[string]*orderState{},
		triggers:  map[string]*orderState{},
		wallet:    map[money.Asset]decimal.Decimal{},
		spot:      map[money.Asset]decimal.Decimal{},
		transfers: map[string]transfer{},
		positions: map[instrument.ID]holding{},
		specs:     map[instrument.ID]instrument.Spec{},
		rounding:  map[money.Asset]decimal.Rounding{},
		market:    newMarketView(),
		expired:   map[instrument.ID]bool{},
		delivery:  map[instrument.ID]decimal.Decimal{},

		lastTraded: map[money.Asset]instrument.ID{},
		shocks:     shocks,
		india:      india,
	}
	for _, asset := range derivatives {
		x.wallet[asset] = cfg.Balances[asset]
		if cfg.Balances[asset].IsPositive() {
			x.opening = append(x.opening, opening{id: "opening:" + string(asset), amount: money.New(asset, cfg.Balances[asset])})
		}
	}
	for _, asset := range spot {
		x.spot[asset] = cfg.SpotBalances[asset]
		if cfg.SpotBalances[asset].IsPositive() {
			x.opening = append(x.opening, opening{id: "opening:spot:" + string(asset), amount: money.New(asset, cfg.SpotBalances[asset])})
		}
	}
	return x, nil
}

// opening is one starting balance and the ID of its cash flow.
type opening struct {
	id     string
	amount money.Amount
}

// OpeningBalances returns the starting balances as Transfer cash flows (IDs
// "opening:<asset>" for the derivatives wallet and "opening:spot:<asset>" for
// the spot wallet) stamped at the given time, which a consumer books to
// start its own books from the same capital. The exchange never emits them
// itself: a real venue reports its starting balances through its account
// statement, not its execution stream.
func (x *Exchange) OpeningBalances(at time.Time) []order.Event {
	events := make([]order.Event, 0, len(x.opening))
	for _, o := range x.opening {
		// A statement, not an emitted event: stamped without a latency draw,
		// so asking for it never changes a run.
		events = append(events, order.Event{CashFlow: &account.CashFlow{
			ID: o.id, Kind: account.Transfer, Amount: o.amount, Exchange: at.UTC(), Received: x.stamp(at.UTC())}})
	}
	return events
}

// Venue is the venue the exchange simulates.
func (x *Exchange) Venue() string { return x.cfg.Venue }

// Now is the exchange's simulated time: the latest time any call has
// advanced it to. It is the zero time before the first call.
func (x *Exchange) Now() time.Time { return x.now }

// Shortfalls lists the losses the venue absorbed in liquidations, oldest
// first.
func (x *Exchange) Shortfalls() []Shortfall { return append([]Shortfall(nil), x.shortfalls...) }

// SetDeliveryPrice fixes the price a dated instrument settles at, taking
// precedence over index prices. Use it with the venue's published delivery
// price when replaying history; it must be set before the instrument expires.
func (x *Exchange) SetDeliveryPrice(id instrument.ID, price decimal.Decimal) error {
	if !price.IsPositive() {
		return fmt.Errorf("sim: delivery price %s must be positive", price)
	}
	x.delivery[id] = price
	return nil
}

// ledger returns the rounding of an asset.
func (x *Exchange) ledger(asset money.Asset) (decimal.Rounding, error) {
	if r, ok := x.rounding[asset]; ok {
		return r, nil
	}
	r, err := x.cfg.Rules.Ledger(asset)
	if err != nil {
		return decimal.Rounding{}, fmt.Errorf("sim: %w", err)
	}
	x.rounding[asset] = r
	return r, nil
}

// guard returns the error to give a call made on a halted exchange.
func (x *Exchange) guard() error {
	if x.halted != nil {
		return fmt.Errorf("%w: %w", ErrHalted, x.halted)
	}
	return nil
}

// fail halts the exchange: a processing step failed after state may have
// changed.
func (x *Exchange) fail(err error) error {
	x.halted = err
	return err
}

// received is when the caller learns of something the venue did at t: the
// fixed report delay plus, with a latency model, a response draw.
func (x *Exchange) received(t time.Time) time.Time {
	if m := x.cfg.Latency.Model; m != nil {
		return t.Add(x.cfg.Latency.Report + x.draw(streamResponse, m.Response))
	}
	return t.Add(x.cfg.Latency.Report)
}

// tradeID returns the next execution ID.
func (x *Exchange) tradeID() string {
	x.tradeSeq++
	return "T" + strconv.FormatUint(x.tradeSeq, 10)
}

// OnMarket advances the exchange to the event's AvailableAt time and applies
// the event. Events must arrive in marketdata.Compare order; an event before
// the exchange's clock is refused with ErrTimeOrder and changes nothing.
//
// In order, it: processes what falls due before the event (continuous
// funding settlements and expiries strictly before it, and orders and
// cancels that reached the matching engine by then); applies the event to
// the market view and the fill model; pays settled periodic funding; applies
// any stress shock that has fallen due (Config.Shocks); fires the trigger
// orders the event's prices reach (triggers.go); matches working orders,
// unless a halt shock covers the time; then checks margin and liquidates.
// The returned events are
// in the order they happened. Events from scheduled processing are stamped
// with their scheduled time, everything else with the event's time.
func (x *Exchange) OnMarket(e marketdata.Event) ([]order.Event, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	if e.Venue != x.cfg.Venue {
		return nil, fmt.Errorf("%w: %q, want %q", ErrWrongVenue, e.Venue, x.cfg.Venue)
	}
	if err := e.Validate(); err != nil {
		return nil, err
	}
	at := e.AvailableAt().UTC()
	if x.started && at.Before(x.now) {
		return nil, fmt.Errorf("%w: event at %s, clock at %s", ErrTimeOrder, at.Format(time.RFC3339Nano), x.now.Format(time.RFC3339Nano))
	}
	if !x.started {
		x.started, x.now = true, at
	}
	events, err := x.advance(at, false)
	if err != nil {
		return nil, x.fail(err)
	}
	x.market.observe(e)
	x.cfg.Fill.Observe(e)
	more, err := x.squareOffIntradayIfDue(marketdataEventMarker{})
	if err != nil {
		return nil, x.fail(err)
	}
	events = append(events, more...)
	for _, step := range []func(marketdata.Event) ([]order.Event, error){x.applyShocks, x.fireTriggers, x.matchUnlessHalted} {
		more, err := step(e)
		if err != nil {
			return nil, x.fail(err)
		}
		events = append(events, more...)
	}
	more, err = x.enforceMargin()
	if err != nil {
		return nil, x.fail(err)
	}
	return append(events, more...), nil
}

// Advance moves the exchange's clock to a time with no market event, for
// callers that know time has passed without one (the end of a replay, a
// heartbeat). Unlike OnMarket it also processes scheduled items falling
// exactly at the time. A time before the clock is refused with ErrTimeOrder.
func (x *Exchange) Advance(to time.Time) ([]order.Event, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	return x.moveTo(to, true)
}

// moveTo advances the clock to at, checks margin if time passed, and returns
// what happened. Scheduled items at exactly at are processed only when
// inclusive: a caller that is not an event source (Submit) must not close
// the books on an instant at which more events may still arrive.
func (x *Exchange) moveTo(at time.Time, inclusive bool) ([]order.Event, error) {
	at = at.UTC()
	if x.started && at.Before(x.now) {
		return nil, fmt.Errorf("%w: call at %s, clock at %s", ErrTimeOrder, at.Format(time.RFC3339Nano), x.now.Format(time.RFC3339Nano))
	}
	previous := x.now
	if !x.started {
		x.started, x.now = true, at
	}
	events, err := x.advance(at, inclusive)
	if err != nil {
		return nil, x.fail(err)
	}
	if !at.Equal(previous) || len(events) > 0 {
		more, err := x.enforceMargin()
		if err != nil {
			return nil, x.fail(err)
		}
		events = append(events, more...)
	}
	return events, nil
}

// pending is a request in flight to the matching engine.
type pending struct {
	kind       pendingKind
	arrival    time.Time
	seq        uint64
	order      *orderState
	client     order.ClientID
	instrument instrument.ID
}

type pendingKind int

const (
	pendSubmit pendingKind = iota
	pendCancel
	pendCancelAll
)

// dueKind ranks what can fall due at the same instant: scheduled processing
// goes before requests reaching the engine.
type dueKind int

const (
	dueExpiry dueKind = iota
	// dueIntradaySquareOff closes open ProductIntraday positions at the
	// broker's configured IST square-off cut-off (india.go).
	dueIntradaySquareOff
	// dueOrderExpiry is an order's good-till-date (triggers.go).
	dueOrderExpiry
	dueRequest
)

type due struct {
	at         time.Time
	kind       dueKind
	instrument instrument.ID
	request    *pending
	order      *orderState
}

func (d due) before(o due) bool {
	if !d.at.Equal(o.at) {
		return d.at.Before(o.at)
	}
	if d.kind != o.kind {
		return d.kind < o.kind
	}
	if d.instrument != o.instrument {
		return d.instrument < o.instrument
	}
	return d.request != nil && o.request != nil && d.request.seq < o.request.seq
}

// advance processes everything due up to limit in time order and leaves the
// clock at limit. Requests that reached the engine by limit are always
// processed; scheduled items (settlements, expiries) are processed when
// strictly before limit, or also at limit when inclusive. Every item is
// handled once, whatever the call boundaries: settlements by a per-
// instrument cursor, expiries by a done flag, requests by leaving the queue.
func (x *Exchange) advance(limit time.Time, inclusive bool) ([]order.Event, error) {
	var events []order.Event
	hi := limit
	if inclusive {
		hi = limit.Add(time.Nanosecond)
	}
	for {
		next, ok, err := x.nextDue(limit, hi)
		if err != nil {
			return nil, err
		}
		if !ok {
			break
		}
		if err := x.advanceClock(next.at); err != nil {
			return nil, err
		}
		var more []order.Event
		switch next.kind {
		case dueExpiry:
			more, err = x.settleExpiry(next.instrument, next.at)
		case dueIntradaySquareOff:
			more, err = x.squareOffIntraday()
		case dueOrderExpiry:
			more = x.expireOrder(next.order)
		case dueRequest:
			x.inflight = x.inflight[1:]
			more, err = x.handleRequest(next.request)
		}
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	if err := x.advanceClock(limit); err != nil {
		return nil, err
	}
	return events, nil
}

// nextDue finds the earliest item due: requests arriving at or before limit,
// and scheduled items strictly before hi.
func (x *Exchange) nextDue(limit, hi time.Time) (due, bool, error) {
	var best due
	found := false
	consider := func(d due) {
		if !found || d.before(best) {
			best, found = d, true
		}
	}
	if len(x.inflight) > 0 && !x.inflight[0].arrival.After(limit) {
		consider(due{at: x.inflight[0].arrival, kind: dueRequest, request: x.inflight[0]})
	}
	for _, id := range sortedKeys(x.specs) {
		spec := x.specs[id]
		if spec.Kind.Expires() && !x.expired[id] && spec.Expiry.Before(hi) {
			consider(due{at: spec.Expiry, kind: dueExpiry, instrument: id})
		}
	}
	if sqAt, ok := x.nextIntradaySquareOff(hi); ok {
		consider(due{at: sqAt, kind: dueIntradaySquareOff})
	}
	if o, ok := x.nextOrderExpiry(hi); ok {
		consider(due{at: o.req.ExpireAt, kind: dueOrderExpiry, instrument: o.req.Instrument, order: o})
	}
	return best, found, nil
}

// advanceClock moves the clock forward.
func (x *Exchange) advanceClock(t time.Time) error {
	if t.Before(x.now) {
		return fmt.Errorf("sim: internal: clock asked to move back from %s to %s", x.now, t)
	}
	x.now = t
	return nil
}

// sortedKeys returns a map's keys in sorted order, for deterministic walks.
func sortedKeys[K ~string, V any](m map[K]V) []K {
	keys := make([]K, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	return keys
}

// cashFlow builds a cash flow event stamped at t.
func (x *Exchange) cashFlow(id string, kind account.CashFlowKind, instr instrument.ID, amount money.Amount, t time.Time) order.Event {
	return order.Event{CashFlow: &account.CashFlow{
		ID: id, Kind: kind, Instrument: instr, Amount: amount, Exchange: t, Received: x.received(t),
	}}
}

// timeKey formats a time for use in IDs.
func timeKey(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }
