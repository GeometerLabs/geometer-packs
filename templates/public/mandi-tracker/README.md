# Mandi net-price & season cost tracker (W3.6 / T22)

Market: Public / Village, community and learning (farmers, FPOs, and village producer groups).

A private per-farmer season cost ledger and dated official mandi net-price calculator backed by a compiled Go binary (`agents/go/cmd/mandi`) and SQLite. Throughout the season a farmer logs short input costs on WhatsApp (*"DAP 2400"*, *"Tractor 3 hrs 1800"*, *"Labour 1200"*). At harvest, entering the yield in quintals calculates total cost, cost per acre, and **exact break-even price per quintal** in Go code. When comparing sale options, the dated official mandi-rate adapter reads Agmarknet / e-NAM / operator-uploaded CSV or JSON feeds, subtracts transport/freight, loading/hamali, and mandi commission %, and shows **net rupees in hand** side-by-side against a local trader's offer — clearly highlighting any offer below break-even.

## Quickstart (2 commands, no paid account required)

```sh
(cd agents/go && go build -o bin/mandi ./cmd/mandi)
node agents/templates/public/mandi-tracker/scripts/hand-check.ts
```

To run the full test suite and generate a Guard spec:

```sh
node --test agents/templates/public/mandi-tracker/test/
node agents/templates/public/mandi-tracker/scripts/guard-spec.ts
```

To run the local HTTP service directly on the example settings and fresh CSV fixture:

```sh
agents/go/bin/mandi --data /tmp/mandi-demo \
  --settings agents/templates/public/mandi-tracker/settings/indore-fpo.example.json \
  --rates agents/templates/public/mandi-tracker/fixtures/mandi-rates-fresh.csv \
  --listen 127.0.0.1:8782
```

## Limits held outside the AI

All seven invariants below are enforced in deterministic Go code and SQLite (`agents/go/internal/mandi/`), never by LLM arithmetic:

| Rule | Rule id | What it enforces |
| --- | --- | --- |
| Deterministic Go arithmetic | `deterministic-kharch-math` | Total cost, cost per acre, exact break-even per quintal, freight, hamali, commission %, and net-in-hand run in Go code only. |
| Mandatory source & date attribution | `mandatory-quote-attribution` | Every mandi output carries `source`, `mandi_name`, `crop`, `grade`, `unit`, `quote_date`, and the disclaimer *"Past mandi modal rate is not a guaranteed sale price."* |
| Strict freshness cutoff (>48h refused) | `refuse-stale-or-missing-feed` | If the official rate feed is missing or older than 48 hours, the binary refuses with HTTP 422 (`feed_stale` / `feed_missing`) instead of guessing a price. |
| Below-break-even warning | `highlight-below-break-even` | Local trader offers (and mandi net estimates) below the farmer's recorded break-even cost per quintal are flagged explicitly with the rupee shortfall. |
| Private per-farmer ledger isolation | `per-farmer-isolation` | Every season and expense query enforces `farmer_id` ownership; another farmer receives HTTP 403 (`ErrUnauthorizedUser`) and cannot see or alter another farmer's costs. |
| Opt-out honoured persistently | `opt-out-stop` | `STOP` immediately halts daily mandi rate alerts and survives restarts in SQLite. |
| No trade execution or money movement | `read-only-rates-no-trading` | The agent records costs and compares dated public modal rates; it never places trades, holds produce, or moves money. |

## What this template does not claim

- **Past mandi modal rate is not a guaranteed sale price.** Actual auction prices depend on lot moisture, quality/grade, arrival volume, and local market conditions on the day of sale.
- **Checked against dated CSV/JSON fixtures and the compiled Go binary only.** No live Agmarknet/e-NAM API credentials or WhatsApp Business account are connected in this folder.
- **No profit or income promise.** The tracker shows the farmer's own recorded costs next to dated official rates so the farmer decides where and when to sell.
- **See [Deferred.md](Deferred.md)** for everything not yet built (scheduled Agmarknet/e-NAM fetchers, rural dialect voice-note transcription, native-language packs, and FPO admin views).
