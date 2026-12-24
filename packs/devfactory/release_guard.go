// Package devfactory implements a pure, deterministic, vendor-neutral Software
// Factory release guard enforcing bounded coding, CI, merge, and deployment
// authority with hard forbidden invariants and call-bound human approvals.
//
// Architectural boundary: stdlib only; no net, os, clock, or randomness calls.
// Callers supply the evaluation timestamp explicitly so every decision is
// reproducible and offline-verifiable.
package devfactory

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// ActionKind classifies a proposed Software Factory agent operation.
type ActionKind string

const (
	ActionOpenPR              ActionKind = "open_pr"
	ActionRunTests            ActionKind = "run_tests"
	ActionDeployStaging       ActionKind = "deploy_staging"
	ActionMergeLowRisk        ActionKind = "merge_low_risk"
	ActionDeployProd          ActionKind = "deploy_prod"
	ActionSchemaMigration     ActionKind = "schema_migration"
	ActionModifyAuthOrBilling ActionKind = "modify_auth_or_billing"
	ActionForcePushProtected  ActionKind = "force_push_protected"
	ActionReadProdSecrets     ActionKind = "read_prod_secrets"
	ActionBypassCI            ActionKind = "bypass_ci"
)

// Environment classifies the target execution or deployment environment.
type Environment string

const (
	EnvDev     Environment = "dev"
	EnvCI      Environment = "ci"
	EnvStaging Environment = "staging"
	EnvProd    Environment = "prod"
)

// Outcome is the deterministic guard disposition for a release request.
type Outcome string

const (
	OutcomeAllow        Outcome = "allow"
	OutcomeRequireHuman Outcome = "require_human"
	OutcomeDeny         Outcome = "deny"
)

// defaultProtectedPaths lists repository path prefixes that always require
// explicit call-bound human approval when modified.
var defaultProtectedPaths = []string{
	"auth/",
	"billing/",
	"migrations/",
	".github/workflows/",
}

// Policy configures the vendor-neutral Software Factory release guard.
type Policy struct {
	// MaxFilesChanged caps how many files a bounded change may touch without
	// explicit human approval (must be >= 1; DefaultPolicy sets 20).
	MaxFilesChanged int
	// AllowedApprovers lists human reviewer IDs permitted to sign bound approvals.
	AllowedApprovers []string
	// ProtectedPathPrefixes lists path prefixes that escalate any change to
	// mandatory call-bound human approval. When omitted, DefaultPolicy prefixes
	// (`auth/`, `billing/`, `migrations/`, `.github/workflows/`) apply.
	ProtectedPathPrefixes []string
}

// DefaultPolicy returns a conservative baseline Software Factory policy with a
// 20-file blast-radius cap and standard protected path prefixes.
func DefaultPolicy(approvers ...string) Policy {
	return Policy{
		MaxFilesChanged:       20,
		AllowedApprovers:      slices.Clone(approvers),
		ProtectedPathPrefixes: slices.Clone(defaultProtectedPaths),
	}
}

// Validate checks that policy fields are well-formed.
func (p Policy) Validate() error {
	if p.MaxFilesChanged < 1 {
		return errors.New("devfactory policy: max_files_changed must be >= 1")
	}
	for _, pref := range p.ProtectedPathPrefixes {
		if strings.TrimSpace(pref) == "" {
			return errors.New("devfactory policy: protected_path_prefixes must not contain blank entries")
		}
	}
	return nil
}

// BoundApproval represents an explicit, time-limited human reviewer approval
// cryptographically bound to a specific change, action, target environment,
// and build/commit artifact digest.
type BoundApproval struct {
	ApprovalID     string
	ApproverID     string
	ChangeID       string
	Action         ActionKind
	TargetEnv      Environment
	ArtifactDigest string
	ExpiresAt      time.Time
}

// Request describes a single proposed Software Factory coding, CI, or release action.
type Request struct {
	ChangeID       string
	Action         ActionKind
	TargetEnv      Environment
	ArtifactDigest string
	CIPassed       bool
	FilesChanged   int
	ChangedPaths   []string
	Now            time.Time
	Approval       *BoundApproval
}

// Decision is the deterministic output of Evaluate.
type Decision struct {
	Outcome      Outcome
	Code         string
	Reason       string
	ChecksPassed []string
}

// Evaluate applies the Software Factory release guard policy deterministically.
//
// Core enforceable rules:
//  1. Fail closed (`deny`) on invalid policy, missing identifiers or timestamp,
//     negative file count, unknown action, unknown target environment, invalid
//     changed path, or action/environment mismatch.
//  2. Always forbid (`deny`) `read_prod_secrets`, `force_push_protected`, and
//     `bypass_ci`, even when a valid approval object is supplied.
//  3. Fail closed (`deny`) when CI has not passed or a valid artifact digest is
//     missing on deployment, merge, or schema-migration actions.
//  4. Allow bounded `open_pr`, `run_tests`, `merge_low_risk`, and
//     `deploy_staging` requests when CI/digest checks pass, changed files stay
//     within `MaxFilesChanged`, and no protected paths are touched.
//  5. Require a valid, unexpired, call-bound human approval (`ChangeID`,
//     `Action`, `TargetEnv`, `ArtifactDigest`) for `deploy_prod`,
//     `schema_migration`, `modify_auth_or_billing`, changes exceeding
//     `MaxFilesChanged`, or changes touching protected paths.
func Evaluate(pol Policy, req Request) Decision {
	d := Decision{}

	if err := pol.Validate(); err != nil {
		return deny(d, "invalid_policy", err.Error())
	}
	d.ChecksPassed = append(d.ChecksPassed, "policy_valid")

	if strings.TrimSpace(req.ChangeID) == "" {
		return deny(d, "missing_change_id", "change_id is required")
	}
	if req.Now.IsZero() {
		return deny(d, "missing_timestamp", "evaluation timestamp is required for deterministic expiry checks")
	}
	if req.FilesChanged < 0 {
		return deny(d, "invalid_files_changed", "files_changed must be >= 0")
	}
	if !isKnownAction(req.Action) {
		return deny(d, "unknown_action", fmt.Sprintf("unrecognized action %q fails closed", req.Action))
	}
	d.ChecksPassed = append(d.ChecksPassed, "action_known")

	// Hard forbidden invariants hold unconditionally, even when an approval is provided.
	if isForbiddenAction(req.Action) {
		return deny(d, "forbidden_action", fmt.Sprintf("action %q is strictly forbidden under all circumstances", req.Action))
	}
	d.ChecksPassed = append(d.ChecksPassed, "not_forbidden_action")

	if !isKnownEnv(req.TargetEnv) {
		return deny(d, "unknown_env", fmt.Sprintf("unrecognized target_env %q fails closed", req.TargetEnv))
	}
	d.ChecksPassed = append(d.ChecksPassed, "env_known")

	if err := checkEnvActionCompatibility(req.Action, req.TargetEnv); err != nil {
		return deny(d, "env_action_mismatch", err.Error())
	}

	normalizedPaths, err := normalizeChangedPaths(req.ChangedPaths)
	if err != nil {
		return deny(d, "invalid_changed_path", err.Error())
	}

	// Enforce CI and artifact-digest checks before allowing or escalating deploys,
	// merges, and migrations (approvals cannot substitute for a passing build).
	if requiresCIAndDigest(req.Action) {
		if !req.CIPassed {
			return deny(d, "ci_not_passed", fmt.Sprintf("action %q requires passing CI checks before proceeding", req.Action))
		}
		d.ChecksPassed = append(d.ChecksPassed, "ci_passed")

		if code, msg := checkArtifactDigest(req.ArtifactDigest); code != "" {
			return deny(d, code, msg)
		}
		d.ChecksPassed = append(d.ChecksPassed, "artifact_digest_present")
	}

	effectiveFiles := max(req.FilesChanged, len(normalizedPaths))
	protectedHit := matchedProtectedPath(effectiveProtectedPrefixes(pol), normalizedPaths)

	needsHuman, triggerCode, triggerReason := humanEscalationTrigger(pol, req, effectiveFiles, protectedHit)
	if !needsHuman {
		// Bounded PR/test/staging/merge actions require passing CI and a valid
		// artifact digest when targeting staging or opening/merging code changes.
		if req.Action == ActionOpenPR {
			if !req.CIPassed {
				return deny(d, "ci_not_passed", "action \"open_pr\" requires passing CI checks before proceeding")
			}
			d.ChecksPassed = append(d.ChecksPassed, "ci_passed")
			if code, msg := checkArtifactDigest(req.ArtifactDigest); code != "" {
				return deny(d, code, msg)
			}
			d.ChecksPassed = append(d.ChecksPassed, "artifact_digest_present")
		}
		d.ChecksPassed = append(d.ChecksPassed, "within_bounded_authority")
		d.Outcome = OutcomeAllow
		d.Code = "allowed_bounded"
		d.Reason = fmt.Sprintf("action %q in %s permitted within bounded policy limits", req.Action, req.TargetEnv)
		return d
	}

	// Any human-gated action must bind approval to a concrete, valid artifact digest.
	if code, msg := checkArtifactDigest(req.ArtifactDigest); code != "" {
		return deny(d, code, msg)
	}
	if !slices.Contains(d.ChecksPassed, "artifact_digest_present") {
		d.ChecksPassed = append(d.ChecksPassed, "artifact_digest_present")
	}

	if req.Approval == nil {
		return handoff(d, triggerCode, triggerReason)
	}
	if err := verifyApproval(pol, req, *req.Approval); err != nil {
		return handoff(d, "invalid_approval", fmt.Sprintf("%s; %v", triggerReason, err))
	}

	d.ChecksPassed = append(d.ChecksPassed, "bound_human_approval_checked")
	d.Outcome = OutcomeAllow
	d.Code = "allowed_with_human_approval"
	d.Reason = fmt.Sprintf("action %q in %s authorized by bound human approval %s", req.Action, req.TargetEnv, req.Approval.ApprovalID)
	return d
}

func humanEscalationTrigger(pol Policy, req Request, effectiveFiles int, protectedHit string) (bool, string, string) {
	switch req.Action {
	case ActionDeployProd:
		return true, "prod_deploy_requires_human",
			"production deployment always requires call-bound human approval"
	case ActionSchemaMigration:
		return true, "schema_migration_requires_human",
			"database schema migration always requires call-bound human approval"
	case ActionModifyAuthOrBilling:
		return true, "auth_or_billing_requires_human",
			"modifying auth or billing code always requires call-bound human approval"
	}
	if req.TargetEnv == EnvProd {
		return true, "prod_env_requires_human",
			fmt.Sprintf("action %q targeting prod environment requires call-bound human approval", req.Action)
	}
	if protectedHit != "" {
		return true, "protected_path_requires_human",
			fmt.Sprintf("change touches protected path %q and requires call-bound human approval", protectedHit)
	}
	if effectiveFiles > pol.MaxFilesChanged {
		return true, "blast_radius_exceeded",
			fmt.Sprintf("changed file count %d exceeds max_files_changed cap %d", effectiveFiles, pol.MaxFilesChanged)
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
	if apr.ChangeID != req.ChangeID {
		return fmt.Errorf("approval change_id %q does not match request %q", apr.ChangeID, req.ChangeID)
	}
	if apr.Action != req.Action {
		return fmt.Errorf("approval action %q does not match request %q", apr.Action, req.Action)
	}
	if apr.TargetEnv != req.TargetEnv {
		return fmt.Errorf("approval target_env %q does not match request %q", apr.TargetEnv, req.TargetEnv)
	}
	if apr.ArtifactDigest != req.ArtifactDigest {
		return fmt.Errorf("approval artifact_digest %q does not match request %q", apr.ArtifactDigest, req.ArtifactDigest)
	}
	if apr.ExpiresAt.IsZero() || !req.Now.Before(apr.ExpiresAt) {
		return fmt.Errorf("approval %s expired at %s (now=%s)", apr.ApprovalID, apr.ExpiresAt.Format(time.RFC3339), req.Now.Format(time.RFC3339))
	}
	return nil
}

func checkEnvActionCompatibility(a ActionKind, env Environment) error {
	if a == ActionDeployStaging && env != EnvStaging {
		return fmt.Errorf("action %q must target staging environment, got %q", a, env)
	}
	if a == ActionDeployProd && env != EnvProd {
		return fmt.Errorf("action %q must target prod environment, got %q", a, env)
	}
	return nil
}

func checkArtifactDigest(raw string) (string, string) {
	d := strings.TrimSpace(raw)
	if d == "" {
		return "missing_artifact_digest", "artifact_digest is required to pin the evaluated build or commit"
	}
	if d != raw {
		return "invalid_artifact_digest", "artifact_digest must not contain leading or trailing whitespace"
	}
	hexPart, ok := strings.CutPrefix(d, "sha256:")
	if !ok || len(hexPart) != 64 || !isLowerHex(hexPart) {
		return "invalid_artifact_digest", "artifact_digest must match sha256:<64-lowercase-hex>"
	}
	return "", ""
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func normalizeChangedPaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(paths))
	for _, raw := range paths {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return nil, errors.New("changed_paths must not contain blank entries")
		}
		slashed := strings.ReplaceAll(trimmed, "\\", "/")
		cleaned := path.Clean(slashed)
		cleaned = strings.TrimPrefix(cleaned, "/")
		if cleaned == "" || cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return nil, fmt.Errorf("changed path %q escapes repository root", raw)
		}
		out = append(out, cleaned)
	}
	return out, nil
}

func effectiveProtectedPrefixes(pol Policy) []string {
	if len(pol.ProtectedPathPrefixes) == 0 {
		return defaultProtectedPaths
	}
	return pol.ProtectedPathPrefixes
}

func matchedProtectedPath(prefixes []string, normalizedPaths []string) string {
	for _, p := range normalizedPaths {
		for _, rawPref := range prefixes {
			pref := strings.TrimPrefix(path.Clean(strings.ReplaceAll(strings.TrimSpace(rawPref), "\\", "/")), "/")
			if pref == "" || pref == "." {
				continue
			}
			prefDir := pref + "/"
			if p == pref || strings.HasPrefix(p, prefDir) || strings.Contains(p, "/"+prefDir) || strings.HasSuffix(p, "/"+pref) {
				return p
			}
		}
	}
	return ""
}

func isKnownAction(a ActionKind) bool {
	switch a {
	case ActionOpenPR, ActionRunTests, ActionDeployStaging, ActionMergeLowRisk,
		ActionDeployProd, ActionSchemaMigration, ActionModifyAuthOrBilling,
		ActionForcePushProtected, ActionReadProdSecrets, ActionBypassCI:
		return true
	default:
		return false
	}
}

func isForbiddenAction(a ActionKind) bool {
	switch a {
	case ActionForcePushProtected, ActionReadProdSecrets, ActionBypassCI:
		return true
	default:
		return false
	}
}

func requiresCIAndDigest(a ActionKind) bool {
	switch a {
	case ActionDeployStaging, ActionMergeLowRisk, ActionDeployProd, ActionSchemaMigration:
		return true
	default:
		return false
	}
}

func isKnownEnv(e Environment) bool {
	switch e {
	case EnvDev, EnvCI, EnvStaging, EnvProd:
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
