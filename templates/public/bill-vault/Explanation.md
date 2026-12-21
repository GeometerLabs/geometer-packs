# Explanation — Bill, warranty & renewal vault (W3.5 / T32)

## Why the limits sit in Go and SQLite

A bill vault handles dates, rupee amounts, and personal purchase records. If a language model writes directly to storage, sends reminders on a timer without durable tracking, or emails a service centre on the user's behalf, a single misread digit or duplicate retry creates real friction.

This template splits the problem cleanly:

1. **Photo extraction proposes, never saves (`vault.go`).**
   `ProposeFromPhoto` writes only to the `proposals` table (`status = 'pending'`). Users can call `EditProposal` to fix a misread amount, date, or serial number. Only `ConfirmProposal` moves the record atomically into `bills`.
2. **Pre-expiry reminders are idempotent across restarts (`reminders.go`).**
   `RunDueReminders` computes exact calendar days to `expiry_date`, picks the tightest due milestone (15 days or 3 days before expiry), and inserts `(bill_id, milestone_days)` into `sent_reminders` with a composite primary key inside a single WAL + `synchronous = FULL` SQLite transaction. Even if the binary crashes or restarts repeatedly on the same day, the milestone fires at most once.
3. **Utility-bill spike detection runs in Go arithmetic (`reminders.go`).**
   On confirmation of a bill in a configured utility category (`electricity`, `gas`, `water`, `telecom`, `broadband`), `detectAndRecordSpikeTx` averages up to 3 prior bills for the same `(user_id, category)` within the preceding 3-month window. If the new bill is strictly more than `40%` above that rolling average, a `SpikeAlert` is stored and sent to the user.
4. **Warranty lookup and non-auto-sent claim drafts (`claims.go`).**
   `DraftWarrantyClaim` searches only the requesting user's confirmed bills, compares `today` against `expiry_date`, and drafts a formal English request clearly marked `DRAFT ONLY — NOT SENT to seller or service centre`. Both Go code and SQLite `CHECK` constraints (`auto_sent = 0`, `recipient = user_id`) enforce that no external seller or service centre can be messaged.
5. **Private isolation, full export, and permanent deletion (`vault.go`).**
   Every query filters by `user_id`. `ExportUserVault` returns a complete JSON snapshot for that user only. `DeleteBill` and `DeleteAllBills` permanently remove rows from `bills`, `proposals`, `sent_reminders`, `spike_alerts`, and `claim_drafts`, returning the removed `photo_ref` list so any external file store can wipe the image bytes as well.

## Binary interface (`agents/go/cmd/vault`)

The compiled binary `agents/go/bin/vault` supports three modes:
- **HTTP server**: `vault --data <dir> --settings <file> --listen 127.0.0.1:8781`
- **Stdio JSON-lines mode** (used by `scripts/hand-check.ts` and tests so crash/restart checks run against the compiled binary without binding sockets): `vault --stdio --data <dir> --settings <file>`
- **Container health check**: `vault health http://127.0.0.1:8781/readyz`
