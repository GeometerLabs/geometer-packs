// From dedun/core/calendar/property_test.go, 5 Dec 2026; changes: module path renamed.

package calendar

import (
	"testing"
	"time"
)

// checkSamples verifies the relationships between IsOpen, NextOpen, NextClose
// and Sessions at the n instants from + i*step. Everything is derived from the
// calendar's own IsOpen at the sampled instants, so the checks hold for any
// Calendar and need no hand-computed expectations.
func checkSamples(t *testing.T, cal Calendar, from time.Time, n int, step time.Duration) {
	t.Helper()
	ts := make([]time.Time, n)
	open := make([]bool, n)
	for i := range ts {
		ts[i] = from.Add(time.Duration(i) * step)
		open[i] = cal.IsOpen(ts[i])
	}
	// firstOpenAtOrAfter[i] / firstClosedAtOrAfter[i] are the index of the first
	// sampled open / closed instant at or after i, or -1.
	firstOpen := make([]int, n+1)
	firstClosed := make([]int, n+1)
	firstOpen[n], firstClosed[n] = -1, -1
	for i := n - 1; i >= 0; i-- {
		firstOpen[i], firstClosed[i] = firstOpen[i+1], firstClosed[i+1]
		if open[i] {
			firstOpen[i] = i
		} else {
			firstClosed[i] = i
		}
	}

	var sawOpen, sawClosed bool
	for i, at := range ts {
		sawOpen = sawOpen || open[i]
		sawClosed = sawClosed || !open[i]

		next, nextOK := cal.NextOpen(at)
		if open[i] {
			if !nextOK || !next.Equal(at) {
				t.Fatalf("NextOpen(%s) = %s, %v while open, want t itself", show(at), show(next), nextOK)
			}
		} else if nextOK {
			if !next.After(at) {
				t.Fatalf("NextOpen(%s) = %s is not after a closed instant", show(at), show(next))
			}
			if !cal.IsOpen(next) {
				t.Fatalf("NextOpen(%s) = %s but the venue is closed there", show(at), show(next))
			}
			if cal.IsOpen(next.Add(-time.Nanosecond)) {
				t.Fatalf("NextOpen(%s) = %s but the venue is already open a nanosecond earlier", show(at), show(next))
			}
		}
		if j := firstOpen[i]; j >= 0 {
			if !nextOK {
				t.Fatalf("NextOpen(%s) not found though %s is open", show(at), show(ts[j]))
			}
			if next.After(ts[j]) {
				t.Fatalf("NextOpen(%s) = %s skips the open sample %s", show(at), show(next), show(ts[j]))
			}
		}

		end, endOK := cal.NextClose(at)
		if endOK {
			if !end.After(at) {
				t.Fatalf("NextClose(%s) = %s is not after t", show(at), show(end))
			}
			if cal.IsOpen(end) {
				t.Fatalf("NextClose(%s) = %s but the venue is open there", show(at), show(end))
			}
			if !cal.IsOpen(end.Add(-time.Nanosecond)) {
				t.Fatalf("NextClose(%s) = %s but the venue was not open just before", show(at), show(end))
			}
			if !open[i] && nextOK {
				if !end.After(next) {
					t.Fatalf("NextClose(%s) = %s is not after NextOpen %s", show(at), show(end), show(next))
				}
				if again, ok := cal.NextClose(next); !ok || !again.Equal(end) {
					t.Fatalf("NextClose(%s) = %s but NextClose(NextOpen) = %s, %v", show(at), show(end), show(again), ok)
				}
			}
			if open[i] {
				// The period containing t is unbroken until its end: no sampled
				// closed instant in [t, end).
				if j := firstClosed[i]; j >= 0 && end.After(ts[j]) {
					t.Fatalf("NextClose(%s) = %s but %s is closed", show(at), show(end), show(ts[j]))
				}
			}
		} else if open[i] {
			// An open period with no reported end must not close during the sample.
			if j := firstClosed[i]; j >= 0 {
				t.Fatalf("NextClose(%s) not found though %s is closed", show(at), show(ts[j]))
			}
		}
	}
	if !sawOpen || !sawClosed {
		t.Fatalf("sample range is uninteresting: sawOpen=%v sawClosed=%v", sawOpen, sawClosed)
	}

	// Sessions over the whole range agrees with IsOpen at every sample.
	end := from.Add(time.Duration(n) * step)
	ivs, err := cal.Sessions(from, end)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	for k, i := range ivs {
		if !i.Start.Before(i.End) || i.Start.Before(from) || i.End.After(end) {
			t.Fatalf("interval %d is malformed or outside [from, to): %v", k, showAll([]Interval{i}))
		}
		if k > 0 && !ivs[k-1].End.Before(i.Start) {
			t.Fatalf("intervals %d and %d are not separated by a gap: %v", k-1, k, showAll(ivs[k-1:k+1]))
		}
	}
	k := 0
	for i, at := range ts {
		for k < len(ivs) && !at.Before(ivs[k].End) {
			k++
		}
		inSession := k < len(ivs) && ivs[k].Contains(at)
		if inSession != open[i] {
			t.Fatalf("at %s: Sessions says open=%v, IsOpen says %v", show(at), inSession, open[i])
		}
	}
}

func TestPropertiesAcrossDSTChange(t *testing.T) {
	chicago := loadLoc(t, "America/Chicago")
	kolkata := loadLoc(t, "Asia/Kolkata")
	const step = 7 * time.Minute
	const n = 3 * 7 * 24 * 60 / 7 // three weeks

	withMaintenance := overnightSpec()
	withMaintenance.Maintenance = []WindowSpec{
		{Start: instant("2026-03-10T14:00:00Z"), End: instant("2026-03-10T15:30:00Z")},
		{Start: instant("2026-03-11T20:30:00Z"), End: instant("2026-03-11T22:30:00Z")},
		{Start: instant("2026-03-14T00:00:00Z"), End: instant("2026-03-16T00:00:00Z")},
	}
	lunch := Spec{
		Kind: KindSessions, TimeZone: "America/Chicago",
		Weekly:   onDays([]SessionSpec{{Open: "08:30", Close: "12:00"}, {Open: "13:00", Close: "15:00"}}, weekdays...),
		Holidays: []string{"2026-03-12"},
		Special:  map[string][]SessionSpec{"2026-03-08": {{Open: "01:00", Close: "01:45"}, {Open: "03:00", Close: "05:00"}}},
	}
	continuous := Spec{Kind: KindContinuous, Maintenance: []WindowSpec{
		{Start: instant("2026-03-03T10:00:00Z"), End: instant("2026-03-03T10:30:00Z")},
		{Start: instant("2026-03-08T07:00:00Z"), End: instant("2026-03-08T09:00:00Z")},
		{Start: instant("2026-03-20T00:00:00Z"), End: instant("2026-03-20T00:01:00Z")},
	}}

	cases := []struct {
		name string
		spec Spec
		loc  *time.Location
		from string
	}{
		{"overnight, spring-forward", overnightSpec(), chicago, "2026-03-01T00:00:00Z"},
		{"overnight with maintenance, spring-forward", withMaintenance, chicago, "2026-03-01T00:00:00Z"},
		{"overnight, fall-back", overnightSpec(), chicago, "2026-10-25T00:00:00Z"},
		{"daytime with lunch break and holiday", lunch, chicago, "2026-03-01T00:00:00Z"},
		{"exchange with special days", exchangeSpec(), kolkata, "2026-01-04T00:00:00Z"},
		{"exchange with holidays", exchangeSpec(), kolkata, "2026-01-12T00:00:00Z"},
		{"continuous with maintenance", continuous, nil, "2026-03-01T00:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			checkSamples(t, mustNew(t, c.spec, c.loc), instant(c.from), n, step)
		})
	}
}

// The calendar must not depend on the wall clock or on how an instant is
// expressed: the same instant in different locations gets the same answer.
func TestInstantRepresentationDoesNotMatter(t *testing.T) {
	cal := mustNew(t, overnightSpec(), loadLoc(t, "America/Chicago"))
	zones := []*time.Location{time.UTC, loadLoc(t, "Asia/Tokyo"), loadLoc(t, "America/Chicago"), time.FixedZone("odd", -(3*3600 + 1800))}
	start := instant("2026-03-06T00:00:00Z")
	for i := 0; i < 24*7*4; i++ {
		at := start.Add(time.Duration(i) * 15 * time.Minute)
		wantOpen := cal.IsOpen(at)
		wantNext, wantNextOK := cal.NextOpen(at)
		wantClose, wantCloseOK := cal.NextClose(at)
		for _, z := range zones {
			local := at.In(z)
			if got := cal.IsOpen(local); got != wantOpen {
				t.Fatalf("IsOpen(%s in %s) = %v, want %v", show(at), z, got, wantOpen)
			}
			if got, ok := cal.NextOpen(local); ok != wantNextOK || !got.Equal(wantNext) {
				t.Fatalf("NextOpen(%s in %s) = %s, %v, want %s, %v", show(at), z, show(got), ok, show(wantNext), wantNextOK)
			}
			if got, ok := cal.NextClose(local); ok != wantCloseOK || !got.Equal(wantClose) {
				t.Fatalf("NextClose(%s in %s) = %s, %v, want %s, %v", show(at), z, show(got), ok, show(wantClose), wantCloseOK)
			}
		}
	}
}

// fuzzCalendars builds the small calendars the fuzz target exercises: a
// daytime exchange with a lunch break, a holiday and a special day, a
// midnight-crossing venue with maintenance, and a continuous venue.
func fuzzCalendars(t testing.TB) []Calendar {
	t.Helper()
	exchange := Spec{
		Kind: KindSessions, TimeZone: "Asia/Kolkata",
		Weekly:   onDays([]SessionSpec{{Open: "09:15", Close: "12:30"}, {Open: "13:30", Close: "15:30"}}, weekdays...),
		Holidays: []string{"2026-01-26", "2027-03-04"},
		Special:  map[string][]SessionSpec{"2026-11-08": {{Open: "18:15", Close: "19:15"}}},
	}
	overnight := overnightSpec()
	overnight.Maintenance = []WindowSpec{
		{Start: instant("2026-03-10T14:00:00Z"), End: instant("2026-03-10T15:30:00Z")},
		{Start: instant("2026-11-01T23:00:00Z"), End: instant("2026-11-02T03:00:00Z")},
	}
	continuous := Spec{Kind: KindContinuous, Maintenance: []WindowSpec{
		{Start: instant("2026-06-01T00:00:00Z"), End: instant("2026-06-01T06:00:00Z")},
	}}
	return []Calendar{
		mustNew(t, exchange, loadLoc(t, "Asia/Kolkata")),
		mustNew(t, overnight, loadLoc(t, "America/Chicago")),
		mustNew(t, continuous, nil),
	}
}

// checkInstant verifies the invariants that must hold at any single instant.
func checkInstant(t *testing.T, cal Calendar, at time.Time) {
	t.Helper()
	open := cal.IsOpen(at)
	next, nextOK := cal.NextOpen(at)
	end, endOK := cal.NextClose(at)

	if open {
		if !nextOK || !next.Equal(at) {
			t.Fatalf("NextOpen(%s) = %s, %v while open", show(at), show(next), nextOK)
		}
	} else if nextOK {
		if !next.After(at) || !cal.IsOpen(next) || cal.IsOpen(next.Add(-time.Nanosecond)) {
			t.Fatalf("NextOpen(%s) = %s is not the first open instant after a closed one", show(at), show(next))
		}
	}
	if endOK {
		if !end.After(at) || cal.IsOpen(end) || !cal.IsOpen(end.Add(-time.Nanosecond)) {
			t.Fatalf("NextClose(%s) = %s is not the end of an open period", show(at), show(end))
		}
		if !open && nextOK && !end.After(next) {
			t.Fatalf("NextClose(%s) = %s is not after NextOpen %s", show(at), show(end), show(next))
		}
	}

	// A three-day window agrees with the point queries.
	ivs, err := cal.Sessions(at, at.Add(72*time.Hour))
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if got := len(ivs) > 0 && ivs[0].Contains(at); got != open {
		t.Fatalf("at %s: Sessions says open=%v, IsOpen says %v", show(at), got, open)
	}
	if open && len(ivs) > 0 {
		if !ivs[0].Start.Equal(at) {
			t.Fatalf("at %s: first interval starts at %s, want the query instant", show(at), show(ivs[0].Start))
		}
		if endOK && end.Before(at.Add(72*time.Hour)) && !ivs[0].End.Equal(end) {
			t.Fatalf("at %s: first interval ends at %s but NextClose is %s", show(at), show(ivs[0].End), show(end))
		}
	}
	if !open && nextOK && next.Before(at.Add(72*time.Hour)) {
		if len(ivs) == 0 || !ivs[0].Start.Equal(next) {
			t.Fatalf("at %s: first interval is %v, want it to start at NextOpen %s", show(at), showAll(ivs), show(next))
		}
	}
}

func FuzzCalendarInvariants(f *testing.F) {
	calendars := fuzzCalendars(f)

	f.Add(int64(1767225600), int64(0))           // 2026-01-01T00:00:00Z
	f.Add(int64(1772956799), int64(999_999_999)) // 2026-03-08T07:59:59.999999999Z, just before spring-forward
	f.Add(int64(1772956800), int64(0))           // 2026-03-08T08:00:00Z, the transition
	f.Add(int64(1793512800), int64(0))           // 2026-11-01T06:00:00Z, inside the fall-back hour
	f.Add(int64(1793516400), int64(500))         // 2026-11-01T07:00:00Z
	f.Add(int64(1767587400), int64(0))           // 2026-01-05T04:30:00Z, inside an exchange session
	f.Add(int64(1780272000), int64(0))           // 2026-06-01T00:00:00Z, start of continuous maintenance
	f.Add(int64(-1), int64(-1))                  // negative inputs are folded into range
	f.Add(int64(1<<62), int64(1<<62))            // huge inputs are folded into range

	// The fuzzed instant is bounded to 2020-01-01 .. 2030-01-01 so the zone
	// rules and the fixed holiday/maintenance data are all in play.
	const lo = int64(1577836800)
	const span = int64(10 * 365 * 24 * 3600)
	f.Fuzz(func(t *testing.T, sec, nsec int64) {
		sec = lo + ((sec%span)+span)%span
		nsec = ((nsec % 1_000_000_000) + 1_000_000_000) % 1_000_000_000
		at := time.Unix(sec, nsec).UTC()
		for _, cal := range calendars {
			checkInstant(t, cal, at)
		}
	})
}
