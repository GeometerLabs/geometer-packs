package guard

import (
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/commerce/core/attest"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/claim"
	"github.com/GeometerLabs/commerce/core/money"
)

func TestEvaluateExchangeScenarios(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	pol := basePolicy()
	pol.AllowStoreCredit = true
	pol.Abuse = AbusePolicy{
		MaxReturnRateBps:      3500,
		MinOrdersForRateCheck: 3,
		Action:                AbuseActionRequireApproval,
	}

	snap := attest.PolicySnapshot{ReturnWindowDays: 14, NonReturnableSKUs: []string{"FINAL-SALE"}}
	snap.PolicySHA256 = snap.Digest().String()

	samePrice := catalog.Product{
		SKU:            "TEE-BLK-L",
		Title:          "Cotton Tee Large",
		Currency:       money.INR,
		UnitPriceMinor: 100000, // ₹1,000 + 12% GST = ₹1,120 (112000)
		TaxRateBps:     1200,
		StockAvailable: 10,
		Availability:   catalog.InStock,
		EnableCheckout: true,
	}
	cheaper := catalog.Product{
		SKU:            "TEE-WHT-M",
		Title:          "Basic Tee",
		Currency:       money.INR,
		UnitPriceMinor: 80000, // ₹800 + 12% GST = ₹896 (89600)
		TaxRateBps:     1200,
		StockAvailable: 5,
		Availability:   catalog.InStock,
		EnableCheckout: true,
	}
	pricier := catalog.Product{
		SKU:            "HOODIE-BLK-L",
		Title:          "Heavy Hoodie",
		Currency:       money.INR,
		UnitPriceMinor: 150000, // ₹1,500 + 12% GST = ₹1,680 (168000)
		TaxRateBps:     1200,
		StockAvailable: 5,
		Availability:   catalog.InStock,
		EnableCheckout: true,
	}

	baseReq := ExchangeRequest{
		OrderID:               "ORD-900",
		SessionID:             "sess-900",
		Protocol:              "ucp",
		AgentID:               "agent-1",
		OriginalSKU:           "TEE-BLK-M",
		ReplacementSKU:        "TEE-BLK-L",
		Quantity:              1,
		OriginalLinePaidMinor: 112000,
		ReplacementProduct:    &samePrice,
		DeliveredAt:           now.Add(-4 * 24 * time.Hour),
		Now:                   now,
		CommittedPolicy:       snap,
	}

	// 1. Even swap
	d, out := EvaluateExchange(pol, baseReq)
	if !d.Allowed {
		t.Fatalf("expected even swap allowed, got %s: %s", d.RefusalCode, d.Reason)
	}
	if out.SettlementKind != ExchangeEvenSwap || out.DeltaMinor != 0 || out.ReplacementTotalMinor != 112000 {
		t.Fatalf("unexpected even swap outcome: %+v", out)
	}

	// 2. Cheaper replacement -> refund difference
	reqCheap := baseReq
	reqCheap.ReplacementSKU = cheaper.SKU
	reqCheap.ReplacementProduct = &cheaper
	d, out = EvaluateExchange(pol, reqCheap)
	if !d.Allowed {
		t.Fatalf("expected cheaper exchange allowed, got %s: %s", d.RefusalCode, d.Reason)
	}
	if out.SettlementKind != ExchangeRefundDifference || out.DeltaMinor != -22400 || out.RefundOrCreditMinor != 22400 {
		t.Fatalf("unexpected refund difference outcome: %+v", out)
	}

	// 3. Cheaper replacement with PreferStoreCredit=true & AllowStoreCredit=true -> credit difference
	reqCredit := reqCheap
	reqCredit.PreferStoreCredit = true
	d, out = EvaluateExchange(pol, reqCredit)
	if !d.Allowed || out.SettlementKind != ExchangeCreditDifference || out.RefundOrCreditMinor != 22400 {
		t.Fatalf("expected credit difference, got allowed=%v out=%+v", d.Allowed, out)
	}

	// 4. More expensive replacement -> RefusalAdditionalPaymentRequired with exact AdditionalPayMinor
	reqPricier := baseReq
	reqPricier.ReplacementSKU = pricier.SKU
	reqPricier.ReplacementProduct = &pricier
	d, out = EvaluateExchange(pol, reqPricier)
	if d.Allowed || d.RefusalCode != RefusalAdditionalPaymentRequired {
		t.Fatalf("want additional_payment_required, got allowed=%v code=%s", d.Allowed, d.RefusalCode)
	}
	if out.SettlementKind != ExchangeAdditionalPayment || out.DeltaMinor != 56000 || out.AdditionalPayMinor != 56000 {
		t.Fatalf("unexpected additional payment outcome: %+v", out)
	}

	// 5. Out of stock due to active holds (stock 10, holds 9, want qty 2)
	reqOOS := baseReq
	reqOOS.Quantity = 2
	reqOOS.OriginalLinePaidMinor = 224000
	reqOOS.ReplacementActiveHolds = 9
	if d, _ := EvaluateExchange(pol, reqOOS); d.RefusalCode != RefusalExchangeOutOfStock {
		t.Fatalf("want exchange_out_of_stock, got %s", d.RefusalCode)
	}

	// 6. Prior refund or prior credit conflict
	reqPriorRef := baseReq
	reqPriorRef.PriorRefundedMinor = 10000
	if d, _ := EvaluateExchange(pol, reqPriorRef); d.RefusalCode != RefusalRefundCreditConflict {
		t.Fatalf("want refund_credit_conflict on prior refund, got %s", d.RefusalCode)
	}
	reqPriorCred := baseReq
	reqPriorCred.PriorCreditedMinor = 10000
	if d, _ := EvaluateExchange(pol, reqPriorCred); d.RefusalCode != RefusalRefundCreditConflict {
		t.Fatalf("want refund_credit_conflict on prior credit, got %s", d.RefusalCode)
	}

	// 7. Kill switch on ReplacementSKU
	reqKill := baseReq
	reqKill.KillState = KillState{Rules: []KillRule{{Scope: ScopeSKU, Target: "TEE-BLK-L", Mode: ModeHaltAll, Reason: "recalled batch"}}}
	if d, _ := EvaluateExchange(pol, reqKill); d.RefusalCode != RefusalKillSwitchEngaged {
		t.Fatalf("want kill_switch_engaged on replacement SKU, got %s", d.RefusalCode)
	}

	// 8. Claim OUTCOME_UNKNOWN hold
	reqUnknown := baseReq
	reqUnknown.ClaimExists = true
	reqUnknown.ClaimState = claim.StateOutcomeUnknown
	if d, _ := EvaluateExchange(pol, reqUnknown); d.RefusalCode != RefusalOutcomeUnknownHold {
		t.Fatalf("want outcome_unknown_hold, got %s", d.RefusalCode)
	}

	// 9. Non-returnable original SKU and past return window
	reqFinal := baseReq
	reqFinal.OriginalSKU = "FINAL-SALE"
	if d, _ := EvaluateExchange(pol, reqFinal); d.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("want return_policy_refused on non-returnable SKU, got %s", d.RefusalCode)
	}
	reqLate := baseReq
	reqLate.DeliveredAt = now.Add(-20 * 24 * time.Hour)
	if d, _ := EvaluateExchange(pol, reqLate); d.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("want return_policy_refused past window, got %s", d.RefusalCode)
	}

	// 10. Abuse hold requiring human approval, then approved with BoundApproval
	reqAbuse := baseReq
	reqAbuse.BuyerProfile = &BuyerReturnProfile{
		BuyerID:            "buyer-ab",
		LinkedAccountCount: 2,
		DeliveredOrders90d: 5,
		ReturnedOrders90d:  2, // (2+1)/5 = 60% > 35%
	}
	d, out = EvaluateExchange(pol, reqAbuse)
	if d.Allowed || !d.NeedsApproval || d.RefusalCode != RefusalApprovalRequired {
		t.Fatalf("want approval_required for flagged exchange, got %+v", d)
	}
	if !slices.Contains(out.AbuseFlags, "high_return_rate") || !slices.Contains(out.AbuseFlags, "linked_multi_account") {
		t.Fatalf("expected abuse flags populated in outcome, got %v", out.AbuseFlags)
	}
	reqAbuse.Approval = &BoundApproval{
		ApprovalID:          "appr-ex-1",
		StoreID:             pol.StoreID,
		SessionID:           reqAbuse.SessionID,
		CartSHA256:          "ORD-900:TEE-BLK-M->TEE-BLK-L",
		NetRealizationMinor: reqAbuse.OriginalLinePaidMinor,
		Approver:            "ops@merchant",
		Channel:             "console",
		ExpiresAt:           now.Add(15 * time.Minute),
	}
	if d, _ = EvaluateExchange(pol, reqAbuse); !d.Allowed {
		t.Fatalf("expected approved exchange to succeed, got %s: %s", d.RefusalCode, d.Reason)
	}

	// 11. AbuseActionRefuse fails closed
	polRefuse := pol
	polRefuse.Abuse.Action = AbuseActionRefuse
	if d, _ := EvaluateExchange(polRefuse, reqAbuse); d.RefusalCode != RefusalReturnAbuseHold {
		t.Fatalf("want return_abuse_hold when Action=refuse, got %s", d.RefusalCode)
	}

	// 12. RefundApprovalThresholdMinor on exchange value
	polThresh := pol
	polThresh.RefundApprovalThresholdMinor = 100000
	d, _ = EvaluateExchange(polThresh, baseReq)
	if d.Allowed || !d.NeedsApproval || d.RefusalCode != RefusalApprovalRequired {
		t.Fatalf("want approval_required above RefundApprovalThresholdMinor, got %+v", d)
	}
}
