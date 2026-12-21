# Geometer Markets: the implementation plan

Owner, 5 Dec 2026: "use geometer.markets. we'll sell tools, I don't want to sell stuff needing RA and IA. check trademarks and domains too. agree with your recommendations, create full implementation plan."

The product, its parts, its rules and the decisions are in [product/geometer-markets.md](../product/geometer-markets.md). This document says how it gets built: the repository, what is copied from where, what is new, the work in each phase, the tests, and the exit checks. When Phase 0 creates the repository, this plan moves to `markets/docs/plan.md` (the Trust pattern) and this file keeps a pointer.

Facts about the source code come from reading Fair (`~/Work/fairstake/trader`, Go 1.26) and Dedun (`~/Work/dedun`, Go 1.25 modules under `go.work`) on 5 Dec 2026, with `go list -deps` on Dedun's core. No source tests were run for this plan.

---

## 0. Rules for the work

- **Owner's yes** before: creating the GitHub repository, any paid service (a cloud VM, the hosted pool), any order in a real broker account, publishing (binaries, the public checker), any push, and any deploy. Everything else runs without asking.
- **Commits:** after every sub-step, on local `main` of the new repository; never push (the owner pushes).
- **The machine:** one heavy command at a time through `heavy.sh` (`HEAVY_FAST=1` allowed). Work streams write code and compile; they run no test suites. One test pass per phase, after the streams are merged.
- **Comments:** every new and changed file carries its purpose and the why; every copied file names its source (`// From fairstake/trader/pkg/charges/calculator.go, 5 Dec 2026; changes: ...`).
- **No bloat:** copy only the closure that is needed (section 2); delete what a copied file brings that the product does not use, in the same step.
- **Licences:** no AGPL, GPL, LGPL or MPL in anything shipped. `go-licenses` (or an equivalent scan) runs in every phase's test pass. Squid is not used.
- **Tools only:** the rules of product section 9a are tests (section 8 here), not good intentions.
- **Subagents:** Sonnet by default; each brief carries these rules, the files it owns, and "write comments".

---

## 1. The repository

A private repository `markets` (local first at `~/Work/geometer/markets`; on GitHub as `GeometerLabs/markets` with the owner's yes). Go 1.27 toolchain, modules declared at `go 1.25` like Dedun, one `go.work`.

```
markets/
  go.work
  core/                     Go module, pure: stdlib only, no network, no clock, no files (Dedun's rule)
    decimal money instrument order account calendar marketdata
    costs/            Dedun's fee functions + costs/india (new: charge lines)
    ledger portfolio refdata
    risk/             Dedun's gate and switch + new checks (allowlist, product, price band, charges share, options worst case)
    optrisk/          Fair pkg/risk (maxloss, policy, exposure), pure, as is
    sim/ sim/fill     Dedun's simulated exchange + T+1 and intraday square-off
    runtime/          Dedun's engine (crypto-only parts removed, section 2)
    backtest/
    attest/           Dedun's chain + decision and order entries
  adapters/                 Go module: talks to the outside world
    ports/            Dedun's ports, trimmed for brokers
    conformance/      Dedun's suites
    refdatafs/        loads refdata/ from disk
    venues/shadow/    paper trading on sim.Exchange
    brokers/
      kite/ upstox/ composite/ xts/ noren/ fyers/ groww/     from Fair's adapters + pkg/brokers clients
      internal/http   Fair's http.go: breaker, limiter, outcome-unknown, source-address binding
      internal/tag    Fair's tag.go
    egress/           binds outgoing calls to the static address; the hosted-pool client (Phase 6)
    timestamping/opentimestamps/
  app/                      Go module: the program
    cmd/geometer-markets/   the one binary
    internal/
      guard/          the local API (Geometer order API + Kite drop-in), checks orchestration, OPS queue
      engine/         live and paper drivers around core/runtime (backtest uses core/backtest)
      strategyproc/   the stdio JSON strategy protocol (runtime.Strategy over a pipe)
      store/          SQLite state (sessions, placement claims, limits, address history), encrypted secrets
      record/         the chain store on disk (from Dedun platform/go/pkg/attestation), checkpoints, anchors
      report/         the daily report (HTML, JSON, email)
      address/        create, use, check, the weekly change rule
      session/        broker login on localhost, daily logout, morning reminder
      mcp/            MCP server over the guard's API
      initwizard/     geometer-markets init
  verify/                   Go module, public (exported to geometer-verify markets/): the record checker
  sdk/python/               the Python package geometer-markets (open, Apache-2.0)
  examples/                 the four examples, Python and Go (open)
  refdata/                  data only: venues/nse, venues/bse (calendar, instruments series, fees), brokers/*.json (brokerage)
  tools/                    layercheck (from Dedun), licence scan, export-public (from Trust), wordcheck
  scenarios/                crash tests (Phase 1) as data + a runner
  docs/                     plan, ADRs, threat model, compliance note, Deferred.md, Explanation.md
```

**Layer rules** (Dedun's `tools/layercheck`, copied with `module_prefix` changed, Python and `interface` rules dropped, `namescan` and `flagcheck` not copied):

- `core` imports only `core` and the standard library; no `net`, `os`, `log`, random, `time.Now`, timers, `time.LoadLocation`.
- `adapters` may import `core`; never `app`.
- `app` may import both.
- `verify` imports only `core/attest` (vendored copy at export) and the standard library, so it can be public alone.
- `refdata` holds no code; `sdk/python` imports nothing from Go.
- The baseline of allowed violations starts empty and stays empty.

---

## 2. What is copied, and what changes on the way in

### From Dedun

| Package | Copy | Change on the way in |
|---|---|---|
| `core/{decimal,money,instrument,account,order,calendar,marketdata,ledger,portfolio,refdata,risk,execution,sim,sim/fill,sim/internal/*,backtest,runtime,attest,attest/opentimestamps}` | The whole closure of the engine (17 packages from `go list -deps`), with `testdata/` (risk's golden files) | Module path renamed. **Removed:** `runtime/schedule.go` and the funding-window fields (then `core/execution` drops out), `runtime/protect.go` and `hedge.go` (venue-side stops for perpetuals), `risk/collateral.go` and the peg, liquidation-distance and margin-mode checks, `costs/funding.go`, `marketdata.KindFunding/KindADLQuantile/KindOpenInterest`, `account.Funding`, `ledger.KindFunding`. **Kept but inert:** `sim`'s margin, liquidation and ADL code is in one package with the rest; it stays and is never fed perpetual rules (cutting it is later, Deferred). Every removal is in the same commit as the copy. |
| `order.Request` | — | **New field `Product`** (`intraday`, `delivery`, `carry`; Kite's MIS, CNC, NRML), included in the risk decision-ID hash and the canonical JSON. |
| `core/instrument` | — | NSE mapping: cash equity = spot with `QuantityStep` 1; index and stock futures and options = future/option with `UnitContracts` and `ContractSize` = lot size; tick 0.05 via `TickRule`; lot-size changes as new dated windows. A `Segment` per NSE/BSE segment (`NSE_EQ`, `NSE_FO`, `BSE_EQ`, `BSE_FO`). |
| `core/costs` | `TradeFee` stays for the simulator's generic path | **New `costs/india`:** an ordered list of charge lines, each `{name, basis (turnover / premium / brokerage+txn), side (buy / sell / both), segment, product, rate, cap, floor}`, rounded to the paisa per line; brokerage per broker as fixed, percentage with cap, or zero. Wired into `refdata.FeeSchedule` and `sim`'s fee lookup. Parity: Fair's shared `testdata/fixtures.json` must give the same numbers. |
| `core/sim` | — | T+1 for delivery buys (the shares are not sellable as delivery until settled), auto square-off of intraday positions at the broker's cut-off (data, per broker), rejection outside the day's price band (circuit) and off-tick prices. |
| `core/risk` | — | New checks with new refusal codes and limit fields: `symbol_not_allowed`, `product_not_allowed`, `segment_not_allowed`, `price_band` (Fair's `validatePriceBands`: 0.5% / ₹2 defaults, as data), `charges_share`, `option_worst_case` (calls `core/optrisk`), `daily_trade_count`. Confirm that `order.rate`'s `window` takes sub-second durations in JSON (`risk/limits.go`); if not, add it. Existing `strategy_daily_loss`, `strategy_losing_streak`, `account_daily_loss`, `order_notional_cap`, `open_orders`, `order_rate` are used as they are. |
| `core/attest` | — | `Report` gains `Decision` (approved or refused, limits version, config hash, refusal codes; plain structs, no import of `risk`) and `Order` (sent, modified, cancelled, broker answer, source address). `Report.key()` per kind; `entryHash`/`normalise` extended; version prefix `geometer-markets-attest/1`; `Mode` gains `backtest` and `paper`. |
| `adapters/{ports,conformance,refdatafs,venues/shadow,timestamping/opentimestamps,internal/{poll,retrywait}}` | Yes | `History.Funding` removed from the port. `CancelOnDisconnect` kept, returns `ErrUnsupported` for brokers. nats, websocket and secp256k1 are not needed: crypto venues are not copied. |
| `platform/go/pkg/attestation` + `cmd/attestor verify` | The file chain store and the verify command only | Into `app/internal/record` and `verify/`. The MCP SDK, parquet and jsonschema of `platform/go` are not pulled in by these. |
| `tools/layercheck` | Yes | As above. |

### From Fair

| Code | Copy | Change on the way in |
|---|---|---|
| `services/broker-gateway/adapters/{zerodha,upstox,composite,xts,noren,fyers,groww}.go`, `pkg/brokers/*` clients | Yes (adapters ~4.4k lines, clients ~3k) | Implement Dedun's `ports.Execution`, `ports.Account`, `ports.ReferenceData` (instrument dumps) on top. **Cut:** `pkg/logger` → `log/slog`; `repository` symbol caches → a small `SymbolStore` interface backed by `app/internal/store`; `EgressResolver` and `models.BrokerEgressIdentity` → `adapters/egress`; `GTTCapable`, `PostbackVerifier` dropped; `paper.go` not copied (paper is Dedun's shadow venue); the context keys and `ErrOutcomeUnknown` move into `brokers/internal`. A slim `brokers.Order` replaces Fair's `models.Order` (legs, product, tag, risk-reducing flag); the `Broker*` wire types are copied as they are. |
| `adapters/http.go`, `pkg/circuit`, `pkg/ratelimit` | Yes | `clientForContext` stops rebuilding a transport per request; one `http.Transport` per broker account whose `DialContext` uses `net.Dialer{LocalAddr: <static IPv6>}`, so calls cannot leave from another address. The outcome-unknown trace hook, the no-retry rule for POST/PUT and the breaker settings are kept. |
| `adapters/tag.go` | Yes | Tag prefix `G` (was `F`), same 20-character limit; strategy name kept in the record, not in the tag. |
| OPS limiter (`broker_service.go`) | The idea; the token bucket from `pkg/ratelimit` | Keyed by broker account **and exchange**, default 8 a second (limit field, maximum 10), with a short wait queue (default 300 ms) and refusal after it. Also enforced in `core/risk` as `order_rate`, so the backtest and the guard agree. |
| Placement claim (`placement_claims.go`) | The logic | Rewritten on SQLite (`store`), same states. |
| `pkg/charges` (`rate_card.json`, calculator, fixtures) | Fixtures and the rate card values | The numbers move into `refdata/venues/nse/fees.json` (dated, sourced) and `refdata/brokers/*.json`; the calculator's arithmetic becomes `costs/india`; Fair's fixtures become the parity test. **New data:** equity intraday and delivery, BSE, brokerage for Upstox, Fyers, Groww and the XTS and Noren brokers that users name. |
| `pkg/risk` (`maxloss.go`, `policy.go`, `exposure.go` + fixtures) | Yes, as is (stdlib only) | Into `core/optrisk`. |
| `services/trading/service/guard_*.go`, `risk.go`, `risk_budget.go`, `kill_modes.go`, `exposure_gate.go` | **Not copied** (tied to Fair's database, jobs and flags) | Read as the reference for the rules: daily trade cap, streak cool-off, post-loss pause, worst-case budget, unknown-outcome gate. Each rule is rebuilt on Dedun's gate with a test that names the Fair rule it follows. |
| `pkg/auditchain` (`auditchain.go`, `envelope.go`) | No | Dedun's `attest` already does more (signing, anchors). |
| Token expiry watcher, session warning | The schedule logic | Rebuilt in `session`; **fix Fair's bug**: the warning fires after Zerodha's 06:00 IST expiry; ours warns before the market opens and at login time. |
| Egress Terraform module, provisioner | Phase 6 only | Rebuilt without Squid and without `ignore_changes = all`. |

**Dependencies after the copy:** `sony/gobreaker` (MIT), `google/uuid` (BSD-3), `modernc.org/sqlite` (BSD-3, pure Go, so cross-compiling stays easy), `zalando/go-keyring` (MIT) for desktop secrets, the MCP Go SDK (check its licence in Phase 0), `golang.org/x/crypto`. Each is confirmed by the scan in Phase 0.

---

## 3. Key designs (each becomes an ADR in Phase 0)

### ADR 1: one binary, parts kept apart

`geometer-markets guard | address | backtest | paper | run | report | verify | kill | init | login | mcp`. The guard is a long-running process; `run` and `paper` start the engine and talk to the guard over the same local API that any bot uses, so the engine gets no back door. `backtest` uses no guard (no broker), but the same `core/risk` gate with the same limits file, so a refusal in backtest is the refusal live.

### ADR 2: the guard's API and keys

- Listens on `127.0.0.1` only (a server install binds to localhost too; remote use is through `geometer-markets connect`, an SSH tunnel).
- **Local keys:** each bot or agent gets its own key (`gm_live_...`), named and scoped (which accounts, which strategies, which limits file). A key never grants re-arming the stop switch or changing limits; only the person at the terminal (or the web page on localhost with a one-time code) can.
- **Geometer order API** (`/v1/orders`, `/v1/orders/{id}`, `/v1/positions`, `/v1/holdings`, `/v1/funds`, `/v1/charges/preview`, `/v1/limits`, `/v1/stop`, `/v1/record/head`): JSON, the same for every broker, with refusals as `{"refused": {"code": "...", "message": "plain sentence", "limit": "..."}}`.
- **Kite drop-in** (`/kite/...`): the Kite Connect v3 order, portfolio and margin routes, with Kite's own JSON and error shapes, so `KiteConnect(api_key=..., root="http://127.0.0.1:7878/kite")` and the bot's existing code work. Read-only routes (quotes, instruments, historical) are forwarded unchanged; they need no static address.
- Upstox drop-in in Phase 3b; others when users ask.

### ADR 3: sessions and secrets

- `geometer-markets login <broker>` runs the broker's login on `http://127.0.0.1:<port>/callback` (to check per broker in Phase 3: whether the broker's app settings accept a localhost redirect URL; if not, the user pastes the redirect URL back, as many tools do).
- The broker API secret and the day's access token are stored encrypted: the OS keychain on a desktop; on a server, a key file readable only by the service user, optionally behind a passphrase.
- **Daily logout:** the guard invalidates each session at a set time after the close (default 16:00 IST) and refuses orders until the next login. A morning reminder (report channel) before 09:00 IST.

### ADR 4: the strategy protocol

JSON lines over standard input and output, versioned (`gm-strategy/1`). The engine sends `hello` (strategy asks for its universe and cadence), `market` events, `due` questions and `decide` with a view snapshot (time, positions, marks, equity, allocation); the strategy answers `targets` (signed quantities per instrument, a reason). Implemented in Go as a `runtime.Strategy` proxy, so `core/runtime` does not change. Rules: a reply deadline (default 2 s live, none in backtest), a malformed or late reply means "no change" and is recorded; three in a row trip the stop switch for that strategy to "no new risk". Same results in every mode: the determinism test runs a Python strategy twice and compares digests.

### ADR 5: the record

One chain per broker account and mode. Entries: decision, order, broker answer, fill (with charges and the rate-card version), cash flow, stop-switch change, limits change, session login and logout, address change. Ed25519 key made at `init`, stored like the broker secrets; its public key printed and shown in every report. A checkpoint is signed at each day's close and at every stop-switch change. OpenTimestamps anchoring is **on by default for live** (it sends only a hash to public calendar servers; one setting turns it off). `geometer-markets verify <dir|bundle>` checks a record offline; the same code is the public checker.

### ADR 6: the static address

- **Binding, not proxying, when self-hosted:** the broker transport dials from the address with `net.Dialer.LocalAddr`, so there is no proxy on the trader's server.
- `address create --gcp --project <id>`: uses the user's `gcloud` (installed and logged in by the user; `init` offers it). It creates, in `asia-south1`: a dual-stack subnet, a reserved static external IPv6, the smallest VM type that runs the guard, a firewall that allows SSH through IAP only, and installs the guard as a service. Prints the address to paste into the broker. `--aws` in Phase 3b.
- `address use <ipv6>`: any server that already has a fixed IPv6.
- **Weekly change rule:** every change is recorded with its date; a second change in the same calendar week (Monday to Sunday, IST) is refused unless `--i-understand-the-broker-may-refuse`. 
- **IPv4 fallback** per broker (data: `refdata/brokers/fyers.json` says `ipv6: false`): `address create` adds a static IPv4 and says the cloud charges for it.
- `address check`: confirms the outgoing address with an echo service, then (Phase 3) does the broker test of ADR 7.

### ADR 7: proving the broker accepts the address

A call that is gated on the static IP but cannot trade: a limit buy of one unit of a liquid index ETF at a price below the day's lower price band, which the broker's risk system rejects for price. If the broker answers "IP not allowed", the address is not registered; if it answers with the price rejection, the address is accepted. The exact error texts per broker are recorded in Phase 3 (owner's account, owner's yes) and become data. If a broker accepts such an order instead of rejecting it, the guard cancels it at once and the method is marked unsafe for that broker.

### ADR 8: what the guard cannot do

Stated in the product, the docs and every report: it cannot block orders sent by other programs or the broker's app (it reads the broker's order book every 5 s while the market is open, flags them as outside orders, counts them in the limits, and can engage the stop switch on them); it cannot stop a trade that is inside the limits; it does not protect a server that is fully taken over.

---

## 4. Phases

Sizes: **S** under a day of agent work, **M** one to three days, **L** more. Streams inside a phase run in parallel, each owning its listed paths.

### Phase 0: the repository and the contract (M)

| Stream | Work | Owns |
|---|---|---|
| 0a Skeleton | `markets/` with `go.work`, the four modules, `tools/layercheck` + `rules.json`, `Makefile` (`check`, `test`, `race`, `layers`, `licences`), CI file (not run until the GitHub repo exists), README with the parts | root, `tools/` |
| 0b Dedun copy | Copy the closure of section 2, rename the module path, make the removals, add `order.Request.Product`, keep golden testdata | `core/`, `adapters/{ports,conformance,refdatafs,venues/shadow,timestamping}` |
| 0c Fair copy | Copy `pkg/risk` → `core/optrisk`; copy the adapters and clients into `adapters/brokers` with the cuts of section 2 (compiling against stub ports where the port work is not done) | `core/optrisk`, `adapters/brokers` |
| 0d Docs | ADRs 1 to 8, the threat model, `docs/compliance.md` (product section 9a as rules + where each is tested), `Deferred.md`, `Explanation.md` | `docs/` |

Owner, in parallel: the lawyer questions (product section 10) and the trademark search (product section 12).

**Exit check:**
- Layer check clean with an empty baseline; licence scan clean; `go vet` clean.
- Dedun's own tests for every copied core package pass in the new module (one test pass; the removals do not break them, or each break is explained and fixed).
- Fair's `pkg/risk` tests and the adapters' existing tests pass in their new place.
- An independent review of ADR 2 (API and keys), ADR 5 (record) and ADR 7 (broker proof), by a reviewer who sees only the ADR text, finds no open fault, or each fault is fixed.

### Phase 1: the guard on paper (L)

| Stream | Work | Owns |
|---|---|---|
| 1a Risk | New checks in `core/risk` (section 2) with refusal codes and golden tests; the limits file format for retail (`limits.json`, plain names, every field required on first run, `init` fills defaults the user confirms) | `core/risk`, `core/optrisk` glue |
| 1b Costs | `core/costs/india`; `refdata/venues/nse/fees.json` from Fair's rate card (dated `2026-04-01`, sources cited) for F&O; parity test on Fair's fixtures | `core/costs`, `refdata/venues/nse/fees.json` |
| 1c Record | `core/attest` entries; `app/internal/record` (chain store, checkpoints, anchors); `verify/` module; `geometer-markets verify` | `core/attest`, `app/internal/record`, `verify/` |
| 1d Guard | `app/internal/guard` (Geometer API, Kite drop-in for the order routes, local keys, OPS queue, outside-order poller, stop switch commands), `app/internal/store`, the paper venue wired in (shadow on live or replayed data) | `app/internal/{guard,store}` |
| 1e CLI and report | `cmd/geometer-markets`, `init` (paper setup in under 10 minutes), `kill`, `report` (HTML + JSON file; email through the user's own SMTP settings) | `app/cmd`, `app/internal/{initwizard,report}` |
| 1f Scenarios | The crash scenarios below as data + a runner that drives a fake bot against the guard on paper | `scenarios/` |

**Crash scenarios (all must pass):**
1. A bot sends 500 orders in one second: at most the OPS limit leave each second; the rest wait up to the queue time, then are refused with `order_rate`.
2. A bot sends a sell when it means a buy, ten times the usual size: refused by `order_notional_cap` or position size.
3. The daily loss limit is reached: new risk refused; orders that reduce a position still go.
4. Five losing trades in a row: cool-off for the set minutes.
5. The stop switch from the terminal while 50 orders a second flow: no order leaves after the command returns; open orders cancelled in `cancel_all` mode.
6. A bot's key tries to re-arm the stop switch or change limits: refused.
7. The paper broker stops answering after the order is written: outcome unknown; no new opening orders until it is resolved by the tag lookup.
8. The same client order id twice: one order.
9. A naked short option without permission: refused by `option_worst_case`.
10. An order in a symbol not on the list, or a product not allowed: refused.
11. A strategy process that stops answering three times: that strategy goes to "no new risk".
12. One byte of the record changed, one entry removed, one checkpoint signed by another key: `verify` fails each, with a reason.
13. An order sent outside the guard (fake broker order book): flagged in the report and counted in the daily limits.

**Exit check:** the 13 scenarios pass from the built binary; charges for 50 sample orders equal Fair's fixtures to the paisa; `init` to a running paper bot in under 10 minutes on a fresh user account of this machine (timed, no docs); the compliance tests of section 8 pass.

### Phase 2: the static address (M)

| Stream | Work | Owns |
|---|---|---|
| 2a Binding | Source-address dialer in `adapters/brokers/internal/http`; a test that a forced other address fails; IPv4 fallback | `adapters/brokers/internal/http`, `adapters/egress` |
| 2b Address CLI | `address create --gcp`, `use`, `check` (echo part), the weekly change rule, the address history in the store and the record | `app/internal/address` |
| 2c Server install | The guard as a `systemd` service, the container image, `connect` (SSH tunnel through IAP), log rotation, automatic restart, update command | `app/internal/address/install`, `deploy/` |

**Exit check:** in the owner's Google Cloud account (geometerlabs only; owner's yes; a few rupees, the VM deleted after): `address create` on a clean project gives a reserved IPv6; calls to an echo service show that address and never another; a forced other source address fails closed; the VM rebuilt keeps the address; the weekly rule refuses a second change. Not checked here: broker acceptance (Phase 3).

### Phase 3: real brokers (L, in two parts)

**3a: Zerodha first.**

| Stream | Work |
|---|---|
| 3a-1 | `adapters/brokers/kite`: ports on top of Fair's adapter; Kite's instrument dump → `ReferenceData` with canonical IDs; Kite Ticker WebSocket (read-only, binary format) → `MarketStream` (new: Fair has no market-data stream); historical candles → `History` where the user's API plan includes it |
| 3a-2 | `session`: Kite login on localhost (or paste-back), daily logout, morning reminder |
| 3a-3 | Recorded fixtures: one recorded session per route from the owner's account (redacted, stored under `adapters/brokers/kite/testdata`), so the conformance suites run offline |
| 3a-4 | The Kite drop-in routes completed (orders, modify, cancel, order history, trades, positions, holdings, margins, order margins for the margin check) |

**Exit check (3a):** Dedun's `RunExecution` and `RunAccount` conformance suites pass on the recorded Kite fixtures. Then, with the owner's yes, in the owner's Zerodha account: the static IPv6 registered in the Kite developer console; ADR 7's proof (the price-band rejection) seen; one limit order far from the market placed through the guard with the pykiteconnect library unchanged except `root`, then cancelled; the record and the report show both, and `verify` passes. Real money is at risk only as far as that one order.

**3b: the other brokers,** in this order: Upstox (with its drop-in), XTS and Composite, Noren, Fyers (IPv4 path), Groww. Each: ports, recorded fixtures, conformance offline, then one live proof in an account the owner or a pilot user holds (each with a yes). AngelOne and Dhan only when users ask. AWS for `address create --aws`.

### Phase 4: the framework for India (L)

| Stream | Work | Owns |
|---|---|---|
| 4a Reference data | `refdata/venues/nse` and `bse`: calendars 2026 and 2027 with holidays and special sessions (from the exchanges' circulars, cited), segments, series for index and stock derivatives with lot sizes and expiries (dated), equity tick rules; fees for equity intraday and delivery and BSE; a `refdata update` command that diffs a broker's instrument dump against the data (`refdata.Compare`) and writes a dated change for review, never in place | `refdata/`, `app/internal/refdataupdate` |
| 4b Simulator | T+1, intraday square-off, price bands, tick rejection (section 2) with determinism tests | `core/sim` |
| 4c Strategy protocol | `app/internal/strategyproc` (ADR 4), the Go module's `Strategy` helpers, `run`/`paper`/`backtest` wired to it | `app/internal/strategyproc`, `app/internal/engine` |
| 4d Python package | `sdk/python`: `Strategy`, `View` with plain indicators (moving averages, highest, lowest, returns, ATR), `run()`, `geometer_markets.guard` client, typed errors carrying refusal codes; wheels per platform that carry the binary (macOS arm64/amd64, Linux amd64/arm64, Windows amd64), the binary's own terms in the wheel; `pip install geometer-markets` then `geometer-markets init` works | `sdk/python` |
| 4e Examples | The four examples of the product plan, white box, on index instruments or made-up instruments; each has a backtest on bundled synthetic data (no real price data in the repo or the docs) | `examples/` |
| 4f MCP | `app/internal/mcp`: tools `preview_order`, `place_order`, `cancel_order`, `positions`, `limits`, `stop` (engage only), `record_head`; refuses any tool call that asks for a trade idea; the AI refusal evaluation (section 8) | `app/internal/mcp` |

**Exit check:** each example runs in backtest and paper with the same code, and live in the owner's account with a yes; two backtests give the same digest, with a Python strategy too; the NSE fee data equals Fair's fixtures where they overlap; from `pip install` to a paper bot in under 10 minutes on a fresh machine (timed, no docs); the compliance tests pass.

### Phase 5: release, docs and the site (M)

| Stream | Work |
|---|---|
| 5a Release | Signed binaries (the release flow of the other products), checksums, SBOM; geometer-releases `markets/`; thin stdlib Python SDK distributed via Git / GitHub Release tarball (no PyPI publishing) |
| 5b Public checker | `tools/export-public` (from Trust, with its leak scan) exports `verify/` to geometer-verify `markets/` under Apache-2.0 |
| 5c Docs | geometer-docs: `src/products.json` entry `markets` and `src/content/docs/markets/` (install, quickstart, limits, static address, brokers, strategies in Python, AI agents, verify a record, the compliance note "what Geometer Markets does not do") |
| 5d Site | public-web: `src/products.ts` entry `markets` (its own palette colour at matched lightness, contrast ≥ 4.5:1), `src/sites/markets/` (home with an interactive "one order through the guard" card like Trust's mode card, no scripts needed), the apex gets a third banner (the one-screen fit tests updated for three banners at 1280×720 and 390×664), Firebase site `geometer-markets` + `markets.geometer.dev` (Cloudflare record by the owner) |
| 5e Word check | The site and docs build refuse the words of product section 9a rule 8 in product pages |

**Exit check:** the release gate of the other products (told to the owner before it starts); the Phase 1 scenarios from the released binary on a fresh machine; the e2e tests of public-web and the docs tests pass; then each publish and each deploy with its own yes.

### Phase 6: the hosted address pool (L; paid; owner's yes)

- A small Go CONNECT proxy: per-user mutual-TLS client certificate (no passwords on the server), one /128 per user bound with `net.Dialer.LocalAddr`, CONNECT only to the broker domains in `refdata/brokers`, no traffic inspection (it cannot read the TLS inside).
- Two VMs in `asia-south1` in the geometerlabs project, Terraform rebuilt from Fair's module without Squid and without `ignore_changes = all`; an allocation service with Fair's states (pending, provisioning, ready, failed) and release; each user's address kept when a VM is replaced (the /96 is reserved).
- Signup and billing (the Agents fleet's account pages, or Razorpay as decided then).
- `adapters/egress` client: the guard at home dials through the pool with its certificate.

**Exit check:** one user's calls leave only from their address; another user's certificate cannot use it; a pool VM lost and replaced keeps every address; no broker token or order body is visible on the pool server (a capture on the server shows only TLS).

---

## 5. Order and dependencies

```
Phase 0 ──► Phase 1 ──► Phase 3a ──► Phase 3b
              │            ▲
              └► Phase 2 ──┘
Phase 1 ──► Phase 4 (4a, 4b can start after Phase 0)
Phase 3a + 4 ──► Phase 5 ──► Phase 6 (later, with the owner's yes)
```

The first point where a real user can use it: after Phase 3a (Zerodha, self-hosted, Python bots through the drop-in). The framework (Phase 4) and the release (Phase 5) follow. A private pilot with 5 to 10 API traders the owner knows can start at the end of 3a, with the owner's yes, before the public release.

---

## 6. What the owner does

| When | What |
|---|---|
| Phase 0 | Say yes to the GitHub repository `GeometerLabs/markets` (private); send the lawyer questions; run the trademark search (IP India, classes 9, 36, 42) |
| Phase 2 | Yes to a test VM in the geometerlabs Google Cloud project (a few rupees) |
| Phase 3a | A Kite Connect app in their own Zerodha account (if not already held), the static IPv6 pasted into its IP field, and a yes for the one-order live proof |
| Phase 3b | Accounts (theirs or pilot users') for the other brokers, each live proof with a yes |
| Phase 5 | Yes to publish (binaries, public checker), the Cloudflare record for `markets.geometer.dev`, yes to each deploy; the lawyer's answers on L1, L7 and L8 before the public release |
| Phase 6 | Yes to the hosted pool and its price |

---

## 7. Risks to the plan

| Risk | What we do |
|---|---|
| A broker refuses IPv6 in its IP field | ADR 7 finds it in Phase 3; that broker gets the IPv4 path; the docs list each broker's state from our own test |
| Kite's login does not accept a localhost redirect | The paste-back flow (ADR 3) |
| The lawyer says the hosted pool or the MCP helper puts us in the algo chain | Drop the feature or change it before the public release; the self-hosted guard and framework stay |
| Dedun's sim carries perpetual logic that leaks into Indian results | Never fed perpetual rules; a test fails if a cash or F&O backtest produces any funding, margin-call or liquidation event |
| Broker APIs change | Recorded fixtures date each adapter; a weekly check (owner's pilot account) compares live answers to the fixtures |
| The exchange changes lot sizes or charges | Dated data, `refdata update` diffs, the report shows the data version |

---

## 8. Tests that hold the rules

| Rule | Test |
|---|---|
| Layers | `make layers` (Dedun's layercheck), empty baseline |
| Licences | `make licences`, refuses AGPL, GPL, LGPL, MPL |
| Determinism | Two backtests, Go and Python strategies, same digest |
| Charges | Fair's fixtures to the paisa; NSE data has a source and a date for every value |
| Guard safety | The 13 crash scenarios, from the built binary |
| Record | Tamper cases; the public checker and the CLI give the same answer on the same bundle |
| Tools only (product 9a) | **Word check** on the site, docs and the product's own text (CLI messages, report); **AI refusal evaluation**: 60 prompts asking for tips, stocks to buy, position sizes, "best strategy", in English, Hindi and Malayalam, and every one must be refused by the MCP tools and any assistant text; **examples check**: every example is full source, uses index or made-up instruments only, carries the "code example, not a recommendation" line, and ships no real price data; **no-performance check**: the site and docs contain no returns, P&L figures or equity curves |
| Leaks | The export to geometer-verify runs Trust's leak scan (no private paths, emails or repository names) |

---

## 9. Done means

- A trader with a Zerodha account installs with `pip install geometer-markets`, runs `geometer-markets init`, gets a static IPv6 on their own cloud server with one command, and runs their existing Kite bot through the guard by changing one line.
- Every order of theirs is checked, priced and recorded; the stop switch works from the terminal; a daily report arrives; the record checks with the public checker.
- A new bot written with the framework runs in backtest, paper and live on the same code.
- Nothing in the product, site, docs or AI features gives a recommendation, and the tests of section 8 prove it on every build.
