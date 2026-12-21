# ADR 0006: Idempotent Placement Claims and OUTCOME_UNKNOWN Freeze

- **Status:** Accepted (6 December 2026)
- **Decision:** Every state-mutating step (`reserve_stock`, `capture_payment`, `commit_oms_order`, `issue_refund`) acquires a durable SQLite claim `(channel, session_id, step, idempotency_key)` before network I/O. Transport timeouts or 5xx replies after request transmission transition the claim to `OUTCOME_UNKNOWN`. Subsequent retries return `outcome_unknown_hold` until explicit gateway/OMS reconciliation settles the claim.
