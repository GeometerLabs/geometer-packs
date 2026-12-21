// From dedun/core/sim/fill/optionspread.go, 5 Dec 2026; changes: module path renamed.

package fill

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// OptionSpread wraps a fill model so that option trades which take
// liquidity pay the observed half-spread, multiplied by a stress factor.
// Live option benchmarks find that charging the observed half-spread, rather
// than a nominal cost, turns short-dated option strategies' mean returns
// negative (LiveOption, 2025); option spreads are wide and a bar's trade
// price says nothing about them.
//
// Rule, for an execution of an option order as taker that the inner model
// returns, against the latest quote observed for the option (a Quote or an
// OptionTicker, whichever came last), with mid = (bid + ask)/2 and
// half = (ask - bid)/2:
//
//	buy  price = mid + Stress × half
//	sell price = mid - Stress × half
//
// rounded to the tick away from the order (up for a buy, down for a sell),
// never worse than a limit order's limit, and never below one tick. Stress 1
// is the observed touch (a buy pays the ask), 2 is the doubled-cost stress
// scenario. Sizes, timing and maker fills are the inner model's: a resting
// option order that fills at its limit earns the spread rather than paying
// it, and is left alone.
//
// Without a two-sided quote (both sides positive, ask at or above bid) there
// is no observed spread to charge, and the taker execution is refused rather
// than priced at a nominal cost: an arriving order is rejected and a matched
// one expires, both with ReasonNoMarketData. Other instruments pass through
// unchanged.
//
// Known biases: one quote's spread is charged on the whole execution
// whatever its size, so size beyond the displayed quote is not charged more
// (the inner model's slippage covers depth only for non-option orders); and
// an arrival the inner model rejects after changing its own state (BookWalk
// takes the depth it walked) leaves that state changed.
type OptionSpread struct {
	inner  Model
	stress decimal.Decimal
	quotes map[instrument.ID]touchQuote
}

type touchQuote struct{ bid, ask decimal.Decimal }

// OptionSpreadConfig configures an OptionSpread wrapper.
type OptionSpreadConfig struct {
	// Stress multiplies the observed half-spread: 1 charges it as observed,
	// 2 doubles it. It must be positive and at most MaxSpreadStress; below 1
	// charges less than the touch, for a cost sensitivity study only.
	Stress decimal.Decimal
}

// MaxSpreadStress bounds OptionSpreadConfig.Stress, to catch a percentage
// typed as a factor.
var MaxSpreadStress = decimal.FromInt(10)

// NewOptionSpread wraps inner. The wrapper owns inner from now on: feed
// events and orders only through the wrapper.
func NewOptionSpread(inner Model, cfg OptionSpreadConfig) (*OptionSpread, error) {
	if inner == nil {
		return nil, fmt.Errorf("%w: option spread needs an inner model", ErrInvalidModel)
	}
	if !cfg.Stress.IsPositive() || cfg.Stress.GreaterThan(MaxSpreadStress) {
		return nil, fmt.Errorf("%w: half-spread stress %s must be in (0, %s]", ErrInvalidModel, cfg.Stress, MaxSpreadStress)
	}
	return &OptionSpread{inner: inner, stress: cfg.Stress, quotes: map[instrument.ID]touchQuote{}}, nil
}

// Name implements Model: the inner model's name with "+option_spread".
func (m *OptionSpread) Name() string { return m.inner.Name() + "+option_spread" }

// Observe implements Model.
func (m *OptionSpread) Observe(e marketdata.Event) {
	switch {
	case e.Quote != nil:
		m.quotes[e.Quote.Instrument] = touchQuote{e.Quote.Bid, e.Quote.Ask}
	case e.OptionTicker != nil:
		m.quotes[e.OptionTicker.Instrument] = touchQuote{e.OptionTicker.Bid, e.OptionTicker.Ask}
	}
	m.inner.Observe(e)
}

// Forget implements Model.
func (m *OptionSpread) Forget(orderID string) { m.inner.Forget(orderID) }

// Arrive implements Model.
func (m *OptionSpread) Arrive(o Order) (Result, error) {
	r, err := m.inner.Arrive(o)
	if err != nil || o.Spec.Kind != instrument.Option {
		return r, err
	}
	ok, err := m.charge(o, &r)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		return Result{OrderID: o.ID, After: Reject, Reason: ReasonNoMarketData}, nil
	}
	return r, nil
}

// Match implements Model.
func (m *OptionSpread) Match(e marketdata.Event, working []Order) ([]Result, error) {
	results, err := m.inner.Match(e, working)
	if err != nil || len(results) == 0 {
		return results, err
	}
	var byID map[string]Order
	for _, o := range working {
		if o.Spec.Kind == instrument.Option {
			if byID == nil {
				byID = map[string]Order{}
			}
			byID[o.ID] = o
		}
	}
	if byID == nil {
		return results, nil
	}
	for i := range results {
		o, found := byID[results[i].OrderID]
		if !found {
			continue
		}
		ok, err := m.charge(o, &results[i])
		if err != nil {
			return nil, err
		}
		if !ok {
			// Keep the maker executions; refuse the taker ones and let the
			// order's remainder expire.
			kept := results[i].Executions[:0]
			for _, ex := range results[i].Executions {
				if ex.Liquidity != order.Taker {
					kept = append(kept, ex)
				}
			}
			results[i].Executions, results[i].After, results[i].Reason = kept, Expire, ReasonNoMarketData
		}
	}
	return results, nil
}

// charge reprices the result's taker executions at the stressed half-spread.
// It reports false, changing nothing, when one needs a quote that is not
// there.
func (m *OptionSpread) charge(o Order, r *Result) (bool, error) {
	taker := false
	for _, ex := range r.Executions {
		taker = taker || ex.Liquidity == order.Taker
	}
	if !taker {
		return true, nil
	}
	q, ok := m.quotes[o.Spec.ID]
	if !ok || !q.bid.IsPositive() || !q.ask.IsPositive() || q.ask.LessThan(q.bid) {
		return false, nil
	}
	price, err := m.price(o, q)
	if err != nil {
		return false, err
	}
	for i := range r.Executions {
		if r.Executions[i].Liquidity == order.Taker {
			r.Executions[i].Price = price
		}
	}
	return true, nil
}

// price is the stressed half-spread price for the order's side.
func (m *OptionSpread) price(o Order, q touchQuote) (decimal.Decimal, error) {
	two := decimal.FromInt(2)
	mid, err := q.bid.Add(q.ask).Quo(two, 30, decimal.ToNearestEven)
	if err != nil {
		return decimal.Decimal{}, err
	}
	half, err := q.ask.Sub(q.bid).Quo(two, 30, decimal.ToNearestEven)
	if err != nil {
		return decimal.Decimal{}, err
	}
	move := half.Mul(m.stress)
	raw, mode := mid.Add(move), decimal.ToPositiveInf
	if !o.isBuy() {
		raw, mode = mid.Sub(move), decimal.ToNegativeInf
	}
	price := raw
	if raw.IsPositive() {
		if price, err = o.Spec.PriceTicks.Round(raw, mode); err != nil {
			return decimal.Decimal{}, err
		}
	}
	if !price.IsPositive() {
		// Nothing trades below one tick: the smallest positive price.
		if price, err = o.Spec.PriceTicks.Round(decimal.New(1, 30), decimal.ToPositiveInf); err != nil {
			return decimal.Decimal{}, err
		}
	}
	if o.Type == order.Limit {
		if o.isBuy() && price.GreaterThan(o.Limit) {
			price = o.Limit
		}
		if !o.isBuy() && price.LessThan(o.Limit) {
			price = o.Limit
		}
	}
	return price, nil
}
