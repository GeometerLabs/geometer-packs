// From dedun/core/backtest/backtest.go, 5 Dec 2026; changes: module path renamed.

// Package backtest drives the shared strategy runtime against the
// simulated exchange over a stream of market events. It is the backtest
// mode of the one runtime: the same Engine that trades live, with replayed
// events and a simulated venue in place of a feed and an exchange.
//
// Invariants:
//   - Deterministic: the same events, configuration and strategy give the
//     same result, byte for byte (Result.Digest).
//   - The book is built only from the simulated venue's execution events,
//     exactly as live, and is reconciled against the venue's statements at
//     the end with zero tolerance. Any break is reported, never hidden.
//   - The driver honours the order manager's contract: it verifies each
//     approval just before sending and sends exactly the approved request.
package backtest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
	"github.com/GeometerLabs/markets/core/sim"
)

// Config wires one backtest.
type Config struct {
	Venue    string
	Exchange *sim.Exchange
	Engine   *runtime.Engine
	Gate     risk.Gate
	// EquityEvery samples equity at this period, aligned to UTC midnight.
	// Zero samples daily.
	EquityEvery time.Duration
}

// Point is one sample of equity.
type Point struct {
	At     time.Time       `json:"at"`
	Equity decimal.Decimal `json:"equity"`
}

// Result is what a backtest produced.
type Result struct {
	Events    int                `json:"events"`
	Decisions []runtime.Decision `json:"decisions"`
	Fills     []order.Fill       `json:"fills"`
	CashFlows []account.CashFlow `json:"cash_flows"`
	Equity    []Point            `json:"equity"`
	Rejected  []order.Ack        `json:"rejected,omitempty"`
	// Breaks are differences between the book and the venue's statements at
	// the end; empty when the book reconciles.
	Breaks []portfolio.Break `json:"breaks,omitempty"`
	// Stopped is set when the drawdown limit stopped the run (the engine's
	// StopOnDrawdown): the strategy was flattened then and traded no more.
	Stopped *runtime.Stop `json:"stopped,omitempty"`
	// Digest is the SHA-256 of everything above, so two runs can be compared
	// in one string.
	Digest string `json:"digest"`
}

// ErrDriver is wrapped by failures of the driving loop itself.
var ErrDriver = errors.New("backtest: driver")

// maxFollowUps bounds the chain of follow-up actions one event can cause.
const maxFollowUps = 64

// Run replays events through the venue and the runtime.
func Run(events iter.Seq2[marketdata.Event, error], cfg Config) (Result, error) {
	if cfg.Exchange == nil || cfg.Engine == nil || cfg.Venue == "" {
		return Result{}, fmt.Errorf("%w: a venue, exchange and engine are required", ErrDriver)
	}
	every := cfg.EquityEvery
	if every <= 0 {
		every = 24 * time.Hour
	}
	r := &runner{cfg: cfg, every: every}
	for e, err := range events {
		if err != nil {
			return Result{}, err
		}
		if err := r.step(e); err != nil {
			return Result{}, err
		}
	}
	return r.finish()
}

type runner struct {
	cfg        Config
	every      time.Duration
	started    bool
	nextSample time.Time
	result     Result
}

func (r *runner) step(e marketdata.Event) error {
	at := e.AvailableAt()
	if !r.started {
		r.started = true
		for _, ev := range r.cfg.Exchange.OpeningBalances(at) {
			if err := r.execution(ev); err != nil {
				return err
			}
		}
		r.nextSample = at.Truncate(r.every).Add(r.every)
	}
	r.sample(at)
	r.result.Events++
	venueEvents, err := r.cfg.Exchange.OnMarket(e)
	if err != nil {
		return fmt.Errorf("backtest: venue: %w", err)
	}
	for _, ev := range venueEvents {
		if err := r.execution(ev); err != nil {
			return err
		}
	}
	actions, err := r.cfg.Engine.OnMarket(e)
	if err != nil {
		return err
	}
	return r.act(at, actions, 0)
}

// sample records equity at every sampling instant up to at.
func (r *runner) sample(at time.Time) {
	for !r.nextSample.After(at) {
		if equity, ok := r.cfg.Engine.Equity(); ok {
			r.result.Equity = append(r.result.Equity, Point{At: r.nextSample, Equity: equity})
		}
		r.nextSample = r.nextSample.Add(r.every)
	}
}

// execution feeds one venue event to the runtime and runs its follow-ups.
func (r *runner) execution(ev order.Event) error {
	switch {
	case ev.Fill != nil:
		r.result.Fills = append(r.result.Fills, *ev.Fill)
	case ev.CashFlow != nil:
		r.result.CashFlows = append(r.result.CashFlows, *ev.CashFlow)
	}
	actions, err := r.cfg.Engine.OnExecution(r.cfg.Venue, ev)
	if err != nil {
		return err
	}
	return r.act(r.cfg.Exchange.Now(), actions, 0)
}

// act executes actions against the venue, feeding acknowledgements and
// execution events back to the runtime.
func (r *runner) act(at time.Time, actions []Action, depth int) error {
	if depth > maxFollowUps {
		return fmt.Errorf("%w: more than %d chained follow-ups at %s", ErrDriver, maxFollowUps, at)
	}
	for _, a := range actions {
		var ack order.Ack
		var events []order.Event
		var err error
		switch a.Kind {
		case runtime.Submit:
			req := a.Approved.Request()
			if err := r.cfg.Gate.Verify(a.Approved, req, at); err != nil {
				return fmt.Errorf("%w: approval for %s: %w", ErrDriver, req.ClientID, err)
			}
			ack, events, err = r.cfg.Exchange.Submit(at, req)
		case runtime.Cancel:
			ack, events, err = r.cfg.Exchange.Cancel(at, a.Instrument, a.ClientID)
		default:
			return fmt.Errorf("%w: unknown action %q", ErrDriver, a.Kind)
		}
		if err != nil {
			return fmt.Errorf("backtest: venue %s %s: %w", a.Kind, a.ClientID, err)
		}
		if ack.Status == order.Rejected {
			r.result.Rejected = append(r.result.Rejected, ack)
		}
		more := r.cfg.Engine.OnAck(ack)
		for _, ev := range events {
			switch {
			case ev.Fill != nil:
				r.result.Fills = append(r.result.Fills, *ev.Fill)
			case ev.CashFlow != nil:
				r.result.CashFlows = append(r.result.CashFlows, *ev.CashFlow)
			}
			follow, err := r.cfg.Engine.OnExecution(r.cfg.Venue, ev)
			if err != nil {
				return err
			}
			more = append(more, follow...)
		}
		if err := r.act(at, more, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// Action is the runtime's action type, named here for readability.
type Action = runtime.Action

func (r *runner) finish() (Result, error) {
	r.result.Decisions = r.cfg.Engine.Decisions()
	r.result.Stopped = r.cfg.Engine.Stopped()
	if r.started {
		balances, err := r.cfg.Exchange.Balances()
		if err != nil {
			return Result{}, err
		}
		positions, err := r.cfg.Exchange.Positions()
		if err != nil {
			return Result{}, err
		}
		r.result.Breaks = r.cfg.Engine.Book().Reconcile(r.cfg.Venue, balances, positions, nil)
	}
	r.result.Digest = ""
	data, err := json.Marshal(r.result)
	if err != nil {
		return Result{}, err
	}
	sum := sha256.Sum256(data)
	r.result.Digest = hex.EncodeToString(sum[:])
	return r.result, nil
}
