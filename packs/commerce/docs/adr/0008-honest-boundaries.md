# ADR 0008: Honest Boundaries

- **Status:** Accepted (6 December 2026)
- **Decision:** Every CLI verification output, daily report, and dispute pack explicitly states what Geometer Commerce cannot verify or enforce:
  1. It cannot block orders placed directly on the merchant's legacy website bypassing the sidecar.
  2. It cannot compel an issuing bank or card network to rule in the merchant's favour on a chargeback.
  3. A valid Ed25519 signature proves the recorded checkout evidence was not altered after signing, not physical delivery unless a carrier POD digest is appended.
