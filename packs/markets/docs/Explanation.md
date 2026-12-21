# Geometer Markets: Architecture Explanation

This document explains how the four parts of Geometer Markets fit together, how module boundaries are enforced, and how a single trading decision moves end-to-end from a bot or strategy through the Order Guard, broker egress, signed record, offline verifier, and daily report.

---

## 1. One Binary, Four Distinct Parts

Geometer Markets ships as one statically linked Go binary (`geometer-markets`) plus a thin stdlib-only Python SDK (installed directly from Git or local wheel, no PyPI dependency) that drives the same binary over local HTTP/JSON and MCP. Each part has an independent entry point and can be adopted on its own:

1. **Part A — Order Guard (`guard`, `login`, `mcp`):**
   A local loopback-only daemon (`127.0.0.1:7878`) sitting in front of broker APIs. It holds the encrypted broker session, issues scoped local keys (`gm_live_*` / `gm_paper_*`) to bots and AI agents, and exposes both the universal Geometer Order API (`/v1/...`) and the Zerodha Kite Connect v3 drop-in (`/kite/...`).
2. **Part B — Static Address (`address`, `connect`):**
   Provisions a reserved static IPv6 (or IPv4 fallback for brokers without IPv6) on the trader's own cloud VM (`address create --gcp`), adopts any existing server IP (`address use`), enforces the exchange weekly change rule (Monday–Sunday IST), binds outbound order sockets fail-closed via `net.Dialer.LocalAddr`, and proves broker IP acceptance without execution risk (`address check --broker`).
3. **Part C — Framework (`backtest`, `paper`, `run`):**
   A deterministic trading engine built on Dedun's kernel (`core/runtime`, `core/sim`, `core/backtest`, `core/portfolio`, `core/ledger`). Strategies express target positions over a JSON-lines stdin/stdout protocol (`gm-strategy/1`), running identically across backtest, paper, and live modes.
4. **Part D — Proof and Reporting (`report`, `verify`, `kill`):**
   Records every decision (approved and refused), order, broker answer, fill with itemized Indian charges, outside order, and control-plane event into a per-(account, mode) SHA-256 hash chain with Ed25519 checkpoints and default-on OpenTimestamps anchoring. `verify` checks records offline using the same Apache-2.0 code published in `geometer-verify/markets/`. `kill` provides human-only emergency stop-switch control.

---

## 2. Module and Layer Boundaries

The repository is organized as a Go workspace (`go.work`) with strict compile-time dependency rules enforced by `tools/layercheck` (empty violation baseline):

```
┌─────────────────────────────────────────────────────────────────────────┐
│  sdk/python/ (Apache-2.0)           examples/ (Apache-2.0)              │
│  Strategy SDK + Guard HTTP client   White-box index/synthetic examples  │
└───────────────────┬─────────────────────────────────────────────────────┘
                    │ stdio (gm-strategy/1) or loopback HTTP (/v1, /kite)
┌───────────────────▼─────────────────────────────────────────────────────┐
│  app/ (Go module — CLI & long-running services)                         │
│  cmd/geometer-markets, guard, engine, strategyproc, store (SQLite),     │
│  record, report, address, session, mcp, initwizard                      │
└───────────┬──────────────────────────────────────────┬──────────────────┘
            │ imports                                  │ imports
┌───────────▼───────────────────────────┐  ┌───────────▼──────────────────┐
│  adapters/ (Go module — I/O boundary) │  │  verify/ (public Go module)  │
│  ports, conformance, refdatafs,       │  │  Offline record verifier     │
│  venues/shadow, brokers/*, egress,    │  │  (exports to geometer-verify)│
│  timestamping/opentimestamps          │  │  Imports ONLY core/attest    │
└───────────┬───────────────────────────┘  └───────────┬──────────────────┘
            │ imports                                  │ imports
┌───────────▼──────────────────────────────────────────▼──────────────────┐
│  core/ (Go module — pure domain kernel, stdlib only)                    │
│  decimal, money, instrument, order, account, calendar, marketdata,      │
│  costs (+ costs/india), ledger, portfolio, refdata, risk, optrisk,      │
│  sim, runtime, backtest, attest                                         │
│  NO net, NO os, NO log, NO time.Now, NO random, NO time.LoadLocation    │
└─────────────────────────────────────────────────────────────────────────┘
                            ▲ loaded as immutable data
┌───────────────────────────┴─────────────────────────────────────────────┐
│  refdata/ (data only, zero code)                                        │
│  venues/nse, venues/bse (calendars, series, fees), brokers/*.json       │
└─────────────────────────────────────────────────────────────────────────┘
```

Why this separation matters:
- **Identical rules in backtest and live:** Because `core/risk`, `core/optrisk`, and `core/costs/india` are pure Go with zero I/O, `backtest` and `guard` execute the exact same risk checks and charge math over the exact same `limits.json` and `refdata/` files.
- **No back door for framework runs:** `run` and `paper` do not bypass `guard`; they talk to `guard` over the same `127.0.0.1:7878/v1/...` API with a scoped local key as any external Python bot or MCP agent.
- **Auditable public verifier:** Because `verify/` depends only on `core/attest` and the Go standard library, anyone can inspect and run the offline verifier without trusting the rest of the codebase.

---

## 3. End-to-End Data Flow

```
  [External Bot / pykiteconnect]    [Python/Go Strategy]      [AI Agent via MCP]
               │                             │ (gm-strategy/1)         │
               │ /kite/*                     ▼                         │ /v1/*
               │                    [Engine: run/paper]                │
               │                             │ /v1/*                   │
               └──────────────┬──────────────┴─────────────────────────┘
                              ▼   (127.0.0.1:7878, gm_live_*/gm_paper_* key)
       ┌──────────────────────────────────────────────────────────────────┐
       │                      ORDER GUARD (app/internal/guard)            │
       │  1. Host & Origin validation (DNS rebinding / CSRF defense)      │
       │  2. Local key SHA-256 auth, mode isolation, scope & RBAC check   │
       │  3. Idempotency fast-path (SQLite placement_claims)              │
       │  4. Per-(account, exchange) OPS token bucket (<= 10/s, 300ms Q)  │
       │  5. Per-account serialized critical section:                     │
       │     • Stop switch & unknown-outcome gate                         │
       │     • core/risk + core/optrisk + core/costs/india + margin       │
       │     • Reserve budget & claim in SQLite                           │
       │     • Write fsync'd `decision` entry to Signed Record            │
       └──────────────┬───────────────────────────────────────┬───────────┘
                      │ (approved)                            │ (refused)
                      ▼                                       ▼
       ┌─────────────────────────────────┐      Return 422/429/403 JSON
       │  STATIC-IP EGRESS & ADAPTER     │      with refusal code & decision_id
       │  • Inject real broker session   │
       │  • Stamp guard tag (G<id>)      │
       │  • Bind net.Dialer.LocalAddr    │
       │    (fail-closed static IPv6/v4) │
       │  • Single non-retried POST/PUT  │
       └──────────────┬──────────────────┘
                      │
          ┌───────────┴────────────┐
          ▼                        ▼
   [Live Broker API]     [Paper Shadow Venue]
   (Zerodha, Upstox,     (sim.Exchange on live
    XTS, Noren, ...)      or replayed prices)
          │                        │
          └───────────┬────────────┘
                      ▼   (ack / reject / fill / 5s outside-order poll)
       ┌──────────────────────────────────────────────────────────────────┐
       │                 SIGNED RECORD (app/internal/record)              │
       │  • Append `order`, `fill` (with itemized charges), `outside_order`│
       │  • Domain-separated SHA-256 hash chain (`geometer-markets-attest/1`)
       │  • Ed25519 checkpoints (daily close, stop switch, limits change) │
       │  • Async OpenTimestamps hash-only Bitcoin anchor (live default)  │
       └───────────────────────────┬──────────────────────────┬───────────┘
                                   ▼                          ▼
                  [Offline Verifier: verify/]      [Daily Report: report/]
                  • Zero network, stdlib + attest  • Net P&L after charges
                  • Checks hashes, Ed25519, OTS    • Refusals & outside orders
                  • Public in geometer-verify      • Static IP & signer key ID
                                                   • Local HTML/JSON + email
```

---

## 4. Control Plane vs Bot Plane

Human operators control sensitive actions exclusively through a privileged local channel (`guard-admin.sock` `0600` for the CLI, or a localhost web page gated by a terminal-issued one-time code + CSRF token):

- **Re-arming the stop switch (`kill --rearm`)**
- **Editing `limits.json`**
- **Creating or revoking local keys (`key create` / `key revoke`)**
- **Daily broker login / logout (`login`)**
- **Provisioning, changing, or broker-probing the static IP (`address create|use|check`)**

Bots, framework runners, and MCP AI agents operate strictly on the unprivileged bot plane. Even a compromised bot can only inspect read-only state, tighten a stop switch within its own scope, or submit orders that remain bounded by `limits.json` and fully documented in the signed record.

---

## 5. Reference Documents

- Implementation plan: [plan.md](./plan.md)
- Architecture Decision Records:
  - [ADR 001 — One Binary, Parts Kept Apart](./adr/001-one-binary-parts-apart.md)
  - [ADR 002 — Guard API, Keys, and Privilege Separation](./adr/002-guard-api-and-keys.md)
  - [ADR 003 — Sessions, Secrets, and Daily Lifecycle](./adr/003-sessions-and-secrets.md)
  - [ADR 004 — Strategy Protocol (`gm-strategy/1`)](./adr/004-strategy-protocol.md)
  - [ADR 005 — Signed Record, Checkpoints, and Verification](./adr/005-signed-record.md)
  - [ADR 006 — Static Egress Address and Weekly Change Rule](./adr/006-static-address.md)
  - [ADR 007 — Proving Broker Address Acceptance](./adr/007-proving-broker-address-acceptance.md)
  - [ADR 008 — Explicit Limitations of the Order Guard](./adr/008-guard-limitations.md)
- Security and policy:
  - [Threat Model](./threat-model.md)
  - [Tools-Only Compliance Policy](./compliance.md)
  - [Deferred Items](./Deferred.md)
