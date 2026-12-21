# Markets Domain Pack (`packs/markets`)

Apache-2.0 pure-Go deterministic trading & pre-trade risk kernel, crash-test scenario catalog, dated exchange/broker reference data, and `geometer.charter/1` charter for **Order Guard**.

## What Is Included

- [`geometer.charter.json`](geometer.charter.json) — Machine-checkable `geometer.charter/1` boundary specification for exchange order-rate caps (< 10 OPS), fail-flat stop switches, daily loss/streak limits, worst-case options exposure, and unknown-outcome broker reconciliation.
- [`core/`](core/) — Pure, deterministic, stdlib-only Go kernel (zero `net`, `os`, `log`, `database/*`, wall-clock, or randomness dependencies):
  - `decimal/` & `money/` — High-precision fixed-point decimal arithmetic designed specifically for tick sizes, option Greeks, statutory taxes, and PnL accounting (intentionally kept separate from `packs/commerce/core/decimal`).
  - `risk/` — Pre-trade Order Guard checks, rate limits, fail-flat modes, stop switches (`kill`), drawdown & streak cooloffs, and retail guardrails.
  - `optrisk/`, `optionchain/`, `pricing/`, `volatility/` — Worst-case options exposure, margin estimates, and option-chain structures.
  - `costs/` & `costs/india/` — Dated NSE/BSE exchange, clearing, SEBI, GST, and STT charge calculations.
  - `order/`, `ledger/`, `portfolio/`, `account/`, `instrument/`, `calendar/`, `marketdata/` — Deterministic order book, ledger, and session calendar primitives.
  - `backtest/`, `paperfill/`, `sim/`, `runtime/`, `builder/`, `gauntlet/`, `holdout/`, `monitor/`, `tca/`, `validation/`, `contribution/`, `scenarios/`, `refdata/` — Deterministic simulation, validation, and stress-testing engines.
  - `attest/` — Local `Ed25519` hash-chain checkpoints and OpenTimestamps helpers.
- [`scenarios/`](scenarios/) — The 13 Phase 1 safety & integrity crash scenarios (`scenarios.json` + `README.md`), including OPS bursts, fat-finger caps, daily loss limits, 5-loss cooloffs, terminal stop switch under load, bot privilege escalation, `outcome_unknown` recovery, duplicate `client_order_id`, naked short options, silent strategy subprocesses, tampered records, and outside-order detection.
- [`refdata/`](refdata/) — Dated, sourced exchange (`venues/`) and broker (`brokers/`) reference data (data only, no executable code).
- [`explore/`](explore/) — `geo/2` state-space exploration world wired to `../core`, `geometer-sdk/go`, and `geometer-enterprise/verticals/markets-app`.
- [`sdk/python/`](sdk/python/) — Open-source Python SDK (`geometer-markets`) for strategy authoring, backtesting, and guard-client calls.
- [`examples/`](examples/) & [`docs/`](docs/) — Go and Python example strategies, synthetic data fixtures, threat model, compliance notes, and ADRs.

## Standalone Verification

`packs/markets/core/` is 100% standalone with zero third-party Go dependencies, and `packs/markets/explore/` verifies the `geo/2` exploration adapter:

```sh
(cd packs/markets/core && GOWORK=off go test -count=1 ./...)
(cd packs/markets/explore && GOWORK=off go test -count=1 ./...)
```

## Tools-Only Boundary

Geometer Markets provides self-hosted execution, risk-control, and verification primitives only. It ships no trading strategies for sale, no market commentary, and no performance claims. Commercial broker adapters, egress static-IP tooling, and the `geometer-markets` CLI binary live in `geometer-enterprise/verticals/markets-app/`.
