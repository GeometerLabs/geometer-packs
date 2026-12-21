# ADR 009: Four-Layer Monthly Licence System

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Offline-resilient Ed25519 monthly leases, broker-account binding, safety-first post-market-close expiry, renewal privacy boundary, and Razorpay + shared Geometer account billing

## Context

Geometer Markets is a self-hosted binary (`geometer-markets`) that traders run on their own laptops or Mumbai cloud VMs (ADR 1). It sits in the live order path between a trader's bot and their broker.

Pricing (Product Plan Section 5) provides a permanent Free tier (framework, backtest, paper trading, guard on paper, signed record, and `verify`) alongside paid monthly plans for live trading:

| Plan | Scope | Account Cap | Proposed Monthly Price |
|---|---|---|---|
| `free` | Framework, backtest, paper trading, guard on paper, signed record, `verify` | 0 live accounts | ₹0 |
| `personal` | One trader, live guard, daily report, self-hosted address setup, updates | 1 broker account | ₹299 |
| `pro` | One trader across family accounts or multiple brokers, per-account limits, year-end export | Up to 5 broker accounts | ₹799 |
| `hosted_address` (add-on, Phase 6) | Fixed Mumbai IPv6 from Geometer's pool for home setups | Add-on to paid plan | ₹99 |

A conventional online DRM or machine-locked licence model would violate core Geometer Markets safety and privacy principles:

1. **No mid-session cutoffs:** Blocking orders while Indian markets are open can strand a trader or disrupt an active session.
2. **Never block risk reduction:** An expired or misconfigured licence must never prevent closing open positions, cancelling working orders, or engaging the stop switch.
3. **No hardware/machine locking:** Traders routinely move between laptops, rebuild cloud VMs, or fail over to a backup host.
4. **No trading telemetry:** Licence renewal must never observe orders, positions, fills, P&L, strategies, limits, or broker tokens.
5. **No second account system or bespoke crypto:** Geometer Agents already operates a battle-tested Ed25519 signed lease format (`gl1`/`gx1`) and monotonic `seen.json` anti-rollback store (`agents/modules/licence/token.ts`, `agents/bundle/lib/licence.ts`).

## Decision

Geometer Markets implements a four-layer monthly licence system in `app/internal/licence/`, reusing Geometer Agents' exact signed lease wire format and anti-rollback state machine.

---

### Layer 1: Ed25519-Signed Monthly Lease (`gl1` / `gx1`) and Anti-Rollback Watermark

#### Wire Format

Tokens use the exact four-part dot-separated ASCII wire format from Geometer Agents:

- **Lease:** `gl1.<kid>.<payload>.<sig>`
- **Emergency extension:** `gx1.<kid>.<payload>.<sig>`

Verification performs every check in strict order before touching JSON:

1. **Size cap:** Reject tokens exceeding `65536` bytes (64 KiB) with `too_long`.
2. **Structure:** Split on `.` and require exactly four parts (`not_four_parts`).
3. **Prefix:** Require `gl1` for leases and `gx1` for extensions (`wrong_kind`).
4. **Pinned key lookup:** Require `<kid>` to be 16 lowercase hex characters matching `SHA-256(pub32)[:8]` of an Ed25519 public key compiled into the binary (`app/internal/licence/release-keys/*.pub.json`, 64 lowercase hex chars each). Release builds trust only those keys; `--pubkey` and `GEOMETER_LICENCE_PUBKEYS` work only in builds made with `-tags devlicence` (tests), and are ignored with a note otherwise (owner decision, 8 Dec 2026). Keys embedded inside a token are **never** trusted (`unknown_key`).
5. **Canonical base64url:** Decode `<payload>` and `<sig>` using strict unpadded RFC 4648 base64url, rejecting non-canonical trailing bits and requiring `len(sig) == 64` (`not_base64url`).
6. **Signature verification before JSON parse:** Verify the Ed25519 signature over the exact received ASCII bytes `"<prefix>.<kid>.<payload>"` without re-encoding (`bad_signature`).
7. **Strict JSON schema check:** Decode JSON with no trailing bytes and no unknown fields (`not_json`, `wrong_version`, `wrong_kind`, `wrong_shape`).

#### Payloads

Version-1 lease (`gl1`):

```json
{
  "v": 1,
  "kind": "lease",
  "product": "markets",
  "licence_id": "lic_01j9example",
  "plan": "personal",
  "serial": 12,
  "issued_at": 1796428800,
  "paid_until": 1799020800,
  "grace_until": 1799625600,
  "max_accounts": 1,
  "allowed_broker_id_hashes": [
    "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
  ],
  "hosted_address": false
}
```

- `grace_until` defaults to `paid_until + 7 days` (604,800 seconds) and is always `>= paid_until`.
- `max_accounts` is `0` for `free`, `1` for `personal`, and `5` for `pro`.

Version-1 emergency extension (`gx1`):

```json
{
  "v": 1,
  "kind": "extension",
  "product": "markets",
  "licence_ids": ["lic_01j9example"],
  "issued_at": 1799539200,
  "until": 1800748800
}
```

- `licence_ids` names specific `licence_id` values or `["*"]` for all installations (for example, during an extended Geometer fleet outage).
- Extensions push out the effective `grace_until` (`max(lease.grace_until, max(extension.until))`). They never bypass broker-account binding and never create a licence where none exists.

#### On-Disk Persistence and Anti-Rollback (`seen.json`)

The guard stores licence state under its state directory with `0600` atomic writes:

- `lease`: the newest verified `gl1` token (re-verified against pinned keys on every read, so manual edits invalidate the file).
- `seen.json`: `{ "schema": 1, "newest_issued_at": <unix>, "kept": { "serial": <uint64>, "issued_at": <unix> } }`.
- `extensions/<sha256[:16]>.gx1`: verified emergency extension tokens.

Anti-rollback invariants (identical to Geometer Agents):

1. **Monotonic replacement:** A new lease replaces the kept lease only if `incoming.serial > kept.serial && incoming.issued_at >= kept.issued_at`. Replaying an older lease fails (`ErrReplayLease`). If the `lease` file was deleted or damaged, presenting the exact `kept` lease (`serial` and `issued_at` equal) restores it; nothing older is ever accepted.
2. **Write ordering:** `seen.json` is written atomically **before** `lease`, so a crash between writes can never admit an older lease.
3. **Clock-setback immunity:** Every licence evaluation uses `effectiveNow = max(systemClock, seen.newest_issued_at)` (also incorporating `issued_at` of all valid kept leases and extensions). Setting the host clock backward cannot stretch an expired lease.

#### Morning Renewal and Privacy Boundary

At morning broker login (and on periodic refresh), `RenewClient` sends an HTTPS `POST` to Geometer's licence endpoint containing **only**:

```json
{
  "licence_id": "lic_01j9example",
  "plan": "personal",
  "app_version": "0.4.2",
  "broker_id_hashes": [
    "9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08"
  ]
}
```

- **Zero trading telemetry:** Orders, positions, fills, P&L, strategies, risk limits, raw broker client IDs, and broker tokens are **never** included in the request payload. `RenewClient` validates that every entry in `broker_id_hashes` is a 64-character hex digest before making a network request.
- **Offline resilience:** If Geometer's server is unreachable, times out, returns a non-2xx status, or returns an invalid/replayed token, the existing valid cached `lease` remains in force undisturbed until `grace_until`.

---

### Layer 2: Broker-Account Binding (Not Machine Binding)

Rather than fingerprinting CPUs, MAC addresses, or disks, paid licences bind to **broker accounts**:

```text
broker_id_hash = hex(SHA-256("geometer-markets-broker-id/1\x00" || lower(trim(broker)) || ":" || lower(trim(client_id))))
```

- **Why broker-account binding:** A trader can freely move from a laptop to a Mumbai cloud VM, rebuild a server, or keep a warm standby host without re-licensing or losing access. At the same time, one `personal` licence cannot be shared across 10 unrelated accounts.
- **Enforcement:** For live risk-adding orders, the guard computes `HashBrokerClientID(broker, clientID)` and verifies:
  1. `len(allowed_broker_id_hashes) <= max_accounts` (and within the plan cap: 1 for `personal`, 5 for `pro`).
  2. The computed hash is present in `allowed_broker_id_hashes`.
- **Refusal behavior:** If the account is not listed, new live risk-adding orders are refused with HTTP `402` and code `licence_account_not_listed`. Risk-reducing orders (`reduce_only`), order cancellations, and the stop switch remain unconditionally allowed.
- **Privacy:** Hashing with the domain separator `geometer-markets-broker-id/1\x00` prevents cross-product hash correlation and avoids transmitting raw broker client IDs in renewal requests.

---

### Layer 3: Safety-First Expiry Matrix and Post-Market-Close Rule

#### Cardinal Rule: Never Cut Off Intraday

Indian equity and F&O regular trading closes at **15:30 IST**. Licence expiry **never** takes effect intraday while the market is open:

- If `effectiveGraceUntil` elapses during an open trading session (`marketOpen == true`, on the same IST trading day, before `15:30 IST`), live orders remain permitted with `PendingPostCloseExpiry: true` and an urgent warning in logs and the evening report.
- Refusal (`HTTP 402`, code `licence_expired`) activates **only once the market closes** (`!marketOpen` or at/after `15:30 IST` on the expiry day, and on every subsequent day).

#### Expiry Matrix

| Capability | Active / Grace / Intraday Pending Close | Expired (Post-Close) or Unlicensed |
|---|---|---|
| New live risk-adding orders | Allowed (subject to broker-account binding & risk limits) | **Stopped** (HTTP `402` `licence_expired` / `licence_missing`) |
| Geometer-hosted daily report delivery (email / WhatsApp) | Allowed (paid plans) | **Stopped** (local report from local record still works) |
| Hosted static IPv6 address add-on (Phase 6) | Allowed (when `hosted_address: true`) | **Stopped** |
| Refdata and broker-fix automatic updates | Allowed (paid plans) | **Stopped** |
| Risk-reducing / closing orders (`reduce_only`) | **Always allowed** | **Always allowed** |
| Stop switch (`kill` / flatten / disarm) | **Always allowed** | **Always allowed** |
| Order cancellations (`DELETE` / `cancel_all`) | **Always allowed** | **Always allowed** |
| Signed record writes & offline `verify` | **Always allowed** | **Always allowed** |
| `backtest` and `paper` modes (Free tier) | **Always allowed** | **Always allowed** |

#### Renewal Warnings

Warnings are emitted in both the evening daily report and CLI/terminal output based on `paid_until - effectiveNow`:

| Window | Warning Level | Behavior |
|---|---|---|
| `<= 7 days` and `> 3 days` before `paid_until` | `warn_7d` | Notice in daily report and terminal |
| `<= 3 days` and `> 1 day` before `paid_until` | `warn_3d` | Notice in daily report and terminal |
| `<= 1 day` before `paid_until` | `warn_1d` | Urgent notice in daily report and terminal |
| `paid_until <= effectiveNow < effectiveGraceUntil` | `grace` | Grace-period notice showing days remaining until post-close cutoff |
| `effectiveNow >= effectiveGraceUntil` (while `marketOpen` before `15:30 IST`) | `grace` (`PendingPostCloseExpiry: true`) | Final warning: new live risk-adding orders stop at `15:30 IST` |

---

### Layer 4: Automatic Billing and Shared Geometer Account System

- **Billing rail:** Automatic recurring billing uses **Razorpay Subscriptions**, supporting **UPI AutoPay** and **e-mandate** (cards/netbanking) for low-friction monthly renewals in INR, plus an **annual discount** option for traders who prefer a single yearly payment.
- **Shared account & signing pipeline:** Geometer Markets reuses the existing **Geometer Agents fleet and Firebase Auth** account system rather than building a second user database. One Geometer account covers Agents, Trust, and Markets, and the existing fleet signing service issues `gl1` leases and `gx1` emergency extensions using pinned Ed25519 keys.
- **GST and individual-seller compliance note:** Because Geometer products are currently operated by the owner as an individual rather than a separate corporate entity (Product Plan preamble), obtain formal Chartered Accountant (CA) review before accepting paid subscriptions regarding:
  - GST registration applicability (aggregate turnover threshold vs inter-state digital/SaaS supply under Section 24 of the CGST Act),
  - Correct SAC classification (e.g., 998314 / 998319 for software tools), and
  - Compliant GST tax-invoice numbering and Razorpay invoice generation while selling as an individual.

## Consequences

- **Zero single-point-of-failure at market open:** A morning outage at Geometer's fleet server cannot stop a trader with a valid cached lease from trading; the 7-day grace window absorbs transient billing or network failures.
- **Safety dominates enforcement:** Even in the worst failure mode (deleted lease, expired grace, unlisted account, or broken renewal), a trader can always close risk, cancel working orders, hit the stop switch, and verify their audit record.
- **Code reuse with Agents:** Sharing the `gl1`/`gx1` Ed25519 format and `seen.json` watermark keeps operational tooling, key rotation, and emergency extension workflows uniform across Geometer products.
- **Bounded scope of enforcement:** As documented in ADR 8, a user with root access who patches their local binary can bypass local checks; the licence system is designed to deter casual account sharing and govern hosted services (daily report delivery, hosted IPv6, refdata updates) without harming honest traders.

## Verification

- `app/internal/licence/licence_test.go` runs under `go test -race` and verifies:
  - Ed25519 `gl1`/`gx1` signing and verification, 64 KiB cap, canonical base64url, tampered signatures, unknown `kid`, and rejection of embedded keys.
  - `seen.json` monotonic serial/timestamp anti-replay, lease-file restoration, and clock-setback immunity.
  - Emergency `gx1` extension application without bypassing broker-account binding.
  - Personal (1 account) vs Pro (5 accounts) domain-separated broker-ID hashing and `licence_account_not_listed` enforcement.
  - Unconditional allowance of `reduce_only` closing orders, cancellations, stop switch, `verify`, `paper`, and `backtest`.
  - Intraday post-market-close deferral (`PendingPostCloseExpiry` before `15:30 IST`, HTTP `402` `licence_expired` after `15:30 IST` close and on subsequent days).
  - Exact 7-day, 3-day, 1-day, and grace-period warning transitions.
  - `RenewClient` minimal JSON payload enforcement (zero trading telemetry) and offline cached-lease fallback.
