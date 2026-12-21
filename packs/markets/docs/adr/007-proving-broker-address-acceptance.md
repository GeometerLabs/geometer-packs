# ADR 007: Proving Broker Static-Address Acceptance Without Execution Risk

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Safe pre-live broker static-IP probe (`geometer-markets address check --broker`), sync and async-OMS broker handling, stale-quote/depth defense, daemon IPC coordination, emergency cancel, and audit record integration

## Context

Under SEBI's retail algo framework (effective 1 April 2026), Indian brokers enforce static IP allowlisting on **API order placement** endpoints. However, major brokers (including Zerodha Kite Connect) explicitly allow market-data and read-only endpoints (`GET /user/profile`, `GET /orders`, `GET /quote`) from *any* IP address.

Consequently:
- Calling a read-only broker endpoint proves only that the session token works; it does **not** prove that the trader's registered static IP (especially an IPv6 address) is accepted on the order path.
- Waiting until a live bot places its first trade to discover an IP mismatch causes operational failure during live market hours.
- Conversely, placing a real resting or marketable order risks accidental execution, capital exposure, and brokerage/STT charges.
- Furthermore, Indian brokers differ in how they acknowledge orders: some reject price-band violations synchronously in the HTTP response (`async_oms: false`), while others — notably **Zerodha Kite Connect v3** — acknowledge OMS intake with HTTP `200 OK` + `order_id` and transition the order to `REJECTED` asynchronously within ~50–500 ms (`async_oms: true`). Others (such as Noren/Shoonya) report errors inside an HTTP `200 OK` JSON body (`"stat": "Not_Ok"`).

We need a deterministic, explicit, minimal-risk probe that handles all three broker behaviors cleanly, prevents trade execution, coordinates safely with the running guard daemon, and fails safe if any broker behaves unexpectedly.

## Decision

### 1. Probe Mechanism: 1-Unit Below-Lower-Circuit Limit Buy on a Liquid Index ETF

When the operator explicitly runs `geometer-markets address check --broker <account_id>`, the guard submits a single synthetic probe order engineered to pass static-IP validation and be rejected harmlessly by the broker's or exchange's pre-trade price-band / circuit-limit Risk Management System (RMS):

- **Instrument:** Selected from an ordered built-in whitelist of low-unit-price, liquid NSE cash-equity index ETFs configured in `refdata/brokers/<broker>.json` (default primary: **`NSE:NIFTYBEES`**, `segment = NSE_EQ`, `lot_size = 1`; fallback candidates such as other whitelisted liquid NSE index ETFs whose computed `probe_price <= 500.00 INR` if the primary ETF ever exceeds the price cap after a corporate action/reverse split).
- **Hard-coded immutable order constraints (cannot be overridden by config or CLI flags):**
  - `side = "buy"` (never sell/short)
  - `quantity = "1"` (exact integer `1` unit; never `> 1`)
  - `order_type = "limit"` (never market or stop-loss)
  - `product = "delivery"` (`CNC`, never intraday/leverage)
  - `validity = "DAY"`
  - `variety = "regular"` (never `amo`, `co`, `bo`, or `iceberg`)
  - `broker_tag = "GP<18-char-unique-id>"` (distinct probe prefix `GP` within the 20-character broker tag limit)
  - **Hard notional ceiling:** `probe_price * 1 <= 500.00 INR`.

### 2. Exact Probe Price, Depth, and Tick-Size Validation

Before sending any order request, the guard fetches a live full quote (with Level-1 market depth) from the broker containing:
- `lower_circuit_limit` (`LCL`)
- `last_price` (`LTP`)
- `best_bid` and `best_ask` (top-of-book depth)
- `quote_ts`: **exchange feed timestamp** (converted from IST to UTC — explicitly distinct from `last_trade_time`, because an ETF may go over 60 seconds without a print while live bid/ask quotes update continuously)
- `broker_tick_size` (reconciled against `refdata`)

#### Mandatory Input and Tick Validation (Fail-Closed)

1. **Session & freshness check:** `quote_ts >= today_continuous_open_utc` (from `refdata/venues/nse/calendar`, rejecting stale prior-day quotes) AND `abs(now_utc - quote_ts) <= 60s`.
2. **Depth & corporate-action sanity check:** `LCL > 0`, `LTP > 0`, `best_bid > 0`, `best_ask > 0`, `best_bid <= best_ask`, and `LCL < LTP` AND `LCL < best_bid` (guards against stale circuit fields, corporate-action splits, or corrupt zeroed quotes).
3. **Tick-size reconciliation (NSE ₹250 boundary):** Compare `broker_tick_size` against `refdata` tick size (e.g. `0.01` vs `0.05` around ₹250):
   - Both must be `> 0`.
   - If they differ and one is an exact integer multiple of the other, use `tick_size = max(broker_tick_size, refdata_tick_size)` so the floored price is strictly on-tick under both rules.
   - If neither divides the other, abort before sending (`INCONCLUSIVE`, `tick_size_mismatch`).
4. **Formula (exact decimal arithmetic):**
   ```
   raw_price   = LCL * 0.90
   probe_price = floor(raw_price / tick_size) * tick_size
   ```
5. **Mandatory post-conditions (ALL must hold or abort before sending):**
   - `probe_price >= tick_size` (strictly `> 0`)
   - `probe_price <= LCL - tick_size` (strictly below lower circuit by at least one tick)
   - `probe_price <= LTP * 0.80` (at least 20% below last traded price)
   - `probe_price <= best_bid * 0.80` (at least 20% below live top bid — eliminates fill risk even if `LTP` is stale)
   - `probe_price <= 500.00 INR` (hard notional cap for 1 unit; if exceeded, try the next whitelisted fallback ETF, otherwise abort with `INCONCLUSIVE_UNSAFE_PRICE`).

### 3. Calendar-Driven Market Hours and AMO Prohibition

- **Calendar-driven continuous session only:** Valid probe windows are loaded strictly from `refdata/venues/nse/calendar` (handling regular days `09:15:00–15:29:00 IST` as well as special sessions such as Muhurat Trading, always excluding pre-open auctions and the final 60 seconds before session close).
- **AMO prohibition:** Brokers often queue After-Market Orders (`variety=amo`) internally without running real-time exchange circuit-limit validation. Therefore, `address check --broker` NEVER submits AMO orders. Outside an active continuous session, it aborts before sending (`INCONCLUSIVE`, `reason: "market_closed"`), printing the next trading window.

### 4. Daemon Coordination, Two-Pass Pre-Flight, and Safety Gates

1. **Daemon IPC coordination (zero concurrent chain writes):**
   - `geometer-markets address check --broker <account_id>` communicates with the running guard exclusively over `guard-admin.sock` (ADR 002) so all SQLite `placement_claim` writes, per-account mutex acquisition, and signed JSONL record appends happen inside the guard daemon.
   - If the guard daemon is stopped, the CLI acquires an exclusive lockfile (`<data_dir>/guard.lock`) before touching SQLite or `segments/*.jsonl` so the daemon and CLI can never race on `seq`.
2. **Explicit human invocation only:** Never exposed to bot keys, `/v1/*`, `/kite/*`, MCP tools, or background timers.
3. **Broker metadata pre-flight gates (all checked BEFORE sending):**
   - `probe_unsafe` MUST be `false` for `(broker, adapter_version)` in SQLite (no override flag exists; re-enabling requires an updated adapter after engineering review).
   - `ip_checked_before_price_band` in `refdata/brokers/<broker>.json` MUST be `true` (otherwise abort with `INCONCLUSIVE`, `broker_check_order_unverified`).
   - `echoes_order_tag` in `refdata/brokers/<broker>.json` MUST be `true` (required for safe `ErrOutcomeUnknown` tag reconciliation; if `false`, abort unless the adapter supports client-order-id lookup).
   - Active, non-expired daily broker session exists; static IP is bound via `net.Dialer.LocalAddr` (ADR 006) and passed local egress echo check.
   - **Stop-switch gating:** Refuses to run when global or account stop switch is in **`cancel_all`**, **`close_positions`**, or **`halted`**. Explicitly **permits** running under **`normal`** OR **`no_new_risk`** so an operator can safely prove a newly registered static IP while automated bots remain blocked from opening new risk before re-arming.
   - Account has no unresolved `outcome_unknown` lock.
   - **Available margin pre-check:** Queries broker funds. If `available_cash < probe_price * 1.10`:
     - In interactive mode, warns that margin rejection may occur before price-band rejection (`INCONCLUSIVE`) and asks whether to abort.
     - In non-interactive mode (`--confirm-broker-probe`), **aborts automatically** with `INCONCLUSIVE` (`insufficient_cash_for_probe`) unless `--allow-low-cash` is also explicitly passed.
4. **Two-pass pre-flight eliminating interactive confirmation TOCTOU:**
   - **Pass 1 (before prompt):** Runs all pre-flight checks, computes preview `probe_price`, displays exact instrument, `qty=1`, `probe_price`, `LCL`, `best_bid`, and `source_ip`, and requests operator confirmation (or honors `--confirm-broker-probe`).
   - **Pass 2 (immediately after confirmation, inside daemon pre-send window):** Re-fetches a fresh live quote, re-validates ALL pre-flight gates (market session open, `quote_ts` freshness, depth `best_bid`, `probe_price` invariants, stop switch, `unknown_outcome`, `probe_unsafe`), aborts cleanly if `probe_price` changed or any gate no longer holds, and then executes the ADR 002 two-phase write (`placement_claim(claimed)` -> `fsync` ADR 005 `decision(approved, is_probe=true)` -> `placement_claim(dispatched)` `fsync`) **before** writing a single wire byte!

### 5. Complete State Machine and Response Classification

#### State Machine

```
IDLE
  │ (CLI -> guard-admin.sock)
  ▼
PREFLIGHT_PASS_1 ──(prompt/confirm)──► PREFLIGHT_PASS_2 ──(any gate fails)──► ABORTED_INCONCLUSIVE (no wire send)
                                              │ (write placement_claim(dispatched) + decision(approved, is_probe=true))
                                              ▼
                                         PROBE_SENT (single non-retried HTTP POST over bound static IP)
  ├──(adapter parses error envelope)──────────► CLASSIFY_ERROR (Priority 1 -> 2 -> 3 -> 6)
  ├──(accepted broker_order_id, async_oms=true)► ASYNC_POLLING (poll GET /orders/{id} every 100ms up to 2s)
  │                                               ├──(terminal REJECTED)────────► CLASSIFY_ERROR (Priority 1 -> 2 -> 3 -> 6)
  │                                               └──(OPEN/FILLED/timeout 2s)───► UNEXPECTED_ACCEPT_CANCELING
  ├──(accepted broker_order_id, async_oms=false)► UNEXPECTED_ACCEPT_CANCELING
  │                                               ├──(cancel confirmed, filled=0)► UNSAFE_CANCELLED (mark probe_unsafe=true)
  │                                               └──(cancel failed or filled>0)─► UNSAFE_CRITICAL  (mark probe_unsafe=true, manual alert)
  └──(ErrOutcomeUnknown after wire write)─────► UNKNOWN_OUTCOME_RECONCILING (engage unknown_outcome gate; NEVER retry POST)
                                                  ├──(poll network error)───────► OUTCOME_UNKNOWN (keep gate locked!)
                                                  ├──(found REJECTED)───────────► CLASSIFY_ERROR (clear gate; Priority 1 -> 2 -> 3 -> 6)
                                                  ├──(found OPEN/PENDING)───────► UNEXPECTED_ACCEPT_CANCELING
                                                  ├──(found COMPLETE/PARTIAL)───► UNSAFE_CRITICAL (mark probe_unsafe=true, keep alert)
                                                  └──(not found after retries)──► INCONCLUSIVE (keep gate locked for manual check)
```

#### Broker Pattern Data (`refdata/brokers/<broker>.json`)

Each broker's dated, sourced file carries a `pattern_version` and:
- `async_oms` (bool): `true` for brokers like Zerodha Kite Connect v3 that return HTTP `200` + `order_id` on OMS intake and reject RMS/exchange checks asynchronously; `false` for synchronous-rejection brokers.
- `ip_checked_before_price_band` (bool): verified during Phase 3 live testing.
- `echoes_order_tag` (bool): verified during Phase 3 live testing.
- `ip_rejection_patterns`: HTTP status / broker error type / status-message patterns indicating static IP rejection.
- `inconclusive_patterns`: patterns indicating non-IP, non-price-band rejections (`insufficient_funds`, `session_expired`, `market_closed`, `rms_blocked`, `rate_limited`, `account_frozen`).
- `price_band_rejection_patterns`: patterns indicating lower-circuit / price-band RMS or exchange rejection.

#### Exact Classification Decision Table (Strict Top-to-Bottom Evaluation)

All broker responses are first parsed through the adapter's native response envelope (so brokers like Noren/Shoonya returning HTTP `200` with `"stat": "Not_Ok"` are routed into error classification rather than treated as accepted orders).

| Priority | Condition | Classification | Guard Action | Operator Result |
|---|---|---|---|---|
| **1** | Error / terminal `REJECTED` message matches `ip_rejection_patterns` | `IP_NOT_REGISTERED` | Record ADR 005 `order(broker_rejected, is_probe=true)` + `address_change(probe_outcome: "ip_not_registered", pattern_version)` + checkpoint. Do NOT mark IP verified. | **FAIL:** Print exact `source_ip`, instruct operator to register it in the broker console (or switch to IPv4 fallback). |
| **2** | Error / terminal `REJECTED` message matches `inconclusive_patterns` (**evaluated BEFORE Priority 3!**) | `INCONCLUSIVE` | Record `order(broker_rejected, is_probe=true)` + `address_change(probe_outcome: "inconclusive", pattern_version)` + checkpoint. Do NOT mark IP verified. | **INCONCLUSIVE:** Never false-positive on `insufficient_funds`, `session_expired`, or `market_closed`. Print exact sanitized message and remediation. |
| **3** | Error / terminal `REJECTED` message matches `price_band_rejection_patterns` (and pre-flight verified `ip_checked_before_price_band == true`) | `IP_ACCEPTED` | Record `order(broker_rejected, is_probe=true)` + `address_change(probe_outcome: "ip_accepted", pattern_version)` + checkpoint. Persist `(account_id, source_ip, verified_at)` in SQLite. | **PASS:** Static IP accepted on the broker's order path; probe rejected harmlessly on lower circuit. |
| **4** | Broker accepts order (`broker_order_id` with no error envelope):<br>• **`async_oms == true`:** enter `ASYNC_POLLING` (`GET /orders/{id}` every 100 ms up to 2 s). If terminal `REJECTED` -> classify via Priorities 1, 2, 3, or 6. If `OPEN` / `TRIGGER PENDING` / `COMPLETE` / `PARTIALLY_FILLED` or still non-rejected at 2 s -> trigger **Emergency Cancel** below.<br>• **`async_oms == false`:** trigger **Emergency Cancel** immediately. | `ASYNC_POLLING` -> (`IP_NOT_REGISTERED` \| `IP_ACCEPTED` \| `INCONCLUSIVE`) **OR** `UNEXPECTED_ACCEPT` | **Emergency Cancel Protocol:**<br>1. Issue `DELETE / cancel` immediately over the **static-IP-bound transport**, bypassing the normal OPS wait queue (using dedicated cancel headroom), retrying up to 5 times over 5 s on transient errors or intermediate OMS states (`VALIDATION PENDING`, `OPEN PENDING`, `PUT ORDER REQ RECEIVED`).<br>2. Poll `GET /orders/{id}` until terminal (`CANCELLED`, `REJECTED`, `COMPLETE`, or `PARTIALLY_FILLED`).<br>3. Permanently mark `(broker, adapter_version)` as `probe_unsafe = true` in SQLite.<br>4. Record `order(broker_ack)`, `order(cancelled)`, `address_change(probe_outcome: "unsafe", pattern_version)` + checkpoint. | **FAIL (UNSAFE):** Probe permanently disabled for this broker/adapter version. Show confirmed `CANCELLED` (`filled=0`) — or **CRITICAL MANUAL ACTION** alert with `broker_order_id` if cancel failed or any unit filled. |
| **5** | Network timeout, EOF, or reset **after** wire write (`ErrOutcomeUnknown`) | `OUTCOME_UNKNOWN` | **NEVER retry the probe POST.** Engage account `unknown_outcome` gate immediately. Wait 1 s, poll `GET /orders` up to 3 times over 5 s matching `broker_tag == "GP..."`:<br>• Polling network error -> **remain `OUTCOME_UNKNOWN`** (never treat poll failure as "not found"; keep gate locked).<br>• Found `REJECTED` (`filled == 0`) -> clear `unknown_outcome` gate and classify via Priorities 1, 2, 3, or 6.<br>• Found `OPEN` / `TRIGGER PENDING` / intermediate -> execute Priority 4 **Emergency Cancel** + mark `probe_unsafe = true` (clear `unknown_outcome` gate ONLY upon confirmed terminal `CANCELLED`/`REJECTED` with `filled == 0`).<br>• Found `COMPLETE` / `PARTIALLY_FILLED` -> `UNSAFE_CRITICAL`, mark `probe_unsafe = true`, keep critical alert and `unknown_outcome` gate locked.<br>• Not found after clean successful polls -> `INCONCLUSIVE`, keep `unknown_outcome` gate locked until operator verifies broker order book manually. | **INCONCLUSIVE / UNSAFE:** Zero duplicate probes; `unknown_outcome` gate clears ONLY on confirmed zero-fill terminal `REJECTED` or `CANCELLED`. |
| **6** | Any unrecognized rejection text or HTTP `5xx` | `INCONCLUSIVE` | Record `order(broker_rejected, is_probe=true)` + `address_change(probe_outcome: "inconclusive", pattern_version)` + checkpoint. Do NOT mark IP verified. | **INCONCLUSIVE:** Print sanitized error for operator inspection or broker pattern table update. |

### 6. Signed Audit Record Integration (ADR 005 Alignment)

Every probe execution writes strictly schema-compliant ADR 005 entries into the account's chain:
1. `decision` (`action: "place"`, `is_probe: true`, `key_id: "human_admin"`, `client_order_id`, `order_request` with `validity: "DAY"`, `outcome: "approved"`, `limits_version`, `limits_hash`).
2. `order` (`is_probe: true`, `order_id`, `decision_id`, `client_order_id`, `broker_tag`, `instrument`, `segment`, `side`, `order_type`, `product`, `quantity: "1"`, `price`, `source_ip`, `action`, `broker_order_id`, `broker_status`, `broker_message`, `http_status`).
3. `address_change` (`new_address`, `ip_version`, `provider`, `week_key`, `override_used`, `probe_outcome`, `pattern_version`, `probe_order_id`, `probe_detail`), followed immediately by a signed Ed25519 checkpoint (`reason: "address_change"`).

## Consequences

- Both synchronous-rejection brokers and async-OMS brokers (including Zerodha Kite Connect v3) work reliably without false `unsafe` triggers, while genuinely unsafe acceptance (`OPEN` or filled below-circuit orders) triggers immediate static-IP-bound cancellation and permanently disables the probe for that broker.
- Requiring live Level-1 `best_bid` depth, today's exchange feed `quote_ts`, two-pass confirmation re-validation, and tick-size reconciliation eliminates stale-quote and corporate-action execution risk.
- Evaluating `inconclusive_patterns` strictly before `price_band_rejection_patterns` and requiring `ip_checked_before_price_band == true` in pre-flight prevents false `IP_ACCEPTED` results.

## Verification

- Unit and recorded-fixture tests cover: sync-rejection brokers (`async_oms: false`), async-OMS brokers (`async_oms: true` transitioning `VALIDATION PENDING -> REJECTED` vs `-> OPEN` triggering emergency cancel + `probe_unsafe`), Noren-style HTTP `200` error envelopes, `inconclusive_patterns` veto before price-band match, `ErrOutcomeUnknown` across all 5 sub-branches (poll error, `REJECTED`, `OPEN`, `COMPLETE`, not found), stale `quote_ts` / `best_bid` / tick-size mismatch aborts, `no_new_risk` allowed vs `cancel_all`/`halted` blocked, and confirmation TOCTOU re-validation.
- Phase 3 live broker exit checks (one run per broker in the owner's account with explicit owner approval) populate dated `refdata/brokers/<broker>.json` patterns and empirically verify `async_oms`, `ip_checked_before_price_band`, and `echoes_order_tag`.
