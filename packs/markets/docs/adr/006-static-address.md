# ADR 006: Static Egress Address, Provisioning, and Weekly Change Rule

- **Status:** Accepted
- **Date:** 2026-12-05
- **Scope:** Outbound static IP binding (`net.Dialer.LocalAddr`), self-hosted GCP provisioning, manual server adoption, weekly change limit, IPv4 fallback, and Phase 6 hosted pool boundary

## Context

Under the SEBI retail algo trading framework (effective 1 April 2026), API order placement requests to Indian brokers must originate from a static IP address registered by the trader with their broker. Exchanges allow at most **one change of the registered static IP per calendar week**.

IPv6 addresses are abundant and low-cost on cloud providers, whereas dedicated static IPv4 addresses carry higher recurring fees. However, not every Indian broker supports IPv6 endpoints (for example, `api.fyers.in` lacked an `AAAA` DNS record when inspected). Additionally, traders running the guard on a dual-stack cloud VM or multi-homed server risk silent fallback to an unregistered ephemeral IP unless the outbound HTTP dialer binds strictly to the registered address.

## Decision

### 1. Direct Socket Binding (Fail-Closed, No Local Proxy)

For self-hosted deployments (the default), the guard does **not** run a local proxy (such as Squid, which is GPLv2 and adds operational complexity). Instead:

- Each broker account maintains a dedicated `http.Transport` in `adapters/brokers/internal/http` whose `DialContext` constructs a `net.Dialer` with `LocalAddr` explicitly set to `&net.TCPAddr{IP: configuredStaticIP, Port: 0}`.
- For IPv6 static addresses, the dialer enforces `"tcp6"` networking; for IPv4 static addresses, `"tcp4"`.
- **Fail-closed invariant:** If the configured `LocalAddr` is absent from the host's network interfaces, unreachable for the broker's DNS family, or fails to bind, the dial fails immediately with an explicit egress error (`egress_bind_failed`). The guard **never** falls back silently to the OS default route or another interface address.
- Read-only market-data routes (quotes, instruments, historical candles) do not require static IP registration at brokers and may dial via the default transport when configured, whereas every order-mutation route (`place`, `modify`, `cancel`, and ADR 7 broker probe) strictly uses the bound static-IP transport.
- Every `order` entry written to the signed record (ADR 5) records the exact `source_ip` bound on the socket.

### 2. Self-Hosted Provisioning and Adoption Commands

1. **`geometer-markets address create --gcp --project <project-id>`:**
   - Uses the trader's own authenticated `gcloud` CLI against their own Google Cloud project (never Geometer's infrastructure).
   - Provisions in region `asia-south1` (Mumbai, close to NSE/BSE broker gateways):
     - A dual-stack VPC subnet supporting external IPv6.
     - A **reserved static external IPv6 address** (so recreating or upgrading the VM preserves the registered IP without burning a weekly broker IP change).
     - A minimal compute VM sized for the guard.
     - Firewall rules permitting **no public ingress** to the guard port (`7878`); SSH management and `geometer-markets connect` port-forwarding are permitted strictly through GCP Identity-Aware Proxy (IAP).
     - Automated installation of `geometer-markets guard` as a hardened `systemd` service under a dedicated non-root user.
   - Prints the reserved static IP address and instructions for registering it in the broker's developer console.
   - AWS provisioning (`--aws`) is deferred to Phase 3b (tracked in `Deferred.md`).
2. **`geometer-markets address use <ip>`:**
   - Adopts an existing static IPv6 (or IPv4) address already assigned to any Linux server or VM.
   - Validates that `<ip>` is a valid global unicast address currently bound on a local interface (`net.InterfaceAddrs()`) before persisting it.

### 3. Weekly Change Rule (Monday–Sunday IST)

Indian exchanges permit at most one static IP change per calendar week. To prevent traders from accidentally locking themselves out of live API trading:

- Every configured static address activation or change is stored in SQLite (`address_history`) with its IST timestamp and ISO calendar week (`YYYY-Www`, where weeks run **Monday 00:00:00 IST through Sunday 23:59:59 IST**), and recorded as an `address_change` entry in the signed chain.
- Before any change to an already-active address, the CLI displays a warning stating the current address, the new address, and the weekly exchange restriction.
- If a change has already been recorded in the current Monday–Sunday IST calendar week, `address create` / `address use` **refuses** the change by default.
- An explicit override flag, `--i-understand-the-broker-may-refuse`, permits proceeding (for example, if a user made a typo before ever registering the previous address with their broker); the override is recorded as `override_used: true` in the signed `address_change` entry.

### 4. Per-Broker IPv4 Fallback

- Each broker's reference data file (`refdata/brokers/<broker>.json`, dated and sourced) declares `ipv6_supported: true | false` based on DNS `AAAA` records and Phase 3 live verification (e.g. `refdata/brokers/fyers.json` marks `ipv6_supported: false`).
- When setting up an account for a broker with `ipv6_supported: false` (or where ADR 7 proves the broker rejects IPv6), `address create` automatically provisions a reserved static **IPv4** address, explicitly informs the user of the cloud provider's IPv4 address cost and why IPv4 is required for that broker, and binds `"tcp4"` to that IPv4 address.

### 5. Verification (`geometer-markets address check`)

`address check` runs in two distinct stages:

1. **Egress check (Phase 2, safe anywhere):** Dials a configured IP-echo endpoint over the exact bound `http.Transport` and asserts that the remotely observed IP equals the configured static IP byte-for-byte, and confirms that attempting to dial from an unbound/wrong family fails closed.
2. **Broker acceptance probe (Phase 3, `--broker <account>`):** Executes the below-lower-circuit 1-unit ETF probe defined in ADR 7 to prove that the broker's order-placement gateway accepts the registered static IP.

### 6. Phase 6 Hosted Address Pool Boundary

For traders who prefer running bots on a home computer without managing a cloud VM, Phase 6 (separate paid add-on, gated on owner approval and legal answers L2/L3) introduces a hosted IPv6 egress pool in Mumbai:

- Implemented as a minimal Go HTTPS `CONNECT` proxy we own (no Squid / no GPLv2).
- Each subscriber authenticates with a per-user mutual-TLS (mTLS) client certificate and is pinned to a dedicated reserved `/128` IPv6 address bound via `net.Dialer.LocalAddr`.
- The proxy enforces a strict broker-domain allowlist from `refdata/brokers/*.json` and performs **no TLS termination or inspection**: Geometer never sees broker tokens, order payloads, or responses.
- Both self-hosted (`DirectDialer`) and Phase 6 hosted (`PoolDialer`) implement the same `adapters/egress` interface so the guard and broker adapters remain agnostic.

## Consequences

- Self-hosted setups have zero proxy overhead, zero GPL dependencies, and strict kernel-enforced source IP binding.
- Reserving the static IPv6 separately from the VM instance prevents accidental IP changes during OS upgrades or VM rebuilds.
- Recording the weekly change rule locally protects traders from inadvertently triggering broker/exchange rejections mid-week.

## Verification

- Phase 2 exit check (on a test VM in the `geometerlabs` GCP project): confirms `address create` provisions a reserved IPv6, echo check observes only that IPv6, forced IPv4/wrong-IP dial fails closed, rebuilding the VM retains the same IPv6, and a second change in the same IST calendar week is refused unless overridden.
- Unit tests cover IST Monday–Sunday week boundary calculations (including Sunday 23:59 IST -> Monday 00:00 IST transitions) and `net.Dialer.LocalAddr` bind failure handling.
