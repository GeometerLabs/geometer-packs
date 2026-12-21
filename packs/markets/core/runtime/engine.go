// From dedun/core/runtime/engine.go, 5 Dec 2026; changes: module path renamed; removed schedule, funding-window, protection, margin-mode, collateral, peg, and liquidation hooks.

package runtime

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/risk"
)

// PriceSource says how an asset converts into the reporting asset: at a
// fixed rate (a stablecoin pegged by assumption, stated in config) or at an
// instrument's mark.
type PriceSource struct {
	Fixed      decimal.Decimal
	Instrument instrument.ID
	// Invert takes 1 ÷ mark, for an instrument quoted the other way round.
	Invert bool
}

// HealthSource reports what the runtime cannot know from market events:
// connection state, reconciliation status, clock skew and regime. Backtests
// report a healthy, reconciled venue.
type HealthSource func(at time.Time) (risk.ConnStatus, risk.ReconStatus, time.Duration, risk.Regime)

// HealthyBacktest is the HealthSource for replays.
func HealthyBacktest(time.Time) (risk.ConnStatus, risk.ReconStatus, time.Duration, risk.Regime) {
	return risk.ConnConnected, risk.ReconClean, 0, risk.RegimeNormal
}

// Config is what an Engine needs.
type Config struct {
	Strategy Strategy
	// Specs returns an instrument's terms in force at a time.
	Specs func(id instrument.ID, at time.Time) (instrument.Spec, error)
	// Rounding is each venue's ledger precision per asset.
	Rounding portfolio.LedgerRounding
	Gate     risk.Gate
	// Switch is the kill switch; nil keeps the desk armed, for replays that
	// study a strategy without the desk's automatic triggers.
	Switch *risk.Switch
	// StopOnDrawdown, for replays without a Switch, models what an operator
	// does after the strategy's drawdown halt: at the first breach of
	// strategy.max_drawdown the runtime stops asking the strategy for
	// decisions, cancels what rests and closes every position with the kill
	// switch's Flatten plan, then stays flat for the rest of the run
	// (Engine.Stopped says when). Nothing changes until the breach, so a run
	// that never breaches is as it was. With a Switch it is ignored: the
	// switch halts the strategy as it does live. The live engine leaves it
	// unset.
	StopOnDrawdown bool
	Reporting      money.Asset
	// Prices converts every non-reporting asset the book can hold.
	Prices map[money.Asset]PriceSource
	// Allocation is the capital the strategy may risk, in the reporting
	// asset.
	Allocation decimal.Decimal
	// MarginRates is the initial margin fraction per instrument for the
	// risk gate's margin and venue-capital checks. Instruments without an
	// entry use DefaultMarginRate unless they are spot.
	MarginRates       map[instrument.ID]decimal.Decimal
	DefaultMarginRate decimal.Decimal
	Health            HealthSource

	// The fields below feed the gate's upgrade controls (ADR 0019). Each is
	// optional: left unset, the State carries nothing for the control, which
	// is off unless its limit is set, and a replay decides as it always did.

	// OtherEquity is the fund's equity held outside this account (other
	// venues, cold storage), in the reporting asset. The venue-capital check
	// measures the account's equity against it plus the account's own.
	OtherEquity decimal.Decimal
	// IndexOf names the venue index an instrument's mark is compared with;
	// an instrument without an entry uses its Underlying, if any.
	IndexOf map[instrument.ID]string
	// Reference is an independent price for an instrument, such as a
	// cross-venue median, with a name for messages, when the driver has a
	// fresh one. Backtests have none.
	Reference func(id instrument.ID) (price decimal.Decimal, name string, ok bool)
}

// Stop records a replay stopped by the drawdown limit (Config.StopOnDrawdown).
type Stop struct {
	// At is the market time of the breach.
	At time.Time `json:"at"`
	// Cause is "strategy_drawdown", the refusal code of the limit.
	Cause string `json:"cause"`
	// Equity and HighWaterMark are the strategy's at the breach, and Limit
	// is the fall from the high-water mark the limit allows.
	Equity        decimal.Decimal `json:"equity"`
	HighWaterMark decimal.Decimal `json:"high_water_mark"`
	Limit         decimal.Decimal `json:"limit"`
}

// ActionKind is what the driver must do.
type ActionKind string

// Action kinds.
const (
	// Submit sends Approved.Request() to the venue.
	Submit ActionKind = "submit"
	// Cancel cancels ClientID on Instrument.
	Cancel ActionKind = "cancel"
)

// Action is one instruction from the runtime to whoever drives it: the
// backtest loop or the live engine's order manager.
type Action struct {
	Kind       ActionKind
	Approved   risk.Approved
	Instrument instrument.ID
	ClientID   order.ClientID
}

// Decision records one decision: the targets, the orders it produced and
// the orders the risk gate refused. Every order joins to its decision.
type Decision struct {
	ID       string
	At       time.Time
	Targets  Targets
	Orders   []order.ClientID
	Refusals []Refused
}

// Refused is an order the gate refused.
type Refused struct {
	Instrument instrument.ID
	Code       risk.Code
	Message    string
}

// Engine runs one strategy. It is deterministic and single-threaded: the
// driver feeds it market events in marketdata.Compare order and the venue's
// execution events as they arrive, and executes the actions it returns.
type Engine struct {
	cfg Config
	// stop holds the replay drawdown stop (Config.StopOnDrawdown); stopped
	// is its record once tripped.
	stop    *risk.Switch
	stopped *Stop
	market  *Market
	book    *portfolio.Book
	orders  *orders
	seq     uint64
	targets map[instrument.ID]decimal.Decimal
	style   ExecutionStyle
	// replan lists instruments waiting for their open orders to finish
	// before orders toward the latest target can be sent, with the decision
	// that set the target; replanLeg keeps that decision's leg number for
	// the instrument, so the replan's order is a later attempt of the same
	// leg rather than a leg numbered by whatever else waits at the time.
	replan    map[instrument.ID]string
	replanLeg map[instrument.ID]int
	decisions []Decision

	equity, highWater, dayStartEquity decimal.Decimal
	equityOK                          bool
	day                               time.Time
	streak                            int
	lastLossAt                        time.Time
	// instrumentStreak counts consecutive losing closing trades per
	// instrument, for the instrument lock.
	instrumentStreak map[instrument.ID]int
	// live is set by the first OnMarket; WarmUp and RestoreBaselines are
	// refused after it.
	live bool
	// arrivals prices each order's implementation shortfall (shortfall.go).
	arrivals *arrivals
}

// ErrConfig is wrapped by configuration errors.
var ErrConfig = errors.New("runtime: invalid configuration")

// NewEngine builds an Engine with an empty book.
func NewEngine(cfg Config) (*Engine, error) {
	switch {
	case cfg.Strategy == nil, cfg.Specs == nil, cfg.Rounding == nil:
		return nil, fmt.Errorf("%w: a strategy, specs and rounding are required", ErrConfig)
	case cfg.Reporting == "":
		return nil, fmt.Errorf("%w: a reporting asset is required", ErrConfig)
	case !cfg.Allocation.IsPositive():
		return nil, fmt.Errorf("%w: the allocation must be positive", ErrConfig)
	case cfg.OtherEquity.IsNegative():
		return nil, fmt.Errorf("%w: the equity held elsewhere cannot be negative", ErrConfig)
	}
	if cfg.Health == nil {
		cfg.Health = HealthyBacktest
	}
	book, err := portfolio.NewBook(cfg.Rounding)
	if err != nil {
		return nil, err
	}
	var stop *risk.Switch
	if cfg.StopOnDrawdown && cfg.Switch == nil {
		stop = risk.NewSwitch()
	}
	return &Engine{cfg: cfg, stop: stop, market: NewMarket(), book: book, orders: newOrders(), targets: map[instrument.ID]decimal.Decimal{}, replan: map[instrument.ID]string{},
		replanLeg: map[instrument.ID]int{}, instrumentStreak: map[instrument.ID]int{}}, nil
}

// Stopped returns the record of the drawdown stop, nil while the strategy
// runs (and always without Config.StopOnDrawdown).
func (e *Engine) Stopped() *Stop { return e.stopped }

// sw is the switch the engine obeys: the configured kill switch, or in a
// replay with StopOnDrawdown the one that holds only the drawdown stop; nil
// when neither is set.
func (e *Engine) sw() *risk.Switch {
	if e.cfg.Switch != nil {
		return e.cfg.Switch
	}
	return e.stop
}

// Book is the engine's book, for reconciliation and reporting.
func (e *Engine) Book() *portfolio.Book { return e.book }

// Market is the engine's market view.
func (e *Engine) Market() *Market { return e.market }

// Decisions returns every decision so far.
func (e *Engine) Decisions() []Decision { return e.decisions }

// Equity returns the latest equity in the reporting asset and whether it
// could be computed.
func (e *Engine) Equity() (decimal.Decimal, bool) { return e.equity, e.equityOK }

// OnMarket processes one market event and returns the actions it requires.
func (e *Engine) OnMarket(ev marketdata.Event) ([]Action, error) {
	e.live = true
	e.market.Update(ev)
	if err := e.cfg.Strategy.OnMarket(ev); err != nil {
		return nil, fmt.Errorf("runtime: strategy %s: %w", e.cfg.Strategy.Name(), err)
	}
	now := e.market.Now()
	e.revalue(now)
	var actions []Action
	actions = append(actions, e.kill(now, now)...)
	actions = append(actions, e.expirePassive(now, ev.Instrument())...)
	actions = append(actions, e.crossEnded(now, ev.Instrument())...)
	if e.stopped == nil && e.cfg.Strategy.Due(now) {
		more, err := e.decide(now)
		if err != nil {
			return actions, err
		}
		actions = append(actions, more...)
	}
	return actions, nil
}

// OnAck records the venue's answer to a placement or cancel.
func (e *Engine) OnAck(a order.Ack) []Action {
	e.orders.ack(a)
	return e.followUps(e.market.Now())
}

// OnExecution applies one execution event from a venue to the book and the
// order state. The venue is explicit because account-level cash flows, such
// as transfers, name no instrument.
func (e *Engine) OnExecution(venue string, ev order.Event) ([]Action, error) {
	now := e.market.Now()
	switch {
	case ev.Update != nil:
		e.orders.update(*ev.Update)
	case ev.Fill != nil:
		f := *ev.Fill
		spec, err := e.cfg.Specs(f.Instrument, f.Exchange)
		if err != nil {
			return nil, fmt.Errorf("runtime: fill on %s: %w", f.Instrument, err)
		}
		decision := e.orders.fill(f)
		before, _ := e.book.Realized(f.Instrument)
		if _, err := e.book.Apply(ev, portfolio.Context{Spec: spec, DecisionID: decision, Arrival: e.arrivalOf(f.ClientID)}); err != nil {
			return nil, fmt.Errorf("runtime: book: %w", err)
		}
		after, _ := e.book.Realized(f.Instrument)
		e.noteClosedTrade(spec, before, after, f.Exchange)
	case ev.CashFlow != nil:
		if _, err := e.book.Apply(ev, portfolio.Context{Venue: venue}); err != nil {
			return nil, fmt.Errorf("runtime: book: %w", err)
		}
	}
	e.revalue(now)
	return e.followUps(now), nil
}

// noteClosedTrade updates the losing streaks, the strategy's and the
// instrument's, from the realised P&L a fill produced. A loss that brings
// the instrument's streak to the lock's count locks the instrument
// (risk.Switch.EvaluateInstrument); the switch is asked only then, so a
// human's re-arm holds until the next losing exit.
func (e *Engine) noteClosedTrade(spec instrument.Spec, before, after portfolio.Realized, at time.Time) {
	delta := after.Total().Value.Sub(before.Total().Value)
	switch delta.Sign() {
	case -1:
		e.streak++
		e.lastLossAt = at
		e.instrumentStreak[spec.ID]++
		if e.cfg.Switch != nil {
			e.cfg.Switch.EvaluateInstrument(e.cfg.Gate.Limits(), risk.State{
				Now: at, Spec: spec,
				Strategy: risk.StrategyState{Name: e.cfg.Strategy.Name(), InstrumentLosses: e.instrumentStreak[spec.ID]},
			})
		}
	case 1:
		e.streak = 0
		delete(e.instrumentStreak, spec.ID)
	}
}

// revalue recomputes equity, the high-water mark and the day's start.
func (e *Engine) revalue(now time.Time) {
	equity, err := e.book.Equity(e.cfg.Reporting, e.price, e.market.Mark)
	if err != nil {
		e.equityOK = false
		return
	}
	// The book holds the account's whole capital (the driver applies the
	// venue's opening balances), so its equity is the account's.
	value := equity.Value
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if e.day.IsZero() || day.After(e.day) {
		e.day, e.dayStartEquity = day, value
	}
	if value.GreaterThan(e.highWater) {
		e.highWater = value
	}
	e.equity, e.equityOK = value, true
}

// price converts an asset into the reporting asset.
func (e *Engine) price(asset money.Asset) (decimal.Decimal, bool) {
	if asset == e.cfg.Reporting {
		return decimal.FromInt(1), true
	}
	src, ok := e.cfg.Prices[asset]
	if !ok {
		return decimal.Zero, false
	}
	if src.Fixed.IsPositive() {
		return src.Fixed, true
	}
	mark, ok := e.market.Mark(src.Instrument)
	if !ok {
		return decimal.Zero, false
	}
	if src.Invert {
		inv, err := decimal.FromInt(1).Quo(mark, 18, decimal.ToNearestEven)
		return inv, err == nil
	}
	return mark, true
}

// decide asks the strategy for targets and plans orders toward them.
func (e *Engine) decide(now time.Time) ([]Action, error) {
	targets, err := e.cfg.Strategy.Decide(view{e: e, now: now})
	if err != nil {
		return nil, fmt.Errorf("runtime: strategy %s decide: %w", e.cfg.Strategy.Name(), err)
	}
	e.seq++
	id := decisionID(e.cfg.Strategy.Name(), now, e.seq)
	e.decisions = append(e.decisions, Decision{ID: id, At: now, Targets: targets})
	e.style = targets.Execution
	ids := make([]instrument.ID, 0, len(targets.Positions))
	scale := e.sizeScale()
	for instrumentID, qty := range targets.Positions {
		// The drawdown tiers shrink what is traded toward, not what the
		// strategy decided (see sizeScale).
		e.targets[instrumentID] = qty.Mul(scale)
		ids = append(ids, instrumentID)
		e.orders.intent(now)
	}
	slices.Sort(ids)
	var actions []Action
	for leg, instrumentID := range ids {
		actions = append(actions, e.planInstrument(now, id, leg, instrumentID)...)
	}
	return e.atomic(id, ids, actions), nil
}

// atomic withdraws every placement of a decision that adds exposure on any
// leg when the gate refused one of its legs, so a multi-leg trade such as a
// hedged pair never opens with a leg missing. A decision that only reduces
// exposure keeps the placements that passed: getting flatter on one leg is
// better than staying exposed on both.
func (e *Engine) atomic(decision string, ids []instrument.ID, actions []Action) []Action {
	d := &e.decisions[len(e.decisions)-1]
	if d.ID != decision || len(d.Refusals) == 0 || len(ids) < 2 {
		return actions
	}
	increasing := false
	for _, id := range ids {
		if e.targets[id].Abs().GreaterThan(e.book.Position(id).Abs()) {
			increasing = true
		}
	}
	if !increasing {
		return actions
	}
	var kept []Action
	for _, a := range actions {
		if a.Kind == Submit {
			e.orders.withdraw(a.ClientID)
			continue
		}
		kept = append(kept, a)
	}
	d.Orders = nil
	d.Refusals = append(d.Refusals, Refused{Code: "decision_withdrawn", Message: "a leg was refused, so no leg of this exposure-adding decision was sent"})
	return kept
}

// planInstrument moves one instrument toward its target. Open orders on
// it are cancelled first; the new order waits until they are done, so the
// position can never overshoot. A Flatten plan's own orders are not
// cancelled: they finish by themselves, and the replan waits for them.
func (e *Engine) planInstrument(now time.Time, decision string, leg int, id instrument.ID) []Action {
	if open := e.orders.open(id); len(open) > 0 {
		var actions []Action
		for _, w := range open {
			if !w.cancelSent && !w.flattening {
				if r := e.cfg.Gate.CheckCancel(now, e.orders.cancels); r != nil {
					// The order stays; the next decision or follow-up asks
					// again, and nothing new is sent on the instrument
					// meanwhile.
					e.refuse(decision, id, r.Code, r.Message)
					break
				}
				w.cancelSent = true
				e.orders.cancelled(now)
				actions = append(actions, Action{Kind: Cancel, Instrument: id, ClientID: w.request.ClientID})
			}
		}
		e.replan[id], e.replanLeg[id] = decision, leg
		return actions
	}
	delete(e.replan, id)
	delete(e.replanLeg, id)
	target, ok := e.targets[id]
	if !ok {
		return nil
	}
	delta := target.Sub(e.book.Position(id))
	if delta.IsZero() {
		return nil
	}
	return e.send(now, decision, leg, 0, id, delta, e.style)
}

// send builds, risk-checks and returns one order for a signed quantity.
func (e *Engine) send(now time.Time, decision string, leg, attempt int, id instrument.ID, delta decimal.Decimal, style ExecutionStyle) []Action {
	spec, err := e.cfg.Specs(id, now)
	if err != nil {
		e.refuse(decision, id, "", err.Error())
		return nil
	}
	size, err := delta.Abs().RoundToStep(spec.QuantityStep, decimal.ToZero)
	if err != nil || size.LessThan(spec.MinQuantity) {
		return nil // dust: nothing the venue would accept
	}
	position := e.book.Position(id)
	attempt = e.orders.freshAttempt(decision, leg, attempt)
	req := order.Request{ClientID: clientID(decision, leg, attempt), Instrument: id, Side: order.Buy, Size: size}
	if delta.IsNegative() {
		req.Side = order.Sell
	}
	if spec.Kind != instrument.Spot && !position.IsZero() && position.Sign() != delta.Sign() && size.LessThanOrEqual(position.Abs()) {
		req.ReduceOnly = true
	}
	var deadline time.Time
	switch style.Kind {
	case PassiveFirst:
		price, ok := e.passivePrice(spec, req.Side)
		if !ok {
			req.Type = order.Market
			break
		}
		req.Type, req.TimeInForce, req.PostOnly, req.Price = order.Limit, order.GoodTillCancel, true, price
		deadline = now.Add(style.MaxWait)
	default:
		req.Type = order.Market
	}
	if !req.ReduceOnly && e.belowMinimumNotional(spec, req) {
		return nil // dust: below the venue's minimum order value
	}
	state := e.riskState(now, spec)
	if spec.Kind == instrument.Option {
		if structure, others, ok := e.optionStructure(spec); ok {
			state.Structure, state.Strategy.OptionMaxLoss = structure, others
		}
	}
	approved, refusal := e.cfg.Gate.Check(req, state)
	if refusal != nil {
		e.refuse(decision, id, refusal.Code, refusal.Message)
		return nil
	}
	e.orders.add(approved, decision, leg, attempt, now, deadline)
	e.noteArrival(decision, id, req.ClientID)
	last := &e.decisions[len(e.decisions)-1]
	if last.ID == decision {
		last.Orders = append(last.Orders, req.ClientID)
	}
	return []Action{{Kind: Submit, Approved: approved, Instrument: id, ClientID: req.ClientID}}
}

func (e *Engine) refuse(decision string, id instrument.ID, code risk.Code, message string) {
	for i := len(e.decisions) - 1; i >= 0; i-- {
		if e.decisions[i].ID == decision {
			e.decisions[i].Refusals = append(e.decisions[i].Refusals, Refused{Instrument: id, Code: code, Message: message})
			return
		}
	}
}

// passivePrice is the touch on the order's own side, or the mark rounded
// away from crossing when no quote is known.
func (e *Engine) passivePrice(spec instrument.Spec, side order.Side) (decimal.Decimal, bool) {
	bid, ask := e.market.Touch(spec.ID)
	if side == order.Buy && bid.IsPositive() {
		return bid, true
	}
	if side == order.Sell && ask.IsPositive() {
		return ask, true
	}
	mark, ok := e.market.Mark(spec.ID)
	if !ok {
		return decimal.Zero, false
	}
	mode := decimal.ToNegativeInf
	if side == order.Sell {
		mode = decimal.ToPositiveInf
	}
	price, err := spec.PriceTicks.Round(mark, mode)
	return price, err == nil && price.IsPositive()
}

// expirePassive cancels passive orders on an instrument that are past their
// deadline; their remainder crosses once the cancel is confirmed. It runs on
// the instrument's own events, so the cross is priced on data from the
// current instant rather than on another instrument's earlier event.
func (e *Engine) expirePassive(now time.Time, id instrument.ID) []Action {
	if id == "" {
		return nil
	}
	var actions []Action
	for _, w := range e.orders.open(id) {
		if !w.deadline.IsZero() && !now.Before(w.deadline) && !w.cancelSent {
			if e.cfg.Gate.CheckCancel(now, e.orders.cancels) != nil {
				break // asked again on the instrument's next event
			}
			w.cancelSent = true
			e.orders.markCross(w)
			e.orders.cancelled(now)
			actions = append(actions, Action{Kind: Cancel, Instrument: w.request.Instrument, ClientID: w.request.ClientID})
		}
	}
	return actions
}

// followUps sends what waited on finished orders: aggressive remainders of
// passive orders that reached their deadline (the venue has confirmed their
// cancel), and replans toward the latest targets.
func (e *Engine) followUps(now time.Time) []Action {
	var actions []Action
	crossing := make([]*working, 0)
	for _, w := range e.orders.crossing {
		if w.status.Terminal() && w.crossAfterCancel {
			crossing = append(crossing, w)
		}
	}
	slices.SortFunc(crossing, func(a, b *working) int {
		switch {
		case a.request.ClientID < b.request.ClientID:
			return -1
		case a.request.ClientID > b.request.ClientID:
			return 1
		}
		return 0
	})
	for _, w := range crossing {
		w.crossAfterCancel = false
		delete(e.orders.crossing, w.request.ClientID)
		actions = append(actions, e.cross(now, w)...)
	}
	ids := make([]instrument.ID, 0, len(e.replan))
	for id := range e.replan {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if len(e.orders.open(id)) == 0 {
			actions = append(actions, e.planInstrument(now, e.replan[id], e.replanLeg[id], id)...)
		}
	}
	return actions
}

// crossEnded sends the aggressive remainders of post-only orders on an
// instrument that the venue ended itself (see working.endedByVenue). It runs
// on the instrument's own market events, like expirePassive, so the order is
// judged on data from the current instant.
func (e *Engine) crossEnded(now time.Time, id instrument.ID) []Action {
	if id == "" || len(e.orders.awaitingCross) == 0 {
		return nil
	}
	var ended []*working
	for clientID, w := range e.orders.awaitingCross {
		if w.request.Instrument == id {
			ended = append(ended, w)
			delete(e.orders.awaitingCross, clientID)
		}
	}
	slices.SortFunc(ended, func(a, b *working) int {
		switch {
		case a.request.ClientID < b.request.ClientID:
			return -1
		case a.request.ClientID > b.request.ClientID:
			return 1
		}
		return 0
	})
	var actions []Action
	for _, w := range ended {
		w.crossOnMarket = false
		actions = append(actions, e.cross(now, w)...)
	}
	return actions
}

// cross sends the unfilled remainder of a finished order as an aggressive
// order, the next attempt of the same decision and leg, through the gate.
// Nothing is sent while another order works on the instrument or a replan
// waits to be sent: the replan moves toward the targets from the position
// the book holds, which the remainder is part of.
func (e *Engine) cross(now time.Time, w *working) []Action {
	id := w.request.Instrument
	if len(e.orders.open(id)) != 0 || e.replan[id] != "" {
		return nil
	}
	remaining := w.signedRemaining()
	if remaining.IsZero() {
		return nil
	}
	w.crossed = true
	return e.send(now, w.decisionID, w.leg, w.attempt+1, id, remaining, ExecutionStyle{Kind: Aggressive})
}

// kill evaluates the kill switch at the market's time now and returns the
// actions its modes require. The orders a Flatten plan places are approved
// at at, which is now except when a driver evaluates at a later clock (see
// EvaluateAt); then an order is kept only if the gate judged it as only
// reducing and it is flagged reduce-only, so nothing approved ahead of the
// market can add or flip exposure. The plan's seed uses at as well, so a
// later evaluation plans new client IDs even while market time stands
// still: a flattening order that expired or was refused can be replaced.
func (e *Engine) kill(now, at time.Time) []Action {
	s := e.sw()
	if s == nil {
		return nil
	}
	if s == e.stop && e.stopped == nil && !e.stopOnDrawdown(now) {
		return nil
	}
	universe := e.cfg.Strategy.Universe().Instruments
	if len(universe) == 0 {
		return nil
	}
	spec, err := e.cfg.Specs(universe[0], now)
	if err != nil {
		return nil
	}
	if s != e.stop {
		s.Evaluate(e.cfg.Gate.Limits(), e.riskState(now, spec))
	}
	var holdings []risk.Holding
	for _, h := range e.book.Holdings() {
		if h.Flat() {
			continue
		}
		mark, _ := e.market.Mark(h.Spec.ID)
		bid, ask := e.market.Touch(h.Spec.ID)
		rate, _ := e.price(h.Spec.Quote)
		holdings = append(holdings, risk.Holding{Strategy: e.cfg.Strategy.Name(), Spec: h.Spec, Size: h.Size, Mark: mark, Bid: bid, Ask: ask, QuoteRate: rate})
	}
	// Protective orders (protect.go) are not listed: no mode takes them back,
	// since they only reduce and are the position's protection when nothing
	// else acts.
	var resting []risk.Resting
	for _, w := range e.orders.open("") {
		venue := w.request.Instrument.Venue()
		if w.flattening && s.Effective(venue, e.cfg.Strategy.Name()) != risk.Halted {
			// A flattening order is immediate-or-cancel: it never rests. The
			// venue fills or expires it at once, the simulator at its next
			// bar; cancelling it would undo the plan that sent it, and under
			// next-bar fills no Flatten could ever complete. While it is open
			// the gate counts it against the position (RestingReduceQty), so
			// no second flattening order can be approved beside it. Halted
			// still takes it back.
			continue
		}
		resting = append(resting, risk.Resting{ClientID: w.request.ClientID, Venue: venue, Strategy: e.cfg.Strategy.Name(), Instrument: w.request.Instrument, ReduceOnly: w.request.ReduceOnly})
	}
	plan := s.PlanAll(holdings, resting, e.cfg.Gate.PlanParams(decisionID("kill", at, e.seq)))
	var actions []Action
	for _, a := range plan {
		switch a.Kind {
		case risk.ActionCancel:
			// The switch's cancels never wait on the cancel rate: they only
			// ever take risk off. They count against it all the same.
			if w, ok := e.orders.byClient[a.ClientID]; ok && !w.cancelSent {
				w.cancelSent = true
				e.orders.cancelled(now)
				actions = append(actions, Action{Kind: Cancel, Instrument: a.Instrument, ClientID: a.ClientID})
			}
		case risk.ActionPlace:
			if a.Request == nil || e.orders.byClient[a.Request.ClientID] != nil {
				continue
			}
			spec, err := e.cfg.Specs(a.Instrument, now)
			if err != nil {
				continue
			}
			req, ok := spotFlatten(spec, *a.Request)
			if !ok {
				continue
			}
			e.orders.intent(at)
			// The emergency lane (risk.Gate.CheckEmergency): the exit is not
			// blocked by a collar around a mark the market has left, by the
			// strategy's spent rate budget, or by a missing mark or an
			// unpriced book, and it admits only an order that provably
			// shrinks the position on the venue that holds it.
			approved, refusal := e.cfg.Gate.CheckEmergency(req, e.riskState(at, spec))
			if refusal != nil {
				continue
			}
			if at.After(now) && !(approved.Reducing() && venueReduces(spec, approved.Request())) {
				// Only an order that can only reduce may be approved ahead
				// of the market's time. Flatten plans nothing else, and the
				// gate refuses anything else under Flatten; this holds the
				// line should either change.
				continue
			}
			e.orders.add(approved, "kill-"+a.Reason, 0, 0, at, time.Time{})
			e.orders.byClient[a.Request.ClientID].flattening = true
			e.noteArrival("kill-"+string(a.Request.ClientID), a.Instrument, a.Request.ClientID)
			actions = append(actions, Action{Kind: Submit, Approved: approved, Instrument: a.Instrument, ClientID: a.Request.ClientID})
		}
	}
	return actions
}

// stopOnDrawdown trips the replay stop when the strategy's drawdown breaches
// its limit, on the numbers the gate judges (riskState), and reports whether
// it did. The strategy's targets and pending replans are dropped: nothing is
// asked of the strategy again, and the Flatten plan that follows (kill)
// closes what is held.
func (e *Engine) stopOnDrawdown(now time.Time) bool {
	if !e.equityOK {
		return false
	}
	st := risk.StrategyState{Name: e.cfg.Strategy.Name(), Allocation: e.cfg.Allocation, Equity: e.equity, HighWater: decimal.Max(e.highWater, e.equity)}
	breach, ok := e.stop.TripDrawdown(e.cfg.Gate.Limits(), st, now)
	if !ok {
		return false
	}
	e.stopped = &Stop{At: now, Cause: string(breach.Code), Equity: st.Equity, HighWaterMark: st.HighWater, Limit: breach.Threshold}
	clear(e.targets)
	clear(e.replan)
	clear(e.replanLeg)
	return true
}

// spotFlatten adapts a flattening request to a spot instrument, and passes
// any other through. The kill planner flags every flattening order
// reduce-only, which spot venues (and the simulator) refuse: spot has no
// position to reduce, only a wallet balance. A spot holding can also be off
// the lot step, since a fee charged in the base asset comes out of what a
// buy delivers. So a spot request is sent without the flag and rounded down
// to the lot step; what is left below a step, or a request below the
// minimum quantity, is dust no venue would take, and is dropped (ok false).
func spotFlatten(spec instrument.Spec, req order.Request) (order.Request, bool) {
	if spec.Kind != instrument.Spot {
		return req, true
	}
	size, err := req.Size.RoundToStep(spec.QuantityStep, decimal.ToZero)
	if err != nil || !size.IsPositive() || size.LessThan(spec.MinQuantity) {
		return req, false
	}
	req.ReduceOnly, req.Size = false, size
	return req, true
}

// venueReduces reports whether the venue itself stops an order from adding
// to or flipping the position, the last line under an order approved ahead
// of the market's time: the reduce-only flag on a derivative, and on spot,
// which cannot be short, a sell, which the venue refuses past the free
// balance of the base asset. The gate's own reducing judgement comes first;
// this is what holds should it be wrong.
func venueReduces(spec instrument.Spec, req order.Request) bool {
	if spec.Kind == instrument.Spot {
		return req.Side == order.Sell
	}
	return req.ReduceOnly
}

// view is the read-only View a strategy decides on.
type view struct {
	e   *Engine
	now time.Time
}

func (v view) Now() time.Time { return v.now }

func (v view) Spec(id instrument.ID) (instrument.Spec, bool) {
	spec, err := v.e.cfg.Specs(id, v.now)
	return spec, err == nil
}

func (v view) Position(id instrument.ID) decimal.Decimal { return v.e.book.Position(id) }

func (v view) Mark(id instrument.ID) (decimal.Decimal, bool) { return v.e.market.Mark(id) }

func (v view) Equity() money.Amount { return money.New(v.e.cfg.Reporting, v.e.equity) }

func (v view) Allocation() money.Amount { return money.New(v.e.cfg.Reporting, v.e.cfg.Allocation) }

// belowMinimumNotional reports whether an opening order is worth less than
// the venue's minimum order value, valued at its limit price or, for a
// market order, at the mark. Such increments are skipped as dust rather
// than sent to be refused.
func (e *Engine) belowMinimumNotional(spec instrument.Spec, req order.Request) bool {
	if spec.MinNotional == nil {
		return false
	}
	price := req.Price
	if price.IsZero() {
		mark, ok := e.market.Mark(spec.ID)
		if !ok {
			return false
		}
		price = mark
	}
	multiplier, _ := spec.Multiplier()
	value := req.Size.Mul(multiplier)
	if spec.ContractType == instrument.Linear || spec.Kind == instrument.Option {
		value = value.Mul(price)
	}
	return value.LessThan(*spec.MinNotional)
}
