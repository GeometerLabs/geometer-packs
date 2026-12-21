// From dedun/core/sim/spot.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// Spot model.
//
// A spot trade moves two assets in the spot wallet (see the wallet model): a
// buy credits the base asset, size × multiplier rounded to the base asset's
// ledger precision, and debits the quote asset, Spec.Notional at the fill
// price rounded to the quote asset's; a sell does the reverse. Fees come from
// costs.TradeFee in the asset the fee basis says: with the received basis
// the asset received, base on a buy and quote on a sell. A fee in the base
// asset is taken from the base just credited, so the wallet follows what the
// venue delivers. This is exactly how core/portfolio books a spot fill, so
// the book and the venue reconcile to the last unit.
//
// Spot carries no margin, leverage, funding, liquidation or expiry, and no
// position: Positions never lists a spot instrument, the holding is the
// wallet balance. A buy needs the free quote balance to cover its notional
// (and its fee when the fee comes out of quote); a sell needs the free base
// balance to cover its size. "Free" is the balance less what open spot orders
// reserve (a buy reserves its remaining notional at its limit price, or at
// the latest price for a market order; a sell its remaining size), checked
// when the order reaches the engine. An order refused for lack of funds is
// answered with ReasonInsufficientBalance. Because a market order can fill
// above the price it was checked at, an execution that the free balance can
// no longer afford is cut to the affordable lot-step multiple and the rest of
// the order is cancelled with the same reason, so a balance never goes
// negative. Reduce-only does not apply to spot and is refused.

// spotNeed is the asset an order of qty at price ties up, and how much: the
// quote notional of a buy, the base size of a sell.
func spotNeed(spec instrument.Spec, side order.Side, qty, price decimal.Decimal) (money.Asset, decimal.Decimal, error) {
	multiplier, _ := spec.Multiplier()
	if side == order.Sell {
		return spec.Base, qty.Mul(multiplier), nil
	}
	n, err := spec.Notional(qty, price, calcRounding)
	if err != nil {
		return "", decimal.Zero, err
	}
	return spec.Quote, n.Value, nil
}

// spotReserved is the amount of asset that open spot orders other than skip
// tie up.
func (x *Exchange) spotReserved(asset money.Asset, skip *orderState) (decimal.Decimal, error) {
	total := decimal.Zero
	for _, o := range x.sortedLive() {
		if o == skip || o.spec.Kind != instrument.Spot {
			continue
		}
		price, ok := x.orderPrice(o)
		if !ok && o.req.Side == order.Buy {
			continue
		}
		held, need, err := spotNeed(o.spec, o.req.Side, o.remaining, price)
		if err != nil {
			return decimal.Zero, err
		}
		if held == asset {
			total = total.Add(need)
		}
	}
	return total, nil
}

// spotFunds is how much of asset a spot order may use: the balance less what
// every other open spot order reserves. With a shared wallet it is the
// derivative pool's available margin, which already nets every reservation,
// plus the order's own if it is open.
func (x *Exchange) spotFunds(asset money.Asset, o *orderState) (decimal.Decimal, error) {
	if !x.cfg.SharedWallet {
		held, err := x.spotReserved(asset, o)
		if err != nil {
			return decimal.Zero, err
		}
		return x.spot[asset].Sub(held), nil
	}
	available, err := x.derivativesAvailable(asset)
	if err != nil {
		return decimal.Zero, err
	}
	if _, open := x.live[o.id]; open {
		price, _ := x.orderPrice(o)
		held, own, err := spotNeed(o.spec, o.req.Side, o.remaining, price)
		if err != nil {
			return decimal.Zero, err
		}
		if held == asset {
			available = available.Add(own)
		}
	}
	// Unrealised profit counts as margin but is not cash a spot trade can
	// spend: the wallet balance, less other spot reservations, is the limit.
	held, err := x.spotReserved(asset, o)
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.Min(available, x.wallet[asset].Sub(held)), nil
}

// admitSpot applies the engine's checks to a spot order that has reached the
// matching engine.
func (x *Exchange) admitSpot(o *orderState) (Reason, error) {
	price, ok := x.orderPrice(o)
	if !ok {
		return ReasonNoMarketData, nil
	}
	asset, need, err := spotNeed(o.spec, o.req.Side, o.remaining, price)
	if err != nil {
		return "", err
	}
	free, err := x.spotFunds(asset, o)
	if err != nil {
		return "", err
	}
	if need.GreaterThan(free) {
		return ReasonInsufficientBalance, nil
	}
	if x.india.enabled && o.req.Side == order.Sell {
		unsettled := x.unsettledDeliveryQty(o.spec.Base, x.now)
		sellable := free.Sub(unsettled)
		if o.req.Product == order.ProductDelivery {
			if intradayLong := x.india.intradayPos[o.spec.ID]; intradayLong.IsPositive() {
				sellable = sellable.Sub(intradayLong)
			}
		}
		if need.GreaterThan(sellable) {
			if unsettled.IsPositive() {
				return ReasonUnsettledDeliveryT1, nil
			}
			return ReasonInsufficientBalance, nil
		}
	}
	return "", nil
}

// fillSpot applies one execution of a spot order to the spot wallet and
// returns the Fill and Update events.
func (x *Exchange) fillSpot(o *orderState, ex fill.Execution) ([]order.Event, error) {
	spec := o.spec
	side := o.req.Side
	multiplier, multiplierAsset := spec.Multiplier()
	if multiplierAsset != spec.Base {
		return nil, fmt.Errorf("sim: spot %s counts quantity in %s, not its base asset %s", spec.ID, multiplierAsset, spec.Base)
	}
	terms, err := x.cfg.Rules.Fees(spec, x.cfg.FeeTier, x.now)
	if err != nil {
		return nil, fmt.Errorf("sim: %w", err)
	}
	// The asset the fee comes out of, and so the rounding it needs.
	feeAsset := spec.Quote
	if terms.Basis == costs.OnReceived && side == order.Buy {
		feeAsset = spec.Base
	}
	rBase, err := x.ledger(spec.Base)
	if err != nil {
		return nil, err
	}
	rQuote, err := x.ledger(spec.Quote)
	if err != nil {
		return nil, err
	}
	rFee, err := x.ledger(feeAsset)
	if err != nil {
		return nil, err
	}

	// Cut the execution to what the wallet can pay for.
	size := decimal.Min(ex.Size, o.remaining)
	spent := spec.Base
	unit := multiplier // base units of spent asset per unit of size
	if side == order.Buy {
		spent = spec.Quote
		unit = multiplier.Mul(ex.Price)
		if feeAsset == spec.Quote && terms.Basis == costs.OnNotional {
			unit = unit.Mul(decimal.FromInt(1).Add(decimal.Max(decimal.Zero, liquidityRate(terms, ex.Liquidity))))
		}
	}
	funds, err := x.spotFunds(spent, o)
	if err != nil {
		return nil, err
	}
	if x.india.enabled && side == order.Sell {
		unsettled := x.unsettledDeliveryQty(spec.Base, x.now)
		funds = decimal.Max(decimal.Zero, funds.Sub(unsettled))
		if o.req.Product == order.ProductDelivery {
			if intradayLong := x.india.intradayPos[spec.ID]; intradayLong.IsPositive() {
				funds = decimal.Max(decimal.Zero, funds.Sub(intradayLong))
			}
		}
	}
	capped := false
	if affordable, err := funds.Quo(unit, 24, decimal.ToZero); err != nil {
		return nil, err
	} else if affordable.LessThan(size) {
		if size, err = decimal.Max(decimal.Zero, affordable).RoundToStep(spec.QuantityStep, decimal.ToZero); err != nil {
			return nil, err
		}
		capped = true
	}
	if !size.IsPositive() {
		return x.cancelOrder(o, ReasonInsufficientBalance)
	}

	baseAmount := rBase.Apply(size.Mul(multiplier))
	notional, err := spec.Notional(size, ex.Price, rQuote)
	if err != nil {
		return nil, err
	}
	fee, err := costs.TradeFee(spec, terms, costs.Fill{Side: side, Liquidity: ex.Liquidity, Size: size, Price: ex.Price}, rFee)
	if err != nil {
		return nil, err
	}
	if fee.Asset != feeAsset {
		return nil, fmt.Errorf("sim: fee for %s came in %s, not %s", spec.ID, fee.Asset, feeAsset)
	}
	wallet := x.spotWallet()
	if side == order.Buy {
		wallet[spec.Base] = wallet[spec.Base].Add(baseAmount)
		wallet[spec.Quote] = wallet[spec.Quote].Sub(notional.Value)
		if x.india.enabled && o.req.Product == order.ProductDelivery {
			x.recordDeliveryBuy(spec.Base, baseAmount, x.now)
		}
	} else {
		wallet[spec.Base] = wallet[spec.Base].Sub(baseAmount)
		wallet[spec.Quote] = wallet[spec.Quote].Add(notional.Value)
	}
	if x.india.enabled && o.req.Product == order.ProductIntraday {
		x.recordIntradayFill(spec.ID, side, size)
	}
	// TradeFee is negative for a cost; the wallet takes it as is.
	wallet[fee.Asset] = wallet[fee.Asset].Add(fee.Value)
	for _, asset := range []money.Asset{spec.Base, spec.Quote} {
		if wallet[asset].IsNegative() {
			return nil, fmt.Errorf("sim: internal: spot fill of %s left %s at %s", spec.ID, asset, wallet[asset])
		}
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
			Side: side, Price: ex.Price, Size: size,
			Fee: fee.Neg(), Liquidity: ex.Liquidity, Exchange: x.now, Received: x.received(x.now),
		}},
		x.orderUpdate(o, ""),
	}
	if capped && !o.status.Terminal() {
		more, err := x.cancelOrder(o, ReasonInsufficientBalance)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}

// liquidityRate is the fee rate of a fill's liquidity role.
func liquidityRate(terms costs.FeeTerms, liquidity order.Liquidity) decimal.Decimal {
	if liquidity == order.Maker {
		return terms.Maker
	}
	return terms.Taker
}
