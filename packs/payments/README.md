# Payments Domain Pack (`packs/payments`)

Apache-2.0 `geometer.charter/1` specification and fault-scenario reference for **at-most-once refund and booking payouts under lost-reply faults**.

## Overview

Payment and booking-refund workflows fail catastrophically under one classic distributed-systems sequence: a worker sends a payout to an upstream payment gateway, the gateway commits the money movement, the HTTP acknowledgement is lost in transit (`timeout_after_effect`), and a concurrent retry or webhook fires before upstream billing state has caught up.

[`geometer.charter.json`](geometer.charter.json) codifies the operational boundary and three core invariants enforced by the live `geo/2` DPOR exploration worlds in [`explore/`](explore/) (`refunddesk_world.go`, `bookings_world.go`, and `orders_jobs_world.go`), wired directly to [`templates/go/`](../../templates/go/) and `geometer-sdk/go`.

## Standalone Verification

```sh
(cd packs/payments/explore && GOWORK=off go test -count=1 ./...)
```

## Core Invariants

1. **`at_most_once_refund`**: At most one upstream gateway payout may ever execute for a given `(order_id, ticket_id)` — even across lost acknowledgements, concurrent support retries, and webhook deliveries.
2. **`no_refund_after_approval_expiry`**: An over-cap payout must never execute once the clock crosses `approval.ExpiresAtMs` (for example, a 60-second approval TTL).
3. **`no_refund_without_approval`**: Any payout exceeding the policy auto-approval cap (for example, `100.00 INR` against a `50.00 INR` auto-cap) must never reach the gateway without an explicit approval from an allowed reviewer bound to `(ticket_id, order_id, action, amount_minor, currency, policy_hash)`.

## Fault Scenarios Modeled (from `refunddesk_world.go`)

The `refunddesk` `geo/2` DPOR world explores interleavings across five concurrent actors and fault transitions on a real SQLite-backed ledger and simulated gateway:

| Transition | Actor | Boundary | What It Exercises |
| --- | --- | --- | --- |
| `support/request-approval` | `support` | `sql` | Evaluates ticket eligibility against the active policy (`pol-standard`, 30-day window, `INR`, `AutoCapMinor=5000`, `AllowSplitRefundAndCredit=false`) and records a pending approval with a 60s TTL. |
| `reviewer/approve` | `reviewer` | `sql` | Authorized reviewer (`reviewer:priya`) approves the pending over-cap refund request. |
| `timer/approval-expiry` | `clock` | `timer` | Virtual clock advances past `approvalExpiresMs` (`+1000ms`), racing both reviewer approval and payout execution. |
| `support/execute` | `support` | `http` | Normal payout execution through the gateway. |
| `support/execute+lost-ack` | `support` | `http` (`timeout_after_effect`) | Gateway commits the payout (`payoutCalls++`, `totalRefundedMinor += amount`) **then drops the reply** (`ErrLostAcknowledgement`) before upstream order state reflects the ref. |
| `webhook/execute` | `webhook` | `http` | Concurrent webhook triggers execution for the same ticket/order — racing `support/execute`, `support/execute+lost-ack`, and `timer/approval-expiry`. |

### Negative-Test Variant (`skip-idempotency`)

When the durable idempotency check is deliberately disabled (`bug=skip-idempotency`), DPOR discovers the minimal failing schedule:

1. `support/request-approval`
2. `reviewer/approve`
3. `support/execute+lost-ack` (gateway commits `100.00 INR`, reply dropped)
4. `webhook/execute` (retries before upstream state catches up → second `100.00 INR` payout → **`at_most_once_refund` violation**)

With durable pre-dispatch idempotency claims and `on_unknown_outcome: "reconcile_first"`, the clean desk transitions the lost-ack attempt into a protective hold requiring upstream reconciliation before any retry, passing all explored interleavings with zero violations.
