// From dedun/core/sim/deleverage.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// ErrNothingToDeleverage is returned by Deleverage for a size the account's
// position cannot give: no position, or less than the size asked for.
var ErrNothingToDeleverage = errors.New("sim: no position to deleverage")

// Deleveraging records one auto-deleveraging the exchange made, by a
// ShockDeleverage or a Deleverage call.
type Deleveraging struct {
	At         time.Time
	Instrument instrument.ID
	Side       order.Side
	Size       decimal.Decimal
	Price      decimal.Decimal
}

// Deleveraged lists the auto-deleveragings the exchange made, shocks and
// Deleverage calls alike, oldest first.
func (x *Exchange) Deleveraged() []Deleveraging { return slices.Clone(x.deleveraged) }

// Deleverage injects an auto-deleveraging event at time at: the venue closes
// size of the account's position in id at price, as Binance does when it
// matches a profitable position against a liquidated account the insurance
// fund cannot cover (its "adl_autoclose" orders), at that account's
// bankruptcy price. A zero price closes at the instrument's mark, as a
// ShockDeleverage does, for a drill that does not know the bankruptcy price.
// The exchange never deleverages on its own; a replay or a test that wants
// the 10 October 2025 broken-leg loss injects it here or schedules a shock.
//
// It closes the position the one way the exchange deleverages (see
// autoDeleverage). price must not be negative; it need not be on the tick
// grid, since a bankruptcy price is not a quoted price. Like Submit, it first
// advances the clock to at.
func (x *Exchange) Deleverage(at time.Time, id instrument.ID, size, price decimal.Decimal) ([]order.Event, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	if !size.IsPositive() || price.IsNegative() {
		return nil, fmt.Errorf("sim: deleverage %s: size %s must be positive and price %s not negative", id, size, price)
	}
	h, held := x.positions[id]
	if !held || h.size.Abs().LessThan(size) {
		return nil, fmt.Errorf("%w: %s holds %s, asked to close %s", ErrNothingToDeleverage, id, h.size, size)
	}
	events, err := x.moveTo(at, false)
	if err != nil {
		return nil, err
	}
	// Advancing the clock can liquidate the position; look again.
	h = x.positions[id]
	if h.size.Abs().LessThan(size) {
		return events, fmt.Errorf("%w: %s holds %s after advancing to %s, asked to close %s", ErrNothingToDeleverage, id, h.size, at.UTC().Format(time.RFC3339Nano), size)
	}
	if price.IsZero() {
		mark, ok := x.market.price(id)
		if !ok {
			return events, fmt.Errorf("%w: deleveraging %s at the mark", ErrNoPrice, id)
		}
		price = mark
	}
	more, err := x.autoDeleverage(id, size, price)
	if err != nil {
		return events, x.fail(err)
	}
	return append(events, more...), nil
}

// autoDeleverage is the one way the exchange deleverages, for a Deleverage
// call and a ShockDeleverage alike: it closes size of the position in id at
// price, at the exchange's clock, and emits one order.Fill of kind
// order.ADLFill with no ClientID, on the side that reduces the position, with
// no fee (Binance charges none). The realised P&L is booked like a trade's,
// to the realised P&L of the position (core/portfolio books an ADLFill so,
// since the account was solvent and the P&L is the position's own), and the
// instrument's resting reduce-only orders that no longer have a position to
// reduce are cancelled, as after any fill. The deleveraging is recorded in
// Deleveraged. The caller has checked that the position holds size.
func (x *Exchange) autoDeleverage(id instrument.ID, size, price decimal.Decimal) ([]order.Event, error) {
	spec := x.specs[id]
	rounding, err := x.ledger(spec.Settle)
	if err != nil {
		return nil, err
	}
	side := order.Sell
	if x.positions[id].size.IsNegative() {
		side = order.Buy
	}
	delta, err := x.applyTrade(spec, side, size, price, rounding)
	if err != nil {
		return nil, err
	}
	x.wallet[spec.Settle] = x.wallet[spec.Settle].Add(delta)
	x.deleveraged = append(x.deleveraged, Deleveraging{At: x.now, Instrument: id, Side: side, Size: size, Price: price})
	events := []order.Event{{Fill: &order.Fill{
		Kind: order.ADLFill, TradeID: x.tradeID(), Instrument: id, Side: side, Price: price, Size: size,
		Fee: money.New(spec.Settle, decimal.Zero), Liquidity: order.Taker, Exchange: x.now, Received: x.received(x.now),
	}}}
	return append(events, x.pruneReduceOnly(id, nil)...), nil
}
