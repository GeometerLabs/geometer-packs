package plugins

import (
	"testing"
	"time"
)

func refTime() time.Time {
	return time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
}

func cleanEnvelope() SignalEnvelope {
	return SignalEnvelope{
		ActionID:               "act-101",
		ActorID:                "agent-secops",
		Now:                    refTime(),
		Approvers:              []string{"alice@example.com"},
		AnchoredFacts:          []string{"fact:order_id=ORD-9", "fact:policy_v=3"},
		FilesChanged:           3,
		MaxAutonomousFiles:     10,
		UnaidedDrillsCompleted: 4,
		RequiredUnaidedDrills:  3,
		VerbatimSegments:       6,
		WordsPerMinute:         135,
		MaxCalmWordsPerMinute:  155,
		HumanDistanceMeters:    1.40,
		MinComfortMeters:       0.90,
		HardStopMeters:         0.45,
		ApproachSpeedMPS:       0.40,
		MaxApproachSpeedMPS:    0.80,
		VaultModeRequired:      true,
		VaultEncrypted:         true,
	}
}

func TestAllTenPluginsCatalogAndCleanEvaluation(t *testing.T) {
	all := AllPlugins()
	if len(all) != 10 {
		t.Fatalf("expected 10 plugins, got %d", len(all))
	}
	env := cleanEnvelope()
	for _, p := range all {
		got, ok := PluginByID(p.ID())
		if !ok || got.Title() == "" || got.Surface() == "" {
			t.Fatalf("plugin %q missing metadata", p.ID())
		}
		dec := p.Evaluate(env)
		if dec.Outcome != OutcomeAllow || dec.Place != PlaceGoesAhead {
			t.Fatalf("plugin %q expected allow/goes_ahead on clean envelope, got %s/%s (%s)", p.ID(), dec.Outcome, dec.Place, dec.Reason)
		}
	}
}

func TestFailClosedOnMissingEnvelopeFields(t *testing.T) {
	for _, p := range AllPlugins() {
		dec := p.Evaluate(SignalEnvelope{})
		if dec.Outcome != OutcomeDeny || dec.Place != PlaceStopped {
			t.Fatalf("plugin %q must fail closed on empty envelope, got %s", p.ID(), dec.Outcome)
		}
	}
}

func TestAntiRubberStampConsequenceConfirmationInLegibleHandoff(t *testing.T) {
	p := NewLegibleHandoff()
	now := refTime()
	env := cleanEnvelope()
	env.Irreversible = true
	env.RapidStreakCount = 6

	// Approval without ConsequenceConfirmed must still hold on rapid streak / irreversible call.
	env.Approval = &BoundApproval{
		ApprovalID:           "apr-1",
		ApproverID:           "alice@example.com",
		ActionID:             env.ActionID,
		ExpiresAt:            now.Add(10 * time.Minute),
		ConsequenceConfirmed: false,
	}
	held := p.Evaluate(env)
	if held.Outcome != OutcomeRequireHuman || held.Place != PlaceWaitsForPerson {
		t.Fatalf("expected waits_for_person without consequence confirmation, got %s", held.Outcome)
	}

	// Once ConsequenceConfirmed is true and bound to ActionID, it proceeds.
	env.Approval.ConsequenceConfirmed = true
	allowed := p.Evaluate(env)
	if allowed.Outcome != OutcomeAllow || allowed.Place != PlaceGoesAhead {
		t.Fatalf("expected goes_ahead with bound consequence confirmation, got %s (%s)", allowed.Outcome, allowed.Reason)
	}
}

func TestIndividualPluginBoundaries(t *testing.T) {
	// 1. PR Assumption Lens blocks path traversal and holds protected paths.
	env := cleanEnvelope()
	env.ProtectedPathsTouched = []string{"../secrets/prod.env"}
	if d := NewPRAssumptionLens().Evaluate(env); d.Outcome != OutcomeDeny {
		t.Fatalf("expected path traversal deny, got %s", d.Outcome)
	}

	// 5. Bracket Research refuses unanchored claims and holds attempted outlier collapse.
	env = cleanEnvelope()
	env.UnanchoredClaims = 2
	if d := NewBracketResearch().Evaluate(env); d.Outcome != OutcomeDeny {
		t.Fatalf("expected deny on unanchored claims, got %s", d.Outcome)
	}
	env.UnanchoredClaims = 0
	env.TranscriptOutliers = 1
	env.AttemptedCollapse = true
	if d := NewBracketResearch().Evaluate(env); d.Outcome != OutcomeRequireHuman {
		t.Fatalf("expected require_human on outlier collapse attempt, got %s", d.Outcome)
	}

	// 8. Voice Tempo Guard stops relational violations and holds rapid speech on hesitation.
	env = cleanEnvelope()
	env.RelationalViolation = "unapproved_medication_dosage_directive"
	if d := NewVoiceTempoGuard().Evaluate(env); d.Outcome != OutcomeDeny {
		t.Fatalf("expected deny on relational violation, got %s", d.Outcome)
	}
	env.RelationalViolation = ""
	env.SpeakerHesitations = 3
	env.WordsPerMinute = 190
	if d := NewVoiceTempoGuard().Evaluate(env); d.Outcome != OutcomeRequireHuman {
		t.Fatalf("expected require_human on hesitation + high WPM, got %s", d.Outcome)
	}

	// 9. Proxemic Sim stops on stale sensor or hard-stop breach.
	env = cleanEnvelope()
	env.HumanDistanceMeters = 0.30
	if d := NewProxemicAffordanceSim().Evaluate(env); d.Outcome != OutcomeDeny {
		t.Fatalf("expected deny inside hard peripersonal stop, got %s", d.Outcome)
	}

	// 10. Sovereign Second Brain stops unencrypted Vault writes and raw PII.
	env = cleanEnvelope()
	env.VaultEncrypted = false
	if d := NewSovereignSecondBrain().Evaluate(env); d.Outcome != OutcomeDeny {
		t.Fatalf("expected deny when vault encryption missing, got %s", d.Outcome)
	}
}

func TestPrebuiltCombosAndLatticeComposition(t *testing.T) {
	combos := PrebuiltCombos()
	if len(combos) != 4 {
		t.Fatalf("expected 4 prebuilt combos, got %d", len(combos))
	}

	// Clean envelope passes all 4 prebuilt combos.
	base := cleanEnvelope()
	for _, c := range combos {
		res := c.Evaluate(base)
		if res.Outcome != OutcomeAllow || res.Place != PlaceGoesAhead {
			t.Fatalf("combo %q failed on clean envelope: %s (%s)", c.ID, res.Outcome, res.Reason)
		}
	}

	// Earned Human Oversight holds when operator flight-check drills are below requirement,
	// even if Legible Handoff and Calm On-Call are both green!
	active, ok := ComboByID(ComboActiveOversight)
	if !ok {
		t.Fatal("missing active oversight combo")
	}
	staleOperator := cleanEnvelope()
	staleOperator.UnaidedDrillsCompleted = 1
	staleOperator.RequiredUnaidedDrills = 3
	res := active.Evaluate(staleOperator)
	if res.Outcome != OutcomeRequireHuman || res.Place != PlaceWaitsForPerson {
		t.Fatalf("expected Earned Oversight to hold when drills < required, got %s", res.Outcome)
	}
	if res.Counts["plugins_goes_ahead"] != 2 || res.Counts["plugins_waits_person"] != 1 {
		t.Fatalf("unexpected constituent counts: %+v", res.Counts)
	}

	// Embodied Service stops immediately if Voice Guard hits a relational violation,
	// dominating a require_human from Legible Handoff (stopped > waits_for_person > goes_ahead).
	embodied, ok := ComboByID(ComboEmbodiedService)
	if !ok {
		t.Fatal("missing embodied service combo")
	}
	mixed := cleanEnvelope()
	mixed.Assumptions = []string{"assumed_guest_room=12"} // would be require_human in Legible Handoff
	mixed.RelationalViolation = "unauthorized_financial_upsell"
	stopped := embodied.Evaluate(mixed)
	if stopped.Outcome != OutcomeDeny || stopped.Place != PlaceStopped {
		t.Fatalf("expected deny/stopped to dominate require_human, got %s", stopped.Outcome)
	}

	// Custom user-composed module works identically.
	custom, err := ComposeModules(
		"combo.custom-pr-truth",
		"Custom PR + Reality Anchor",
		"Checks both PR assumptions and RFC provenance.",
		NewPRAssumptionLens(),
		NewRealityAnchor(),
	)
	if err != nil {
		t.Fatalf("unexpected compose error: %v", err)
	}
	withEcho := cleanEnvelope()
	withEcho.SycophanticEchoes = 1
	customRes := custom.Evaluate(withEcho)
	if customRes.Outcome != OutcomeRequireHuman {
		t.Fatalf("expected custom combo require_human on sycophantic echo, got %s", customRes.Outcome)
	}
}
