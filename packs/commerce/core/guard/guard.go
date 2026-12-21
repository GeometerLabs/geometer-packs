// Main deterministic Checkout & Return Guard kernel enforcing all 13 check
// families and refusal codes from docs/product.md §3B.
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
	"github.com/GeometerLabs/commerce/core/mandate"
	"github.com/GeometerLabs/commerce/core/money"
	"github.com/GeometerLabs/commerce/core/promo"
)

// RefusalCode is a machine-readable deterministic Guard refusal code.
type RefusalCode string

const (
	RefusalNone                      RefusalCode = ""
	RefusalKillSwitchEngaged         RefusalCode = "kill_switch_engaged"
	RefusalLimitNotConfigured        RefusalCode = "limit_not_configured"
	RefusalSKUNotCheckoutEnabled     RefusalCode = "sku_not_checkout_enabled"
	RefusalMandateInvalid            RefusalCode = "mandate_invalid"
	RefusalMandateExceeded           RefusalCode = "mandate_exceeded"
	RefusalBelowMarginFloor          RefusalCode = "below_margin_floor"
	RefusalPromoStackForbidden       RefusalCode = "promo_stack_forbidden"
	RefusalReservationCapExceeded    RefusalCode = "reservation_cap_exceeded"
	RefusalOrderNotionalCap          RefusalCode = "order_notional_cap"
	RefusalRateLimited               RefusalCode = "rate_limited"
	RefusalCreditLimitExceeded       RefusalCode = "credit_limit_exceeded"
	RefusalBelowMOQ                  RefusalCode = "below_moq"
	RefusalApprovalRequired          RefusalCode = "approval_required"
	RefusalOutcomeUnknownHold        RefusalCode = "outcome_unknown_hold"
	RefusalDuplicateRequest          RefusalCode = "duplicate_request"
	RefusalReturnPolicyRefused       RefusalCode = "return_policy_refused"
	RefusalReturnAbuseHold           RefusalCode = "return_abuse_hold"
	RefusalExchangeOutOfStock        RefusalCode = "exchange_out_of_stock"
	RefusalRefundCreditConflict      RefusalCode = "refund_credit_conflict"
	RefusalAdditionalPaymentRequired RefusalCode = "additional_payment_required"
)

// Policy configures the merchant's deterministic Guard limits.
// Any required field left zero fails closed with limit_not_configured.
type Policy struct {
	StoreID                      string         `json:"store_id"`
	Currency                     money.Currency `json:"currency"`
	MaxOrderNotionalMinor        int64          `json:"max_order_notional_minor"`
	ApprovalThresholdMinor       int64          `json:"approval_threshold_minor"` // orders > threshold require bound approval
	ReservationTTLSeconds        int64          `json:"reservation_ttl_seconds"`
	MaxHoldsPerAgent             int            `json:"max_holds_per_agent"`
	AgenticStockPoolBps          int64          `json:"agentic_stock_pool_bps"` // e.g. 2000 = 20% of available stock
	AgenticStockPoolMaxUnit      int64          `json:"agentic_stock_pool_max_units,omitempty"`
	MaxRequestsPerMinute         int            `json:"max_requests_per_minute"`
	MaxDiscountShareBps          int64          `json:"max_discount_share_bps"`
	RequireCostBasis             bool           `json:"require_cost_basis"`
	RequireMandate               bool           `json:"require_mandate"`
	MaxRefundsPerBuyer30d        int            `json:"max_refunds_per_buyer_30d,omitempty"`
	RefundApprovalThresholdMinor int64          `json:"refund_approval_threshold_minor,omitempty"`
	AllowStoreCredit             bool           `json:"allow_store_credit,omitempty"`
	Abuse                        AbusePolicy    `json:"abuse,omitempty"`
}

// Validate checks that mandatory merchant limits are configured (fail-closed).
func (p Policy) Validate() error {
	if p.StoreID == "" {
		return fmt.Errorf("store_id not configured")
	}
	if _, err := money.MinorUnitScale(p.Currency); err != nil {
		return fmt.Errorf("currency not configured: %w", err)
	}
	if p.MaxOrderNotionalMinor <= 0 {
		return fmt.Errorf("max_order_notional_minor must be positive")
	}
	if p.ReservationTTLSeconds <= 0 {
		return fmt.Errorf("reservation_ttl_seconds must be positive")
	}
	if p.MaxHoldsPerAgent <= 0 {
		return fmt.Errorf("max_holds_per_agent must be positive")
	}
	if p.AgenticStockPoolBps <= 0 && p.AgenticStockPoolMaxUnit <= 0 {
		return fmt.Errorf("agentic_stock_pool_bps or agentic_stock_pool_max_units must be positive")
	}
	return nil
}

// AgenticPoolLimit computes the maximum total units agents may hold concurrently for a SKU.
func (p Policy) AgenticPoolLimit(totalStock int64) int64 {
	if totalStock <= 0 {
		return 0
	}
	limit := totalStock
	if p.AgenticStockPoolBps > 0 && p.AgenticStockPoolBps < cart.BpsDenominator {
		pct, ok := cart.MulDivBpsFloor(totalStock, p.AgenticStockPoolBps)
		if !ok {
			return 0
		}
		if pct < 1 && totalStock > 0 {
			pct = 1
		}
		if pct < limit {
			limit = pct
		}
	}
	if p.AgenticStockPoolMaxUnit > 0 && p.AgenticStockPoolMaxUnit < limit {
		limit = p.AgenticStockPoolMaxUnit
	}
	return limit
}

// CheckoutRequest bundles every input needed for a pure, deterministic Guard decision.
type CheckoutRequest struct {
	Action            string // "quote", "reserve", "checkout", "capture"
	Protocol          string // "acp", "ucp", "mcp"
	SessionID         string
	AgentID           string
	Now               time.Time
	Products          map[string]catalog.Product
	Items             []cart.LineRequest
	Promos            []promo.Rule
	Shipping          cart.ShippingSpec
	FeeModel          cart.GatewayFeeModel
	Mandate           *mandate.Mandate
	B2BAccount        *cart.B2BAccount
	Approval          *BoundApproval
	KillState         KillState
	ClaimExists       bool
	ClaimState        claim.State
	AgentActiveHolds  int
	SKUActiveHolds    map[string]int64
	AgentRecentReqCnt int
}

// Decision is the complete deterministic Guard output.
type Decision struct {
	Allowed       bool        `json:"allowed"`
	RefusalCode   RefusalCode `json:"refusal_code,omitempty"`
	Reason        string      `json:"reason,omitempty"`
	Quote         *cart.Quote `json:"quote,omitempty"`
	ChecksPassed  []string    `json:"checks_passed"`
	ChecksFailed  []string    `json:"checks_failed,omitempty"`
	NeedsApproval bool        `json:"needs_approval,omitempty"`
}

func (d *Decision) pass(name string) { d.ChecksPassed = append(d.ChecksPassed, name) }
func (d *Decision) fail(name string, code RefusalCode, reason string) Decision {
	d.Allowed = false
	d.RefusalCode = code
	d.Reason = reason
	d.ChecksFailed = append(d.ChecksFailed, name)
	return *d
}

// EvaluateCheckout runs all checkout-side Guard checks in deterministic order.
func EvaluateCheckout(pol Policy, req CheckoutRequest) Decision {
	var d Decision

	// 1. Kill switch
	skus := make([]string, 0, len(req.Items))
	for _, it := range req.Items {
		skus = append(skus, it.SKU)
	}
	promoIDs := make([]string, 0, len(req.Promos))
	for _, r := range req.Promos {
		promoIDs = append(promoIDs, r.ID)
	}
	if blocked, reason := req.KillState.Blocks(req.Action, req.Protocol, req.AgentID, skus, promoIDs); blocked {
		return d.fail("kill_switch", RefusalKillSwitchEngaged, reason)
	}
	d.pass("kill_switch")

	// 2. Configuration completeness (fail closed)
	if err := pol.Validate(); err != nil {
		return d.fail("config_limits", RefusalLimitNotConfigured, err.Error())
	}
	d.pass("config_limits")

	// 3. Placement claim / unknown outcome / duplicate execution
	switch claim.Evaluate(req.ClaimExists, req.ClaimState) {
	case claim.DecisionOutcomeUnknownHold:
		return d.fail("claim_state", RefusalOutcomeUnknownHold, "prior attempt is in OUTCOME_UNKNOWN; reconcile before retrying")
	case claim.DecisionDuplicateInFlight:
		return d.fail("claim_state", RefusalDuplicateRequest, "identical request is already in flight")
	case claim.DecisionReturnCached:
		return d.fail("claim_state", RefusalDuplicateRequest, "idempotency key already committed; return cached receipt")
	}
	d.pass("claim_state")

	// 4. Velocity / rate limit
	if pol.MaxRequestsPerMinute > 0 && req.AgentRecentReqCnt >= pol.MaxRequestsPerMinute {
		return d.fail("rate_limit", RefusalRateLimited, fmt.Sprintf("agent %s exceeded %d requests/min", req.AgentID, pol.MaxRequestsPerMinute))
	}
	d.pass("rate_limit")

	// 5. Canonicalize/merge duplicate SKUs and check SKU eligibility, MOQ, max units, and cost-basis presence.
	if len(req.Items) == 0 {
		return d.fail("sku_eligibility", RefusalSKUNotCheckoutEnabled, "cart is empty")
	}
	items, err := cart.CanonicalizeItems(req.Items)
	if err != nil {
		return d.fail("sku_eligibility", RefusalSKUNotCheckoutEnabled, err.Error())
	}
	skus = make([]string, 0, len(items))
	var categories []string
	for _, it := range items {
		skus = append(skus, it.SKU)
		p, ok := req.Products[it.SKU]
		if !ok {
			return d.fail("sku_eligibility", RefusalSKUNotCheckoutEnabled, fmt.Sprintf("unknown sku %q", it.SKU))
		}
		if !p.EnableCheckout {
			return d.fail("sku_eligibility", RefusalSKUNotCheckoutEnabled, fmt.Sprintf("sku %q is not enabled for agentic checkout", it.SKU))
		}
		if pol.RequireCostBasis && !p.CostConfigured {
			return d.fail("cost_basis", RefusalLimitNotConfigured, fmt.Sprintf("sku %q missing cost_basis while require_cost_basis=true", it.SKU))
		}
		if p.MOQ > 0 && it.Quantity < p.MOQ {
			return d.fail("moq", RefusalBelowMOQ, fmt.Sprintf("sku %q quantity %d below MOQ %d", it.SKU, it.Quantity, p.MOQ))
		}
		if p.MaxUnitsPerOrder > 0 && it.Quantity > p.MaxUnitsPerOrder {
			return d.fail("order_notional", RefusalOrderNotionalCap, fmt.Sprintf("sku %q quantity %d exceeds max_units_per_order %d", it.SKU, it.Quantity, p.MaxUnitsPerOrder))
		}
		if p.Category != "" && !slices.Contains(categories, p.Category) {
			categories = append(categories, p.Category)
		}
		if len(p.ExcludedPromos) > 0 {
			for _, prRule := range req.Promos {
				if slices.Contains(p.ExcludedPromos, prRule.ID) || (prRule.Code != "" && slices.Contains(p.ExcludedPromos, prRule.Code)) {
					return d.fail("promo_exclusion", RefusalPromoStackForbidden,
						fmt.Sprintf("promo %q is excluded for sku %q by category/taxonomy policy", prRule.ID, it.SKU))
				}
			}
		}
	}
	d.pass("sku_eligibility")

	// 6. Promo evaluation and non-stacking check
	pr := promo.Evaluate(req.Products, items, req.Promos, pol.MaxDiscountShareBps)
	if pr.StackForbidden {
		return d.fail("promo_stack", RefusalPromoStackForbidden, pr.ForbiddenReason)
	}
	d.pass("promo_stack")

	// 7. Compute exact minor-unit quote
	ship := req.Shipping
	if pr.ShippingWaived {
		ship.ChargedMinor = 0
	}
	q, err := cart.ComputeQuote(pol.Currency, req.Products, items, pr.LineDiscounts, pr.OrderDiscountMinor, pr.AppliedIDs, ship, req.FeeModel)
	if err != nil {
		return d.fail("quote_math", RefusalLimitNotConfigured, err.Error())
	}
	d.Quote = &q
	d.pass("quote_math")

	// 8. Margin floor check (ADR 0004)
	if q.NetMarginMinor < 0 {
		return d.fail("margin_floor", RefusalBelowMarginFloor,
			fmt.Sprintf("net realization %d is %d minor units below cost+margin floor %d", q.NetRealizationMinor, -q.NetMarginMinor, q.CostFloorTotalMinor))
	}
	d.pass("margin_floor")

	// 9. Order notional ceiling
	if q.GrandTotalMinor > pol.MaxOrderNotionalMinor {
		return d.fail("order_notional", RefusalOrderNotionalCap,
			fmt.Sprintf("order total %d exceeds max_order_notional_minor %d", q.GrandTotalMinor, pol.MaxOrderNotionalMinor))
	}
	d.pass("order_notional")

	// 10. Inventory-hold budget (ADR 0005) — checked for reserve/checkout/capture
	if req.Action == "reserve" || req.Action == "checkout" || req.Action == "capture" {
		if req.AgentActiveHolds >= pol.MaxHoldsPerAgent {
			return d.fail("reservation_cap", RefusalReservationCapExceeded,
				fmt.Sprintf("agent %s already holds %d/%d active reservations", req.AgentID, req.AgentActiveHolds, pol.MaxHoldsPerAgent))
		}
		for _, it := range items {
			p := req.Products[it.SKU]
			poolLimit := pol.AgenticPoolLimit(p.StockAvailable)
			currentlyHeld := req.SKUActiveHolds[it.SKU]
			heldPlusQty, ok := cart.SafeAddInt64(currentlyHeld, it.Quantity)
			if currentlyHeld < 0 || !ok || heldPlusQty > poolLimit || heldPlusQty > p.StockAvailable {
				return d.fail("reservation_cap", RefusalReservationCapExceeded,
					fmt.Sprintf("sku %q requested %d + held %d exceeds agentic pool limit %d (stock %d)",
						it.SKU, it.Quantity, currentlyHeld, poolLimit, p.StockAvailable))
			}
		}
		d.pass("reservation_cap")
	}

	// 11. B2B credit limit & overdue invoice hold
	if req.B2BAccount != nil {
		if req.B2BAccount.OverdueInvoiceCount > 0 {
			return d.fail("b2b_credit", RefusalCreditLimitExceeded,
				fmt.Sprintf("buyer %s has %d overdue invoices", req.B2BAccount.BuyerID, req.B2BAccount.OverdueInvoiceCount))
		}
		if q.GrandTotalMinor > req.B2BAccount.AvailableCreditMinor() {
			return d.fail("b2b_credit", RefusalCreditLimitExceeded,
				fmt.Sprintf("order total %d exceeds available credit %d", q.GrandTotalMinor, req.B2BAccount.AvailableCreditMinor()))
		}
		d.pass("b2b_credit")
	}

	// 12. Mandate / delegated payment token verification (ADR 0003)
	if pol.RequireMandate && (req.Action == "checkout" || req.Action == "capture") {
		if req.Mandate == nil {
			return d.fail("mandate", RefusalMandateInvalid, "mandate or delegated payment token is required")
		}
		mres := mandate.Verify(*req.Mandate, mandate.CheckContext{
			StoreID:         pol.StoreID,
			SessionID:       req.SessionID,
			Currency:        pol.Currency,
			GrandTotalMinor: q.GrandTotalMinor,
			CartSHA256:      q.CartSHA256,
			SKUs:            skus,
			Categories:      categories,
			Now:             req.Now,
		})
		if !mres.OK {
			code := RefusalMandateInvalid
			if mres.RefusalCode == "mandate_exceeded" {
				code = RefusalMandateExceeded
			}
			return d.fail("mandate", code, mres.Reason)
		}
		d.pass("mandate")
	}

	// 13. Bound one-shot human approval gate
	if pol.ApprovalThresholdMinor > 0 && q.GrandTotalMinor > pol.ApprovalThresholdMinor && (req.Action == "checkout" || req.Action == "capture") {
		if req.Approval == nil {
			d.NeedsApproval = true
			return d.fail("human_approval", RefusalApprovalRequired,
				fmt.Sprintf("order total %d exceeds approval threshold %d; bound approval required for cart %s",
					q.GrandTotalMinor, pol.ApprovalThresholdMinor, q.CartSHA256))
		}
		if err := req.Approval.Verify(pol.StoreID, req.SessionID, q.CartSHA256, q.NetRealizationMinor, req.Now); err != nil {
			d.NeedsApproval = true
			return d.fail("human_approval", RefusalApprovalRequired, err.Error())
		}
		d.pass("human_approval")
	}

	d.Allowed = true
	return d
}

// ReturnRequest bundles inputs to evaluate a post-purchase return/refund strictly
// against the PolicySnapshot committed at sale time (ADR 0007).
type ReturnRequest struct {
	OrderID              string
	SKU                  string
	Protocol             string
	AgentID              string
	RequestedRefundMinor int64
	OriginalTotalMinor   int64
	DeliveredAt          time.Time
	Now                  time.Time
	CommittedPolicy      attest.PolicySnapshot
	KillState            KillState
	ClaimExists          bool
	ClaimState           claim.State
	BuyerRefundsLast30d  int
	SettlementMethod     string              // "" or "refund" or "store_credit"
	PriorRefundedMinor   int64               // cumulative prior gateway refunds on this order
	PriorCreditedMinor   int64               // cumulative prior store credits issued on this order
	ReasonCode           string              // "defective", "size_fit", "item_not_received", "changed_mind", "damaged_or_worn", etc.
	BuyerProfile         *BuyerReturnProfile // optional linked-buyer return history for abuse evaluation
	Approval             *BoundApproval      // optional one-shot bound human approval
	SessionID            string              // used to verify BoundApproval when Approval != nil
	RequestDigest        string              // hex digest for BoundApproval.Verify; falls back to OrderID + ":" + SKU
}

// EvaluateReturn enforces kill switches, idempotency, refund-vs-store-credit
// exclusivity, cumulative refund caps, committed PolicySnapshot return window,
// non-returnable SKU flags, return-abuse detection, and refund approval gates.
func EvaluateReturn(pol Policy, req ReturnRequest) Decision {
	var d Decision

	if blocked, reason := req.KillState.Blocks("refund", req.Protocol, req.AgentID, []string{req.SKU}, nil); blocked {
		return d.fail("kill_switch", RefusalKillSwitchEngaged, reason)
	}
	d.pass("kill_switch")

	switch claim.Evaluate(req.ClaimExists, req.ClaimState) {
	case claim.DecisionOutcomeUnknownHold:
		return d.fail("claim_state", RefusalOutcomeUnknownHold, "prior refund attempt is in OUTCOME_UNKNOWN")
	case claim.DecisionDuplicateInFlight, claim.DecisionReturnCached:
		return d.fail("claim_state", RefusalDuplicateRequest, "refund already processed or in flight")
	}
	d.pass("claim_state")

	// Settlement exclusivity: refund OR store credit, never both on the same order.
	method := strings.ToLower(strings.TrimSpace(req.SettlementMethod))
	switch method {
	case "", "refund":
		if req.PriorCreditedMinor > 0 {
			return d.fail("return_settlement", RefusalRefundCreditConflict,
				"cannot issue cash refund on an order that already received store credit")
		}
	case "store_credit":
		if !pol.AllowStoreCredit {
			return d.fail("return_settlement", RefusalReturnPolicyRefused,
				"store credit settlement is not enabled by merchant policy")
		}
		if req.PriorRefundedMinor > 0 {
			return d.fail("return_settlement", RefusalRefundCreditConflict,
				"cannot issue store credit on an order that already received a cash refund")
		}
	default:
		return d.fail("return_settlement", RefusalReturnPolicyRefused,
			fmt.Sprintf("unsupported settlement method %q", req.SettlementMethod))
	}
	d.pass("return_settlement")

	priorTotal, ok1 := cart.SafeAddInt64(req.PriorRefundedMinor, req.PriorCreditedMinor)
	cumTotal, ok2 := cart.SafeAddInt64(priorTotal, req.RequestedRefundMinor)
	if req.RequestedRefundMinor <= 0 || req.PriorRefundedMinor < 0 || req.PriorCreditedMinor < 0 ||
		!ok1 || !ok2 || cumTotal > req.OriginalTotalMinor {
		return d.fail("return_amount", RefusalReturnPolicyRefused,
			"requested refund plus prior refunds/credits exceeds original order total or is non-positive")
	}
	d.pass("return_amount")

	if slices.Contains(req.CommittedPolicy.NonReturnableSKUs, req.SKU) {
		return d.fail("return_policy", RefusalReturnPolicyRefused,
			fmt.Sprintf("sku %q is non-returnable under committed policy snapshot %s", req.SKU, req.CommittedPolicy.PolicySHA256))
	}
	daysSinceDelivery := -1
	if !req.DeliveredAt.IsZero() {
		daysSinceDelivery = int(req.Now.Sub(req.DeliveredAt).Hours() / 24)
		if daysSinceDelivery > req.CommittedPolicy.ReturnWindowDays {
			return d.fail("return_policy", RefusalReturnPolicyRefused,
				fmt.Sprintf("return requested %d days after delivery, exceeding committed %d-day policy snapshot %s",
					daysSinceDelivery, req.CommittedPolicy.ReturnWindowDays, req.CommittedPolicy.PolicySHA256))
		}
	}
	d.pass("return_policy")

	var needsApproval bool
	var approvalReasons []string
	var abuseFlagged bool

	if req.BuyerProfile != nil {
		abuseRes := EvaluateReturnAbuse(
			pol,
			*req.BuyerProfile,
			req.RequestedRefundMinor,
			daysSinceDelivery,
			req.CommittedPolicy.ReturnWindowDays,
			req.ReasonCode,
		)
		if abuseRes.Flagged {
			abuseFlagged = true
			if abuseRes.Action == AbuseActionRefuse {
				return d.fail("return_abuse", RefusalReturnAbuseHold,
					fmt.Sprintf("return refused by abuse policy [%s]: %s", strings.Join(abuseRes.Flags, ","), abuseRes.Reason))
			}
			needsApproval = true
			approvalReasons = append(approvalReasons,
				fmt.Sprintf("return abuse flags [%s]: %s", strings.Join(abuseRes.Flags, ","), abuseRes.Reason))
		} else {
			d.pass("return_abuse")
		}
	} else if pol.MaxRefundsPerBuyer30d > 0 && req.BuyerRefundsLast30d >= pol.MaxRefundsPerBuyer30d {
		return d.fail("return_velocity", RefusalReturnPolicyRefused, "buyer exceeded 30-day automated refund cap")
	}

	if pol.RefundApprovalThresholdMinor > 0 && req.RequestedRefundMinor > pol.RefundApprovalThresholdMinor {
		needsApproval = true
		approvalReasons = append(approvalReasons,
			fmt.Sprintf("requested refund %d exceeds approval threshold %d", req.RequestedRefundMinor, pol.RefundApprovalThresholdMinor))
	}

	if needsApproval {
		digest := req.RequestDigest
		if digest == "" {
			digest = req.OrderID + ":" + req.SKU
		}
		if req.Approval == nil {
			d.NeedsApproval = true
			return d.fail("human_approval", RefusalApprovalRequired, strings.Join(approvalReasons, "; "))
		}
		if err := req.Approval.Verify(pol.StoreID, req.SessionID, digest, req.RequestedRefundMinor, req.Now); err != nil {
			d.NeedsApproval = true
			return d.fail("human_approval", RefusalApprovalRequired,
				fmt.Sprintf("%s (%s)", err.Error(), strings.Join(approvalReasons, "; ")))
		}
		if abuseFlagged {
			d.pass("return_abuse")
		}
		d.pass("human_approval")
	}

	d.Allowed = true
	return d
}
