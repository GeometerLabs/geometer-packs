// From dedun/core/sim/fill/attouch.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"sort"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// AtTouch matches orders against best bid and offer quotes and public
// trades, the model for tick data without full depth.
//
// On arrival, against the latest quote:
//   - A market buy takes the displayed ask size at the ask; a market sell
//     takes the displayed bid size at the bid. Whatever remains is priced
//     by the slippage model from the touch, with the displayed size as the
//     reference volume, so a market order always fills in full.
//   - A marketable limit order (buy limit at or above the ask, sell limit at
//     or below the bid) takes up to the displayed size at the touch price,
//     never worse than its limit. The rest of a good-till-cancel order
//     rests at its limit; the rest of an immediate-or-cancel order is
//     cancelled; a fill-or-kill order that exceeds the displayed size is
//     cancelled unfilled.
//   - A post-only order that would be marketable is rejected. An order
//     arriving before any quote is rejected if it is a market order and
//     otherwise rests (good-till-cancel) or is cancelled.
//
// While resting, a limit order fills at its limit price, as maker, when:
//   - a quote shows the opposite side strictly through the limit (buy: ask
//     below the limit; sell: bid above it), for up to the displayed size on
//     that side; or
//   - a public trade prints strictly through the limit (buy: trade below the
//     limit; sell: trade above it), for up to the trade's size.
//
// Displayed size is shared among resting orders in price priority (better
// limit first, then arrival, then client ID), so one quote or trade never
// fills more than it shows.
//
// Known biases:
//   - Conservative on touches: a quote or trade at exactly the limit price
//     never fills a resting order, standing in for the queue ahead of it.
//   - Conservative on size, but optimistic about refills: fills are capped
//     by the displayed size, yet a feed that repeats the same displayed size
//     on consecutive quotes lets a resting order fill against it again.
//   - Indifferent to queue position beyond the strict-through rule, and to
//     aggressor side: a trade through the limit fills the order whichever
//     side the venue says initiated it.
//   - Slippage past the touch is a stylised cost, not observed depth.
type AtTouch struct {
	slippage Slippage
	quotes   map[instrument.ID]marketdata.Quote
}

// AtTouchConfig configures an AtTouch model.
type AtTouchConfig struct {
	// Slippage prices the part of a market order beyond the displayed size.
	Slippage Slippage
}

// NewAtTouch returns an AtTouch model.
func NewAtTouch(cfg AtTouchConfig) (*AtTouch, error) {
	if err := cfg.Slippage.Validate(); err != nil {
		return nil, err
	}
	return &AtTouch{slippage: cfg.Slippage, quotes: map[instrument.ID]marketdata.Quote{}}, nil
}

// Name implements Model.
func (m *AtTouch) Name() string { return "at_touch" }

// Forget implements Model.
func (m *AtTouch) Forget(string) {}

// Observe implements Model.
func (m *AtTouch) Observe(e marketdata.Event) {
	if e.Quote != nil {
		m.quotes[e.Quote.Instrument] = *e.Quote
	}
}

// touch returns the opposite side's price and displayed size for o.
func touch(o Order, q marketdata.Quote) (price, size decimal.Decimal) {
	if o.isBuy() {
		return q.Ask, q.AskSize
	}
	return q.Bid, q.BidSize
}

// Arrive implements Model.
func (m *AtTouch) Arrive(o Order) (Result, error) {
	q, ok := m.quotes[o.Spec.ID]
	if !ok {
		return noQuote(o), nil
	}
	price, size := touch(o, q)
	if !price.IsPositive() {
		// The opposite side is empty: nothing to take.
		if o.Type == order.Market {
			return Result{OrderID: o.ID, After: Reject, Reason: ReasonNoLiquidity}, nil
		}
		return restOrExpire(o), nil
	}
	if !o.marketable(price) {
		return restOrExpire(o), nil
	}
	if o.PostOnly {
		return Result{OrderID: o.ID, After: Reject, Reason: ReasonPostOnlyWouldCross}, nil
	}
	if o.TimeInForce == order.FillOrKill && o.Remaining.GreaterThan(size) {
		return Result{OrderID: o.ID, After: Expire, Reason: ReasonFillOrKillUnfilled}, nil
	}
	take := decimal.Min(o.Remaining, size)
	r := Result{OrderID: o.ID, After: Rest}
	if take.IsPositive() {
		r.Executions = append(r.Executions, taker(o, price, take))
	}
	rest := o.Remaining.Sub(take)
	switch {
	case !rest.IsPositive():
	case o.Type == order.Market:
		slipped, err := m.slippage.Price(o.Spec, o.Side, price, rest, size)
		if err != nil {
			return Result{}, err
		}
		r.Executions = append(r.Executions, taker(o, slipped, rest))
	case o.TimeInForce == order.ImmediateOrCancel:
		r.After, r.Reason = Expire, ReasonImmediateUnfilled
	}
	return r, nil
}

// noQuote decides an order that arrives before any quote.
func noQuote(o Order) Result {
	if o.Type == order.Market {
		return Result{OrderID: o.ID, After: Reject, Reason: ReasonNoMarketData}
	}
	return restOrExpire(o)
}

// restOrExpire rests a good-till-cancel limit order and cancels an
// immediate one that found nothing to trade against.
func restOrExpire(o Order) Result {
	switch o.TimeInForce {
	case order.FillOrKill:
		return Result{OrderID: o.ID, After: Expire, Reason: ReasonFillOrKillUnfilled}
	case order.ImmediateOrCancel:
		return Result{OrderID: o.ID, After: Expire, Reason: ReasonImmediateUnfilled}
	}
	return Result{OrderID: o.ID, After: Rest}
}

// Match implements Model.
func (m *AtTouch) Match(e marketdata.Event, working []Order) ([]Result, error) {
	var instr instrument.ID
	// through reports, for an order, whether the event is strictly through
	// its limit and how much it shows there.
	var through func(o Order) (decimal.Decimal, bool)
	switch {
	case e.Quote != nil:
		q := *e.Quote
		instr = q.Instrument
		through = func(o Order) (decimal.Decimal, bool) {
			if o.isBuy() {
				return q.AskSize, q.Ask.IsPositive() && q.Ask.LessThan(o.Limit)
			}
			return q.BidSize, q.Bid.IsPositive() && q.Bid.GreaterThan(o.Limit)
		}
	case e.Trade != nil:
		t := *e.Trade
		instr = t.Instrument
		through = func(o Order) (decimal.Decimal, bool) {
			if o.isBuy() {
				return t.Size, t.Price.LessThan(o.Limit)
			}
			return t.Size, t.Price.GreaterThan(o.Limit)
		}
	default:
		return nil, nil
	}
	return shareLiquidity(working, instr, through), nil
}

// shareLiquidity fills the resting orders on instr that the event is through,
// sharing one pool of displayed size per side in price priority.
func shareLiquidity(working []Order, instr instrument.ID, through func(Order) (decimal.Decimal, bool)) []Result {
	type candidate struct {
		index int
		size  decimal.Decimal
	}
	var buys, sells []candidate
	for i, o := range working {
		if o.Spec.ID != instr || o.Type != order.Limit || o.immediate() {
			continue
		}
		if size, ok := through(o); ok {
			if o.isBuy() {
				buys = append(buys, candidate{i, size})
			} else {
				sells = append(sells, candidate{i, size})
			}
		}
	}
	// Better price first; the stable sort keeps arrival then client ID.
	sort.SliceStable(buys, func(a, b int) bool { return working[buys[a].index].Limit.GreaterThan(working[buys[b].index].Limit) })
	sort.SliceStable(sells, func(a, b int) bool { return working[sells[a].index].Limit.LessThan(working[sells[b].index].Limit) })
	filled := map[int]Result{}
	for _, side := range [][]candidate{buys, sells} {
		if len(side) == 0 {
			continue
		}
		available := side[0].size
		for _, c := range side {
			if !available.IsPositive() {
				break
			}
			o := working[c.index]
			size := decimal.Min(o.Remaining, available)
			available = available.Sub(size)
			filled[c.index] = Result{OrderID: o.ID, Executions: []Execution{maker(o, o.Limit, size)}, After: Rest}
		}
	}
	var results []Result
	for i := range working {
		if r, ok := filled[i]; ok {
			results = append(results, r)
		}
	}
	return results
}
