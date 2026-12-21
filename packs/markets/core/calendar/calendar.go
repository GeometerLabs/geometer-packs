// From dedun/core/calendar/calendar.go, 5 Dec 2026; changes: module path renamed.

// Package calendar turns validated, plain-data venue trading calendars into
// objects that answer session questions: is the venue open at an instant, when
// does it next open, when does it next close, and which open intervals fall in
// a range.
//
// Two shapes of venue are supported. A continuous venue is open at all times
// except explicit one-off maintenance windows. A session venue has weekly
// session templates in a named IANA time zone, a list of holidays (local dates
// with no sessions) and special days (a local date mapped to its own list of
// sessions, replacing that date's weekly sessions). Maintenance windows apply
// to both shapes and are subtracted from open time.
//
// Invariants:
//   - The package is pure and deterministic: it never reads the clock, the
//     environment or the time-zone database. Callers resolve the *time.Location
//     and pass it to New; every query takes the instant it is asked about.
//   - Open time is half-open: an interval [Start, End) contains Start but not
//     End. Every instant returned by a Calendar is in UTC.
//   - Adjacent and overlapping open periods are merged, so NextClose never
//     returns an instant at which the venue is still open.
//   - Every search is bounded by Horizon, so a calendar with no sessions
//     answers "not found" instead of looping.
//   - A built Calendar is immutable and safe for concurrent use.
package calendar

import (
	"errors"
	"time"
)

// Horizon bounds every forward search and the span of a Sessions query. NextOpen
// and NextClose report ok=false when the answer would lie more than Horizon
// after the queried instant, and Sessions rejects ranges longer than Horizon.
// It is long enough to cross any realistic run of closures (a year of
// holidays plus slack) while keeping each query's cost bounded.
const Horizon = 400 * 24 * time.Hour

// ErrInvalidSpec is wrapped by every error that reports a malformed Spec or a
// location that does not match the Spec. Test for it with errors.Is.
var ErrInvalidSpec = errors.New("calendar: invalid spec")

// Interval is a half-open UTC span [Start, End).
type Interval struct {
	Start, End time.Time
}

// Contains reports whether t lies in [Start, End).
func (i Interval) Contains(t time.Time) bool {
	return !t.Before(i.Start) && t.Before(i.End)
}

// Calendar answers when a venue is open. All inputs are instants and all
// outputs are in UTC.
type Calendar interface {
	// IsOpen reports whether the venue is open at t. The start of an open
	// period is open; its end is closed.
	IsOpen(t time.Time) bool

	// NextOpen returns the earliest instant >= t at which the venue is open
	// (t itself, in UTC, if the venue is open at t). ok is false if no open
	// period starts within Horizon of t.
	NextOpen(t time.Time) (next time.Time, ok bool)

	// NextClose returns the end of the open period containing t or, if the
	// venue is closed at t, the end of the next open period. Adjacent and
	// overlapping sessions are merged, so the venue is never open at the
	// returned instant. ok is false if that period does not start within
	// Horizon of t or has not ended by t+Horizon. In particular a continuous
	// venue with no maintenance window within Horizon of t never closes, and
	// NextClose reports ok=false.
	NextClose(t time.Time) (next time.Time, ok bool)

	// Sessions returns the merged open intervals overlapping [from, to),
	// clipped to [from, to), in ascending order. It returns an error if to is
	// before from or if to-from exceeds Horizon.
	Sessions(from, to time.Time) ([]Interval, error)
}
