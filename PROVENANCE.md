# Provenance — `geometer-packs`

This repository consolidates reusable Apache-2.0 industry domain packs, all 16 open-source Agent Templates and Go Shop Desk runtimes, and unified Go build-governance tools from Geometer Labs' source repositories.

## Source Commits

| Target Path in `geometer-packs` | Source Repository | Source Commit | Source Path(s) | Notes |
| --- | --- | --- | --- | --- |
| `tools/layercheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` (`commerce`) / `223d18941ac20b47598a9ca3989728d72ce0f418` (`markets`) | `commerce/tools/layercheck/`, `markets/tools/layercheck/` | Verified byte-identical `check.go`, `config.go`, `load.go`, `source.go`; extended `load.go` with standalone `go.mod` discovery fallback; unified rules presets in `tools/layercheck/rules/{commerce,markets,packs}.rules.json`. |
| `tools/cmd/layercheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` / `223d18941ac20b47598a9ca3989728d72ce0f418` | `tools/cmd/layercheck/` | Unified CLI parameterized via `--rules <rules.json>`. |
| `tools/cmd/licensecheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` / `223d18941ac20b47598a9ca3989728d72ce0f418` | `tools/cmd/licensecheck/` | Unified offline scanner parameterized via `--module-prefix` / `--rules` (includes unit tests from `markets`). |
| `tools/cmd/wordcheck/` | `commerce` & `markets` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` / `223d18941ac20b47598a9ca3989728d72ce0f418` | `tools/cmd/wordcheck/` | Unified Markdown/Go/Python/text claim scanner parameterized via `--rules` and `--preset commerce\|markets`. |
| `templates/{commerce,education,support,public,community}/`, `templates/SELL-GUIDE.md` | `agents` | `7dcaa8d23c17d7eb52ce1e8217a6a692bf86c509` | `agents/templates/` | All 16 Apache-2.0 Agent Templates + community design specs, preserving `<domain>/<template>/` layout for docs & Streetlist tooling. |
| `templates/go/` | `agents` | `7dcaa8d23c17d7eb52ce1e8217a6a692bf86c509` | `agents/go/` (excluding `bin/` and `explore/`) | 12 single-binary Go Shop Desk runtimes (`cmd/bookings`, `cmd/orders`, `cmd/fees`, `cmd/stock-orders`, `cmd/parts`, `cmd/listings`, `cmd/refund-desk`, `cmd/jobs`, `cmd/desk`, `cmd/study`, `cmd/vault`, `cmd/mandi`). Test fixture paths updated for `templates/` layout. |
| `templates/modules/`, `templates/prices/`, `templates/bundle/` | `agents` | `7dcaa8d23c17d7eb52ce1e8217a6a692bf86c509` | `agents/modules/`, `agents/prices/`, `agents/bundle/` | Shared runtime modules, dated price lists, and turnkey operator deploy bundle (zero `node_modules` or binaries). |
| `packs/commerce/core/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/core/` | Pure-Go deterministic domain kernel (`decimal/` preserved intact; `attest/` cross-references `geometer-sdk/go/geoattest`). |
| `packs/commerce/lint/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/lint/` | Standalone stdlib-only ACP/UCP feed & profile linter. |
| `packs/commerce/vectors/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/vectors/` | Shared deterministic test vectors required by `core/catalog`. |
| `packs/commerce/explore/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/explore/` | `geo/2` state-space exploration worlds (`promo-arbitrage`, `checkout-race`), rewired to `geometer-sdk/go` and `geometer-enterprise/verticals/commerce-app`. |
| `packs/commerce/{scenarios,refdata,examples,docs}/` | `commerce` | `bfe39a62f9b49b77affad81734b2b597daefd6c4` | `commerce/{scenarios,refdata,examples,docs}/` | Commerce scenarios, gateway/protocol schemas (`ACP`, `AP2`, `UCP`), sidecar examples, and architecture ADRs. |
| `packs/markets/core/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/core/` | Pure-Go deterministic risk, options, costs, sim & attest kernel (`decimal/` preserved intact; `attest/` cross-references `geometer-sdk/go/geoattest`). |
| `packs/markets/scenarios/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/scenarios/` | 13 Phase 1 safety & integrity crash scenarios (`scenarios.json`). |
| `packs/markets/refdata/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/refdata/` | Dated NSE/BSE venue and broker reference data (data only). |
| `packs/markets/explore/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/explore/` | `geo/2` state-space exploration world, rewired to `../core`, `geometer-sdk/go`, and `geometer-enterprise/verticals/markets-app`. |
| `packs/markets/{sdk/python,examples,docs}/` | `markets` | `223d18941ac20b47598a9ca3989728d72ce0f418` | `markets/{sdk/python,examples,docs}/` | Python strategy & guard SDK (zero `.venv`/`__pycache__`), Go/Python examples, and architecture ADRs. |
| `packs/payments/explore/` | `agents` | `7dcaa8d23c17d7eb52ce1e8217a6a692bf86c509` | `agents/go/explore/` | `geo/2` DPOR worlds for `refunddesk`, `bookings`, and `orders-jobs`, rewired to `../../../templates/go` and `geometer-sdk/go`. |
| `packs/payments/geometer.charter.json` | Original (derived from `refunddesk_world.go`) | `7dcaa8d23c17d7eb52ce1e8217a6a692bf86c509` | `agents/go/explore/refunddesk_world.go` | `geometer.charter/1` specification codifying the `refunddesk` lost-reply DPOR invariants. |
| `packs/secops/` | Original (clean-room) | — | — | Vendor-neutral `geometer.charter/1` charter and pure-Go `severity_guard.go` illustrating general SOC High/Critical human-handoff best practices. Contains zero proprietary code. |
