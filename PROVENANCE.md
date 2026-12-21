# Provenance — `geometer-packs`

This repository consolidates reusable Apache-2.0 domain kernels, linters, crash scenarios, reference data, charters, and unified Go build-governance tools from Geometer Labs' source repositories.

## Source Commits

| Target Path in `geometer-packs` | Source Repository | Source Commit | Source Path(s) | Notes |
| --- | --- | --- | --- | --- |
| `tools/layercheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` (`commerce`) / `223d18941ac20b47598a9ca3989728d72ce0f418` (`markets`) | `commerce/tools/layercheck/`, `markets/tools/layercheck/` | Verified byte-identical `check.go`, `config.go`, `load.go`, `source.go`; unified rules presets in `tools/layercheck/rules/{commerce,markets,packs}.rules.json`. |
| `tools/cmd/layercheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` / `223d18941ac20b47598a9ca3989728d72ce0f418` | `tools/cmd/layercheck/` | Unified CLI parameterized via `--rules <rules.json>`. |
| `tools/cmd/licensecheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` / `223d18941ac20b47598a9ca3989728d72ce0f418` | `tools/cmd/licensecheck/` | Unified offline scanner parameterized via `--module-prefix` / `--rules` (includes unit tests from `markets`). |
| `tools/cmd/wordcheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` / `223d18941ac20b47598a9ca3989728d72ce0f418` | `tools/cmd/wordcheck/` | Unified Markdown/Go/Python/text claim scanner parameterized via `--rules` and `--preset commerce\|markets`. |
| `packs/commerce/core/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/core/` | Pure-Go deterministic domain kernel (`decimal/` preserved intact). |
| `packs/commerce/lint/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/lint/` | Standalone stdlib-only ACP/UCP feed & profile linter. |
| `packs/commerce/vectors/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/vectors/` | Shared deterministic test vectors required by `core/catalog`. |
| `packs/commerce/explore/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/explore/` | `geo/2` state-space exploration worlds (`promo-arbitrage`, `checkout-race`). |
| `packs/markets/core/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/core/` | Pure-Go deterministic risk, options, costs, sim & attest kernel (`decimal/` preserved intact). |
| `packs/markets/scenarios/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/scenarios/` | 13 Phase 1 safety & integrity crash scenarios (`scenarios.json`). |
| `packs/markets/refdata/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/refdata/` | Dated NSE/BSE venue and broker reference data (data only). |
| `packs/payments/` | `agents` (reference) | `7dcaa8d23c17d7eb52ce1e8217a6a692bf86c509` | `agents/go/explore/refunddesk_world.go` (fault model summary) | New `geometer.charter/1` specification and fault-scenario guide summarizing the `refunddesk` lost-reply DPOR world. |
| `packs/secops/` | Original (clean-room) | — | — | Vendor-neutral `geometer.charter/1` charter and pure-Go `severity_guard.go` illustrating general SOC High/Critical human-handoff best practices. Contains zero proprietary code. |
