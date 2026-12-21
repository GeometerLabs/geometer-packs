// From dedun/core/sim/margin_engine.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"
	"sort"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/internal/num"
)

// Margin model.
//
// The venue account is cross-margined within a pool, and a pool is one
// settle asset: USDT-margined and BTC-margined positions never offset each
// other and are liquidated independently, as on venues with separate wallets
// per margin currency. For a pool:
//
//	equity      = wallet balance
//	              + unrealised P&L of its perpetual and future positions at marks
//	              + mark value of its option positions (negative for shorts)
//	initial     = Σ initial rate × notional of its positions
//	maintenance = Σ maintenance rate × notional of its positions
//	available   = equity − initial − initial margin reserved by open orders
//
// where notional is the settle-asset value at the mark price (see
// instrument.Spec.Notional) for perpetuals and futures, and the underlying
// notional for short options; long options carry no margin because their
// premium has already left the wallet. An option's premium moves through the
// wallet when it trades, which is why its mark value, and not its P&L, joins
// equity. Marks are the venue's mark prices where seen, otherwise the latest
// traded or quoted price (see marketView.price).
//
// An order is admitted only if the initial margin of its exposure-increasing
// part, plus an estimate of the larger of the maker and taker fee on it, fits
// the pool's available margin. Reduce-only orders need none. Open orders
// reserve the same amount until they are done.
//
// When a pool's equity falls below its maintenance requirement the whole pool
// is liquidated: its open orders are cancelled and every position is closed
// at its mark price, with the liquidation fee charged on the notional. Real
// venues liquidate in steps, at a bankruptcy price, through an insurance
// fund; this model closes at the mark that tripped the check, which is the
// first price the exchange sees below maintenance, so a gap through
// maintenance realises the whole gap as loss. The liquidation fee is taken
// from the balance the position's loss leaves, up to the configured rate of
// notional (the venue's clearance fee is paid out of remaining margin), so
// the Fills report the fees actually charged, which can be less than the rate
// implies. The pool's positions are all closed, and all of their P&L
// realised, before the fees are taken, and a shortage is shared pro rata, so
// the order the positions are closed in cannot change who pays. If the loss
// alone exceeds the balance, the balance is floored at zero and the
// shortfall credited back, see Shortfall.

// calcRounding is the precision margin arithmetic runs at.
var calcRounding = decimal.Rounding{Places: 24, Mode: decimal.ToNearestEven}

// poolView is a pool's margin state.
type poolView struct {
	equity, initial, maintenance decimal.Decimal
	positions                    int
}

// sortedPositions returns the IDs of open positions in order.
func (x *Exchange) sortedPositions() []instrument.ID { return sortedKeys(x.positions) }

// pool computes the margin state of one settle asset's pool.
func (x *Exchange) pool(asset money.Asset) (poolView, error) {
	v := poolView{equity: x.wallet[asset]}
	for _, id := range x.sortedPositions() {
		spec := x.specs[id]
		if spec.Settle != asset {
			continue
		}
		h := x.positions[id]
		params, err := x.cfg.Margin.Params(spec)
		if err != nil {
			return poolView{}, err
		}
		mark, ok := x.market.price(id)
		if !ok {
			return poolView{}, fmt.Errorf("%w: %s", ErrNoPrice, id)
		}
		v.positions++
		if spec.Kind == instrument.Option {
			multiplier, _ := spec.Multiplier()
			v.equity = v.equity.Add(h.size.Mul(multiplier).Mul(mark))
			if h.size.IsNegative() {
				under, ok := x.market.underlyingPrice(spec)
				if !ok {
					return poolView{}, fmt.Errorf("%w: underlying of %s", ErrNoPrice, id)
				}
				n, err := spec.UnderlyingNotional(h.size.Abs(), under, calcRounding)
				if err != nil {
					return poolView{}, err
				}
				v.initial = v.initial.Add(params.Initial.Mul(n.Value))
				v.maintenance = v.maintenance.Add(params.Maintenance.Mul(n.Value))
			}
			continue
		}
		unrealised, err := num.ToDecimal(h.unrealised(spec, mark), calcRounding.Places, calcRounding.Mode)
		if err != nil {
			return poolView{}, err
		}
		v.equity = v.equity.Add(unrealised)
		n, err := spec.Notional(h.size.Abs(), mark, calcRounding)
		if err != nil {
			return poolView{}, err
		}
		v.initial = v.initial.Add(params.Initial.Mul(n.Value))
		v.maintenance = v.maintenance.Add(params.Maintenance.Mul(n.Value))
	}
	return v, nil
}

// orderMargin is the initial margin an order of qty at price reserves,
// including a fee estimate, for the part of it that increases exposure.
func (x *Exchange) orderMargin(spec instrument.Spec, side order.Side, qty, price decimal.Decimal) (decimal.Decimal, error) {
	h := x.positions[spec.ID]
	increase := qty
	if !h.size.IsZero() && h.size.Sign() != side.Sign() {
		increase = decimal.Max(decimal.Zero, qty.Sub(h.size.Abs()))
	}
	if !increase.IsPositive() {
		return decimal.Zero, nil
	}
	params, err := x.cfg.Margin.Params(spec)
	if err != nil {
		return decimal.Zero, err
	}
	terms, err := x.cfg.Rules.Fees(spec, x.cfg.FeeTier, x.now)
	if err != nil {
		return decimal.Zero, fmt.Errorf("sim: %w", err)
	}
	feeRate := decimal.Max(decimal.Zero, terms.Maker, terms.Taker)
	if spec.Kind == instrument.Option {
		under, ok := x.market.underlyingPrice(spec)
		if !ok {
			return decimal.Zero, fmt.Errorf("%w: underlying of %s", ErrNoPrice, spec.ID)
		}
		n, err := spec.UnderlyingNotional(increase, under, calcRounding)
		if err != nil {
			return decimal.Zero, err
		}
		fee := n.Value.Mul(feeRate)
		if side == order.Buy {
			premium, err := spec.Premium(increase, price, calcRounding)
			if err != nil {
				return decimal.Zero, err
			}
			return premium.Value.Add(fee), nil
		}
		return params.Initial.Mul(n.Value).Add(fee), nil
	}
	n, err := spec.Notional(increase, price, calcRounding)
	if err != nil {
		return decimal.Zero, err
	}
	return n.Value.Mul(params.Initial.Add(feeRate)), nil
}

// orderPrice is the price an order's margin is computed at: its limit, or
// for a market order the latest price.
func (x *Exchange) orderPrice(o *orderState) (decimal.Decimal, bool) {
	if o.req.Type == order.Limit {
		return o.req.Price, true
	}
	return x.market.price(o.spec.ID)
}

// reserved is the initial margin held by open orders in a pool.
func (x *Exchange) reserved(asset money.Asset) (decimal.Decimal, error) {
	total := decimal.Zero
	for _, o := range x.sortedLive() {
		if o.spec.Kind == instrument.Spot || o.spec.Settle != asset || o.req.ReduceOnly {
			continue
		}
		price, ok := x.orderPrice(o)
		if !ok {
			continue
		}
		m, err := x.orderMargin(o.spec, o.req.Side, o.remaining, price)
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Add(m)
	}
	if x.cfg.SharedWallet {
		// Spot orders draw on the same balance.
		spot, err := x.spotReserved(asset, nil)
		if err != nil {
			return decimal.Zero, err
		}
		total = total.Add(spot)
	}
	return total, nil
}

// admit applies the engine's checks to an order that has reached the
// matching engine and returns the reason to refuse it, if any.
func (x *Exchange) admit(o *orderState) (Reason, error) {
	req, spec := o.req, o.spec
	if spec.Kind == instrument.Spot {
		return x.admitSpot(o)
	}
	if req.ReduceOnly && x.reduceCapacity(o).IsZero() {
		return ReasonReduceOnly, nil
	}
	price, ok := x.orderPrice(o)
	if !ok {
		return ReasonNoMarketData, nil
	}
	if spec.Kind == instrument.Option {
		if _, ok := x.market.underlyingPrice(spec); !ok {
			return ReasonNoUnderlyingPrice, nil
		}
	}
	if req.ReduceOnly {
		return "", nil
	}
	required, err := x.orderMargin(spec, req.Side, o.remaining, price)
	if err != nil {
		return "", err
	}
	p, err := x.pool(spec.Settle)
	if err != nil {
		return "", err
	}
	held, err := x.reserved(spec.Settle)
	if err != nil {
		return "", err
	}
	if required.GreaterThan(p.equity.Sub(p.initial).Sub(held)) {
		return ReasonInsufficientMargin, nil
	}
	return "", nil
}

// poolAssets lists, in order, the settle assets with open positions or a
// wallet balance.
func (x *Exchange) poolAssets() []money.Asset {
	seen := map[money.Asset]bool{}
	for asset := range x.wallet {
		seen[asset] = true
	}
	for _, id := range x.sortedPositions() {
		seen[x.specs[id].Settle] = true
	}
	assets := make([]money.Asset, 0, len(seen))
	for a := range seen {
		assets = append(assets, a)
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i] < assets[j] })
	return assets
}

// enforceMargin liquidates every pool below maintenance and covers
// balances that went negative with no position left to explain them.
func (x *Exchange) enforceMargin() ([]order.Event, error) {
	var events []order.Event
	for _, asset := range x.poolAssets() {
		p, err := x.pool(asset)
		if err != nil {
			return nil, err
		}
		if p.positions > 0 && p.maintenance.IsPositive() && p.equity.LessThan(p.maintenance) {
			more, err := x.liquidate(asset)
			if err != nil {
				return nil, err
			}
			events = append(events, more...)
		}
		more, err := x.coverShortfall(asset)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}

// liquidate cancels the pool's open orders, trigger orders included, and
// closes its positions at their marks, charging the liquidation fee.
func (x *Exchange) liquidate(asset money.Asset) ([]order.Event, error) {
	var events []order.Event
	for _, o := range x.sortedResting() {
		if o.spec.Kind != instrument.Spot && o.spec.Settle == asset {
			more, err := x.cancelOrder(o, ReasonLiquidation)
			if err != nil {
				return nil, err
			}
			events = append(events, more...)
		}
	}
	rounding, err := x.ledger(asset)
	if err != nil {
		return nil, err
	}
	// Close every position first, realising all of the pool's P&L, and only
	// then charge the clearance fees out of what is left, so the order of
	// the positions cannot change who pays.
	type closing struct {
		spec instrument.Spec
		side order.Side
		size decimal.Decimal
		mark decimal.Decimal
		fee  decimal.Decimal
	}
	var closed []closing
	requested := decimal.Zero
	for _, id := range x.sortedPositions() {
		spec := x.specs[id]
		if spec.Settle != asset {
			continue
		}
		h := x.positions[id]
		mark, ok := x.market.price(id)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoPrice, id)
		}
		params, err := x.cfg.Margin.Params(spec)
		if err != nil {
			return nil, err
		}
		size := h.size.Abs()
		side := order.Sell
		if h.size.IsNegative() {
			side = order.Buy
		}
		var base money.Amount
		if spec.Kind == instrument.Option {
			under, ok := x.market.underlyingPrice(spec)
			if !ok {
				return nil, fmt.Errorf("%w: underlying of %s", ErrNoPrice, id)
			}
			base, err = spec.UnderlyingNotional(size, under, calcRounding)
		} else {
			base, err = spec.Notional(size, mark, calcRounding)
		}
		if err != nil {
			return nil, err
		}
		delta, err := x.applyTrade(spec, side, size, mark, rounding)
		if err != nil {
			return nil, err
		}
		delete(x.india.intradayPos, id)
		x.wallet[asset] = x.wallet[asset].Add(delta)
		fee := base.Mul(params.LiquidationFee).Round(rounding).Value
		requested = requested.Add(fee)
		closed = append(closed, closing{spec: spec, side: side, size: size, mark: mark, fee: fee})
	}
	// The venue's clearance fee is paid out of the balance the losses leave:
	// never more than that, shared in proportion to what each position owes
	// (the last takes the rounding remainder), so it can never be the reason
	// a balance goes negative.
	charged := decimal.Min(requested, decimal.Max(decimal.Zero, x.wallet[asset]))
	x.wallet[asset] = x.wallet[asset].Sub(charged)
	remaining := charged
	for i, c := range closed {
		share := remaining
		if i < len(closed)-1 && requested.IsPositive() {
			// requested is positive here, so the division cannot fail.
			share, err = charged.Mul(c.fee).Quo(requested, rounding.Places, rounding.Mode)
			if err != nil {
				return nil, err
			}
			share = decimal.Min(share, remaining)
		}
		remaining = remaining.Sub(share)
		events = append(events, order.Event{Fill: &order.Fill{
			Kind: order.LiquidationFill, TradeID: x.tradeID(), Instrument: c.spec.ID, Side: c.side, Price: c.mark, Size: c.size,
			Fee: money.New(asset, share), Liquidity: order.Taker, Exchange: x.now, Received: x.received(x.now),
		}})
	}
	return events, nil
}

// coverShortfall credits a negative balance back to zero when the pool has no
// open position, recording the loss the venue absorbed.
func (x *Exchange) coverShortfall(asset money.Asset) ([]order.Event, error) {
	if !x.wallet[asset].IsNegative() {
		return nil, nil
	}
	for _, id := range x.sortedPositions() {
		if x.specs[id].Settle == asset {
			return nil, nil
		}
	}
	amount := x.wallet[asset].Neg()
	x.wallet[asset] = decimal.Zero
	x.shortfalls = append(x.shortfalls, Shortfall{Asset: asset, Amount: amount, At: x.now})
	id := fmt.Sprintf("insurance:%s:%s:%d", asset, timeKey(x.now), len(x.shortfalls))
	// The flow names the instrument whose closing left the hole, so that a
	// consumer can tell the venue from it (a cash flow carries no venue of
	// its own); that instrument is flat, so the flow only moves cash.
	return []order.Event{x.cashFlow(id, account.Settlement, x.lastTraded[asset], money.New(asset, amount), x.now)}, nil
}
