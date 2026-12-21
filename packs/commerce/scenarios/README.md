# Geometer Commerce Crash-Test Scenarios

All 15 mandatory Phase 1 crash-test scenarios from `docs/plan.md` §4 are encoded in `app/internal/scenarios/` and runnable directly from the compiled binary:

```bash
./bin/geometer-commerce simulate
```

Covered scenarios:
1. Coupon stack exploit (`below_margin_floor` / `promo_stack_forbidden` + `check` counterexample)
2. Inventory-hoarding burst (500 concurrent sessions vs agentic stock pool & TTL)
3. Last-unit double-checkout race
4. Mandate ceiling breach (`mandate_exceeded`)
5. Post-mandate cart swap (`mandate_invalid`)
6. Expired or wrong-merchant mandate (`mandate_invalid`)
7. Gateway timeout after capture POST (`OUTCOME_UNKNOWN` freeze + reconciler)
8. Duplicate checkout idempotency (3x submit -> 1 capture, 1 order, identical receipt)
9. Browse-only / restricted SKU checkout (`sku_not_checkout_enabled`)
10. Bulk B2B approval & cart-tamper attempt (`H1` vs `H2`, one-shot consume)
11. Terminal kill switch under concurrent load
12. Agent attempts to widen limits or re-arm kill switch (admin auth boundary)
13. Out-of-window return against committed `PolicySnapshot`
14. Duplicate refund retry on lost ack
15. Tampered dispute pack rejected offline by `commerce-verify`
