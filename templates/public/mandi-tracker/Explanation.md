# Explanation — Mandi net-price & season cost tracker (W3.6 / T22)

## Why every number is computed in Go, never in an LLM

Farmers making harvest-day sale decisions need exact rupee arithmetic and honest, dated market numbers. Language models frequently drift on multi-step percentage deductions or hallucinate plausible-sounding mandi prices when a feed is down.

This template enforces three strict boundaries in `agents/go/internal/mandi/`:

1. **Season input-cost ledger (`kharch.go`).**
   `ParseExpenseText` deterministically extracts item, category, quantity note, and rupee amount from short WhatsApp messages (`"DAP 2400"`, `"Tractor 3 hrs 1800"`, `"Labour 1200"`). Expenses are persisted in WAL-mode SQLite (`synchronous = FULL`), scoped by `(farmer_id, season_id)`. `GetSeasonSummary` sums paise integers to avoid floating drift and computes `CostPerAcreInr` and `BreakEvenPerQuintalInr` once yield is recorded.
2. **Dated official mandi modal-rate adapter (`rates.go`).**
   `LoadRatesCSV` and `LoadRatesJSON` reject any quote missing `source`, `mandi_name`, `crop`, `unit`, `quote_date`, or positive `modal_rate_inr`. `LookupFreshQuote` checks `now.Sub(quote.QuotedAt) <= 48h` (configurable `max_feed_age_hours`, default 48h). If the feed is missing or stale (>48h), it returns `ErrFeedMissing` or `ErrFeedStale` (HTTP 422) and refuses to quote.
3. **Deterministic net-in-hand comparison (`compare.go`).**
   `CompareNetPrice` subtracts transport/freight, loading/hamali, and `modal_rate * (commission_pct / 100)` from the fresh official modal rate, compares the net per-quintal and lot total against the local trader's offer, and flags `TraderBelowBreakEven` / `MandiBelowBreakEven` with exact rupee shortfalls. Every response attaches `RateDisclaimer` (*"Past mandi modal rate is not a guaranteed sale price."*).
4. **Opt-out durability (`kharch.go` & `compare.go`).**
   `SetStopped` writes `stopped = 1` in SQLite; `SendDailyRateAlert` checks `IsStopped` before looking up rates or logging alerts, ensuring `STOP` holds across restarts.

## Binary interface (`agents/go/cmd/mandi`)

The compiled binary `agents/go/bin/mandi` supports:
- **HTTP server**: `mandi --data <dir> --rates <feed.csv> --settings <file> --listen 127.0.0.1:8782`
- **Stdio JSON-lines mode** (used by `scripts/hand-check.ts` and tests against the real compiled binary with real restarts): `mandi --stdio --data <dir> --rates <feed.csv> --settings <file>`
- **Container health check**: `mandi health http://127.0.0.1:8782/readyz`
