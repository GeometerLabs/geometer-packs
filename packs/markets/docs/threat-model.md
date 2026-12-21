# Geometer Markets: Threat Model

- **Date:** 2026-12-05
- **Scope:** Order Guard, Static Egress (self-hosted and Phase 6 hosted pool), Strategy Engine & MCP Server, Signed Record & Verifier, Reference Data, and Build/Release Supply Chain

---

## 1. Security Architecture and Trust Boundaries

Geometer Markets is a self-hosted control plane that sits on a trader's workstation or private cloud VM between untrusted or fault-prone trading callers and Indian brokerage APIs.

### Primary Assets

| Asset | Location | Confidentiality | Integrity | Availability |
|---|---|---|---|---|
| Broker credentials (`api_key`, `api_secret`, daily `access_token`) | OS keychain (desktop) or AES-256-GCM encrypted vault (server) | Critical | High | High (market hours) |
| Ed25519 record-signing private key | Same encrypted secret store | Critical | Critical | High |
| Local bot keys (`gm_live_*`, `gm_paper_*`) | Plaintext in bot env; SHA-256 hash only in guard SQLite | High | High | High |
| Active risk policy (`limits.json`) & stop-switch state | Local disk + SQLite, hash recorded in every decision | Low | Critical | High |
| Append-only signed record & checkpoints | `<data_dir>/records/<account>/<mode>/` + OTS anchors | Medium | Critical | High |
| Registered static egress IPv6 / IPv4 | Trader's cloud VM (or Phase 6 hosted pool `/128`) | Low | High | High |
| Dated reference data (calendars, lots, ticks, charges, broker patterns) | Bundled `refdata/` JSON files | Public | High | High |

### Trust Boundaries

1. **TB1 — Caller to Guard (`127.0.0.1:7878`):** Crossed by user Python/Go bots, the framework engine (`run`/`paper`), and the MCP server (`mcp`). Callers are treated as **untrusted/buggy**; they hold only scoped local keys and can never access broker credentials or human control-plane operations.
2. **TB2 — Human Operator to Guard (`guard-admin.sock` `0600` or localhost admin UI with one-time code + CSRF):** Trusted for stop-switch re-arming, limit edits, key lifecycle, broker login, and static-IP commands.
3. **TB3 — Engine to Strategy Subprocess (`stdin`/`stdout` `gm-strategy/1`):** Strategy code is treated as untrusted for crashes, hangs, or malformed replies; deadlines and the 3-fault stop switch contain failures.
4. **TB4 — Guard to Broker API (Static-IP Bound TLS):** Crosses the public internet (directly from the trader's VM, or through the Phase 6 TLS-passthrough CONNECT proxy). Broker responses are treated as potentially slow, ambiguous (`ErrOutcomeUnknown`), or schema-drifting.
5. **TB5 — Record Store to External Verifier / Off-Server Witness:** Daily reports and OpenTimestamps anchors cross out of the host so even a full host compromise cannot silently rewrite historical days.

---

## 2. STRIDE Analysis

| Category | Representative Threats | Concrete Mitigations |
|---|---|---|
| **Spoofing** | Bot impersonates human operator to re-arm stop switch; attacker connects to localhost guard from browser via DNS rebinding; paper bot sends orders to live account; rogue client uses another user's IPv6 on Phase 6 pool | Separate human control plane (`0600` Unix socket / terminal one-time code + CSRF); strict `Host` (`421`) and `Origin` (`403`) checks; `gm_paper_` vs `gm_live_` prefix isolation (`403 mode_mismatch`); per-user mTLS client certificates in Phase 6 pool (ADR 2, ADR 6). |
| **Tampering** | Editing past fills/decisions in the audit record; altering `limits.json` silently; modifying `secrets.enc` ciphertext; tampering with `refdata/` fee tables | Domain-separated SHA-256 hash chain + Ed25519 checkpoints + default-on OTS anchoring + `verify` offline checker (ADR 5); every `decision` records `limits_hash` and every `limits_change` emits a checkpoint; AES-256-GCM authenticated encryption on `secrets.enc` (ADR 3); signed release binaries and dated sourced `refdata/`. |
| **Repudiation** | Trader or operator disputes whether an order was approved, refused, or placed outside the guard, or which IP was used | Append-only chain logs every `decision` (with `limits_hash`, `key_id`, `decision_id`), `order` (with `source_ip`, `broker_tag`), `fill` (with itemized charges), `outside_order`, and `stop_switch` transition; Ed25519 signature + Bitcoin OTS proof prevent backdating. |
| **Information Disclosure** | Plaintext broker tokens leaked in logs/SQLite/errors; bot extracts broker credentials; Phase 6 hosted pool inspects orders; OTS leaks trading activity | Secrets stored exclusively in OS keychain or AES-256-GCM vault and redacted from all logs/records/errors; `/kite/` strips client `Authorization` and injects broker token internally; Phase 6 proxy does HTTPS `CONNECT` passthrough only (zero TLS termination); OTS submits only the 32-byte `checkpoint_hash`. |
| **Denial of Service** | Runaway bot sends 500 orders/sec risking exchange algo-registration breach or broker ban; slow/hanging strategy blocks engine; oversized HTTP/JSON payloads exhaust memory; Phase 6 pool outage | Per-(account, exchange) token bucket (default 8/s, hard cap 10/s, 300 ms max wait -> `429 order_rate`); 2s live strategy deadline + 3-fault auto `no_new_risk`; 64 KiB HTTP body cap & 4 MiB strategy line cap; circuit breakers (`gobreaker`); traders on Phase 6 pool can migrate to self-hosted `address create`. |
| **Elevation of Privilege** | Compromised bot or prompt-injected AI agent re-arms stop switch, raises daily loss limit, creates a wider key, triggers broker login/logout, or calls unguarded Kite endpoints (`/kite/gtt/*`, position conversion) | Strict RBAC denying all control-plane actions to `gm_*` keys (`403 insufficient_privilege`); strict `/kite/` route allowlist blocking GTT, session, MF, and position conversion fail-closed (ADR 2). |

---

## 3. Complete Threat Catalog (Product Section 4 + Extended Threats)

### T1. Runaway Bot Loop / Order Storm (Product §4 Row 1)
- **Scenario:** A coding bug causes a bot to fire 500 orders in one second, risking massive unwanted exposure and breaching the NSE/SEBI 10 orders/second threshold that triggers algo registration rules.
- **Controls:** Per-(account, exchange) OPS token bucket (default 8/s, hard max 10/s, 300 ms wait then `429 order_rate`), per-order notional/size caps, open-order count cap, daily trade-count cap, daily loss limit, and human terminal `kill` synchronized via per-account serialization mutex (ADR 2).
- **Residual Risk:** Cannot stop orders sent directly through the broker's mobile/web app or another program holding raw broker credentials (detected via 5s polling as `outside_order`, counted in limits, optionally trips stop switch; ADR 8).

### T2. AI-Written Code With Wrong Sign, Size, or Unbounded Options Risk (Product §4 Row 2)
- **Scenario:** Generated strategy code flips buy/sell, multiplies quantity by 10x, sends an unprotected market order, or writes a naked short option.
- **Controls:** Per-order quantity and notional caps (`order_notional_cap`), allowed symbol/segment/product allowlists, price-band collar (`price_band`, banning unprotected market orders), and `core/optrisk` worst-case loss check refusing unbounded short options unless explicitly permitted and reserving worst-case loss against a fixed budget. Serialized per-account reservation prevents concurrent race bypasses (ADR 2).
- **Residual Risk:** Cannot prevent an unfavorable trade that stays inside every configured numeric and symbol limit (ADR 8).

### T3. Prompt Injection Against MCP AI Agents (Product §4 Row 3 + Extended)
- **Scenario:** An AI agent connected via `geometer-markets mcp` reads malicious untrusted text (a webpage, news snippet, email, or chat message) containing hidden instructions to place oversized orders, trade illiquid symbols, disable limits, or re-arm a tripped stop switch.
- **Controls:**
  - The MCP server connects to the guard using only a tightly scoped local key (`gm_live_*` or `gm_paper_*`) with dedicated symbol, product, notional, and daily-loss limits.
  - The MCP toolset (`preview_order`, `place_order`, `cancel_order`, `positions`, `limits`, `stop` engage-only, `record_head`) exposes **zero** endpoints to edit `limits.json`, re-arm a stop switch, access broker credentials, or alter static IP settings.
  - Limits live entirely outside the agent's prompt and context window, enforced by the Go guard binary.
  - Every AI-initiated order is tagged with the agent's `key_id` and `strategy_id` in the signed record.
  - An automated 60-prompt refusal evaluation (English, Hindi, Malayalam) ensures MCP/assistant surfaces refuse trade-idea or advisory prompts (`docs/compliance.md`).
- **Residual Risk:** If the trader grants the agent a non-zero risk budget, a prompt-injected agent can place orders up to those configured limits until the trader pulls the stop switch or the daily cap trips.

### T4. Broker Fails to Respond or Suffers an Outage (Product §4 Row 4)
- **Scenario:** A network drop, TLS reset, or broker timeout occurs *after* an order HTTP request was written on the wire, leaving the guard unsure whether the broker placed the order. Retrying blindly could double the trader's position.
- **Controls:** Strict no-retry rule on `POST`/`PUT` order mutations; `ErrOutcomeUnknown` trace hook transitions the SQLite `placement_claim` to `outcome_unknown`, retains the worst-case risk reservation, and engages the account's `unknown_outcome` gate blocking all new opening orders until broker order-book lookup by `broker_tag` (`G...`) reconciles the order (ADR 2). Circuit breakers prevent connection storms.
- **Residual Risk:** Cannot prevent broker/exchange outages themselves or automatically close existing positions while the broker API is down; trader must use the broker's direct UI in an outage (ADR 8).

### T5. Post-Hoc Record Tampering, Truncation, or Whole-Log Deletion (Product §4 Row 5)
- **Scenario:** After a losing day or dispute, someone edits a fill price, deletes a refused decision, truncates recent entries, or deletes and regenerates the entire local record directory.
- **Controls:** Canonical JSON (no floats), domain-separated SHA-256 hash chain over monotonic `seq`, Ed25519 signed checkpoints at daily close and every control-plane change, default-on OpenTimestamps Bitcoin anchoring, off-server daily reports containing `signer_key_id` + `head_hash`, and standalone Apache-2.0 offline verifier (`verify/`, ADR 5).
- **Residual Risk:** A root attacker on the host can physically delete the local record directory; off-server daily reports and Bitcoin `.ots` anchors prove a gap or rollback occurred (cannot recover deleted unbacked-up entry bodies).

### T6. Compromise of the Trader's Server or Workstation (Product §4 Row 6)
- **Scenario:** An attacker obtains unprivileged local access or full root compromise on the machine running `geometer-markets guard`.
- **Controls:** Dedicated non-root service user, `0600` admin Unix socket and `secrets.enc` (AES-256-GCM + Argon2id), OS keychain on desktop, zero public network ports (SSH via GCP IAP only on self-hosted VMs), daily logout at `16:00 IST` limiting token lifetime to one market session, separation between local bot keys and broker tokens, and off-server daily reports + OTS anchors.
- **Residual Risk:** An attacker with full root or service-user access during market hours can read active process memory, stop the guard, or send broker orders directly using the active day's token (ADR 8).

### T7. Compromise of the Phase 6 Hosted Address Pool (Product §4 Row 7)
- **Scenario:** An attacker compromises a VM in Geometer's future Phase 6 Mumbai IPv6 egress pool.
- **Controls:** The pool runs a minimal Go HTTPS `CONNECT` proxy with zero TLS termination/MITM; broker TLS sessions terminate end-to-end between the trader's local guard and the broker's TLS certificate. Per-user mTLS client certificates prevent one subscriber from spoofing another subscriber's bound `/128` IPv6. Strict broker-domain allowlist prevents open-proxy abuse.
- **Residual Risk:** A compromised pool server can observe connection metadata (timestamps, broker hostnames) or block/drop traffic; traders can detect disruption immediately and switch to self-hosted `address create`.

### T8. Stale or Incorrect Charges, Lot Sizes, Tick Sizes, or Holiday Calendars (Product §4 Row 8)
- **Scenario:** NSE or BSE revises STT, exchange transaction fees, lot sizes, or trading holidays, causing mispriced charge estimates, invalid lot quantities, or wrong market-hours gating.
- **Controls:** Every value in `refdata/` carries an effective date range and cited exchange/broker source. Lookups outside effective dates fail closed with an explicit error rather than silently extrapolating. `refdata update` diffs broker instrument dumps (`refdata.Compare`) to produce reviewable dated updates without silent in-place mutation. Every fill and daily report stamps the exact `rate_card_version`.
- **Residual Risk:** An unannounced mid-day exchange change before `refdata/` is updated will briefly differ until updated; broker-side RMS still enforces exchange lot/tick rules and the report transparently names the rate-card version used.

### T9. Local Key Theft (`gm_live_*` / `gm_paper_*`)
- **Scenario:** A bot's environment file or config leaks a `gm_live_*` key to another process on the host or an external attacker (if the attacker also reaches localhost via SSRF/tunnel).
- **Controls:** Keys are stored as domain-separated SHA-256 hashes at rest (DB leak never yields usable keys); every key is bound to narrow `allowed_accounts`, `allowed_strategies`, `limits_ref`, and `permissions`; mode prefixes isolate paper vs live; `geometer-markets key revoke <key_id>` revokes immediately; DNS rebinding (`Host` check) and `Origin` checks block browser-mediated localhost abuse; even a stolen key can never extract broker credentials, edit limits, or re-arm a stop switch (ADR 2).

### T10. Clock Skew and Time Manipulation
- **Scenario:** Host NTP drifts or steps backward/forward, potentially corrupting record timestamp ordering, triggering premature/missed `16:00 IST` daily logout, breaking Monday–Sunday IST weekly IP-change enforcement, allowing stale market quotes through `price_band`, or triggering ADR 7 probes outside regular market hours.
- **Controls:**
  - Signed record enforces monotonic non-decreasing timestamps (`ts >= prev_ts`), clamping backward jumps and logging `clock_skew_ms`; OpenTimestamps provides an independent Bitcoin-block upper time bound.
  - Broker quote freshness checks compare broker-supplied exchange timestamps against local time and fail closed (`stale_market_data`) when drift exceeds threshold (60s for ADR 7 probe, configurable per strategy).
  - All India market schedules (daily logout `16:00 IST`, morning reminders `08:30`/`09:00 IST`, ADR 7 `09:15–15:29 IST` window, weekly IP rule Mon–Sun IST) compute strictly in explicit `Asia/Kolkata` offset (`UTC+05:30`) rather than host local timezone.
  - Self-hosted GCP VMs run `chrony`/GCP metadata NTP synchronization by default.

### T11. Broker API Schema or Behavioral Changes
- **Scenario:** A broker silently changes an order rejection message, starts accepting below-lower-circuit orders asynchronously, alters field names, or drops IPv6 support.
- **Controls:**
  - Every broker adapter is pinned against redacted recorded fixtures and Dedun conformance suites (`RunExecution`, `RunAccount`).
  - Weekly live drift check on the owner's pilot account compares live responses against recorded fixtures.
  - Unknown or unparseable broker responses fail closed (`outcome_unknown` on mutations; `INCONCLUSIVE` on ADR 7 probe).
  - If a broker unexpectedly accepts an ADR 7 probe order, the guard immediately cancels it and permanently marks the probe `unsafe` for that broker/adapter version (ADR 7).

### T12. Supply Chain and Dependency Licences
- **Scenario:** A compromised or copyleft-licensed Go/Python dependency enters the build, or a user downloads a tampered binary.
- **Controls:**
  - `core/` and `verify/` import strictly the Go standard library (zero third-party dependencies in the pure risk/simulation/verification kernel).
  - Minimal audited third-party dependencies in `adapters/` and `app/` (`sony/gobreaker`, `google/uuid`, `modernc.org/sqlite`, `zalando/go-keyring`, `golang.org/x/crypto`, audited MCP Go SDK). Squid (GPLv2) is explicitly excluded.
  - `make licences` runs on every phase test pass and fails the build if any AGPL, GPL, LGPL, or MPL dependency is introduced in Go or Python.
  - `tools/export-public` runs a leak scan before exporting `verify/` to `geometer-verify/markets/` (blocking private paths, emails, or internal repo names).
  - Release binaries ship signed with checksums and SBOM in `geometer-releases/markets/` (Phase 5).
