# ADR 001: One Binary, Parts Kept Apart

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Binary architecture, subcommand boundaries, and shared risk enforcement

## Context

Geometer Markets has four distinct functional parts:

1. **Part A — Order Guard (`guard`):** A local risk-enforcement proxy sitting between any trading bot or AI agent and a broker API.
2. **Part B — Static Address (`address`):** Provisioning, binding, weekly-change enforcement, and verification of a static egress IPv6 (or IPv4 fallback) address.
3. **Part C — Framework (`run`, `paper`, `backtest`):** A deterministic trading engine supporting Python, Go, or any language over a local strategy protocol.
4. **Part D — Proof and Reporting (`report`, `verify`, `kill`):** Append-only hash-chained audit records, Ed25519 checkpoints, OpenTimestamps anchoring, offline verification, daily reports, and the stop switch.

Traders adopt these parts incrementally. Many retail API traders already have working Python bots written against Kite Connect or another broker SDK and want only the Order Guard, static IP setup, and signed record without rewriting their bot. Others want a full backtest-to-paper-to-live framework. Distributing four separate daemons or executables complicates installation, version skew, and first-run setup, while merging their internal boundaries would let the framework bypass guard checks or pull network I/O into the pure simulation kernel.

## Decision

### 1. One Binary (`geometer-markets`), Distinct Subcommands

Ship a single statically linked Go executable, `geometer-markets` (plus a Python package `geometer-markets` that bundles or invokes the same binary), exposing clear subcommands:

| Subcommand | Part | Role |
|---|---|---|
| `guard` | A | Long-running local HTTP + Unix-socket server enforcing risk limits, rate limits, static IP egress, and signed records. |
| `address` | B | `create`, `use`, `check`, and `status` for static IPv6/IPv4 egress and the weekly change rule. |
| `backtest` | C | Offline deterministic simulation using `core/backtest` and `core/risk` against historical or synthetic data. |
| `paper` | C | Runs a strategy against live or replayed market data routed through the guard to the paper shadow venue. |
| `run` | C | Runs a strategy in live mode routed through the guard to a real broker account. |
| `report` | D | Generates the daily HTML/JSON summary (and optional SMTP email) from the signed record. |
| `verify` | D | Standalone offline verification of a signed record directory or exported bundle. |
| `kill` | D | Human-only stop-switch control (engage, inspect, or re-arm via local privileged channel). |
| `init` | All | Interactive four-question setup wizard leaving a working paper setup and example bot. |
| `login` | A | Broker OAuth/session login flow and manual logout. |
| `connect` | B | SSH/IAP loopback tunnel from a local workstation to a remote self-hosted guard. |
| `mcp` | A | Model Context Protocol server exposing guarded order and inspection tools to AI agents. |

Every part can be used independently:

- A trader with an existing bot runs only `guard` (and optionally `address`, `report`, `verify`, `kill`).
- A trader using `address` gets a reserved static IPv6 on their server that works for the guard and any other local tool.
- A trader writing a strategy uses `backtest`, `paper`, and `run` on the same strategy code.

### 2. No Back Door Between the Framework Engine and the Guard

`geometer-markets run` (live) and `geometer-markets paper` (paper) do **not** call broker adapters directly and do **not** share an in-process bypass around the guard.

- Both `run` and `paper` execute the strategy engine (`app/internal/engine` over `core/runtime`) and submit every order, modify, and cancel over the exact same loopback Geometer Order API (`/v1/...`) with a scoped local key (`gm_live_...` or `gm_paper_...`) that any third-party bot uses.
- Every order from the framework passes through the same stop switch, OPS rate limiter, placement-claim deduplication, worst-case risk reservation, static-IP egress dialer, and signed record writer as an external bot.
- The `mcp` server likewise connects only as a scoped client of the guard's local `/v1/...` API.

### 3. Shared Risk Gate Between Backtest and Guard

`geometer-markets backtest` runs offline with no running `guard` daemon and no network access. To prevent drift between backtest behavior and live guard enforcement:

- `backtest` executes the exact same `core/risk` pre-trade gate and reads the exact same `limits.json` schema and file as `guard`.
- Any order parameter, notional cap, symbol allowlist, product restriction, price-band check, option worst-case loss check, order-rate limit, daily loss limit, trade count cap, or losing-streak cool-off that refuses an order in `guard` produces the same refusal code in `backtest`.

### 4. Enforced Module and Layer Boundaries

The repository enforces strict Go module and import boundaries via `tools/layercheck` with an empty violation baseline:

- `core/` (Go module): Pure domain logic (`decimal`, `instrument`, `order`, `costs`, `ledger`, `portfolio`, `refdata`, `risk`, `optrisk`, `sim`, `runtime`, `backtest`, `attest`). Standard library only; no `net`, `os`, `log`, randomness, wall clock (`time.Now`), timers, or timezone file loading (`time.LoadLocation`).
- `adapters/` (Go module): Broker adapters, static-IP HTTP dialer, paper shadow venue, reference-data filesystem loader, OpenTimestamps client. May import `core`; never imports `app`.
- `app/` (Go module): CLI (`cmd/geometer-markets`) and internal application services (`guard`, `engine`, `strategyproc`, `store`, `record`, `report`, `address`, `session`, `mcp`, `initwizard`). May import `core` and `adapters`.
- `verify/` (Go module): Offline record verifier exported publicly to `geometer-verify/markets/` under Apache-2.0. Imports only `core/attest` (vendored at export) and the Go standard library.
- `sdk/python/`: Strategy SDK and guard client (Apache-2.0); drives the binary over the stdio protocol or talks to the guard over loopback HTTP.

## Consequences

- **Single installation and upgrade path:** Users install one binary (directly or via `pip install geometer-markets`) with strict version alignment across guard, engine, address tools, and verifier.
- **Uniform enforcement:** Because `run`, `paper`, `mcp`, and external bots all terminate at the guard's `/v1/` or `/kite/` HTTP surface, there is only one security boundary to audit and test.
- **Slight local hop for `run`/`paper`:** Routing framework orders over loopback HTTP adds sub-millisecond serialization overhead, which is negligible relative to Indian broker API round-trip latency (tens of milliseconds) and strictly worth the invariant that no engine code path can bypass risk checks.
- **Strict purity in `core/`:** Adding a new check to `core/risk` automatically works in both `backtest` and `guard`, at the cost of passing all clocks, market snapshots, and broker margin estimates explicitly as pure inputs.

## Verification

- `make layers` (`tools/layercheck`) passes with zero allowed violations.
- `make licences` confirms no AGPL, GPL, LGPL, or MPL dependency enters any module.
- Phase 1 crash scenarios execute directly against the compiled `geometer-markets` binary.
- Backtest-vs-guard parity tests confirm identical refusal codes for the same `limits.json` and order inputs.
