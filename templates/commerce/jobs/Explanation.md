# Explanation: Repair & alteration job card (`jobs`)

This note explains how `agents/go/internal/jobs`, `agents/go/cmd/jobs`, and `agents/templates/commerce/jobs` enforce every W2.1 invariant outside any language model.

## 1. One Go engine, two settings presets

Repair shops (AC, appliance, laptop, cycle, two-wheeler) and alteration boutiques share the exact same operational failure modes:
- Customers ask for prices before inspection; guessing a price creates disputes.
- Work scope changes mid-job (extra spare part or extra lining/embroidery); proceeding without fresh approval creates bill arguments.
- Customers message *"is it ready?"* repeatedly; guessing "yes" wastes their trip.
- Handover and payment happen at different moments, and `"I paid"` claims arrive without bank confirmation.

Putting both modes (`mode: "repair"` and `mode: "alteration"`) in one Go package avoids duplicating the job-card state machine, estimate versioning, payment ledger, or outbound idempotency queue:
- `mode: "repair"` enables optional technician visit slots (`visit.enabled: true`) with atomic per-technician slot locking and optional visit advances.
- `mode: "alteration"` disallows field visit slots at settings validation time, captures garment photo references and trial dates on intake/estimate, and unlocks the staff-gated `ready_for_trial` state ahead of `ready_for_pickup`.

## 2. State machine and SQLite atomicity (`state.go`)

`jobs.db` runs in `WAL` mode with `PRAGMA synchronous = FULL`, `PRAGMA foreign_keys = ON`, single writer connection, and `_txlock=immediate`:

```text
intake
  ├─► visit_booked        (repair mode only; partial unique index prevents double-booking)
  └─► estimate_sent       (versioned est-v1 with SHA-256 hash of job_id + version + total + items)
        └─► estimate_approved ──► in_progress
              ├─► extra_work_pending  (est-v2 supersedes est-v1 and clears prior approval) ──► in_progress
              ├─► ready_for_trial     (alteration mode only; listed staff mark required)
              └─► ready_for_pickup    (listed staff mark required; atomic state + queued notice)
                    └─► handed_over   (recorded separately from payment)
                          └─► closed  (only once verified balance is ₹0)
(Any open state can transition to `disputed` — owner-only resolution — or `cancelled`.)
```

Key database-level protections:
1. **Atomic visit slot locking**: `CREATE UNIQUE INDEX idx_visit_slot_active ON visit_bookings(technician_id, slot_date, slot_start) WHERE status = 'booked'`. Two concurrent bookings for the same technician and slot cannot both commit.
2. **Versioned estimate binding**: `EstimateHash(jobID, version, totalInr, items)` hashes canonical JSON. Submitting `est-v2` marks prior estimates `superseded` and zeroes `approved_estimate_version`, `approved_total_inr`, and `approved_total_hash` in the same transaction. `MarkReadyAndQueueNotice` refuses to transition while status is `estimate_sent` or `extra_work_pending`.
3. **Crash-safe at-most-once delivery**: `MarkReadyAndQueueNotice` updates `jobs.status` AND inserts `outbound_messages(idempotency_key = 'ready:<job_id>:<status>', status = 'queued')` in **one** transaction. Only after SQLite commits does `FlushPendingOutbound` call the WhatsApp transport and mark `status = 'sent'`. If the process crashes between SQLite commit and WhatsApp send (tested in Situation 12 with exit code 99), restarting `go/bin/jobs` flushes the queued row once and marks it `sent`.
4. **Append-only audit log**: SQLite triggers (`audit_log_no_update`, `audit_log_no_delete`) abort any attempt to alter or erase history.

## 3. Shared Geometer packages reused

- `internal/discounts`: Optional discount caps (`capPercent`, `capInr`, per-service `floors`) via `discounts.Read`, `discounts.Decide`, and `discounts.NewDeal`.
- `internal/slots`: One-pass `{0}`, `{1}` template substitution for all 4 languages (`en`, `hi`, `ml`, `kn`).
- `internal/language`: Shared `FormatInrWhole` Indian rupee grouping (`₹1,800`, `₹2,450`).
- `internal/zone`: Embedded IANA time zone validation (`zone.Valid`).
- `internal/health`: Built-in `jobs health <url>` and `jobs get <url>` container health checks.
- `modules/payments/guard-limits.ts` & `modules/payments/providers/`: Single source of truth generating Guard's `call_bound_approval` threshold in paise directly from `settings.refund.limitInr`.

## 4. Guard boundary for refunds

`scripts/guard-spec.ts` reads `settings.refund.limitInr` and emits a Schema 1 Guard limits spec where `refund-needs-owner` holds any refund strictly above `limitInr * 100` paise, `refund-at-most-paid-bound` caps refunds, and `refund-once` enforces at-most-once refund execution. In `hand-check.ts` Situation 10, a local HTTP stand-in Guard evaluates that exact spec against `go/bin/jobs` over HTTP (`GUARD_URL`).

## 5. Warranty and service reminders (`aftercare.go`)

The free public bill vault asks a customer to photograph a bill so it can remind them about a warranty. A repair shop does not need the photo: it already has the customer's WhatsApp number and knows the day it handed the item back. So at handover the job card writes two dates (`warranty_until`, `next_service_on`) in the shop's own time zone, and the existing tick sends one reminder before each. It reuses `billvault.CheckWarrantyStatus` for the "is this date still ahead of today" question instead of copying it, so the vault and the job card can never disagree. It copies the estimate reminder's safety pattern: the "sent" marker and the queued message are written in one SQLite transaction, so a crash or restart cannot send twice. The columns are added by `ALTER TABLE` at open, which is safe on a database from an older build. Nothing is stored or sent unless the shop adds the `aftercare` block, and the public bill vault is unchanged.
