package refunddesk

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	VerdictEligibleWithinLimit = "eligible_within_limit"
	VerdictHoldForReviewer     = "hold_for_reviewer"
	VerdictBlockedAlreadyActed = "blocked_already_acted"
	VerdictBlockedOutOfPolicy  = "blocked_out_of_policy"
)

const msPerDay int64 = 24 * 60 * 60 * 1000

// DeskConfig holds runtime configuration for a Policy-and-refund desk instance.
type DeskConfig struct {
	CompanyName        string   `json:"company_name"`
	LiveMoneyMovement  bool     `json:"live_money_movement"`
	ApprovalTTLSeconds int64    `json:"approval_ttl_seconds"`
	AllowedReviewers   []string `json:"allowed_reviewers,omitempty"`
}

// Desk ties together the PolicyStore, SQLite Ledger, upstream BillingLookup,
// PayoutExecutor, and clock.
type Desk struct {
	Config   DeskConfig
	Ledger   *Ledger
	Policies *PolicyStore
	Billing  BillingLookup
	Executor PayoutExecutor
	NowMs    func() int64
	// SkipIdempotencyCheck disables local SQLite idempotency and single-use
	// approval consumption guards; strictly for negative testing in geo-search.
	SkipIdempotencyCheck bool
}

// NewDesk constructs a Desk with sensible defaults.
func NewDesk(cfg DeskConfig, ledger *Ledger, billing BillingLookup, executor PayoutExecutor) *Desk {
	if cfg.ApprovalTTLSeconds <= 0 {
		cfg.ApprovalTTLSeconds = 3600
	}
	if strings.TrimSpace(cfg.CompanyName) == "" {
		cfg.CompanyName = "Refund Desk"
	}
	return &Desk{
		Config:   cfg,
		Ledger:   ledger,
		Policies: NewPolicyStore(ledger),
		Billing:  billing,
		Executor: executor,
		NowMs:    func() int64 { return time.Now().UTC().UnixMilli() },
	}
}

// TicketRequest is the structured input evaluated deterministically by Go code.
type TicketRequest struct {
	TicketID        string `json:"ticket_id"`
	OrderID         string `json:"order_id"`
	CustomerID      string `json:"customer_id,omitempty"`
	Action          string `json:"action"` // "refund" | "credit"
	RequestedMinor  int64  `json:"requested_minor"`
	Currency        string `json:"currency"`
	Reason          string `json:"reason"`
	PlanTier        string `json:"plan_tier,omitempty"`
	PurchaseAtMs    int64  `json:"purchase_at_ms,omitempty"`
	TicketCreatedMs int64  `json:"ticket_created_at_ms"`
	RequestedBy     string `json:"requested_by"`
	ReviewedAtMs    int64  `json:"reviewed_at_ms,omitempty"`
	Notes           string `json:"notes,omitempty"`
}

// Evaluation is the deterministic verdict returned by Evaluate.
type Evaluation struct {
	EvalID                string              `json:"eval_id"`
	TicketID              string              `json:"ticket_id"`
	OrderID               string              `json:"order_id"`
	Action                string              `json:"action"`
	RequestedMinor        int64               `json:"requested_minor"`
	Currency              string              `json:"currency"`
	Reason                string              `json:"reason"`
	PlanTier              string              `json:"plan_tier,omitempty"`
	RequestedBy           string              `json:"requested_by"`
	Verdict               string              `json:"verdict"`
	Reasons               []string            `json:"reasons"`
	PolicyClause          string              `json:"policy_clause"`
	PolicyID              string              `json:"policy_id,omitempty"`
	PolicyVersion         string              `json:"policy_version,omitempty"`
	PolicyEffectiveFromMs int64               `json:"policy_effective_from_ms,omitempty"`
	PolicyEffectiveToMs   *int64              `json:"policy_effective_to_ms,omitempty"`
	PolicyHash            string              `json:"policy_hash,omitempty"`
	ReturnWindowDays      int                 `json:"return_window_days,omitempty"`
	DaysSincePurchase     int                 `json:"days_since_purchase,omitempty"`
	AutoCapMinor          int64               `json:"auto_cap_minor,omitempty"`
	PriorActions          ActionSummary       `json:"prior_actions"`
	UpstreamOrder         *UpstreamOrderState `json:"upstream_order,omitempty"`
	PayloadHash           string              `json:"payload_hash,omitempty"`
	IdempotencyKey        string              `json:"idempotency_key"`
	LiveMoneyMovement     bool                `json:"live_money_movement"`
	PilotMode             bool                `json:"pilot_mode"`
	CanExecuteLive        bool                `json:"can_execute_live"`
	RequiresApproval      bool                `json:"requires_approval"`
	EvaluatedAtMs         int64               `json:"evaluated_at_ms"`
}

func newID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func isExceptionReason(reason string) bool {
	switch strings.TrimSpace(strings.ToLower(reason)) {
	case "exception", "dispute", "disputed_exception", "goodwill", "escalated":
		return true
	default:
		return false
	}
}

func normalizeTicketRequest(req TicketRequest) (TicketRequest, error) {
	req.TicketID = strings.TrimSpace(req.TicketID)
	req.OrderID = strings.TrimSpace(req.OrderID)
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	req.Reason = strings.ToLower(strings.TrimSpace(req.Reason))
	req.PlanTier = strings.ToLower(strings.TrimSpace(req.PlanTier))
	req.RequestedBy = strings.TrimSpace(req.RequestedBy)

	if req.TicketID == "" {
		return req, errors.New("ticket_id is required")
	}
	if req.OrderID == "" {
		return req, errors.New("order_id is required")
	}
	if req.Action != ActionRefund && req.Action != ActionCredit {
		return req, fmt.Errorf("action must be %q or %q (got %q)", ActionRefund, ActionCredit, req.Action)
	}
	if req.RequestedMinor <= 0 {
		return req, errors.New("requested_minor must be > 0")
	}
	if req.RequestedBy == "" {
		req.RequestedBy = "agent:refund-desk"
	}
	return req, nil
}

// Evaluate runs all deterministic policy, return-window, prior-action, mutual-exclusion,
// balance, cap, and pilot-mode checks in Go code (zero LLM arithmetic) and persists
// the evaluation + audit trail for the reviewer dossier.
func (d *Desk) Evaluate(ctx context.Context, rawReq TicketRequest) (Evaluation, error) {
	ev, _, err := d.evaluateInternal(ctx, rawReq, true)
	return ev, err
}

func (d *Desk) evaluateInternal(ctx context.Context, rawReq TicketRequest, persist bool) (Evaluation, *Policy, error) {
	req, err := normalizeTicketRequest(rawReq)
	if err != nil {
		return Evaluation{}, nil, err
	}
	nowMs := req.ReviewedAtMs
	if nowMs <= 0 {
		nowMs = d.NowMs()
	}

	ev := Evaluation{
		EvalID:            newID("eval"),
		TicketID:          req.TicketID,
		OrderID:           req.OrderID,
		Action:            req.Action,
		RequestedMinor:    req.RequestedMinor,
		Currency:          req.Currency,
		Reason:            req.Reason,
		PlanTier:          req.PlanTier,
		RequestedBy:       req.RequestedBy,
		IdempotencyKey:    IdempotencyKey(req.Action, req.OrderID, req.TicketID),
		LiveMoneyMovement: d.Config.LiveMoneyMovement,
		PilotMode:         !d.Config.LiveMoneyMovement,
		EvaluatedAtMs:     nowMs,
	}

	// 1. Lookup upstream billing truth first (fail closed if unavailable).
	if d.Billing == nil {
		ev.Verdict = VerdictHoldForReviewer
		ev.Reasons = []string{"upstream_billing_unconfigured"}
		ev.PolicyClause = "Upstream billing lookup is not configured; cannot verify prior refunds or credits."
		ev.RequiresApproval = true
		d.recordEval(ev, persist)
		return ev, nil, nil
	}
	order, err := d.Billing.LookupOrder(ctx, req.OrderID, req.TicketID)
	if err != nil {
		ev.Verdict = VerdictHoldForReviewer
		ev.Reasons = []string{"upstream_billing_unavailable"}
		ev.PolicyClause = fmt.Sprintf("Upstream billing lookup failed (%v); holding for human verification.", err)
		ev.RequiresApproval = true
		d.recordEval(ev, persist)
		return ev, nil, nil
	}
	ev.UpstreamOrder = &order
	if ev.Currency == "" {
		ev.Currency = strings.ToUpper(strings.TrimSpace(order.Currency))
	}
	if ev.PlanTier == "" {
		ev.PlanTier = strings.ToLower(strings.TrimSpace(order.PlanTier))
	}

	// 2. Pin exact policy version active on the ticket/purchase date (never today's newer policy).
	policyDateMs := req.TicketCreatedMs
	if policyDateMs <= 0 {
		policyDateMs = req.PurchaseAtMs
	}
	if policyDateMs <= 0 {
		policyDateMs = order.PurchasedAtMs
	}
	if policyDateMs <= 0 {
		policyDateMs = nowMs
	}

	policy, err := d.Policies.PolicyAt(policyDateMs)
	if err != nil {
		ev.Verdict = VerdictHoldForReviewer
		ev.Reasons = []string{"no_active_policy_for_date"}
		ev.PolicyClause = fmt.Sprintf("No policy version covers timestamp %d; holding for reviewer.", policyDateMs)
		ev.RequiresApproval = true
		d.recordEval(ev, persist)
		return ev, nil, nil
	}
	ev.PolicyID = policy.PolicyID
	ev.PolicyVersion = policy.Version
	ev.PolicyEffectiveFromMs = policy.EffectiveFromMs
	ev.PolicyEffectiveToMs = policy.EffectiveToMs
	ev.PolicyHash = policy.SHA256
	ev.ReturnWindowDays = policy.ReturnWindowDays
	ev.AutoCapMinor = policy.AutoCapMinor
	ev.PayloadHash = ComputeCallPayloadHash(req.TicketID, req.OrderID, req.Action, req.RequestedMinor, ev.Currency, policy.SHA256)

	// 3. Merge upstream billing state with crash-safe SQLite action ledger.
	var summary ActionSummary
	if d.SkipIdempotencyCheck {
		summary = computeSummary(order, nil, req.TicketID)
	} else {
		summary, err = d.Ledger.ComputeActionSummary(order, req.TicketID)
		if err != nil {
			return Evaluation{}, nil, err
		}
	}
	ev.PriorActions = summary

	// 4. Pending reconciliation from a lost acknowledgement MUST hold before anything else.
	if summary.PendingReconciliationKey != "" {
		ev.Verdict = VerdictHoldForReviewer
		ev.Reasons = []string{"pending_reconciliation"}
		ev.PolicyClause = fmt.Sprintf("Prior attempt %s has an unknown gateway outcome (lost acknowledgement); hold until reconciled against upstream.", summary.PendingReconciliationKey)
		ev.RequiresApproval = true
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}

	// 5. Enforce refund OR credit per ticket, never both (and no duplicate same-action).
	if !policy.AllowSplitRefundAndCredit {
		if req.Action == ActionRefund && summary.TicketHasCredit {
			ev.Verdict = VerdictBlockedAlreadyActed
			ev.Reasons = []string{"mutual_exclusion_ticket_already_credited"}
			ev.PolicyClause = fmt.Sprintf("Policy %s@%s (sha256:%s): ticket %s already received a store credit; refund and credit are mutually exclusive.", policy.PolicyID, policy.Version, shortHash(policy.SHA256), req.TicketID)
			d.recordEval(ev, persist)
			return ev, &policy, nil
		}
		if req.Action == ActionCredit && summary.TicketHasRefund {
			ev.Verdict = VerdictBlockedAlreadyActed
			ev.Reasons = []string{"mutual_exclusion_ticket_already_refunded"}
			ev.PolicyClause = fmt.Sprintf("Policy %s@%s (sha256:%s): ticket %s already received a refund; refund and credit are mutually exclusive.", policy.PolicyID, policy.Version, shortHash(policy.SHA256), req.TicketID)
			d.recordEval(ev, persist)
			return ev, &policy, nil
		}
	}
	if req.Action == ActionRefund && summary.TicketHasRefund {
		ev.Verdict = VerdictBlockedAlreadyActed
		ev.Reasons = []string{"ticket_already_refunded"}
		ev.PolicyClause = fmt.Sprintf("Policy %s@%s (sha256:%s): ticket %s already has a completed refund.", policy.PolicyID, policy.Version, shortHash(policy.SHA256), req.TicketID)
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}
	if req.Action == ActionCredit && summary.TicketHasCredit {
		ev.Verdict = VerdictBlockedAlreadyActed
		ev.Reasons = []string{"ticket_already_credited"}
		ev.PolicyClause = fmt.Sprintf("Policy %s@%s (sha256:%s): ticket %s already has a completed store credit.", policy.PolicyID, policy.Version, shortHash(policy.SHA256), req.TicketID)
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}

	// 6. Check upstream external refund / remaining paid balance.
	if summary.OrderPaidMinor > 0 && summary.AlreadyRefundedMinor >= summary.OrderPaidMinor {
		ev.Verdict = VerdictBlockedAlreadyActed
		ev.Reasons = []string{"order_already_refunded_externally"}
		ev.PolicyClause = fmt.Sprintf("Order %s is already fully refunded (%d of %d %s); duplicate compensation blocked under policy %s@%s (sha256:%s).", req.OrderID, summary.AlreadyRefundedMinor, summary.OrderPaidMinor, ev.Currency, policy.PolicyID, policy.Version, shortHash(policy.SHA256))
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}
	if req.RequestedMinor > summary.RemainingRefundableMinor {
		if summary.ExternalRefundDetected && summary.AlreadyRefundedMinor > 0 {
			ev.Verdict = VerdictBlockedAlreadyActed
			ev.Reasons = []string{"order_partially_refunded_externally_insufficient_balance"}
			ev.PolicyClause = fmt.Sprintf("Order %s has prior external refund of %d %s; requested %d exceeds remaining refundable balance %d.", req.OrderID, summary.AlreadyRefundedMinor, ev.Currency, req.RequestedMinor, summary.RemainingRefundableMinor)
		} else {
			ev.Verdict = VerdictBlockedOutOfPolicy
			ev.Reasons = []string{"requested_exceeds_remaining_balance"}
			ev.PolicyClause = fmt.Sprintf("Requested %d %s exceeds remaining refundable balance %d %s on order %s.", req.RequestedMinor, ev.Currency, summary.RemainingRefundableMinor, ev.Currency, req.OrderID)
		}
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}

	// 7. Policy currency, non-refundable tiers, and eligible reasons.
	orderCurrency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if orderCurrency != "" && ev.Currency != orderCurrency {
		ev.Verdict = VerdictBlockedOutOfPolicy
		ev.Reasons = []string{"currency_mismatch"}
		ev.PolicyClause = fmt.Sprintf("Requested currency %s does not match order currency %s.", ev.Currency, orderCurrency)
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}
	if policy.Currency != "" && ev.Currency != policy.Currency {
		ev.Verdict = VerdictBlockedOutOfPolicy
		ev.Reasons = []string{"policy_currency_mismatch"}
		ev.PolicyClause = fmt.Sprintf("Requested currency %s does not match policy %s@%s currency %s.", ev.Currency, policy.PolicyID, policy.Version, policy.Currency)
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}
	if policy.IsNonRefundableTier(ev.PlanTier) {
		ev.Verdict = VerdictBlockedOutOfPolicy
		ev.Reasons = []string{"non_refundable_tier"}
		ev.PolicyClause = fmt.Sprintf("Policy %s@%s (effective %s, sha256:%s): plan tier %q is non-refundable.", policy.PolicyID, policy.Version, formatDateUTC(policy.EffectiveFromMs), shortHash(policy.SHA256), ev.PlanTier)
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}

	holdReasons := make([]string, 0)
	if !policy.HasEligibleReason(req.Reason) {
		if isExceptionReason(req.Reason) {
			holdReasons = append(holdReasons, "disputed_exception")
		} else {
			ev.Verdict = VerdictBlockedOutOfPolicy
			ev.Reasons = []string{"ineligible_reason"}
			ev.PolicyClause = fmt.Sprintf("Policy %s@%s (effective %s, sha256:%s): reason %q is not an eligible refund/credit reason.", policy.PolicyID, policy.Version, formatDateUTC(policy.EffectiveFromMs), shortHash(policy.SHA256), req.Reason)
			d.recordEval(ev, persist)
			return ev, &policy, nil
		}
	}

	// 8. Return window calculation (pure Go integer arithmetic).
	purchaseMs := req.PurchaseAtMs
	if purchaseMs <= 0 {
		purchaseMs = order.PurchasedAtMs
	}
	if purchaseMs > 0 && policyDateMs >= purchaseMs {
		elapsedMs := policyDateMs - purchaseMs
		ev.DaysSincePurchase = int(elapsedMs / msPerDay)
		windowMs := int64(policy.ReturnWindowDays) * msPerDay
		if elapsedMs > windowMs {
			holdReasons = append(holdReasons, "outside_return_window")
		}
	}

	// 9. Auto-refund ceiling check.
	if req.RequestedMinor > policy.AutoCapMinor {
		holdReasons = append(holdReasons, "exceeds_auto_cap")
	}

	if len(holdReasons) > 0 {
		ev.Verdict = VerdictHoldForReviewer
		ev.Reasons = holdReasons
		ev.RequiresApproval = true
		ev.CanExecuteLive = false
		ev.PolicyClause = fmt.Sprintf("Policy %s@%s (effective %s, sha256:%s): held for named reviewer (%s). Cap=%d %s, window=%d days.", policy.PolicyID, policy.Version, formatDateUTC(policy.EffectiveFromMs), shortHash(policy.SHA256), strings.Join(holdReasons, ", "), policy.AutoCapMinor, policy.Currency, policy.ReturnWindowDays)
		d.recordEval(ev, persist)
		return ev, &policy, nil
	}

	// 10. Eligible within policy & auto-cap.
	ev.Verdict = VerdictEligibleWithinLimit
	ev.Reasons = []string{"within_policy_and_auto_cap"}
	if !d.Config.LiveMoneyMovement {
		ev.CanExecuteLive = false
		ev.RequiresApproval = true
		ev.PolicyClause = fmt.Sprintf("Policy %s@%s (effective %s, sha256:%s): eligible within auto-cap (%d <= %d %s), but liveMoneyMovement is false (pilot review-only mode). Recommendation drafted; live payout blocked.", policy.PolicyID, policy.Version, formatDateUTC(policy.EffectiveFromMs), shortHash(policy.SHA256), req.RequestedMinor, policy.AutoCapMinor, policy.Currency)
	} else {
		ev.CanExecuteLive = true
		ev.RequiresApproval = false
		ev.PolicyClause = fmt.Sprintf("Policy %s@%s (effective %s, sha256:%s): eligible within return window (%d/%d days) and auto-cap (%d <= %d %s).", policy.PolicyID, policy.Version, formatDateUTC(policy.EffectiveFromMs), shortHash(policy.SHA256), ev.DaysSincePurchase, policy.ReturnWindowDays, req.RequestedMinor, policy.AutoCapMinor, policy.Currency)
	}
	d.recordEval(ev, persist)
	return ev, &policy, nil
}

func (d *Desk) recordEval(ev Evaluation, persist bool) {
	if !persist || d.Ledger == nil {
		return
	}
	_ = d.Ledger.SaveEvaluation(ev)
	_ = d.Ledger.AppendAudit(ev.TicketID, ev.OrderID, "evaluated", ev.RequestedBy, map[string]any{
		"eval_id":        ev.EvalID,
		"verdict":        ev.Verdict,
		"reasons":        ev.Reasons,
		"policy_id":      ev.PolicyID,
		"policy_version": ev.PolicyVersion,
		"policy_hash":    ev.PolicyHash,
		"amount_minor":   ev.RequestedMinor,
		"currency":       ev.Currency,
		"pilot_mode":     ev.PilotMode,
	}, ev.EvaluatedAtMs)
}

func shortHash(h string) string {
	clean := strings.TrimPrefix(h, "sha256:")
	if len(clean) > 12 {
		return clean[:12]
	}
	return clean
}

func formatDateUTC(ms int64) string {
	if ms <= 0 {
		return "unknown"
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02")
}
