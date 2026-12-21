# Commerce Domain Pack (`packs/commerce`)

Apache-2.0 pure-Go domain kernel, feed/profile linter, exploration worlds, and `geometer.charter/1` charter for **Bounded Money Ops** in e-commerce and B2B storefronts.

## What Is Included

- [`geometer.charter.json`](geometer.charter.json) — Machine-checkable `geometer.charter/1` boundary specification covering refund/credit mutual exclusion, per-SKU/category margin floors, promo non-stacking, return-abuse gating, and fail-closed unknown-outcome reconciliation.
- [`core/`](core/) — Pure, deterministic, stdlib-only Go domain kernel (zero network, filesystem, clock, or randomness dependencies):
  - `decimal/` & `money/` — Exact minor-unit / decimal arithmetic tailored to commerce pricing and taxation (kept independent from `packs/markets/core/decimal`).
  - `catalog/` & `cart/` — SKU taxonomy prefix matching, duplicate-SKU cart merging, and deterministic totals.
  - `promo/` — Coupon non-stacking, bundle threshold pricing, and margin-floor validation.
  - `guard/` — Checkout, return, size/variant exchange, return-abuse (`SHA-256` privacy-safe household linkage, rolling rate/count/notional caps, INR/wardrobing flags), call-bound human approvals, and scoped kill switches.
  - `claim/` & `mandate/` — Placement-claim state transitions and delegated payment mandate checks.
  - `attest/` — Tamper-evident `Ed25519` hash-chain and dispute-pack structures.
- [`lint/`](lint/) — Standalone stdlib-only validator (`commerce-lint`) for ACP product feeds (`.jsonl`/`.csv`, gzipped or plain) and UCP discovery profiles (`/.well-known/ucp`).
- [`vectors/`](vectors/) — Shared deterministic test vectors (including taxonomy prefix matching vectors).
- [`explore/`](explore/) — `geo/2` state-space exploration worlds (`promo-arbitrage` and `checkout-race`) for DPOR pruning and counterexample generation when paired with `geometer-sdk/go` and `geometer-enterprise/verticals/commerce-app`.
- [`scenarios/`](scenarios/), [`refdata/`](refdata/), [`examples/`](examples/), [`docs/`](docs/) — Commerce scenarios, gateway/protocol reference schemas (`ACP`, `AP2`, `UCP`), sidecar deployment examples, and architecture ADRs.

## Standalone Verification

Both `core/` and `lint/` are 100% standalone with zero third-party Go dependencies:

```sh
(cd packs/commerce/core && GOWORK=off go test -count=1 ./...)
(cd packs/commerce/lint && GOWORK=off go test -count=1 ./...)
```

## Boundaries

- This pack contains pure domain logic, charters, and open linters only. Commercial storefront runtime binaries, OMS/payment adapters, console UI, and licensing live in `geometer-enterprise/verticals/commerce-app/`.
- Direct orders placed on a storefront bypassing the Guard cannot be blocked inline; they are detected out-of-band via read-only audit or OMS polling.
