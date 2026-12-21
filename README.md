# Geometer Domain Packs & Go Build Tools (`geometer-packs`)

**Reusable Apache-2.0 industry domain packs, pure-Go policy kernels, `geometer.charter/1` boundaries, and unified Go build-governance tools.**

`geometer-packs` collects Geometer's open-source vertical rule kernels and build-time governance tools in one clean Apache-2.0 repository. Every domain kernel in this repository is pure, deterministic, and offline-testable — with zero network, filesystem, clock, or third-party dependencies in its core packages.

---

## Pack Catalog

| Pack | Charter ID | Target Level | Included Components | Standalone Test Command |
| --- | --- | :---: | --- | --- |
| [`packs/commerce`](packs/commerce/) | `commerce.bounded-money-ops` | `G4` | Pure-Go `core/` (decimal, money, catalog, cart, promo, guard, mandate, claim, attest), `lint/` (ACP/UCP validator), `vectors/`, `explore/` (`geo/2` worlds), `geometer.charter.json` | `(cd packs/commerce/core && GOWORK=off go test -count=1 ./...) && (cd packs/commerce/lint && GOWORK=off go test -count=1 ./...)` |
| [`packs/markets`](packs/markets/) | `markets.order-guard` | `G4` | Pure-Go `core/` (decimal, money, risk, optrisk, optionchain, costs/india, order, ledger, sim, backtest, gauntlet, attest), `scenarios/` (13 crash scenarios), `refdata/` (NSE/BSE/broker data), `geometer.charter.json` | `(cd packs/markets/core && GOWORK=off go test -count=1 ./...)` |
| [`packs/payments`](packs/payments/) | `payments.at-most-once-payout` | `G4` | `geometer.charter.json` & fault-scenario spec for at-most-once refund & booking payouts under `timeout_after_effect` lost-reply faults (`refunddesk` model) | Validate charter against `geometer-spec` (`geometer.charter/1`) |
| [`packs/secops`](packs/secops/) | `secops.alert-triage` | `G3` | Vendor-neutral `geometer.charter.json` + pure-Go `severity_guard.go` implementing High/Critical human-handoff & disruptive containment gating | `(cd packs/secops && GOWORK=off go test -count=1 ./...)` |

## Unified Go Build-Governance Tools (`tools/`)

Module: `github.com/GeometerLabs/geometer-packs/tools` (pure Go stdlib, zero external dependencies).

Replaces duplicated per-repo copies across Commerce and Markets with one maintained, rules-parameterized toolchain:

- **`tools/cmd/layercheck`** — Enforces Go import/call purity (`deny_std`, `deny_calls`, `allow_internal`, `allow_third_party`), file-extension boundaries, and optional Python import rules via `--rules <rules.json>`. Ships verified presets for Commerce, Markets, and `geometer-packs` under `tools/layercheck/rules/`.
- **`tools/cmd/licensecheck`** — Offline third-party dependency licence scanner for Go workspaces (`go.work` or `go.mod`) and optional Python SDKs. Rejects AGPL, GPL, LGPL, MPL, and unknown/unverified licences.
- **`tools/cmd/wordcheck`** — Domain claim and wording discipline checker across Markdown, Go string literals (AST-aware), Python comments/strings, and templates via `--rules <rules.json>` or `--preset commerce|markets`.

Run the unified tools test suite:

```sh
(cd tools && GOWORK=off go test -count=1 ./...)
```

---

## Author a New Industry Pack in 10 Minutes

Follow these five steps to add a new Apache-2.0 industry domain pack under `packs/<domain>/`:

1. **Create the directory & charter (`2 min`):**
   Create `packs/<domain>/geometer.charter.json` using `"spec": "geometer.charter/1"`. Declare:
   - `owner`: accountable human role, approval system, and contact.
   - `action`: the side-effecting operation and authoritative `system_of_record`.
   - `autonomy`: explicit `allow`, `require_human`, `forbid`, and `on_unknown_outcome` (`reconcile_first` or `hold_for_human` — never blind retry).
   - `tests`: required fault classes (`timeout_after_effect`, `duplicate_delivery`, `concurrent_race`, etc.) and reproducible `runner` command.
   - `coverage`: both `covered_paths` and a non-empty `exclusions` list (honesty boundary).

2. **Initialize a pure-Go kernel (`3 min`):**
   Create `packs/<domain>/go.mod` (`module github.com/GeometerLabs/geometer-packs/packs/<domain>`) with zero external dependencies. Write your guard evaluation function taking explicit policy, request, and `now time.Time` parameters — **never** call `time.Now()`, `os`, `net`, or `math/rand`. See [`packs/secops/severity_guard.go`](packs/secops/severity_guard.go) as a minimal reference template.

3. **Write deterministic negative & boundary tests (`3 min`):**
   Add `<domain>_guard_test.go` covering:
   - Autonomous allow path within numeric/scope bounds.
   - Human-handoff trigger and bound approval verification (expired, unauthorized, and mismatched approvals must fail closed).
   - Unknown/malformed enums or missing required fields failing closed.

4. **Wire layer & wording governance (`1 min`):**
   Add your pack's purity rule to `tools/layercheck/rules/packs.rules.json` (or a dedicated `packs/<domain>/layercheck.rules.json`) and, if your industry has regulated claim restrictions, add a `wordcheck` rules JSON file.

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
