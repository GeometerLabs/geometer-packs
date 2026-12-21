# SecOps Domain Pack (`packs/secops`)

Apache-2.0 vendor-neutral alert-triage pack illustrating Geometer's **severity-gated human handoff** pattern for Security Operations Center (SOC) automation.

## What Is Included

- [`geometer.charter.json`](geometer.charter.json) — Machine-checkable `geometer.charter/1` specification defining autonomous read-only enrichment, mandatory human analyst handoff on High/Critical alerts, call-bound approval for disruptive containment actions, and secret-egress redaction.
- [`severity_guard.go`](severity_guard.go) — Pure, deterministic, stdlib-only Go guard (zero network, filesystem, clock, or randomness calls) enforcing:
  - Read-only enrichment (`enrich`) permitted across all severities.
  - Mandatory human handoff on every `high` or `critical` alert before closure or state change.
  - Mandatory bound human approval (`approval_id`, `approver_id`, `alert_id`, `action`, `target_id`, and strict `now < expires_at`) on all disruptive containment actions (`isolate_host`, `disable_account`, `revoke_credentials`, `block_network`), regardless of severity.
  - Crown-jewel asset protection, blast-radius capping, and fail-closed handling on unknown severities or action types.
- [`severity_guard_test.go`](severity_guard_test.go) — Deterministic unit test suite covering all severity levels, containment actions, expiry/mismatch checks, crown-jewel assets, blast-radius limits, and fail-closed defaults.

## Standalone Verification

```sh
(cd packs/secops && GOWORK=off go test -count=1 ./...)
```
