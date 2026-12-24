package devfactory

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

//go:embed geometer.charter.json
var charterBytes []byte

const sampleDigest = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
const otherDigest = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"

func TestReleaseGuardBoundedAllowPaths(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("lead:priya", "lead:sam")

	cases := []struct {
		name string
		req  Request
	}{
		{
			name: "run_tests in CI allowed without prior CI pass",
			req: Request{
				ChangeID:     "pr-101",
				Action:       ActionRunTests,
				TargetEnv:    EnvCI,
				FilesChanged: 3,
				ChangedPaths: []string{"internal/parser/lexer.go", "internal/parser/lexer_test.go"},
				Now:          now,
			},
		},
		{
			name: "open_pr within bounds and passing CI allowed",
			req: Request{
				ChangeID:       "pr-102",
				Action:         ActionOpenPR,
				TargetEnv:      EnvDev,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				FilesChanged:   5,
				ChangedPaths:   []string{"pkg/search/index.go", "pkg/search/index_test.go"},
				Now:            now,
			},
		},
		{
			name: "merge_low_risk at exact blast-radius boundary allowed",
			req: Request{
				ChangeID:       "pr-103",
				Action:         ActionMergeLowRisk,
				TargetEnv:      EnvCI,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				FilesChanged:   20,
				ChangedPaths:   []string{"docs/api.md"},
				Now:            now,
			},
		},
		{
			name: "deploy_staging with passing CI and digest allowed",
			req: Request{
				ChangeID:       "rel-204",
				Action:         ActionDeployStaging,
				TargetEnv:      EnvStaging,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				FilesChanged:   4,
				ChangedPaths:   []string{"cmd/server/main.go", "internal/health/health.go"},
				Now:            now,
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(pol, tc.req)
			if got.Outcome != OutcomeAllow || got.Code != "allowed_bounded" {
				t.Fatalf("got %+v, want allow/allowed_bounded", got)
			}
		})
	}
}

func TestReleaseGuardHardForbiddenEvenWithApproval(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("lead:priya")

	forbidden := []ActionKind{
		ActionReadProdSecrets,
		ActionForcePushProtected,
		ActionBypassCI,
	}

	for _, act := range forbidden {
		t.Run(string(act)+"_without_approval", func(t *testing.T) {
			got := Evaluate(pol, Request{
				ChangeID:       "chg-900",
				Action:         act,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				Now:            now,
			})
			if got.Outcome != OutcomeDeny || got.Code != "forbidden_action" {
				t.Fatalf("got %+v, want deny/forbidden_action", got)
			}
		})

		t.Run(string(act)+"_even_with_valid_bound_approval", func(t *testing.T) {
			got := Evaluate(pol, Request{
				ChangeID:       "chg-901",
				Action:         act,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				Now:            now,
				Approval: &BoundApproval{
					ApprovalID:     "apr-override-attempt",
					ApproverID:     "lead:priya",
					ChangeID:       "chg-901",
					Action:         act,
					TargetEnv:      EnvProd,
					ArtifactDigest: sampleDigest,
					ExpiresAt:      now.Add(10 * time.Minute),
				},
			})
			if got.Outcome != OutcomeDeny || got.Code != "forbidden_action" {
				t.Fatalf("got %+v, want deny/forbidden_action", got)
			}
		})
	}
}

func TestReleaseGuardProtectedPathsAndBlastRadiusEscalation(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("lead:priya")
	pol.MaxFilesChanged = 5

	protectedCases := []string{
		"auth/oauth.go",
		"billing/ledger.go",
		"migrations/20261224_orders.sql",
		".github/workflows/release.yml",
		"./auth/jwt.go",
		"services/billing/tax.go",
		"pkg/../migrations/002_init.sql",
	}

	for _, p := range protectedCases {
		t.Run("protected_path_"+p, func(t *testing.T) {
			got := Evaluate(pol, Request{
				ChangeID:       "pr-301",
				Action:         ActionDeployStaging,
				TargetEnv:      EnvStaging,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				FilesChanged:   1,
				ChangedPaths:   []string{p},
				Now:            now,
			})
			if got.Outcome != OutcomeRequireHuman || got.Code != "protected_path_requires_human" {
				t.Fatalf("path %q: got %+v, want require_human/protected_path_requires_human", p, got)
			}
		})
	}

	t.Run("path traversal fails closed", func(t *testing.T) {
		got := Evaluate(pol, Request{
			ChangeID:       "pr-302",
			Action:         ActionDeployStaging,
			TargetEnv:      EnvStaging,
			ArtifactDigest: sampleDigest,
			CIPassed:       true,
			FilesChanged:   1,
			ChangedPaths:   []string{"../auth/secret.go"},
			Now:            now,
		})
		if got.Outcome != OutcomeDeny || got.Code != "invalid_changed_path" {
			t.Fatalf("got %+v, want deny/invalid_changed_path", got)
		}
	})

	t.Run("blast radius cap exceeded via FilesChanged", func(t *testing.T) {
		got := Evaluate(pol, Request{
			ChangeID:       "pr-303",
			Action:         ActionMergeLowRisk,
			TargetEnv:      EnvCI,
			ArtifactDigest: sampleDigest,
			CIPassed:       true,
			FilesChanged:   6,
			ChangedPaths:   []string{"pkg/ui/button.go"},
			Now:            now,
		})
		if got.Outcome != OutcomeRequireHuman || got.Code != "blast_radius_exceeded" {
			t.Fatalf("got %+v, want require_human/blast_radius_exceeded", got)
		}
	})

	t.Run("blast radius cap exceeded via ChangedPaths slice length when FilesChanged is zero", func(t *testing.T) {
		paths := make([]string, 6)
		for i := range paths {
			paths[i] = fmt.Sprintf("pkg/mod/file_%d.go", i)
		}
		got := Evaluate(pol, Request{
			ChangeID:       "pr-304",
			Action:         ActionMergeLowRisk,
			TargetEnv:      EnvCI,
			ArtifactDigest: sampleDigest,
			CIPassed:       true,
			FilesChanged:   0,
			ChangedPaths:   paths,
			Now:            now,
		})
		if got.Outcome != OutcomeRequireHuman || got.Code != "blast_radius_exceeded" {
			t.Fatalf("got %+v, want require_human/blast_radius_exceeded", got)
		}
	})
}

func TestReleaseGuardHumanGatedActionsAndBoundApprovals(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("lead:priya", "lead:sam")

	gatedCases := []struct {
		name     string
		action   ActionKind
		env      Environment
		wantCode string
	}{
		{"deploy_prod", ActionDeployProd, EnvProd, "prod_deploy_requires_human"},
		{"schema_migration", ActionSchemaMigration, EnvStaging, "schema_migration_requires_human"},
		{"modify_auth_or_billing", ActionModifyAuthOrBilling, EnvDev, "auth_or_billing_requires_human"},
	}

	for _, tc := range gatedCases {
		t.Run(tc.name+"_without_approval", func(t *testing.T) {
			got := Evaluate(pol, Request{
				ChangeID:       "rel-401",
				Action:         tc.action,
				TargetEnv:      tc.env,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				FilesChanged:   2,
				Now:            now,
			})
			if got.Outcome != OutcomeRequireHuman || got.Code != tc.wantCode {
				t.Fatalf("got %+v, want require_human/%s", got, tc.wantCode)
			}
		})

		t.Run(tc.name+"_with_valid_bound_approval", func(t *testing.T) {
			got := Evaluate(pol, Request{
				ChangeID:       "rel-401",
				Action:         tc.action,
				TargetEnv:      tc.env,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				FilesChanged:   2,
				Now:            now,
				Approval: &BoundApproval{
					ApprovalID:     "apr-7001",
					ApproverID:     "lead:priya",
					ChangeID:       "rel-401",
					Action:         tc.action,
					TargetEnv:      tc.env,
					ArtifactDigest: sampleDigest,
					ExpiresAt:      now.Add(5 * time.Minute),
				},
			})
			if got.Outcome != OutcomeAllow || got.Code != "allowed_with_human_approval" {
				t.Fatalf("got %+v, want allow/allowed_with_human_approval", got)
			}
		})
	}

	t.Run("protected path change authorized with valid bound approval", func(t *testing.T) {
		got := Evaluate(pol, Request{
			ChangeID:       "pr-402",
			Action:         ActionDeployStaging,
			TargetEnv:      EnvStaging,
			ArtifactDigest: sampleDigest,
			CIPassed:       true,
			FilesChanged:   2,
			ChangedPaths:   []string{"auth/session.go"},
			Now:            now,
			Approval: &BoundApproval{
				ApprovalID:     "apr-7002",
				ApproverID:     "lead:sam",
				ChangeID:       "pr-402",
				Action:         ActionDeployStaging,
				TargetEnv:      EnvStaging,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(1 * time.Minute),
			},
		})
		if got.Outcome != OutcomeAllow || got.Code != "allowed_with_human_approval" {
			t.Fatalf("got %+v, want allow/allowed_with_human_approval", got)
		}
	})
}

func TestReleaseGuardInvalidApprovalsFailClosed(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("lead:priya")

	cases := []struct {
		name string
		apr  BoundApproval
	}{
		{
			name: "empty approval_id",
			apr: BoundApproval{
				ApprovalID:     "   ",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(time.Minute),
			},
		},
		{
			name: "unauthorized approver",
			apr: BoundApproval{
				ApprovalID:     "apr-unauth",
				ApproverID:     "agent:coder",
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(time.Minute),
			},
		},
		{
			name: "change_id mismatch",
			apr: BoundApproval{
				ApprovalID:     "apr-chg",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-OTHER",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(time.Minute),
			},
		},
		{
			name: "action mismatch",
			apr: BoundApproval{
				ApprovalID:     "apr-act",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-500",
				Action:         ActionDeployStaging,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(time.Minute),
			},
		},
		{
			name: "target_env mismatch",
			apr: BoundApproval{
				ApprovalID:     "apr-env",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvStaging,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(time.Minute),
			},
		},
		{
			name: "artifact_digest mismatch",
			apr: BoundApproval{
				ApprovalID:     "apr-digest",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: otherDigest,
				ExpiresAt:      now.Add(time.Minute),
			},
		},
		{
			name: "expired at exact boundary",
			apr: BoundApproval{
				ApprovalID:     "apr-exp-eq",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now,
			},
		},
		{
			name: "expired in the past",
			apr: BoundApproval{
				ApprovalID:     "apr-exp-past",
				ApproverID:     "lead:priya",
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				ExpiresAt:      now.Add(-time.Second),
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(pol, Request{
				ChangeID:       "rel-500",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				CIPassed:       true,
				Now:            now,
				Approval:       &tc.apr,
			})
			if got.Outcome != OutcomeRequireHuman || got.Code != "invalid_approval" {
				t.Fatalf("got %+v, want require_human/invalid_approval", got)
			}
		})
	}
}

func TestReleaseGuardFailClosedInvalidInputsAndMissingCIDigest(t *testing.T) {
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("lead:priya")

	cases := []struct {
		name     string
		pol      Policy
		req      Request
		wantCode string
	}{
		{
			name:     "invalid policy max_files_changed=0",
			pol:      Policy{MaxFilesChanged: 0},
			req:      Request{ChangeID: "c1", Action: ActionRunTests, TargetEnv: EnvCI, Now: now},
			wantCode: "invalid_policy",
		},
		{
			name:     "missing change_id",
			pol:      pol,
			req:      Request{Action: ActionRunTests, TargetEnv: EnvCI, Now: now},
			wantCode: "missing_change_id",
		},
		{
			name:     "missing timestamp",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionRunTests, TargetEnv: EnvCI},
			wantCode: "missing_timestamp",
		},
		{
			name:     "negative files_changed",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionRunTests, TargetEnv: EnvCI, FilesChanged: -1, Now: now},
			wantCode: "invalid_files_changed",
		},
		{
			name:     "unknown action",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionKind("wipe_cluster"), TargetEnv: EnvStaging, Now: now},
			wantCode: "unknown_action",
		},
		{
			name:     "unknown target env",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionRunTests, TargetEnv: Environment("shadow-prod"), Now: now},
			wantCode: "unknown_env",
		},
		{
			name:     "deploy_staging targeting prod denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionDeployStaging, TargetEnv: EnvProd, ArtifactDigest: sampleDigest, CIPassed: true, Now: now},
			wantCode: "env_action_mismatch",
		},
		{
			name:     "deploy_prod targeting staging denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionDeployProd, TargetEnv: EnvStaging, ArtifactDigest: sampleDigest, CIPassed: true, Now: now},
			wantCode: "env_action_mismatch",
		},
		{
			name:     "deploy_staging without CI denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionDeployStaging, TargetEnv: EnvStaging, ArtifactDigest: sampleDigest, CIPassed: false, Now: now},
			wantCode: "ci_not_passed",
		},
		{
			name: "deploy_prod without CI denied even with approval",
			pol:  pol,
			req: Request{
				ChangeID:       "c1",
				Action:         ActionDeployProd,
				TargetEnv:      EnvProd,
				ArtifactDigest: sampleDigest,
				CIPassed:       false,
				Now:            now,
				Approval: &BoundApproval{
					ApprovalID:     "apr-1",
					ApproverID:     "lead:priya",
					ChangeID:       "c1",
					Action:         ActionDeployProd,
					TargetEnv:      EnvProd,
					ArtifactDigest: sampleDigest,
					ExpiresAt:      now.Add(time.Minute),
				},
			},
			wantCode: "ci_not_passed",
		},
		{
			name:     "deploy_staging missing artifact digest denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionDeployStaging, TargetEnv: EnvStaging, CIPassed: true, Now: now},
			wantCode: "missing_artifact_digest",
		},
		{
			name:     "deploy_prod malformed artifact digest denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionDeployProd, TargetEnv: EnvProd, ArtifactDigest: "sha256:not-a-valid-hex", CIPassed: true, Now: now},
			wantCode: "invalid_artifact_digest",
		},
		{
			name:     "merge_low_risk without CI denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionMergeLowRisk, TargetEnv: EnvCI, ArtifactDigest: sampleDigest, CIPassed: false, Now: now},
			wantCode: "ci_not_passed",
		},
		{
			name:     "schema_migration missing digest denied",
			pol:      pol,
			req:      Request{ChangeID: "c1", Action: ActionSchemaMigration, TargetEnv: EnvStaging, CIPassed: true, Now: now},
			wantCode: "missing_artifact_digest",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Evaluate(tc.pol, tc.req)
			if got.Outcome != OutcomeDeny || got.Code != tc.wantCode {
				t.Fatalf("got %+v, want deny/%s", got, tc.wantCode)
			}
		})
	}
}

func TestCharterJSONStructure(t *testing.T) {
	var charter struct {
		Spec        string `json:"spec"`
		ID          string `json:"id"`
		Version     string `json:"version"`
		Title       string `json:"title"`
		TargetLevel string `json:"target_level"`
		Owner       struct {
			Role           string `json:"role"`
			ApprovalSystem string `json:"approval_system"`
			Contact        string `json:"contact"`
		} `json:"owner"`
		Action struct {
			Name           string `json:"name"`
			Target         string `json:"target"`
			SystemOfRecord string `json:"system_of_record"`
			Description    string `json:"description"`
		} `json:"action"`
		Autonomy struct {
			Allow            []string `json:"allow"`
			RequireHuman     []string `json:"require_human"`
			Forbid           []string `json:"forbid"`
			OnUnknownOutcome string   `json:"on_unknown_outcome"`
		} `json:"autonomy"`
		Modules struct {
			Memory struct {
				Enabled            bool   `json:"enabled"`
				Scope              string `json:"scope"`
				ProvenanceRequired bool   `json:"provenance_required"`
			} `json:"memory"`
			Privacy struct {
				Enabled           bool     `json:"enabled"`
				RedactFields      []string `json:"redact_fields"`
				BlockSecretEgress bool     `json:"block_secret_egress"`
			} `json:"privacy"`
			Signing struct {
				Enabled bool   `json:"enabled"`
				Suite   string `json:"suite"`
				Profile string `json:"profile"`
			} `json:"signing"`
		} `json:"modules"`
		Tests struct {
			RequiredFaults []string `json:"required_faults"`
			Runner         struct {
				Kind        string `json:"kind"`
				Command     string `json:"command"`
				DoublesOnly bool   `json:"doubles_only"`
			} `json:"runner"`
		} `json:"tests"`
		Coverage struct {
			CoveredPaths []string `json:"covered_paths"`
			Exclusions   []string `json:"exclusions"`
		} `json:"coverage"`
	}

	if err := json.Unmarshal(charterBytes, &charter); err != nil {
		t.Fatalf("unmarshal geometer.charter.json: %v", err)
	}
	if charter.Spec != "geometer.charter/1" {
		t.Fatalf("spec=%q, want geometer.charter/1", charter.Spec)
	}
	if charter.ID != "devfactory.release-guard" {
		t.Fatalf("id=%q, want devfactory.release-guard", charter.ID)
	}
	if charter.Version != "1.0.0" {
		t.Fatalf("version=%q, want 1.0.0", charter.Version)
	}
	if charter.TargetLevel != "G3" {
		t.Fatalf("target_level=%q, want G3", charter.TargetLevel)
	}
	if charter.Action.SystemOfRecord != "git_ci_release_ledger" {
		t.Fatalf("system_of_record=%q, want git_ci_release_ledger", charter.Action.SystemOfRecord)
	}
	if charter.Autonomy.OnUnknownOutcome != "hold_for_human" {
		t.Fatalf("on_unknown_outcome=%q, want hold_for_human", charter.Autonomy.OnUnknownOutcome)
	}
	if len(charter.Autonomy.Allow) == 0 || len(charter.Autonomy.RequireHuman) == 0 || len(charter.Autonomy.Forbid) == 0 {
		t.Fatalf("autonomy lists must all be non-empty")
	}
	if !charter.Modules.Privacy.Enabled || !charter.Modules.Privacy.BlockSecretEgress || len(charter.Modules.Privacy.RedactFields) == 0 {
		t.Fatalf("privacy module must enable secret redaction and egress blocking")
	}
	if len(charter.Tests.RequiredFaults) == 0 || charter.Tests.Runner.Kind != "go-test" {
		t.Fatalf("tests section incomplete: %+v", charter.Tests)
	}
	if len(charter.Coverage.CoveredPaths) == 0 || len(charter.Coverage.Exclusions) == 0 {
		t.Fatalf("coverage.covered_paths and coverage.exclusions must be non-empty")
	}

	lower := strings.ToLower(string(charterBytes))
	for _, banned := range []string{"safe", "guarantee", "proves", "certified", "100%"} {
		if strings.Contains(lower, banned) {
			t.Errorf("geometer.charter.json must not contain disallowed wording %q", banned)
		}
	}
}
