// From dedun/core/sim/execution.go, 5 Dec 2026; changes: module path renamed; removed openFunding hook.

package sim

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/fill"
	"github.com/GeometerLabs/markets/core/sim/internal/num"
)

// reduceCapacity is how much of a reduce-only order can still execute: the
// position it would shrink, or zero if the position is flat or on the
// order's own side.
func (x *Exchange) reduceCapacity(o *orderState) decimal.Decimal {
	h := x.positions[o.spec.ID]
	if h.size.IsZero() || h.size.Sign() == o.req.Side.Sign() {
		return decimal.Zero
	}
	return h.size.Abs()
}

// fillOrder applies one execution to an order and the account, and returns
// the Fill and Update events. A reduce-only order's execution is capped at
// the position it would shrink; with none left the order is cancelled.
func (x *Exchange) fillOrder(o *orderState, ex fill.Execution) ([]order.Event, error) {
	if o.spec.Kind == instrument.Spot {
		return x.fillSpot(o, ex)
	}
	size := decimal.Min(ex.Size, o.remaining)
	if o.req.ReduceOnly {
		size = decimal.Min(size, x.reduceCapacity(o))
		if !size.IsPositive() {
			return x.cancelOrder(o, ReasonReduceOnly)
		}
	}
	if !size.IsPositive() {
		return nil, nil
	}
	spec := o.spec
	rounding, err := x.ledger(spec.Settle)
	if err != nil {
		return nil, err
	}
	feeIn := costs.Fill{Side: o.req.Side, Liquidity: ex.Liquidity, Size: size, Price: ex.Price}
	if spec.Kind == instrument.Option {
		under, ok := x.market.underlyingPrice(spec)
		if !ok {
			return nil, fmt.Errorf("%w: option %s traded with no underlying price", ErrNoPrice, spec.ID)
		}
		feeIn.UnderlyingPrice = under
	}
	terms, err := x.cfg.Rules.Fees(spec, x.cfg.FeeTier, x.now)
	if err != nil {
		return nil, fmt.Errorf("sim: %w", err)
	}
	fee, err := costs.TradeFee(spec, terms, feeIn, rounding)
	if err != nil {
		return nil, err
	}
	if fee.Asset != spec.Settle {
		return nil, fmt.Errorf("sim: fee for %s came in %s, not the settle asset %s", spec.ID, fee.Asset, spec.Settle)
	}
	delta, err := x.applyTrade(spec, o.req.Side, size, ex.Price, rounding)
	if err != nil {
		return nil, err
	}
	// TradeFee is negative for a cost; the wallet takes it as is.
	x.wallet[spec.Settle] = x.wallet[spec.Settle].Add(delta).Add(fee.Value)
	if x.india.enabled && o.req.Product == order.ProductIntraday {
		x.recordIntradayFill(spec.ID, o.req.Side, size)
	}

	o.filled = o.filled.Add(size)
	o.remaining = o.remaining.Sub(size)
	o.status = order.PartiallyFilled
	if o.remaining.IsZero() {
		o.status = order.Filled
		x.leave(o)
	}
	events := []order.Event{
		{Fill: &order.Fill{
			ClientID: o.req.ClientID, VenueOrderID: o.id, TradeID: x.tradeID(), Instrument: spec.ID,
			Side: o.req.Side, Price: ex.Price, Size: size,
			// Fill.Fee is positive when charged; TradeFee is negative.
			Fee: fee.Neg(), Liquidity: ex.Liquidity, Exchange: x.now, Received: x.received(x.now),
		}},
		x.orderUpdate(o, ""),
	}
	return append(events, x.pruneReduceOnly(spec.ID, o)...), nil
}

// applyTrade books a trade into the position and returns the change to the
// wallet before fees: the P&L realised by the part that closes the position
// for perpetuals and futures, or the premium paid (negative) or received for
// options. It rounds once, to the asset's ledger precision.
func (x *Exchange) applyTrade(spec instrument.Spec, side order.Side, qty, price decimal.Decimal, r decimal.Rounding) (decimal.Decimal, error) {
	before := x.positions[spec.ID]
	next, realised := before.trade(spec, side, qty, price)
	delta := decimal.Zero
	if spec.Kind == instrument.Option {
		premium, err := spec.Premium(qty, price, r)
		if err != nil {
			return decimal.Decimal{}, err
		}
		delta = premium.Value
		if side == order.Buy {
			delta = delta.Neg()
		}
	} else {
		var err error
		if delta, err = num.ToDecimal(realised, r.Places, r.Mode); err != nil {
			return decimal.Decimal{}, err
		}
	}
	if next.size.IsZero() {
		delete(x.positions, spec.ID)
	} else {
		x.positions[spec.ID] = next
	}
	x.specs[spec.ID] = spec
	x.lastTraded[spec.Settle] = spec.ID
	return delta, nil
}
