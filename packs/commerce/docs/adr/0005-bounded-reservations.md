# ADR 0005: Bounded Inventory Reservations and Anti-Hoarding

- **Status:** Accepted (6 December 2026)
- **Decision:** Agentic sessions never decrement permanent OMS inventory on cart creation. Local SQLite reservations enforce a short TTL (default 300 s) plus two hard Guard ceilings:
  1. Per-agent/buyer concurrent active hold cap (default 3).
  2. Per-SKU agentic pool cap (percentage or unit cap) so comparison bots cannot lock 100% of scarce stock away from human storefront shoppers.
