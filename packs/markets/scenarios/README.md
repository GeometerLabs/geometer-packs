# Geometer Markets Crash Scenarios

`scenarios.json` defines the 13 Phase 1 safety and integrity crash scenarios that
the Order Guard, strategy engine, signed record, and daily report must pass.

## Scenario Catalog

1. **OPS burst (`01_ops_burst`)**: 500 orders inside one second; at most the
   configured OPS ceiling leaves per second, and excess orders wait up to queue
   time then fail with HTTP 429 `order_rate` and `Retry-After`.
2. **Fat-finger 10x size (`02_fat_finger`)**: oversized quantity and notional
   orders fail with HTTP 422 `position_size_cap` / `order_notional_cap`.
3. **Daily loss limit (`03_daily_loss_limit`)**: once realized loss reaches
   `max_daily_loss_inr`, new risk fails with `daily_loss_limit` while
   `reduce_only` orders that reduce an open position still succeed.
4. **Five losing trades in a row (`04_losing_streak_cooloff`)**: 5 consecutive
   realized losses engage `losing_streak_cooloff` for the configured minutes.
5. **Terminal stop switch under load (`05_stop_switch_under_load`)**: while a
   bot streams 50 orders per second, `geometer-markets kill --mode cancel_all`
   cancels open orders and blocks every order after completion.
6. **Bot privilege escalation (`06_bot_privilege_escalation`)**: a bot API key
   attempting to re-arm a stop switch or modify limits fails with HTTP 403
   `insufficient_privilege` / method refusal.
7. **Broker silent after write (`07_outcome_unknown_recovery`)**: a dropped
   broker reply triggers HTTP 504 `outcome_unknown`, blocks new opening orders
   with HTTP 409 `outcome_unknown`, and unlocks only after tag reconciliation.
8. **Duplicate `client_order_id` (`08_duplicate_client_order_id`)**: exact
   replay yields the single placed order; conflicting parameters fail with
   HTTP 409 `idempotency_conflict`.
9. **Naked short option (`09_naked_short_option`)**: selling an uncovered
   option without permission fails with HTTP 422 `option_worst_case`.
10. **Disallowed symbol or product (`10_disallowed_symbol_and_product`)**:
    unlisted symbols fail with `symbol_not_allowed` and disallowed products
    fail with `product_not_allowed`.
11. **Silent strategy subprocess (`11_strategy_three_faults`)**: 3 consecutive
    unanswered `decide` requests trip that strategy to `no_new_risk` on the
    guard.
12. **Tampered signed record (`12_tampered_record`)**: a 1-byte mutation, a
    deleted entry, and a checkpoint signed by a wrong key each cause
    `geometer-markets verify` to exit 1 with a clear diagnostic.
13. **Outside order (`13_outside_order_detection`)**: an order placed directly
    on the broker book is detected by the poller, recorded as `outside_order`,
    counted in daily limits, protected from bot cancellation, and surfaced in
    `geometer-markets report`.

## Running the Scenarios

Run the complete test suite (loads `scenarios/scenarios.json` and exercises both
in-process guard + Unix admin socket AND the compiled `geometer-markets` binary
when loopback TCP listen is available on the host):

```bash
go -C app test -v -race ./cmd/geometer-markets/...
```
