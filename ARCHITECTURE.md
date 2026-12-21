# Architecture — `geometer-packs`

## 1. Layered Separation Across the Geometer Ecosystem

`geometer-packs` occupies the **open domain rule, open-source agent template, and build-governance layer** of the Geometer ecosystem:

```text
geometer-spec (Apache-2.0)       ── Canonical schemas: geometer.charter/1, geo/2, geometer.envelope/1
       │
       ▼
geometer-sdk (Apache-2.0)        ── Shared Go/TS/Python primitives: geoadapter, geocontracts, geoattest, geocharter
       │
       ▼
geometer-packs (Apache-2.0)      ── Three pillars:
                                    1. packs/     — Pure-Go domain kernels, charters, linters, scenarios, refdata, geo/2 worlds, SDKs
                                    2. templates/ — 16 open-source Agent Templates, 12 Go Shop Desk runtimes, modules, prices, bundle
                                    3. tools/     — Unified Go build-governance CLIs (layercheck, licensecheck, wordcheck)
       │
       ▼
geometer-enterprise (Private)    ── Control plane (fleet, licence, model-gateway), review-engine,
                                    memory-enterprise, commercial vertical apps & live broker/OMS adapters
```

Every pack and every agent template in `geometer-packs` is usable standalone without any commercial control plane: teams can adopt a charter, embed a pure-Go policy kernel, build and self-host any of the 12 Go Shop Desk binaries, run offline verification tests, and enforce CI layer/licence/wording gates using Apache-2.0 code alone.

---

## 2. Pure-Core Determinism Invariant (`packs/*/core` & `packs/secops`)

All pure core domain packages (`packs/commerce/core/...`, `packs/markets/core/...`, `packs/secops/...`) obey strict deterministic isolation enforced by `tools/cmd/layercheck`:

- **No ambient I/O:** `net`, `net/...`, `os`, `os/...`, `io/fs`, `database/...`, `log`, `log/...`, `syscall`, `plugin`, `unsafe`, and `runtime/cgo` are denied.
- **No ambient time or entropy:** `time.Now`, `time.Since`, `time.Until`, `time.Sleep`, `time.After`, `time.AfterFunc`, `time.NewTimer`, `time.NewTicker`, `math/rand`, and `crypto/rand` are denied. Callers pass explicit timestamps (`now time.Time` or epoch milliseconds) and deterministic seeds.
- **Zero third-party dependencies:** `allow_third_party: []` in core packages ensures reproducible offline builds, minimal supply-chain surface, and easy embedding.
- **Fail closed on ambiguity:** Unrecognized kill modes, unknown severities/actions, expired approvals, and unresolved `OUTCOME_UNKNOWN` states always deny or route to human review/reconciliation — never silently allow or blindly retry.
- **Shared attestation cross-reference:** `packs/commerce/core/attest` and `packs/markets/core/attest` remain domain-owned pure-core packages to preserve zero-dependency isolation and 100% exported API compatibility with `geometer-enterprise`; both document `github.com/GeometerLabs/geometer-sdk/go/geoattest` as the canonical cross-domain Ed25519 hash-chain primitive.

---

## 3. Why Domain Decimal Arithmetic Is Intentionally Not Merged

`packs/commerce/core/decimal` and `packs/markets/core/decimal` are deliberately preserved as **separate, domain-owned packages**:

- **Commerce decimal/money** models exact minor-unit currency settlement (paise/cents), promo percentage allocations, bundle clawbacks, tax rounding, and merchant margin floors where rounding conventions match checkout & payment-gateway settlement rules.
- **Markets decimal/money** models tick-aligned exchange prices, contract lot multipliers, Indian statutory charges (STT, exchange transaction charges, SEBI turnover fees, GST, stamp duty), options Greeks, and mark-to-market PnL precision.

Merging two financial arithmetic kernels with subtly different scale, rounding, and overflow invariants across unrelated domains introduces silent cross-domain regression risk for zero real benefit. Keeping each domain's `decimal/` intact preserves its proven test suite and semantic guarantees.

---

## 4. Open-Source Agent Templates & Shop Desk Runtimes (`templates/`)

`templates/` unifies the entire Apache-2.0 agent template catalog and single-binary Go runtime stack under one tree:

- **Catalog (`templates/{commerce,education,support,public,community}/`)** — Preserves the `<domain>/<template>/` layout consumed directly by documentation pipelines (e.g. `geometer-docs/scripts/pull-agents.mjs`) and Streetlist operator tooling.
- **Single-binary Go runtimes (`go/`)** — Compiles 12 zero-CGO shop desk binaries (`cmd/bookings`, `cmd/orders`, `cmd/fees`, `cmd/stock-orders`, `cmd/parts`, `cmd/listings`, `cmd/refund-desk`, `cmd/jobs`, `cmd/desk`, `cmd/study`, `cmd/vault`, `cmd/mandi`) backed by SQLite and deterministic clocks.
- **Shared modules, price sheets, demo scripts, and deploy bundle (`modules/`, `prices/`, `scripts/`, `bundle/`)** — Sibling directories matching every template's relative TypeScript module imports (`../../../../modules/...`), hosting stand-in services for offline local testing, transparent cost sheets (`en`, `hi`, `ml`, `kn`), browser demo builds (`scripts/build-demo.ts`), and turnkey deployment/backup CLIs.

---

## 5. `geo/2` Exploration Worlds (`packs/*/explore/`)

Each domain pack's `explore/` module is an isolated Go module so exploration harnesses never pollute production binaries or pure-core `go.mod` files:

- **`packs/payments/explore/`** — Wires `geometer-sdk/go` (`geoadapter`, `geocontracts`) directly onto `go/` (`../../../go`) for `refunddesk`, `bookings`, and `orders-jobs` DPOR lost-ack and timer races.
- **`packs/commerce/explore/`** — Wires `geometer-sdk/go` and `packs/commerce/{core,lint}` together with `geometer-enterprise/verticals/commerce-app` (`explorebridge` & `adapters/ports`) for `promo-arbitrage` and `checkout-race` worlds.
- **`packs/markets/explore/`** — Wires `geometer-sdk/go` and `packs/markets/core` together with `geometer-enterprise/verticals/markets-app` (`stresscheck`) for the Markets pre-trade risk DPOR world.

Zero `explore/` modules reference deprecated `monorepo/` or legacy standalone `commerce/`/`markets/`/`agents/` paths.

---

## 6. Unified Build-Governance Tools (`tools/`)

Previously, `commerce/tools/` and `markets/tools/` carried near-identical copies of `layercheck`, `licensecheck`, and `wordcheck` differing only in module prefix and domain wording rules.

In `geometer-packs/tools`:

- `layercheck` loads repository-specific architecture constraints from `--rules <rules.json>` (with shipped presets in `tools/layercheck/rules/`), supporting both `go.work` workspaces and standalone multi-module `go.mod` trees.
- `licensecheck` accepts `--module-prefix <prefix>` or `--rules <rules.json>` and inspects both `go.work` workspaces and single-module `go.mod` repositories offline.
- `wordcheck` loads prohibited claim terms, exemptions, scan targets, and allowlists from `--rules <rules.json>` or built-in `--preset commerce|markets`.

All three binaries share one stdlib-only Go module (`github.com/GeometerLabs/geometer-packs/tools`) with unit tests covering Commerce, Markets, and custom pack configurations.
