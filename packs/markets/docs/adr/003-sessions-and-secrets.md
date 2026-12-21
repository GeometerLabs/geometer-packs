# ADR 003: Broker Sessions, Secret Storage, and Daily Lifecycle

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Broker login flows, encrypted secret storage on desktop and server, daily logout, and pre-market reminder

## Context

Under Indian broker rules and the SEBI retail algo framework (effective 1 April 2026), API access tokens must expire daily and traders must re-authenticate each trading day. Geometer Markets is strictly self-hosted: broker API secrets, daily access tokens, and the local Ed25519 signing key never leave the trader's machine or private server.

Two practical problems must be handled cleanly:

1. **OAuth redirect variations:** Brokers use web OAuth flows (e.g., Zerodha Kite login redirects with a `request_token`). Some broker developer portals accept `http://127.0.0.1:<port>/callback`, while others require a pre-registered HTTPS redirect URL or fail when the trader runs the guard on a headless remote server.
2. **Session-expiry timing bug (from Fair):** Fair's token-expiry watcher previously fired its warning *after* Zerodha's ~06:00 IST token invalidation, alerting traders too late or at inconvenient times rather than prompting them reliably before market open.

## Decision

### 1. Broker Login Flow (`geometer-markets login <broker>`)

1. **Primary flow (localhost callback):**
   - Starts a temporary, single-request HTTP listener bound strictly to `127.0.0.1:<ephemeral_or_configured_port>` on path `/callback`.
   - Generates a 128-bit random `state` nonce (for brokers supporting OAuth `state`) and prints/opens the broker login URL.
   - Upon callback, verifies `state`, exchanges the one-time `request_token` / authorization code for the day's `access_token` using the stored broker `api_secret`, immediately closes the temporary listener, and writes a `session_event(login)` entry to the signed record.
2. **Paste-back fallback (headless servers or strict broker redirect rules):**
   - If the broker's developer portal does not permit a `127.0.0.1` redirect URL, or if the user runs `geometer-markets login <broker> --manual` (e.g., over SSH on a Mumbai VM), the CLI prints the login URL and prompts the user to paste back the redirected URL (or extracted `request_token`).
   - The CLI parses the token from the pasted URL, exchanges it with the broker, clears terminal input where possible, and never logs the token or URL.
3. **TOTP / automated broker flows:** Only where a broker explicitly documents and permits a non-browser login flow (e.g. certain XTS/Noren setups), the adapter supports interactive credential entry via CLI; credentials are never passed as shell command-line arguments (which leak via `ps`).

### 2. Encrypted Secret Storage

Secrets managed locally include:
- Broker `api_key`, `api_secret`, and daily `access_token`
- Ed25519 record-signing private key (ADR 5)
- Optional SMTP password for daily report emails

Storage backend is chosen by environment:

1. **Desktop (macOS Keychain, Linux Secret Service / libsecret, Windows Credential Manager):**
   - Uses the OS native keychain (`zalando/go-keyring`, MIT) keyed under service `geometer-markets` and account `<profile>/<secret_name>`.
   - Plaintext secrets are never written to JSON/YAML config files or SQLite.
2. **Headless Server / Linux VM (no desktop keychain):**
   - Stores secrets in an encrypted vault file `<data_dir>/secrets.enc` with strict permissions `0600` (directory `0700`), owned exclusively by the dedicated `geometer-markets` service user.
   - **Encryption scheme:** Authenticated encryption using **AES-256-GCM** with a fresh 96-bit random nonce per write and AAD binding the vault format version and file purpose (`geometer-markets-vault/1`).
   - **Key derivation / wrapping:**
     - **Passphrase mode (preferred for maximum at-rest protection):** Master key derived from the operator's passphrase via **Argon2id** (`time=3`, `memory=64 MiB`, `threads=4`, 16-byte random salt, 32-byte key; `golang.org/x/crypto/argon2`). Unlocked interactively on service start or via systemd credential/pipe.
     - **Unattended server mode (for automatic reboot recovery on a single-tenant VM):** Master key stored in a separate root/service-user `0400` keyfile (or systemd `LoadCredentialEncrypted` / cloud KMS where configured), keeping secrets separated from SQLite backups and config files while preventing accidental plaintext disclosure in logs or snapshots of config directories.
3. **Memory & log hygiene:** Secrets are never emitted by `log/slog`, error strings, HTTP responses, daily reports, or signed record entries.

### 3. Daily Logout and Pre-Market Reminder

1. **Mandatory daily logout (default `16:00 IST`):**
   - After NSE/BSE regular market close (15:30 IST) and post-close settlement window, at `16:00 IST` (configurable between `15:35 IST` and `23:59 IST`, cannot be disabled in `live` mode), the guard:
     1. Calls the broker's session invalidation endpoint (where supported, e.g., `DELETE /session/token` on Kite).
     2. Wipes the daily `access_token` from memory and encrypted store.
     3. Writes `session_event(logout_daily)` to the signed record.
     4. Transitions the account session state to `logged_out`, causing all subsequent order requests to fail closed with `503 Service Unavailable` (`code: "session_expired"`).
2. **Pre-market morning reminder (fixing Fair's post-expiry bug):**
   - Instead of reacting after a broker's ~06:00 IST token invalidation, the session scheduler runs against the NSE/BSE trading calendar (`refdata/venues/nse/calendar`):
     - On every trading day, at a configurable pre-market time (default **08:30 IST**, strictly before the 09:00 IST pre-open and 09:15 IST market open), if the broker account does not yet have a valid session minted for today's IST date, the guard dispatches a morning reminder over the trader's configured notification channel (email / local status notice) with the exact `geometer-markets login <broker>` command.
     - A second reminder (if still unauthenticated) fires at **09:00 IST**.
     - On exchange holidays and weekends, no spurious morning reminders are sent.
3. **Mid-day expiry handling:** If a broker invalidates a token unexpectedly during market hours (`401`/`TokenException` from upstream), the guard immediately clears the cached session, records `session_event(expired)`, fails closed on new orders (`session_expired`), and emits an immediate alert.

## Consequences

- Zero broker secrets or tokens ever touch Geometer infrastructure, SQLite plaintext columns, or log files.
- Traders on both laptops and headless Mumbai VMs can complete daily login reliably regardless of whether a broker allows `127.0.0.1` OAuth redirects.
- Traders receive timely pre-market prompts on trading days instead of discovering an expired token after market open.

## Verification

- Unit tests verify AES-256-GCM + Argon2id round-trip, tamper detection (modified ciphertext/nonce/AAD fails decryption), and `0600` file-permission enforcement (guard refuses to start if `secrets.enc` is group- or world-readable).
- Scheduler tests with a simulated IST clock verify daily logout at `16:00 IST`, post-logout fail-closed refusal (`session_expired`), morning reminders at `08:30 IST` and `09:00 IST` on trading days, and silence on holidays/weekends.
- Phase 3 live tests validate localhost callback and paste-back fallback per broker.
