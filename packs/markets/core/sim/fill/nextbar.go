// From dedun/core/sim/fill/nextbar.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// NextBar matches orders against trade bars, the model for backtests that
// only have OHLCV data.
//
// Matching rule: an order arriving at time a is matched against the first
// trade bar that opens at or after a (Bar.Start >= a). An order sent at the
// close of bar k with no latency arrives exactly when bar k+1 opens and is
// matched against bar k+1; an order that arrives strictly inside a bar can
// not know that bar's open, high or low, so it waits for the following bar.
// Positive latency therefore costs one extra bar: run bar backtests with
// zero latency, or accept that delay.
//
// Prices, for a bar with open O, low L and high H:
//   - Market order: O moved against the order by the slippage model, rounded
//     to the tick away from the order and clamped into [L, H], taker.
//   - Limit order marketable at the open (buy limit above O, sell limit
//     below O): same price as a market order but never worse than the limit,
//     taker. A post-only order that would be marketable is rejected.
//   - Limit order resting (buy limit at or below O, sell limit at or above
//     O): fills in full at the limit price, maker, only if the bar trades
//     strictly through the limit (buy: L below the limit; sell: H above it).
//     A bar that merely touches the limit does not fill the order. The order
//     keeps resting over later bars unless it is immediate-or-cancel or
//     fill-or-kill, which are cancelled after the first bar.
//
// Known biases:
//   - Optimistic on size: an order fills in full whenever its price
//     condition holds, however large it is against the bar's volume. Partial
//     fills are not modelled; use slippage impact to charge for size.
//   - Pessimistic on touches: a limit sitting exactly at a bar's extreme
//     does not fill, standing in for the queue ahead of the order.
//   - Optimistic once through: an order that the bar traded through is
//     assumed to have been filled at its limit even if the move through was
//     one tick.
//   - Fills are reported when the bar closes, because that is when the bar is
//     known, even though a market order trades at the bar's open. Funding
//     paid inside the bar is not charged on the new position.
//   - A request that reaches the engine inside a bar, a cancel for example,
//     takes effect before that bar's fills are reported, so a resting order
//     cancelled mid-bar cannot fill in that bar. The error is at most the
//     latency over the bar's length, and favours the canceller.
//   - Only trade bars (Source empty) are matched; mark, index and premium
//     bars never fill orders. Feed one bar interval per instrument.
type NextBar struct {
	slippage Slippage
}

// NextBarConfig configures a NextBar model.
type NextBarConfig struct {
	// Slippage prices market and marketable orders against the bar's open,
	// with the bar's volume as the reference volume.
	Slippage Slippage
}

// NewNextBar returns a NextBar model.
func NewNextBar(cfg NextBarConfig) (*NextBar, error) {
	if err := cfg.Slippage.Validate(); err != nil {
		return nil, err
	}
	return &NextBar{slippage: cfg.Slippage}, nil
}

// Name implements Model.
func (m *NextBar) Name() string { return "next_bar" }

// Observe implements Model. NextBar needs no market view beyond the bar it
// matches against.
func (m *NextBar) Observe(marketdata.Event) {}

// Arrive implements Model. Every order waits for its bar.
func (m *NextBar) Arrive(Order) (Result, error) { return Result{After: Rest}, nil }

// Forget implements Model.
func (m *NextBar) Forget(string) {}

// Match implements Model.
func (m *NextBar) Match(e marketdata.Event, working []Order) ([]Result, error) {
	bar := e.Bar
	if bar == nil || bar.Source != marketdata.BarOfTrades {
		return nil, nil
	}
	var results []Result
	for _, o := range working {
		if o.Spec.ID != bar.Instrument || o.Arrival.After(bar.Start) {
			continue
		}
		r, ok, err := m.evaluate(o, bar)
		if err != nil {
			return nil, err
		}
		if ok {
			results = append(results, r)
		}
	}
	return results, nil
}

// evaluate matches one order against its bar, reporting whether anything
// happened to it.
func (m *NextBar) evaluate(o Order, bar *marketdata.Bar) (Result, bool, error) {
	buy := o.isBuy()
	// crossing: the order is marketable against the bar's open.
	crossing := o.Type == order.Market ||
		(buy && o.Limit.GreaterThan(bar.Open)) || (!buy && o.Limit.LessThan(bar.Open))
	if crossing {
		if o.PostOnly {
			return Result{OrderID: o.ID, After: Reject, Reason: ReasonPostOnlyWouldCross}, true, nil
		}
		price, err := m.slippage.Price(o.Spec, o.Side, bar.Open, o.Remaining, bar.Volume)
		if err != nil {
			return Result{}, false, err
		}
		price = clamp(price, bar.Low, bar.High)
		if o.Type == order.Limit {
			if buy {
				price = decimal.Min(price, o.Limit)
			} else {
				price = decimal.Max(price, o.Limit)
			}
		}
		return Result{OrderID: o.ID, Executions: []Execution{taker(o, price, o.Remaining)}}, true, nil
	}
	through := (buy && bar.Low.LessThan(o.Limit)) || (!buy && bar.High.GreaterThan(o.Limit))
	switch {
	case through:
		return Result{OrderID: o.ID, Executions: []Execution{maker(o, o.Limit, o.Remaining)}}, true, nil
	case o.TimeInForce == order.FillOrKill:
		return Result{OrderID: o.ID, After: Expire, Reason: ReasonFillOrKillUnfilled}, true, nil
	case o.TimeInForce == order.ImmediateOrCancel:
		return Result{OrderID: o.ID, After: Expire, Reason: ReasonImmediateUnfilled}, true, nil
	}
	return Result{}, false, nil
}

func clamp(v, low, high decimal.Decimal) decimal.Decimal {
	return decimal.Max(low, decimal.Min(v, high))
}
