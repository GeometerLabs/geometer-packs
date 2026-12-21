# Geometer Markets White-Box Examples

Every file in this directory is a **code example, not a recommendation**. All
examples are full, readable Apache-2.0 source code operating exclusively on
generic index ETFs (`NSE:NIFTYBEES`), index derivatives (`NFO:NIFTY...`), or
synthetic datasets. No real historical price data or named individual stock
tickers are bundled anywhere in this repository.

## Examples

| # | Python (`examples/python/`) | Go (`examples/go/`) | What it demonstrates |
|---|---|---|---|
| 1 | `01_ma_crossover.py` | `01_ma_crossover/main.go` | Minimal `gm-strategy/1` moving-average crossover on `NSE:NIFTYBEES` |
| 2 | `02_opening_range_breakout.py` | `02_opening_range_breakout/main.go` | Deterministic IST session clock (`09:15-09:30` range) and pre-cut-off intraday flattening |
| 3 | `03_short_strangle_with_stop.py` | `03_short_strangle_with_stop/main.go` | Index option structure demonstrating `option_worst_case` refusal on unhedged legs vs hedged wings with a combined-premium stop |
| 4 | `04_mcp_agent_guarded.py` | `04_mcp_agent_guarded/main.go` | AI-agent boundary through the local Order Guard (`/v1/*`): tools-only prompt refusal, limit inspection, charge preview, external cap enforcement, and strategy-scoped `no_new_risk` pause |

## Synthetic test data (`examples/data/`)

- `synthetic_niftybees_5m.jsonl`: 150 mathematically generated 5-minute OHLCV bars
  for `NSE:NIFTYBEES` (`"synthetic": true`).
- `synthetic_index_options.jsonl`: 160 mathematically generated 5-minute OHLCV
  bars across `NFO:NIFTY26DEC25000CE`, `NFO:NIFTY26DEC25000PE`,
  `NFO:NIFTY26DEC25500CE`, and `NFO:NIFTY26DEC24500PE` (`"synthetic": true`).

To backtest against real history, supply data exported from your own broker API
or local files; Geometer Markets does not distribute market data.

## Quick protocol smoke test

Each Python example speaks ADR 004 `gm-strategy/1` over `stdin` and `stdout`:

```sh
PYTHONPATH=sdk/python python3 examples/python/01_ma_crossover.py <<'EOF'
{"v":"gm-strategy/1","type":"hello","id":1,"mode":"backtest","account_id":"paper-1","strategy_id":"demo","clock_tz":"Asia/Kolkata"}
{"v":"gm-strategy/1","type":"market","seq":1,"ts":"2026-04-06T03:45:00.000000000Z","bar":{"instrument":"NSE:NIFTYBEES","interval":"5m","open":"250.00","high":"250.50","low":"249.50","close":"250.25","volume":"10000"}}
{"v":"gm-strategy/1","type":"decide","id":2,"ts":"2026-04-06T03:45:00.000000000Z","view":{"positions":{"NSE:NIFTYBEES":"0"},"marks":{"NSE:NIFTYBEES":"250.25"},"equity":"100000","cash":"100000","allocation":"100000","open_orders":0}}
{"v":"gm-strategy/1","type":"shutdown","id":3,"reason":"done"}
EOF
```

Build all Go examples offline (standard library only):

```sh
GOWORK=off GOPROXY=off go -C examples/go build ./...
```
