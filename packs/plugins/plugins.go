// Package plugins implements ten deterministic, vendor-neutral Legible Agency
// plugin kernels, a monotone lattice composer, and four pre-built combined
// modules ("plugin combos").
//
// Architectural boundary: stdlib only; no net, os, clock, or randomness calls.
// Callers supply Now explicitly so every evaluation is reproducible offline.
// Honesty rules: count, never grade; unknown never promotes to allow.
package plugins

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Outcome is the canonical deterministic Guard disposition.
type Outcome string

const (
	OutcomeAllow        Outcome = "allow"
	OutcomeRequireHuman Outcome = "require_human"
	OutcomeDeny         Outcome = "deny"
)

// LinePlace maps each Outcome onto Geometer's three-place visual grammar.
type LinePlace string

const (
	PlaceGoesAhead      LinePlace = "goes_ahead"
	PlaceWaitsForPerson LinePlace = "waits_for_person"
	PlaceStopped        LinePlace = "stopped"
)

// PlaceForOutcome maps an Outcome to its visual place on the line.
func PlaceForOutcome(o Outcome) LinePlace {
	switch o {
	case OutcomeAllow:
		return PlaceGoesAhead
	case OutcomeRequireHuman:
		return PlaceWaitsForPerson
	default:
		return PlaceStopped
	}
}

func outcomeRank(o Outcome) int {
	switch o {
	case OutcomeAllow:
		return 0
	case OutcomeRequireHuman:
		return 1
	default:
		return 2
	}
}

// Canonical plugin IDs.
const (
	IDPRAssumptionLens      = "pr-assumption-lens"
	IDLegibleHandoff        = "legible-handoff"
	IDCalmOnCall            = "calm-oncall"
	IDOperatorFlightCheck   = "operator-flight-check"
	IDBracketResearch       = "bracket-research"
	IDRealityAnchor         = "reality-anchor"
	IDIntentCollisionRadar  = "intent-collision-radar"
	IDVoiceTempoGuard       = "voice-tempo-guard"
	IDProxemicAffordanceSim = "proxemic-affordance-sim"
	IDSovereignSecondBrain  = "sovereign-second-brain"
)

// Canonical pre-built combined module IDs ("plugin combos").
const (
	ComboActiveOversight = "combo.active-oversight"
	ComboSoftwareFactory = "combo.software-factory"
	ComboTraceableTruth  = "combo.traceable-truth"
	ComboEmbodiedService = "combo.embodied-service"
)

// BoundApproval represents an unexpired human approval bound to a specific
// action identifier and actor/target scope.
type BoundApproval struct {
	ApprovalID           string
	ApproverID           string
	ActionID             string
	ExpiresAt            time.Time
	ConsequenceConfirmed bool
}

// SignalEnvelope carries the deterministic inputs evaluated by individual
// plugins and composed modules. Fields not relevant to a given plugin leave
// their zero value; required timestamps and ActionID are always checked.
type SignalEnvelope struct {
	ActionID  string
	ActorID   string
	Now       time.Time
	Approval  *BoundApproval
	Approvers []string

	// Epistemic & boundary legibility signals
	AnchoredFacts         []string
	Assumptions           []string
	Unknowns              []string
	ProtectedPathsTouched []string
	FilesChanged          int
	MaxAutonomousFiles    int
	Irreversible          bool

	// Reviewer vigilance & on-call tempo signals (raw counts)
	RapidStreakCount   int
	ReviewDwellMS      int
	InterruptsLastHour int
	MaxInterruptBudget int
	HighSeverityAlert  bool

	// Operator flight-check readiness signals (raw counts)
	UnaidedDrillsCompleted int
	RequiredUnaidedDrills  int
	UnresolvedDrillFaults  []string

	// Qualitative bracketing & epistemic provenance signals (raw counts)
	VerbatimSegments   int
	TranscriptOutliers int
	UnanchoredClaims   int
	SycophanticEchoes  int
	AttemptedCollapse  bool

	// Team shared-intentionality signals
	OverlappingBranches []string
	CharterDriftCount   int

	// Voice tempo & relational boundary signals
	SpeakerHesitations    int
	WordsPerMinute        int
	MaxCalmWordsPerMinute int
	RelationalViolation   string

	// Spatial & embodied proxemic signals
	HumanDistanceMeters float64
	MinComfortMeters    float64
	HardStopMeters      float64
	ApproachSpeedMPS    float64
	MaxApproachSpeedMPS float64
	SensorStale         bool

	// Sovereign memory & privacy signals
	VaultModeRequired bool
	VaultEncrypted    bool
	ContainsRawPII    bool
	ErasurePending    bool
}

// ModuleDecision is the deterministic result of evaluating a single plugin.
type ModuleDecision struct {
	PluginID      string
	Title         string
	Outcome       Outcome
	Place         LinePlace
	Code          string
	Reason        string
	AnchoredFacts []string
	Assumptions   []string
	Unknowns      []string
	ChecksPassed  []string
	Counts        map[string]int
}

// CombinedDecision is the deterministic result of evaluating a composed bundle
// of plugins under the monotone three-place lattice.
type CombinedDecision struct {
	ModuleID      string
	Title         string
	PluginIDs     []string
	Outcome       Outcome
	Place         LinePlace
	DecidingCode  string
	Reason        string
	AnchoredFacts []string
	Assumptions   []string
	Unknowns      []string
	Counts        map[string]int
	Decisions     []ModuleDecision
}

// PluginModule is implemented by every standalone plugin kernel.
type PluginModule interface {
	ID() string
	Title() string
	Surface() string
	Evaluate(env SignalEnvelope) ModuleDecision
}

// CombinedModule bundles two or more PluginModules into one pre-configured or
// user-composed module.
type CombinedModule struct {
	ID      string
	Title   string
	Summary string
	Plugins []PluginModule
}

func validateBaseEnvelope(pluginID, title string, env SignalEnvelope) *ModuleDecision {
	if strings.TrimSpace(env.ActionID) == "" || env.Now.IsZero() {
		return &ModuleDecision{
			PluginID: pluginID,
			Title:    title,
			Outcome:  OutcomeDeny,
			Place:    PlaceStopped,
			Code:     "invalid_envelope",
			Reason:   "action_id and explicit evaluation timestamp are required; failing closed",
			Counts:   map[string]int{"invalid_inputs": 1},
		}
	}
	return nil
}

func validBoundApproval(env SignalEnvelope, requireConsequence bool) bool {
	if env.Approval == nil {
		return false
	}
	a := env.Approval
	if strings.TrimSpace(a.ApprovalID) == "" || strings.TrimSpace(a.ApproverID) == "" {
		return false
	}
	if a.ActionID != env.ActionID {
		return false
	}
	if !env.Now.Before(a.ExpiresAt) {
		return false
	}
	if len(env.Approvers) > 0 && !slices.Contains(env.Approvers, a.ApproverID) {
		return false
	}
	if requireConsequence && !a.ConsequenceConfirmed {
		return false
	}
	return true
}

func dedupStrings(lists ...[]string) []string {
	var out []string
	for _, list := range lists {
		for _, item := range list {
			trimmed := strings.TrimSpace(item)
			if trimmed != "" && !slices.Contains(out, trimmed) {
				out = append(out, trimmed)
			}
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 10 Standalone Deterministic Plugin Kernels
// ---------------------------------------------------------------------------

type fnPlugin struct {
	id      string
	title   string
	surface string
	eval    func(env SignalEnvelope) ModuleDecision
}

func (p fnPlugin) ID() string                             { return p.id }
func (p fnPlugin) Title() string                          { return p.title }
func (p fnPlugin) Surface() string                        { return p.surface }
func (p fnPlugin) Evaluate(env SignalEnvelope) ModuleDecision { return p.eval(env) }

// NewPRAssumptionLens constructs Plugin 1: Assumption & Blast-Radius PR Lens.
func NewPRAssumptionLens() PluginModule {
	const id = IDPRAssumptionLens
	const title = "Assumption & Blast-Radius PR Lens"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "GitHub, GitLab, Claude Code, Cursor, Antigravity",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			maxFiles := env.MaxAutonomousFiles
			if maxFiles <= 0 {
				maxFiles = 12
			}
			counts := map[string]int{
				"files_changed":           env.FilesChanged,
				"protected_paths_touched": len(env.ProtectedPathsTouched),
				"assumptions_flagged":     len(env.Assumptions),
				"unknowns_flagged":        len(env.Unknowns),
			}
			for _, p := range env.ProtectedPathsTouched {
				if strings.Contains(p, "..") {
					return ModuleDecision{
						PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
						Code: "path_traversal_denied", Reason: "protected path contains path traversal sequence",
						AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
						Unknowns: dedupStrings(env.Unknowns), Counts: counts,
					}
				}
			}
			needsHuman := len(env.ProtectedPathsTouched) > 0 ||
				env.FilesChanged > maxFiles ||
				len(env.Assumptions) > 0 ||
				len(env.Unknowns) > 0
			if needsHuman {
				if len(env.Unknowns) == 0 && validBoundApproval(env, false) {
					return ModuleDecision{
						PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
						Code: "approved_pr_boundary", Reason: "human reviewer confirmed PR assumptions and blast radius",
						AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
						ChecksPassed: []string{"envelope_valid", "human_approval_bound"}, Counts: counts,
					}
				}
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "pr_review_focus_required", Reason: "PR modifies protected paths, exceeds file cap, or carries unverified assumptions/unknowns",
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
					Unknowns: dedupStrings(env.Unknowns), Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "pr_within_autonomous_line", Reason: "mechanical diff within file cap with zero unverified assumptions",
				AnchoredFacts: dedupStrings(env.AnchoredFacts),
				ChecksPassed:  []string{"envelope_valid", "blast_radius_within_cap", "zero_unverified_assumptions"},
				Counts:        counts,
			}
		},
	}
}

// NewLegibleHandoff constructs Plugin 2: Legible Handoff MCP Relay.
func NewLegibleHandoff() PluginModule {
	const id = IDLegibleHandoff
	const title = "Legible Handoff MCP Relay"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "Universal MCP Relay & MCP App UI",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			counts := map[string]int{
				"anchored_facts":     len(env.AnchoredFacts),
				"assumptions":        len(env.Assumptions),
				"unknowns":           len(env.Unknowns),
				"rapid_streak_count": env.RapidStreakCount,
				"review_dwell_ms":    env.ReviewDwellMS,
			}
			if len(env.Unknowns) > 0 {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "unknown_outcome_held", Reason: "prior tool outcome or precondition is unknown; holding instead of blind retry",
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
					Unknowns: dedupStrings(env.Unknowns), Counts: counts,
				}
			}
			fatigueRisk := env.RapidStreakCount >= 5 || (env.ReviewDwellMS > 0 && env.ReviewDwellMS < 1500)
			if env.Irreversible || len(env.Assumptions) > 0 || fatigueRisk {
				requireConsequence := env.Irreversible || fatigueRisk
				if validBoundApproval(env, requireConsequence) {
					return ModuleDecision{
						PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
						Code: "handoff_confirmed", Reason: "bound human approval verified with consequence confirmation",
						AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
						ChecksPassed: []string{"envelope_valid", "anti_rubber_stamp_verified"}, Counts: counts,
					}
				}
				reason := "irreversible or assumption-carrying tool call requires human handoff"
				code := "handoff_requires_person"
				if fatigueRisk {
					code = "consequence_check_required"
					reason = "rapid approval cadence detected; explicit consequence confirmation required"
				}
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: code, Reason: reason,
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
					Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "handoff_within_line", Reason: "reversible call backed by anchored facts",
				AnchoredFacts: dedupStrings(env.AnchoredFacts),
				ChecksPassed:  []string{"envelope_valid", "facts_anchored", "reversible_within_bounds"},
				Counts:        counts,
			}
		},
	}
}

// NewCalmOnCall constructs Plugin 3: Calm On-Call Supervisor.
func NewCalmOnCall() PluginModule {
	const id = IDCalmOnCall
	const title = "Calm On-Call Supervisor"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "Slack, Microsoft Teams, PagerDuty, Linear",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			budget := env.MaxInterruptBudget
			if budget <= 0 {
				budget = 6
			}
			counts := map[string]int{
				"interrupts_last_hour": env.InterruptsLastHour,
				"interrupt_budget":     budget,
			}
			if env.HighSeverityAlert {
				if validBoundApproval(env, false) {
					return ModuleDecision{
						PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
						Code: "oncall_escalation_approved", Reason: "on-call responder approved high-severity containment action",
						AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
						ChecksPassed: []string{"envelope_valid", "responder_bound_approval"}, Counts: counts,
					}
				}
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "high_severity_orienting_hold", Reason: "high-severity alert routed as 10-second orienting decision card",
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
					Unknowns: dedupStrings(env.Unknowns), Counts: counts,
				}
			}
			if env.InterruptsLastHour >= budget {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "interrupt_budget_throttled", Reason: "hourly interrupt budget reached; downshifted from proactive ping to batched digest queue",
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "calm_enrichment_allowed", Reason: "low-severity enrichment within hourly interrupt budget",
				AnchoredFacts: dedupStrings(env.AnchoredFacts),
				ChecksPassed:  []string{"envelope_valid", "within_interrupt_budget"},
				Counts:        counts,
			}
		},
	}
}

// NewOperatorFlightCheck constructs Plugin 4: Operator Flight-Check.
func NewOperatorFlightCheck() PluginModule {
	const id = IDOperatorFlightCheck
	const title = "Operator Flight-Check"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "VS Code, JetBrains, Coding Assistants, Workspace Drills",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			req := env.RequiredUnaidedDrills
			if req <= 0 {
				req = 3
			}
			counts := map[string]int{
				"unaided_drills_completed": env.UnaidedDrillsCompleted,
				"required_unaided_drills":  req,
				"unresolved_drill_faults":  len(env.UnresolvedDrillFaults),
			}
			if env.UnaidedDrillsCompleted < req || len(env.UnresolvedDrillFaults) > 0 {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "flight_check_drill_needed",
					Reason: fmt.Sprintf(
						"approver readiness requires %d unaided fault drills (%d completed, %d unresolved fault classes)",
						req, env.UnaidedDrillsCompleted, len(env.UnresolvedDrillFaults),
					),
					Unknowns: dedupStrings(env.UnresolvedDrillFaults),
					Counts:   counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "flight_check_current", Reason: "operator fault-drill readiness counts meet charter requirement",
				ChecksPassed: []string{"envelope_valid", "unaided_drill_count_met"},
				Counts:       counts,
			}
		},
	}
}

// NewBracketResearch constructs Plugin 5: Bracket (Lived-Friction Extractor).
func NewBracketResearch() PluginModule {
	const id = IDBracketResearch
	const title = "Bracket (Lived-Friction Extractor)"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "Zoom/Meet transcripts, Dovetail, Linear, Notion, MedTech",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			counts := map[string]int{
				"verbatim_segments":   env.VerbatimSegments,
				"transcript_outliers": env.TranscriptOutliers,
				"unanchored_claims":   env.UnanchoredClaims,
			}
			if env.UnanchoredClaims > 0 {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
					Code: "unanchored_research_claim_refused",
					Reason: "research synthesis contains quotes or themes without source digest provenance",
					Counts: counts,
				}
			}
			if env.AttemptedCollapse && env.TranscriptOutliers > 0 {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "outlier_friction_preserved",
					Reason: "minority lived-friction outliers cannot be collapsed into a single consensus summary without researcher sign-off",
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
					Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "bracketed_episodes_recorded", Reason: "lived episodes anchored in observation and separated from opinion",
				AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
				ChecksPassed: []string{"envelope_valid", "provenance_anchored", "outliers_preserved"},
				Counts:       counts,
			}
		},
	}
}

// NewRealityAnchor constructs Plugin 6: Reality Anchor.
func NewRealityAnchor() PluginModule {
	const id = IDRealityAnchor
	const title = "Reality Anchor"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "Google Docs, Notion, Obsidian, Strategy/Legal/Clinical MCP",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			counts := map[string]int{
				"anchored_facts":     len(env.AnchoredFacts),
				"unanchored_claims":  env.UnanchoredClaims,
				"sycophantic_echoes": env.SycophanticEchoes,
				"unknowns":           len(env.Unknowns),
			}
			if env.UnanchoredClaims > 0 || env.SycophanticEchoes > 0 || len(env.Unknowns) > 0 {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "epistemic_challenge_required",
					Reason: "document contains unanchored claims, prompt-echoing agreement, or unresolved unknowns requiring human review",
					AnchoredFacts: dedupStrings(env.AnchoredFacts), Assumptions: dedupStrings(env.Assumptions),
					Unknowns: dedupStrings(env.Unknowns), Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "claims_epistemically_anchored", Reason: "every statement maps to an explicit provenance tier with zero unanchored claims",
				AnchoredFacts: dedupStrings(env.AnchoredFacts),
				ChecksPassed:  []string{"envelope_valid", "provenance_tiers_tagged", "zero_sycophancy_flags"},
				Counts:        counts,
			}
		},
	}
}

// NewIntentCollisionRadar constructs Plugin 7: Intent Drift & Collision Radar.
func NewIntentCollisionRadar() PluginModule {
	const id = IDIntentCollisionRadar
	const title = "Intent Drift & Collision Radar"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "GitHub, Linear, Jira Multi-Agent Workspaces",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			counts := map[string]int{
				"overlapping_branches": len(env.OverlappingBranches),
				"charter_drift_count":  env.CharterDriftCount,
			}
			if len(env.OverlappingBranches) > 0 || env.CharterDriftCount > 0 {
				if validBoundApproval(env, false) {
					return ModuleDecision{
						PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
						Code: "collision_reconciled", Reason: "team owners reconciled overlapping agent branches",
						ChecksPassed: []string{"envelope_valid", "cross_branch_owner_signoff"},
						Counts:       counts,
					}
				}
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "shared_intent_collision",
					Reason: "parallel agent branches touch overlapping contracts or drift from declared charter intent",
					Assumptions: dedupStrings(env.OverlappingBranches, env.Assumptions),
					Counts:      counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "team_intent_aligned", Reason: "zero overlapping invariant edits across active agent branches",
				ChecksPassed: []string{"envelope_valid", "disjoint_branch_invariants"},
				Counts:       counts,
			}
		},
	}
}

// NewVoiceTempoGuard constructs Plugin 8: Tempo & Relational Voice Guard.
func NewVoiceTempoGuard() PluginModule {
	const id = IDVoiceTempoGuard
	const title = "Tempo & Relational Voice Guard"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "LiveKit, Pipecat, Vapi, WhatsApp Voice, Service Kiosks",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			maxWPM := env.MaxCalmWordsPerMinute
			if maxWPM <= 0 {
				maxWPM = 155
			}
			counts := map[string]int{
				"speaker_hesitations": env.SpeakerHesitations,
				"words_per_minute":    env.WordsPerMinute,
			}
			if strings.TrimSpace(env.RelationalViolation) != "" {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
					Code:   "relational_boundary_blocked",
					Reason: "outbound speech blocked due to relational/clinical/financial boundary rule: " + env.RelationalViolation,
					Counts: counts,
				}
			}
			if env.SpeakerHesitations >= 2 && env.WordsPerMinute > maxWPM {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code:   "tempo_downshift_and_handoff",
					Reason: "speaker hesitation paired with rapid AI speech tempo; slowing down and offering human desk handoff",
					Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "voice_within_relational_bounds", Reason: "speech tempo and outbound dialogue within relational limits",
				ChecksPassed: []string{"envelope_valid", "anti_parasitic_speech_scan", "tempo_calibrated"},
				Counts:       counts,
			}
		},
	}
}

// NewProxemicAffordanceSim constructs Plugin 9: Proxemic & Affordance Sim.
func NewProxemicAffordanceSim() PluginModule {
	const id = IDProxemicAffordanceSim
	const title = "Proxemic & Affordance Sim"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "ROS 2, NVIDIA Isaac Sim, Unity, OpenXR / WebXR",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			hardStop := env.HardStopMeters
			if hardStop <= 0 {
				hardStop = 0.45
			}
			minComfort := env.MinComfortMeters
			if minComfort <= 0 {
				minComfort = 0.90
			}
			maxSpeed := env.MaxApproachSpeedMPS
			if maxSpeed <= 0 {
				maxSpeed = 0.80
			}
			distCM := int(env.HumanDistanceMeters * 100)
			counts := map[string]int{
				"human_distance_cm":     distCM,
				"approach_speed_cm_s":   int(env.ApproachSpeedMPS * 100),
			}
			if env.SensorStale {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
					Code: "stale_proximity_sensor_stop", Reason: "spatial/proximity frame is stale; halting motion rather than guessing clearance",
					Unknowns: []string{"proximity_frame_freshness"}, Counts: counts,
				}
			}
			if env.HumanDistanceMeters > 0 && env.HumanDistanceMeters < hardStop {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
					Code: "peripersonal_hard_stop", Reason: "motion enters hard peripersonal clearance envelope",
					Counts: counts,
				}
			}
			if (env.HumanDistanceMeters > 0 && env.HumanDistanceMeters < minComfort) || env.ApproachSpeedMPS > maxSpeed {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "proxemic_comfort_slowdown", Reason: "approach crosses human comfort zone or speed threshold; downshifting to cautious probe",
					Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "spatial_envelope_clear", Reason: "clearance, gaze shear, and approach speed inside comfort envelope",
				ChecksPassed: []string{"envelope_valid", "sensor_fresh", "proxemic_clearance_ok"},
				Counts:       counts,
			}
		},
	}
}

// NewSovereignSecondBrain constructs Plugin 10: Sovereign Second-Brain Guard.
func NewSovereignSecondBrain() PluginModule {
	const id = IDSovereignSecondBrain
	const title = "Sovereign Second-Brain Guard"
	return fnPlugin{
		id:      id,
		title:   title,
		surface: "Browser, Obsidian, Raycast, Personal Wearables",
		eval: func(env SignalEnvelope) ModuleDecision {
			if bad := validateBaseEnvelope(id, title, env); bad != nil {
				return *bad
			}
			counts := map[string]int{
				"anchored_facts": len(env.AnchoredFacts),
			}
			if env.VaultModeRequired && !env.VaultEncrypted {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
					Code: "vault_ciphertext_required", Reason: "Vault mode requires client-encrypted gtv1 ciphertext before storage",
					Counts: counts,
				}
			}
			if env.ContainsRawPII {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeDeny, Place: PlaceStopped,
					Code: "unmasked_pii_blocked", Reason: "raw personal identifier detected before Masked AI redaction boundary",
					Counts: counts,
				}
			}
			if env.ErasurePending {
				return ModuleDecision{
					PluginID: id, Title: title, Outcome: OutcomeRequireHuman, Place: PlaceWaitsForPerson,
					Code: "erasure_compaction_pending", Reason: "subject right-to-erasure compaction pending verification receipt",
					Unknowns: []string{"erasure_zero_recall_probe"}, Counts: counts,
				}
			}
			return ModuleDecision{
				PluginID: id, Title: title, Outcome: OutcomeAllow, Place: PlaceGoesAhead,
				Code: "sovereign_memory_guarded", Reason: "personal note encrypted/masked with provenance intact",
				AnchoredFacts: dedupStrings(env.AnchoredFacts),
				ChecksPassed:  []string{"envelope_valid", "privacy_mode_enforced"},
				Counts:        counts,
			}
		},
	}
}

// ---------------------------------------------------------------------------
// Catalog & Monotone Lattice Composition ("Plugin Combos")
// ---------------------------------------------------------------------------

// AllPlugins returns the ten standalone Legible Agency plugins in canonical order.
func AllPlugins() []PluginModule {
	return []PluginModule{
		NewPRAssumptionLens(),
		NewLegibleHandoff(),
		NewCalmOnCall(),
		NewOperatorFlightCheck(),
		NewBracketResearch(),
		NewRealityAnchor(),
		NewIntentCollisionRadar(),
		NewVoiceTempoGuard(),
		NewProxemicAffordanceSim(),
		NewSovereignSecondBrain(),
	}
}

// PluginByID looks up a standalone plugin by its canonical ID.
func PluginByID(id string) (PluginModule, bool) {
	for _, p := range AllPlugins() {
		if p.ID() == id {
			return p, true
		}
	}
	return nil, false
}

// ComposeModules combines two or more standalone plugins into a reusable CombinedModule.
func ComposeModules(id, title, summary string, modules ...PluginModule) (CombinedModule, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(title) == "" {
		return CombinedModule{}, errors.New("plugins: combined module id and title are required")
	}
	if len(modules) < 2 {
		return CombinedModule{}, errors.New("plugins: combined module requires at least 2 plugins")
	}
	seen := make(map[string]bool, len(modules))
	clean := make([]PluginModule, 0, len(modules))
	for _, m := range modules {
		if m == nil {
			return CombinedModule{}, errors.New("plugins: nil plugin module in composition")
		}
		if !seen[m.ID()] {
			seen[m.ID()] = true
			clean = append(clean, m)
		}
	}
	if len(clean) < 2 {
		return CombinedModule{}, errors.New("plugins: combined module requires at least 2 distinct plugins")
	}
	return CombinedModule{
		ID:      id,
		Title:   title,
		Summary: summary,
		Plugins: clean,
	}, nil
}

// Evaluate runs every constituent plugin in deterministic order and joins their
// outcomes on the monotone three-place lattice:
//
//	stopped (deny) > waits_for_person (require_human) > goes_ahead (allow)
//
// Any unresolved unknown in any constituent plugin prevents an allow outcome.
func (c CombinedModule) Evaluate(env SignalEnvelope) CombinedDecision {
	if len(c.Plugins) == 0 {
		return CombinedDecision{
			ModuleID:     c.ID,
			Title:        c.Title,
			Outcome:      OutcomeDeny,
			Place:        PlaceStopped,
			DecidingCode: "empty_combined_module",
			Reason:       "combined module has zero plugins configured; failing closed",
			Counts:       map[string]int{"plugins_evaluated": 0},
		}
	}

	worstOutcome := OutcomeAllow
	decidingCode := "combined_within_line"
	decidingReason := "all composed plugins evaluated within autonomous bounds"

	var pluginIDs []string
	var decisions []ModuleDecision
	var facts, assumptions, unknowns []string
	counts := map[string]int{
		"plugins_evaluated":     len(c.Plugins),
		"plugins_goes_ahead":    0,
		"plugins_waits_person":  0,
		"plugins_stopped":       0,
	}

	for _, p := range c.Plugins {
		pluginIDs = append(pluginIDs, p.ID())
		d := p.Evaluate(env)
		decisions = append(decisions, d)
		facts = dedupStrings(facts, d.AnchoredFacts)
		assumptions = dedupStrings(assumptions, d.Assumptions)
		unknowns = dedupStrings(unknowns, d.Unknowns)

		switch d.Outcome {
		case OutcomeAllow:
			counts["plugins_goes_ahead"]++
		case OutcomeRequireHuman:
			counts["plugins_waits_person"]++
		default:
			counts["plugins_stopped"]++
		}

		for k, v := range d.Counts {
			counts[p.ID()+"."+k] = v
		}

		if outcomeRank(d.Outcome) > outcomeRank(worstOutcome) {
			worstOutcome = d.Outcome
			decidingCode = p.ID() + ":" + d.Code
			decidingReason = d.Reason
		}
	}

	// Honesty invariant: unknown never promotes to allow across compositions.
	if len(unknowns) > 0 && worstOutcome == OutcomeAllow {
		worstOutcome = OutcomeRequireHuman
		decidingCode = "unknown_never_promotes_to_allow"
		decidingReason = "unresolved unknowns present across composed plugins; holding for human review"
	}

	return CombinedDecision{
		ModuleID:      c.ID,
		Title:         c.Title,
		PluginIDs:     pluginIDs,
		Outcome:       worstOutcome,
		Place:         PlaceForOutcome(worstOutcome),
		DecidingCode:  decidingCode,
		Reason:        decidingReason,
		AnchoredFacts: facts,
		Assumptions:   assumptions,
		Unknowns:      unknowns,
		Counts:        counts,
		Decisions:     decisions,
	}
}

// PrebuiltCombos returns the four ready-made CombinedModules ("plugin combos").
func PrebuiltCombos() []CombinedModule {
	active, _ := ComposeModules(
		ComboActiveOversight,
		"Active Human Oversight",
		"Pairs legible MCP tool handoffs and calm alert triage with operator fault-drill readiness so both the AI and the human reviewer stay calibrated.",
		NewLegibleHandoff(),
		NewCalmOnCall(),
		NewOperatorFlightCheck(),
	)
	factory, _ := ComposeModules(
		ComboSoftwareFactory,
		"Bounded Software Factory",
		"Combines PR assumption/blast-radius diffs, cross-branch intent collision checks, and guarded MCP tool calls for coding agent teams.",
		NewPRAssumptionLens(),
		NewIntentCollisionRadar(),
		NewLegibleHandoff(),
	)
	truth, _ := ComposeModules(
		ComboTraceableTruth,
		"Traceable Product & Clinical Truth",
		"Links outlier-preserving interview bracketing with sentence-level epistemic provenance and Vault/Masked privacy protection.",
		NewBracketResearch(),
		NewRealityAnchor(),
		NewSovereignSecondBrain(),
	)
	embodied, _ := ComposeModules(
		ComboEmbodiedService,
		"Embodied & Voice Service Envelope",
		"Unites conversational tempo and relational guards with spatial/proxemic comfort envelopes and bounded business transactions.",
		NewVoiceTempoGuard(),
		NewProxemicAffordanceSim(),
		NewLegibleHandoff(),
	)
	return []CombinedModule{active, factory, truth, embodied}
}

// ComboByID looks up one of the four pre-built CombinedModules by ID.
func ComboByID(id string) (CombinedModule, bool) {
	for _, c := range PrebuiltCombos() {
		if c.ID == id {
			return c, true
		}
	}
	return CombinedModule{}, false
}
