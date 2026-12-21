# Geometer Commerce: product specification

11 December 2026. **Product specification (local repository baseline; nothing published or deployed).**

GitHub repository creation (`GeometerLabs/commerce`), live payment-gateway test accounts, real-money checkout proofs, package publishing and domain deployments each wait for the owner's yes.

---

## 1. The core thesis: Two Problems, One Guard

E-commerce and B2B brands face **two connected money-ops problems** that share the exact same underlying catalog costs, policy rules, payment gateways and OMS hooks:

1. **Immediate wedge — Bounded Money Ops for E-Commerce & B2B Brands:**
   Every day — before a single external AI shopping agent visits the store — brands lose margin to support-bot double-refunds, stacked coupons, out-of-policy return exceptions and serial return abuse (wardrobing, repeat item-not-received claims, multi-account household cycling). Geometer Commerce installs a pure, deterministic Guard in front of money-moving operations:
   - **Deterministic refund & size/variant exchange automation:** enforces strict mutual exclusion (**refund OR store credit, never both**), automates in-policy size/variant exchanges with stock checks and signed `ExchangeCommit` attestations, and routes refunds above a configurable threshold to bound one-tap human approval.
   - **Customer-history return-abuse gating:** evaluates rolling return rate, 30-day return count and notional caps, INR (item-not-received) and wardrobing flags, and privacy-safe `SHA-256` household/identity linkage — routing flagged requests to bound one-tap human approval rather than silent auto-refunds.
   - **Coupon & margin-floor protection:** blocks stacked promos, B2B slab arbitrage and below-floor carts in exact minor units at runtime, paired with an exhaustive + optional Z3 solver (`geometer-commerce check`) that finds margin-leaking promo combinations before customers or bots exploit them.
   - **Dated policy replay:** evaluates every return and exchange strictly against the exact `PolicySnapshot` committed at purchase time, even when store defaults change later.
   - **Read-only audit (`geometer-commerce audit`):** runs read-only against last month's CSV export or store API before touching live checkout, delivering an Executive PDF/HTML/JSON report with exact recoverable cash and counts of tickets that would close inside the rules (hours saved only when the merchant gives their own minutes per ticket).

2. **Built-in upsell — AI Storefront Ready:**
   Once a merchant's catalog costs, policy snapshots, refund/exchange bounds and payment/OMS hooks are inside the Guard, the **exact same single binary** opens the store to AI shopping agents across every open commerce and browser protocol — without replatforming and at **0% GMV commission**:
   - **ACP (OpenAI + Stripe)** feeds and Checkout Sessions, **UCP + AP2 (Google / FIDO)** discovery and W3C Verifiable Credential payment mandates, **MCP** storefront tools, **WebMCP (`/webmcp.js`)** drop-in browser bridge, **MCP Apps (`ui://`)** interactive inline UI cards, **`/llms.txt` + `/skills.md`** storefront discovery, and **OAuth 2.1 / MCP Authorization** (`/.well-known/oauth-protected-resource` + scoped bearer tokens).
   - Every agent checkout, refund and exchange writes into the same tamper-evident `Ed25519` ledger and exports **offline-verifiable Dispute Packs** (`commerce-verify`).

**Geometer Commerce packages both halves into one self-hosted Go binary (`geometer-commerce`):** start with a read-only audit of last month's orders to quantify leaked cash and auto-resolvable tickets today, turn on bounded money ops for refunds, exchanges and promos, and flip on AI Storefront Readiness across ACP, UCP/AP2, MCP, WebMCP and MCP Apps whenever you are ready — while staying Merchant of Record at 0% GMV commission.

> **Banner line:** "Stop margin, coupon and return leakage today — and open your store to AI shopping agents with the exact same Guard."

---

## 2. Who it is for

1. **D2C and mid-market e-commerce brands** (WooCommerce, Medusa, Magento/Adobe Commerce, Shopware, OpenCart, headless Shopify, or custom Node/Python/Go/Java backends) bleeding margin on return/exchange tickets, serial return abuse and coupon stacking — who also want ChatGPT, Gemini, Claude and browser agents to shop their store directly at 0% GMV commission.
2. **B2B wholesalers, distributors and industrial catalogs** (dealer-portal and repeat-PO workflows) where support ops and buyer agents operate against negotiated price slabs, MOQs, credit ceilings and strict return terms, with exceptions routed to a sales manager's one-tap approval.
3. **E-commerce agencies and systems integrators** who run a Read-only audit for prospective merchant clients, deploy repeatable bounded money-ops rules, and roll out ACP/UCP/MCP/WebMCP storefronts with monthly proof of recoverable cash and blocked margin leaks.

**Not for:**
- Merchants looking for a consumer marketplace that drives paid traffic in exchange for a commission cut.
- Payment aggregation: Geometer never touches, holds, pools or settles buyer funds. Money flows straight from the buyer's payment rail into the merchant's own Stripe, Razorpay, Cashfree or PayU account.

---

### Easy customer setup

Geometer Commerce is built so a merchant or ops lead can quantify value in minutes without modifying live checkout code:

1. **Browser Setup Wizard:** run `geometer-commerce console` (bound strictly to `127.0.0.1` with a one-time session token) to connect a CSV export or store adapter and walk through guided setup with zero CLI YAML editing.
2. **Read-only CSV / store audit (`geometer-commerce audit`):** ingest last month's orders, discounts, refunds and returns read-only to produce an Executive PDF/HTML/JSON report showing exact recoverable cash and auto-resolvable refund/exchange ticket counts before enabling write access.
3. **Plain-language rules:** configure margin floors, promo exclusions, refund approval thresholds, store-credit vs. refund exclusivity and return-abuse limits using plain-language rule presets in the Console (backed by deterministic config under the hood).
4. **One-line `<script>` WebMCP snippet:** once ready for browser AI agents, paste a single `<script src="https://.../webmcp.js"></script>` tag into your existing storefront template to register allowlisted, Guard-enforced shopping and exchange tools.

---

## 3. One package, four parts

Following the Geometer product pattern (`Trust` and `Markets`), everything ships in one self-hosted Go binary (`geometer-commerce`), a standalone zero-dependency offline verifier (`commerce-verify`, Apache-2.0), an open feed/profile linter (`commerce-lint`, Apache-2.0), and thin store connectors:

### Part A: Storefront Bridge & Agent Experience (`geometer-commerce serve | feed | mcp | init --skill`)

Translates one internal **Canonical Storefront, Checkout & Post-Purchase Model** into every external agent and browser protocol:

| Surface | What Geometer Commerce serves |
| --- | --- |
| **ACP (OpenAI + Stripe)** | Generates incremental & full `.jsonl.gz` / `.csv.gz` product feeds (`id`, `title`, `description`, `price`, `availability`, `enable_search`, `enable_checkout`, `seller_tos`, `seller_privacy_policy`, return-policy metadata) and hosts the ACP Checkout Session REST endpoints (create, update shipping/items, complete with delegated payment token). |
| **UCP + AP2 (Google / FIDO)** | Serves `/.well-known/ucp` capability profile discovery plus modular Catalog, Cart and Checkout endpoints; verifies incoming **AP2 Mandates** (W3C Verifiable Credentials specifying max amount, currency, expiry, merchant binding and allowed categories/SKUs). |
| **MCP Storefront (`mcp`)** | Serves stdio and Streamable HTTP MCP tools (`search_catalog`, `get_product`, `quote_cart`, `create_checkout`, `confirm_payment`, `get_order_status`, `request_return`, `request_exchange`, `verify_receipt`) with machine-readable refusal codes. |
| **MCP Apps (`ui://`)** | Exposes interactive HTML/JS UI resources (`ui://geometer-commerce/exchange-picker`, `ui://geometer-commerce/cart-review`, `ui://geometer-commerce/receipt-card`) via MCP `resources/list` and `resources/read` so compatible AI hosts render guided exchanges, margin-checked carts and signed receipts inline. |
| **WebMCP (`/webmcp.js`)** | One-line `<script>` bridge exposing bounded browser-side WebMCP tools backed by the merchant's sidecar, enforced by strict origin-allowlisted CORS (never wildcard `*` for state-changing routes) and the exact same Guard. |
| **Agent Discovery (`/llms.txt` + `/skills.md`)** | Dynamically serves policy-accurate `/llms.txt` and `/skills.md` describing catalog capabilities, supported protocols, return/exchange terms and Guard bounds; `geometer-commerce init --skill` exports a standalone merchant skill pack. |
| **OAuth 2.1 / MCP Authorization** | Serves RFC 9728 `/.well-known/oauth-protected-resource` discovery metadata, enforces least-privilege scoped bearer tokens (`catalog:read`, `cart:quote`, `checkout:create`, `returns:request` — never admin/kill scopes), and includes a built-in local OAuth 2.1 PKCE issuer for self-hosted stores. |
| **Store backends (southbound)** | Pluggable `StorePort` adapters: **Generic REST + Webhook** (works with any custom stack), **WooCommerce**, **Medusa**, **Shopify Storefront + Admin API** (for headless/custom Guard rules), and **Static/SQLite/CSV Catalog** (for read-only audits, small catalogs or B2B price lists). |
| **Payment gateways (southbound)** | Pluggable `PaymentPort` adapters using the merchant's own keys: **Stripe** (Shared Payment Tokens / PaymentIntents), **Razorpay** (Orders, Payment Links, UPI & UPI Reserve Pay mandates), plus recorded-fixture conformance harnesses for **Cashfree** and **PayU**. |

### Part B: Bounded Money Ops & Checkout Guard (`geometer-commerce guard | kill`)

Every checkout, promo calculation, B2B credit draw, refund or size/variant exchange passes through the pure deterministic Guard first:

| Check | Refusal code | What it enforces |
| --- | --- | --- |
| **Stop switch** | `kill_switch_engaged` | Instant halt globally, per protocol (`acp` / `ucp` / `mcp` / `webmcp`), per SKU, or per promo campaign. Re-arming requires the merchant at the terminal or local console, never an agent. |
| **Unconfigured limit** | `limit_not_configured` | Fails closed if required store limits (currency, max order notional, reservation TTL, floor policy) are unset. |
| **Checkout eligibility** | `sku_not_checkout_enabled` | Refuses checkout on items marked browse-only, restricted/regulated, or excluded from agentic sale. |
| **Mandate verification** | `mandate_invalid` / `mandate_exceeded` | Verifies cryptographic signature, clock validity, merchant audience, currency, item scope and total ceiling (including tax and shipping) on AP2 mandates and delegated payment tokens before locking inventory or charging. |
| **Margin & price floor** | `below_margin_floor` | Computes net merchant realization (`line_subtotal - discounts - estimated_gateway_fee - shipping_subsidy`) in exact minor units (paisa/cents) against SKU cost + minimum margin floor (with `taxonomy-prefix/v1` category/HSN inheritance); refuses any cart below floor. |
| **Promo non-stacking** | `promo_stack_forbidden` | Enforces mutual exclusion across coupon groups, B2B slab discounts, automatic cart rules and free-shipping waivers; caps maximum discount share per order. |
| **Inventory-hold budget** | `reservation_cap_exceeded` | Caps active unpaid stock reservations per agent/buyer fingerprint and globally per SKU (for example, agents may hold at most 15% of remaining stock on scarce items, with a 5-minute TTL). |
| **Order size & velocity** | `order_notional_cap` / `rate_limited` | Caps max units per SKU, max cart value, and checkout/quote requests per second per agent identity. |
| **B2B credit & MOQ** | `credit_limit_exceeded` / `below_moq` | For wholesale buyers: enforces minimum order quantities, buyer-specific credit ceilings and overdue-invoice holds. |
| **Human approval gate** | `approval_required` | Orders, wholesale quotes, high-value refunds (over the configured refund approval threshold) or flagged returns pause in a pending state and send a one-shot bound approval request (itemized diff + net margin / buyer return summary) to the merchant; one approval authorises that exact digest once. |
| **Unknown outcome** | `outcome_unknown_hold` | If the payment gateway or OMS times out after submission, freezes further mutations on that session/idempotency key until reconciled via gateway/OMS lookup. |
| **Duplicate execution** | `duplicate_request` | Deterministic idempotency over `(channel, session_id, action, step)` ensures retries return the original outcome and never double-capture, double-create an OMS order, double-exchange or double-refund. |
| **Return & dated policy replay** | `return_policy_refused` | Checks delivery timestamp, non-returnable SKU flags, restocking fee rules and return windows strictly against the exact dated `PolicySnapshot` hash committed at sale time (dated policy replay). |
| **Refund / store-credit exclusivity & exchange** | `settlement_conflict` / `exchange_ineligible` | Enforces strict mutual exclusion between cash refund and store credit (**refund OR store credit, never both**) for the same order line; verifies variant/size exchange eligibility, price delta and stock before emitting an `ExchangeCommit`. |
| **Customer-history return-abuse gate** | `return_abuse_review` (routes to `approval_required`) | Evaluates rolling return rate, 30-day return count and notional caps, INR (item-not-received) and wardrobing flags across privacy-safe `SHA-256` household/identity linkage keys; routes flagged claims to bound one-tap human approval instead of automatic payout. |

### Part C: Read-only Audit, Crash-Test & Promo Solver (`geometer-commerce audit | check | simulate`)

1. **Read-only Money-Ops Audit (`audit`):**
   Reads last month's (or any window's) store CSV/JSON export or read-only store API snapshot without touching live checkout or issuing mutations. Replays historical orders, coupons, refunds and returns against the merchant's rules and produces an **Executive PDF/HTML/JSON Audit Report** quantifying:
   - Exact recoverable cash from below-floor promo stacks, unauthorized discounts, refund-plus-credit overlaps and out-of-policy return payouts.
   - Return-abuse cluster flags (rolling return rate, 30-day caps, INR/wardrobing patterns, `SHA-256` household linkage).
   - Auto-resolvable ticket counts (in-policy size/variant exchanges and bounded refunds eligible for deterministic automation).
2. **Combinatorial Promo & Margin Solver (`check`):**
   Reads the merchant's catalog costs, active coupons, B2B price tiers, bundle rules, shipping thresholds and tax slabs, and searches (exhaustively on small rule sets and via optional Z3 SMT encoding on large sets, cross-checked like `Geometer quantum`) for any valid cart that violates `below_margin_floor` or produces negative net realization. Outputs concrete counterexample carts (exact SKUs, quantities and promo codes) or a `bounded_non_finding` / `proved_for_model` claim.
3. **Shadow Fault Simulator (`simulate`):**
   Runs deterministic adversarial and flaky-network shopping and support bots against the merchant's configured rules on an in-memory shadow store + fake gateway (flash-sale last-unit race, 500-session cart-hoarding burst, expired AP2 mandate, modified cart after mandate signature, lost capture webhook, duplicate refund/credit race, serial wardrobing return burst).

### Part D: Dispute-Grade Proof, Daily Report & Console (`geometer-commerce dispute | report | verify | console`)

1. **Signed Sale, Exchange & Mandate Ledger:**
   Append-only hash chain (`geometer-commerce-attest/1`) signed with the merchant's local `Ed25519` key (plus optional OpenTimestamps anchoring). Records every binding quote, dated `PolicySnapshot` digest (return window, cancellation terms, shipping SLA), verified buyer mandate/token metadata (never raw PANs or secret tokens), Guard decision, gateway capture ID/RRN, OMS order ID, refund decision and `ExchangeCommit`.
2. **One-Command Chargeback Evidence Pack (`dispute <order-id>`):**
   Produces a self-contained JSON + printable A4 PDF/HTML dispute bundle containing the signed chain slice, the buyer's cryptographic mandate, the exact terms snapshot accepted at purchase time, timestamped stock/capture/fulfilment/exchange hashes, and offline verification instructions.
3. **Standalone Offline Verifier (`commerce-verify`):**
   Zero-dependency Go binary and WebAssembly build (exported to `geometer-verify/commerce/` under Apache-2.0) that verifies chain integrity, `Ed25519` checkpoints, mandate bindings, `ExchangeCommit` records and quote-to-capture equality completely offline.
4. **Daily Merchant Report & Easy-Setup Console (`report` / `console`):**
   Plain-language end-of-day summary (HTML, JSON, A4 PDF, optional SMTP) plus a local-only (`127.0.0.1`) embedded web console with the Browser Setup Wizard, plain-language Rules editor, Read-only Audit viewer, one-tap Approvals queue, `OUTCOME_UNKNOWN` reconciler and kill switch.

---

## 4. What Geometer Commerce explicitly does not do (ADR 0008)

Stated plainly in the CLI, console, docs and every report (and enforced by `make wordcheck`):

1. **Not a payment aggregator or escrow.** Never touches buyer funds; never holds Stripe/Razorpay master secrets outside the merchant's own machine. 0% GMV commission.
2. **Not a traffic marketplace.** Does not promise rankings in ChatGPT, Gemini, Claude or Google, and never charges a commission or take-rate on sales.
3. **Cannot block orders placed directly on the underlying website bypassing the Guard.** Like `Markets`'s outside-order poller, `Geometer Commerce` can run its **Read-only audit** and optional read-only OMS poller on direct website orders to sync inventory, flag below-floor promo leaks and surface return-abuse patterns in reports, while stating plainly that orders bypassing the sidecar are not blocked at checkout.
4. **No blanket "fraud-free" or "chargeback-proof" claims.** Card networks and issuing banks decide chargebacks; Geometer Commerce enforces deterministic policy/history bounds, provides tamper-evident cryptographic mandate, exchange and policy-snapshot evidence (proving record integrity since signing, not physical delivery unless a carrier POD digest is appended), and reports exact check counts and untested boundaries.

---

## 5. Commercial shape

- **Open-source wedge (Apache-2.0):**
  - `commerce-verify` standalone offline evidence & dispute-pack verifier (in `geometer-verify/commerce/`).
  - Protocol schema validators & feed linter (`commerce-lint`: checks any store's ACP `.jsonl.gz` feed and `/.well-known/ucp` profile locally with zero signup).
  - TypeScript/Python buyer-test harness and white-box store integration examples.
- **Zero-risk onboarding (`geometer-commerce audit` + free local trial):**
  - Without a licence, the single binary runs in **free local trial** mode: test mode for one store (sandbox store, CSV export, test payment keys or demo data) plus read-only historical audits so merchants see exact recoverable cash and auto-resolvable ticket counts before connecting live checkout.
- **Paid self-hosted product (flat monthly per store / enterprise licence, 0% GMV cut):**
  - Full `geometer-commerce` binary (Bounded Money Ops Guard + Read-Only Audit + Promo Solver + ACP/UCP/AP2/MCP/WebMCP/MCP Apps/OAuth 2.1 Bridge + Dispute Packs + Embedded Console + live WooCommerce/Medusa/Shopify/Razorpay/Stripe adapters), offline-verified signed licence file (same continuity & gentle wind-down rules as `Agents` and `Markets`: refunds, exchanges, audits and dispute exports never lock on licence expiry). Live payment keys, live store connections, more than one store and any hosted serve need a licence signed by Geometer (`geometer-commerce licence install <file>`; write to hello@geometer.dev). After expiry there is a 30-day grace period, then only new AI checkout sales pause. [ADR 0009](adr/0009-licence-and-free-trial.md).
  - **Implemented & active upgrades ([`docs/plan.md` §5b–§5d](plan.md#5b-phase-6-post-v1-tech-upgrades--hierarchical-category-prefix--optional-geometer-memory-plug-in)):**
    - **Phase 6 (implemented on local `main`):** built-in Ultrametric category/HSN prefix inheritance (`taxonomy-prefix/v1`) inside the single Go binary plus optional `MemoryPort` plug-in connecting to `geometer-memory`.
    - **Phase 7 (active):** Bounded Money Ops wedge — exchanges, refund/credit exclusivity, return-abuse gating with `SHA-256` linkage, dated policy replay, and Read-only `audit` + easy-setup Console tabs.
    - **Phase 8 (active):** Agent Experience (AX) — `/llms.txt` + `/skills.md` + `init --skill`, drop-in WebMCP `/webmcp.js`, MCP Apps (`ui://`), and OAuth 2.1 / RFC 9728 MCP Authorization.

---

## 6. Open questions (for owner & legal check before public release)

1. **Protocol specification pinning:** Pin exact public schema versions for ACP (feed + checkout session), UCP (`/.well-known/ucp` profile), AP2 (FIDO W3C VC mandate profile), WebMCP, MCP Apps (`ui://`) and OAuth 2.1 / RFC 9728 metadata in `refdata/protocols/` with source URLs and retrieval dates.
2. **RBI PA-PG boundary confirmation (India):** Confirm with counsel that self-hosted software run by the merchant using the merchant's own Razorpay/Cashfree/PayU API credentials stays completely outside RBI Payment Aggregator / Payment Gateway licensing (same software-only posture as `Markets`).
3. **Name & domain clearance:** Run trademark search (Classes 9, 35, 36, 42) before public launch (`@geometer` npm scope, `GeometerLabs/commerce` GitHub/Go module namespace, `geometer-commerce` Firebase site, and `commerce.geometer.dev` are already owned; no PyPI package — Python callers use local HTTP/JSON, MCP, or Git-installed helpers).
