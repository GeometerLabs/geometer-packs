// From dedun/core/sim/reason.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"errors"
	"strings"

	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// Errors every Exchange method wraps, so callers can tell failures apart.
// They report misuse or bad reference data; a venue refusing an order is not
// an error but an Ack or Update with a Reason.
var (
	// ErrInvalidConfig is wrapped by every Config validation failure.
	ErrInvalidConfig = errors.New("sim: invalid config")
	// ErrTimeOrder is returned when a call names a time before the exchange's
	// clock. Nothing changes.
	ErrTimeOrder = errors.New("sim: time moved backwards")
	// ErrWrongVenue is returned for a market event from another venue.
	ErrWrongVenue = errors.New("sim: event is for another venue")
	// ErrClientIDConflict is returned when a client ID is reused with a
	// different request. The existing order is left alone and its Ack is
	// returned with the error.
	ErrClientIDConflict = errors.New("sim: client ID already used by a different request")
	// ErrUnknownInstrument is wrapped by Rules.Spec when the venue lists no
	// such instrument at that time.
	ErrUnknownInstrument = errors.New("sim: unknown instrument")
	// ErrNoPrice is returned when a position cannot be valued because no
	// price for it has been seen.
	ErrNoPrice = errors.New("sim: no price to value the position")
	// ErrNoDeliveryPrice is returned when an expiry cannot be settled
	// because neither a delivery price nor an index price is known.
	ErrNoDeliveryPrice = errors.New("sim: no delivery price at expiry")
	// ErrHalted is returned by every call after an earlier call failed
	// partway through. The exchange's state can no longer be trusted:
	// discard it.
	ErrHalted = errors.New("sim: exchange halted by an earlier error")
)

// Reason is the typed code a refusal, expiry or cancellation carries in
// Ack.Reason and Update.Reason. A reason that has detail (an order failing
// validation) is the code, a colon and the detail; ReasonOf returns the code.
type Reason string

// Reasons the exchange gives. The fill models contribute the last group.
const (
	ReasonInvalidRequest      Reason = "invalid_request"
	ReasonUnknownInstrument   Reason = "unknown_instrument"
	ReasonUnsupported         Reason = "unsupported_instrument"
	ReasonInstrumentExpired   Reason = "instrument_expired"
	ReasonQuantityNotPositive Reason = "quantity_not_positive"
	ReasonPriceNotPositive    Reason = "price_not_positive"
	ReasonOffTick             Reason = "off_tick"
	ReasonOffLotStep          Reason = "off_lot_step"
	ReasonBelowMinQuantity    Reason = "below_min_quantity"
	ReasonAboveMaxQuantity    Reason = "above_max_quantity"
	ReasonBelowMinNotional    Reason = "below_min_notional"
	ReasonReduceOnly          Reason = "reduce_only_would_increase"
	ReasonInsufficientMargin  Reason = "insufficient_margin"
	ReasonInsufficientBalance Reason = "insufficient_balance"
	ReasonNoUnderlyingPrice   Reason = "no_underlying_price"
	ReasonUnknownOrder        Reason = "unknown_order"
	ReasonNotOpen             Reason = "order_not_open"
	ReasonCancelPending       Reason = "cancel_pending"
	ReasonLiquidation         Reason = "liquidation"
	// ReasonWouldTrigger refuses a trigger order whose trigger the price has
	// already reached (Binance -2021).
	ReasonWouldTrigger Reason = "would_immediately_trigger"
	// ReasonGoodTillDate expires a resting order at its ExpireAt.
	ReasonGoodTillDate Reason = "good_till_date"

	// Indian market rules refusal and lifecycle reasons (see india.go).
	// ReasonUnsettledDeliveryT1 refuses selling cash equity delivery shares
	// before T+1 settlement completes.
	ReasonUnsettledDeliveryT1 Reason = "unsettled_delivery_t1"
	// ReasonIntradayCutoff refuses new opening ProductIntraday orders at or
	// after the broker's configured IST square-off cut-off.
	ReasonIntradayCutoff Reason = "intraday_cutoff"
	// ReasonIntradaySquareOff marks broker-initiated auto square-off fills and
	// resting intraday order cancellations at the cut-off time.
	ReasonIntradaySquareOff Reason = "intraday_squareoff"
	// ReasonPriceBandCircuit refuses limit orders priced outside the day's
	// exchange circuit price band [Lower, Upper].
	ReasonPriceBandCircuit Reason = "price_band_circuit"
	// ReasonInvalidTickSize refuses limit or stop prices not aligned to the
	// instrument's TickRule under Indian market rules.
	ReasonInvalidTickSize Reason = "invalid_tick_size"

	ReasonPostOnlyWouldCross Reason = fill.ReasonPostOnlyWouldCross
	ReasonNoMarketData       Reason = fill.ReasonNoMarketData
	ReasonNoLiquidity        Reason = fill.ReasonNoLiquidity
	ReasonImmediateUnfilled  Reason = fill.ReasonImmediateUnfilled
	ReasonFillOrKillUnfilled Reason = fill.ReasonFillOrKillUnfilled
)

// ReasonOf returns the reason code in a Reason string, dropping any detail
// after the colon.
func ReasonOf(s string) Reason {
	code, _, _ := strings.Cut(s, ":")
	return Reason(code)
}

// withDetail returns the reason followed by detail.
func (r Reason) withDetail(detail string) string {
	if detail == "" {
		return string(r)
	}
	return string(r) + ": " + detail
}

// effectiveTIF is the time in force an order actually has: market orders, and
// trigger orders once fired, are immediate-or-cancel whatever they say.
func effectiveTIF(req order.Request) order.TimeInForce {
	if req.Type == order.Market || req.Type.Trigger() {
		return order.ImmediateOrCancel
	}
	return req.TimeInForce
}
