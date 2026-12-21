// Package builder implements a deterministic, offline, blank-canvas multi-leg
// rule and exit-target evaluator for user-authored risk definitions.
//
// All calculations use only the Go standard library, core/pricing (Black-76),
// and core/scenarios position kind definitions. There is no network, disk,
// clock, or random I/O. Every rule draft is user-authored tooling only and
// never constitutes market commentary or an endorsement.
package builder
