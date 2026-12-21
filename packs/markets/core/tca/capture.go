// From fairstake/trader/pkg/tca/capture.go, 6 Dec 2026; changes: moved into
// core/tca, removed external marketcal dependency in favor of pure fixed-zone
// IST session close plus general OpportunityEndAt for global venues.
package tca

import (
	"time"
)

// istZone is India Standard Time (UTC+05:30). India has no daylight saving
// time, so a fixed zone stays 100% pure without time.LoadLocation.
var istZone = time.FixedZone("IST", 5*3600+30*60)

// LegBenchmark is the immutable benchmark snapshot of one leg of an order,
// taken when the execution engine receives the order. It is stored once and
// never updated.
type LegBenchmark struct {
	OrderID  string
	LegPos   int // 0-based position of the leg in the order
	UserID   string
	Symbol   string
	Currency string
	Segment  Segment
	Side     Side
	Units    int

	ReceivedAt time.Time
	// Arrival is the server-side quote at receipt, or unknown with the reason.
	Arrival Benchmark
	// Decision is known only from verifiable decision evidence, never from a
	// client-supplied price.
	Decision Benchmark
	// ClaimedEvidenceID is an optional client-supplied decision evidence id.
	// It is a claim, not evidence, and is never used as a price.
	ClaimedEvidenceID string
	// DecidedAt and ApprovedAt come from the same evidence; nil without it.
	DecidedAt, ApprovedAt *time.Time
	// OpportunityEndAt is the end of the window the unexecuted quantity's
	// opportunity cost is measured to, declared at receipt.
	OpportunityEndAt *time.Time
}

// NoDecisionEvidence is the reason recorded while no verifiable decision
// evidence source is wired.
const NoDecisionEvidence = "no verifiable decision evidence: client-sent prices are not trusted, and no durable decision-evidence source is configured"

// OpportunityEnd is the predeclared end of the opportunity-cost window for an
// NSE/BSE order received at received: horizon after receipt, capped at that
// IST day's 15:30 session close (and never before receipt).
func OpportunityEnd(received time.Time, horizon time.Duration) time.Time {
	t := received.In(istZone)
	sessionClose := time.Date(t.Year(), t.Month(), t.Day(), 15, 30, 0, 0, istZone)
	return OpportunityEndAt(received, horizon, sessionClose)
}

// OpportunityEndAt is the predeclared end of the opportunity-cost window for
// any global venue: horizon after received, capped at sessionClose (when
// non-zero), and never before received.
func OpportunityEndAt(received time.Time, horizon time.Duration, sessionClose time.Time) time.Time {
	end := received.Add(horizon)
	if !sessionClose.IsZero() && sessionClose.Before(end) {
		end = sessionClose
	}
	if end.Before(received) {
		return received.UTC()
	}
	return end.UTC()
}
