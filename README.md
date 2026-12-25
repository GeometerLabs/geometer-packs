# Geometer Domain Packs, Open-Source Agent Templates & Build Tools (`geometer-packs`)

**One Apache-2.0 home for Geometer's reusable industry domain packs (`packs/`), all 16 open-source Agent Templates and Go Shop Desk runtimes (`templates/`), and unified Go build-governance tools (`tools/`).**

Everything in `geometer-packs` is licensed under the **Apache License 2.0**, designed to be inspected, forked, tested offline, and deployed with zero cloud lock-in.

---

## Repository Overview

| Area | Path | Purpose | Quick Verification |
| --- | --- | --- | --- |
| **Industry Domain Packs** | [`packs/`](packs/) | Pure-Go deterministic policy kernels, `geometer.charter/1` boundaries, `geo/2` exploration worlds, crash scenarios, reference data, SDKs, and examples across Commerce, Markets, Payments, SecOps, and Software Factory. | See Pack Catalog below |
| **Open-Source Agent Templates** | [`templates/`](templates/README.md) | All **16 Apache-2.0 Agent Templates** for both global Builders and local Streetlist Operators, backed by **12 single-binary Go Shop Desk runtimes** (`go/cmd/...`), shared `modules/`, `prices/`, `scripts/`, and turnkey `bundle/`. | `(cd go && GOWORK=off go build ./cmd/... && GOWORK=off go test -count=1 ./...)` |
| **Unified Build-Governance Tools** | [`tools/`](tools/README.md) | Pure stdlib Go CI tools: `layercheck`, `licensecheck`, and `wordcheck` (`github.com/GeometerLabs/geometer-packs/tools`). | `(cd tools && GOWORK=off go test -count=1 ./...)` |

---

## 1. Industry Domain Packs (`packs/`)

Every pure-Go core kernel in `packs/` is deterministic and offline-testable — zero network, filesystem, wall-clock, or third-party dependencies in its core packages.

| Pack | Charter ID | Target Level | Included Components | Test Command |
| --- | --- | :---: | --- | --- |
| [`packs/commerce`](packs/commerce/) | `commerce.bounded-money-ops` | `G4` | Pure-Go `core/` (decimal, money, catalog, cart, promo, guard, mandate, claim, attest), `lint/` (ACP/UCP validator), `vectors/`, `explore/` (`geo/2` worlds), `scenarios/`, `refdata/`, `examples/`, `docs/`, `geometer.charter.json` | `(cd packs/commerce/core && GOWORK=off go test -count=1 ./...) && (cd packs/commerce/lint && GOWORK=off go test -count=1 ./...) && (cd packs/commerce/explore && GOWORK=off go test -count=1 ./...)` |
| [`packs/markets`](packs/markets/) | `markets.order-guard` | `G4` | Pure-Go `core/` (decimal, money, risk, optrisk, optionchain, costs/india, order, ledger, sim, backtest, gauntlet, attest), `scenarios/` (13 crash scenarios), `refdata/` (NSE/BSE/broker data), `sdk/python/`, `explore/` (`geo/2` world), `examples/`, `docs/`, `geometer.charter.json` | `(cd packs/markets/core && GOWORK=off go test -count=1 ./...) && (cd packs/markets/explore && GOWORK=off go test -count=1 ./...)` |
| [`packs/payments`](packs/payments/) | `payments.at-most-once-payout` | `G4` | `geometer.charter.json` & `explore/` (`geo/2` DPOR worlds for `refunddesk`, `bookings`, and `orders-jobs` lost-reply & timer races wired directly to `go/`) | `(cd packs/payments/explore && GOWORK=off go test -count=1 ./...)` |
| [`packs/secops`](packs/secops/) | `secops.alert-triage` | `G3` | Vendor-neutral `geometer.charter.json` + pure-Go `severity_guard.go` implementing High/Critical human-handoff & disruptive containment gating | `(cd packs/secops && GOWORK=off go test -count=1 ./...)` |
| [`packs/devfactory`](packs/devfactory/) | `devfactory.release-guard` | `G3` | Vendor-neutral `geometer.charter.json` + pure-Go `release_guard.go` enforcing bounded PR/test/staging work, hard forbidden blocks, CI/digest checks, protected-path & blast-radius escalation, and call-bound approvals | `(cd packs/devfactory && GOWORK=off go test -count=1 ./...)` |
| [`packs/plugins`](packs/plugins/) | `plugins.legible-agency` | `G3` | Vendor-neutral `geometer.charter.json` + pure-Go `plugins.go` implementing 10 composable Legible Agency plugins, monotone 3-place lattice composition, and 4 pre-built combined modules (`combo.active-oversight`, `combo.software-factory`, `combo.traceable-truth`, `combo.embodied-service`) | `(cd packs/plugins && GOWORK=off go test -count=1 ./...)` |

---

## 2. Open-Source Agent Templates (`templates/`)

[`templates/`](templates/README.md) is the canonical Apache-2.0 home for all **16 ready-to-run Agent Templates**, serving both **global Builders** and **local Streetlist Operators**:

- **Template Catalog (`templates/{commerce,education,support,public,community}/`)** — Settings examples, guard specs, hand-checks, tests, and localized operator sell guides (`en`, `hi`, `ml`, `kn`) across 4 categories:
  1. *Invoices, dues, and credit*: Outstanding invoice follow-up, Credit book (*khata* mode), Fee and dues collection.
  2. *Jobs, bookings, and orders*: Repair & alteration job card, Bookings, Orders (incl. bakery batch sheet), Stock orders, Shop of several parts, Free Streetlist listings.
  3. *Cohorts and support desks*: Policy-and-refund desk, Enrolment and access desk.
  4. *Village, community, and public-access learning*: Community fund book, Official letter & document checklist desk, Study explainer (Wikipedia & NCERT), Everyday English practice, Bill/warranty vault, Mandi net-price tracker.
- **12 Single-Binary Go Shop Desk Runtimes (`go/`)** — `cmd/bookings`, `cmd/orders`, `cmd/fees`, `cmd/stock-orders`, `cmd/parts`, `cmd/listings`, `cmd/refund-desk`, `cmd/jobs`, `cmd/desk`, `cmd/study`, `cmd/vault`, `cmd/mandi`.
- **Shared Runtime Modules (`modules/`)**, **Price Lists (`prices/`)**, **Hosted Demo Scripts (`scripts/`)**, and **Turnkey Deploy Bundle (`bundle/`)**.

2-command local quickstart (zero paid accounts):

```sh
(cd go && GOWORK=off go build -o bin/ ./cmd/...)
node --test templates/commerce/jobs/test/ && node templates/commerce/jobs/scripts/hand-check.ts
```

See [`templates/README.md`](templates/README.md) for the full 16-template table and operator walkthrough.

---

## 3. Unified Go Build-Governance Tools (`tools/`)

Module: `github.com/GeometerLabs/geometer-packs/tools` (pure Go stdlib, zero external dependencies).

Replaces duplicated per-repo copies across Commerce and Markets with one maintained, rules-parameterized toolchain:

- **`tools/cmd/layercheck`** — Enforces Go import/call purity (`deny_std`, `deny_calls`, `allow_internal`, `allow_third_party`), file-extension boundaries, and optional Python import rules via `--rules <rules.json>` across both `go.work` workspaces and standalone `go.mod` trees. Ships verified presets under `tools/layercheck/rules/{commerce,markets,packs}.rules.json`.
- **`tools/cmd/licensecheck`** — Offline third-party dependency licence scanner for Go workspaces (`go.work` or `go.mod`) and optional Python SDKs. Rejects AGPL, GPL, LGPL, MPL, and unknown/unverified licences.
- **`tools/cmd/wordcheck`** — Domain claim and wording discipline checker across Markdown, Go string literals (AST-aware), Python comments/strings, and templates via `--rules <rules.json>` or `--preset commerce|markets`.

Run the unified tools test suite and verify `geometer-packs` purity:

```sh
(cd tools && GOWORK=off go test -count=1 ./...)
(cd tools && GOWORK=off go run ./cmd/layercheck --root .. --rules layercheck/rules/packs.rules.json)
(cd tools && GOWORK=off go run ./cmd/layercheck --root ../packs/commerce --rules layercheck/rules/commerce.rules.json)
(cd tools && GOWORK=off go run ./cmd/layercheck --root ../packs/markets --rules layercheck/rules/markets.rules.json)
```

---

## Author a New Industry Pack in 10 Minutes

Follow these five steps to add a new Apache-2.0 industry domain pack under `packs/<domain>/`:

1. **Create the directory & charter (`2 min`):**
   Create `packs/<domain>/geometer.charter.json` using `"spec": "geometer.charter/1"` declaring `owner`, `action` (`system_of_record`), `autonomy` (`allow`, `require_human`, `forbid`, `on_unknown_outcome`), `tests`, and `coverage` (`covered_paths` + non-empty `exclusions`).
2. **Initialize a pure-Go kernel (`3 min`):**
   Create `packs/<domain>/go.mod` (`module github.com/GeometerLabs/geometer-packs/packs/<domain>`) with zero external dependencies. Pass explicit `now time.Time` parameters — **never** call `time.Now()`, `os`, `net`, or `math/rand`. See [`packs/secops/severity_guard.go`](packs/secops/severity_guard.go) as a minimal reference template.
3. **Write deterministic negative & boundary tests (`3 min`):**
   Add `<domain>_guard_test.go` covering autonomous allow bounds, bound human approvals (expired/unauthorized/mismatched fail closed), and malformed/unknown inputs.
4. **Wire layer & wording governance (`1 min`):**
   Add your pack's purity rule to `tools/layercheck/rules/packs.rules.json` (or a dedicated `packs/<domain>/layercheck.rules.json`).
5. **Verify offline & document (`1 min`):**
   ```sh
   (cd packs/<domain> && GOWORK=off go test -count=1 ./...)
   ```
   Add `packs/<domain>/README.md` summarizing invariants, test invocation, and explicit exclusions, then add a row to the Pack Catalog above.

---

## Open-Source Boundary & License

Everything in `geometer-packs` is licensed under the **Apache License 2.0** (see [`LICENSE`](LICENSE) and [`NOTICE`](NOTICE)).

Commercial control-plane services (fleet monitoring, licence issuer, metered model gateway, Trust/Decision Space review-invalidation engine, enterprise memory server) and commercial vertical application binaries/adapters live separately in `geometer-enterprise`.

See [`ARCHITECTURE.md`](ARCHITECTURE.md) for design invariants and [`PROVENANCE.md`](PROVENANCE.md) for exact source repository commit hashes.
