// From dedun/core/risk/doc.go, 5 Dec 2026; changes: module path renamed; documented Geometer Markets retail checks, core/optrisk integration, and RetailLimits format.

// Package risk is Dedun's risk gate and kill switch: the pure decision logic
// that stands between a strategy's intent and a venue, identical in backtest,
// shadow, paper and live trading.
//
// Two laws shape it.
//
// Risk lives in the type system. The order manager accepts only an Approved,
// whose fields are unexported and which only Gate.Check returns. Sending an
// order without asking the gate does not compile, and an Approved cannot be
// built, edited or decoded from data. The order manager submits
// Approved.Request() and nothing else.
//
// Fail flat. Stale data, clock skew, a disconnect, a reconciliation break and
// the crisis regime stop new risk. Hard limits flatten positions. Nothing
// latched lifts without a named human.
//
// # Invariants
//
//   - The package is pure and deterministic. A Gate reads no clock, store or
//     network, keeps no counters and never changes; time and state come in as
//     arguments. The same order and State always give the same decision, with
//     the same decision ID.
//   - Limits are data (Config): the plan's starting values, overrides per
//     venue, account and strategy, strict JSON decoding, and a version carried
//     on every Approved. Limits the plan does not number have no default; an
//     unset one refuses new risk (CodeLimitNotConfigured) rather than meaning
//     zero or unlimited.
//   - Every refusal is typed (Refusal): a code from a closed set, the layer,
//     the limit's name, its value in force, the observed value and a message.
//   - Comparisons are exact and inclusive: a value exactly on a limit passes.
//     Nothing is divided to compare; ratios are cross-multiplied.
//   - Amounts are decimals in one reporting asset, converted from an
//     instrument's quote asset by an explicit State.QuoteRate. Nothing
//     converts silently, and a non-positive equity, allocation, high-water
//     mark or mark price refuses rather than passes.
//
// # What the gate checks, in order
//
// Check returns the first refusal below; CheckAll returns all of them in the
// same order. The first two are preconditions: when either fails, its
// refusals are the whole answer, since the later checks would read
// meaningless inputs.
//
//  1. state_invalid            the State is incomplete or inconsistent
//  2. request_invalid          order.Request.Validate against the spec
//  3. kill_*                   the kill-switch mode refuses the order
//  4. reduce_only_violation    flagged reduce-only but does not reduce
//  5. disconnected             state layer: the venue connection is down
//  6. reconciliation_break     any break
//  7. unknown_outcome          unresolved unknown-outcome order on the account
//  8. data_stale               market data older than state.max_data_age
//  9. clock_skew               offset above state.max_clock_skew
//  10. regime_crisis           crisis regime
//  11. mark_divergence         the mark is far from its independent references
//  12. product_not_allowed     order layer: product off order.allowed_products
//  13. order_quantity_cap      order quantity above order.max_quantity
//  14. order_notional_cap
//  15. price_band              Fair price band / unprotected market refusal
//  16. price_collar
//  17. order_rate
//  18. orders_per_intent       more orders sent per intent than the ratio
//  19. open_orders
//  20. charges_share           estimated charges above order.max_charges_share
//  21. segment_not_allowed     instrument layer: segment off allowlist
//  22. symbol_not_allowed      instrument/symbol off allowlist
//  23. position_size
//  24. liquidity_share
//  25. book_depth              order or position too large for the book
//  26. depth_floor             the book is thin against the day's volume
//  27. option_worst_case       core/optrisk defined-risk policy & rupee budget
//  28. option_undefined_risk   option structures
//  29. option_max_loss_budget
//  30. strategy_daily_loss     strategy layer
//  31. strategy_drawdown
//  32. strategy_losing_streak
//  33. strategy_gross_exposure
//  34. account_daily_loss      account layer (fractional or absolute amount)
//  35. daily_trade_count       today's opening trade cap
//  36. losing_streak_cooloff   account losing-streak cool-off brake
//  37. post_loss_pause         account post-loss pause brake
//  38. account_margin_use
//  39. account_gross_leverage
//  40. account_drawdown_cushion gross exposure above what the cushion leaves
//  41. account_net_leverage
//  42. venue_capital_share     venue layer: the venue's share of the fund
//
// The order puts what makes every other number untrustworthy first: a bad
// State, a kill switch, then the state layer, because a collar against a stale
// mark means nothing. limit_not_configured appears in place of the check whose
// limit is unset. Checks 10, 11, 15, 19, 20, 31 and 33 to 35 are controls of
// ADR 0019 and are off until their limits are set; the venue check measures
// the fund-wide share since then.
//
// Two more codes come from other entry points: emergency_ineligible from
// CheckEmergency (below) and cancel_rate from CheckCancel, which rate-limits
// the cancels a caller asks about.
//
// # New risk and risk-reducing orders
//
// An order is risk-reducing when it only reduces the strategy's position: its
// side opposes the position, its size is at most |position| less the size of
// orders already claiming it (State.Orders.RestingReduceQty), and it does not
// grow the account's absolute position in the instrument either. The last
// condition matters because the account checks are skipped for reducing
// orders: a strategy long 1 in an account short 2 cannot get "flatter" by
// selling, so that sale is new risk. An order that flips the position through
// zero, or is larger than what is left to reduce, opens risk. For an option
// with a known structure it must also leave the structure no riskier
// (NoMoreExposure): closing the long leg of a spread leaves the short leg
// naked.
//
// A risk-reducing order is exempt from checks 5 to 11 (the state layer), 16
// (open orders), 17 to 36 (instrument, option, strategy, account and venue
// layers) and from every kill mode except Halted, so the desk can always get
// flatter. It is still judged by 1 and 2 (valid state and request), 3 for
// Halted only, 4, and the order-layer sanity checks 12 (notional cap), 13
// (price collar), 14 (rate) and 15 (orders per intent). An order-layer limit
// that is unset is skipped for a reducing order and refused for an opening
// one. A market order has no price, so the collar does not apply to it.
//
// Orders flagged reduce-only that do not reduce are refused (check 4) rather
// than trusted: the flag is the caller's claim and the gate verifies it.
//
// # The emergency lane
//
// CheckEmergency is a second entry point for orders that only cut exposure
// (T2). It skips the preconditions that can block an exit (a missing mark, an
// unpriced book), judges with a wider collar and a rate budget of its own
// (order.emergency), and admits only an order that provably shrinks a
// position on the venue that holds it: reducing the strategy's position,
// opposing the account's without flipping it, and flagged reduce-only (a
// sale, on spot) so the venue enforces it too. Halted still refuses it. Its
// approvals say so (Approved.Emergency). The kill switch's Flatten orders
// use it, and with order.emergency set Plan prices them to sweep the book
// to the collar's edge. See emergency.go.
//
// # Provenance
//
// Gate.WithProvenance stamps every approval with the build and configuration
// hash that admitted it, and Verify refuses an approval from another build.
//
// # Options
//
// An order that opens or grows an option position must fit the strategy's
// option risk budget (strategy.option_max_loss, a share of the allocation) by
// its maximum loss. For a long option that is the premium, at the limit
// price or the mark. A short option needs a defined-risk structure supplied in
// State.Structure with its maximum loss; without one it is refused as
// option_undefined_risk. The gate never infers cover. StructureBounds
// computes a structure's loss for single-expiry linear structures so callers
// can fill State.Structure.
//
// # The kill switch
//
// Switch is a state machine of holds per scope (global, venue, strategy,
// instrument). Each hold maps a cause to a Mode and says what clears it. A
// scope's mode is its strictest hold, and the mode for an order is the
// strictest of its global, venue, strategy and instrument scopes
// (Switch.EffectiveFor). See Switch for the
// transition table and Mode for what each mode allows. Plan turns a mode
// into the cancels and flattening orders it requires.
package risk
