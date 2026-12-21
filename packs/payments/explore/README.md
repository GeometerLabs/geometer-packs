# `packs/payments/explore` — `geo-search` + `geo-replay` Adapter for Go Shop Runtimes

Standalone Go module (`github.com/GeometerLabs/agents/go/explore`) that wires Geometer's `geo/2` stdio adapter protocol (`geometer-sdk/go`, `geo explore`, `geo ci`, `geo replay`) directly onto the production Go shop runtimes in [`../../../templates/go/`](../../../templates/go/) (`internal/bookings`, `internal/refunddesk`, `internal/orders`, `internal/jobs`) with fresh SQLite databases per trial, virtual clocks (`TimerAlternative`), and lost-acknowledgement fault injection (`FaultAlternative` `timeout_after_effect`).

Because `packs/payments/explore` has its own `go.mod`, `templates/go/go.mod` and the production `FROM scratch` shop binaries remain completely untouched with zero extra dependencies.

## Build & Test

```bash
cd packs/payments/explore
GOWORK=off go test -count=1 -v ./...
GOWORK=off go build -o /tmp/agents-explore-adapter .
```

## Modes

| Mode (`-mode`) | Production Runtime(s) | Invariants Checked | Negative Test (`-bug`) |
| --- | --- | --- | --- |
| `bookings-timer-race` | `internal/bookings` + `internal/runtime` + SQLite | `no_double_booking`, `no_orphan_unrefunded_deposit`, `at_most_once_refund` | `-bug=skip-expiry-recheck` |
| `refund-desk-race` | `internal/refunddesk` + SQLite | `at_most_once_refund`, `no_refund_after_approval_expiry`, `no_refund_without_approval` | `-bug=skip-idempotency` |
| `orders-jobs-race` | `internal/orders` + `internal/jobs` + SQLite | `no_orders_oversell`, `valid_job_state_transitions`, `no_completion_without_approved_estimate` | — |

## Running `geo explore`, `geo replay`, and `geo ci`

Assuming `GEO` points to the compiled `geo` CLI binary (e.g. `geometer/target/debug/geo`):

### 1. Bookings timer + lost-ack race (clean vs buggy + shrink + replay)

```bash
# Clean runtime: conformance PASS, 0 violations, exit 0
$GEO explore --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=bookings-timer-race \
  --strategy dpor --trials 200 --depth 12 --json

# Buggy variant: finds double-booking, shrinks to minimal schedule, saves portable replay bundle
$GEO explore --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=bookings-timer-race \
  --adapter-arg -bug=skip-expiry-recheck \
  --strategy dpor --trials 200 --depth 12 \
  --shrink --save-replay /tmp/agents-bookings-replay.json --json

# Replay against buggy variant (reproduces: true, exit 0)
$GEO replay --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=bookings-timer-race \
  --adapter-arg -bug=skip-expiry-recheck \
  --bundle /tmp/agents-bookings-replay.json --json

# Replay against clean runtime (reproduces: false, fix verified)
$GEO replay --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=bookings-timer-race \
  --bundle /tmp/agents-bookings-replay.json --json
```

### 2. Refund desk concurrency + lost-ack + approval TTL (`geo ci`)

```bash
# Clean runtime: exit 0
$GEO ci --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=refund-desk-race \
  --strategy dpor --trials 200 --depth 12 --json

# Broken variant (-bug=skip-idempotency): catches duplicate payout, exit 1
$GEO ci --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=refund-desk-race \
  --adapter-arg -bug=skip-idempotency \
  --strategy dpor --trials 200 --depth 12 --json
```

### 3. Orders pickup-hold last-unit race + Jobs state-transition race (`geo ci`)

```bash
# Clean runtime: exit 0
$GEO ci --adapter /tmp/agents-explore-adapter \
  --adapter-arg -mode=orders-jobs-race \
  --strategy dpor --trials 200 --depth 12 --json
```
