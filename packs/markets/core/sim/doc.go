// From dedun/core/sim/doc.go, 5 Dec 2026; changes: module path renamed.

// Package sim is Dedun's simulated exchange: the venue side of a backtest and
// of shadow mode. It accepts order requests, works them against replayed or
// live market events, and emits what a real venue's execution stream would:
// acknowledgements, order updates, fills, funding and settlement cash flows,
// and liquidations. It keeps the venue's own statements of balances and
// positions. Dedun's books (core/ledger, core/portfolio) are separate and
// reconcile against those statements exactly as against a real exchange.
//
// An Exchange simulates one venue. Wire it with New(Config), feed it the
// venue's market events with OnMarket in marketdata.Compare order, send it
// requests with Submit, Cancel and CancelAll, and read its statements with
// Balances, Positions and OpenOrders. In shadow mode it sits behind the
// adapters' Execution and Account ports; the shapes match (Submit and Cancel
// return an order.Ack, OpenOrders returns order.Updates, Balances and
// Positions return account statements).
//
// # Invariants
//
//   - The exchange is the source of truth. P&L comes from the fills and cash
//     flows it emits, never from an expected edge; every balance change is
//     explained by an emitted event (see "Accounting").
//   - It is deterministic and pure: same inputs, same outputs, byte for
//     byte. Time comes only from events and from the times callers pass; no
//     clock, no randomness, no goroutines, no package-level mutable state.
//     Every walk over orders, positions, pools and funding state is in sorted
//     order.
//   - Calls that fail before changing anything (a time in the past, an event
//     for another venue, a malformed event, a client ID reused for a
//     different request) return a typed error and leave the exchange usable.
//     An error from deeper in processing (missing reference data for an open
//     position, no delivery price at expiry) halts the exchange: every later
//     call returns ErrHalted, because its state can no longer be trusted.
//   - A venue refusing an order is not an error. It is an Ack or Update with
//     a typed Reason (ReasonOf extracts the code).
//
// # Time and events
//
// OnMarket advances the exchange to the event's AvailableAt time. Before it
// applies the event it processes, in time order, everything due: requests
// that reached the matching engine (after Latency.Submit), continuous funding
// settlements and expiries strictly before the event, and the funding accrual
// of the interval just ended. Each item is handled once whatever the call
// boundaries (settlement by a per-instrument cursor, expiry by a done flag,
// requests by leaving the queue), so Advance followed by OnMarket never
// settles twice. Then it applies the event to the market view and the fill
// model, pays settled periodic funding, matches working orders, and checks
// margin.
//
// Every emitted event carries Exchange, the simulated time it happened, and
// Received, Exchange plus Latency.Report. Events from scheduled processing
// (settlements, expiries) are stamped with their scheduled time, requests
// with their arrival time, and everything else with the time of the call or
// event; emitted Exchange times never decrease. A consumer that models the
// round trip should deliver an event at its Received time.
//
// Latency is fixed by default. With Latency.Model (LatencyModel) every
// request also pays a seeded feed and order delay drawn from a distribution,
// and every emitted event a response delay; draws are counter-based, so a
// run is a pure function of its inputs and the seed, and requests still
// reach the engine in the order they were sent. CalibrateLatency fits the
// distributions from delays measured in paper or live trading.
//
// Requests reach the matching engine after Latency.Submit and are processed
// in the order they were sent. Submit's static checks (tick, lot, minimum
// notional, instrument listed and not expired, idempotency) are immediate;
// the engine's checks (post-only, reduce-only, initial margin) and matching
// happen at arrival. With no submit latency that is inside the call and the
// Ack carries any refusal; with latency the Ack only says the request was
// accepted for processing and a later refusal is an Update with status
// Rejected. See Submit.
//
// # Accounting
//
// The wallet balance of an asset (Balance.Total) moves only with:
//
//   - spot trades, which move the base and quote balances of the spot wallet;
//   - realised P&L, booked when a fill closes part of a perpetual or future
//     position, measured against its exact average entry price (harmonic
//     for inverse contracts) and rounded once per fill to the asset's ledger
//     precision;
//   - option premium, paid or received at the trade;
//   - fees: Fill.Fee, positive when charged and negative for a rebate, from
//     costs.TradeFee (which is negative for a cost; the exchange negates it)
//     in the settle asset;
//   - the cash flows it emits: funding, delivery fees (kind fee), and the
//     insurance credit after a liquidation shortfall (kind settlement, ID
//     starting "insurance:").
//
// So for every asset, the sum of its wallets = starting balances + spot
// amounts + realised P&L (rebuilt from the fills) + option premiums − fees +
// cash flows, exactly. The property
// test rebuilds P&L independently from the event stream to prove it.
//
// order.Fill carries no realised P&L, so a reconciler that wants the venue's
// P&L must recompute it from the fills and entry prices, as core/portfolio
// does.
//
// # Venue-initiated fills
//
// Following the conventions on order.Fill:
//   - A liquidation is a Fill of kind LiquidationFill at the price it closed
//     at (the mark), on the side that reduces the position, with no ClientID.
//   - A delivery is reported only as a SettlementFill (futures) or
//     ExerciseFill (options, in or out of the money) at the underlying's
//     delivery price, on the side that reduces the position, with no ClientID
//     and zero Fee. No account.CashFlow of kind settlement carries a
//     delivery, so it cannot be booked twice; a delivery fee is a CashFlow of
//     kind fee.
//   - CashFlow of kind settlement is used only for the insurance credit.
//     Deribit's daily session settlement of unrealised P&L is not modelled:
//     P&L joins the wallet when a position closes. Equity is identical either
//     way.
//
// # Trigger orders, expiry and auto-deleveraging
//
// Stop-market and take-profit-market orders (order.StopMarket,
// order.TakeProfitMarket) rest outside the matching engine until a mark, a
// trade or a bar's range reaches their trigger, then are worked as market
// orders by the fill model; a resting order with ExpireAt is expired at that
// instant. Both are documented in triggers.go: they let a strategy's
// protective orders run identically in a backtest and in shadow.
// Auto-deleveraging never happens on its own; Deleverage injects it (an
// ADLFill at a given price, or at the mark), for replays and drills of a
// hedge losing a leg, and a stress shock schedules it. Both close the
// position the one same way (autoDeleverage in deleverage.go), and
// Deleveraged records both.
//
// # Fill models, funding, margin and settlement
//
// The fill models (subpackage fill: NextBar, AtTouch, BookWalk) decide when
// and at what price orders execute; each documents its rules and biases.
// BookWalk's cancel-ahead assumption is configurable (fill.QueueModel) and
// can be fitted to observed passive fills (fill.CalibrateQueue), and
// fill.OptionSpread wraps any model to charge option takers the observed
// half-spread under a stress factor.
// Funding is documented on fundingState, margin and liquidation in
// margin_engine.go, expiry and settlement in settlement.go.
//
// # Spot and wallets
//
// Spot trades move two assets in the spot wallet and carry no margin: see
// the model on spotNeed in spot.go. A venue account has a derivatives wallet
// (one balance per settle asset, the margin pools' collateral) and a spot
// wallet; they are separate by default, as on Binance, and one wallet with
// Config.SharedWallet, as on Deribit. See the wallet model in wallets.go.
// Balances sums the wallets per asset, because that is what a statement and
// the books that reconcile against it can express; Wallets gives the detail,
// and Transfer moves funds between the two. Spot holdings are balances only,
// never positions.
//
// # Limits
//
// There is no auto-deleveraging in normal running, only the injected kinds:
// a stress shock (Config.Shocks, below) or a Deleverage call. There is no
// insurance fund beyond Shortfall, no tiered margin, no portfolio margin, no
// order amendment, no exchange rate limits and no maintenance windows. There
// is no self-trade handling: one account's orders never meet each other,
// since the fill models match them against market data, not against each
// other, so Request.SelfTrade is accepted and has no effect. Spot has no
// margin trading or borrowing. Status events (gaps, stale feeds) are
// ignored. All margin terms are configuration and the defaults in
// AssumedMargin are ASSUMED, not sourced.
//
// # Stress shocks
//
// Config.Shocks imposes venue events at set times, for stress replays only
// (inject.go): auto-deleveraging, which closes a fraction of every position
// in profit at its mark with no fee, as Deleverage does, and reports it as
// an ADLFill (as the Binance adapter reports the venue's "adl_autoclose"
// fills), and trading halts, during which orders are
// refused with ReasonVenueHalted and resting orders do not match. A shock
// takes effect at the first market event at or after its time. Deleveraged
// and HaltRefusals report what they did. Validation runs never configure a
// shock.
package sim
