# ADR 0001: One binary, four doors, non-custodial sidecar

- **Status:** Accepted (6 December 2026)
- **Decision:** `geometer-commerce` runs as a single self-hosted Go binary beside the merchant's store. Public agent traffic reaches only the reverse-proxied storefront routes (`/acp/v1/...`, `/.well-known/ucp`, `/ucp/v1/...`, `/mcp`). Admin routes, Guard limit mutations, kill switches, approval actions, and the embedded operator console bind strictly to `127.0.0.1` and require a locally generated operator session token.
- **Consequences:** Merchants remain Merchant of Record with their own Stripe/Razorpay/Cashfree/PayU credentials. Geometer never touches funds or pools buyer data across stores.
