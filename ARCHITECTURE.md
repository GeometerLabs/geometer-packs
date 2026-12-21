# Architecture — `geometer-packs`

## 1. Layered Separation Between Open Packs and Commercial Runtime

`geometer-packs` occupies the **pure domain rule & build-governance layer** of the Geometer ecosystem:

```text
geometer-spec (Apache-2.0)       ── Canonical schemas: geometer.charter/1, geo/2, geometer.envelope/1
       │
       ▼
geometer-packs (Apache-2.0)      ── Pure-Go domain kernels, charters, linters, crash scenarios, unified Go build tools
       │
       ▼
geometer-enterprise (Private)    ── Control plane (fleet, licence, model-gateway), review-engine,
                                    memory-enterprise, commercial vertical apps & live broker/OMS adapters
```

Every pack in `geometer-packs` is usable standalone without any commercial control plane: teams can adopt a charter, embed the pure-Go policy kernel, run offline verification tests, and enforce CI layer/licence/wording gates using Apache-2.0 code alone.

---

## 2. Pure-Core Determinism Invariant

All core domain packages (`packs/commerce/core/...`, `packs/markets/core/...`, `packs/secops/...`) obey strict deterministic isolation enforced by `tools/cmd/layercheck`:

- **No ambient I/O:** `net`, `net/...`, `os`, `os/...`, `io/fs`, `database/...`, `log`, `log/...`, `syscall`, `plugin`, `unsafe`, and `runtime/cgo` are denied.
- **No ambient time or entropy:** `time.Now`, `time.Since`, `time.Until`, `time.Sleep`, `time.After`, `time.NewTimer`, `time.NewTicker`, `math/rand`, and `crypto/rand` are denied. Callers pass explicit timestamps (`now time.Time` or epoch milliseconds) and deterministic seeds.
- **Zero third-party dependencies:** `allow_third_party: []` in core packages ensures reproducible offline builds, minimal supply-chain surface, and easy embedding.
- **Fail closed on ambiguity:** Unrecognized kill modes, unknown severities/actions, expired approvals, and unresolved `OUTCOME_UNKNOWN` states always deny or route to human review/reconciliation — never silently allow or blindly retry.

---

## 3. Why Domain Decimal Arithmetic Is Intentionally Not Merged

`packs/commerce/core/decimal` and `packs/markets/core/decimal` are deliberately preserved as **separate, domain-owned packages**:

- **Commerce decimal/money** models exact minor-unit currency settlement (paise/cents), promo percentage allocations, bundle clawbacks, tax rounding, and merchant margin floors where rounding conventions match checkout & payment-gateway settlement rules.
- **Markets decimal/money** models tick-aligned exchange prices, contract lot multipliers, Indian statutory charges (STT, exchange transaction charges, SEBI turnover fees, GST, stamp duty), options Greeks, and mark-to-market PnL precision.

Merging two financial arithmetic kernels with subtly different scale, rounding, and overflow invariants across unrelated domains introduces silent cross-domain regression risk for zero real benefit. Keeping each domain's `decimal/` intact preserves its proven test suite and semantic guarantees.

---

## 4. Unified Build-Governance Tools (`tools/`)

Previously, `commerce/tools/` and `markets/tools/` carried near-identical copies of `layercheck`, `licensecheck`, and `wordcheck` differing only in module prefix and domain wording rules.

In `geometer-packs/tools`:

- `layercheck` loads repository-specific architecture constraints from `--rules <rules.json>` (with shipped presets in `tools/layercheck/rules/`).
- `licensecheck` accepts `--module-prefix <prefix>` or `--rules <rules.json>` and inspects both `go.work` workspaces and single-module `go.mod` repositories offline.
- `wordcheck` loads prohibited claim terms, exemptions, scan targets, and allowlists from `--rules <rules.json>` or built-in `--preset commerce|markets`.

All three binaries share one stdlib-only Go module (`github.com/GeometerLabs/geometer-packs/tools`) with unit tests covering Commerce, Markets, and custom pack configurations.
