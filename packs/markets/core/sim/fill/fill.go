// From dedun/core/sim/fill/fill.go, 5 Dec 2026; changes: module path renamed.

// Package fill holds the pluggable fill models of the simulated exchange: the
// rules that decide when and at what price a working order executes against
// replayed or live market events.
//
// A Model only decides executions. The exchange owns orders, balances, fees
// and margin; it hands each model the orders that are working and applies
// the Executions the model returns. This keeps every model small and lets
// backtests swap the fidelity of matching without touching accounting.
//
// Invariants:
//   - A model sees market events in the exchange's processing order and
//     never looks ahead: an execution can only use data the exchange has
//     already observed (NextBar being the one model that waits for a bar to
//     close, which is when the bar becomes known).
//   - Maker or taker is decided by how an execution happened: crossing the
//     market when the order arrives is taker; filling while resting is
//     maker.
//   - Models are deterministic. They hold no randomness and no clock, and
//     return results in a fixed order (the order of the working list they
//     are given, which the exchange sorts by arrival time then client ID).
//   - A model instance carries per-exchange state (market view, queue
//     positions). Never share one between exchanges.
//
// Every model documents its assumptions and biases on its constructor; the
// summary is: NextBar is conservative on touches and optimistic on size,
// AtTouch is conservative on size and indifferent to queue position, and
// BookWalk is the only model that prices depth and queue position, at the
// cost of needing book and trade data. BookWalk's cancel-ahead assumption is
// a QueueModel (pessimistic by default), which CalibrateQueue fits to passive
// fills seen in paper or live trading. OptionSpread wraps any model so that
// option takers pay the observed half-spread times a stress factor.
package fill

import (
	"errors"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// ErrInvalidModel is wrapped by every model or slippage configuration
// failure.
var ErrInvalidModel = errors.New("fill: invalid model")

// Order is a working order as a model sees it.
type Order struct {
	// ID is the exchange's order ID, unique per exchange.
	ID     string
	Client order.ClientID
	Spec   instrument.Spec
	Side   order.Side
	Type   order.Type
	// Limit is the limit price; zero for market orders.
	Limit decimal.Decimal
	// TimeInForce is the order's effective time in force; market orders
	// are immediate-or-cancel.
	TimeInForce order.TimeInForce
	PostOnly    bool
	// Remaining is the unfilled size, in the instrument's quantity unit.
	Remaining decimal.Decimal
	// Arrival is when the order reached the matching engine.
	Arrival time.Time
}

// Execution is one trade of a working order.
type Execution struct {
	OrderID   string
	Price     decimal.Decimal
	Size      decimal.Decimal
	Liquidity order.Liquidity
}

// Outcome says what happens to an order's remaining size after a model has
// run.
type Outcome int

// Outcomes.
const (
	// Rest keeps the order working: it rests in the book, or waits for the
	// next bar.
	Rest Outcome = iota
	// Expire cancels the remainder of an immediate-or-cancel order, or the
	// whole of a fill-or-kill order that could not be filled in full.
	Expire
	// Reject refuses the order before it trades, such as a post-only order
	// that would have taken liquidity.
	Reject
)

// Reason strings a model attaches to Expire and Reject outcomes.
const (
	ReasonPostOnlyWouldCross = "post_only_would_cross"
	ReasonNoMarketData       = "no_market_data"
	ReasonNoLiquidity        = "no_liquidity"
	ReasonImmediateUnfilled  = "ioc_unfilled"
	ReasonFillOrKillUnfilled = "fok_unfillable"
)

// Result is a model's decision for one order.
type Result struct {
	OrderID    string
	Executions []Execution
	// After is what happens to whatever size remains once Executions are
	// applied. When nothing remains the exchange marks the order filled and
	// ignores After.
	After  Outcome
	Reason string
}

// Model decides when and where working orders execute.
type Model interface {
	// Name identifies the model in reports.
	Name() string
	// Observe feeds the model a market event. The exchange calls it for
	// every event, before Match.
	Observe(e marketdata.Event)
	// Arrive handles an order reaching the matching engine, against the
	// market as observed so far. It returns the executions that happen on
	// arrival (taker) and what becomes of the rest.
	Arrive(o Order) (Result, error)
	// Match returns the executions the event just observed causes for the
	// working orders, which are sorted by arrival then client ID. It
	// returns results only for orders with executions or a changed outcome.
	Match(e marketdata.Event, working []Order) ([]Result, error)
	// Forget drops the model's state for an order that has left the book.
	Forget(orderID string)
}

// isBuy reports whether the order buys.
func (o Order) isBuy() bool { return o.Side == order.Buy }

// marketable reports whether a limit price crosses a touch price: a buy
// limit at or above the ask, a sell limit at or below the bid. Market orders
// are always marketable.
func (o Order) marketable(touch decimal.Decimal) bool {
	if o.Type == order.Market {
		return true
	}
	if o.isBuy() {
		return o.Limit.GreaterThanOrEqual(touch)
	}
	return o.Limit.LessThanOrEqual(touch)
}

// immediate reports whether the order never rests: market, IOC and FOK.
func (o Order) immediate() bool {
	return o.Type == order.Market || o.TimeInForce == order.ImmediateOrCancel || o.TimeInForce == order.FillOrKill
}

// taker builds an execution that removes liquidity.
func taker(o Order, price, size decimal.Decimal) Execution {
	return Execution{OrderID: o.ID, Price: price, Size: size, Liquidity: order.Taker}
}

// maker builds an execution that fills a resting order.
func maker(o Order, price, size decimal.Decimal) Execution {
	return Execution{OrderID: o.ID, Price: price, Size: size, Liquidity: order.Maker}
}
