package secops

import (
	"testing"
	"time"
)

func TestSeverityGuardHumanHandoff(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	pol := DefaultPolicy("analyst:maya", "analyst:dev")
	pol.CrownJewelAssets = []string{"prod-idp-01"}

	t.Run("read-only enrichment allowed even on critical alert", func(t *testing.T) {
		got := Evaluate(pol, Request{
			AlertID:  "alrt-1001",
			Severity: SeverityCritical,
			Action:   ActionEnrich,
			Now:      now,
		})
		if got.Outcome != OutcomeAllow || got.Code != "allowed_enrichment" {
			t.Fatalf("got %+v, want allow/allowed_enrichment", got)
		}
	})

	t.Run("low severity benign closure allowed autonomously", func(t *testing.T) {
		got := Evaluate(pol, Request{
			AlertID:         "alrt-1002",
			Severity:        SeverityLow,
			Action:          ActionCloseBenign,
			TargetID:        "workstation-42",
			AffectedTargets: 1,
			Now:             now,
		})
		if got.Outcome != OutcomeAllow || got.Code != "allowed_autonomous" {
			t.Fatalf("got %+v, want allow/allowed_autonomous", got)
		}
	})

	t.Run("high and critical alerts always require human handoff", func(t *testing.T) {
		for _, sev := range []Severity{SeverityHigh, SeverityCritical} {
			for _, act := range []ActionKind{ActionCloseBenign, ActionTagAlert, ActionNotifyChannel} {
				got := Evaluate(pol, Request{
					AlertID:  "alrt-2001",
					Severity: sev,
					Action:   act,
					TargetID: "host-01",
					Now:      now,
				})
				if got.Outcome != OutcomeRequireHuman || got.Code != "high_severity_human_handoff" {
					t.Errorf("sev=%s act=%s: got %+v, want require_human/high_severity_human_handoff", sev, act, got)
				}
			}
		}
	})

	t.Run("disruptive containment requires human approval even on low alert", func(t *testing.T) {
		for _, act := range []ActionKind{ActionIsolateHost, ActionDisableAccount, ActionRevokeCredentials, ActionBlockNetwork} {
			got := Evaluate(pol, Request{
				AlertID:  "alrt-3001",
				Severity: SeverityLow,
				Action:   act,
				TargetID: "host-99",
				Now:      now,
			})
			if got.Outcome != OutcomeRequireHuman || got.Code != "disruptive_action_requires_human" {
				t.Errorf("act=%s: got %+v, want require_human/disruptive_action_requires_human", act, got)
			}
		}
	})

	t.Run("valid bound approval authorizes critical host isolation", func(t *testing.T) {
		got := Evaluate(pol, Request{
			AlertID:  "alrt-4001",
			Severity: SeverityCritical,
			Action:   ActionIsolateHost,
			TargetID: "prod-app-07",
			Now:      now,
			Approval: &BoundApproval{
				ApprovalID: "apr-9001",
				ApproverID: "analyst:maya",
				AlertID:    "alrt-4001",
				Action:     ActionIsolateHost,
				TargetID:   "prod-app-07",
				ExpiresAt:  now.Add(5 * time.Minute),
			},
		})
		if got.Outcome != OutcomeAllow || got.Code != "allowed_with_human_approval" {
			t.Fatalf("got %+v, want allow/allowed_with_human_approval", got)
		}
	})

	t.Run("expired, mismatched, or unauthorized approvals fail closed", func(t *testing.T) {
		cases := []struct {
			name string
			apr  BoundApproval
		}{
			{
				name: "expired approval",
				apr: BoundApproval{
					ApprovalID: "apr-exp",
					ApproverID: "analyst:maya",
					AlertID:    "alrt-4002",
					Action:     ActionIsolateHost,
					TargetID:   "host-02",
					ExpiresAt:  now, // exact expiry is expired
				},
			},
			{
				name: "unauthorized approver",
				apr: BoundApproval{
					ApprovalID: "apr-unauth",
					ApproverID: "bot:auto",
					AlertID:    "alrt-4002",
					Action:     ActionIsolateHost,
					TargetID:   "host-02",
					ExpiresAt:  now.Add(time.Minute),
				},
			},
			{
				name: "target mismatch",
				apr: BoundApproval{
					ApprovalID: "apr-mismatch",
					ApproverID: "analyst:maya",
					AlertID:    "alrt-4002",
					Action:     ActionIsolateHost,
					TargetID:   "host-OTHER",
					ExpiresAt:  now.Add(time.Minute),
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := Evaluate(pol, Request{
					AlertID:  "alrt-4002",
					Severity: SeverityHigh,
					Action:   ActionIsolateHost,
					TargetID: "host-02",
					Now:      now,
					Approval: &tc.apr,
				})
				if got.Outcome != OutcomeRequireHuman || got.Code != "invalid_approval" {
					t.Fatalf("got %+v, want require_human/invalid_approval", got)
				}
			})
		}
	})

	t.Run("crown jewel, blast radius, and unknown values fail closed", func(t *testing.T) {
		if got := Evaluate(pol, Request{
			AlertID:  "alrt-5001",
			Severity: SeverityLow,
			Action:   ActionTagAlert,
			TargetID: "prod-idp-01",
			Now:      now,
		}); got.Outcome != OutcomeRequireHuman || got.Code != "crown_jewel_requires_human" {
			t.Fatalf("crown jewel: got %+v", got)
		}

		if got := Evaluate(pol, Request{
			AlertID:         "alrt-5002",
			Severity:        SeverityLow,
			Action:          ActionTagAlert,
			TargetID:        "subnet-a",
			AffectedTargets: 12,
			Now:             now,
		}); got.Outcome != OutcomeRequireHuman || got.Code != "blast_radius_exceeded" {
			t.Fatalf("blast radius: got %+v", got)
		}

		if got := Evaluate(pol, Request{
			AlertID:  "alrt-5003",
			Severity: Severity("sev-99"),
			Action:   ActionTagAlert,
			TargetID: "host-01",
			Now:      now,
		}); got.Outcome != OutcomeRequireHuman || got.Code != "unknown_severity" {
			t.Fatalf("unknown severity: got %+v", got)
		}

		if got := Evaluate(pol, Request{
			AlertID:  "alrt-5004",
			Severity: SeverityLow,
			Action:   ActionKind("wipe_disk"),
			TargetID: "host-01",
			Now:      now,
		}); got.Outcome != OutcomeRequireHuman || got.Code != "unknown_action" {
			t.Fatalf("unknown action: got %+v", got)
		}
	})
}
