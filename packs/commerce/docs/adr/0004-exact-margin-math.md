# ADR 0004: Exact Minor-Unit Realization and Margin-Floor Math

- **Status:** Accepted (6 December 2026)
- **Decision:** All money math uses integer minor units (`core/money`) and exact base-10 decimals (`core/decimal`) — never IEEE-754 floats. Net realization is computed as:
  `NetRealization = GrossItemTotal - TotalDiscounts + ShippingCollected - ShippingSubsidy - EstimatedGatewayFee`
  and checked against `sum(UnitCost_i * Qty_i + MinMargin_i)`. When `require_cost_basis` is true (default), missing SKU cost data fails closed with `limit_not_configured`.
