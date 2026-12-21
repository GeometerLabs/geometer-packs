# Geometer Commerce Threat Model

6 December 2026.

## Assets Protected
1. **Merchant margin and pricing floors** (SKU cost basis, minimum margin, coupon exclusivity).
2. **Scarce inventory availability** (human storefront stock pool protected from agent hoarding).
3. **Payment and OMS execution integrity** (at-most-once capture, order creation, and refund).
4. **Dispute evidence integrity** (Ed25519 hash chain linking buyer mandate, quote, policy snapshot, and capture RRN).
5. **Operator control plane** (kill switches, Guard limits, signing keys, gateway credentials).

## Adversary Classes & Controls
| Threat | Attack Vector | Deterministic Control |
| --- | --- | --- |
| Promo/coupon stacking | Agent combines coupon + B2B slab + free shipping below cost | `core/guard` (`below_margin_floor`, `promo_stack_forbidden`) + `core/promo` pre-launch solver |
| Inventory hoarding (cart DoS) | Comparison bots hold 100% of flash-sale SKU without paying | `core/guard` per-agent hold cap + per-SKU agentic pool cap + short TTL in SQLite |
| Mandate replay / cart swap | Replaying expired or cross-merchant mandate, or mutating cart post-mandate | `core/mandate` checks `aud`, `exp`, `nbf`, `max_amount_minor`, `sku_allowlist`, `cart_sha256` |
| Prompt injection over MCP | Agent asks MCP tool to ignore floor, self-approve bulk order, or double-refund | MCP tools never bypass `core/guard`; admin/approval endpoints require localhost operator token |
| Gateway timeout double-charge | Lost HTTP reply after capture POST followed by agent retries | `core/claim` + SQLite `OUTCOME_UNKNOWN` freeze (`outcome_unknown_hold`) |
| Post-purchase policy dispute | Buyer disputes return window after store policy changed | Immutable `PolicySnapshot` hashed into sale receipt and hash chain |
| Tampered evidence pack | Modifying price, policy, or stripping entries after checkout | `core/attest` SHA-256 chain + Ed25519 checkpoint verified offline by `commerce-verify` |
