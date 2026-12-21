# ADR 010: Single-Binary Modular Entitlements and Per-Module Billing

- **Status:** Accepted
- **Date:** 2026-12-06
- **Scope:** Zero-Docker modular maintenance inside one static Go binary, opt-in per-module pricing catalog, `gl1`/`gx1` lease `modules` claims, four-layer payment enforcement, server-side value anchors, safety-first expiry invariants, and uniform CLI/HTTP/Console gating

## Context

ADR 001 established that Geometer Markets ships as a single statically linked executable (`geometer-markets`) with strict internal layer boundaries, and ADR 009 defined the four-layer monthly licence system (`gl1`/`gx1` Ed25519 leases, `seen.json` anti-rollback, broker-account hash binding, and post-market-close safety).

As Geometer Markets expands beyond the base Live Order Guard (`guard`) to offer specialized quantitative and operational capabilities — strategy overfitting diagnostics (`gauntlet`), live-vs-paper parity monitoring (`monitor`), portfolio shock replay (`scenarios`), and slippage / contract-note reconciliation (`tca`) — two architectural questions arise:

1. **Packaging and maintenance:** Should each capability be split into its own microservice / Docker container, or maintained as isolated Go packages inside the single `geometer-markets` binary?
2. **Commercial packaging and enforcement:** How do traders opt into and pay only for the modules they need, without redeploying binaries, without mid-session lockouts, and without weakening core trading safety invariants?

Running one Docker container per module on a trader's laptop or small Mumbai VPS would introduce severe operational failure modes: container sprawl, version skew between risk limits and analytics, inter-container loopback/bridge networking, higher memory footprints, fragile Compose stacks, and painful upgrades. Conversely, monolithic coupling without compile-time fences would allow analytics code to pull network/clock I/O into deterministic kernels or silently bypass Order Guard checks.

## Decision

Geometer Markets maintains all six customer-facing capabilities inside **one static Go binary** (`geometer-markets`) within **one Go workspace** (`go.work`), enforced by compile-time `layercheck` fences, independent per-module golden tests, versioned JSON schemas, and a canonical `app/internal/modules` entitlement gate backed by ADR 009's Ed25519 signed leases.

---

### 1. Maintaining Modules Without Docker Per Module

Every capability is developed, tested, and evolved independently inside the repository **without per-module containers**:

| Discipline | Mechanism in Geometer Markets | What It Replaces |
|---|---|---|
| **Single static binary** | One `geometer-markets` executable built from `go.work` (`core/`, `adapters/`, `app/`, `verify/`, `tools/`) | Multi-container Docker Compose stacks & sidecars |
| **Strict compile-time fences** | `tools/layercheck` (`tools/layercheck/rules.json`, zero baseline violations) isolates pure deterministic `core/<mod>` packages (stdlib-only, no `net`, `os`, `log`, `time.Now`, `rand`) from stateful orchestration in `app/internal/<mod>` and broker I/O in `adapters/` | Container-level process isolation between modules |
| **Independent golden tests** | Each `core/<mod>` carries deterministic fixture/golden test suites that run offline with `GOPROXY=off go test`; each `app/internal/<mod>` runs isolated unit and race tests | Per-service container integration harnesses |
| **Versioned JSON schemas** | Every inter-module artifact (signed records, `limits.json`, refdata bundles, daily report sections, `gl1`/`gx1` tokens, HTTP responses) uses explicit versioned JSON schemas | Ad-hoc RPC / protobuf service contracts across containers |
| **Zero-redeploy activation** | All module code is already present in the installed binary. Turning on a new paid module requires **only a licence refresh** (`geometer-markets licence renew` or the automatic morning login refresh) — zero binary redeploy, zero package installs, and zero new Docker containers | Provisioning/starting new containers when a customer upgrades |

---

### 2. Customer-Facing Capability Catalog (`app/internal/modules`)

The canonical registry in `app/internal/modules/registry.go` (`Catalog()`, `Lookup(id)`) defines all six capabilities:

| Module ID | Tier | Capability | Core / App Boundary | `--demo` |
|---|---|---|---|---|
| `core` | Free forever | Offline deterministic backtest, paper trading, guard on paper, signed audit record, offline `verify`, stop switch (`kill`) | `core/{backtest,sim,risk,attest}` + `app/internal/{engine,record}` | Yes (always free) |
| `guard` | Paid base (`personal` / `pro`) | Live Order Guard, static IPv6 setup, daily signed report, local console | `core/{risk,optrisk,ledger,refdata}` + `app/internal/{guard,address,report,session}` | Yes |
| `gauntlet` | Opt-in add-on | Strategy Stress & Overfitting Gauntlet — walk-forward, CPCV, regime splits, LORD FDR | `core/{gauntlet,backtest}` + `app/internal/gauntlet` | Yes |
| `monitor` | Opt-in add-on | Live-vs-Paper Drift Monitor & Auto-Demotion — e-process/CUSUM parity guard | `core/{monitor,sim}` + `app/internal/monitor` | Yes |
| `scenarios` | Opt-in add-on | Portfolio Shock Lab & Historical Stress Replay — Black-76/SABR re-pricing, loss drivers | `core/{scenarios,optrisk}` + `app/internal/scenarios` | Yes |
| `tca` | Opt-in add-on | Slippage & Contract-Note Reconciliation — arrival shortfall, broker fee audit | `core/{tca,costs}` + `app/internal/tca` | Yes |

Every paid module supports `--demo` on bundled synthetic data so customers can inspect CLI reports, Guard HTTP payloads, and local Console UI tabs before purchasing.

---

### 3. Opt-In Per-Module Pricing and Four-Layer Payment Enforcement

Per-module entitlements extend ADR 009's four-layer design without adding a second token format, second account database, or online DRM dependency.

#### Layer 1: Ed25519 Signed `gl1` / `gx1` Leases with `modules: string[]`

The `gl1` lease payload (`app/internal/licence/token.go`) adds an optional `modules` array (`json:"modules,omitempty"`):

```json
{
  "v": 1,
  "kind": "lease",
  "product": "markets",
  "licence_id": "lic_01j9example",
  "plan": "pro",
  "serial": 18,
  "issued_at": 1796515200,
  "paid_until": 1799107200,
  "grace_until": 1799712000,
  "max_accounts": 5,
  "allowed_broker_id_hashes": [
    "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
  ],
  "hosted_address": true,
  "modules": ["guard", "gauntlet", "monitor", "scenarios", "tca"]
}
```

Verification and compatibility invariants:

1. **Offline Ed25519 verification before JSON parse:** Exact same envelope checks as ADR 009 (`64 KiB` size cap, pinned `<kid>` lookup, canonical unpadded base64url, Ed25519 signature over `<prefix>.<kid>.<payload>`, strict JSON field allowlist rejecting unknown fields such as embedded keys).
2. **Strict `modules` validation:** When present (13-field `gl1` payload), `modules` must be a deduplicated array of at most 32 canonical lowercase identifiers (`^[a-z][a-z0-9_-]{0,31}$`).
3. **Backward compatibility with ADR 009 tokens:** Legacy 12-field `gl1` tokens (where `modules` is omitted) continue to verify cleanly. For `personal` and `pro` plans, an omitted/empty `modules` list automatically defaults to `["guard"]`. When `modules` is non-empty, the explicit list is authoritative.
4. **Anti-rollback `seen.json` watermark:** Removing a module issues a new lease with strictly higher `serial` and non-decreasing `issued_at`. Replaying an earlier lease that still contained the removed module is rejected (`ErrReplayLease`), and rolling back the host clock cannot stretch expiry (`effectiveNow = max(systemClock, seen.newest_issued_at)`).
5. **Emergency `gx1` extensions:** A verified `gx1` extension extends `effective_grace_until` for all modules already listed on the kept lease. It **never** grants modules the customer has not purchased and **never** bypasses broker-account binding.
6. **Renewal privacy boundary preserved:** `RenewRequest` continues to transmit **only** `{licence_id, plan, app_version, broker_id_hashes}` — zero orders, positions, fills, P&L, strategies, limits, raw client IDs, or broker tokens.

#### Layer 2: Broker-Client-ID Hash Binding Across All Entitled Modules

The domain-separated account binding from ADR 009 (`SHA-256("geometer-markets-broker-id/1\x00" || lower(trim(broker)) || ":" || lower(trim(client_id)))`) applies uniformly across every broker-bound entitled module (`guard`, `monitor`, `tca`, live `scenarios`):

- **Personal:** at most **1** broker account hash.
- **Pro:** up to **5** broker account hashes.
- Unlisted accounts or over-cap leases are refused with HTTP `402` (`licence_account_not_listed`), except for risk-reducing operations (`IsRiskReducing: true`) and `--demo` runs.
- Machine hardware is never fingerprinted, so moving a trader's host or keeping a standby VM works transparently for every entitled module.

#### Layer 3: Razorpay Subscriptions + Per-Module Add-Ons on Geometer Agents Fleet

- **Single account system:** Geometer Markets reuses the existing Geometer Agents fleet, Firebase Auth identity, and Ed25519 signing service.
- **Per-module add-on items:** Each paid module (`guard` base on Personal/Pro, plus opt-in add-ons `gauntlet`, `monitor`, `scenarios`, `tca`, and `hosted_address`) maps to a Razorpay Subscription plan / add-on line item (supporting UPI AutoPay, e-mandate, and annual billing).
- **Webhook-driven entitlement updates:**
  - **Adding a module:** Razorpay payment/subscription webhook updates the customer's active module set on fleet -> the next `geometer-markets licence renew` (or morning login) fetches a new signed `gl1` lease (`serial++`) containing the added module ID. Activation is immediate with zero redeploy.
  - **Removing a module:** Cancelling an add-on keeps it entitled through the paid billing period plus the 7-day grace window, revoking it only **after market close (`15:30 IST` / venue close)**. Removing an add-on while keeping `guard` leaves `guard` and all remaining modules undisturbed.
- **Per-module evaluation states (`EvaluateModule`):**
  - `allowed`: Entitled and active with more than 7 days remaining (or free `core`).
  - `grace_warning`: Entitled and allowed, within the `warn_7d` / `warn_3d` / `warn_1d` renewal window or the 7-day post-`paid_until` grace period.
  - `active_until_close`: Grace period elapsed intraday while markets are open before `15:30 IST`; module remains allowed until market close and warns loudly.
  - `locked_not_entitled`: Module is not enabled on the current lease (or no lease exists / broker account is unlisted). Returns HTTP `402` (`licence_module_not_entitled` or `licence_account_not_listed`), `DemoAllowed: true`, and the plain-English hint: `Enable "<mod>" in your Geometer plan, then run: geometer-markets licence renew`.
  - `locked_expired`: Module was on the lease, and the grace period ended at or after `15:30 IST` market close (or on a prior day). Returns HTTP `402` (`licence_expired`), `DemoAllowed: true`, and a plain-English renewal hint.

#### Layer 4: Server-Side Value Anchors Per Module

Because local binaries can always be inspected by a root user (ADR 008), long-term subscription value is anchored in continuously maintained, signed server-side services alongside local convenience:

| Module | Server-Side Value Anchors |
|---|---|
| `guard` | Signed daily NSE/BSE/MCX reference-data, lot/tick-size, and holiday-calendar bundles; optional hosted static Mumbai IPv6 egress pool (`hosted_address`); hosted daily report delivery (email/WhatsApp); ongoing broker API & exchange compliance updates |
| `gauntlet` | Signed historical market-regime & holiday-calendar bundles; hosted Gauntlet validation digest in daily reports; statistical-test updates |
| `monitor` | Signed venue microstructure & tick/lot reference bundles; hosted live-vs-paper drift report section & alert delivery; broker fill-model updates |
| `scenarios` | Signed historical Indian stress-episode & IV-surface bundles (e.g., crash / circuit-breaker / vol-spike replays); hosted daily scenario stress & loss-driver report section; updated margin/haircut calibration bundles |
| `tca` | Signed NSE/BSE/SEBI statutory fee, STT, stamp-duty, and broker tariff schedules; hosted daily arrival-shortfall & fee-audit report section; ongoing broker contract-note parser updates |

---

### 4. Safety-First Invariant

Expiring, cancelling, or lacking entitlement for **any** module **never** blocks:

- Risk-reducing / closing orders (`reduce_only`, `EvalOptions.IsRiskReducing = true`),
- Order cancellations (`DELETE` / `cancel_all`),
- The human stop switch (`kill` / flatten / disarm),
- Local signed audit record writes and offline `verify`,
- `paper` trading (including Order Guard on paper), or
- Offline deterministic `backtest` (`core`).

Furthermore, expiry never activates mid-session before `15:30 IST` while the venue is open (`active_until_close`), and every paid module remains inspectable via `--demo` on bundled synthetic data.

---

### 5. Uniform Enforcement Across CLI, Guard HTTP, and Console UI

All entry points call `app/internal/modules.Gate` (`Check(mod, demo, now)`, `CheckWithOptions(...)`, `CatalogStatus(now)`, `HTTPMiddleware(...)`, `WriteHTTPDenied(...)`, `FormatCLIError(...)`):

- **CLI commands** (`gauntlet`, `monitor`, `scenarios`, `tca`, `guard`) call `gate.Check(mod, demoFlag, now)` and print `modules.FormatCLIError(res)` on denial.
- **Guard HTTP endpoints** wrap module routes with `gate.HTTPMiddleware(mod, nowFn)` (or `CheckWithOptions` for broker-bound endpoints), emitting uniform `402 Payment Required` JSON payloads (`HTTPDeniedPayload`) and supporting `?demo=1` preview requests.
- **Embedded local Console UI** queries `gate.CatalogStatus(now)` to render consistent module badges (`allowed`, `grace_warning`, `active_until_close`, `locked_not_entitled`, `locked_expired`), renewal warnings, `--demo` previews, and exact `geometer-markets licence renew` instructions.

## Consequences

- **Zero container sprawl:** Traders install and upgrade one static binary; operations never debug multi-container networking or version skew between guard, drift monitor, and TCA.
- **Instant, frictionless upsell and downgrade:** Enabling an add-on in Razorpay unlocks the module on the next `licence renew` without reinstalling or restarting containers; removing an add-on leaves `guard` and all remaining modules untouched.
- **Strict safety preservation:** Module billing failures can never strand open positions, interrupt an active trading session before `15:30 IST`, or lock a trader out of their own audit trail.
- **Single source of truth:** Because CLI, HTTP Guard, and Console UI share `app/internal/modules`, module names, pricing tiers, upgrade copy, and HTTP 402 payloads cannot drift.

## Verification

- `GOPROXY=off go test -race ./app/internal/licence/...` verifies:
  - Single-module add-on and full multi-module bundle entitlements.
  - Removing one module while keeping `guard` (and anti-rollback rejection of the prior lease).
  - Intraday post-expiry `active_until_close` safety window before `15:30 IST` and post-close `locked_expired`.
  - `warn_7d`, `warn_3d`, `warn_1d`, and 7-day grace-window `grace_warning` transitions.
  - Full backward compatibility with ADR 009 12-field `gl1` leases and `gx1` emergency extensions.
  - Layer 2 broker-account binding across entitled modules and strict `modules` JSON schema validation.
- `GOPROXY=off go test -race ./app/internal/modules/...` verifies:
  - Canonical 6-module `Registry` (`Catalog()`, `Lookup()`, defensive copies, tiers, value anchors, safety invariants).
  - `Gate.Check`, `Gate.CheckWithOptions`, `Gate.CatalogStatus`, `Gate.HTTPMiddleware` (402 JSON + `?demo=1`), and `FormatCLIError`.
- `GOPROXY=off go run ./tools/cmd/layercheck` confirms zero layer or import-boundary violations across the entire Go workspace.
