# ADR 0002: Canonical Storefront and Checkout IR

- **Status:** Accepted (6 December 2026)
- **Decision:** Northbound agent protocols (ACP, UCP/AP2, MCP) never call southbound store or payment adapters directly. Every request is parsed into typed `core/catalog` and `core/cart` structures, evaluated by `core/guard`, and executed through `ports.StorePort` and `ports.PaymentPort`.
- **Consequences:** Adding a new agent protocol or store backend requires zero changes to Guard invariants or attestation logic.
