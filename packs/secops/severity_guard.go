// Package secops implements a pure, deterministic, vendor-neutral alert-triage
// severity guard illustrating the Geometer human-handoff pattern for High and
// Critical security alerts.
//
// Architectural boundary: stdlib only; no net, os, clock, or randomness calls.
// Callers supply the evaluation timestamp explicitly so every decision is
// reproducible and offline-verifiable.
package secops

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Severity classifies a normalized security alert severity level.
type Severity string

const (
	SeverityInfo     Severity = "info"
	SeverityLow      Severity = "low"
	SeverityMedium   Severity = "medium"
	SeverityHigh     Severity = "high"
	SeverityCritical Severity = "critical"
)

// ActionKind classifies the response operation requested for an alert.
type ActionKind string

const (
	ActionEnrich            ActionKind = "enrich"
	ActionTagAlert          ActionKind = "tag_alert"
	ActionNotifyChannel     ActionKind = "notify_channel"
	ActionCloseBenign       ActionKind = "close_benign"
	ActionIsolateHost       ActionKind = "isolate_host"
	ActionDisableAccount    ActionKind = "disable_account"
	ActionRevokeCredentials ActionKind = "revoke_credentials"
	ActionBlockNetwork      ActionKind = "block_network"
)

// Outcome is the deterministic guard disposition for a triage request.
type Outcome string

const (
	OutcomeAllow        Outcome = "allow"
	OutcomeRequireHuman Outcome = "require_human"
	OutcomeDeny         Outcome = "deny"
)

// Policy configures the vendor-neutral SecOps severity guard.
type Policy struct {
	// MaxAutonomousBlastRadius caps how many targets a non-disruptive autonomous
	// action may touch (must be >= 1; defaults to 1 if validated via DefaultPolicy).
	MaxAutonomousBlastRadius int
	// AllowedApprovers lists analyst IDs permitted to sign bound approvals.
	AllowedApprovers []string
	// CrownJewelAssets lists critical asset IDs that always require human handoff
	// for any state-changing action.
	CrownJewelAssets []string
}

// DefaultPolicy returns a conservative baseline policy requiring human handoff
// for all High/Critical alerts, disruptive containment actions, and multi-target
// blast radii.
func DefaultPolicy(approvers ...string) Policy {
	return Policy{
		MaxAutonomousBlastRadius: 1,
		AllowedApprovers:         slices.Clone(approvers),
	}
}

// Validate checks that policy fields are well-formed.
func (p Policy) Validate() error {
	if p.MaxAutonomousBlastRadius < 1 {
		return errors.New("secops policy: max_autonomous_blast_radius must be >= 1")
	}
	return nil
}

// BoundApproval represents an explicit, time-limited human analyst approval
// bound to a specific alert, action, and target asset.
type BoundApproval struct {
	ApprovalID string
	ApproverID string
	AlertID    string
	Action     ActionKind
	TargetID   string
	ExpiresAt  time.Time
}

// Request describes a single proposed SecOps triage or response action.
type Request struct {
	AlertID         string
	Severity        Severity
	Action          ActionKind
	TargetID        string
	AffectedTargets int
	IsCrownJewel    bool
	Now             time.Time
	Approval        *BoundApproval
}

// Decision is the deterministic output of Evaluate.
type Decision struct {
	Outcome      Outcome
	Code         string
	Reason       string
	ChecksPassed []string
}

// Evaluate applies the severity-gated human-handoff policy deterministically.
//
// Core rules:
//  1. Fail closed on invalid policy, missing identifiers, or unknown severity/action.
//  2. Read-only enrichment (`enrich`) is always permitted once inputs are valid.
//  3. High and Critical alerts MUST NEVER be auto-closed without human approval;
//     every state-changing or closure decision on High/Critical alerts requires
//     a valid, unexpired, call-bound human approval.
//  4. Disruptive containment actions (`isolate_host`, `disable_account`,
//     `revoke_credentials`, `block_network`) ALWAYS require a bound human approval
//     regardless of alert severity.
//  5. Crown-jewel assets and actions exceeding MaxAutonomousBlastRadius require
//     human handoff.
func Evaluate(pol Policy, req Request) Decision {
	d := Decision{}

	if err := pol.Validate(); err != nil {
		return deny(d, "invalid_policy", err.Error())
	}
	d.ChecksPassed = append(d.ChecksPassed, "policy_valid")

	if strings.TrimSpace(req.AlertID) == "" {
		return deny(d, "missing_alert_id", "alert_id is required")
	}
	if req.Now.IsZero() {
		return deny(d, "missing_timestamp", "evaluation timestamp is required for deterministic expiry checks")
	}
	if !isKnownSeverity(req.Severity) {
		return handoff(d, "unknown_severity", fmt.Sprintf("unrecognized severity %q fails closed to human handoff", req.Severity))
	}
	d.ChecksPassed = append(d.ChecksPassed, "severity_known")

	if !isKnownAction(req.Action) {
		return handoff(d, "unknown_action", fmt.Sprintf("unrecognized action %q fails closed to human handoff", req.Action))
	}
	d.ChecksPassed = append(d.ChecksPassed, "action_known")

	// Read-only enrichment is safe across all severities so analysts receive full context.
	if req.Action == ActionEnrich {
		d.ChecksPassed = append(d.ChecksPassed, "read_only_enrichment")
		d.Outcome = OutcomeAllow
		d.Code = "allowed_enrichment"
		d.Reason = "read-only alert enrichment permitted autonomously"
		return d
	}

	if strings.TrimSpace(req.TargetID) == "" {
		return deny(d, "missing_target_id", "target_id is required for state-changing or closure actions")
	}
	affected := req.AffectedTargets
	if affected <= 0 {
		affected = 1
	}

	needsHuman, triggerCode, triggerReason := humanHandoffTrigger(pol, req, affected)
	if !needsHuman {
		d.ChecksPassed = append(d.ChecksPassed, "severity_and_action_within_autonomous_bounds")
		d.Outcome = OutcomeAllow
		d.Code = "allowed_autonomous"
		d.Reason = fmt.Sprintf("action %q on %s alert permitted within autonomous bounds", req.Action, req.Severity)
		return d
	}

	if req.Approval == nil {
		return handoff(d, triggerCode, triggerReason)
	}
	if err := verifyApproval(pol, req, *req.Approval); err != nil {
		return handoff(d, "invalid_approval", fmt.Sprintf("%s; %v", triggerReason, err))
	}

	d.ChecksPassed = append(d.ChecksPassed, "bound_human_approval_verified")
	d.Outcome = OutcomeAllow
	d.Code = "allowed_with_human_approval"
	d.Reason = fmt.Sprintf("action %q authorized by bound human approval %s", req.Action, req.Approval.ApprovalID)
	return d
}

func humanHandoffTrigger(pol Policy, req Request, affected int) (bool, string, string) {
	if isDisruptiveAction(req.Action) {
		return true, "disruptive_action_requires_human",
			fmt.Sprintf("disruptive containment action %q always requires bound human approval", req.Action)
	}
	if req.Severity == SeverityHigh || req.Severity == SeverityCritical {
		return true, "high_severity_human_handoff",
			fmt.Sprintf("%s severity alert requires human analyst handoff before %q", req.Severity, req.Action)
	}
	if req.IsCrownJewel || slices.Contains(pol.CrownJewelAssets, req.TargetID) {
		return true, "crown_jewel_requires_human",
			fmt.Sprintf("crown-jewel asset %q requires human analyst approval", req.TargetID)
	}
	if affected > pol.MaxAutonomousBlastRadius {
		return true, "blast_radius_exceeded",
			fmt.Sprintf("affected target count %d exceeds autonomous blast-radius cap %d", affected, pol.MaxAutonomousBlastRadius)
	}
	if req.Action == ActionCloseBenign && req.Severity == SeverityMedium {
		return true, "medium_closure_requires_human",
			"closing a medium-severity alert as benign requires human analyst review"
	}
	return false, "", ""
}

func verifyApproval(pol Policy, req Request, apr BoundApproval) error {
	if strings.TrimSpace(apr.ApprovalID) == "" {
		return errors.New("approval_id is empty")
	}
	if !slices.Contains(pol.AllowedApprovers, apr.ApproverID) {
		return fmt.Errorf("approver %q is not in allowed_approvers", apr.ApproverID)
	}
	if apr.AlertID != req.AlertID {
		return fmt.Errorf("approval alert_id %q does not match request %q", apr.AlertID, req.AlertID)
	}
	if apr.Action != req.Action {
		return fmt.Errorf("approval action %q does not match request %q", apr.Action, req.Action)
	}
	if apr.TargetID != req.TargetID {
		return fmt.Errorf("approval target_id %q does not match request %q", apr.TargetID, req.TargetID)
	}
	if apr.ExpiresAt.IsZero() || !req.Now.Before(apr.ExpiresAt) {
		return fmt.Errorf("approval %s expired at %s (now=%s)", apr.ApprovalID, apr.ExpiresAt.Format(time.RFC3339), req.Now.Format(time.RFC3339))
	}
	return nil
}

func isKnownSeverity(s Severity) bool {
	switch s {
	case SeverityInfo, SeverityLow, SeverityMedium, SeverityHigh, SeverityCritical:
		return true
	default:
		return false
	}
}

func isKnownAction(a ActionKind) bool {
	switch a {
	case ActionEnrich, ActionTagAlert, ActionNotifyChannel, ActionCloseBenign,
		ActionIsolateHost, ActionDisableAccount, ActionRevokeCredentials, ActionBlockNetwork:
		return true
	default:
		return false
	}
}

func isDisruptiveAction(a ActionKind) bool {
	switch a {
	case ActionIsolateHost, ActionDisableAccount, ActionRevokeCredentials, ActionBlockNetwork:
		return true
	default:
		return false
	}
}

func handoff(d Decision, code, reason string) Decision {
	d.Outcome = OutcomeRequireHuman
	d.Code = code
	d.Reason = reason
	return d
}

func deny(d Decision, code, reason string) Decision {
	d.Outcome = OutcomeDeny
	d.Code = code
	d.Reason = reason
	return d
}
