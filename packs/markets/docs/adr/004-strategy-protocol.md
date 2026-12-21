# ADR 004: Strategy Protocol (`gm-strategy/1`)

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Local JSON-lines strategy IPC protocol, message schemas, fault handling, and determinism guarantees

## Context

Geometer Markets' framework engine (`core/runtime`, `core/backtest`, `core/sim`) is written in Go to keep execution fast, deterministic, and shared across `backtest`, `paper`, and `run`. Most retail traders in India write their trading strategies in Python (and some in Go or other languages).

To keep one engine across all modes and languages without embedding a Python interpreter inside the Go binary, the engine communicates with user strategy code over a small, strict, line-delimited JSON protocol on standard input and standard output (`stdin`/`stdout`), similar in structure to the Language Server Protocol (LSP) without HTTP headers.

Strategies express **desired target positions**, not raw orders. The Go engine reconciles target positions against current holdings/positions and submits orders through the Order Guard (in `paper`/`run`) or `core/risk` + `core/sim` (in `backtest`).

## Decision

### 1. Transport and Framing

- **Channel:** Parent (`geometer-markets`) spawns the strategy process (e.g. `python3 my_strategy.py`).
  - Engine -> Strategy: UTF-8 JSON Lines (one JSON object terminated by `\n`, no embedded newlines) on the child's `stdin`.
  - Strategy -> Engine: UTF-8 JSON Lines on the child's `stdout`.
  - Child `stderr`: captured by the engine as diagnostic logs (never parsed as protocol messages; truncated/rate-limited so noisy prints cannot exhaust disk).
- **Protocol version:** `"gm-strategy/1"`, negotiated in the opening `hello` exchange. Mismatched protocol version terminates startup immediately.
- **Exact numeric encoding:** All prices, quantities, equity, and indicator inputs are encoded as canonical base-10 decimal strings (no IEEE 754 floats on the wire) to preserve bit-for-bit determinism across Go and Python.
- **Message size cap:** 4 MiB per line; oversized messages are treated as malformed protocol faults.
- **Engine integration:** Implemented in Go inside `app/internal/strategyproc` as a proxy satisfying `core/runtime`'s `Strategy` interface, so `core/runtime` remains completely unchanged and pure.

### 2. Message Schemas

Every message includes `"v": "gm-strategy/1"`, `"type": "<kind>"`, and (for request/reply pairs) `"id": <uint64>` (monotonically increasing request ID echoed by the reply).

#### 2.1 Handshake (`hello` -> `hello_ack`)

Engine sends:
```json
{"v":"gm-strategy/1","type":"hello","id":1,"mode":"backtest","account_id":"paper-1","strategy_id":"crossover","clock_tz":"Asia/Kolkata"}
```

Strategy replies:
```json
{"v":"gm-strategy/1","type":"hello_ack","id":1,"name":"CrossOver","universe":["NSE:NIFTYBEES"],"cadence":"5m","warmup_bars":50}
```

- `universe`: non-empty list of canonical instrument IDs the strategy subscribes to.
- `cadence`: bar/decision schedule (e.g. `"1m"`, `"5m"`, `"15m"`, `"1d"`, or `"event"` for tick/bar-driven `due` checks).
- `warmup_bars`: minimum bars needed before decisions (informational; strategy may still reply `hold`).

#### 2.2 Market Event (`market`) — Engine -> Strategy (notification, no reply required or optional ack in backtest)

```json
{"v":"gm-strategy/1","type":"market","seq":42,"ts":"2026-04-06T03:50:00.000000000Z","bar":{"instrument":"NSE:NIFTYBEES","interval":"5m","open":"271.10","high":"271.85","low":"270.95","close":"271.60","volume":"142500"}}
```

For quote/tick updates, `"tick"` replaces `"bar"` with `{"instrument","ltp","bid","ask","volume"}`.

#### 2.3 Schedule Query (`due` -> `due_ack`) — Engine -> Strategy

Used when `cadence` is `"event"` or custom schedule logic is declared; omitted for fixed interval cadences where the engine knows the exact bar boundary.

Engine sends:
```json
{"v":"gm-strategy/1","type":"due","id":17,"ts":"2026-04-06T03:50:00.000000000Z"}
```

Strategy replies:
```json
{"v":"gm-strategy/1","type":"due_ack","id":17,"due":true}
```

#### 2.4 Decision Request (`decide` -> `targets`) — Engine -> Strategy

Engine sends a complete, deterministic view snapshot:
```json
{
  "v": "gm-strategy/1",
  "type": "decide",
  "id": 18,
  "ts": "2026-04-06T03:50:00.000000000Z",
  "view": {
    "positions": {"NSE:NIFTYBEES": "0"},
    "marks": {"NSE:NIFTYBEES": "271.60"},
    "equity": "100000.00",
    "cash": "100000.00",
    "allocation": "100000.00",
    "open_orders": 0
  }
}
```

Strategy replies with `targets` (explicit desired signed quantities per instrument, or `"hold": true` for no change):
```json
{
  "v": "gm-strategy/1",
  "type": "targets",
  "id": 18,
  "hold": false,
  "targets": {"NSE:NIFTYBEES": "100"},
  "product": "delivery",
  "reason": "sma20 271.40 above sma50 270.85"
}
```

Rules for `targets`:
- If `"hold": true`, the engine makes no position changes (`targets` may be omitted or empty).
- If `"hold": false`, every instrument in `targets` MUST be a member of the strategy's declared `universe` (out-of-universe symbols are treated as a malformed reply -> hold + fault).
- Target quantities are signed exact decimal strings (`"0"` means flat, `"-50"` means short 50 units where permitted by limits).

#### 2.5 Strategy Error (`error`) — Strategy -> Engine

If the strategy catches an internal error during `decide` or `due`, it may emit:
```json
{"v":"gm-strategy/1","type":"error","id":18,"code":"indicator_nan","message":"division by zero in custom indicator"}
```

An `error` reply is treated as a strategy fault (hold for this step + increment consecutive-fault counter).

#### 2.6 Shutdown (`shutdown`) — Engine -> Strategy

```json
{"v":"gm-strategy/1","type":"shutdown","id":99,"reason":"market_close"}
```

Engine waits up to 2 seconds for graceful process exit before sending `SIGTERM` / `SIGKILL`.

### 3. Deadlines and Fault Handling

1. **Reply deadlines:**
   - **Live and Paper modes (`run`, `paper`):** Default **2 seconds** (`2000 ms`, configurable in `limits.json` up to a hard maximum of `10000 ms`) per `due` or `decide` request.
   - **Backtest mode (`backtest`):** **No wall-clock deadline** (waits until reply or process exit) so slow CPU load never alters backtest determinism.
2. **Fault conditions:** Any of the following counts as a strategy fault for the current `decide` step:
   - Reply exceeds the live/paper deadline (late replies arriving afterwards with a stale `id` are discarded and logged).
   - Invalid JSON, wrong `"v"`, mismatched `"id"`, invalid decimal string, out-of-universe instrument, or missing required field.
   - Strategy sends `"type": "error"`.
   - Strategy process crashes / closes `stdout` unexpectedly.
3. **Fault action (fail-safe hold):**
   - A single fault is interpreted as **`hold` (no position change)** — no orders are generated — and recorded in the engine log and signed audit record.
   - A successful, valid `targets` reply resets the consecutive-fault counter to `0`.
4. **Three consecutive faults trip the stop switch:**
   - Upon **3 consecutive faults** from a strategy in `paper` or `run` mode, the engine automatically invokes `POST /v1/stop` via the guard to engage the strategy-scoped stop switch to **`no_new_risk`** (reason: `"strategy_consecutive_faults"`).
   - Existing risk-reducing / closing actions remain possible; no new risk-increasing orders can be placed for that strategy until a human operator inspects the fault and re-arms the stop switch via the terminal or admin UI.
   - In `backtest` mode, a malformed reply or process exit aborts the backtest immediately with a non-zero exit code so bugs are never silently masked during research.

### 4. Determinism Invariant

- In `backtest` mode, the engine drives all timestamps strictly from historical bar/event data (`ts` in `market` and `decide`), never from wall-clock time.
- The Python SDK's `View` exposes only engine-supplied bars, marks, positions, and `view.now` (the message's `ts`), and warns/documents against reading wall-clock time or unseeded randomness.
- The protocol exchanges canonical decimal strings in deterministic message order (`seq`), with no concurrent in-flight requests (`decide` is strictly sequential).
- Running the same Go or Python strategy twice on the same dataset and `limits.json` yields the exact same ledger entries, order sequence, and final SHA-256 backtest digest.

## Consequences

- Strategies can be written in Python, Go, Rust, or any language capable of reading/writing stdin/stdout JSON lines, while sharing a single audited Go engine.
- Because the strategy runs in a child OS process, a Python exception, memory leak, or infinite loop cannot crash the guard or bypass risk limits; after 3 faults the guard stops new risk automatically.
- JSON-lines IPC adds ~0.1–0.5 ms per bar decision, which is negligible for intraday/positional retail cadences (seconds to minutes) and keeps the wire format human-inspectable for debugging.

## Verification

- Phase 1 Crash Scenario 11 verifies that a strategy process that hangs or emits malformed replies 3 times in a row holds on each fault, records each fault, and trips the strategy stop switch to `no_new_risk`.
- Phase 4 determinism tests execute a Python strategy twice over identical synthetic data and assert identical SHA-256 backtest digests.
- Fuzz/property tests on `app/internal/strategyproc` verify resilience against truncated lines, oversized payloads, stale request IDs, and sudden EOF.
