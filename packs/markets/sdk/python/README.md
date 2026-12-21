# `geometer-markets` Python SDK

Apache-2.0 licensed, zero-dependency Python package for **Geometer Markets**.

## Distribution (Offline Local Release Artifact — Not Published to PyPI)

`geometer-markets` wheels are distributed exclusively as **offline local release
artifacts** (marked `Private :: Do Not Upload` and not published to PyPI):

- **Platform release wheels** (`py3-none-<platform>.whl`) bundle the compiled
  `geometer-markets` executable inside `geometer_markets/bin/` so the
  `geometer-markets` console script executes directly after offline install:
  ```sh
  pip install --no-index --find-links dist/python geometer-markets
  ```
- **Pure-Python SDK-only wheels** (`py3-none-any.whl`) contain only the Python
  SDK modules and require the standalone `geometer-markets` binary from Geometer
  releases (`https://markets.geometer.dev/releases`) on `PATH` or configured via
  `GEOMETER_MARKETS_BIN`.

## Modules

- `geometer_markets.strategy` (`Strategy`, `View`, `Target`, `Hold`, `run`):
  Speaks the deterministic `gm-strategy/1` JSON-lines protocol over `stdin` and
  `stdout` with the `geometer-markets` Go engine across `backtest`, `paper`, and
  `run` modes. All prices, quantities, and indicators use exact `Decimal`
  arithmetic and canonical base-10 wire strings.
- `geometer_markets.guard` (`GuardClient`, `RefusedError`, `GuardError`, ...):
  Pure standard-library client for the local Geometer Order Guard (`/v1/*` API).
  Enforces loopback URLs by default and maps every structured guard refusal to a
  typed exception carrying `code`, `message`, `limit`, and `decision_id`.
- `geometer_markets.backtest` (`run_backtest`, `BacktestResult`):
  Invokes the local `geometer-markets` engine binary for deterministic backtests
  and parses the resulting digest and summary.
- `geometer_markets.cli`:
  Thin entry point for the `geometer-markets` console script that locates the
  bundled platform binary (or a binary on `PATH`) and forwards arguments directly.

## Running unit tests

```sh
python3 -m unittest discover -s sdk/python/tests -v
```

No external packages or network access are required.
