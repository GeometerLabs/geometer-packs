# ADR 0007: Dispute-Grade Sale Receipt and Policy Snapshot

- **Status:** Accepted (6 December 2026)
- **Decision:** At quote confirmation, `app/internal/record` hashes the exact seller return, cancellation, and warranty terms into a `PolicySnapshot` entry. Both the checkout response to the agent and the merchant's hash chain record the same `receipt_id` and `policy_sha256`. Post-purchase return requests are evaluated strictly against the committed `PolicySnapshot` for that order, even if store defaults change later.
