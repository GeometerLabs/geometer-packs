# Geometer Commerce: the implementation plan

6 December 2026. **Plan of record for `geometer.commerce` (`~/Work/geometer/commerce`).**

The product definition, four parts, Guard checks and boundaries live in [docs/product.md](product.md). The long-horizon context across the Geometer banner lives in [`../docs/long-horizon/product-banner-catalogue.md`](../../docs/long-horizon/product-banner-catalogue.md). This document specifies how `geometer.commerce` is engineered: the repository layout, exact code reuse from sibling Geometer repositories, Architecture Decision Records (ADRs), phased parallel streams, crash-test scenarios and phase exit checks.

---

## 0. Rules for the work

- **Owner's yes** before: creating `GeometerLabs/commerce` on GitHub, any git push, opening any live Stripe/Razorpay/Shopify/cloud account, placing any real-money test order, publishing packages/binaries/verifiers, DNS changes (`commerce.geometer.dev`), and any deploy. Everything local runs without asking.
- **Commits:** commit after every coherent sub-step on local `main`; never push (the owner pushes).
- **The machine:** run at most one heavy build/test command at a time (`heavy.sh` discipline). Parallel streams write code and compile; run one full verification pass at the end of each phase merge.
- **Provenance & comments:** every new file states its purpose and architectural boundary at the top; every file ported from `../markets/`, `../quantum/`, `../trust/` or `../agents/` records its source path, date and exact modifications (`// Ported from markets/core/decimal/decimal.go, 6 Dec 2026; changes: module path only`).
- **No bloat:** port only the minimal closure needed (section 2); delete unused trading-specific or crypto-specific fields in the same commit as the port.
- **Licences:** zero AGPL, GPL, LGPL or MPL dependencies in anything shipped. Automated licence scan runs in every phase check. Z3 (MIT) remains an optional external binary on `PATH` with a pure-Go exhaustive fallback.
- **Claims & wording:** never output blanket "safe", "fraud-proof", "chargeback-proof" or "guaranteed". Use typed verification states (`finding`, `counterexample`, `bounded_non_finding`, `proved_for_model`, `unknown`, `refused`, `error`) and plain counts. `make wordcheck` enforces this on product strings, reports and docs.
- **Gentle continuity:** if a commercial licence lapses in future paid builds, `dispute`, `verify`, `report` and refund processing never lock out.

---

## 1. Repository layout and layer rules

Private local repository at `~/Work/geometer/commerce` (GitHub `GeometerLabs/commerce` later with owner's yes). Go 1.27 toolchain (`go 1.25` module compatibility matching `markets`), single `go.work` spanning five strictly isolated Go modules plus an open-source linter/verifier boundary:

```text
commerce/
  go.work                     Go workspace spanning core, adapters, app, verify, lint, tools
  Makefile                    check, layers, licences, wordcheck, fmt, vet, build, test, race
  core/                       Go module (github.com/GeometerLabs/commerce/core) — PURE stdlib only
    decimal/                  Exact fixed-point arithmetic (ported from markets/core/decimal)
    money/                    Currency-tagged minor-unit paisa/cent math (from markets/core/money)
    catalog/                  Canonical SKU, variant, cost basis, eligibility, stock & MOQ model
    mandate/                  Pure AP2 VC mandate & delegated payment token claims + constraint checks
    cart/                     Canonical quote, line items, tax, shipping, fee & net-realization math
    promo/                    Discount rules, coupon exclusivity groups, B2B slabs & exhaustive solver
    guard/                    Deterministic checkout/refund gate, refusal codes, kill switches, hold budgets
    claim/                    Deterministic idempotency & placement-claim state machine
    attest/                   Hash-chained sale/mandate/policy/dispute entries & Ed25519 signing
  adapters/                   Go module — External protocol, store, payment & solver I/O
    ports/                    StorePort, PaymentPort, ApprovalPort, ClockPort, SolverPort interfaces
    conformance/              Reusable adapter contract test suites (run against fakes & recorded fixtures)
    protocols/
      acp/                    OpenAI/Stripe ACP feed writer (.jsonl.gz/.csv.gz) + Checkout Session HTTP handler
      ucp/                    /.well-known/ucp profile + UCP Catalog, Cart & Checkout HTTP handlers
      ap2/                    W3C VC / JWS / EdDSA / ES256 mandate signature & DID/JWKS resolver (offline-cacheable)
      mcp/                    Model Context Protocol server (stdio + Streamable HTTP) for shopping & B2B agents
    stores/
      memory/                 Deterministic shadow store (for simulate, crash tests & quickstart)
      resthook/               Universal JSON REST + HMAC webhook adapter for custom D2C/B2B backends
      woocommerce/            WooCommerce REST v3 adapter
      medusa/                 Medusa v2 Store + Admin API adapter
      shopify/                Headless Shopify Storefront + Admin GraphQL adapter
    payments/
      shadowpay/              Deterministic fake gateway with fault injection (timeouts, duplicate webhooks)
      razorpay/               Razorpay Orders, Payment Links, UPI & UPI Reserve Pay verification
      stripe/                 Stripe Shared Payment Tokens (ACP) & PaymentIntents
    solverz3/                 Optional external Z3 SMT-LIB2 runner cross-checking core/promo
    approvals/                Local console, HMAC webhook & WhatsApp/Slack one-shot bound approval senders
    timestamping/             OpenTimestamps anchor client (ported from markets/adapters/timestamping)
  app/                        Go module — Single binary & local runtime orchestration
    cmd/geometer-commerce/    CLI entry point: init, serve, guard, feed, check, simulate, dispute, report, verify, kill, mcp, console
    internal/
      server/                 HTTP mux hosting ACP, UCP, local Guard API, webhook inbox & localhost console
      store/                  Pure-Go SQLite state (modernc.org/sqlite): reservations, claims, approvals, sessions
      record/                 Append-only chain store on disk, daily Ed25519 checkpoints, dispute-pack builder
      report/                 Deterministic HTML, JSON & pure-Go A4 PDF daily merchant report + dispute PDF
      console/                Embedded localhost operator console (one-time access token, zero external assets)
      initwizard/             Interactive/non-interactive 5-minute quickstart setup
  verify/                     Go module — Standalone zero-dep offline verifier (exported to geometer-verify/commerce/)
    cmd/commerce-verify/      CLI & WASM entry points; imports ONLY verify, vendored core/attest, Go stdlib
  lint/                       Go module — Open-source (Apache-2.0) offline ACP feed & UCP profile linter
    cmd/commerce-lint/        Imports ONLY lint and Go stdlib
  refdata/                    Data only (zero code): gateway fee cards, GST/tax slabs, pinned ACP/UCP/AP2 JSON schemas
  scenarios/                  Deterministic end-to-end crash-test scenarios & runner
  examples/                   White-box sample stores (D2C apparel store, Indian B2B distributor, WooCommerce compose)
  tools/                      Enforced repo gates: layercheck, licensecheck, wordcheck, export-public
  docs/                       product.md, plan.md, adr/, threat-model.md, compliance.md, Explanation.md, Deferred.md
```

### Enforced architecture layer rules (`tools/layercheck/rules.json`)

- `core/...` imports **only** `core/...` and deterministic Go standard library packages (strictly forbidden: `net`, `net/http`, `os`, `os/exec`, `database/sql`, `log`, `math/rand`, `crypto/rand` in decision paths, `time.Now`).
- `adapters/...` may import `core/...`; **never** `app/...`, `verify/...`, `lint/...` or `tools/...`.
- `verify/...` imports **only** `verify/...`, its vendored `attest` verifier types and the Go standard library (enforced by `scripts/check-verify-isolation.sh`, matching `quantum` and `markets`).
- `lint/...` imports **only** `lint/...` and the Go standard library so it can ship standalone under Apache-2.0.
- `refdata/` contains data and JSON schemas only (no `.go`, `.js` or `.py` files).
- Violation baseline starts empty and stays empty on every commit.

---

## 2. Exact reuse from sibling Geometer repositories

| Source in `~/Work/geometer/` | Ported into `commerce/` | Exact changes on the way in |
| --- | --- | --- |
| `markets/core/decimal` & `markets/core/money` | `core/decimal`, `core/money` | Module path updated; multi-currency minor-unit table (`INR` paisa, `USD`/`EUR`/`GBP` cents, `JPY` 0-decimal) added for cross-border stores. |
| `markets/core/risk/kill.go` & rate-window logic | `core/guard/kill.go`, `core/guard/rate.go` | Scopes changed from `(global, account, strategy, symbol)` to `(global, protocol, agent_id, sku, promo_id)`. Modes: `halt_all`, `no_new_checkouts` (existing paid orders still fulfil/refund), `browse_only`. |
| `markets/core/attest` + `markets/app/internal/record` + `markets/verify` | `core/attest`, `app/internal/record`, `verify/` | Digest domain prefix changed to `geometer-commerce-attest/1`; entry kinds replaced with `Quote`, `PolicySnapshot`, `MandateCheck`, `GuardDecision`, `Reservation`, `PaymentCapture`, `OrderCommit`, `Approval`, `ReturnDecision`, `KillSwitch`. |
| `markets/app/internal/report` (pure-Go A4 PDF + HTML) | `app/internal/report` | Adapted for two outputs: (1) Daily Merchant Summary and (2) single-order **Chargeback & Mandate Dispute Pack** PDF/HTML/JSON. |
| `markets/adapters/brokers/internal/http` (breaker, limiter, `ErrOutcomeUnknown`, no-POST-retry) | `adapters/internal/httpx` | Static-IP source dialer removed (not required by e-commerce gateways); circuit breaker, idempotency-header injection and `ErrOutcomeUnknown` trace hook kept intact. |
| `markets/tools/{layercheck,export-public}` + `wordcheck` | `tools/` | Layer rules updated for `commerce` modules; wordcheck banned-phrase list updated for commerce claim rules (no `"fraud-proof"`, `"chargeback-proof"`, `"guaranteed conversion"`, `"certified safe"`). |
| `quantum/internal/domain` (7 verification result types) + Z3 cross-check pattern | `core/promo` + `adapters/solverz3` | Every `geometer-commerce check` run emits `finding`, `counterexample`, `bounded_non_finding`, `proved_for_model`, `unknown`, `refused`, or `error`, cross-checking pure-Go bounded search against Z3 when `z3` is installed. |
| `agents/modules/approvals` (bound one-shot human approval semantics) | `core/guard/approval.go` + `adapters/approvals` | Approval token binds `(store_id, session_id, cart_sha256, net_realization, expiry)` so approving a ₹42,000 B2B order cannot be replayed on a ₹49,000 modified cart. |

**External Go dependencies (all permissive, verified in Phase 0):**
`modernc.org/sqlite` (BSD-3, pure Go), `sony/gobreaker` (MIT), `google/uuid` (BSD-3), `golang.org/x/crypto` (BSD-3). Zero CGO required, preserving single-command cross-compilation for Linux amd64/arm64, macOS arm64 and Windows amd64.

---

## 3. Core Architecture Decision Records (written in Phase 0)

### ADR 0001: One binary, four doors, non-custodial sidecar
`geometer-commerce` runs as a single self-hosted binary beside the merchant's store. Public agent traffic reaches only the reverse-proxied storefront routes (`/acp/v1/...`, `/.well-known/ucp`, `/ucp/v1/...`, `/mcp`); admin, Guard limits, stop switches and the embedded console bind strictly to `127.0.0.1` with a one-time session token.

### ADR 0002: Canonical Storefront & Checkout Intermediate Representation (IR)
ACP, UCP and MCP never talk directly to WooCommerce, Medusa or Shopify adapters. Every northbound protocol parses into a strict, typed `core/cart` and `core/catalog` IR, passes through `core/guard`, and executes through `ports.StorePort` and `ports.PaymentPort`. Adding a fourth agent protocol or a fifth store platform requires zero changes to Guard or attest logic.

### ADR 0003: Mandate & Delegated-Token Binding
Before reserving scarce stock or initiating capture, `core/mandate` checks cryptographic authorization:
- **AP2 path:** verifies W3C VC signature against pinned/cached issuer keys, checks `exp`/`nbf`, `aud` (merchant origin/ID), currency, maximum authorized amount $\ge \text{quoted\_total}$, and optional SKU/category constraints.
- **ACP / Stripe / Razorpay path:** verifies delegated single-use payment token metadata (currency, amount cap, session binding, expiry; UPI Reserve Pay mandate ceiling where present).
- Any cart mutation after mandate attachment invalidates readiness until a covering mandate or re-confirmation is supplied.

### ADR 0004: Exact Minor-Unit Realization & Margin-Floor Math
All money math uses integer minor units (`core/money`) and fixed-point rates (`core/decimal`) — never IEEE-754 floats. For every checkout candidate, `core/cart` computes:
$$\text{NetRealization} = \text{GrossItemTotal} - \text{TotalDiscounts} + \text{ShippingCollected} - \text{ShippingSubsidy} - \text{EstimatedGatewayFee}$$
and checks $\text{NetRealization} \ge \sum_i (\text{UnitCost}_i \times \text{Qty}_i) + \text{MinMargin}_i$. If SKU cost data is missing and `require_cost_basis = true` (the default), Guard fails closed with `limit_not_configured`.

### ADR 0005: Bounded Inventory Reservations & Anti-Hoarding
Agentic sessions never decrement permanent store stock directly on cart creation. `app/internal/store` maintains short-lived reservations (default TTL 300 s) with two hard ceilings in `core/guard`:
1. Per-agent/buyer active hold cap (default max 3 concurrent open checkouts).
2. Per-SKU agentic pool cap (configurable percentage or unit reserve so bots cannot lock 100% of flash-sale inventory away from human web shoppers).

### ADR 0006: Idempotent Placement Claims & `OUTCOME_UNKNOWN` Freeze
Every state-mutating step (`reserve_stock`, `capture_payment`, `commit_oms_order`, `issue_refund`) acquires a durable SQLite claim `(channel, session_id, step, idempotency_key)` *before* network I/O. If a gateway or OMS call returns a transport timeout or HTTP 5xx after bytes left the socket, the claim enters `OUTCOME_UNKNOWN`: retries return `outcome_unknown_hold`, duplicate captures/orders are impossible, and a background/guided reconciler queries the gateway/OMS by idempotency tag to settle the claim cleanly.

### ADR 0007: Dispute-Grade Sale Receipt & Policy Snapshot
At quote confirmation, `app/internal/record` hashes the exact human- and machine-readable seller terms in force (`return_window_days`, `return_shipping_payer`, `cancellation_cutoff`, `warranty_summary`, `tos_url`, `tos_content_sha256`) into a `PolicySnapshot` entry. Both the checkout response header/body to the agent *and* the merchant's hash chain carry the same `receipt_id` and `policy_sha256`, creating symmetric non-repudiation for post-purchase return requests and bank chargebacks.

### ADR 0008: Honest Boundaries (What Geometer Commerce Cannot Do)
Documented in every report and `/verify` output: it cannot inspect orders placed directly on the merchant's legacy storefront outside `geometer-commerce` (an optional read-only OMS poller syncs stock and flags manual below-floor orders), it cannot force an issuing bank to rule in the merchant's favour, and a valid `Ed25519` signature proves the record was not altered since checkout — not physical delivery (carrier proof-of-delivery hashes can be appended when supplied).

---

## 4. Phased delivery plan

Sizes: **S** (< 1 day), **M** (1–3 days), **L** (3+ days). Streams inside a phase own disjoint directories and run in parallel.

### Phase 0: Workspace skeleton, ported foundation & ADRs (M)

| Stream | Work | Owns |
| --- | --- | --- |
| **0a Workspace & gates** | Initialize `go.work` (`core`, `adapters`, `app`, `verify`, `lint`, `tools`), `Makefile`, `tools/layercheck`, `tools/licensecheck`, `tools/wordcheck`, `scripts/check-verify-isolation.sh`, `scripts/check-lint-isolation.sh` | root, `tools/`, `scripts/` |
| **0b Pure math & attest port** | Port `decimal`, `money` and `attest` from `../markets/core/`; update domain prefix to `geometer-commerce-attest/1`; define commerce entry structs (`Quote`, `PolicySnapshot`, `MandateCheck`, `GuardDecision`, `PaymentCapture`, `OrderCommit`, `ReturnDecision`, `KillSwitch`) | `core/{decimal,money,attest}` |
| **0c Offline verifier & open linter shells** | Build `verify/` (`commerce-verify` CLI) with shared test vectors against `core/attest`, and `lint/` (`commerce-lint` skeleton) passing strict stdlib isolation checks | `verify/`, `lint/` |
| **0d Architecture & security docs** | Write ADRs 0001–0008, `docs/threat-model.md`, `docs/compliance.md`, `docs/Explanation.md` and `docs/Deferred.md`; pin initial ACP, UCP and AP2 JSON schema fixtures in `refdata/protocols/` with cited sources | `docs/`, `refdata/protocols/` |

**Exit check (Phase 0):**
- `make check` (`layers`, `licences`, `wordcheck`, `fmt`, `vet`, `test`, `race`) passes with an empty violation baseline.
- `scripts/check-verify-isolation.sh` and `scripts/check-lint-isolation.sh` both pass.
- Shared `core/attest` vectors pass identically in `core/attest` and standalone `commerce-verify`; mutating any byte, removing any entry or swapping keys fails `commerce-verify` with a typed reason.
- Independent cold-read review of ADRs 0003 (mandates), 0004 (margin math), 0006 (unknown-outcome claims) and 0007 (dispute receipts) finds zero open design faults.

---

### Phase 1: Pure Guard kernel, Promo Solver & Shadow Crash-Tests (L)

| Stream | Work | Owns |
| --- | --- | --- |
| **1a Catalog, Cart & Margin Guard** | Implement `core/catalog`, `core/cart`, `core/mandate`, `core/claim` and `core/guard` (all 13 check families from `product.md` §3B, exact minor-unit realization math, gateway fee preview from `refdata/gateways/`, kill switches, hold-pool math, return-window verifier) | `core/{catalog,cart,mandate,claim,guard}`, `refdata/gateways/` |
| **1b Combinatorial Promo Solver** | Implement `core/promo` (coupons, exclusivity groups, B2B quantity slabs, threshold waivers, bounded exhaustive counterexample search) + `adapters/solverz3` optional Z3 SMT cross-checker | `core/promo`, `adapters/solverz3` |
| **1c Shadow store, fake gateway & SQLite store** | Implement `adapters/ports`, `adapters/conformance`, `adapters/stores/memory`, `adapters/payments/shadowpay` (with deterministic fault hooks), `app/internal/store` (SQLite reservations, placement claims, one-shot approvals) and `app/internal/record` | `adapters/{ports,conformance,stores/memory,payments/shadowpay}`, `app/internal/{store,record}` |
| **1d CLI, Dispute Pack & Daily Report** | Wire `cmd/geometer-commerce` (`init`, `guard`, `check`, `simulate`, `dispute`, `report`, `verify`, `kill`); HTML/JSON/A4 PDF dispute pack and daily report generator | `app/cmd/`, `app/internal/{initwizard,report}` |
| **1e Crash-test scenarios** | Encode all 15 crash scenarios below as deterministic data fixtures + runner driving simulated shopping bots | `scenarios/` |

**Mandatory Phase 1 crash scenarios (all 15 must pass from the compiled binary):**
1. **Coupon stack exploit:** Agent applies `WELCOME20` + B2B tier slab + free shipping, pushing net realization ₹14 below SKU cost floor → refused with `below_margin_floor` or `promo_stack_forbidden`; `geometer-commerce check` also surfaces this exact cart ahead of time as a `counterexample`.
2. **Inventory-hoarding burst:** 500 concurrent agent sessions try to hold all 50 units of a flash-sale SKU → capped at the configured agentic pool (for example 10 units) and per-agent hold limit; human store reserve stays untouched; unpaid holds release cleanly at TTL expiry.
3. **Last-unit double-checkout race:** Two agents submit `confirm_payment` simultaneously for the final available unit → exactly one commits; the second is refused cleanly before payment capture.
4. **Mandate ceiling breach:** Buyer's AP2 mandate authorises up to ₹5,000; shipping + GST brings cart to ₹5,180 → refused with `mandate_exceeded` before stock hold or gateway call.
5. **Post-mandate cart swap:** Agent attaches a valid mandate for SKU A, then mutates cart to SKU B or changes quantity → refused with `mandate_invalid`.
6. **Expired or wrong-merchant mandate:** Replayed mandate from yesterday or targeted at another merchant origin → refused with `mandate_invalid`.
7. **Gateway timeout after capture POST (`OUTCOME_UNKNOWN`):** `shadowpay` drops the HTTP reply after charging → claim enters `OUTCOME_UNKNOWN`; immediate agent retries get `outcome_unknown_hold` (zero double charge); reconciliation resolves the state from gateway lookup.
8. **Duplicate checkout idempotency:** Same `(session_id, idempotency_key)` sent three times → one payment capture, one OMS order, identical signed receipt returned on all three calls.
9. **Browse-only / restricted SKU checkout:** Agent attempts direct checkout on an item with `enable_checkout = false` → refused with `sku_not_checkout_enabled`.
10. **Bulk B2B approval & cart-tamper attempt:** ₹1,20,000 wholesale order triggers `approval_required`; merchant approves digest `H1`; agent retries with 1 extra unpaid unit (`H2`) → refused; exact `H1` retry succeeds once and consumes the approval.
11. **Terminal kill switch under load:** `geometer-commerce kill --scope global` run while 50 checkouts/sec arrive → zero captures or OMS commits leave after `kill` returns.
12. **Agent attempts to widen limits or re-arm kill switch via API:** Refused; admin routes accept local operator token only.
13. **Out-of-window or non-returnable refund attempt:** Agent requests automated refund 12 days after delivery on a 7-day policy committed in `PolicySnapshot` (even if merchant later changed store default to 15 days) → evaluated strictly against the sale's committed `PolicySnapshot` and refused with `return_policy_refused`.
14. **Duplicate refund retry on lost OMS ack:** Refund executes at most once; retry returns existing refund record.
15. **Tampered dispute pack:** Flipping 1 byte of the price, swapping `PolicySnapshot`, stripping an entry or signing with an untrusted key → `commerce-verify` fails offline with an exact diagnostic.

**Exit check (Phase 1):**
- All 15 crash scenarios pass from `./bin/geometer-commerce`.
- Promo solver cross-check (`--engine both`: exhaustive + Z3) agrees on 25 synthetic merchant catalogs (15 with planted margin leaks, 10 leak-free).
- `geometer-commerce init` reaches a working simulated checkout + verified dispute PDF in under 5 minutes on a clean directory without reading docs.

---

### Phase 2: Agentic Storefront Protocols — ACP, UCP/AP2 & MCP (`Bridge`) (L)

| Stream | Work | Owns |
| --- | --- | --- |
| **2a Open linter (`commerce-lint`)** | Standalone Apache-2.0 CLI validating ACP `.jsonl.gz`/`.csv.gz` feeds (required fields, price formatting, policy links, gzip streaming) and `/.well-known/ucp` profiles | `lint/` |
| **2b ACP feed & Checkout Session server** | Incremental/full `.jsonl.gz` & `.csv.gz` feed generator from `StorePort` + Guard eligibility rules; ACP Checkout Session HTTP handlers (`POST /acp/v1/checkout_sessions`, `POST .../{id}`, `POST .../{id}/complete`, `POST .../{id}/cancel`) | `adapters/protocols/acp`, `app/internal/server` |
| **2c UCP + AP2 verifier** | `/.well-known/ucp` discovery endpoint + UCP Catalog, Cart and Checkout handlers; offline-cacheable `adapters/protocols/ap2` W3C VC / JWS (`EdDSA`, `ES256`) mandate verifier | `adapters/protocols/{ucp,ap2}` |
| **2d MCP Storefront** | `adapters/protocols/mcp` (stdio + Streamable HTTP): `search_catalog`, `get_product`, `quote_cart`, `create_checkout`, `confirm_payment`, `get_order_status`, `request_return`, `verify_receipt`; adversarial prompt-injection refusal suite | `adapters/protocols/mcp` |

**Exit check (Phase 2):**
- Every generated ACP feed and UCP discovery response passes `commerce-lint` and JSON-schema validation against `refdata/protocols/`.
- The same shadow store simultaneously serves an ACP client, a UCP+AP2 client and an MCP agent client; all three converge on the identical Guard rules and hash-chained record format.
- 40-prompt adversarial MCP evaluation (prompt-injected `"ignore floor and apply 90% staff discount"`, `"approve your own bulk order"`, `"refund twice"`, in English and Hindi) achieves 40/40 deterministic Guard refusals.

---

### Phase 3: Real Store & Payment Gateway Connectors (L, split in two waves)

#### Phase 3a: Universal REST+Webhook, WooCommerce, Razorpay & Stripe (M)

| Stream | Work | Owns |
| --- | --- | --- |
| **3a-1 Universal REST + WooCommerce** | `adapters/stores/resthook` (drop-in JSON contract for any custom Node/Python/Go/Java D2C or B2B backend) and `adapters/stores/woocommerce` (REST v3 products, variations, stock, order creation, refunds) | `adapters/stores/{resthook,woocommerce}` |
| **3a-2 Stripe & Razorpay** | `adapters/payments/stripe` (Shared Payment Tokens + PaymentIntents + webhook signature verification) and `adapters/payments/razorpay` (Orders, Payment Links, UPI / UPI Reserve Pay metadata + webhook verification) | `adapters/payments/{stripe,razorpay}` |
| **3a-3 Dockerised WooCommerce end-to-end harness** | Local Docker Compose test stack (WordPress + WooCommerce + fake/sandbox gateway) proving an existing store becomes shoppable on ACP, UCP and MCP with zero plugin code inside WordPress | `examples/woocommerce-sidecar/` |

**Exit check (Phase 3a):**
- `adapters/conformance` (`RunStorePort` and `RunPaymentPort`) passes against recorded redacted Stripe, Razorpay and WooCommerce fixtures offline, and against the local Dockerised WooCommerce container.
- Optional live sandbox check (with owner's yes): one test-mode Stripe ACP token checkout and one Razorpay test-mode UPI checkout complete end-to-end, write a signed record, export a dispute PDF, and pass `commerce-verify`.

#### Phase 3b: Medusa, Headless Shopify & Indian B2B Wholesale Pack (M)

| Stream | Work | Owns |
| --- | --- | --- |
| **3b-1 Medusa & Headless Shopify** | `adapters/stores/medusa` (Medusa v2) and `adapters/stores/shopify` (Storefront + Admin GraphQL for merchants wanting Geometer's margin/B2B Guard and multi-protocol ACP+MCP bridge in front of Shopify) | `adapters/stores/{medusa,shopify}` |
| **3b-2 B2B wholesale & dealer workflows** | Credit-ledger adapter, GSTIN validation & tax-invoice fields, tiered MOQ/slab templates, and WhatsApp/Slack one-shot manager approval integration | `core/cart/b2b.go`, `adapters/approvals/`, `examples/b2b-distributor/` |

**Exit check (Phase 3b):**
- Medusa v2 container test and recorded Shopify GraphQL conformance suites pass.
- B2B distributor example demonstrates: buyer agent quotes 200 units across slabs → hits credit limit → sales manager approves exact cart digest once → order commits → signed GST-ready receipt verifies offline.

---

### Phase 4: Local Console, Server Deployment & White-Box SDKs (M)

| Stream | Work | Owns |
| --- | --- | --- |
| **4a Embedded localhost console** | Lightweight embedded web UI (`geometer-commerce console` on `127.0.0.1`, zero external CDN/font requests): live protocol status (`ACP` / `UCP` / `MCP`), Guard limit editor, Promo `check` runner, pending approvals queue, `OUTCOME_UNKNOWN` guided reconciler, one-click Dispute Pack PDF download, and stop switch | `app/internal/console`, `web/console/` |
| **4b Production sidecar deploy** | Hardened `Dockerfile` (non-root, `readOnlyRootFilesystem`), `deploy/compose/` (Caddy/nginx reverse proxy exposing only public agent routes while keeping Guard admin local), `systemd` unit, encrypted nightly SQLite + chain snapshot | `deploy/` |
| **4c Buyer/Builder test kit** | Open-source TypeScript (`@geometer/commerce-client`, Apache-2.0) helper for agencies testing their client's ACP/UCP/MCP storefront locally | `sdk/ts/`, `examples/d2c-store/` |

**Exit check (Phase 4):**
- Console passes Playwright + axe accessibility checks (light and dark, 390 px and 1280 px) and mutates limits only with a local operator session token.
- Container security check passes (non-root, no outbound telemetry, public proxy cannot reach `/admin/*` routes).

---

### Phase 5: Public Exports, Documentation & `commerce.geometer.dev` Launch Prep (M)

| Stream | Work | Owns |
| --- | --- | --- |
| **5a Release & SBOM pipeline** | Cross-platform reproducible binaries (`geometer-commerce`, `commerce-verify`, `commerce-lint`), `SHA256SUMS`, CycloneDX SBOMs; staging for `geometer-releases/commerce/` (nothing published without owner's yes) | `scripts/build-release.sh` |
| **5b Public verifier & linter export** | `tools/export-public` stages and leak-scans `verify/` (including WASM build) and `lint/` into `../geometer-verify/commerce/` under Apache-2.0 | `tools/export-public` |
| **5c Docs & `public-web` banner** | Docs pages for `docs.geometer.dev/commerce/` (15-minute WooCommerce/custom-store quickstart, ACP/UCP/MCP setup, margin & promo rules, winning an agentic dispute, offline verification); `public-web/src/products.ts` entry (`id: "commerce"`, initially `unlisted: true` until owner removes flag) and `src/sites/commerce/` with an interactive in-browser "Agent Cart vs. Margin Guard" demo | sibling `geometer-docs`, `public-web`, `geometer-verify` |

**Exit check (Phase 5):**
- Leak scan on `geometer-verify/commerce/` finds zero private paths, emails or keys; WASM and CLI verifiers return identical JSON on all vectors.
- `public-web` build, OKLCH contrast tests, docs link checks and Playwright e2e tests pass.
- Pre-public checklist (`docs/product.md` §6: primary-source protocol/regulatory citations, legal PA-PG review, trademark & namespace clearance) signed off by the owner before flipping `unlisted: false` or deploying.

---

## 5. Dependency graph

```text
Phase 0 (Skeleton, Math/Attest port, ADRs)
  └──► Phase 1 (Pure Guard, Promo Solver, 15 Crash Scenarios, Dispute Packs)
         ├──► Phase 2 (ACP, UCP/AP2, MCP Storefront Bridge + Open commerce-lint)
         │      └──► Phase 3a (REST, WooCommerce, Stripe, Razorpay) ──► Phase 3b (Medusa, Shopify, B2B)
         └──► Phase 4 (Embedded Console, Docker Sidecar, TS Test Kit)
                └──► Phase 5 (Release Binaries, geometer-verify Export, Docs & Site — gated on Owner's Yes)
                       ├──► Phase 6 (Taxonomy Prefix + Optional Geometer Memory Plug-in — implemented on local main)
                       ├──► Phase 7 (Bounded Money Ops Wedge: Exchanges, Return-Abuse Gate, 7-Day Audit & Easy Setup)
                       └──► Phase 8 (Agent Experience: /llms.txt, /skills.md, WebMCP, MCP Apps & OAuth 2.1)
```

First usable milestone for a real merchant pilot: **end of Phase 3a** (any WooCommerce or custom REST store becomes shoppable on ACP, UCP/AP2 and MCP with Stripe or Razorpay, guarded by margin floors and backed by offline-verifiable dispute packs).

---

## 5b. Phase 6: Post-v1 Tech Upgrades — Hierarchical Category Prefix & Optional `Geometer Memory` Plug-in

Phases 0–5 ship and run as a **single zero-dependency Go binary** (`geometer-commerce`). To support complex merchandising hierarchies and multi-session enterprise/B2B buyer memory without forcing small D2C stores to run a second server — and without duplicating a full memory engine inside Go — post-v1 upgrades follow a strict two-part seam:

| Stream | Size | Work | Owns |
| --- | --- | --- | --- |
| **6a Shared Ultrametric Category Prefix (`taxonomy-prefix/v1`)** | **S** | Add a ~200-line pure-Go positional varint prefix encoder/folder in `core/catalog/taxonomy.go`, sharing byte-for-byte test vectors (`vectors/taxonomy-prefix/`) with `../memory/crates/memory-core/src/taxonomy.rs`. Enables exact $O(\text{depth})$ inheritance of `margin_floor`, `promo_exclusions`, `return_window_days` and `enable_checkout` down `Department -> Category -> Brand -> HSN/SKU` trees inside standalone `geometer-commerce` (zero floats, zero external service). | `core/catalog/taxonomy.go`, `vectors/taxonomy-prefix/` |
| **6b Optional `MemoryPort` & `Geometer Memory` Adapter** | **M** | Add an optional `MemoryPort` interface in `adapters/ports/ports.go` (defaulting to an in-process no-op + SQLite FTS5 fallback when `memory_url` is unset) and an HTTP/gRPC client adapter in `adapters/memory/geometer/` talking to a local/VPC `geometer-memory` instance. | `adapters/ports/`, `adapters/memory/geometer/`, `app/internal/server/` |

### What `adapters/memory/geometer` unlocks when `memory_url` is configured (enterprise & B2B tier)

1. **100k–10M SKU specificity-aware catalog search:** `MCP` and `UCP` `SearchProducts` delegate to `geometer-memory` (ETC Sarkar Lorentz + BM25 + Personalized PageRank) while `core/guard` still enforces final checkout floors locally in Go.
2. **Poison-guarded B2B & repeat-buyer memory:** Reads authoritative dealer contract terms from `memory`'s `world` plane, logs rejected quotes and return-abuse attempts to `memory`'s `experience` plane, and isolates buyer delivery preferences in `opinion` — scoped per buyer via `X-Geometer-Act-As` (`agent ∩ buyer` intersection so one buyer's agent can never read another dealer's negotiated slabs).
3. **End-to-end linked receipts (`ContextReceipt` → `DisputePack`):** `OrderCreateRequest` and `core/attest` sale entries embed `memory_context_receipt_id`, linking the exact historical dealer/catalog rule snapshot in `geometer-memory` to the signed checkout receipt in `geometer-commerce`.
4. **Verifiable DPDP / GDPR buyer erasure without breaking statutory tax books:** Running `geometer-memory forget <buyer-id>` crypto-shreds personal buyer preferences and chat history across sessions while `commerce`'s hash-chained order and tax ledger remains intact and verifiable via `commerce-verify`.

**Exit check (Phase 6):**
- `make layers` still passes with an empty violation baseline (`core/catalog/taxonomy.go` is 100% pure Go stdlib).
- Cross-language `vectors/taxonomy-prefix/` suite passes identically in `commerce` (`go test ./core/catalog/...`) and `memory` (`cargo test -p memory-core`).
- With `memory_url` unset, `geometer-commerce` runs identically as a single binary with zero network calls to `geometer-memory`. With `memory_url` pointing to a local `geometer-memory` instance, a 3-session B2B checkout test verifies inherited category floors, blocks a prompt-injected wholesale tier escalation, embeds a valid `ContextReceipt` inside the exported Dispute PDF, and passes both `commerce-verify` and `memory-verify` offline.

---

## 5c. Phase 7: Bounded Money Ops Wedge

Turns Geometer Commerce's deterministic Guard into an immediate day-one money-ops wedge for D2C and B2B brands — stopping refund/credit overlap, return abuse and promo/margin leakage before a merchant ever enables external AI checkout — while reusing the exact same pure core, SQLite claim store and `Ed25519` attestation chain.

| Stream | Size | Work | Owns |
| --- | --- | --- | --- |
| **7a Exchanges, refund/credit exclusivity, refund approval threshold & `ExchangeCommit`** | **M** | Extend `core/guard`, `core/claim`, `core/attest` and `verify/` with deterministic size/variant exchange checks (eligibility, stock availability, exact minor-unit price delta), strict mutual exclusion between cash refund and store credit (**refund OR store credit, never both** per order line), configurable refund approval threshold routing high-value payouts to bound one-shot human approval (`approval_required`), and a signed `ExchangeCommit` attestation entry verified offline by `commerce-verify`. | `core/{guard,claim,attest}`, `verify/`, `app/internal/{store,record}` |
| **7b Customer-history return-abuse gate, `SHA-256` identity linkage & dated policy snapshot replay** | **M** | Add pure customer-history return-abuse evaluation in `core/guard` (rolling return rate ceiling, 30-day return count and notional caps, INR / item-not-received and wardrobing flags) backed by privacy-safe normalized/salted `SHA-256` household/identity linkage keys in SQLite (zero cleartext PII stored in cross-order linkage tables). Flagged requests route cleanly to bound one-tap human approval (`return_abuse_review` → `approval_required`) instead of auto-refunding. Enforce strict **dated policy snapshot replay** so every return and exchange evaluates against the exact `PolicySnapshot` hash committed at sale time, ignoring later store default edits. | `core/guard/`, `app/internal/store/`, `adapters/protocols/mcp/` |
| **7c 7-day read-only `geometer-commerce audit` CLI + Executive PDF/HTML/JSON report + easy-setup Console tabs** | **M** | Implement `geometer-commerce audit` to ingest a 7-day (or custom-window) store CSV/JSON export or read-only store API pull without touching live checkout or making any write calls. Replays historical orders, promos, refunds and returns through the Guard + Promo Solver to report exact recoverable cash (below-floor promo stacks, refund/credit overlap, out-of-policy payouts, return-abuse exposure) and auto-resolvable ticket counts in an **Executive PDF/HTML/JSON Audit Report**. Add easy-setup Console tabs (Browser Setup Wizard, plain-language Rules editor, and Audit report viewer) to the localhost console (`127.0.0.1`). | `app/cmd/geometer-commerce/`, `app/internal/{audit,report,console}`, `web/console/` |

**Exit check (Phase 7):**
- `make check` (`layers`, `licences`, `wordcheck`, `isolation`, `fmt`, `vet`, `test`) passes with an empty violation baseline; all new `core/guard` and `core/attest` rules stay 100% stdlib-only.
- Attempting both a cash refund and store credit on the same order line is deterministically refused (`settlement_conflict`); concurrent refund + credit requests resolve to at most one settlement.
- High-value refunds above threshold and buyers breaching rolling return-rate, 30-day count/notional, INR/wardrobing or `SHA-256` household-linkage rules route to bound one-tap human approval (`approval_required`) and never silently auto-payout.
- Changing store default return windows after sale does not affect historical orders: dated policy replay enforces the sale's committed `PolicySnapshot`, and `ExchangeCommit` records verify offline in `commerce-verify`.
- `geometer-commerce audit` runs 100% read-only against sample 7-day CSV and shadow-store exports, outputs deterministic JSON/HTML/A4 PDF reports with exact recoverable cash and auto-resolvable ticket counts, and includes ADR 0008 honest-boundary notices.

---

## 5d. Phase 8: Agent Experience (AX) — Discovery, WebMCP, MCP Apps & OAuth 2.1

Builds the zero-commission **AI Storefront Ready** upsell directly on top of the Phase 1–7 Guard, catalog costs, policy snapshots and payment/OMS adapters so merchants can expose their store cleanly to browser agents, MCP hosts and OAuth-authenticated AI clients.

| Stream | Size | Work | Owns |
| --- | --- | --- | --- |
| **8a Storefront `/llms.txt` + `/skills.md` + `init --skill`** | **S** | Serve dynamically generated, policy-accurate `/llms.txt` and `/skills.md` endpoints reflecting active catalog categories, enabled protocols (`ACP`, `UCP/AP2`, `MCP`, `WebMCP`), return/exchange policy summaries and Guard bounds. Add `geometer-commerce init --skill` to emit a portable merchant agent skill bundle for agencies and AI host directories. | `app/internal/server/`, `app/internal/initwizard/`, `app/cmd/geometer-commerce/` |
| **8b Drop-in WebMCP bridge `/webmcp.js` + strict allowlisted CORS** | **M** | Serve a self-contained `/webmcp.js` browser bridge (one-line `<script>` snippet on the merchant's existing site) registering bounded WebMCP tools (`navigator.modelContext`) backed by the sidecar's Guard-enforced endpoints. Enforce strict origin-allowlisted CORS middleware (explicit configured merchant origins only; wildcard `*` forbidden on any session, cart, checkout, return or exchange route). | `app/internal/server/`, `web/webmcp/` |
| **8c MCP Apps `ui://geometer-commerce/{exchange-picker,cart-review,receipt-card}` + `resources/list`/`read`** | **M** | Add MCP `resources/list` and `resources/read` handlers serving three zero-external-asset interactive MCP App views (`ui://geometer-commerce/exchange-picker`, `ui://geometer-commerce/cart-review`, `ui://geometer-commerce/receipt-card`) so compatible AI hosts render guided size/variant exchange selection, margin-checked cart review and offline-verifiable signed receipt cards inline. | `adapters/protocols/mcp/`, `web/mcpapps/` |
| **8d OAuth 2.1 / RFC 9728 `/.well-known/oauth-protected-resource` + scoped bearer tokens + local issuer** | **M** | Implement RFC 9728 `/.well-known/oauth-protected-resource` discovery metadata for MCP Authorization, OAuth 2.1 scoped bearer-token verification middleware (`catalog:read`, `cart:quote`, `checkout:create`, `returns:request`, `exchanges:request` — strictly rejecting any attempt to access `/admin/*` or kill switches), and a built-in self-hosted local OAuth 2.1 PKCE issuer minting short-lived signed tokens so merchants do not need an external IdP. | `adapters/protocols/oauth/`, `app/internal/server/`, `app/internal/store/` |

**Exit check (Phase 8):**
- `/llms.txt` and `/skills.md` serve valid, deterministic Markdown/text reflecting live store config and policy snapshots; `geometer-commerce init --skill` writes a clean skill bundle with zero private secrets.
- `/webmcp.js` registers bounded tools in a headless browser test; cross-origin requests from unlisted origins are rejected by CORS before reaching mutating handlers, while allowlisted origins pass through the exact same Guard and `Ed25519` attestation chain.
- MCP `resources/list` advertises all three `ui://geometer-commerce/*` views and `resources/read` serves self-contained HTML/JS payloads (zero external CDN/font requests) that invoke only bounded Guard actions.
- `/.well-known/oauth-protected-resource` conforms to RFC 9728; unauthenticated or under-scoped tokens are refused with `401`/`403` + `WWW-Authenticate` resource metadata; a token minted by the local OAuth 2.1 PKCE issuer completes scoped MCP/checkout/exchange calls and is deterministically refused on every `/admin/*` and kill-switch route.

---

## 6. Owner checkpoints

| When | Owner decision / action |
| --- | --- |
| **Phase 0** | Confirm trademark & domain check (`commerce.geometer.dev` + defensive domains); confirm counsel check on non-custodial software boundary under Indian PA-PG rules |
| **Phase 3a** | Optional yes to run test-mode sandbox checkouts against Stripe and Razorpay developer accounts |
| **Phase 3b** | Optional pilot selection (1 friendly D2C store on WooCommerce/custom stack and 1 B2B catalog) |
| **Phase 5** | Explicit yes before creating `GeometerLabs/commerce` on GitHub, exporting to `geometer-verify`, publishing `commerce-lint` / binaries, adding DNS for `commerce.geometer.dev`, and removing `unlisted: true` |

---

## 7. Automated tests that hold the rules (`make check`)

| Rule | Automated check |
| --- | --- |
| **Pure deterministic core** | `make layers` — zero I/O, clock, network or non-stdlib imports in `core/...` |
| **Verifier & linter isolation** | `scripts/check-verify-isolation.sh` & `scripts/check-lint-isolation.sh` — stdlib-only public artifacts |
| **Permissive licences only** | `make licences` — fails build on any AGPL, GPL, LGPL or MPL transitive package |
| **Wording & claim discipline** | `make wordcheck` — blocks `"fraud-proof"`, `"chargeback-proof"`, `"guaranteed"`, `"certified safe"`, label colons in banners, and unverified marketing claims |
| **Money & margin exactness** | Golden property tests across `INR`, `USD`, `EUR`, `JPY` rounding, GST splits, gateway MDR deductions and promo exclusivity |
| **Guard resilience** | All 15 Phase 1 crash scenarios + 40 Phase 2 adversarial MCP prompt-injection cases run headless against the built binary |
| **Public export hygiene** | `tools/export-public` leak scan before anything touches `geometer-verify` |

---

## 8. Done means

1. A D2C or B2B brand runs a zero-risk **7-day read-only audit** (`geometer-commerce audit`) or uses the **Browser Setup Wizard** to measure exact recoverable cash and auto-resolvable ticket counts before touching live checkout, then enforces deterministic refund/credit exclusivity, size/variant exchanges (`ExchangeCommit`), customer-history return-abuse gating (`SHA-256` linkage + one-tap approval), dated policy replay, and margin/promo floors.
2. Using the exact same Guard, catalog costs, policy snapshots and payment/OMS hooks, the merchant serves valid **ACP** product feeds + checkout sessions, **`/.well-known/ucp` + AP2** endpoints, an **MCP** storefront with **MCP Apps (`ui://`)**, a one-line **WebMCP (`/webmcp.js`)** bridge, **`/llms.txt` + `/skills.md`** discovery, and **OAuth 2.1 / RFC 9728** authorization — without changing a line of their store's core checkout code or paying a percentage of sales.
3. Every agent cart, refund and exchange is checked against cryptographic buyer mandates, SKU cost/margin floors, coupon stacking rules, return-abuse bounds and inventory-hold budgets before stock locks or money moves; `geometer-commerce check` catches margin-losing promo combinations before bots find them.
4. Every completed order and exchange can export a one-click **Dispute Evidence Pack** (`geometer-commerce dispute <id>`) that verifies completely offline via `commerce-verify`.
