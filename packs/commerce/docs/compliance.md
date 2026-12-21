# Geometer Commerce Compliance & Non-Custodial Boundaries

6 December 2026.

## Non-Custodial Software Posture
- `geometer-commerce` is self-hosted software operated on the merchant's own infrastructure.
- Payment credentials (Stripe, Razorpay, Cashfree, PayU) remain on the merchant's server and are used exclusively by the merchant's own instance.
- Geometer never touches, holds, pools, escrows, or settles buyer funds and charges 0% GMV commission.
- Pending owner legal checkpoint (see `docs/product.md` §6): confirm with counsel that self-hosted merchant software remains outside RBI Payment Aggregator / Payment Gateway (PA-PG) licensing.

## Claim & Wording Discipline (`make wordcheck`)
- Never emit blanket claims such as "fraud-proof", "fraud-free", "chargeback-proof", "certified safe", "guaranteed conversion", or "guaranteed".
- Report typed verification states (`finding`, `counterexample`, `bounded_non_finding`, `proved_for_model`, `unknown`, `refused`, `error`) and plain counts.
- Every dispute pack and report includes ADR 0008 honest boundary disclosures.

## Gentle Continuity
- Offline verification (`commerce-verify`), feed linting (`commerce-lint`), dispute export (`dispute`), daily reporting (`report`), and refund processing never lock out on commercial licence expiry.
