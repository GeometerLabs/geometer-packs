// From dedun/core/runtime/contract.go, 5 Dec 2026; changes: module path renamed; removed Scheduled execution kind and FundingWindow/schedule fields.

// Package runtime is the one strategy runtime that backtest, shadow, paper
// and live trading all share. Only the event source, the clock and the venue
// behind the execution port change between modes; the decision path never
// does.
//
// The decision path is: market events update the strategy and the book; when
// a strategy is due it turns a read-only View into Targets; the runtime plans
// orders that move the book toward the targets; the risk gate approves or
// refuses each one; approved orders go to the venue. Fills come back as
// execution events and update the book. With Config.Protection the runtime
// also keeps a reduce-only stop (and optionally a take-profit) resting at the
// venue for every perpetual and future position, through the same gate
// (protect.go), so a position stays protected while the engine is down.
//
// Invariants:
//   - The runtime is deterministic: given the same events in the same order
//     it makes the same decisions. Time comes only from the events, with one
//     exception that replays never use: a live driver may have the orders a
//     Flatten plan places approved at its own clock (Engine.EvaluateAt), so
//     the desk can flatten when market data has stopped.
//   - A strategy never sizes past the risk gate and never sees the venue.
//     Its only output is Targets.
//   - Targets are signed quantities in each instrument's quantity unit, so a
//     strategy cannot confuse contracts, coins and face value.
//   - A decision records the strategy's own targets. The risk tiers (the
//     drawdown scale and the account's drawdown cushion, ADR 0019) shrink
//     only what the orders work toward, so a warm-up decides exactly as the
//     journal says. The kill switch's orders go through the gate's emergency
//     lane (risk.Gate.CheckEmergency).
package runtime

import (
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
)

// Mode names how the runtime is connected to the world.
type Mode string

// Modes, in the order a strategy is promoted through them.
const (
	// Backtest replays recorded events against the simulated venue.
	Backtest Mode = "backtest"
	// Shadow uses the live feed and the simulated venue.
	Shadow Mode = "shadow"
	// Paper uses the live feed and a venue's testnet.
	Paper Mode = "paper"
	// Live uses the live feed and the venue.
	Live Mode = "live"
)

// Universe declares the market data a strategy needs.
type Universe struct {
	Instruments []instrument.ID
	Kinds       []marketdata.Kind
	// Indexes lists venue index names the strategy reads, such as "btc_usd".
	Indexes []string
	// Chains lists the option series the strategy reads whole, such as
	// "deribit:option:BTC-USD:BTC": every contract of the series that is
	// listed, which the strategy cannot name in advance. Its Kinds hold the
	// option tickers; the contracts it trades are named by its targets.
	Chains []instrument.ID
}

// View is the read-only state a strategy decides on. Implementations answer
// as of the event being processed, never later.
type View interface {
	// Now is the time of the event being processed.
	Now() time.Time
	// Spec returns the terms of an instrument in the universe as of Now.
	Spec(id instrument.ID) (instrument.Spec, bool)
	// Position returns the signed position in the instrument's quantity
	// unit, including fills not yet reflected in Targets.
	Position(id instrument.ID) decimal.Decimal
	// Mark returns the latest mark price for a derivative, or the latest
	// trade or mid price for spot.
	Mark(id instrument.ID) (decimal.Decimal, bool)
	// Equity returns the strategy's equity in its reporting asset, with
	// positions valued at marks.
	Equity() money.Amount
	// Allocation returns the capital the strategy is allowed to risk, in its
	// reporting asset.
	Allocation() money.Amount
}

// Strategy turns market events into target positions.
type Strategy interface {
	// Name identifies the strategy version, normally its spec version hash.
	Name() string
	// Universe declares the market data the strategy needs.
	Universe() Universe
	// OnMarket updates the strategy's internal state with one event, in
	// marketdata.Compare order. It must not look ahead and must not keep a
	// reference to the event beyond the call.
	OnMarket(e marketdata.Event) error
	// Due reports whether the strategy wants to decide at t, for example on
	// its rebalance schedule or because an exit condition fired.
	Due(t time.Time) bool
	// Decide returns the positions the strategy wants now.
	Decide(v View) (Targets, error)
}

// Targets are the positions a strategy wants. Instruments it leaves out are
// unchanged; a zero quantity closes the position.
type Targets struct {
	At        time.Time
	Positions map[instrument.ID]decimal.Decimal
	Execution ExecutionStyle
	// Reason is a short machine-readable note recorded with the decision,
	// such as "entry: fund_z 1.4 > 1.0".
	Reason string
}

// ExecutionKind is how orders toward a target are worked.
type ExecutionKind string

// Execution kinds.
const (
	// Aggressive crosses the spread immediately.
	Aggressive ExecutionKind = "aggressive"
	// PassiveFirst rests post-only orders at the touch and crosses only
	// after MaxWait.
	PassiveFirst ExecutionKind = "passive_first"
)

// ExecutionStyle says how to work the orders for a decision.
type ExecutionStyle struct {
	Kind    ExecutionKind `json:"kind"`
	MaxWait time.Duration `json:"max_wait,omitempty"`
}
