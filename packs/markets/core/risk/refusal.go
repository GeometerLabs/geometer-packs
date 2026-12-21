// From dedun/core/risk/refusal.go, 5 Dec 2026; changes: module path renamed; removed peg, liquidation-distance, margin-mode, and collateral refusal codes; added Geometer Markets retail and Fair-derived refusal codes.

package risk

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Code identifies why the gate refused an order. The set is closed and the
// strings are stable: codes are part of the wire contract, stored with
// decisions and shown on dashboards. Add a code; never rename one.
type Code string

// Refusal codes, in the order the gate evaluates them (see the package documentation).
const (
	// CodeStateInvalid: the State the caller assembled is incomplete or
	// inconsistent (a missing price, a non-positive equity, an unknown mode).
	// The gate never guesses a missing input.
	CodeStateInvalid Code = "state_invalid"
	// CodeRequestInvalid: the order fails order.Request.Validate against the
	// instrument's spec in force.
	CodeRequestInvalid Code = "request_invalid"

	// Kill switch: the effective mode for the order's venue and strategy.
	CodeKillNoNewRisk Code = "kill_no_new_risk"
	CodeKillCancelAll Code = "kill_cancel_all"
	CodeKillFlatten   Code = "kill_flatten"
	CodeKillHalted    Code = "kill_halted"

	// CodeReduceOnlyViolation: the order is flagged reduce-only but would not
	// reduce the strategy's position.
	CodeReduceOnlyViolation Code = "reduce_only_violation"
	// CodeEmergencyIneligible: the order asked the emergency lane
	// (Gate.CheckEmergency) but does not provably shrink a position on the
	// venue that holds it.
	CodeEmergencyIneligible Code = "emergency_ineligible"

	// State layer: no new risk while the world cannot be trusted.
	CodeDisconnected        Code = "disconnected"
	CodeReconciliationBreak Code = "reconciliation_break"
	// CodeUnknownOutcome: the account has an unresolved order whose broker
	// outcome is unknown; new risk stops and reduce-only orders must reduce
	// exposure across both filled and unfilled branches (ADR 002 §5.4).
	CodeUnknownOutcome Code = "unknown_outcome"
	CodeDataStale      Code = "data_stale"
	CodeClockSkew      Code = "clock_skew"
	CodeRegimeCrisis   Code = "regime_crisis"
	// CodeMarkDivergence: the venue's mark is further from its independent
	// references than state.max_mark_divergence_bps.
	CodeMarkDivergence Code = "mark_divergence"

	// Order layer.
	// CodeProductNotAllowed: the order's product is not on order.allowed_products.
	CodeProductNotAllowed Code = "product_not_allowed"
	// CodeOrderQuantityCap: the order's quantity exceeds order.max_quantity.
	CodeOrderQuantityCap Code = "order_quantity_cap"
	CodeOrderNotionalCap Code = "order_notional_cap"
	// CodePriceBand: Fair's validatePriceBands rule — the limit price sits
	// outside the configured percentage/minimum band around the reference price,
	// or an unprotected market order was sent when reject_unprotected_market is set.
	CodePriceBand   Code = "price_band"
	CodePriceCollar Code = "price_collar"
	CodeOrderRate   Code = "order_rate"
	// CodeOrdersPerIntent: more orders were sent per intent received than
	// order.intent_ratio allows.
	CodeOrdersPerIntent Code = "orders_per_intent"
	CodeOpenOrders      Code = "open_orders"
	// CodeChargesShare: estimated transaction charges exceed
	// order.max_charges_share of expected move or order notional.
	CodeChargesShare Code = "charges_share"

	// Instrument layer.
	// CodeSegmentNotAllowed: the instrument's exchange segment is not on
	// instrument.allowed_segments.
	CodeSegmentNotAllowed Code = "segment_not_allowed"
	// CodeSymbolNotAllowed: the instrument/symbol is not on
	// instrument.allowed_symbols.
	CodeSymbolNotAllowed Code = "symbol_not_allowed"
	CodePositionSize     Code = "position_size"
	CodeLiquidityShare   Code = "liquidity_share"
	// CodeBookDepth: the order, or the position it leaves, is too large for
	// the displayed book, or no fresh book is known.
	CodeBookDepth Code = "book_depth"
	// CodeDepthFloor: the book is thin against the day's volume.
	CodeDepthFloor Code = "depth_floor"

	// Option structures.
	// CodeOptionWorstCase: core/optrisk policy or worst-case loss budget
	// refused an option order (unbounded/naked short or over rupee budget).
	CodeOptionWorstCase     Code = "option_worst_case"
	CodeOptionUndefinedRisk Code = "option_undefined_risk"
	CodeOptionMaxLoss       Code = "option_max_loss_budget"

	// Strategy layer.
	CodeStrategyDailyLoss     Code = "strategy_daily_loss"
	CodeStrategyDrawdown      Code = "strategy_drawdown"
	CodeStrategyLosingStreak  Code = "strategy_losing_streak"
	CodeStrategyGrossExposure Code = "strategy_gross_exposure"

	// Account layer.
	CodeAccountDailyLoss Code = "account_daily_loss"
	// CodeDailyTradeCount: today's trade count reached account.max_daily_trades.
	CodeDailyTradeCount Code = "daily_trade_count"
	// CodeLosingStreakCooloff: account-level losing streak cool-off is active
	// (Fair guard_brakes.go streak_cooloff).
	CodeLosingStreakCooloff Code = "losing_streak_cooloff"
	// CodePostLossPause: account-level post-loss pause is active after a
	// losing trade (Fair guard_brakes.go post_loss_pause).
	CodePostLossPause        Code = "post_loss_pause"
	CodeAccountMarginUse     Code = "account_margin_use"
	CodeAccountGrossLeverage Code = "account_gross_leverage"
	// CodeAccountDrawdownCushion: gross exposure above the cap the account's
	// drawdown cushion leaves (account.drawdown_cushion).
	CodeAccountDrawdownCushion Code = "account_drawdown_cushion"
	CodeAccountNetLeverage     Code = "account_net_leverage"

	// Venue layer.
	CodeVenueCapital Code = "venue_capital_share"

	// CodeCancelRate: more cancels in the window than order.cancel_rate
	// allows (Gate.CheckCancel).
	CodeCancelRate Code = "cancel_rate"

	// CodeLimitNotConfigured: a limit the order needs has no value in the
	// resolved configuration. Limits without a plan default are required per
	// scope, and a missing one refuses new risk rather than defaulting.
	CodeLimitNotConfigured Code = "limit_not_configured"
)

// Codes returns every refusal code, in evaluation order. It is a function,
// not a variable, so no package-level state can be changed.
func Codes() []Code {
	return []Code{
		CodeStateInvalid, CodeRequestInvalid,
		CodeKillHalted, CodeKillFlatten, CodeKillCancelAll, CodeKillNoNewRisk,
		CodeReduceOnlyViolation, CodeEmergencyIneligible,
		CodeDisconnected, CodeReconciliationBreak, CodeUnknownOutcome, CodeDataStale, CodeClockSkew, CodeRegimeCrisis,
		CodeMarkDivergence,
		CodeProductNotAllowed, CodeOrderQuantityCap, CodeOrderNotionalCap, CodePriceBand, CodePriceCollar, CodeOrderRate, CodeOrdersPerIntent, CodeOpenOrders, CodeChargesShare,
		CodeSegmentNotAllowed, CodeSymbolNotAllowed, CodePositionSize, CodeLiquidityShare, CodeBookDepth, CodeDepthFloor,
		CodeOptionWorstCase, CodeOptionUndefinedRisk, CodeOptionMaxLoss,
		CodeStrategyDailyLoss, CodeStrategyDrawdown, CodeStrategyLosingStreak, CodeStrategyGrossExposure,
		CodeAccountDailyLoss, CodeDailyTradeCount, CodeLosingStreakCooloff, CodePostLossPause, CodeAccountMarginUse,
		CodeAccountGrossLeverage, CodeAccountDrawdownCushion, CodeAccountNetLeverage,
		CodeVenueCapital,
		CodeCancelRate,
		CodeLimitNotConfigured,
	}
}

// Layer is the level of the risk hierarchy a refusal belongs to.
type Layer string

// Layers.
const (
	LayerInput      Layer = "input"
	LayerKill       Layer = "kill_switch"
	LayerState      Layer = "state"
	LayerOrder      Layer = "order"
	LayerInstrument Layer = "instrument"
	LayerStrategy   Layer = "strategy"
	LayerAccount    Layer = "account"
	LayerVenue      Layer = "venue"
)

// Op is the comparison the observed value failed to satisfy: the requirement
// reads "observed Op threshold". Words, not symbols, so they survive JSON.
type Op string

// Comparison operators.
const (
	OpAtMost  Op = "at_most"  // observed <= threshold
	OpAtLeast Op = "at_least" // observed >= threshold
)

// Unit says what Threshold and Observed count.
type Unit string

// Units.
const (
	// UnitReporting is an amount in the configured reporting asset.
	UnitReporting Unit = "reporting"
	// UnitQuantity is a size in the instrument's quantity unit.
	UnitQuantity Unit = "quantity"
	// UnitRatio is a dimensionless fraction or multiple (0.02 is 2%).
	UnitRatio Unit = "ratio"
	// UnitBPS is basis points.
	UnitBPS Unit = "bps"
	// UnitCount is a number of orders or losses.
	UnitCount Unit = "count"
	// UnitMillis is a duration in milliseconds.
	UnitMillis Unit = "ms"
	// UnitPrice is a price distance in the instrument's quote currency.
	UnitPrice Unit = "price"
)

// Refusal is a typed reason an order was not approved. It is never a bare
// bool or string: Code is the stable machine-readable reason, Limit names the
// configured limit that applied, and Threshold and Observed are the limit's
// value in force and what the gate saw, so a dashboard can show "3.4% against
// a limit of 3%" without parsing Message.
type Refusal struct {
	Code  Code  `json:"code"`
	Layer Layer `json:"layer"`
	// Limit is the configuration key of the limit, such as
	// "order.price_collar_bps", or the State field for CodeStateInvalid.
	Limit string `json:"limit"`
	// Op, Threshold, Observed and Unit state the requirement "observed Op
	// threshold" that was not met. They are zero for refusals that are not
	// numeric comparisons (a kill-switch mode, a reconciliation break).
	Op        Op              `json:"op,omitempty"`
	Threshold decimal.Decimal `json:"threshold,omitzero"`
	Observed  decimal.Decimal `json:"observed,omitzero"`
	Unit      Unit            `json:"unit,omitempty"`
	// Detail carries a categorical observation such as the kill mode, the
	// regime or the first validation problem.
	Detail  string `json:"detail,omitempty"`
	Message string `json:"message"`
}

// Error makes a Refusal usable where an error is expected.
func (r Refusal) Error() string { return fmt.Sprintf("risk: %s: %s", r.Code, r.Message) }

// refuse builds a numeric refusal.
func refuse(code Code, layer Layer, limit string, op Op, threshold, observed decimal.Decimal, unit Unit, format string, args ...any) *Refusal {
	return &Refusal{
		Code: code, Layer: layer, Limit: limit, Op: op, Threshold: threshold, Observed: observed, Unit: unit,
		Message: fmt.Sprintf(format, args...),
	}
}

// refuseDetail builds a categorical refusal.
func refuseDetail(code Code, layer Layer, limit, detail, format string, args ...any) *Refusal {
	return &Refusal{Code: code, Layer: layer, Limit: limit, Detail: detail, Message: fmt.Sprintf(format, args...)}
}

// notConfigured is the refusal for a limit the resolved configuration lacks.
func notConfigured(layer Layer, limit string) *Refusal {
	return refuseDetail(CodeLimitNotConfigured, layer, limit, limit,
		"limit %s is not configured for this venue, strategy and account", limit)
}
