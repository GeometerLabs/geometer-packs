# ADR 005: Signed Record Format, Checkpoints, Anchoring, and Offline Verification

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Append-only hash chain (`geometer-markets-attest/1`), canonical JSON serialization, domain-separated hashing, entry schemas, Ed25519 checkpoint signing, OpenTimestamps anchoring, truncation/rollback detection, archive verification security, and standalone offline verification

## Context

Geometer Markets runs on the trader's own workstation or private server. Every order decision, broker interaction, fill with itemized charges, and control-plane change (stop switch, limits edit, daily session event, static IP change, outside order) must be captured in a tamper-evident record that the trader, a chartered accountant, a partner, or an external auditor can verify completely offline without trusting Geometer.

A plain log file or SQLite table is trivially editable after the fact. To make post-hoc modification, silent deletion, tail truncation, or selective omission detectable, the record must combine:

1. Strict canonical JSON serialization with banned floating-point numbers and unknown-field rejection across all files.
2. A domain-separated SHA-256 hash chain over monotonic sequence numbers and validated account identifiers.
3. Ed25519 signed checkpoints bound to a pinned full 256-bit public key (with verifiable signed key rotation).
4. Public timestamp anchoring (OpenTimestamps) with explicit distinction between unverified offline structure and Bitcoin-header-verified inclusion.
5. A standalone, dependency-free offline verifier (`geometer-markets verify` and public `geometer-verify/markets/`) that safely stream-verifies both directories and `.tar.gz` bundles without extracting untrusted archives to disk.

## Decision

### 1. Chain Scope, Identifiers, and On-Disk Layout

1. **Per-(account, mode) isolation:** Each `(account_id, mode)` pair maintains its own independent append-only chain, where `mode` is one of `"live"`, `"paper"`, or `"backtest"`.
2. **Constrained `account_id`:** Every `account_id` MUST match `^[a-z0-9][a-z0-9_-]{0,63}$` (enforced at config load, chain creation, and verification). This eliminates both NUL-byte (`\x00`) domain-separation collisions and filesystem path traversal (`../`).
3. **Format version:** `"geometer-markets-attest/1"`.
4. **Deterministic `chain_id`:**
   ```
   chain_id = hex_lower(SHA-256("geometer-markets-chain/1\x00" || utf8(account_id) || "\x00" || utf8(mode)))
   ```
   A 64-character lowercase hexadecimal string (32 bytes). Including `chain_id` in every entry hash prevents cross-account or paper-into-live splicing.
5. **Strict directory layout** (`<data_dir>/records/<account_id>/<mode>/`):
   - `manifest.json`: immutable chain header containing `v` (`"geometer-markets-attest/1"`), `chain_id`, `account_id`, `mode`, `created_at`, `signer_pub_key` (full 64-char lowercase hex Ed25519 public key), and informational `signer_key_id`.
   - `segments/YYYY-MM-DD.jsonl`: UTC-date-partitioned append-only JSON Lines files (one canonical JSON object per line terminated by `\n`). Entries MUST be written to the segment matching the UTC date of their `ts` field. Across all segments sorted lexicographically by filename, `seq` MUST be strictly contiguous (`1, 2, 3, ...`) with zero gaps and zero overlaps. Empty 0-byte segments created at UTC midnight rollover without subsequent writes are either pruned cleanly or allowed only if strictly 0 bytes (never breaking `seq` continuity).
   - `checkpoints.jsonl`: append-only JSON Lines file of Ed25519-signed checkpoints ordered strictly by `checkpoint_seq` (`1, 2, 3, ...`).
   - `anchors/checkpoint-<n>.ots`: raw binary OpenTimestamps proof files where `<n>` is the unpadded positive decimal `checkpoint_seq` matching `^[1-9][0-9]*$`.
   - **Strict file allowlist:** Both directory verification and bundle verification reject any unexpected or stray files inside the chain root, `segments/`, or `anchors/`.
6. **Durability and crash recovery:**
   - Every entry write is flushed with `fsync` before the guard transitions a `placement_claim` to `dispatched` (ADR 002) or acknowledges a control-plane state change. Whenever a new file is created (`manifest.json`, a new daily segment, `checkpoints.jsonl`, or a new `.ots` file), the writer also `fsync`s the parent directory so directory entries survive power loss.
   - On startup, crash recovery inspects the last line of the latest non-empty segment and the last line of `checkpoints.jsonl`:
     - If the final line is missing its terminating `\n` (a torn partial write before `fsync`), recovery verifies that the **preceding complete entry** has `prev_seq >= last_checkpoint.to_seq` (for segments) or that the preceding complete checkpoint verifies cleanly (for `checkpoints.jsonl`). Only then does it truncate strictly the incomplete trailing bytes and log a recovery warning.
     - If any complete line or any checkpointed entry fails canonicalization, hash linkage, or signature verification, startup **fails closed** and refuses to trade.

### 2. Unified Canonical JSON Serialization and Strict Unknown-Field Rejection

The following deterministic JSON profile applies uniformly to **`manifest.json`**, **every outer JSONL line in `segments/*.jsonl` and `checkpoints.jsonl`**, **every `payload` object**, and **every checkpoint signing `body`**:

1. **Encoding:** UTF-8 without BOM; zero insignificant whitespace outside string literals.
2. **Keys:** All schema keys are lowercase ASCII `[a-z0-9_]+`, sorted strictly in ascending lexicographical byte order. Duplicate keys are forbidden and fail verification.
3. **Strict unknown-field rejection:** Decoders in both the writer and verifier MUST reject any unrecognized field (`DisallowUnknownFields`) on `manifest.json`, outer entry envelopes, kind-specific `payload` objects, and `checkpoints.jsonl` records.
4. **No floating-point numbers:** JSON numbers with fractional parts or exponents (e.g. `12.5`, `1e5`) are **prohibited** everywhere.
   - Monetary amounts, prices, quantities, rates, and percentages MUST be encoded as **canonical base-10 decimal strings** matching the exact normative regex:
     ```
     ^(?!-0$)-?(0|[1-9][0-9]*)(\.[0-9]*[1-9])?$
     ```
     (No leading `+`, no `-0`, no leading zeros except single `0`, no trailing dot, no trailing fractional zeros after the decimal point, no scientific notation. Valid examples: `"0"`, `"100"`, `"24150.05"`, `"-1250.5"`; invalid: `"100.00"`, `"-0"`, `"01"`, `"1e2"`, `"10."`.)
   - Exact integer fields (`seq`, `checkpoint_seq`, `from_seq`, `to_seq`, `entry_count`, `limits_version`, `http_status`, `ip_version`, `clock_skew_ms`) are encoded as JSON integers in `[0, 2^53 - 1]`.
5. **Timestamps:** UTC RFC 3339 with fixed 9-digit nanosecond precision and trailing `Z`: `YYYY-MM-DDTHH:MM:SS.nnnnnnnnnZ`.
6. **Absent optional fields:** Unset optional fields MUST be omitted; JSON `null` is forbidden anywhere in the record. Booleans are always `true` or `false`.
7. **String escaping:** Only mandatory JSON escapes (`\"`, `\\`, `\b`, `\f`, `\n`, `\r`, `\t`, and lowercase `\u00xx` for control bytes `< 0x20`). Non-ASCII UTF-8 characters are emitted literally (never `\uXXXX`). HTML characters `<`, `>`, `&` MUST NOT be escaped (`SetEscapeHTML(false)` in Go).

### 3. Entry Envelope and Domain-Separated Hash

Every line in `segments/YYYY-MM-DD.jsonl` has this exact top-level envelope:

```json
{"chain_id":"<64-hex>","entry_hash":"<64-hex>","kind":"decision","payload":{...},"prev_hash":"0000000000000000000000000000000000000000000000000000000000000000","seq":1,"ts":"2026-04-06T03:45:01.123456789Z","v":"geometer-markets-attest/1"}
```

Optional envelope field:
- `clock_skew_ms` (positive JSON integer `>= 1`, omitted when `0`): set when the host wall clock stepped backward relative to `prev_ts` and the guard clamped `ts` to `prev_ts`. It is formally part of the envelope schema and committed into `entry_hash`.

#### Genesis and Linkage Invariants

- For `seq == 1`, `prev_hash` MUST equal 32 zero bytes (`64` `'0'` chars).
- For every `seq > 1`, `prev_hash` MUST equal `entry[seq - 1].entry_hash`.
- Timestamps MUST be monotonically non-decreasing (`entry[i].ts >= entry[i - 1].ts`), and `entry[i].ts`'s UTC calendar date MUST equal its segment filename `YYYY-MM-DD`.

#### Domain-Separated Entry Hash Construction

To prevent length-extension, concatenation ambiguity, cross-chain replay, cross-kind substitution, or silent `clock_skew_ms` tampering, `entry_hash` is computed over a fixed-width binary preimage:

```
preimage =
    ASCII("geometer-markets-attest/1/entry")  // 31 bytes domain separator
 || 0x00                                      // 1 byte NUL separator
 || decode_hex(chain_id)                      // 32 bytes fixed
 || uint64_be(seq)                            // 8 bytes big-endian
 || decode_hex(prev_hash)                     // 32 bytes fixed
 || uint64_be(clock_skew_ms_or_0)             // 8 bytes big-endian (0 when omitted)
 || uint32_be(len(utf8(kind)))                // 4 bytes big-endian
 || utf8(kind)                                // variable
 || uint32_be(len(utf8(ts)))                  // 4 bytes big-endian
 || utf8(ts)                                  // variable (30 bytes)
 || canonical_json_bytes(payload)             // variable UTF-8 bytes

entry_hash = hex_lower(SHA-256(preimage))
```

`entry_hash` lives on the outer envelope and never inside `payload`.

### 4. Entry Kinds and Required Payload Schemas

All 9 entry kinds are strictly typed. Unknown `kind` values or unknown payload fields fail verification. No entry EVER contains secrets (broker API secrets, access tokens, plaintext local keys, or signing private keys).

| Kind | Purpose | Required & Optional Payload Fields (all amounts/prices/qtys canonical decimal strings) |
|---|---|---|
| `decision` | Every pre-trade risk evaluation (`place`, `modify`, `cancel`, or ADR 007 probe) | **Required:** `decision_id`, `action` (`"place"`\|`"modify"`\|`"cancel"`), `strategy_id`, `key_id` (or `"human_admin"` for ADR 007 probes), `outcome` (`"approved"`\|`"refused"`), `limits_version` (positive integer `>= 1`), `limits_hash` (64-hex), `refusal_codes` (sorted string array; `[]` when approved).<br>**Optional (action-specific):** `client_order_id` (required for `place`), `order_request` (required for `place`: `instrument`, `segment`, `side`, `order_type`, `product`, `quantity`, `validity`, `reduce_only`, optional `price`, optional `trigger_price`), `target_order_id` + `client_modify_id` + `modified_fields` (for `modify`), `order_id` (for `cancel`), `refusal_messages`, `charges_preview` (`total`, `rate_card_version`), `is_probe` (bool, `true` for ADR 007 probes). |
| `order` | Every broker order or probe lifecycle transition | **Required:** `order_id`, `broker_tag`, `action` (`"sent"`\|`"modified"`\|`"cancelled"`\|`"broker_ack"`\|`"broker_rejected"`\|`"outcome_unknown"`\|`"reconciled"`), `source_ip` (bound static IPv6/IPv4 or `"paper"`).<br>**Optional:** `decision_id`, `client_order_id`, `instrument`, `segment`, `side`, `order_type`, `product`, `quantity`, `price`, `broker_order_id`, `broker_status`, `broker_message` (sanitized), `http_status`, `is_probe` (bool, `true` for ADR 007 probes). |
| `fill` | Every executed fill with itemized charges (guard order or outside order) | **Required:** `fill_id`, `broker_order_id`, `strategy_id` (`"outside"` for outside-order fills), `instrument`, `segment`, `side`, `product`, `quantity`, `price`, `gross_value`, `charges` (`brokerage`, `stt`, `exchange_txn`, `sebi_fee`, `stamp_duty`, `gst`, `total`), `rate_card_version` (e.g. `"nse-2026-04-01"`), `broker_fee_version`, `net_value`.<br>**Optional (XOR invariant — exactly one MUST be present):** `order_id` (guard-placed order) OR `outside_order_id` (links to an `outside_order` entry). |
| `cash_flow` | Non-trade ledger cash movements | **Required:** `flow_id`, `flow_type` (`"deposit"`\|`"withdrawal"`\|`"dividend"`\|`"interest"`\|`"other_charge"`\|`"settlement"`), `amount` (signed canonical decimal), `currency` (`"INR"`), `reference`. |
| `stop_switch` | Every engage, escalate, or human re-arm of a stop switch | **Required:** `scope` (`"global"`\|`"account"`\|`"strategy"`\|`"symbol"`), `target`, `prev_mode`, `new_mode` (`"normal"`\|`"no_new_risk"`\|`"cancel_all"`\|`"close_positions"`\|`"halted"`), `actor` (`"human_cli"`\|`"human_web"`\|`"bot_key:<key_id>"`\|`"guard_auto"`), `reason`. |
| `limits_change` | Every modification or initial activation of `limits.json` | **Required:** `new_limits_version` (positive integer `>= 1`), `new_limits_hash` (64-hex), `actor` (`"human_cli"`\|`"human_web"`), `changed_fields` (sorted string array).<br>**Optional:** `prev_limits_version`, `prev_limits_hash` (omitted only on initial activation). |
| `session_event` | Broker authentication lifecycle | **Required:** `broker`, `event` (`"login"`\|`"logout_daily"`\|`"logout_manual"`\|`"expired"`\|`"login_failed"`), `actor`.<br>**Optional:** `session_expires_at`. |
| `address_change` | Static egress IP setup, rotation, or ADR 007 broker probe result | **Required:** `new_address`, `ip_version` (`4`\|`6`), `provider` (`"gcp"`\|`"aws"`\|`"manual"`\|`"hosted_pool"`), `week_key` (ISO week `YYYY-Www` in IST), `override_used` (bool), `probe_outcome` (`"ip_accepted"`\|`"ip_not_registered"`\|`"inconclusive"`\|`"unsafe"`\|`"not_run"`).<br>**Optional:** `prev_address`, `probe_order_id`, `pattern_version`, `probe_detail`. |
| `outside_order` | Order discovered on broker order book not sent by guard | **Required:** `outside_order_id`, `broker_order_id`, `instrument`, `segment`, `side`, `product`, `quantity`, `filled_quantity`, `average_price`, `detected_at`, `action_taken` (`"flagged"`\|`"counted_in_limits"`\|`"tripped_stop_switch"`).<br>**Optional:** `broker_tag`. |

### 5. Ed25519 Checkpoint Signing and Key Rotation

1. **Key generation and full 256-bit identity:**
   - Generated once during `geometer-markets init` using `crypto/ed25519` (`crypto/rand`) and stored encrypted at rest (ADR 003).
   - **Cryptographic key identity is ALWAYS the full 256-bit Ed25519 public key** (`signer_pub_key`, 64 lowercase hex chars; alternatively pinned as its full 256-bit digest `sha256:<64-hex>` of `"geometer-markets-key/1\x00" || raw_pubkey_32bytes`).
   - `signer_key_id` (first 16 hex chars of that SHA-256) is strictly **display-only** for compact headers and is NEVER accepted for cryptographic pinning (`--expect-key` rejects truncated IDs to eliminate 64-bit collision attacks). Every daily report prints the full 64-hex `signer_pub_key`.
2. **Checkpoint triggers:** Emitted automatically at daily close (`16:05 IST`, including zero-entry heartbeats), immediately after every `stop_switch`, `limits_change`, `address_change`, or `key_rotation`, on clean guard shutdown, and on explicit operator request (`geometer-markets record checkpoint`).
3. **Checkpoint schema (`checkpoints.jsonl`, canonical JSON):**
   - Required fields: `v` (`"geometer-markets-attest/1"`), `checkpoint_seq` (uint64 starting at `1`), `chain_id`, `from_seq`, `to_seq`, `entry_count`, `head_hash`, `prev_checkpoint_hash`, `ts`, `reason` (strict enum: `"daily_close"` | `"stop_switch"` | `"limits_change"` | `"address_change"` | `"key_rotation"` | `"shutdown"` | `"manual"`), `signer_pub_key` (64-hex), `signer_key_id` (16-hex display helper matching `signer_pub_key`), `signature` (128-char lowercase hex Ed25519 signature).
   - Optional fields: `next_signer_pub_key` (64-hex) and `next_signer_key_id` (16-hex) — **REQUIRED** when `reason == "key_rotation"` and **FORBIDDEN** for every other `reason`!
4. **Sequence and timestamp continuity invariants:**
   - For `checkpoint_seq == 1`: `prev_checkpoint_hash` MUST equal 32 zero bytes. If `entry_count == 0` (initial empty heartbeat), `from_seq == 0`, `to_seq == 0`, and `head_hash` equals 32 zero bytes; otherwise `from_seq == 1`, `to_seq == entry_count`, and `head_hash == entry[to_seq].entry_hash`.
   - For `checkpoint_seq > 1`: `prev_checkpoint_hash` MUST equal `checkpoint_hash(checkpoint_seq - 1)`.
     - If `entry_count == 0` (zero-entry heartbeat): `from_seq == prev_cp.to_seq`, `to_seq == prev_cp.to_seq`, and `head_hash == prev_cp.head_hash`.
     - If `entry_count > 0`: `from_seq == prev_cp.to_seq + 1`, `to_seq == from_seq + entry_count - 1`, and `head_hash == entry[to_seq].entry_hash`.
   - **Timestamp monotonicity:** `cp[i].ts >= cp[i - 1].ts`, and whenever `cp[i].to_seq > 0`, `cp[i].ts >= entry[cp[i].to_seq].ts`.
5. **Domain-separated signature and strict RFC 8032 verification:**
   - Let `body` be the checkpoint object **without** `"signature"`, serialized in canonical JSON (Section 2).
   - `sig_input = ASCII("geometer-markets-attest/1/checkpoint") || 0x00 || canonical_json_bytes(body)`.
   - `signature = hex_lower(Ed25519.Sign(priv_key, sig_input))`.
   - `checkpoint_hash = SHA-256(sig_input)`.
   - Verifiers MUST enforce strict RFC 8032 non-malleable Ed25519 verification (`S < L`, canonical public-key and `R` point encodings, lowercase 128-hex).
6. **Active-key tracking and key rotation:**
   - Verifier initializes `active_pub_key = manifest.signer_pub_key`.
   - On **every** checkpoint `i`, verifier MUST assert `cp[i].signer_pub_key == active_pub_key` and verify `cp[i].signature` against `active_pub_key`.
   - Only after verifying a `reason == "key_rotation"` checkpoint signed by `active_pub_key` (and checking `next_signer_pub_key` is a valid 32-byte Ed25519 key matching `next_signer_key_id`) does the verifier set `active_pub_key = cp[i].next_signer_pub_key` for `checkpoint_seq == i + 1` onward.

### 6. OpenTimestamps (OTS) Anchoring and Hardened Verification

1. **Default behavior:** Enabled by default for `mode == "live"` (`record.ots_anchor: true`); disabled by default for `paper` and `backtest`. Opting out (`record.ots_anchor: false`) is explicitly disclosed in daily reports and verifier output (`anchored: false`).
2. **Hash-only privacy:** Only the 32-byte `checkpoint_hash` is submitted to public OTS calendar servers over HTTPS. Zero order, symbol, account, P&L, or IP data leaves the host.
3. **Async non-blocking lifecycle:** Submission and upgrade polling run asynchronously; calendar outages never block trading or order placement.
4. **Hardened OTS parser and opcode rules:**
   - **Allowed OTS operations:** Strictly `SHA256`, `Append`, `Prepend`, and `Reverse` (explicitly reject weak/unsupported hash ops `SHA1`, `RIPEMD160`, `KECCAK256`, and unknown opcodes).
   - **Resource bounds:** Max `.ots` file size `65536` bytes (64 KiB), max operation depth `256`, max branch count `64`, max intermediate byte buffer `4096` bytes.
   - **Merkle root byte order:** OTS evaluates the 32-byte Bitcoin merkle root in **internal little-endian byte order** matching bytes `[36:68]` of the 80-byte Bitcoin block header; human-readable display hex reverses the 32 bytes to standard big-endian block-explorer order.
5. **Explicit 3-tier anchor statuses:**
   - `ANCHORED_VERIFIED`: `.ots` evaluates cleanly from `checkpoint_hash` to a Bitcoin block header whose PoW (`SHA256d(header) <= target(bits)`), chain linkage (`prev_block_hash`) from a pinned Bitcoin checkpoint header (or user-supplied `--bitcoin-headers` / local bitcoind RPC), and merkle root (`header[36:68]`) are all verified (`--check-bitcoin` or `--bitcoin-headers`).
   - `ANCHORED_UNVERIFIED_HEADERS`: `.ots` contains a structurally valid Bitcoin block attestation `(block_height, merkle_root)` matching `checkpoint_hash`, but Bitcoin block headers were not verified offline.
   - `PENDING`: `.ots` contains only pending calendar attestations (not yet upgraded to a Bitcoin block).
   - Default output clearly distinguishes `chain_valid: true` from each checkpoint's anchor status. Passing `--require-anchored` causes exit `1` unless every daily-close checkpoint has status `ANCHORED_VERIFIED`.

### 7. Truncation, Rollback, and Whole-Log Deletion Detection

| Attack | Detection Mechanism |
|---|---|
| Modify any byte/field of an entry or `clock_skew_ms` | Recomputed `entry_hash` fails; `prev_hash` of `seq + 1` and checkpoint `head_hash` fail. |
| Delete an interior entry | `seq == prev_seq + 1` gap check fails and `prev_hash` chain breaks. |
| Truncate or empty `checkpoints.jsonl` to bypass signature checks | **Verification fails (exit `1`)** whenever a non-empty chain has `0` verified checkpoints OR whenever `last_entry.seq > last_checkpoint.to_seq` (unless caller explicitly passes `--allow-uncheckpointed-tail`, which emits a prominent warning and prints the uncheckpointed range). |
| Delete recent entries after a checkpoint (tail truncation) | `last_entry.seq < last_checkpoint.to_seq` fails verification (exit `1`). |
| Forge a checkpoint or substitute a different signing key | Active-key equality (`cp.signer_pub_key == active_pub_key`) and RFC 8032 Ed25519 verification fail. |
| Root attacker deletes entire chain or rolls back and re-signs a fresh history | Caught by **external witnesses** (off-server daily reports carrying full 256-bit `signer_pub_key`, `checkpoint_seq`, `to_seq`, `head_hash`, plus Bitcoin `.ots` proofs). Running `verify --expect-initial-key <64-hex>` / `--expect-active-key <64-hex>` / `--expect-key <64-hex>` and `--expect-anchor <seq>:<head_hash>` immediately exposes key replacement, rollback, or fork. |

### 8. Standalone Offline Verification Contract & Archive Security

Both `geometer-markets verify <dir|bundle.tar.gz>` and the public Apache-2.0 verifier in `geometer-verify/markets/` execute the exact same `verify/` Go module (importing only `core/attest` and the Go standard library; zero network calls unless `--check-bitcoin` is passed).

#### Archive Security (`verify bundle.tar.gz`)

- **Zero disk extraction:** `.tar.gz` bundles are stream-verified directly in memory through bounded gzip/tar readers.
- **Path allowlist:** Only normalized relative paths matching `manifest.json`, `checkpoints.jsonl`, `segments/<YYYY-MM-DD>.jsonl`, or `anchors/checkpoint-<n>.ots` (`<n>` unpadded positive decimal `^[1-9][0-9]*$`) are accepted. Paths containing `..`, leading `/`, backslashes, symlinks, hardlinks, device/FIFO entries, duplicate archive entries, or any unlisted file fail immediately with exit `1`.
- **Decompression limits (gzip-bomb defense):** Maximum `1 MiB` for `manifest.json`, `64 KiB` per `.ots` file, `64 MiB` per segment or `checkpoints.jsonl`, and `512 MiB` total decompressed bytes per bundle.

#### Deterministic Verification Procedure

1. Parse `manifest.json` (canonical JSON, no unknown fields); verify `v == "geometer-markets-attest/1"`, `account_id` regex, recomputed `chain_id`, valid 32-byte `signer_pub_key`, and matching display `signer_key_id`. Enforce `--expect-initial-key` if supplied.
2. Stream all `segments/*.jsonl` in ascending lexicographical filename order. For each line: enforce canonical JSON, no unknown fields, no floats/nulls, `v`, `chain_id`, `seq == expected_seq` (from 1), `prev_hash`, `ts >= prev_ts`, `ts` UTC date == segment filename, valid `kind` and schema, and exact `entry_hash` recomputation.
3. Stream `checkpoints.jsonl` sequentially. Enforce canonical JSON, no unknown fields, `v`, `chain_id`, `checkpoint_seq == expected_cp_seq` (from 1), `prev_checkpoint_hash`, `from_seq`/`to_seq`/`entry_count`/`head_hash` invariants, timestamp monotonicity, `reason` enum, `next_signer_pub_key` present iff `reason == "key_rotation"`, `cp.signer_pub_key == active_pub_key`, and strict RFC 8032 Ed25519 signature verification. Track every key rotation.
4. Enforce checkpoint coverage:
   - If `total_entries > 0` and `total_checkpoints == 0` -> **FAIL (exit `1`)** unless `--allow-uncheckpointed-tail` is explicitly passed.
   - If `total_entries > last_checkpoint.to_seq` -> **FAIL (exit `1`)** unless `--allow-uncheckpointed-tail` is explicitly passed (in which case print warning and exact uncheckpointed range).
   - If `total_entries < last_checkpoint.to_seq` -> **always FAIL (exit `1`)** (tail truncation).
5. Enforce key-pinning flags (`--expect-initial-key`, `--expect-active-key`, `--expect-key`, all requiring full 256-bit keys) and every `--expect-anchor <seq>:<head_hash>`. Print any verified `key_rotation` events prominently.
6. Verify every `anchors/checkpoint-<n>.ots` against `checkpoint_hash(n)` under Section 6 opcode and resource bounds; enforce `--require-anchored` if set.
7. Exit codes:
   - `0`: PASS (all hashes, sequences, signatures, checkpoint coverage, key pins, and required anchors valid).
   - `1`: Integrity or verification failure (prints exact failing `seq` or `checkpoint_seq` and failure code).
   - `2`: Usage, I/O, or unsupported format-version error.

## Consequences

- Any third party can independently run or reimplement the Apache-2.0 verifier against a directory or `.tar.gz` bundle without trusting Geometer's binaries or exposing their machine to archive extraction vulnerabilities.
- Rejecting empty/truncated `checkpoints.jsonl` by default closes the signature-stripping bypass, while `--allow-uncheckpointed-tail` preserves mid-day operational inspection.
- Full 256-bit key pinning and strict active-key enforcement eliminate 64-bit collision and key-substitution attacks.

## Verification

- Phase 1 Crash Scenario 12 verifies failure (exit `1`) on: single-byte entry tamper, `clock_skew_ms` tamper, interior entry removal, tail truncation, emptying `checkpoints.jsonl`, uncheckpointed tail without `--allow-uncheckpointed-tail`, wrong Ed25519 key, unauthorized `next_signer_pub_key`, unknown JSON fields, float injection, and malicious `.tar.gz` paths (`../`, symlinks, duplicate entries).
- Golden test vectors in `core/attest/testdata` lock down canonical JSON, domain-separated `entry_hash`, Ed25519 signatures, key rotation, and OTS merkle-root byte order across `geometer-markets verify` and exported `geometer-verify/markets/`.
