// From dedun/core/calendar/spec.go, 5 Dec 2026; changes: module path renamed.

package calendar

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// Kind selects the shape of a venue calendar.
type Kind string

const (
	// KindContinuous is a venue that is open at all times except its
	// maintenance windows.
	KindContinuous Kind = "continuous"
	// KindSessions is a venue with weekly session templates in a named time
	// zone, holidays and special days.
	KindSessions Kind = "sessions"
)

// Spec is the plain-data description of a venue calendar that reference data
// decodes into. Validate checks it; New builds a Calendar from it.
type Spec struct {
	// Kind is KindContinuous or KindSessions.
	Kind Kind `json:"kind"`
	// TimeZone is the IANA name of the venue's local time zone. It is required
	// for KindSessions and must be empty for KindContinuous.
	TimeZone string `json:"time_zone,omitempty"`
	// Weekly maps a lower-case weekday name ("monday" .. "sunday") to the
	// sessions that open on that weekday. A weekday with no entry has no
	// sessions.
	Weekly map[string][]SessionSpec `json:"weekly,omitempty"`
	// Holidays lists local dates ("2006-01-02") on which no weekly session
	// opens.
	Holidays []string `json:"holidays,omitempty"`
	// Special maps a local date ("2006-01-02") to the sessions that replace the
	// weekly sessions opening on that date. An empty list means the venue has
	// no session opening that day. A date must not also be a holiday.
	Special map[string][]SessionSpec `json:"special,omitempty"`
	// Maintenance lists one-off UTC closures. They apply to both kinds.
	Maintenance []WindowSpec `json:"maintenance,omitempty"`
}

// SessionSpec is one session in venue-local wall-clock time. Open and Close
// use the 24-hour "15:04" form. A Close at or before Open ends the session on
// the following local day (for example 17:00 to 16:00), and Close equal to
// Open is a 24-hour session.
type SessionSpec struct {
	Open  string `json:"open"`
	Close string `json:"close"`
}

// WindowSpec is a one-off closure over the UTC span [Start, End). Reason is
// informational only.
type WindowSpec struct {
	Start  time.Time `json:"start"`
	End    time.Time `json:"end"`
	Reason string    `json:"reason,omitempty"`
}

// Validate checks the spec without needing a time.Location. It rejects an
// unknown kind, a malformed or non-existent time or date, an unknown weekday
// key, overlapping sessions within one day, a duplicated holiday, a date that
// is both a holiday and a special day, a maintenance window whose End is not
// after its Start, a continuous spec that carries weekly sessions, holidays,
// special days or a time zone, and a sessions spec without a time zone. It
// does not check that TimeZone names a real zone; New does that against the
// location it is given. Every error wraps ErrInvalidSpec, and the first
// problem found is reported deterministically.
func (s Spec) Validate() error {
	_, err := s.plan()
	return err
}

const minutesPerDay = 24 * 60

// session is one local-time session in minutes after local midnight. A close at
// or before the open ends on the following local day.
type session struct {
	open, close int
}

// end returns the session end in minutes after the local midnight of the day
// the session opens, so it exceeds minutesPerDay for a midnight-crossing
// session.
func (s session) end() int {
	if s.close > s.open {
		return s.close
	}
	return s.close + minutesPerDay
}

func (s session) String() string {
	return fmt.Sprintf("%02d:%02d-%02d:%02d", s.open/60, s.open%60, s.close/60, s.close%60)
}

// plan is the location-independent, validated form of a Spec.
type plan struct {
	continuous bool
	weekly     [7][]session // indexed by time.Weekday
	holidays   map[civilDate]struct{}
	special    map[civilDate][]session
	cuts       []Interval // maintenance: sorted, merged, UTC
}

// plan validates the spec and compiles it. It is the single source of truth
// for Validate and New.
func (s Spec) plan() (plan, error) {
	var p plan
	switch s.Kind {
	case KindContinuous:
		p.continuous = true
		if len(s.Weekly) != 0 || len(s.Holidays) != 0 || len(s.Special) != 0 || s.TimeZone != "" {
			return plan{}, invalid("kind %q must not set time_zone, weekly, holidays or special", s.Kind)
		}
	case KindSessions:
		if s.TimeZone == "" {
			return plan{}, invalid("kind %q requires time_zone", s.Kind)
		}
		if err := s.planSessions(&p); err != nil {
			return plan{}, err
		}
	default:
		return plan{}, invalid("unknown kind %q (want %q or %q)", s.Kind, KindContinuous, KindSessions)
	}
	cuts, err := planMaintenance(s.Maintenance)
	if err != nil {
		return plan{}, err
	}
	p.cuts = cuts
	return p, nil
}

func (s Spec) planSessions(p *plan) error {
	for _, key := range slices.Sorted(maps.Keys(s.Weekly)) {
		wd, ok := parseWeekday(key)
		if !ok {
			return invalid("weekly: unknown weekday key %q (want \"monday\" .. \"sunday\")", key)
		}
		sessions, err := planDay(fmt.Sprintf("weekly %q", key), s.Weekly[key])
		if err != nil {
			return err
		}
		p.weekly[wd] = sessions
	}

	p.holidays = make(map[civilDate]struct{}, len(s.Holidays))
	for i, text := range s.Holidays {
		d, ok := parseDate(text)
		if !ok {
			return invalid("holidays[%d]: %q is not a valid local date (want 2006-01-02)", i, text)
		}
		if _, dup := p.holidays[d]; dup {
			return invalid("holidays[%d]: %q is listed twice", i, text)
		}
		p.holidays[d] = struct{}{}
	}

	p.special = make(map[civilDate][]session, len(s.Special))
	for _, key := range slices.Sorted(maps.Keys(s.Special)) {
		d, ok := parseDate(key)
		if !ok {
			return invalid("special: %q is not a valid local date (want 2006-01-02)", key)
		}
		if _, holiday := p.holidays[d]; holiday {
			return invalid("special: %q is also listed in holidays", key)
		}
		sessions, err := planDay(fmt.Sprintf("special %q", key), s.Special[key])
		if err != nil {
			return err
		}
		p.special[d] = sessions
	}
	return nil
}

// planDay parses the sessions of one day and checks they do not overlap.
// Sessions that merely touch (one closes when the next opens) are allowed. The
// result is sorted by open time.
func planDay(label string, specs []SessionSpec) ([]session, error) {
	sessions := make([]session, 0, len(specs))
	for i, sp := range specs {
		open, ok := parseClock(sp.Open)
		if !ok {
			return nil, invalid("%s: session %d: open %q is not a 24-hour HH:MM time", label, i, sp.Open)
		}
		closeAt, ok := parseClock(sp.Close)
		if !ok {
			return nil, invalid("%s: session %d: close %q is not a 24-hour HH:MM time", label, i, sp.Close)
		}
		sessions = append(sessions, session{open: open, close: closeAt})
	}
	slices.SortFunc(sessions, func(a, b session) int { return a.open - b.open })
	for i := 1; i < len(sessions); i++ {
		if sessions[i].open < sessions[i-1].end() {
			return nil, invalid("%s: session %s overlaps session %s", label, sessions[i], sessions[i-1])
		}
	}
	return sessions, nil
}

// planMaintenance validates the windows and returns them as sorted, merged UTC
// intervals. Overlapping or touching windows are merged.
func planMaintenance(specs []WindowSpec) ([]Interval, error) {
	cuts := make([]Interval, 0, len(specs))
	for i, w := range specs {
		if w.Start.IsZero() || w.End.IsZero() {
			return nil, invalid("maintenance[%d]: start and end are required", i)
		}
		if !w.Start.Before(w.End) {
			return nil, invalid("maintenance[%d]: end %s must be after start %s",
				i, w.End.UTC().Format(time.RFC3339), w.Start.UTC().Format(time.RFC3339))
		}
		cuts = append(cuts, Interval{Start: w.Start.UTC(), End: w.End.UTC()})
	}
	return mergeIntervals(cuts), nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidSpec, fmt.Sprintf(format, args...))
}

// parseClock parses a strict 24-hour "HH:MM" local time into minutes after
// midnight. "24:00" is not accepted; write "00:00" for a close at midnight.
func parseClock(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	hour, ok1 := twoDigits(s[0], s[1])
	minute, ok2 := twoDigits(s[3], s[4])
	if !ok1 || !ok2 || hour > 23 || minute > 59 {
		return 0, false
	}
	return hour*60 + minute, true
}

func twoDigits(a, b byte) (int, bool) {
	if a < '0' || a > '9' || b < '0' || b > '9' {
		return 0, false
	}
	return int(a-'0')*10 + int(b-'0'), true
}

// parseWeekday maps "monday" .. "sunday" (lower case only) to a time.Weekday.
func parseWeekday(key string) (time.Weekday, bool) {
	for wd := time.Sunday; wd <= time.Saturday; wd++ {
		if key == strings.ToLower(wd.String()) {
			return wd, true
		}
	}
	return 0, false
}
