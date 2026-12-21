// Package claim implements the deterministic idempotency and placement-claim
// state machine per ADR 0006.
//
// Architectural boundary: pure Go stdlib only, zero I/O.
package claim

import "fmt"

// Step names a state-mutating checkout or refund step.
type Step string

const (
	StepReserveStock   Step = "reserve_stock"
	StepCapturePayment Step = "capture_payment"
	StepCommitOMSOrder Step = "commit_oms_order"
	StepIssueRefund    Step = "issue_refund"
)

// State is the lifecycle state of a durable placement claim.
type State string

const (
	StatePending        State = "pending"
	StateInFlight       State = "in_flight"
	StateCommitted      State = "committed"
	StateOutcomeUnknown State = "outcome_unknown"
	StateFailed         State = "failed"
)

// Key uniquely identifies a state-mutating operation.
type Key struct {
	Channel        string `json:"channel"`
	SessionID      string `json:"session_id"`
	Step           Step   `json:"step"`
	IdempotencyKey string `json:"idempotency_key"`
}

func (k Key) String() string {
	return fmt.Sprintf("%s:%s:%s:%s", k.Channel, k.SessionID, k.Step, k.IdempotencyKey)
}

// Validate checks that all key fields are non-empty.
func (k Key) Validate() error {
	if k.Channel == "" || k.SessionID == "" || k.Step == "" || k.IdempotencyKey == "" {
		return fmt.Errorf("claim: channel, session_id, step and idempotency_key are required")
	}
	return nil
}

// Decision tells the caller what to do when attempting a claimed step.
type Decision string

const (
	DecisionProceed            Decision = "proceed"
	DecisionReturnCached       Decision = "return_cached"
	DecisionOutcomeUnknownHold Decision = "outcome_unknown_hold"
	DecisionDuplicateInFlight  Decision = "duplicate_in_flight"
)

// Evaluate decides how to handle an incoming request given the existing claim state.
func Evaluate(exists bool, current State) Decision {
	if !exists {
		return DecisionProceed
	}
	switch current {
	case StateCommitted:
		return DecisionReturnCached
	case StateOutcomeUnknown:
		return DecisionOutcomeUnknownHold
	case StateInFlight, StatePending:
		return DecisionDuplicateInFlight
	case StateFailed:
		// A definitively failed attempt (before bytes left or explicit 4xx rejection) may be retried.
		return DecisionProceed
	default:
		return DecisionOutcomeUnknownHold
	}
}

// CanTransition enforces valid state-machine transitions.
func CanTransition(from, to State) bool {
	switch from {
	case StatePending:
		return to == StateInFlight || to == StateFailed
	case StateInFlight:
		return to == StateCommitted || to == StateOutcomeUnknown || to == StateFailed
	case StateOutcomeUnknown:
		return to == StateCommitted || to == StateFailed
	case StateFailed:
		return to == StateInFlight
	case StateCommitted:
		return false
	default:
		return false
	}
}
