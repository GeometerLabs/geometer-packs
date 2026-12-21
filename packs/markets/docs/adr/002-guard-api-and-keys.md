# ADR 002: Guard API, Authentication Keys, and Privilege Separation

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Order Guard network surface, local authentication keys, Geometer Order API (`/v1/...`), Kite Connect v3 drop-in (`/kite/...`), two-phase durability, concurrency invariants, admin UI hardening, and fail-closed security controls

## Context

Geometer Markets' Order Guard is a self-hosted local daemon running on a trader's workstation or private server. It sits between trading bots (user scripts, framework engines, or AI agents via MCP) and Indian brokerage APIs (starting with Zerodha Kite Connect v3). The guard holds the real broker session credentials and enforces pre-trade risk limits, exchange order-rate limits (under 10 orders/second per exchange segment), static IP egress, idempotency, and an append-only signed audit record (ADR 005).

Bots and AI agents are treated as **untrusted or fault-prone callers**: they can loop, invert order signs or sizes, replay stale requests, run concurrent order storms, or suffer prompt injection. The guard's HTTP API and authentication design must ensure that:

1. Bots never possess raw broker credentials.
2. Bots cannot weaken limits, re-arm the stop switch, tamper with other strategies' or manual orders, or escalate privileges.
3. Existing Kite Connect bots can adopt the guard with a one-line base-URL change without bypassing risk checks or smuggling unguarded order parameters.
4. Network-level attacks against localhost daemons (DNS rebinding, cross-origin browser requests, CSRF, XSS) cannot place orders or mutate state.
5. Concurrent requests cannot race past numeric limits, submit duplicate broker orders, or block emergency stop-switch commands behind slow broker HTTP I/O.

## Decision

### 1. Network Binding, Tunneling, and Transport Exposure

1. **Loopback-only API listener:** The guard bot API HTTP server binds strictly to `127.0.0.1:<port>` (default port `7878`). Binding to `0.0.0.0`, `::`, or any non-loopback address is rejected at startup (`netip.Addr.IsLoopback()` MUST be true; `::1` is permitted only when explicitly configured).
2. **Remote access via tunnel only:** When the guard runs on a self-hosted cloud VM, it still listens strictly on `127.0.0.1:7878`. Remote access from a trader's workstation uses `geometer-markets connect`, which establishes an authenticated SSH or GCP Identity-Aware Proxy (IAP) local port forward (`127.0.0.1:7878 -> remote 127.0.0.1:7878`). If the operator forwards a different local port, they must explicitly allowlist that port via `--allow-forwarded-port <port>` so the guard never blindly accepts arbitrary `Host` ports. The guard never opens a public network port.
3. **Zero unauthenticated mutating routes:** Every `POST`, `PUT`, `PATCH`, and `DELETE` route on the bot API requires valid authentication. Every read route under `/v1/*` and `/kite/*` also requires a valid local key. The **sole** unauthenticated route on the bot API listener is `GET /healthz`, which responds `200 OK` with `{"status":"ok"}` and discloses no account identifiers, versions, balances, limits, or key metadata.
4. **Human Control Plane channels:** Privileged human operations (re-arming the stop switch, editing limits, creating/revoking local keys, managing broker login/logout, changing static IP, running ADR 007 broker probes) are completely separated from the bot API listener and are exposed **only** over:
   - **Primary — Local Unix domain socket:** `<runtime_dir>/guard-admin.sock`, where `<runtime_dir>` has strict mode `0700` and the socket has mode `0600`, both owned by the guard service user. On every connection, the guard verifies OS peer credentials (`SO_PEERCRED` on Linux, `LOCAL_PEERCRED` on macOS) and rejects any caller whose `euid != guard_uid`. Used by the local CLI (`geometer-markets kill`, `key`, `login`, `address`).
   - **Optional — Dedicated localhost Admin Web UI (disabled by default):** Enabled only when explicitly started with `--admin-ui`. To enforce origin and cookie isolation from the bot API:
     - Binds to a **separate loopback port** (default `127.0.0.1:7879`, never shared with `:7878`) and communicates internally over `guard-admin.sock`.
     - Authentication requires a single-use, cryptographically random 128-bit one-time code printed to the operator's terminal (TTL 5 minutes, invalidated on first use or after 5 failed attempts). The code MUST be submitted in a `POST /admin/login` request body (never in a URL query string, preventing browser history and `Referer` leakage).
     - On successful login, sets an `HttpOnly; SameSite=Strict; Path=/admin` session cookie with **15-minute idle timeout** and **1-hour absolute maximum lifetime**, plus an explicit `POST /admin/logout` that revokes the server-side session immediately.
     - **Every** mutating method (`POST`, `PUT`, `PATCH`, `DELETE`) requires both a per-session synchronizer CSRF token in `X-Geometer-CSRF` AND `Sec-Fetch-Site: same-origin` (rejected if absent or mismatched). Re-arming a stop switch additionally requires an explicit typed confirmation phrase.
     - All Admin UI responses emit `Content-Security-Policy: default-src 'none'; style-src 'self'; script-src 'self'; form-action 'self'; frame-ancestors 'none'`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`, and `Cache-Control: no-store`.
     - All bot-controlled or broker-supplied strings (strategy IDs, order tags, refusal reasons, broker error messages) are strictly HTML-escaped (`html/template`) to prevent stored XSS.

### 2. Local Authentication Keys

#### 2.1 Format and Mode Isolation

Every bot, engine instance, or AI agent receives its own local key:

- **Live key:** `gm_live_<key_id>_<secret>`
- **Paper key:** `gm_paper_<key_id>_<secret>`

Where:
- `<key_id>` is 8 lowercase hexadecimal characters (`^[0-9a-f]{8}$`, 32 bits) uniquely identifying the key row for lookup and audit logging.
- `<secret>` is 32 bytes generated from `crypto/rand`, encoded as unpadded URL-safe base64 (43 characters, 256 bits of entropy).

Because base64url includes `_`, key parsing MUST validate the exact prefix (`gm_live_` or `gm_paper_`) and split with `strings.SplitN(token, "_", 4)` (yielding `["gm", mode, key_id, secret]`), never splitting greedily on all `_`.

Mode isolation is strict: a `gm_paper_` key is rejected (`403 Forbidden`, code `mode_mismatch`) on any live account; a `gm_live_` key is rejected (`403 Forbidden`, code `mode_mismatch`) on any paper account.

#### 2.2 Storage and Constant-Time Verification

- Plaintext keys are printed **once** to stdout at creation (`geometer-markets key create`) and never written to disk, logs, error messages, or audit entries.
- The local SQLite store persists `key_id`, `name`, `mode`, scopes, `created_at`, `expires_at`, `revoked_at`, and `key_hash = SHA-256("geometer-markets-key-hash/1\x00" || full_key_utf8)` as a 64-character lowercase hex digest.
- On every request:
  1. Parse prefix and `key_id`; compute `presented_hash = SHA-256("geometer-markets-key-hash/1\x00" || presented_key)`.
  2. Look up `key_id` (comparing against a dummy 32-byte digest if absent) and run `crypto/subtle.ConstantTimeCompare(presented_hash, stored_hash)` **before** inspecting `revoked_at` or `expires_at`.
  3. Only after the hash matches, verify `revoked_at IS NULL` and `expires_at` is unset or in the future. All failure cases respond uniformly with `401 Unauthorized` (`code: "unauthorized"`) so unauthenticated callers cannot probe key existence or revocation status.
- Key revocation sets `revoked_at` in SQLite and evicts any in-memory auth cache synchronously; subsequent requests fail immediately with `401 Unauthorized`.

#### 2.3 Canonical Key Scoping and Permissions Enum

Each key carries an explicit, non-empty scope record:

| Field | Semantics |
|---|---|
| `key_id`, `name` | Unique ID and human-readable label recorded in audit entries. |
| `mode` | `"live"` or `"paper"`. |
| `allowed_accounts` | Non-empty list of configured `account_id` values (each matching `^[a-z0-9][a-z0-9_-]{0,63}$`). |
| `allowed_strategies` | Non-empty list of `strategy_id` values. Every order must declare a `strategy_id` in this set (defaulting to the sole element only when length is 1). |
| `limits_ref` | Named risk policy profile (e.g. `"default"`, `"nifty-intraday"`) bound to this key. When the human operator edits that policy profile via the control plane, the new `limits_version` and `limits_hash` take effect immediately for all keys referencing it — unless the key is created with `pin_limits_hash: true`, in which case policy edits fail closed for that key until an operator explicitly re-binds it. |
| `permissions` | Explicit subset of the canonical permissions enum:<br>• `orders:write` — place, modify, and cancel orders belonging to this key's own `(allowed_accounts, allowed_strategies)`.<br>• `orders:read` — read orders for `allowed_accounts`.<br>• `portfolio:read` — read positions, holdings, and funds/margins for `allowed_accounts`.<br>• `marketdata:read` — read quotes, instruments, and historical candles (on `/kite/*`).<br>• `charges:read` — dry-run charge and risk previews.<br>• `limits:read` — read active limits and stop-switch states.<br>• `stop:engage` — engage/tighten **strategy-scoped** stop switch to `no_new_risk` or `cancel_all` strictly within this key's own `(allowed_accounts, allowed_strategies)`.<br>• `stop:engage_account` (opt-in, off by default) — engage/tighten `account`-scoped stop switch to `no_new_risk` or `cancel_all` on an allowed account.<br>• `stop:engage_global` (opt-in, off by default) — engage/tighten `global` stop switch to `no_new_risk` or `cancel_all`.<br>• `record:read` — read the hash-chain head metadata. |
| `expires_at` | Optional UTC expiration timestamp. |

#### 2.4 Separation of Privilege

A local bot key (`gm_live_*` or `gm_paper_*`) can **never**:

1. Re-arm, clear, or downgrade any stop switch (e.g. `halted` -> `no_new_risk` -> `normal`).
2. Engage `close_positions` (which generates closing market/limit orders) or `halted`, or engage `symbol`-wide stop switches affecting other strategies — those modes are strictly human-only via the Control Plane.
3. Modify or cancel an order whose `(account_id, strategy_id)` does not match the caller's own `allowed_accounts` AND `allowed_strategies` (including manual/outside orders placed outside the guard).
4. Modify, relax, upload, or reload `limits.json`.
5. Create, inspect hashes of, modify scopes of, or revoke any local key.
6. Access, export, or trigger login/logout of raw broker credentials (`api_key`, `api_secret`, `access_token`) or the Ed25519 record signing key.
7. Modify static IP configuration or trigger the ADR 007 broker address probe.

Any attempt by a bot key to invoke a privileged or out-of-scope action is rejected with `403 Forbidden` (`code: "insufficient_privilege"` or `"scope_denied"`) and written to the separate rate-limited local security audit log (`security-events.jsonl`, with event ID `evt_<32-hex>`, intentionally kept outside the trading hash chain so unauthenticated or buggy loops cannot DoS or bloat trading records).

### 3. Geometer Order API (`/v1/...`)

#### 3.1 Framing and Auth

- **Authentication header:** `Authorization: Bearer gm_live_<key_id>_<secret>` (or `gm_paper_...`).
- **Content-Type:** All `POST` and `PUT` requests MUST send `Content-Type: application/json` (optional `; charset=utf-8`). Other content types are rejected with `415 Unsupported Media Type`.
- **Body size limit:** Maximum `65536` bytes (64 KiB); larger bodies are rejected with `413 Payload Too Large`.
- **Exact decimal encoding:** All prices, trigger prices, quantities, and monetary amounts in JSON requests and responses are exact base-10 decimal strings (matching `^-?(0|[1-9][0-9]*)(\.[0-9]+)?$` before canonicalization); JSON floating-point numbers are rejected (`400 Bad Request`).
- **Multi-account read scoping:** All read endpoints (`GET /v1/orders`, `/v1/positions`, `/v1/holdings`, `/v1/funds`, `/v1/limits`, `/v1/record/head`) accept `?account_id=<id>`. When `len(allowed_accounts) > 1`, `account_id` is required (or defaults to the sole account when length is 1) and validated against `allowed_accounts`.

#### 3.2 Endpoint Specification

| Method & Path | Permission | Behavior |
|---|---|---|
| `POST /v1/orders` | `orders:write` | Places an order after full risk, margin, OPS, and idempotency checks. Required: `client_order_id`, `account_id`, `strategy_id`, `instrument` (e.g. `NSE:NIFTYBEES`), `side` (`buy`\|`sell`), `order_type` (`limit`\|`market_protected`\|`sl_limit`), `product` (`intraday`\|`delivery`\|`carry`), `quantity`, `price` (required for `limit`/`sl_limit`). Optional: `trigger_price`, `validity` (`DAY`\|`IOC`, default `DAY`), `reduce_only` (bool, default `false`), `reason` (string, max 256 chars). Responds `201 Created` (or `200 OK` on exact idempotent replay). |
| `PUT /v1/orders/{id}` | `orders:write` | Modifies an open guard-tracked order (`{id}` is guard `order_id`). Verifies target order's `(account_id, strategy_id)` belongs to caller's `allowed_accounts` AND `allowed_strategies` (rejects cross-strategy or outside orders with `403 scope_denied`). Acquires per-order in-flight lock. Required: `client_modify_id`, updated `quantity` and/or `price`/`trigger_price` (optional `order_type`). Runs the **full pre-trade risk gate** against modified parameters and delta exposure. Responds `200 OK`. |
| `DELETE /v1/orders/{id}` | `orders:write` | Cancels an open guard-tracked order. Verifies target order's `(account_id, strategy_id)` belongs to caller's `allowed_accounts` AND `allowed_strategies` (`403 scope_denied` otherwise). Acquires per-order in-flight lock. Permitted under `no_new_risk` and `cancel_all`; uses priority cancel OPS headroom and is recorded in the signed chain. Responds `200 OK`. |
| `GET /v1/orders` | `orders:read` | Lists orders for `account_id` (filterable by `strategy_id`, `status`, `outside_only`). |
| `GET /v1/orders/{id}` | `orders:read` | Fetches a single order by guard `order_id` or `client_order_id` within caller's `allowed_accounts`. |
| `GET /v1/positions` | `portfolio:read` | Net and day positions for `account_id`, reconciled with broker plus pending guard placements. |
| `GET /v1/holdings` | `portfolio:read` | Delivery equity holdings (including T+1 unsettled quantities) for `account_id`. |
| `GET /v1/funds` | `portfolio:read` | Broker margin/cash balances and currently reserved worst-case risk budget for `account_id`. |
| `POST /v1/charges/preview` | `charges:read` | Dry-run calculation of itemized charges (brokerage, STT, exchange txn, SEBI fee, stamp duty, GST, total, break-even price, rate-card version) and pre-trade risk evaluation without sending to the broker. |
| `GET /v1/limits` | `limits:read` | Read-only snapshot of active `limits.json`, `limits_version`, `limits_hash`, and current daily counters for `account_id`. |
| `GET /v1/stop` | `limits:read` | Read-only view of active stop-switch states across `global`, `account`, `strategy`, and `symbol` scopes. |
| `POST /v1/stop` | `stop:engage` (or `stop:engage_account` / `stop:engage_global`) | Engages or tightens a stop switch to `no_new_risk` or `cancel_all` only. With `stop:engage`, `scope` MUST be `"strategy"` and `(account_id, target)` MUST be in caller's `(allowed_accounts, allowed_strategies)`. `scope: "account"` requires `stop:engage_account` (on an allowed account); `scope: "global"` requires `stop:engage_global`. Modes `close_positions` and `halted`, `scope: "symbol"`, clearing, or downgrading a stricter mode are rejected with `403 Forbidden` (`insufficient_privilege`). |
| `GET /v1/record/head` | `record:read` | Chain head metadata `{chain_id, account_id, mode, seq, head_hash, last_checkpoint_seq, signer_pub_key}` for `account_id`. |

#### 3.3 Idempotency (`client_order_id`) and `placement_claims`

1. Every `POST /v1/orders` MUST include `client_order_id` matching `^[A-Za-z0-9_-]{8,64}$`.
2. Claims are uniquely keyed in SQLite (`placement_claims`) by **`(account_id, mode, strategy_id, client_order_id)`** so separate modes or strategies never collide.
3. Request parameters are first normalized to canonical form (canonical base-10 decimals with trailing zeros stripped, e.g. `"100.00"` -> `"100"`, uppercase exchange/instrument/validity, lowercase side/product/order_type) before computing the SHA-256 request fingerprint over `(account_id, mode, strategy_id, instrument, side, order_type, product, quantity, price, trigger_price, validity, reduce_only)`.
4. **Only approved/in-flight/dispatched placements enter `placement_claims`.** Pre-trade risk or rate refusals are recorded in the signed record as `decision(refused)` (ADR 005) and are **NOT** cached in `placement_claims`, so a transient refusal (such as `order_rate`, `session_expired`, or `losing_streak_cooloff`) never poisons a client's `client_order_id` for 90 days.
5. Claim state machine: `claimed` -> `dispatched` -> (`accepted` | `broker_rejected` | `outcome_unknown` | `aborted_before_send`).
6. Replay rules:
   - Existing claim (`claimed`, `dispatched`, `accepted`, `broker_rejected`, `outcome_unknown`) with **different** request fingerprint -> `409 Conflict` (`code: "idempotency_conflict"`).
   - Existing claim with **same** fingerprint in terminal state (`accepted` or `broker_rejected`) -> replay the exact stored response (`200 OK` for accepted; stored `422` refusal for broker rejection) without touching the broker.
   - Existing claim in `aborted_before_send` -> treated as never sent; caller may safely retry with the same `client_order_id`.
   - Existing claim in `claimed` or `dispatched` -> `409 Conflict` (`code: "order_in_flight"`) with `Retry-After: 1`.
   - Existing claim in `outcome_unknown` -> `409 Conflict` (`code: "outcome_unknown"`).
7. Modifications (`PUT /v1/orders/{id}`) use the same claim semantics keyed by `(account_id, mode, order_id, client_modify_id)`.
8. Terminal claims are retained for at least 90 calendar days.

#### 3.4 Refusal JSON Schema and Deterministic Decision IDs

Every refused request on `/v1/...` responds with the exact JSON envelope:

```json
{
  "refused": {
    "code": "order_notional_cap",
    "message": "Order value 250000 INR exceeds per-order limit 100000 INR.",
    "limit": "order_notional_cap",
    "decision_id": "dec_019b8c7d6e5f4a3b2c1d0e9f8a7b6c5d"
  }
}
```

Field contract:
- `code` (string, required): Stable machine-readable snake_case identifier (`stop_switch_active`, `limits_unconfigured`, `order_rate`, `order_notional_cap`, `position_size_cap`, `price_band`, `symbol_not_allowed`, `product_not_allowed`, `segment_not_allowed`, `daily_loss_limit`, `daily_trade_count`, `losing_streak_cooloff`, `option_worst_case`, `charges_share`, `insufficient_margin`, `stale_market_data`, `outcome_unknown`, `idempotency_conflict`, `order_in_flight`, `session_expired`, `record_write_failed`, `unauthorized`, `mode_mismatch`, `scope_denied`, `insufficient_privilege`, `invalid_request`, `broker_rejected`).
- `message` (string, required): Plain-language explanation naming the observed value and active rule.
- `limit` (string, required): Rule key from `limits.json` or subsystem name (`"stop_switch"`, `"ops_rate"`, `"unknown_outcome"`, `"idempotency"`, `"session"`, `"auth"`, `"privilege"`, `"record"`, `"broker"`).
- `decision_id` (string, required):
  - For every risk-evaluated order (`place`/`modify`/`cancel`): `dec_<32-hex>`, deterministically derived as `hex_lower(SHA-256("geometer-markets-decision-id/1\x00" || chain_id || be64(target_seq) || canonical_decision_inputs))[0:32]`, matching the `decision` entry in the signed chain (ADR 005).
  - For pre-risk auth/scope/protocol refusals (logged only in `security-events.jsonl`, not in the trading chain): `evt_<32-hex>`.

#### 3.5 HTTP Status Code Matrix

| Status | Meaning | Example `code` Values |
|---|---|---|
| `200 OK` | Read succeeded, modify/cancel succeeded, or exact idempotent replay | — |
| `201 Created` | New order passed all checks and was accepted by broker/paper venue | — |
| `400 Bad Request` | Malformed JSON/form, duplicate form keys, float number, missing/invalid field | `invalid_request` |
| `401 Unauthorized` | Missing, invalid, expired, or revoked local key | `unauthorized` |
| `403 Forbidden` | Wrong mode, out-of-scope account/strategy/order, missing permission, privilege escalation, or invalid `Origin` | `mode_mismatch`, `scope_denied`, `insufficient_privilege` |
| `404 Not Found` | Unknown route or order ID | `invalid_request` |
| `409 Conflict` | Idempotency parameter mismatch, concurrent in-flight order/modify/cancel, or active unknown-outcome lock | `idempotency_conflict`, `order_in_flight`, `outcome_unknown` |
| `413 Payload Too Large` | Request body exceeds 64 KiB | `invalid_request` |
| `415 Unsupported Media Type` | Unsupported `Content-Type` on mutating request | `invalid_request` |
| `421 Misdirected Request` | `Host` header is not an allowed loopback `host:port` | `invalid_request` |
| `422 Unprocessable Entity` | Risk refusal, stop switch active, unconfigured limits, unguarded Kite order type/param, or broker business rejection | `stop_switch_active`, `limits_unconfigured`, `order_notional_cap`, `price_band`, `daily_loss_limit`, `option_worst_case`, `symbol_not_allowed`, `broker_rejected` |
| `429 Too Many Requests` | Exchange OPS threshold exceeded after wait queue timeout (with `Retry-After`) | `order_rate` |
| `502 Bad Gateway` / `504 Gateway Timeout` | Broker transport failure or timeout (`outcome_unknown` if bytes written) | `outcome_unknown`, `broker_rejected` |
| `503 Service Unavailable` | Broker session expired/logged out, record write failure, or guard shutting down | `session_expired`, `record_write_failed` |

### 4. Kite Connect v3 Drop-In (`/kite/...`)

Existing Kite bots route through the guard by setting `root="http://127.0.0.1:7878/kite"` and `set_access_token("gm_live_...")`.

#### 4.1 Authorization Header Mapping and Account/Strategy Resolution

1. Kite clients send `Authorization: token <api_key>:<access_token>`. The guard extracts `<access_token>` and validates it as a local `gm_live_*` or `gm_paper_*` key via Section 2.2. Any token lacking the `gm_live_`/`gm_paper_` prefix (including an accidental real Kite token) is rejected with `401 Unauthorized` (`TokenException`) and logged without recording the token value.
2. Before forwarding an approved request to Kite, the guard **strips** the client's `Authorization` header completely and injects `Authorization: token <real_kite_api_key>:<real_kite_access_token>` from the encrypted session store.
3. **Account and strategy resolution:** Because Kite's native schema has no `account_id` or `strategy_id` fields, a key calling `/kite/*` MUST have `len(allowed_accounts) == 1 && len(allowed_strategies) == 1` — OR the caller MUST supply explicit `X-Geometer-Account-Id` / `X-Geometer-Strategy-Id` headers validated against the key's allowlists. Ambiguous multi-account/multi-strategy keys without explicit headers fail closed (`403 Forbidden`, `PermissionException`).
4. **Body size and Content-Type:** The `65536`-byte (64 KiB) body cap applies to ALL `/kite/*` routes. Order mutations (`POST`/`PUT /kite/orders/...`) require `application/x-www-form-urlencoded`; JSON margin/charge routes (`POST /kite/margins/*`, `/kite/charges/*`) require `application/json`. Other Content-Types fail with `415 Unsupported Media Type`.

#### 4.2 Route Allowlist, Strict Re-Serialization, and Order-Type Parity

The `/kite/` router is a **strict allowlist** (default-deny). Unlisted paths respond `404 Not Found`.

- **Gated Order Routes** (permission `orders:write`, full risk pipeline, placement claim, signed record, static-IP egress):
  - `POST /kite/orders/{variety}`: accepts only `variety == "regular"` (and `"amo"` only if `limits.allow_amo: true`; rejects `co`, `bo`, `iceberg`, `auction`, or unknown varieties with `422 OrderException`).
    - **No raw byte forwarding / duplicate-key rejection:** The guard parses the form body, rejects duplicate keys (`400 InputException`), rejects unguarded/unsupported parameters (`iceberg_legs`, `iceberg_quantity`, `disclosed_quantity`, `validity=TTL`, `validity_ttl`, `auction_number`, `market_protection=0`) fail-closed (`422 OrderException`), validates all fields into a typed Go struct, evaluates `core/risk`, and **re-serializes** the outbound upstream form body strictly from the validated Go struct.
    - **Order-type parity:** `LIMIT` maps to `limit`; `SL` maps to `sl_limit`. Naked `MARKET` and `SL-M` orders are **rejected** (`422 OrderException`, `price_band`) unless `limits.allow_market_protected: true` and the guard converts/protects them using a fresh quote within the configured `price_band` collar (never sending an unprotected market order).
    - **Idempotency & Tagging:** Callers may supply `X-Geometer-Client-Order-Id`; otherwise the guard assigns a fresh guard `order_id`, stores any client-supplied `tag` in the signed record, and stamps the outgoing Kite `tag` with `G<id>` (max 20 chars).
  - `PUT /kite/orders/{variety}/{order_id}`: verifies target order belongs to caller's `(allowed_accounts, allowed_strategies)` (`403 PermissionException` otherwise), acquires per-order in-flight lock, parses & re-serializes validated parameters (no raw forwarding), and runs the full pre-trade risk gate.
  - `DELETE /kite/orders/{variety}/{order_id}`: verifies target order ownership (`403 PermissionException` otherwise), acquires per-order in-flight lock, uses cancel priority OPS headroom, and forwards via static-IP egress.
- **Scoped Account Read Routes** (reconstructed upstream URLs with strict regex path validation):
  - `GET /kite/orders`, `GET /kite/orders/{order_id}`, `GET /kite/trades`, `GET /kite/orders/{order_id}/trades` — permission `orders:read`; `order_id` matches `^[A-Za-z0-9_-]{1,64}$`.
  - `GET /kite/portfolio/positions`, `GET /kite/portfolio/holdings`, `GET /kite/user/margins`, `GET /kite/user/margins/{segment}` — permission `portfolio:read`; `segment` matches `^(equity|commodity)$`.
  - `POST /kite/margins/orders`, `POST /kite/margins/basket`, `POST /kite/charges/orders` — permission `charges:read` (parsed JSON validated against schema, re-serialized cleanly).
- **Read-Only Market Data Routes** (permission `marketdata:read`; read-only, no static-IP binding required):
  - `GET /kite/quote`, `GET /kite/quote/ohlc`, `GET /kite/quote/ltp` (query params `i` validated as `^[A-Z]+:[A-Za-z0-9._&-]{1,40}$`).
  - `GET /kite/instruments`, `GET /kite/instruments/{exchange}` (`exchange` matches `^(NSE|BSE|NFO|BFO|CDS|MCX)$`).
  - `GET /kite/instruments/historical/{instrument_token}/{interval}` (`instrument_token` `^[0-9]{1,12}$`, `interval` in `^(minute|3minute|5minute|10minute|15minute|30minute|60minute|day)$`; query params `from`, `to`, `continuous`, `oi` strictly validated).
  - Every upstream URL is reconstructed from parsed, regex-validated path and query tokens (never concatenating raw `r.URL.RawPath`, blocking `..%2f` path traversal).
- **Explicitly Blocked Kite Routes** (`403 Forbidden`, `PermissionException`):
  - `POST /kite/session/token`, `DELETE /kite/session/token`
  - `/kite/gtt/*`
  - `PUT /kite/portfolio/positions` (position conversion)
  - `/kite/mf/*`

#### 4.3 Kite Error JSON Shape Preservation

Refusals on `/kite/*` preserve Kite Connect v3's error envelope while embedding Geometer's refusal metadata:

```json
{
  "status": "error",
  "message": "[geometer:order_notional_cap] Order value 250000 INR exceeds per-order limit 100000 INR. (decision_id=dec_019b8c7d6e5f4a3b2c1d0e9f8a7b6c5d)",
  "error_type": "OrderException",
  "data": {
    "refused": {
      "code": "order_notional_cap",
      "message": "Order value 250000 INR exceeds per-order limit 100000 INR.",
      "limit": "order_notional_cap",
      "decision_id": "dec_019b8c7d6e5f4a3b2c1d0e9f8a7b6c5d"
    }
  }
}
```

Response headers `X-Geometer-Refusal-Code` and `X-Geometer-Decision-Id` are attached. Consistent HTTP status -> Kite `error_type` mapping:

- `401` -> `TokenException` (invalid/revoked local key)
- `403` -> `PermissionException` (scope/privilege/mode mismatch, cross-strategy order access, blocked Kite route)
- `400` / `413` / `415` -> `InputException` (malformed body, duplicate form keys, invalid field)
- `422` / `409` -> `OrderException` (all pre-trade risk limit refusals, stop switch, unguarded order type/variety, idempotency conflict, unknown outcome)
- `429` -> `GeneralException` (`order_rate` exceeded, with `Retry-After`)
- `502` / `503` / `504` -> `NetworkException` (broker timeout, session expired, record write failure)

### 5. Security Edge Cases, Two-Phase Durability, and Concurrency

#### 5.1 DNS Rebinding and Cross-Origin Defense

1. **Strict `Host` validation:** Middleware checks `req.Host` before auth or routing. Allowed values are strictly `127.0.0.1:<port>`, `localhost:<port>`, `[::1]:<port>` (when IPv6 loopback is enabled), plus any operator-configured `--allow-forwarded-port` on loopback hostnames. Any other `Host` responds `421 Misdirected Request`.
2. **Strict `Origin` validation:** If `Origin` is present and does not exactly equal `http://127.0.0.1:<port>`, `http://localhost:<port>`, or `http://[::1]:<port>` (matching allowed ports), respond `403 Forbidden`. No `Access-Control-Allow-Origin` header is ever emitted.
3. **Non-ambient bot auth:** `/v1/*` and `/kite/*` authenticate strictly via `Authorization` headers, never cookies.

#### 5.2 Lock-Free Pre-Fetch, Serialized Risk Gate, and Two-Phase Durability

To eliminate TOCTOU limit bypasses **without ever holding a SQLite write transaction or per-account mutex across remote broker HTTP I/O**, every order placement executes the following 6-stage pipeline:

1. **Fast pre-checks (no lock):** Validate `Host`, `Origin`, local key, scope, schema, canonical decimals, and read-only idempotency lookup in SQLite for existing terminal claims (`accepted` / `broker_rejected`).
2. **External pre-fetch (outside mutex and outside SQLite transaction):** Read the current account `state_gen` (monotonic uint64 incremented on every fill, reservation, outside order, or limit change) plus live quote / broker margin estimate (`MarginEstimator`) over HTTP. Because no lock is held here, slow broker margin responses NEVER block `geometer-markets kill`, key revocations, or other accounts.
3. **Local-only serialized risk-and-claim critical section (per-account mutex + short local SQLite `BEGIN IMMEDIATE`, ZERO network I/O):**
   - Check stop switch and `unknown_outcome` gate (for `reduce_only` under `unknown_outcome`, see Section 5.4).
   - Re-check `placement_claims` uniqueness (`409 order_in_flight` / `idempotency_conflict`).
   - If `state_gen` changed during step 2 and margin check is required, release lock and retry step 2 once (max 2 attempts; if still contended, fail closed `409 order_in_flight`).
   - Run pure `core/risk` + `core/optrisk` against live reconciled positions, open orders, pending reservations, daily P&L, trade count, and losing streak.
   - **If refused:** Release SQLite transaction (do NOT insert into `placement_claims`), append & `fsync` `decision(refused)` to the signed JSONL segment (ADR 005), release per-account mutex, respond `422`. (No OPS token was consumed, so local refusals cannot starve valid orders.)
   - **If approved (Two-Phase Durability):**
     - **Phase A (SQLite):** Insert `placement_claim(state='claimed')` + risk reservation, increment `state_gen`, `COMMIT` (`fsync`).
     - **Phase B (Signed Record):** Append & `fsync` `decision(approved)` to the active JSONL segment. If the JSONL write fails -> immediately update `placement_claim(state='aborted_before_send')`, release the reservation, `COMMIT`, release mutex, and respond `503 record_write_failed` (zero wire bytes sent).
   - Release per-account mutex.
4. **OPS rate limiter (outside per-account mutex):**
   - Acquire a token from the `(account_id, exchange)` token bucket (default `8/s`, hard cap `10/s`, max queue wait `300 ms`).
   - Within the `<= 10/s` ceiling, reserve dedicated priority headroom (default `2/s` reserved lane, never starved by new `POST` orders) for `DELETE` cancellations and `cancel_all` sweeps.
   - If wait expires -> re-acquire mutex briefly, mark `placement_claim(state='aborted_before_send')`, release reservation, append & `fsync` `order(action='reconciled', broker_status='rate_limited_before_send')` to close out the approved decision, release mutex, and respond `429 Too Many Requests`.
5. **Pre-dispatch barrier & single non-retried broker send:**
   - Re-acquire per-account mutex briefly (local-only): re-check stop switch (catches any `kill` issued during the OPS wait!). If stop switch now blocks the order -> mark `placement_claim(state='aborted_before_send')`, release reservation, append & `fsync` `order(action='reconciled', broker_status='stopped_before_send')`, release mutex, and respond `422 stop_switch_active`.
   - Otherwise, transition `placement_claim(state='dispatched')` in SQLite and `COMMIT` (`fsync`), release per-account mutex, and send **exactly one** HTTP request over the account's static-IP-bound transport (never auto-retrying `POST`/`PUT`).
6. **Settlement (re-acquire per-account mutex, local-only):**
   - Broker accepted -> mark claim `accepted`, store `broker_order_id`, convert reservation to tracked open order, append & `fsync` `order(sent)` + `order(broker_ack)`.
   - Broker rejected -> mark claim `broker_rejected`, release reservation, append & `fsync` `order(broker_rejected)`.
   - Timeout / I/O error after bytes written (`ErrOutcomeUnknown`) -> mark claim `outcome_unknown`, **retain** risk reservation, engage account `unknown_outcome` gate, append & `fsync` `order(outcome_unknown)`.

#### 5.3 Startup Crash Recovery Invariant

On guard startup (after ADR 005 JSONL recovery and before accepting HTTP traffic):
- Any `placement_claim` found in `claimed` was **never dispatched** on the wire -> transition to `aborted_before_send` and release its risk reservation.
- Any `placement_claim` found in `dispatched` may have left the host before crash -> transition to `outcome_unknown`, **retain** its risk reservation, engage the account's `unknown_outcome` gate, and append `order(action='outcome_unknown')` until broker order-book reconciliation resolves it.

#### 5.4 Per-Order Locks, `PUT`/`DELETE` Reconciliation, and Conservative `reduce_only`

1. **Per-order in-flight lock:** `PUT /v1/orders/{id}` and `DELETE /v1/orders/{id}` (and their `/kite/` equivalents) acquire a per-order in-flight lock (`orderInFlight[order_id]`). Concurrent modifications or cancellations on the same `order_id` fail fast with `409 order_in_flight` rather than racing against stale pre-modification parameters.
2. **`PUT` and `DELETE` unknown-outcome reconciliation:**
   - If a `PUT` enters `outcome_unknown`, reconciliation queries `GET /orders/{broker_order_id}` and compares the broker's live `(quantity, price, trigger_price, status)` against both pre-mod and post-mod snapshots (not merely `broker_tag`, which is unchanged by modification). Until resolved, the guard retains the **maximum** risk reservation across pre-mod and post-mod states.
   - If a `DELETE` enters `outcome_unknown`, the guard **retains** the target order's existing risk reservation and engages the `unknown_outcome` gate until `GET /orders/{broker_order_id}` confirms whether the order is `CANCELLED` or still `OPEN`.
3. **Conservative `reduce_only` under `outcome_unknown`:** While an account has any unresolved `outcome_unknown` order on instrument `I`, the guard computes net exposure on `I` across **BOTH branches** — assuming all `outcome_unknown` orders on `I` filled AND assuming all went unfilled. A `reduce_only` order on `I` is permitted **only** if it strictly reduces absolute position size (and worst-case option loss) under **BOTH** branches; otherwise it is refused with `409 outcome_unknown`.
4. **Stop-switch synchronization:** `geometer-markets kill` acquires the per-account mutex (which is never held across remote broker I/O, so acquisition completes in microseconds) before returning. Zero orders can pass Step 5's `dispatched` barrier after `kill` returns, and every already-`dispatched` order is tracked in `placement_claims` for `cancel_all` cancellation.

#### 5.5 Fail-Closed Defaults

- Missing, unparseable, or incomplete `limits.json` -> refuse all risk-increasing orders (`limits_unconfigured`).
- Stale or missing market quote required for `price_band` or `market_protected` -> refuse (`stale_market_data`).
- Expired or logged-out broker session -> refuse (`session_expired`, `503`).
- Signed record write/`fsync` error -> abort claim before wire dispatch (`record_write_failed`, `503`).

## Consequences

- `geometer-markets kill`, key revocations, and multi-account traffic remain responsive even when a broker's margin or order API stalls for seconds, because no mutex or SQLite write lock is ever held across remote HTTP I/O.
- Two-phase durability (`claimed` -> JSONL `fsync` -> `dispatched` `fsync` -> wire send) provides exact crash semantics across SQLite and the append-only JSONL chain without relying on mythical cross-engine atomic commits.
- Bots and AI agents remain strictly sandboxed even over the `/kite/*` drop-in surface, with zero raw-body parameter smuggling, zero cross-strategy order tampering, and zero privilege escalation.

## Verification

- Phase 1 crash scenarios 1–10 and 13 validate OPS rate limiting (including cancel priority lane), notional/size caps, daily loss, losing streak, live `kill` latency under stalled broker mocks, bot privilege separation, `outcome_unknown` (including `PUT`/`DELETE` and two-branch `reduce_only`), `client_order_id` idempotency, option worst-case loss, and allowlists.
- Security and concurrency tests verify non-loopback bind rejection, DNS rebinding `Host`/`Origin` rejection (IPv4 and `[::1]`), `gm_paper_` vs `gm_live_` isolation, duplicate form-key and naked `MARKET` rejection on `/kite/*`, path-traversal rejection on `/kite/instruments/*`, 50-goroutine limit-race contention, and startup crash recovery for `claimed` and `dispatched` SQLite rows.
