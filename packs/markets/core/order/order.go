// From dedun/core/order/order.go, 5 Dec 2026; changes: module path renamed; added Product type and Request.Product field.

// Package order defines order requests, the venue's acknowledgements and
// updates, and fills.
//
// Invariants:
//   - Every order carries a client ID that is its idempotency key: resending
//     a request with the same ID can never open a second order.
//   - An acknowledgement only says the venue accepted or refused a request.
//     Fills come from the venue's execution stream, never from an
//     acknowledgement, so P&L is booked only from what actually traded.
//   - Sizes are unsigned and in the instrument's quantity unit; Side gives
//     the direction.
//   - A trigger order (StopMarket, TakeProfitMarket) rests at the venue
//     untriggered and does nothing until the venue sees its trigger price;
//     then it is a market order. Its trigger rule (Request.Triggers) is
//     defined here once, so the simulator and every adapter agree on it.
//
// A Request is not permission to trade. The engine's risk gate turns an
// approved decision into requests; venue adapters only ever see requests
// that passed it.
package order

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// ErrInvalidRequest is wrapped by every request validation failure.
var ErrInvalidRequest = errors.New("order: invalid request")

// Side is an order's direction.
type Side string

// Sides.
const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// Sign returns +1 for Buy and -1 for Sell, for signing sizes into position
// changes.
func (s Side) Sign() int {
	if s == Sell {
		return -1
	}
	return 1
}

// Type is the order type.
type Type string

// Order types.
const (
	Limit  Type = "limit"
	Market Type = "market"
	// StopMarket is a trigger order that becomes a market order when the
	// price moves against a position: a sell when the price falls to the
	// trigger or below, a buy when it rises to the trigger or above. With
	// ReduceOnly it is a stop-loss that rests at the venue, so it protects
	// the position while the engine is down.
	StopMarket Type = "stop_market"
	// TakeProfitMarket is the mirror image: a sell when the price rises to
	// the trigger or above, a buy when it falls to the trigger or below.
	TakeProfitMarket Type = "take_profit_market"
)

// Trigger reports whether t is a trigger order type: one that rests
// untriggered until the venue sees its trigger price, then trades as a
// market order.
func (t Type) Trigger() bool { return t == StopMarket || t == TakeProfitMarket }

// SelfTradeMode is what the venue does when an order would trade against
// another order of the same account, or of the same trade group of accounts
// where the venue groups them (Binance's tradeGroupId). Venues report the
// order they expired with the reason SelfTradePrevented.
type SelfTradeMode string

// Self-trade prevention modes. The empty mode leaves the choice to the
// adapter's configured default.
const (
	// ExpireMaker expires the resting order and lets the incoming one trade
	// on: Dedun's default, since the resting order is the one the engine
	// can most cheaply send again.
	ExpireMaker SelfTradeMode = "expire_maker"
	// ExpireTaker expires the incoming order.
	ExpireTaker SelfTradeMode = "expire_taker"
	// ExpireBoth expires both.
	ExpireBoth SelfTradeMode = "expire_both"
)

// Valid reports whether m is a defined mode or empty.
func (m SelfTradeMode) Valid() bool {
	switch m {
	case "", ExpireMaker, ExpireTaker, ExpireBoth:
		return true
	}
	return false
}

// SelfTradePrevented is the reason code an adapter puts first in the Reason
// of an Update whose order the venue expired to stop it trading against an
// order of the same account or trade group (Binance's EXPIRED_IN_MATCH). Such
// an order did not fail: the engine's own two orders would have crossed, and
// the venue kept them apart. The venue's own text follows a colon.
const SelfTradePrevented = "self_trade_prevented"

// SelfTradePrevented reports whether the venue expired the order to prevent
// a self-trade.
func (u Update) SelfTradePrevented() bool {
	code, _, _ := strings.Cut(u.Reason, ":")
	return code == SelfTradePrevented
}

// TimeInForce is how long a limit order rests.
type TimeInForce string

// Times in force.
const (
	GoodTillCancel    TimeInForce = "gtc"
	ImmediateOrCancel TimeInForce = "ioc"
	FillOrKill        TimeInForce = "fok"
)

// Product says how a broker holds and margins the position created by an order
// (mapping to Kite's MIS, CNC and NRML). Empty leaves it unset for venues that
// do not distinguish products.
type Product string

// Order products.
const (
	// ProductIntraday is an intraday margin position squared off before close (Kite MIS).
	ProductIntraday Product = "intraday"
	// ProductDelivery is a cash-and-carry equity delivery order (Kite CNC).
	ProductDelivery Product = "delivery"
	// ProductCarry is an overnight derivative position carried past close (Kite NRML).
	ProductCarry Product = "carry"
)

// Valid reports whether p is a defined product or empty.
func (p Product) Valid() bool {
	switch p {
	case "", ProductIntraday, ProductDelivery, ProductCarry:
		return true
	}
	return false
}

// ClientID is an order's idempotency key, derived by the engine from the
// decision and leg that produced it.
type ClientID string

// Validate checks that id is 1 to 36 characters of letters, digits, '-' and
// '_', which every supported venue accepts as a client order ID.
func (id ClientID) Validate() error {
	if len(id) == 0 || len(id) > 36 {
		return fmt.Errorf("%w: client ID %q must be 1 to 36 characters", ErrInvalidRequest, string(id))
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return fmt.Errorf("%w: client ID %q may only use letters, digits, '-' and '_'", ErrInvalidRequest, string(id))
		}
	}
	return nil
}

// Request asks a venue to place one order.
type Request struct {
	ClientID   ClientID        `json:"client_id"`
	Instrument instrument.ID   `json:"instrument"`
	Side       Side            `json:"side"`
	Type       Type            `json:"type"`
	Size       decimal.Decimal `json:"size"`
	// Price is the limit price; it is zero for market orders.
	Price       decimal.Decimal `json:"price,omitzero"`
	TimeInForce TimeInForce     `json:"time_in_force,omitempty"`
	// PostOnly orders are refused rather than taking liquidity.
	PostOnly bool `json:"post_only,omitempty"`
	// ReduceOnly orders may only shrink an existing position.
	ReduceOnly bool `json:"reduce_only,omitempty"`
	// TriggerPrice is a trigger order's trigger (StopMarket,
	// TakeProfitMarket): the price at which the venue sends it as a market
	// order. It is zero for every other type.
	TriggerPrice decimal.Decimal `json:"trigger_price,omitzero"`
	// ExpireAt, when set, is a good-till-date: the venue cancels the order at
	// that time if it is still resting, so an order outlives neither the
	// engine's intent nor an outage by more than its horizon. Only a resting
	// order has one: a good-till-cancel limit order or a trigger order.
	// Venues bound it (Binance keeps whole seconds, wants it more than 600 s
	// ahead and has no post-only GTD; Deribit has no order expiry), and an
	// adapter refuses a request whose expiry it cannot honour rather than
	// send it without one.
	ExpireAt time.Time `json:"expire_at,omitzero"`
	// SelfTrade is the self-trade prevention mode; empty leaves it to the
	// adapter's configured default.
	SelfTrade SelfTradeMode `json:"self_trade,omitempty"`
	// Product is the broker product type (intraday, delivery, carry); empty
	// leaves it unset for venues that do not distinguish products.
	Product Product `json:"product,omitempty"`
}

// Triggers reports whether a trigger order fires at price: a stop buys when
// the price rises to its trigger or above and sells when it falls to its
// trigger or below; a take-profit does the opposite. A request that is not a
// trigger order never triggers. A price exactly at the trigger fires it, as
// at the venues (Binance: a SELL STOP_MARKET triggers when the latest price
// is <= stopPrice).
func (r Request) Triggers(price decimal.Decimal) bool {
	if !r.Type.Trigger() || !price.IsPositive() {
		return false
	}
	// A buy stop and a sell take-profit fire as the price rises.
	rising := (r.Type == StopMarket) == (r.Side == Buy)
	if rising {
		return price.GreaterThanOrEqual(r.TriggerPrice)
	}
	return price.LessThanOrEqual(r.TriggerPrice)
}

// Validate checks the request's shape and that its price and size are valid
// for spec, the instrument's terms in force when the order is sent.
func (r Request) Validate(spec instrument.Spec) error {
	if err := r.ClientID.Validate(); err != nil {
		return err
	}
	if r.Instrument != spec.ID {
		return fmt.Errorf("%w: request for %s checked against %s", ErrInvalidRequest, r.Instrument, spec.ID)
	}
	if r.Side != Buy && r.Side != Sell {
		return fmt.Errorf("%w: unknown side %q", ErrInvalidRequest, r.Side)
	}
	if !r.SelfTrade.Valid() {
		return fmt.Errorf("%w: unknown self-trade prevention mode %q", ErrInvalidRequest, r.SelfTrade)
	}
	if !r.Product.Valid() {
		return fmt.Errorf("%w: unknown product %q", ErrInvalidRequest, r.Product)
	}
	if !r.Type.Trigger() && !r.TriggerPrice.IsZero() {
		return fmt.Errorf("%w: a %s order has no trigger price", ErrInvalidRequest, r.Type)
	}
	if !r.ExpireAt.IsZero() && !r.Type.Trigger() && (r.Type != Limit || r.TimeInForce != GoodTillCancel) {
		return fmt.Errorf("%w: only a resting order can expire: a good-till-cancel limit order or a trigger order", ErrInvalidRequest)
	}
	switch r.Type {
	case Limit:
		switch r.TimeInForce {
		case GoodTillCancel:
		case ImmediateOrCancel, FillOrKill:
			if r.PostOnly {
				return fmt.Errorf("%w: a post-only order cannot be %s", ErrInvalidRequest, r.TimeInForce)
			}
		default:
			return fmt.Errorf("%w: limit order needs a time in force, got %q", ErrInvalidRequest, r.TimeInForce)
		}
		check := spec.CheckOrder
		if r.ReduceOnly {
			check = spec.CheckOrderReducing
		}
		if err := check(r.Price, r.Size); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
	case Market:
		if !r.Price.IsZero() || r.PostOnly || (r.TimeInForce != "" && r.TimeInForce != ImmediateOrCancel) {
			return fmt.Errorf("%w: a market order has no price, post-only flag or resting time in force", ErrInvalidRequest)
		}
		if err := spec.CheckQuantity(r.Size); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
		}
	case StopMarket, TakeProfitMarket:
		// It rests until triggered and then trades at market: no limit
		// price, no post-only, and no time in force but good-till-cancel.
		if !r.Price.IsZero() || r.PostOnly || (r.TimeInForce != "" && r.TimeInForce != GoodTillCancel) {
			return fmt.Errorf("%w: a %s order has a trigger price but no limit price, post-only flag or immediate time in force", ErrInvalidRequest, r.Type)
		}
		// The trigger is a price on the instrument's tick grid, and the
		// minimum notional is judged at it unless the order only reduces.
		check := spec.CheckOrder
		if r.ReduceOnly {
			check = spec.CheckOrderReducing
		}
		if err := check(r.TriggerPrice, r.Size); err != nil {
			return fmt.Errorf("%w: trigger: %w", ErrInvalidRequest, err)
		}
	default:
		return fmt.Errorf("%w: unknown order type %q", ErrInvalidRequest, r.Type)
	}
	return nil
}

// Status is an order's lifecycle state at the venue.
type Status string

// Order statuses.
const (
	Open            Status = "open"
	PartiallyFilled Status = "partially_filled"
	Filled          Status = "filled"
	Canceled        Status = "canceled"
	Rejected        Status = "rejected"
	Expired         Status = "expired"
)

// Terminal reports whether no further fills can happen.
func (s Status) Terminal() bool {
	return s == Filled || s == Canceled || s == Rejected || s == Expired
}

// Ack is the venue's immediate answer to a request or cancel. It never
// carries fills.
type Ack struct {
	ClientID     ClientID `json:"client_id"`
	VenueOrderID string   `json:"venue_order_id,omitempty"`
	Status       Status   `json:"status"`
	// Reason is the venue's own code or text when it refuses.
	Reason   string    `json:"reason,omitempty"`
	Received time.Time `json:"received_time"`
}

// Update is an order state change from the venue's execution stream.
type Update struct {
	ClientID     ClientID        `json:"client_id"`
	VenueOrderID string          `json:"venue_order_id"`
	Instrument   instrument.ID   `json:"instrument"`
	Status       Status          `json:"status"`
	Filled       decimal.Decimal `json:"filled"`
	Remaining    decimal.Decimal `json:"remaining"`
	Reason       string          `json:"reason,omitempty"`
	Exchange     time.Time       `json:"exchange_time"`
	Received     time.Time       `json:"received_time"`
}

// Liquidity says whether a fill added or removed liquidity.
type Liquidity string

// Liquidity roles.
const (
	Maker Liquidity = "maker"
	Taker Liquidity = "taker"
)

// FillKind says why a position changed. Most fills are trades; venues also
// close positions themselves.
type FillKind string

// Fill kinds. The empty kind is a trade.
const (
	TradeFill       FillKind = ""
	LiquidationFill FillKind = "liquidation"
	// SettlementFill closes a dated contract at its delivery price.
	SettlementFill FillKind = "settlement"
	// ExerciseFill closes an option at expiry, in or out of the money.
	ExerciseFill FillKind = "exercise"
	// ADLFill is auto-deleveraging: the venue closed part or all of a
	// position, usually a profitable one, against an account it liquidated
	// whose loss the insurance fund could not cover (Binance's
	// "adl_autoclose" orders). Unlike a LiquidationFill it says nothing
	// about this account's margin; it says a hedge may now be missing a leg.
	ADLFill FillKind = "adl"
)

// VenueForced reports whether the venue closed the position on its own
// initiative, outside any order the account sent and outside a dated
// contract's delivery: a liquidation or auto-deleveraging.
func (k FillKind) VenueForced() bool { return k == LiquidationFill || k == ADLFill }

// Fill is one execution of an order, as the venue reported it. Venue-
// initiated fills (liquidation, auto-deleveraging, settlement, exercise) have
// no ClientID and only ever reduce a position; Side is the side that reduces
// it.
//
// For a SettlementFill or ExerciseFill, Price is the delivery price of the
// underlying (for options, the settlement price S the payoff is computed
// from), not a premium. A venue's delivery is reported either as such a fill
// or as an account.CashFlow, never both, so it is never booked twice.
type Fill struct {
	Kind         FillKind `json:"kind,omitempty"`
	ClientID     ClientID `json:"client_id"`
	VenueOrderID string   `json:"venue_order_id"`
	// TradeID is the venue's execution ID; with the venue it identifies the
	// fill, so a replayed message is never booked twice.
	TradeID    string          `json:"trade_id"`
	Instrument instrument.ID   `json:"instrument"`
	Side       Side            `json:"side"`
	Price      decimal.Decimal `json:"price"`
	Size       decimal.Decimal `json:"size"`
	// Fee is what the venue charged; negative for a rebate.
	Fee       money.Amount `json:"fee"`
	Liquidity Liquidity    `json:"liquidity"`
	Exchange  time.Time    `json:"exchange_time"`
	Received  time.Time    `json:"received_time"`
}

// Event is one message from a venue's execution stream: exactly one of
// Update, Fill and CashFlow is set.
type Event struct {
	Update   *Update           `json:"update,omitempty"`
	Fill     *Fill             `json:"fill,omitempty"`
	CashFlow *account.CashFlow `json:"cash_flow,omitempty"`
}
