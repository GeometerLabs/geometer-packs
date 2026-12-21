# ADR 0003: Mandate and Delegated-Token Binding

- **Status:** Accepted (6 December 2026)
- **Decision:** Before locking scarce inventory or initiating payment capture, `core/mandate` verifies cryptographic authorization:
  1. AP2 path: verifies W3C VC / JWS (`EdDSA` / `ES256`) signature against pinned or cached issuer keys, checks `nbf`/`exp`, `aud` (merchant store ID or origin), currency, `max_amount_minor >= grand_total_minor`, optional SKU/category allowlist, and optional `cart_sha256` binding.
  2. ACP / Stripe / Razorpay path: verifies delegated single-use payment token metadata (currency, amount ceiling, session binding, expiry, UPI Reserve Pay ceiling).
  3. Any cart mutation after mandate attachment changes `cart_sha256` and invalidates checkout readiness until a covering mandate is verified.
