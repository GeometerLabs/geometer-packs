# ADR 008: Explicit Limitations of the Order Guard

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Honest security and operational boundaries of the Order Guard, outside-order detection, and user disclosures

## Context

A risk guard that overstates what it can protect creates dangerous false confidence. Because Geometer Markets is a self-hosted local proxy operating through a trader's own broker API app, there are fundamental structural boundaries it cannot enforce.

These limitations must be designed around (with detection and mitigation where blocking is impossible) and stated plainly in the product documentation, CLI output, and every daily report.

## Decision

Geometer Markets explicitly documents and designs for four hard limitations:

### 1. Orders Placed Outside the Guard ("Outside Orders")

- **What the guard cannot stop:** The guard cannot intercept or block orders placed directly through the broker's web/mobile app, another program holding the broker's API credentials, or a broker-side GTT/scheduled trigger created outside the guard.
- **How the guard detects and mitigates them:**
  - While the market is open, the guard polls the broker's order book every **5 seconds** (per active account, within read rate limits).
  - Every order placed by the guard carries its unique guard tag (`G<id>`) and tracked `broker_order_id`. Any order on the broker's order book lacking a matching guard placement record is immediately classified as an **outside order**.
  - On detection, the guard:
    1. Writes an `outside_order` entry to the signed record (ADR 5).
    2. **Counts the outside order and its resulting position/P&L against the active `limits.json` thresholds** (daily loss, position size, option worst-case loss, daily trade count) so bots routed through the guard cannot stack additional risk on top of manual or rogue trades.
    3. Optionally engages the account stop switch to `no_new_risk` or `halted` automatically if `limits.stop_on_outside_order: true` is configured.
    4. Lists every outside order prominently in a dedicated section of the daily report.

### 2. Unfavorable Trades Within Configured Limits

- **What the guard cannot stop:** The guard enforces mechanical bounds (size, notional, price band, symbol/product allowlist, worst-case option loss, daily loss cap, trade count, losing streak, order rate, charges share). It does **not** evaluate market direction, strategy quality, or whether a trade is wise.
- If a trader configures a ₹25,000 daily loss limit and their bot or AI agent makes poor trades that lose ₹24,900 within every configured rule, the guard permits those orders until the limit is reached.
- Because Geometer Markets is strictly a tools-only product (see `docs/compliance.md`), it never evaluates or scores strategy quality.

### 3. Compromised Host / Root Access on the Trader's Server

- **What the guard cannot stop:** If an attacker gains root or service-user shell access to the machine hosting the guard, the attacker can stop the guard process, read live process memory (including active daily broker access tokens and unlocked signing keys), alter local binaries, or delete local log files.
- **Mitigations (defense-in-depth, not invulnerability):**
  - Broker secrets and the Ed25519 signing key are encrypted at rest (ADR 3).
  - Bot keys are isolated from broker credentials and cannot escalate privilege over the HTTP API (ADR 2).
  - Daily reports sent off-server and default-on OpenTimestamps anchoring (ADR 5) expose post-hoc deletion or rollback of past days even after a full host compromise.
  - Self-hosted GCP setups disable public SSH and expose management only through GCP IAP (ADR 6).

### 4. Broker, Exchange, and Network Outages

- **What the guard cannot stop:** The guard cannot prevent a broker API outage, exchange halt, cloud VM failure, or internet disconnect. If a position is already open when a broker becomes unreachable, the guard cannot force the broker to close it.
- **Mitigations:**
  - When a broker stops answering mid-order (`ErrOutcomeUnknown`), the guard engages the unknown-outcome gate to block new opening orders until order status is reconciled by tag lookup, preventing runaway duplicate exposure during partial outages.
  - Circuit breakers (`sony/gobreaker`) prevent tight retry storms against degraded broker endpoints.
  - Traders retain direct emergency access to their broker's own mobile/web app to manually flatten open positions during an outage (which the guard later records as outside orders once connectivity resumes).

### 5. Mandatory Disclosure in Product Surfaces

These four boundaries are summarized concisely in:
- `docs/Explanation.md` and `docs/threat-model.md`
- The public documentation ("What Geometer Markets does and does not do")
- The footer/header summary of every daily report (including the count of outside orders observed that day)

## Consequences

- Traders understand exactly what guarantees the guard provides (hard boundary against bot bugs, loops, prompt-injected AI agents, and rate-limit breaches) and what requires separate operational hygiene (host security, broker app discipline, realistic limit sizing).
- Polling the broker order book every 5 seconds consumes a small, predictable share of read-API quota (~0.2 requests/second per account) while surfacing outside orders rapidly enough to protect daily loss and exposure caps.

## Verification

- Phase 1 Crash Scenario 13 injects an order directly into the fake broker's order book bypassing the guard and verifies that within one polling interval the guard detects it, records an `outside_order` entry in the signed chain, counts it toward daily limits, optionally trips the stop switch, and lists it in the daily report.
