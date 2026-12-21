// From dedun/core/ledger/doc.go, 5 Dec 2026; changes: module path renamed.

// Package ledger is Dedun's own double-entry journal. Backtest, shadow, paper
// and live trading all book into it the same way, and the reconciler compares
// its balances with the venue's statements.
//
// Invariants:
//   - An Entry balances: for every asset, its postings sum to exactly zero.
//     Append rejects an entry that does not, so the journal's trial balance
//     nets to zero per asset at all times. Assets never net against each
//     other; a trade in two assets therefore posts to a contra account such
//     as inventory (see AccountKind).
//   - Entries are append-only and idempotent. An entry's ID is its
//     idempotency key: appending an identical entry again is a no-op, and
//     appending a different entry under a used ID is ErrConflict. A replayed
//     venue message is never booked twice, and a conflicting one is never
//     silently accepted.
//   - Accounts are typed values with one canonical string form, not free
//     strings: "cash/binance/USDT", "pnl/realized/deribit/<instrument ID>".
//     ParseAccount and Account.String round-trip, and an account that does
//     not validate is rejected before it can reach a balance.
//   - Postings are signed changes to an account's balance, positive for a
//     debit and negative for a credit. Accounts that record results (P&L,
//     fees, funding, interest, capital) are therefore credit-normal or
//     debit-normal depending on the side they are usually on: a realised
//     profit appears as a negative balance on its P&L account. Consumers that
//     report results should negate for presentation; core/portfolio does.
//   - Amounts are exact (see core/decimal). The journal never rounds: callers
//     round money once, to the venue's ledger precision, before posting.
//   - Every read is deterministic. Entries come back in append order, and
//     balances, trial balances and account listings are sorted, never in map
//     order. Postings are normalised on append (merged per account and asset,
//     zeros dropped, sorted), so the same economic entry is always the same
//     entry however the caller ordered it.
//   - Entry time is the venue's exchange time, never the receive time, so a
//     message delivered twice is the same entry.
//   - Memo accounts (shortfall and shortfall-contra) are always posted as
//     an equal and opposite pair within one entry. They record an analysis,
//     the implementation shortfall of a fill against its arrival price,
//     and never move cash, P&L or anything a statement is compared with.
//
// A Journal is not safe for concurrent use; the runtime is single-threaded.
package ledger
