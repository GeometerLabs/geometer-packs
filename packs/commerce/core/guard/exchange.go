// Pure deterministic SKU exchange evaluation enforcing committed return
// policies, replacement inventory availability, refund-vs-credit exclusivity,
// price-delta settlement classification, return-abuse checks, and human approvals.
package guard

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GeometerLabs/commerce/core/attest"
	"github.com/GeometerLabs/commerce/core/cart"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/claim"
)

// ExchangeSettlementKind classifies how the price difference between the
// original purchased line and the replacement SKU is settled.
type ExchangeSettlementKind string

const (
	ExchangeEvenSwap          ExchangeSettlementKind = "even_swap"
	ExchangeRefundDifference  ExchangeSettlementKind = "refund_difference"
	ExchangeCreditDifference  ExchangeSettlementKind = "credit_difference"
	ExchangeAdditionalPayment ExchangeSettlementKind = "additional_payment_required"
)

// ExchangeRequest bundles all inputs required for a deterministic exchange Guard decision.
type ExchangeRequest struct {
	OrderID                string
	SessionID              string
	Protocol               string
	AgentID                string
	OriginalSKU            string
	ReplacementSKU         string
	Quantity               int64
	OriginalLinePaidMinor  int64
	PriorRefundedMinor     int64
	PriorCreditedMinor     int64
	ReplacementProduct     *catalog.Product
	ReplacementActiveHolds int64
	PreferStoreCredit      bool
	ReasonCode             string
	DeliveredAt            time.Time
	Now                    time.Time
	CommittedPolicy        attest.PolicySnapshot
	KillState              KillState
	ClaimExists            bool
	ClaimState             claim.State
	BuyerProfile           *BuyerReturnProfile
	Approval               *BoundApproval
	RequestDigest          string // optional digest for BoundApproval.Verify; defaults to OrderID+":"+OriginalSKU+"->"+ReplacementSKU
}

// ExchangeOutcome reports the exact integer minor-unit pricing and settlement
// classification computed for an exchange request.
type ExchangeOutcome struct {
	SettlementKind        ExchangeSettlementKind `json:"settlement_kind,omitempty"`
	ReplacementTotalMinor int64                  `json:"replacement_total_minor"`
	DeltaMinor            int64                  `json:"delta_minor"`
	RefundOrCreditMinor   int64                  `json:"refund_or_credit_minor,omitempty"`
	AdditionalPayMinor    int64                  `json:"additional_pay_minor,omitempty"`
	AbuseFlags            []string               `json:"abuse_flags,omitempty"`
}

// EvaluateExchange runs all deterministic post-purchase exchange Guard checks
// and computes the exact price-delta ExchangeOutcome.
//
// When a bound human approval is required (due to abuse flags or
// RefundApprovalThresholdMinor), BoundApproval.Verify is checked against
// (pol.StoreID, req.SessionID, digest, req.OriginalLinePaidMinor, req.Now)
// where digest defaults to OrderID + ":" + OriginalSKU + "->" + ReplacementSKU.
func EvaluateExchange(pol Policy, req ExchangeRequest) (Decision, ExchangeOutcome) {
	var d Decision
	var out ExchangeOutcome

	// 1. Kill switch (checks both OriginalSKU and ReplacementSKU).
	skus := make([]string, 0, 2)
	if req.OriginalSKU != "" {
		skus = append(skus, req.OriginalSKU)
	}
	if req.ReplacementSKU != "" && req.ReplacementSKU != req.OriginalSKU {
		skus = append(skus, req.ReplacementSKU)
	}
	if blocked, reason := req.KillState.Blocks("exchange", req.Protocol, req.AgentID, skus, nil); blocked {
		return d.fail("kill_switch", RefusalKillSwitchEngaged, reason), out
	}
	d.pass("kill_switch")

	// 2. Placement claim / idempotency state.
	switch claim.Evaluate(req.ClaimExists, req.ClaimState) {
	case claim.DecisionOutcomeUnknownHold:
		return d.fail("claim_state", RefusalOutcomeUnknownHold, "prior exchange attempt is in OUTCOME_UNKNOWN"), out
	case claim.DecisionDuplicateInFlight, claim.DecisionReturnCached:
		return d.fail("claim_state", RefusalDuplicateRequest, "exchange already processed or in flight"), out
	}
	d.pass("claim_state")

	// 3. Basic quantity, paid amount, and refund/credit conflict checks.
	if req.Quantity <= 0 || req.OriginalLinePaidMinor <= 0 || req.PriorRefundedMinor < 0 || req.PriorCreditedMinor < 0 {
		return d.fail("exchange_input", RefusalReturnPolicyRefused, "exchange quantity and original line paid amount must be positive"), out
	}
	if req.PriorRefundedMinor > 0 || req.PriorCreditedMinor > 0 {
		return d.fail("exchange_settlement", RefusalRefundCreditConflict,
			"cannot exchange an order line that already has a refund or store credit applied"), out
	}
	d.pass("exchange_input")

	// 4. Committed PolicySnapshot check on OriginalSKU and delivery window.
	if slices.Contains(req.CommittedPolicy.NonReturnableSKUs, req.OriginalSKU) {
		return d.fail("return_policy", RefusalReturnPolicyRefused,
			fmt.Sprintf("sku %q is non-returnable under committed policy snapshot %s", req.OriginalSKU, req.CommittedPolicy.PolicySHA256)), out
	}
	daysSinceDelivery := -1
	if !req.DeliveredAt.IsZero() {
		daysSinceDelivery = int(req.Now.Sub(req.DeliveredAt).Hours() / 24)
		if daysSinceDelivery > req.CommittedPolicy.ReturnWindowDays {
			return d.fail("return_policy", RefusalReturnPolicyRefused,
				fmt.Sprintf("exchange requested %d days after delivery, exceeding committed %d-day policy snapshot %s",
					daysSinceDelivery, req.CommittedPolicy.ReturnWindowDays, req.CommittedPolicy.PolicySHA256)), out
		}
	}
	d.pass("return_policy")

	// 5. Replacement SKU eligibility and available inventory.
	if req.ReplacementProduct == nil {
		return d.fail("replacement_sku", RefusalSKUNotCheckoutEnabled,
			fmt.Sprintf("replacement sku %q not found", req.ReplacementSKU)), out
	}
	if req.ReplacementSKU != "" && req.ReplacementProduct.SKU != req.ReplacementSKU {
		return d.fail("replacement_sku", RefusalSKUNotCheckoutEnabled,
			fmt.Sprintf("replacement product sku %q does not match requested %q", req.ReplacementProduct.SKU, req.ReplacementSKU)), out
	}
	if !req.ReplacementProduct.EnableCheckout {
		return d.fail("replacement_sku", RefusalSKUNotCheckoutEnabled,
			fmt.Sprintf("replacement sku %q is not enabled for agentic checkout", req.ReplacementProduct.SKU)), out
	}
	if req.ReplacementProduct.UnitPriceMinor <= 0 {
		return d.fail("replacement_sku", RefusalLimitNotConfigured,
			fmt.Sprintf("replacement sku %q has non-positive unit price", req.ReplacementProduct.SKU)), out
	}
	if pol.Currency != "" && req.ReplacementProduct.Currency != "" && req.ReplacementProduct.Currency != pol.Currency {
		return d.fail("replacement_sku", RefusalReturnPolicyRefused,
			fmt.Sprintf("replacement sku %q currency %s does not match policy currency %s",
				req.ReplacementProduct.SKU, req.ReplacementProduct.Currency, pol.Currency)), out
	}
	if req.ReplacementActiveHolds < 0 {
		return d.fail("replacement_stock", RefusalExchangeOutOfStock,
			fmt.Sprintf("replacement sku %q has invalid negative active holds %d",
				req.ReplacementProduct.SKU, req.ReplacementActiveHolds)), out
	}
	available, ok := cart.SafeSubInt64(req.ReplacementProduct.StockAvailable, req.ReplacementActiveHolds)
	if !ok || req.ReplacementProduct.Availability == catalog.OutOfStock || available < req.Quantity {
		return d.fail("replacement_stock", RefusalExchangeOutOfStock,
			fmt.Sprintf("replacement sku %q has %d available units (stock %d, active holds %d), need %d",
				req.ReplacementProduct.SKU, available, req.ReplacementProduct.StockAvailable, req.ReplacementActiveHolds, req.Quantity)), out
	}
	d.pass("replacement_stock")

	// 6. Compute exact integer minor-unit replacement total and delta (matching core/cart tax math).
	gross, ok := cart.SafeMulInt64(req.ReplacementProduct.UnitPriceMinor, req.Quantity)
	if !ok {
		return d.fail("exchange_math", RefusalLimitNotConfigured, "replacement gross total overflow"), out
	}
	tax, ok := cart.MulDivBpsHalfUp(gross, req.ReplacementProduct.TaxRateBps)
	if !ok {
		return d.fail("exchange_math", RefusalLimitNotConfigured, "replacement tax calculation overflow"), out
	}
	replTotal, ok := cart.SafeAddInt64(gross, tax)
	if !ok {
		return d.fail("exchange_math", RefusalLimitNotConfigured, "replacement total overflow"), out
	}
	delta, ok := cart.SafeSubInt64(replTotal, req.OriginalLinePaidMinor)
	if !ok {
		return d.fail("exchange_math", RefusalLimitNotConfigured, "exchange price delta overflow"), out
	}
	out.ReplacementTotalMinor = replTotal
	out.DeltaMinor = delta

	switch {
	case out.DeltaMinor == 0:
		out.SettlementKind = ExchangeEvenSwap
	case out.DeltaMinor < 0:
		out.RefundOrCreditMinor = -out.DeltaMinor
		if req.PreferStoreCredit && pol.AllowStoreCredit {
			out.SettlementKind = ExchangeCreditDifference
		} else {
			out.SettlementKind = ExchangeRefundDifference
		}
	default: // out.DeltaMinor > 0
		out.SettlementKind = ExchangeAdditionalPayment
		out.AdditionalPayMinor = out.DeltaMinor
	}
	d.pass("exchange_math")

	// 7. Return-abuse evaluation (when BuyerProfile is supplied).
	var needsApproval bool
	var approvalReasons []string
	var abuseFlagged bool

	if req.BuyerProfile != nil {
		abuseRes := EvaluateReturnAbuse(
			pol,
			*req.BuyerProfile,
			out.RefundOrCreditMinor,
			daysSinceDelivery,
			req.CommittedPolicy.ReturnWindowDays,
			req.ReasonCode,
		)
		if abuseRes.Flagged {
			abuseFlagged = true
			out.AbuseFlags = abuseRes.Flags
			if abuseRes.Action == AbuseActionRefuse {
				return d.fail("return_abuse", RefusalReturnAbuseHold,
					fmt.Sprintf("exchange refused by abuse policy [%s]: %s", strings.Join(abuseRes.Flags, ","), abuseRes.Reason)), out
			}
			needsApproval = true
			approvalReasons = append(approvalReasons,
				fmt.Sprintf("return abuse flags [%s]: %s", strings.Join(abuseRes.Flags, ","), abuseRes.Reason))
		} else {
			d.pass("return_abuse")
		}
	}

	// 8. Additional payment required when replacement costs more than original line.
	// Fail closed with RefusalAdditionalPaymentRequired so the caller can issue a
	// bound payment link/quote for out.AdditionalPayMinor instead of giving away value.
	if out.DeltaMinor > 0 {
		return d.fail("exchange_payment", RefusalAdditionalPaymentRequired,
			fmt.Sprintf("replacement total %d exceeds original paid %d by %d minor units; additional payment required",
				out.ReplacementTotalMinor, req.OriginalLinePaidMinor, out.AdditionalPayMinor)), out
	}

	// 9. Human approval threshold check (against original line paid or refund delta).
	if pol.RefundApprovalThresholdMinor > 0 &&
		(req.OriginalLinePaidMinor > pol.RefundApprovalThresholdMinor || out.RefundOrCreditMinor > pol.RefundApprovalThresholdMinor) {
		needsApproval = true
		approvalReasons = append(approvalReasons,
			fmt.Sprintf("exchange value %d (refund delta %d) exceeds approval threshold %d",
				req.OriginalLinePaidMinor, out.RefundOrCreditMinor, pol.RefundApprovalThresholdMinor))
	}

	if needsApproval {
		digest := req.RequestDigest
		if digest == "" {
			digest = req.OrderID + ":" + req.OriginalSKU + "->" + req.ReplacementSKU
		}
		if req.Approval == nil {
			d.NeedsApproval = true
			return d.fail("human_approval", RefusalApprovalRequired, strings.Join(approvalReasons, "; ")), out
		}
		if err := req.Approval.Verify(pol.StoreID, req.SessionID, digest, req.OriginalLinePaidMinor, req.Now); err != nil {
			d.NeedsApproval = true
			return d.fail("human_approval", RefusalApprovalRequired,
				fmt.Sprintf("%s (%s)", err.Error(), strings.Join(approvalReasons, "; "))), out
		}
		if abuseFlagged {
			d.pass("return_abuse")
		}
		d.pass("human_approval")
	}

	d.Allowed = true
	return d, out
}
