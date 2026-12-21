# Explanation: Enrolment and access desk (`enrolment-desk`)

## Architecture

`enrolment-desk` extends `agents/go/internal/fees` (`enrolments_settings.go`, `enrolments_state.go`, `enrolments_import.go`, `enrolments.go`), sharing the runtime's SQLite persistence (`agent.db`), WhatsApp messaging pipeline, STOP opt-out tracking, and Guard limits generation.

## Reconciliation & hard entitlement gate

1. **Idempotent CSV import**: `import roster` and `import payments` parse CSV deterministically with line-numbered errors. Re-uploading identical files updates records in-place and never duplicates learners or resets `accessStatus: "sent"`.
2. **Strict bucket separation**: `ClassifyEnrolment` partitions every record into `paid_missing_access`, `unpaid_or_screenshot_claim`, `partial_or_refunded`, or `verified_and_sent`. `cohort check` queues ONLY `paid_missing_access` learners (excluding opted-out phones) into a bound `EnrolmentDispatchBatch` (`eb-1`).
3. **Hard gate (`enrolmentGate`)**: Runs inside `agent_say.go` before every `enrol_welcome` send. Even if called directly, any learner who is unpaid, partial, refunded, already sent, opted out, or outside an approved coordinator batch is hard-blocked.
4. **Crash-safe delivery**: `approve eb-1` commits `batch.Status = "approved"` to SQLite before external sends; `enrolmentsTick` sends each remaining learner and persists `batch.Dispatched` + `accessStatus = "sent"` so a mid-batch crash resumes cleanly with zero duplicates.
