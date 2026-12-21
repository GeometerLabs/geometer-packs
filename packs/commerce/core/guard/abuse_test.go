package guard

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/commerce/core/attest"
)

func TestHashIdentityToken(t *testing.T) {
	// Phone normalization: keeps digits only.
	p1 := HashIdentityToken("phone", "+91 (987) 654-3210")
	p2 := HashIdentityToken("PHONE", "919876543210")
	if p1 == "" || len(p1) != 64 {
		t.Fatalf("expected 64-char hex hash, got %q", p1)
	}
	if p1 != p2 {
		t.Fatalf("phone normalization mismatch: %s != %s", p1, p2)
	}
	if HashIdentityToken("phone", "++ () ---") != "" {
		t.Fatalf("expected empty hash for digitless phone")
	}

	// Email normalization: trims and lowercases.
	e1 := HashIdentityToken("email", "  Alice.Smith@Example.COM \t")
	e2 := HashIdentityToken("email", "alice.smith@example.com")
	if e1 == "" || e1 != e2 {
		t.Fatalf("email normalization mismatch: %s != %s", e1, e2)
	}
	if HashIdentityToken("email", "   ") != "" {
		t.Fatalf("expected empty hash for blank email")
	}

	// Address normalization: trims, lowercases, collapses whitespace/punctuation.
	a1 := HashIdentityToken("address", " 123 Main St., Apt. #4B,  Mumbai! ")
	a2 := HashIdentityToken("address", "123  main st  apt 4b mumbai")
	if a1 == "" || a1 != a2 {
		t.Fatalf("address normalization mismatch: %s != %s", a1, a2)
	}
	if HashIdentityToken("address", "... --- !!!") != "" {
		t.Fatalf("expected empty hash for punctuation-only address")
	}

	// Payment normalization: trims and lowercases.
	pay1 := HashIdentityToken("payment", "  VISA-FP-4242 ")
	pay2 := HashIdentityToken("payment", "visa-fp-4242")
	if pay1 == "" || pay1 != pay2 {
		t.Fatalf("payment normalization mismatch: %s != %s", pay1, pay2)
	}

	// Domain separation across kinds for identical raw strings.
	if HashIdentityToken("email", "12345") == HashIdentityToken("phone", "12345") {
		t.Fatalf("different identity kinds must not collide")
	}
	if HashIdentityToken("", "alice@example.com") != "" {
		t.Fatalf("empty kind must return empty hash")
	}
}

func TestEvaluateReturnAbuseAllSignals(t *testing.T) {
	pol := basePolicy()
	pol.MaxRefundsPerBuyer30d = 3
	pol.Abuse = AbusePolicy{
		MaxReturnRateBps:          3500, // 35%
		MinOrdersForRateCheck:     3,
		MaxRefundNotional30dMinor: 250000,
		MaxLifetimeReturnCount:    10,
		MaxINRClaims90d:           2,
		MaxConditionFlags180d:     1,
		LateWindowDaysThreshold:   2,
		MaxLateWindowReturns180d:  2,
	}

	// Clean buyer: not flagged.
	clean := BuyerReturnProfile{
		BuyerID:                 "buyer-clean",
		LinkedAccountCount:      1,
		DeliveredOrders90d:      10,
		ReturnedOrders90d:       2, // (2+1)/10 = 30% <= 35%
		RefundsCount30d:         1,
		RefundsNotional30dMinor: 50000,
		LifetimeReturnCount:     3,
		INRClaims90d:            0,
		ConditionFlags180d:      0,
		LateWindowReturns180d:   1,
	}
	if res := EvaluateReturnAbuse(pol, clean, 100000, 3, 14, "size_fit"); res.Flagged {
		t.Fatalf("expected clean buyer unflagged, got flags=%v reason=%s", res.Flags, res.Reason)
	}

	// Brand-new buyer with 1 delivered order must NOT trigger high_return_rate when MinOrdersForRateCheck=3.
	newBuyer := BuyerReturnProfile{
		BuyerID:            "buyer-new",
		DeliveredOrders90d: 1,
		ReturnedOrders90d:  0,
	}
	if res := EvaluateReturnAbuse(pol, newBuyer, 50000, 2, 14, "size_fit"); res.Flagged {
		t.Fatalf("expected new buyer protected by MinOrdersForRateCheck, got flags=%v", res.Flags)
	}

	// Trigger every single abuse signal deterministically.
	abusive := BuyerReturnProfile{
		BuyerID:                 "buyer-abuse",
		LinkedAccountCount:      3,
		DeliveredOrders90d:      10,
		ReturnedOrders90d:       3,      // (3+1)/10 = 40% > 35%
		RefundsCount30d:         3,      // >= 3
		RefundsNotional30dMinor: 200000, // + 100000 = 300000 > 250000
		LifetimeReturnCount:     10,     // >= 10
		INRClaims90d:            2,      // + 1 (item_not_received) = 3 > 2
		ConditionFlags180d:      2,      // > 1
		LateWindowReturns180d:   2,      // + 1 (day 13 of 14, within last 2 days) = 3 > 2
	}
	res := EvaluateReturnAbuse(pol, abusive, 100000, 13, 14, "item_not_received")
	if !res.Flagged {
		t.Fatalf("expected abusive buyer to be flagged")
	}
	if res.Action != AbuseActionRequireApproval {
		t.Fatalf("expected default action require_approval, got %q", res.Action)
	}
	wantFlags := []string{
		"high_return_rate",
		"refund_velocity_30d",
		"refund_notional_30d",
		"lifetime_return_cap",
		"inr_claim_pattern",
		"condition_wardrobing_flags",
		"late_window_pattern",
		"linked_multi_account",
	}
	if !slices.Equal(res.Flags, wantFlags) {
		t.Fatalf("flags mismatch:\n got: %v\nwant: %v", res.Flags, wantFlags)
	}

	// Verify current damaged_or_worn reason pushes ConditionFlags180d over cap.
	wardrober := BuyerReturnProfile{BuyerID: "buyer-w", ConditionFlags180d: 1}
	resW := EvaluateReturnAbuse(pol, wardrober, 10000, 2, 14, "damaged_or_worn")
	if !resW.Flagged || !slices.Contains(resW.Flags, "condition_wardrobing_flags") {
		t.Fatalf("expected condition_wardrobing_flags, got %+v", resW)
	}

	// Verify Action = AbuseActionRefuse propagates.
	polRefuse := pol
	polRefuse.Abuse.Action = AbuseActionRefuse
	resR := EvaluateReturnAbuse(polRefuse, wardrober, 10000, 2, 14, "damaged_or_worn")
	if !resR.Flagged || resR.Action != AbuseActionRefuse {
		t.Fatalf("expected AbuseActionRefuse, got %+v", resR)
	}
}

func TestEvaluateReturnSettlementAbuseAndApproval(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	pol := basePolicy()
	pol.AllowStoreCredit = true
	pol.RefundApprovalThresholdMinor = 150000
	pol.Abuse = AbusePolicy{
		MaxReturnRateBps:      3500,
		MinOrdersForRateCheck: 3,
		Action:                AbuseActionRequireApproval,
	}

	snap := attest.PolicySnapshot{ReturnWindowDays: 14, NonReturnableSKUs: []string{"FINAL-SALE"}}
	snap.PolicySHA256 = snap.Digest().String()

	baseReq := ReturnRequest{
		OrderID:              "ORD-500",
		SessionID:            "sess-500",
		SKU:                  "TEE-BLK-M",
		Protocol:             "ucp",
		AgentID:              "agent-1",
		RequestedRefundMinor: 100000,
		OriginalTotalMinor:   200000,
		DeliveredAt:          now.Add(-3 * 24 * time.Hour),
		Now:                  now,
		CommittedPolicy:      snap,
	}

	// 1. Refund vs store credit exclusivity (prior refund -> store credit conflict).
	reqConflict1 := baseReq
	reqConflict1.SettlementMethod = "store_credit"
	reqConflict1.PriorRefundedMinor = 50000
	if d := EvaluateReturn(pol, reqConflict1); d.RefusalCode != RefusalRefundCreditConflict {
		t.Fatalf("want refund_credit_conflict, got %s (%s)", d.RefusalCode, d.Reason)
	}

	// 2. Prior store credit -> cash refund conflict.
	reqConflict2 := baseReq
	reqConflict2.SettlementMethod = "refund"
	reqConflict2.PriorCreditedMinor = 50000
	if d := EvaluateReturn(pol, reqConflict2); d.RefusalCode != RefusalRefundCreditConflict {
		t.Fatalf("want refund_credit_conflict, got %s (%s)", d.RefusalCode, d.Reason)
	}

	// 3. Store credit disallowed when AllowStoreCredit=false.
	polNoCredit := pol
	polNoCredit.AllowStoreCredit = false
	reqCredit := baseReq
	reqCredit.SettlementMethod = "store_credit"
	if d := EvaluateReturn(polNoCredit, reqCredit); d.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("want return_policy_refused when store credit disabled, got %s", d.RefusalCode)
	}
	// Allowed when AllowStoreCredit=true.
	if d := EvaluateReturn(pol, reqCredit); !d.Allowed {
		t.Fatalf("expected store credit allowed, got %s: %s", d.RefusalCode, d.Reason)
	}

	// 4. Cumulative refund cap: prior 150000 + requested 100000 > original 200000.
	reqCap := baseReq
	reqCap.PriorRefundedMinor = 150000
	if d := EvaluateReturn(pol, reqCap); d.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("want return_policy_refused on cumulative cap breach, got %s", d.RefusalCode)
	}

	// 5. Abuse hold with AbuseActionRequireApproval requires valid BoundApproval.
	reqAbuse := baseReq
	reqAbuse.BuyerProfile = &BuyerReturnProfile{
		BuyerID:            "buyer-high",
		DeliveredOrders90d: 4,
		ReturnedOrders90d:  2, // (2+1)/4 = 75% > 35%
	}
	dAbuse := EvaluateReturn(pol, reqAbuse)
	if dAbuse.Allowed || !dAbuse.NeedsApproval || dAbuse.RefusalCode != RefusalApprovalRequired {
		t.Fatalf("expected approval_required with NeedsApproval=true, got %+v", dAbuse)
	}
	if !strings.Contains(dAbuse.Reason, "high_return_rate") {
		t.Fatalf("expected abuse flag in reason, got %q", dAbuse.Reason)
	}

	// Provide valid BoundApproval using default digest (OrderID + ":" + SKU).
	reqAbuseApproved := reqAbuse
	reqAbuseApproved.Approval = &BoundApproval{
		ApprovalID:          "appr-ret-1",
		StoreID:             pol.StoreID,
		SessionID:           reqAbuse.SessionID,
		CartSHA256:          "ORD-500:TEE-BLK-M",
		NetRealizationMinor: reqAbuse.RequestedRefundMinor,
		Approver:            "ops@merchant",
		Channel:             "console",
		ExpiresAt:           now.Add(10 * time.Minute),
	}
	if d := EvaluateReturn(pol, reqAbuseApproved); !d.Allowed {
		t.Fatalf("expected approved flagged return to succeed, got %s: %s", d.RefusalCode, d.Reason)
	}

	// 6. AbuseActionRefuse fails closed even with BoundApproval present.
	polHardRefuse := pol
	polHardRefuse.Abuse.Action = AbuseActionRefuse
	if d := EvaluateReturn(polHardRefuse, reqAbuseApproved); d.RefusalCode != RefusalReturnAbuseHold {
		t.Fatalf("want return_abuse_hold when Action=refuse, got %s", d.RefusalCode)
	}

	// 7. RefundApprovalThresholdMinor gate (160000 > 150000).
	reqHigh := baseReq
	reqHigh.RequestedRefundMinor = 160000
	reqHigh.RequestDigest = "custom-digest-500"
	dHigh := EvaluateReturn(pol, reqHigh)
	if dHigh.Allowed || !dHigh.NeedsApproval || dHigh.RefusalCode != RefusalApprovalRequired {
		t.Fatalf("expected approval_required above refund threshold, got %+v", dHigh)
	}
	reqHigh.Approval = &BoundApproval{
		ApprovalID:          "appr-ret-2",
		StoreID:             pol.StoreID,
		SessionID:           reqHigh.SessionID,
		CartSHA256:          "custom-digest-500",
		NetRealizationMinor: 160000,
		Approver:            "ops@merchant",
		Channel:             "console",
		ExpiresAt:           now.Add(10 * time.Minute),
	}
	if d := EvaluateReturn(pol, reqHigh); !d.Allowed {
		t.Fatalf("expected high-value return with valid approval to pass, got %s: %s", d.RefusalCode, d.Reason)
	}

	// 8. Legacy MaxRefundsPerBuyer30d still enforced when BuyerProfile == nil.
	polVel := pol
	polVel.MaxRefundsPerBuyer30d = 2
	reqVel := baseReq
	reqVel.BuyerRefundsLast30d = 2
	if d := EvaluateReturn(polVel, reqVel); d.RefusalCode != RefusalReturnPolicyRefused {
		t.Fatalf("want return_policy_refused on legacy 30d refund cap, got %s", d.RefusalCode)
	}
}
