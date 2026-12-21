# Deferred Items

Items intentionally deferred pending owner checkpoints or post-Phase 3a field pilots:
1. Live test-mode Stripe and Razorpay sandbox transactions (requires owner's yes and developer keys).
2. Cashfree and PayU live adapters (recorded-fixture conformance harnesses ship first).
3. ONDC seller-node Beckn protocol adapter (queued after WooCommerce / Medusa / Shopify / REST+Webhook).
4. Public GitHub push (`GeometerLabs/commerce`), `geometer-verify/commerce/` export, `public-web` listing, and `commerce.geometer.dev` DNS (all gated on owner's yes).

## Completed on local `main` (previously deferred)

- **Phase 6a tech upgrade (completed):** Shared `taxonomy-prefix/v1` Ultrametric category/brand/HSN prefix folder in `core/catalog/taxonomy.go` (cross-verified against `../memory` test vectors) for root-to-leaf margin-floor and promo-exclusion inheritance inside the standalone Go binary.
- **Phase 6b tech upgrade (completed):** Optional `MemoryPort` (`adapters/memory/geometer/`) wiring `geometer-commerce` to `geometer-memory` for million-SKU hyperbolic/PPR catalog search, multi-session B2B buyer memory, linked `ContextReceipt` dispute evidence, and DPDP/GDPR buyer erasure (`memory_url` remains optional so D2C single-binary deployments stay zero-dependency).

## In active implementation

- **Phase 7 — Bounded Money Ops Wedge (`docs/plan.md` §5c):** Size/variant exchanges, refund/store-credit mutual exclusion, refund approval threshold & `ExchangeCommit` attestation (7a); customer-history return-abuse gate, privacy-safe `SHA-256` identity linkage & dated policy snapshot replay (7b); 7-day read-only `geometer-commerce audit` CLI, Executive PDF/HTML/JSON report & easy-setup Console tabs (7c).
- **Phase 8 — Agent Experience / AX (`docs/plan.md` §5d):** Storefront `/llms.txt` + `/skills.md` + `init --skill` (8a); drop-in WebMCP bridge `/webmcp.js` + strict allowlisted CORS (8b); MCP Apps `ui://geometer-commerce/{exchange-picker,cart-review,receipt-card}` + `resources/list`/`read` (8c); OAuth 2.1 / RFC 9728 `/.well-known/oauth-protected-resource` + scoped bearer tokens + local issuer (8d).
