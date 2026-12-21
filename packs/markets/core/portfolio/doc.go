// From dedun/core/portfolio/doc.go, 5 Dec 2026; changes: module path renamed.

// Package portfolio is Dedun's book: the positions and cash that backtest,
// shadow, paper and live trading all keep in the same way, backed by a
// core/ledger journal. P&L comes from the fills a venue reports, never from
// expected edge, and the reconciler compares the book with the venue's
// statements.
//
// Invariants:
//   - The ledger is the source of truth for money. Cash, fees, funding and
//     realised P&L are read from journal balances; the book keeps only what
//     the journal cannot hold, each instrument's signed size and average
//     entry price. Every applied fill and cash flow is exactly one balanced
//     journal entry, so the books balance per asset by construction.
//   - Applying is idempotent and atomic. A fill is keyed by instrument and
//     venue trade ID, a cash flow by venue, kind, instrument and flow ID. The
//     same message again is a no-op; the same key with different content is
//     ledger.ErrConflict and changes nothing. Any error leaves the book as it
//     was.
//   - Sizes are signed (positive long) and in the instrument's quantity unit.
//     The book is net-mode: one position per instrument. Increasing,
//     reducing, closing and flipping through zero are all handled, and a
//     flip books the closing and opening parts of one fill together.
//   - Average entry is what the venue reports. Linear instruments and options
//     use the volume-weighted price; inverse perpetuals and futures use the
//     harmonic mean, total face value divided by the sum of face value over
//     price. Each update is one exact division rounded to AvgEntryPlaces
//     (24) places, to nearest even, so the average never accumulates
//     binary-float or coarse-rounding drift. Money is rounded once, when it is
//     posted, to the venue's ledger precision for the asset (see
//     LedgerRounding).
//   - Realised P&L on the reducing part of a fill comes from
//     instrument.Spec.PnL, so linear and inverse maths live in one place.
//     Total P&L (realised plus unrealised at any mark) is independent of
//     fill order and equals the P&L of the full fill history computed
//     directly, up to the ledger rounding of each realisation.
//   - Valuation never converts silently. Equity needs an explicit price for
//     every non-reporting asset that holds a balance or a result, and an
//     explicit mark for every open derivative or option; a missing one is an
//     error, never a 1:1 or a stale value.
//   - Reconciliation is exact. Positions compare exactly, balances within a
//     caller-supplied tolerance, and any difference is a typed Break. The
//     caller treats any break as "no new risk".
//   - The book is deterministic: no clock, no randomness, sorted iteration.
//     It is not safe for concurrent use; the runtime is single-threaded.
//
// # Sign conventions at the boundaries
//
//   - order.Fill.Fee: positive is charged, negative is a rebate.
//   - costs.TradeFee: signed from the account's view, so negative is a cost.
//     It is the opposite of order.Fill.Fee. Pass a fill's Fee exactly as the
//     venue reported it and negate costs.TradeFee when a simulated venue
//     builds a fill from it.
//   - account.CashFlow.Amount: positive is into the account, so a fee flow
//     charged to the account is negative.
//   - Ledger postings: positive debits, negative credits. Result accounts are
//     credit-normal when they profit, so the book exposes profit-positive
//     accessors (Realized, Funding, Fees) and callers never read result
//     account balances raw.
//
// # How each message posts
//
// The legs of a fill, with p the fill price and the closed part of the old
// position measured against its average entry:
//
//	Spot trade          cash base +/- size, cash quote -/+ notional;
//	                    realised P&L on the closed part to pnl/realized;
//	                    inventory takes the other side of every leg.
//	Derivative trade    no cash when opening; P&L on the closed part to cash
//	                    in the settle asset against pnl/realized.
//	Option trade        premium to cash at trade time (buyer pays) against
//	                    inventory; P&L on the closed part against pnl/realized.
//	Liquidation         as a trade, but P&L goes to the liquidation account.
//	Auto-deleveraging   as a trade, P&L to pnl/realized (the position's own
//	                    P&L at the venue's price), entry kind liquidation.
//	Settlement          a dated future closes at the fill price, P&L to the
//	                    settlement account.
//	Option settlement   see Book.ApplyFill: cash is the option's payoff at
//	and exercise        the settlement price, P&L is payoff less premium cost.
//	                    Physical delivery is refused, not booked as cash.
//	Fee on any fill     fees/<venue> +fee, cash/<venue>/<fee asset> -fee, in
//	                    the asset the venue charged.
//	Shortfall memo      with an arrival price (Context.Arrival), a trade
//	                    fill also posts shortfall/<venue>/<instrument>
//	                    +shortfall against shortfall-contra -shortfall: no
//	                    cash or P&L moves (see ApplyFillAt).
//	Funding             cash +amount, funding -amount.
//	Settlement flow     cash +amount, settlement -amount; an open perpetual or
//	                    future's entry price resets so the amount is not
//	                    realised again.
//	Fee flow            cash +amount, fees -amount.
//	Transfer            cash +amount, capital -amount.
//	Interest            cash +amount, interest -amount.
package portfolio
