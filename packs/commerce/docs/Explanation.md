# Geometer Commerce: Architectural Explanation

Geometer Commerce combines two tightly coupled capabilities in one self-hosted Go binary:
1. **Storefront Bridge (`adapters/protocols/{acp,ucp,ap2,mcp}`):** Translates an existing store's catalog, stock, and OMS (`ports.StorePort`) plus the merchant's own payment gateway (`ports.PaymentPort`) into ACP, UCP+AP2, and MCP.
2. **Deterministic Guard, Solver & Proof (`core/{catalog,cart,mandate,promo,guard,claim,attest}`):** Sits outside every AI agent and protocol handler. All money math runs in exact integer minor units (`core/money`) and base-10 decimals (`core/decimal`). Every state mutation acquires a durable SQLite placement claim before network I/O and appends a hash-chained, Ed25519-checkpointed entry verifiable completely offline by `commerce-verify`.
