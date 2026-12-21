// Shared pure multi-step retail arbitrage arithmetic (partial-cancel bundle
// repricing and store-credit-funded reorder net realization deltas) used by
// both app/internal/seqcheck and explore/worlds so formulas never diverge.
//
// Architectural boundary: pure Go stdlib only. Zero floats.
package cart

// RepricePartialCancel computes the net-of-tax refund for cancelled items when
// an order originally quoted as origQuote is repriced with remaining items
// quoted as remQuote, plus the merchant's retained net realization.
func RepricePartialCancel(origQuote, remQuote Quote) (refundNetExclTax, retainedNet int64) {
	origItemNet := origQuote.GrossItemTotalMinor - origQuote.TotalDiscountMinor
	remItemNet := remQuote.GrossItemTotalMinor - remQuote.TotalDiscountMinor
	refundNetExclTax = origItemNet - remItemNet
	if refundNetExclTax < 0 {
		refundNetExclTax = 0
	}
	retainedNet = origQuote.NetRealizationMinor - refundNetExclTax
	return refundNetExclTax, retainedNet
}

// StoreCreditReorderNetDelta computes the economic net realization delta of a
// store-credit-funded reorder leg (along with the credit balance consumed):
//
//	netDelta = (reorderItemNet - creditIssued)
//	           + reorderQuote.ShippingChargedMinor
//	           - reorderQuote.ShippingSubsidyMinor
//	           - feeModel.EstimateFeeMinor(cashTopUp)
//	           - returnShipCostMinor
//
// where creditUsed = min(creditAvailable, reorderItemNet) and
// cashTopUp = max(0, reorderQuote.GrandTotalMinor - creditUsed).
func StoreCreditReorderNetDelta(
	reorderQuote Quote,
	creditIssued int64,
	creditAvailable int64,
	feeModel GatewayFeeModel,
	returnShipCostMinor int64,
) (netDelta, creditUsed int64) {
	reorderItemNet := reorderQuote.GrossItemTotalMinor - reorderQuote.TotalDiscountMinor
	creditUsed = creditAvailable
	if creditUsed > reorderItemNet {
		creditUsed = reorderItemNet
	}
	if creditUsed < 0 {
		creditUsed = 0
	}
	cashTopUp := reorderQuote.GrandTotalMinor - creditUsed
	if cashTopUp < 0 {
		cashTopUp = 0
	}
	reorderFee := feeModel.EstimateFeeMinor(cashTopUp)
	netDelta = (reorderItemNet - creditIssued) +
		reorderQuote.ShippingChargedMinor -
		reorderQuote.ShippingSubsidyMinor -
		reorderFee -
		returnShipCostMinor
	return netDelta, creditUsed
}
