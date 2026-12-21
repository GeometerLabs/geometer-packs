package guard

import (
	"math"
	"testing"
	"time"

	"github.com/GeometerLabs/commerce/core/attest"
	"github.com/GeometerLabs/commerce/core/cart"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/claim"
	"github.com/GeometerLabs/commerce/core/mandate"
	"github.com/GeometerLabs/commerce/core/money"
	"github.com/GeometerLabs/commerce/core/promo"
)

func basePolicy() Policy {
	return Policy{
		StoreID:                "store-d2c-01",
		Currency:               money.INR,
		MaxOrderNotionalMinor:  50000000, // ₹5,00,000
		ApprovalThresholdMinor: 10000000, // ₹1,00,000
		ReservationTTLSeconds:  300,
		MaxHoldsPerAgent:       3,
		AgenticStockPoolBps:    2000, // 20%
		MaxRequestsPerMinute:   60,
		MaxDiscountShareBps:    4000,
		RequireCostBasis:       true,
		RequireMandate:         true,
	}
}

func baseProducts() map[string]catalog.Product {
	return map[string]catalog.Product{
		"TEE-BLK-M": {
			SKU:            "TEE-BLK-M",
			Title:          "Cotton Tee",
			Category:       "apparel",
			Currency:       money.INR,
			UnitPriceMinor: 100000, // ₹1,000
			UnitCostMinor:  70000,  // ₹700
			CostConfigured: true,
			MinMarginMinor: 10000, // ₹100 min margin => floor ₹800
			TaxRateBps:     1200,  // 12% GST
			StockAvailable: 50,
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: true,
		},
		"RESTRICTED-1": {
			SKU:            "RESTRICTED-1",
			Title:          "Browse-Only Item",
			Currency:       money.INR,
			UnitPriceMinor: 50000,
			UnitCostMinor:  30000,
			CostConfigured: true,
			StockAvailable: 10,
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: false,
		},
	}
}

func TestGuardAllCheckFamilies(t *testing.T) {
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	pol := basePolicy()
	prods := baseProducts()
	fee := cart.GatewayFeeModel{Gateway: "razorpay", MDRBps: 200, GSTOnFeeBps: 1800}

	// 1. Happy path
	q, err := cart.ComputeQuote(money.INR, prods, []cart.LineRequest{{SKU: "TEE-BLK-M", Quantity: 1}}, nil, 0, nil, cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 5000}, fee)
	if err != nil {
		t.Fatalf("ComputeQuote: %v", err)
	}
	validMandate := &mandate.Mandate{
		MandateID:         "m-1",
		Scheme:            mandate.SchemeAP2VC,
		Issuer:            "did:web:wallet.example",
		Audience:          pol.StoreID,
		Currency:          money.INR,
		MaxAmountMinor:    q.GrandTotalMinor + 10000,
		NotBefore:         now.Add(-time.Minute),
		ExpiresAt:         now.Add(time.Hour),
		BoundCartSHA256:   q.CartSHA256,
		SignatureVerified: true,
	}
	req := CheckoutRequest{
		Action:    "checkout",
		Protocol:  "ucp",
		SessionID: "s-1",
		AgentID:   "agent-1",
		Now:       now,
		Products:  prods,
		Items:     []cart.LineRequest{{SKU: "TEE-BLK-M", Quantity: 1}},
		Shipping:  cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 5000},
		FeeModel:  fee,
		Mandate:   validMandate,
	}
	if d := EvaluateCheckout(pol, req); !d.Allowed {
		t.Fatalf("expected happy path allowed, got %s: %s", d.RefusalCode, d.Reason)
	}

	// 2. Kill switch
	reqKill := req
	reqKill.KillState = KillState{Rules: []KillRule{{Scope: ScopeGlobal, Mode: ModeHaltAll, Reason: "emergency stop"}}}
	if d := EvaluateCheckout(pol, reqKill); d.RefusalCode != RefusalKillSwitchEngaged {
		t.Fatalf("want kill_switch_engaged, got %s", d.RefusalCode)
	}

	// 3. Unconfigured policy
	if d := EvaluateCheckout(Policy{}, req); d.RefusalCode != RefusalLimitNotConfigured {
		t.Fatalf("want limit_not_configured, got %s", d.RefusalCode)
	}

	// 4. Browse-only SKU
	reqBrowse := req
	reqBrowse.Items = []cart.LineRequest{{SKU: "RESTRICTED-1", Quantity: 1}}
	if d := EvaluateCheckout(pol, reqBrowse); d.RefusalCode != RefusalSKUNotCheckoutEnabled {
		t.Fatalf("want sku_not_checkout_enabled, got %s", d.RefusalCode)
	}

	// 5. Promo stack below margin floor
	reqFloor := req
	reqFloor.Promos = []promo.Rule{
		{ID: "WELCOME20", Kind: promo.KindPercentOff, PercentBps: 2000, Stackable: true},
		{ID: "FREESHIP", Kind: promo.KindFreeShipping, Stackable: true},
	}
	reqFloor.Shipping = cart.ShippingSpec{ChargedMinor: 8000, CostMinor: 8000}
	if d := EvaluateCheckout(pol, reqFloor); d.RefusalCode != RefusalBelowMarginFloor {
		t.Fatalf("want below_margin_floor, got %s (%s)", d.RefusalCode, d.Reason)
	}

	// 6. Mandate exceeded
	reqOver := req
	mLow := *validMandate
	mLow.MaxAmountMinor = q.GrandTotalMinor - 1
	reqOver.Mandate = &mLow
	if d := EvaluateCheckout(pol, reqOver); d.RefusalCode != RefusalMandateExceeded {
		t.Fatalf("want mandate_exceeded, got %s", d.RefusalCode)
	}

	// 7. Post-mandate cart swap
	reqSwap := req
	reqSwap.Items = []cart.LineRequest{{SKU: "TEE-BLK-M", Quantity: 2}}
	if d := EvaluateCheckout(pol, reqSwap); d.RefusalCode != RefusalMandateInvalid {
		t.Fatalf("want mandate_invalid on cart swap, got %s", d.RefusalCode)
	}

	// 8. OUTCOME_UNKNOWN hold
	reqUnknown := req
	reqUnknown.ClaimExists = true
	reqUnknown.ClaimState = claim.StateOutcomeUnknown
	if d := EvaluateCheckout(pol, reqUnknown); d.RefusalCode != RefusalOutcomeUnknownHold {
		t.Fatalf("want outcome_unknown_hold, got %s", d.RefusalCode)
	}

	// 9. Inventory pool cap (50 stock * 20% = 10 max agentic holds)
	reqHoard := req
	reqHoard.SKUActiveHolds = map[string]int64{"TEE-BLK-M": 10}
	if d := EvaluateCheckout(pol, reqHoard); d.RefusalCode != RefusalReservationCapExceeded {
		t.Fatalf("want reservation_cap_exceeded, got %s", d.RefusalCode)
	}

	// 10. Return policy evaluated against committed PolicySnapshot (7 days), refused at day 12
	snap := attest.PolicySnapshot{ReturnWindowDays: 7, NonReturnableSKUs: []string{"FINAL-SALE"}}
	snap.PolicySHA256 = snap.Digest().String()
	retDec := EvaluateReturn(pol, ReturnRequest{
		OrderID:              "ORD-1",
		SKU:                  "TEE-BLK-M",
		Protocol:             "ucp",
		AgentID:              "agent-1",
		RequestedRefundMinor: 100000,
		OriginalTotalMinor:   100000,
		DeliveredAt:          now.Add(-12 * 24 * time.Hour),
		Now:                  now,
		CommittedPolicy:      snap,
	})
	if retDec.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("want return_policy_refused, got %s", retDec.RefusalCode)
	}
}

func TestDuplicateSKUCartMergePreventsCapAndStockBypass(t *testing.T) {
	pol := basePolicy()
	pol.RequireMandate = false
	pol.AgenticStockPoolBps = 10000
	prods := baseProducts()
	p := prods["TEE-BLK-M"]
	p.MaxUnitsPerOrder = 1
	p.StockAvailable = 1
	prods["TEE-BLK-M"] = p

	// Duplicate SKU lines: 1 + 1 = 2 must be merged BEFORE MaxUnitsPerOrder=1 check.
	d := EvaluateCheckout(pol, CheckoutRequest{
		Action:    "checkout",
		Protocol:  "acp",
		SessionID: "s-dup-1",
		AgentID:   "a1",
		Now:       time.Now().UTC(),
		Products:  prods,
		Items: []cart.LineRequest{
			{SKU: "TEE-BLK-M", Quantity: 1},
			{SKU: "TEE-BLK-M", Quantity: 1},
		},
	})
	if d.Allowed || d.RefusalCode != RefusalOrderNotionalCap {
		t.Fatalf("expected order_notional_cap refusal on duplicate SKU exceeding MaxUnitsPerOrder=1, got %+v", d)
	}

	// Without MaxUnitsPerOrder, StockAvailable=1 must still reject merged quantity=2.
	p.MaxUnitsPerOrder = 0
	prods["TEE-BLK-M"] = p
	d2 := EvaluateCheckout(pol, CheckoutRequest{
		Action:    "checkout",
		Protocol:  "acp",
		SessionID: "s-dup-2",
		AgentID:   "a1",
		Now:       time.Now().UTC(),
		Products:  prods,
		Items: []cart.LineRequest{
			{SKU: "TEE-BLK-M", Quantity: 1},
			{SKU: "TEE-BLK-M", Quantity: 1},
		},
	})
	if d2.Allowed || d2.RefusalCode != RefusalReservationCapExceeded {
		t.Fatalf("expected reservation_cap_exceeded refusal on duplicate SKU exceeding StockAvailable=1, got %+v", d2)
	}
}

func TestUnknownKillModeAndReturnOverflowFailClosed(t *testing.T) {
	ks := KillState{Rules: []KillRule{{Scope: ScopeGlobal, Mode: KillMode("corrupt_mode"), Reason: "unknown"}}}
	if blocked, _ := ks.Blocks("browse", "acp", "a1", nil, nil); !blocked {
		t.Fatal("expected unknown non-empty KillMode to fail closed")
	}

	pol := basePolicy()
	d := EvaluateReturn(pol, ReturnRequest{
		OrderID:              "ORD-1",
		SKU:                  "TEE-BLK-M",
		RequestedRefundMinor: 100,
		PriorRefundedMinor:   math.MaxInt64,
		OriginalTotalMinor:   100000,
		Now:                  time.Now().UTC(),
	})
	if d.Allowed || d.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("expected overflow in refund total to fail closed, got %+v", d)
	}
}
