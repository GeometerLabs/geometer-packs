# Indian B2B Wholesale Distributor Example

Demonstrates a B2B hardware/apparel distributor workflow:
- Dealer agent quotes 200 units across B2B quantity slabs with GSTIN validation (`core/cart/b2b.go`).
- Cart exceeds ₹1,00,000 approval threshold -> Guard returns `approval_required` with a bound `cart_sha256`.
- Sales manager approves exact cart digest once via webhook/console.
- Order commits via `StorePort` + `PaymentPort` and writes a signed receipt verifiable offline via `commerce-verify`.
