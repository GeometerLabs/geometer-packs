// From dedun/core/calendar/helpers_test.go, 5 Dec 2026; changes: module path renamed.

package calendar

import (
	"testing"
	"time"
	_ "time/tzdata" // hermetic zone data: tests never depend on the host's zoneinfo
)

// instant parses an RFC 3339 literal; the literals in this package's tests are
// constants, so a malformed one is a programming error.
func instant(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}

func loadLoc(t testing.TB, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatalf("load location %q: %v", name, err)
	}
	return loc
}

func mustNew(t testing.TB, s Spec, loc *time.Location) Calendar {
	t.Helper()
	cal, err := New(s, loc)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return cal
}

func show(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func showAll(ivs []Interval) []string {
	out := make([]string, len(ivs))
	for i, iv := range ivs {
		out[i] = show(iv.Start) + " .. " + show(iv.End)
	}
	return out
}

func sameIntervals(got, want []Interval) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if !got[i].Start.Equal(want[i].Start) || !got[i].End.Equal(want[i].End) {
			return false
		}
	}
	return true
}

func iv(start, end string) Interval { return Interval{Start: instant(start), End: instant(end)} }

// onDays maps each weekday key given to a copy of the same sessions.
func onDays(sessions []SessionSpec, days ...string) map[string][]SessionSpec {
	m := make(map[string][]SessionSpec, len(days))
	for _, d := range days {
		m[d] = append([]SessionSpec(nil), sessions...)
	}
	return m
}

var (
	weekdays    = []string{"monday", "tuesday", "wednesday", "thursday", "friday"}
	sunToThu    = []string{"sunday", "monday", "tuesday", "wednesday", "thursday"}
	allWeekdays = []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}
)

// exchangeSpec is an exchange open 09:15-15:30 Asia/Kolkata, Monday to Friday,
// with two holidays, an early close, a special Sunday session and an
// explicitly closed Wednesday.
//
// 2026-01-05 is a Monday. India Standard Time is UTC+05:30 all year, so
// 09:15 local is 03:45Z, 15:30 is 10:00Z, 12:00 is 06:30Z, and the special
// 10:00-11:00 Sunday session is 04:30Z-05:30Z.
func exchangeSpec() Spec {
	return Spec{
		Kind:     KindSessions,
		TimeZone: "Asia/Kolkata",
		Weekly:   onDays([]SessionSpec{{Open: "09:15", Close: "15:30"}}, weekdays...),
		Holidays: []string{"2026-01-14", "2026-01-26"},
		Special: map[string][]SessionSpec{
			"2026-01-07": {},                                // Wednesday: closed, no sessions
			"2026-01-09": {{Open: "09:15", Close: "12:00"}}, // Friday: early close
			"2026-01-11": {{Open: "10:00", Close: "11:00"}}, // Sunday: special session
		},
	}
}

// overnightSpec is a venue open Sunday to Thursday 17:00 until 16:00 the next
// local day, in America/Chicago (UTC-6 in winter, UTC-5 in summer).
func overnightSpec() Spec {
	return Spec{
		Kind:     KindSessions,
		TimeZone: "America/Chicago",
		Weekly:   onDays([]SessionSpec{{Open: "17:00", Close: "16:00"}}, sunToThu...),
	}
}
