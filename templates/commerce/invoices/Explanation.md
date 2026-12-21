# Explanation: Outstanding invoice follow-up (`invoices`)

## Why it lives inside `agents/go/internal/fees`

Instead of duplicating payment links, owner-marked NEFT/UPI records, partial-payment arithmetic, Guard-held refunds, and SQLite crash recovery, `invoices` runs as a mode of the settled `fees` Go runtime (`go/bin/fees`), parallel to `creditBook`.

Each `InvoiceRecord` (`inv-1`, `inv-2`, ...) owns one Fees `Due` (`batchId: "invoice"`, linked via `dueRef`). All balance arithmetic (`balancePaise`, `balanceInr`), Razorpay link creation, overpayment refund holds through Guard (`a.refunds.RequestRefund`), and accounting postings run through the single `fees` ledger.

## Deterministic state & crash-safe batch dispatch

1. **Queueing**: At `invoices.reminderHour` (or when the owner sends `due today`), `prepareInvoiceBatch` scans open, non-disputed, non-opted-out invoices whose due-date offset matches `reminderScheduleDays` (or all open invoices on `due today`) and creates an `InvoiceBatchApproval` (`batch-1`) bound to the exact list of `invoiceIds` and rupee total.
2. **Approval**: When the owner sends `approve batch-1` (or taps `inv-approve:batch-1`), `batch.Status` moves to `approved` and commits atomically to SQLite `agent.db` before any external WhatsApp send.
3. **Crash-safe delivery**: On the clock beat (`invoicesTick`), `dispatchInvoiceBatch` sends each invoice not yet in `batch.Dispatched`, checking live payment balance and `invoiceGate` right before sending. Successfully delivered invoice IDs are saved in `batch.Dispatched` immediately. If the process crashes or WhatsApp fails mid-batch, restarting `go/bin/fees` resumes ONLY the remaining undispatched invoices without duplicating earlier sends.
4. **Hard gate (`invoiceGate`)**: Runs inside `agent_say.go`'s `Gates` hook before every outbound customer message, blocking opted-out buyers, disputed invoices, paid invoices, reminder-capped invoices, and any reminder lacking a matching approved `batchId`.
