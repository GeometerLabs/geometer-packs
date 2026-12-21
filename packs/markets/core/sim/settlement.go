// From dedun/core/sim/settlement.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Expiry and settlement model.
//
// A dated instrument expires at Spec.Expiry. The exchange handles it the
// first time its clock moves strictly past the expiry (or Advance reaches
// it), so every event up to and including the expiry instant has been seen;
// the events it emits are stamped at the expiry time. At expiry:
//   - Working orders on the instrument are cancelled with status Expired and
//     reason instrument_expired; later orders are refused.
//   - An open position is closed at the delivery price D, in this order of
//     preference: the price set with SetDeliveryPrice; otherwise the latest
//     IndexPrice for Spec.Underlying at or before the expiry. With neither,
//     the exchange fails with ErrNoDeliveryPrice. D approximates the venue's
//     delivery price, which both Binance and Deribit set as the 30-minute
//     time-weighted average of the index before expiry: the last index print
//     is a point sample where the venue averages, so D can differ from the
//     venue's by the index's drift over the last half hour. Supply the
//     venue's published delivery price when replaying history.
//   - Perpetuals and futures close with a SettlementFill at D: the P&L
//     versus the position's entry price joins the wallet.
//   - Options close with an ExerciseFill at D, in or out of the money (an
//     expiry worthless is still a fill, so that the position closes). The
//     wallet is credited Spec.Payoff of the signed position at D, rounded
//     once to the ledger: a long receives the payoff, a short pays it. The
//     fill's Price is D, the underlying's settlement price the payoff is
//     computed from, not a premium; consumers recompute the cash from it.
//   - Following the convention documented on order.Fill, the fill's Side is
//     the side that reduces the position, its ClientID is empty, and the
//     delivery is reported only as that fill: no Settlement cash flow carries
//     the same P&L, so a book that sees both cannot book it twice.
//   - A delivery fee is charged as a Fee cash flow, negative, stamped at the
//     expiry, to long and short alike. Where the rules hold delivery terms
//     (DeliveryRules: reference data's delivery_fees, read for the account's
//     FeeTier at the expiry), the fee is costs.DeliveryFee: futures pay rate ×
//     the notional at D; options pay rate × the underlying notional, capped at
//     a fraction of the value they settle for, and nothing when they finish out
//     of the money. Where the rules hold none, it is Config.DeliveryFeeRate ×
//     the notional of the future at D, or of the underlying for an option in
//     the money, with no cap: ASSUMED zero by default. Hence a venue whose
//     delivery fees are not in the data (Binance's) is charged only what the
//     config says.
//
// Deribit's daily session settlement of unrealised P&L is not modelled: P&L
// joins the wallet when a position closes, and equity is the same either
// way, so a reconciler comparing equity sees no difference; one comparing
// wallet balances between 08:00 settlements sees the venue's balance lag
// unrealised P&L.
//
// The settlement Fills carry no VenueOrderID, a zero Fee and Liquidity taker.

// settleExpiry handles an instrument's expiry at time s.
func (x *Exchange) settleExpiry(id instrument.ID, s time.Time) ([]order.Event, error) {
	x.expired[id] = true
	delete(x.india.intradayPos, id)
	spec := x.specs[id]
	var events []order.Event
	for _, o := range x.sortedLive() {
		if o.req.Instrument == id {
			o.status = order.Expired
			x.leave(o)
			events = append(events, x.orderUpdate(o, string(ReasonInstrumentExpired)))
		}
	}
	h, held := x.positions[id]
	if !held {
		return events, nil
	}
	price, ok := x.delivery[id]
	if !ok {
		price, ok = x.market.index[spec.Underlying]
		if !ok || spec.Underlying == "" {
			return nil, fmt.Errorf("%w: %s expiring %s", ErrNoDeliveryPrice, id, s.Format(time.RFC3339))
		}
	}
	rounding, err := x.ledger(spec.Settle)
	if err != nil {
		return nil, err
	}
	size := h.size.Abs()
	side := order.Sell
	if h.size.IsNegative() {
		side = order.Buy
	}
	var (
		kind    order.FillKind
		wallet  decimal.Decimal
		feeBase money.Amount
	)
	if spec.Kind == instrument.Option {
		kind = order.ExerciseFill
		payoff, err := spec.Payoff(h.size, price, rounding)
		if err != nil {
			return nil, err
		}
		wallet = payoff.Value
		if inTheMoney(spec, price) {
			if feeBase, err = spec.UnderlyingNotional(size, price, calcRounding); err != nil {
				return nil, err
			}
		}
		delete(x.positions, id)
		x.lastTraded[spec.Settle] = id
	} else {
		kind = order.SettlementFill
		if wallet, err = x.applyTrade(spec, side, size, price, rounding); err != nil {
			return nil, err
		}
		if feeBase, err = spec.Notional(size, price, calcRounding); err != nil {
			return nil, err
		}
	}
	x.wallet[spec.Settle] = x.wallet[spec.Settle].Add(wallet)
	events = append(events, order.Event{Fill: &order.Fill{
		Kind: kind, TradeID: x.tradeID(), Instrument: id, Side: side, Price: price, Size: size,
		Fee: money.Zero(spec.Settle), Liquidity: order.Taker, Exchange: s, Received: x.received(s),
	}})
	fee, err := x.deliveryFee(spec, size, price, feeBase, rounding, s)
	if err != nil {
		return nil, err
	}
	if fee.Sign() > 0 {
		x.wallet[spec.Settle] = x.wallet[spec.Settle].Sub(fee.Value)
		events = append(events, x.cashFlow("delivery-fee:"+string(id), account.Fee, id, fee.Neg(), s))
	}
	return events, nil
}

// deliveryFee returns the delivery fee of a position of size delivered at
// price, as a positive amount in the settle asset: from the rules' delivery
// terms when they have some for the instrument, else from
// Config.DeliveryFeeRate on feeBase.
func (x *Exchange) deliveryFee(spec instrument.Spec, size, price decimal.Decimal, feeBase money.Amount, rounding decimal.Rounding, at time.Time) (money.Amount, error) {
	if rules, ok := x.cfg.Rules.(DeliveryRules); ok {
		terms, found, err := rules.DeliveryFees(spec, x.cfg.FeeTier, at)
		if err != nil {
			return money.Amount{}, fmt.Errorf("sim: delivery fees for %s: %w", spec.ID, err)
		}
		if found {
			fee, err := costs.DeliveryFee(spec, terms, size, price, rounding)
			if err != nil {
				return money.Amount{}, fmt.Errorf("sim: delivery fee for %s: %w", spec.ID, err)
			}
			return fee.Neg(), nil
		}
	}
	return feeBase.Mul(x.cfg.DeliveryFeeRate).Round(rounding), nil
}

// inTheMoney reports whether an option has intrinsic value at delivery
// price d.
func inTheMoney(spec instrument.Spec, d decimal.Decimal) bool {
	if spec.Right == instrument.Put {
		return spec.Strike.GreaterThan(d)
	}
	return d.GreaterThan(spec.Strike)
}
