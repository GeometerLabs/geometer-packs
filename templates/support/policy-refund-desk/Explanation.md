# Explanation: how Policy-and-refund desk was built, and why

9 December 2026. This explains the architecture and trade-offs of W1.2 (`agents/go/internal/refunddesk/`, `agents/go/cmd/refund-desk/`, and `agents/templates/support/policy-refund-desk/`). Read [README.md](README.md) first for quickstart usage; read [Deferred.md](Deferred.md) for what is not built yet.

## Why a standalone Go binary + `agents/companies/` Guard bridge

Support refund desks for SaaS and D2C teams differ from WhatsApp shop templates (`bookings`, `orders`, `fees`):

- They sit next to an existing helpdesk and billing API (Stripe, Razorpay, Chargebee, or an internal ledger) rather than running a WhatsApp storefront.
- Their hardest failure modes are **policy drift across dates** (applying today's stricter policy to last month's purchase), **double compensation** (a rep or automation issuing both a store credit and a card refund on the same ticket), **external refunds** (finance already refunded in Stripe before support touched the ticket), **lost gateway replies** (blind retries causing double refunds), and **approval tampering or self-approval**.

Productizing [`examples/payments/refund-desk`](../../../examples/payments/refund-desk/README.md), [`examples/support/support-compensation`](../../../examples/support/support-compensation/README.md), and [`companies/`](../../../companies/README.md) into a single dependency-light Go binary (`go/cmd/refund-desk`) gives teams crash-safe SQLite durability (`modernc.org/sqlite`, WAL + `synchronous=FULL`) and clean HTTP + CLI interfaces without duplicating any ledger.

## Key design decisions

1. **Deterministic policy pinning (`policy.go`)**
   - Every policy version is stored with half-open effective bounds `[effective_from_ms, effective_to_ms)` and an immutable `sha256` computed over its canonical rules plus markdown document body.
   - `PolicyAt(ticketCreatedAtMs)` selects the policy active on the ticket/purchase date and re-verifies the stored digest. A policy change between purchase/ticket date and a later review date never retroactively tightens or loosens rules on the older ticket.

2. **Upstream lookup + local SQLite ledger (`ledger.go`)**
   - Before any evaluation or execution, `Desk` calls `BillingLookup.LookupOrder` and merges upstream totals with local SQLite records without double-counting upstream refs already recorded locally.
   - If upstream billing is unreachable, evaluation fails closed to `hold_for_reviewer` (`upstream_billing_unavailable`) rather than guessing from stale local state.
   - Unless a policy explicitly sets `allow_split_refund_and_credit: true`, a ticket may receive either a refund or a store credit, never both.

3. **Reserve in SQLite *before* calling upstream (`approvals.go`)**
   - `Execute` runs a `BEGIN IMMEDIATE` SQLite transaction (on a single-connection WAL handle, matching `internal/store/store.go`) to verify idempotency, mutual exclusion, remaining balance, and approval binding, and inserts `status = pending_reconciliation` **before** touching `PayoutExecutor`.
   - This single pattern solves two hard problems simultaneously:
     - **Concurrent worker races**: two workers submitting the same ticket at the exact same instant serialize on SQLite; only one commits the reservation row and reaches the gateway.
     - **Lost acknowledgements & mid-call crashes**: if the gateway times out or the process crashes before receiving the reply, `pending_reconciliation` is already durable on disk. Any retry — even after a process restart — is held until a named reviewer resolves it via `ReconcilePending` (`happened` or `did_not_happen`).

4. **Exact call-bound approvals and non-self-approval (`approvals.go`)**
   - Every approval binds a SHA-256 digest over `(ticket_id, order_id, action, amount_minor, currency, policy_hash)`.
   - Modifying any field — even adding ₹1 (`100` paise) — changes the digest and causes `Execute` to reject with `ErrApprovalPayloadMismatch`.
   - `DecideApproval` rejects `requested_by == reviewer_id` (case-insensitive), enforces `AllowedReviewers` when configured, enforces TTL expiry, and `Execute` consumes an approval atomically on first use.

5. **Pilot review-only mode first (`evaluate.go`, `scripts/guard-spec.ts`)**
   - Default example settings ship with `"liveMoneyMovement": false`.
   - In pilot mode, the desk produces complete evaluations and tamper-evident dossiers (`VerifyDossierJSON` checks `dossier_sha256`), while `Execute` hard-blocks before touching any payout executor and `scripts/guard-spec.ts` marks `create_refund` and `create_credit` as `forbidden_call` rules in Guard.

6. **Verifiable reviewer dossiers (`dossier.go`)**
   - `/dossier/:ticketId` exports both sealed JSON (with `dossier_sha256`) and self-contained escaped HTML with zero external scripts or fonts, citing the pinned policy version + hash, upstream balances, actions, approvals, and full audit trail.
