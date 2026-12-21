// From dedun/core/calendar/calendar_test.go, 5 Dec 2026; changes: module path renamed.

package calendar

import (
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestIntervalContains(t *testing.T) {
	i := iv("2026-01-05T10:00:00Z", "2026-01-05T11:00:00Z")
	cases := []struct {
		at   string
		want bool
	}{
		{"2026-01-05T09:59:59.999999999Z", false},
		{"2026-01-05T10:00:00Z", true},
		{"2026-01-05T10:59:59.999999999Z", true},
		{"2026-01-05T11:00:00Z", false},
	}
	for _, c := range cases {
		if got := i.Contains(instant(c.at)); got != c.want {
			t.Errorf("Contains(%s) = %v, want %v", c.at, got, c.want)
		}
	}
}

func TestContinuousWithMaintenance(t *testing.T) {
	cal := mustNew(t, Spec{
		Kind: KindContinuous,
		Maintenance: []WindowSpec{
			{Start: instant("2026-02-01T10:00:00Z"), End: instant("2026-02-01T11:00:00Z"), Reason: "upgrade"},
			{Start: instant("2026-02-10T00:00:00Z"), End: instant("2026-02-10T06:00:00Z")},
		},
	}, nil)

	open := []struct {
		at   string
		want bool
	}{
		{"2026-01-01T00:00:00Z", true},
		{"2026-02-01T09:59:59.999999999Z", true},
		{"2026-02-01T10:00:00Z", false},
		{"2026-02-01T10:59:59.999999999Z", false},
		{"2026-02-01T11:00:00Z", true},
		{"2026-02-10T03:00:00Z", false},
		{"2026-02-10T06:00:00Z", true},
		{"2031-07-04T12:34:56Z", true},
	}
	for _, c := range open {
		if got := cal.IsOpen(instant(c.at)); got != c.want {
			t.Errorf("IsOpen(%s) = %v, want %v", c.at, got, c.want)
		}
	}

	next := []struct {
		name      string
		at        string
		wantOpen  string
		wantClose string // empty means the venue never closes again
	}{
		{"open before window", "2026-02-01T09:00:00Z", "2026-02-01T09:00:00Z", "2026-02-01T10:00:00Z"},
		{"inside window", "2026-02-01T10:30:00Z", "2026-02-01T11:00:00Z", "2026-02-10T00:00:00Z"},
		{"at window start", "2026-02-01T10:00:00Z", "2026-02-01T11:00:00Z", "2026-02-10T00:00:00Z"},
		{"at window end", "2026-02-01T11:00:00Z", "2026-02-01T11:00:00Z", "2026-02-10T00:00:00Z"},
		{"after last window", "2026-02-10T12:00:00Z", "2026-02-10T12:00:00Z", ""},
		{"inside last window", "2026-02-10T03:00:00Z", "2026-02-10T06:00:00Z", ""},
	}
	for _, c := range next {
		t.Run(c.name, func(t *testing.T) {
			at := instant(c.at)
			gotOpen, ok := cal.NextOpen(at)
			if !ok || !gotOpen.Equal(instant(c.wantOpen)) || gotOpen.Location() != time.UTC {
				t.Errorf("NextOpen = %s (ok=%v, loc=%v), want %s UTC", show(gotOpen), ok, gotOpen.Location(), c.wantOpen)
			}
			gotClose, ok := cal.NextClose(at)
			if c.wantClose == "" {
				if ok {
					t.Errorf("NextClose = %s, want ok=false (never closes)", show(gotClose))
				}
				return
			}
			if !ok || !gotClose.Equal(instant(c.wantClose)) || gotClose.Location() != time.UTC {
				t.Errorf("NextClose = %s (ok=%v), want %s", show(gotClose), ok, c.wantClose)
			}
		})
	}
}

// A continuous venue with no maintenance never closes: NextClose is documented
// to report ok=false rather than invent an instant.
func TestContinuousWithoutMaintenanceNeverCloses(t *testing.T) {
	cal := mustNew(t, Spec{Kind: KindContinuous}, nil)
	at := instant("2026-06-15T03:04:05.678Z")
	if !cal.IsOpen(at) {
		t.Fatal("continuous venue must be open")
	}
	if got, ok := cal.NextOpen(at); !ok || !got.Equal(at) {
		t.Errorf("NextOpen = %s, %v, want t itself", show(got), ok)
	}
	if got, ok := cal.NextClose(at); ok {
		t.Errorf("NextClose = %s, want ok=false", show(got))
	}
	ivs, err := cal.Sessions(at, at.Add(48*time.Hour))
	if err != nil || !sameIntervals(ivs, []Interval{{Start: at, End: at.Add(48 * time.Hour)}}) {
		t.Errorf("Sessions = %v, %v, want the whole range", showAll(ivs), err)
	}
}

func TestContinuousMaintenanceBeyondHorizonIsNotACloseWithinIt(t *testing.T) {
	at := instant("2026-01-05T00:00:00Z")
	build := func(offset time.Duration) Calendar {
		start := at.Add(offset)
		return mustNew(t, Spec{Kind: KindContinuous, Maintenance: []WindowSpec{{Start: start, End: start.Add(time.Hour)}}}, nil)
	}
	if got, ok := build(300 * 24 * time.Hour).NextClose(at); !ok || !got.Equal(at.Add(300*24*time.Hour)) {
		t.Errorf("window inside horizon: NextClose = %s, %v", show(got), ok)
	}
	// A window starting exactly at the horizon is the last close that counts.
	if got, ok := build(Horizon).NextClose(at); !ok || !got.Equal(at.Add(Horizon)) {
		t.Errorf("window at the horizon: NextClose = %s, %v", show(got), ok)
	}
	if got, ok := build(Horizon + time.Nanosecond).NextClose(at); ok {
		t.Errorf("window just beyond the horizon: NextClose = %s, want ok=false", show(got))
	}
	if got, ok := build(Horizon + time.Hour).NextClose(at); ok {
		t.Errorf("window beyond horizon: NextClose = %s, want ok=false", show(got))
	}
}

func TestContinuousMaintenanceWindowsMerge(t *testing.T) {
	cal := mustNew(t, Spec{Kind: KindContinuous, Maintenance: []WindowSpec{
		{Start: instant("2026-02-01T12:00:00Z"), End: instant("2026-02-01T13:00:00Z")}, // touches the third, listed out of order
		{Start: instant("2026-02-01T10:00:00Z"), End: instant("2026-02-01T11:00:00Z")},
		{Start: instant("2026-02-01T10:30:00Z"), End: instant("2026-02-01T12:00:00Z")}, // overlaps the one above
	}}, nil)
	if got, ok := cal.NextOpen(instant("2026-02-01T10:15:00Z")); !ok || !got.Equal(instant("2026-02-01T13:00:00Z")) {
		t.Errorf("NextOpen = %s, %v, want 13:00Z", show(got), ok)
	}
	ivs, err := cal.Sessions(instant("2026-02-01T09:00:00Z"), instant("2026-02-01T14:00:00Z"))
	want := []Interval{iv("2026-02-01T09:00:00Z", "2026-02-01T10:00:00Z"), iv("2026-02-01T13:00:00Z", "2026-02-01T14:00:00Z")}
	if err != nil || !sameIntervals(ivs, want) {
		t.Errorf("Sessions = %v, %v, want %v", showAll(ivs), err, showAll(want))
	}
}

func TestMaintenanceWindowAcceptsAnyOffset(t *testing.T) {
	ist := time.FixedZone("ist", 5*3600+1800)
	cal := mustNew(t, Spec{Kind: KindContinuous, Maintenance: []WindowSpec{
		{Start: time.Date(2026, 2, 1, 15, 30, 0, 0, ist), End: time.Date(2026, 2, 1, 16, 30, 0, 0, ist)}, // 10:00Z-11:00Z
	}}, nil)
	if cal.IsOpen(instant("2026-02-01T10:30:00Z")) || !cal.IsOpen(instant("2026-02-01T11:00:00Z")) {
		t.Error("maintenance window given in a non-UTC offset must apply at the matching UTC instants")
	}
}

func TestExchangeBoundaries(t *testing.T) {
	cal := mustNew(t, exchangeSpec(), loadLoc(t, "Asia/Kolkata"))
	cases := []struct {
		name string
		at   string
		want bool
	}{
		{"one second before open", "2026-01-05T03:44:59Z", false},
		{"at open", "2026-01-05T03:45:00Z", true},
		{"mid session", "2026-01-05T07:00:00Z", true},
		{"last nanosecond", "2026-01-05T09:59:59.999999999Z", true},
		{"at close", "2026-01-05T10:00:00Z", false},
		{"saturday", "2026-01-10T05:00:00Z", false},
		{"sunday without session", "2026-01-04T05:00:00Z", false},
		{"holiday monday", "2026-01-26T05:00:00Z", false},
		{"day after holiday", "2026-01-27T05:00:00Z", true},
		{"holiday wednesday", "2026-01-14T05:00:00Z", false},
		{"explicitly closed wednesday", "2026-01-07T05:00:00Z", false},
		{"early close day still open before 12:00", "2026-01-09T06:29:59Z", true},
		{"early close day closed at 12:00", "2026-01-09T06:30:00Z", false},
		{"early close day closed in normal afternoon", "2026-01-09T08:00:00Z", false},
		{"special sunday before", "2026-01-11T04:29:59Z", false},
		{"special sunday open", "2026-01-11T04:30:00Z", true},
		{"special sunday last second", "2026-01-11T05:29:59Z", true},
		{"special sunday closed", "2026-01-11T05:30:00Z", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := cal.IsOpen(instant(c.at)); got != c.want {
				t.Errorf("IsOpen(%s) = %v, want %v", c.at, got, c.want)
			}
		})
	}

	// The same instants expressed in the venue's own zone are the same answers.
	ist := loadLoc(t, "Asia/Kolkata")
	if !cal.IsOpen(time.Date(2026, 1, 5, 9, 15, 0, 0, ist)) || cal.IsOpen(time.Date(2026, 1, 5, 15, 30, 0, 0, ist)) {
		t.Error("local-zone instants disagree with UTC instants")
	}
}

func TestExchangeNextOpenNextClose(t *testing.T) {
	cal := mustNew(t, exchangeSpec(), loadLoc(t, "Asia/Kolkata"))
	cases := []struct {
		name      string
		at        string
		wantOpen  string
		wantClose string
	}{
		{"mid session", "2026-01-05T05:00:00Z", "2026-01-05T05:00:00Z", "2026-01-05T10:00:00Z"},
		{"exactly at close", "2026-01-05T10:00:00Z", "2026-01-06T03:45:00Z", "2026-01-06T10:00:00Z"},
		{"before open", "2026-01-05T02:00:00Z", "2026-01-05T03:45:00Z", "2026-01-05T10:00:00Z"},
		{"friday evening to monday", "2026-01-02T12:00:00Z", "2026-01-05T03:45:00Z", "2026-01-05T10:00:00Z"},
		{"thursday evening to early close", "2026-01-08T11:00:00Z", "2026-01-09T03:45:00Z", "2026-01-09T06:30:00Z"},
		{"after early close to special sunday", "2026-01-09T07:00:00Z", "2026-01-11T04:30:00Z", "2026-01-11T05:30:00Z"},
		{"after special sunday", "2026-01-11T06:00:00Z", "2026-01-12T03:45:00Z", "2026-01-12T10:00:00Z"},
		{"over a holiday", "2026-01-26T03:00:00Z", "2026-01-27T03:45:00Z", "2026-01-27T10:00:00Z"},
		{"over a closed special day", "2026-01-06T10:00:00Z", "2026-01-08T03:45:00Z", "2026-01-08T10:00:00Z"},
		{"over a mid-week holiday", "2026-01-13T10:00:00Z", "2026-01-15T03:45:00Z", "2026-01-15T10:00:00Z"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			at := instant(c.at)
			gotOpen, ok := cal.NextOpen(at)
			if !ok || !gotOpen.Equal(instant(c.wantOpen)) || gotOpen.Location() != time.UTC {
				t.Errorf("NextOpen = %s (ok=%v), want %s", show(gotOpen), ok, c.wantOpen)
			}
			gotClose, ok := cal.NextClose(at)
			if !ok || !gotClose.Equal(instant(c.wantClose)) || gotClose.Location() != time.UTC {
				t.Errorf("NextClose = %s (ok=%v), want %s", show(gotClose), ok, c.wantClose)
			}
		})
	}
}

// Expected values are hand-computed. America/Chicago is UTC-6 (CST) until
// 02:00 on Sunday 2026-03-08 and UTC-5 (CDT) from then until 02:00 on Sunday
// 2026-11-01, when it returns to UTC-6. Sessions open 17:00 and close 16:00 the
// next local day, so in UTC a winter session is 23:00Z-22:00Z and a summer
// session is 22:00Z-21:00Z. Friday and Saturday have no session, and both
// transitions fall inside the weekend closure.
func TestOvernightAcrossDSTTransitions(t *testing.T) {
	cal := mustNew(t, overnightSpec(), loadLoc(t, "America/Chicago"))

	t.Run("March: sessions on both sides of spring-forward", func(t *testing.T) {
		got, err := cal.Sessions(instant("2026-03-04T00:00:00Z"), instant("2026-03-11T00:00:00Z"))
		want := []Interval{
			// Tue Mar 3 17:00 CST - Wed Mar 4 16:00 CST, clipped to the range start.
			iv("2026-03-04T00:00:00Z", "2026-03-04T22:00:00Z"),
			// Wed Mar 4 17:00 CST - Thu Mar 5 16:00 CST.
			iv("2026-03-04T23:00:00Z", "2026-03-05T22:00:00Z"),
			// Thu Mar 5 17:00 CST - Fri Mar 6 16:00 CST.
			iv("2026-03-05T23:00:00Z", "2026-03-06T22:00:00Z"),
			// Sun Mar 8 17:00 CDT - Mon Mar 9 16:00 CDT: an hour earlier in UTC.
			iv("2026-03-08T22:00:00Z", "2026-03-09T21:00:00Z"),
			// Mon Mar 9 17:00 CDT - Tue Mar 10 16:00 CDT.
			iv("2026-03-09T22:00:00Z", "2026-03-10T21:00:00Z"),
			// Tue Mar 10 17:00 CDT - Wed Mar 11 16:00 CDT, clipped to the range end.
			iv("2026-03-10T22:00:00Z", "2026-03-11T00:00:00Z"),
		}
		if err != nil || !sameIntervals(got, want) {
			t.Errorf("Sessions = %v, %v\nwant %v", showAll(got), err, showAll(want))
		}
	})

	t.Run("November: sessions on both sides of fall-back", func(t *testing.T) {
		got, err := cal.Sessions(instant("2026-10-28T00:00:00Z"), instant("2026-11-04T00:00:00Z"))
		want := []Interval{
			// Tue Oct 27 17:00 CDT - Wed Oct 28 16:00 CDT, clipped to the range start.
			iv("2026-10-28T00:00:00Z", "2026-10-28T21:00:00Z"),
			// Wed Oct 28 17:00 CDT - Thu Oct 29 16:00 CDT.
			iv("2026-10-28T22:00:00Z", "2026-10-29T21:00:00Z"),
			// Thu Oct 29 17:00 CDT - Fri Oct 30 16:00 CDT.
			iv("2026-10-29T22:00:00Z", "2026-10-30T21:00:00Z"),
			// Sun Nov 1 17:00 CST - Mon Nov 2 16:00 CST: an hour later in UTC.
			iv("2026-11-01T23:00:00Z", "2026-11-02T22:00:00Z"),
			// Mon Nov 2 17:00 CST - Tue Nov 3 16:00 CST.
			iv("2026-11-02T23:00:00Z", "2026-11-03T22:00:00Z"),
			// Tue Nov 3 17:00 CST - Wed Nov 4 16:00 CST, clipped to the range end.
			iv("2026-11-03T23:00:00Z", "2026-11-04T00:00:00Z"),
		}
		if err != nil || !sameIntervals(got, want) {
			t.Errorf("Sessions = %v, %v\nwant %v", showAll(got), err, showAll(want))
		}
	})

	points := []struct {
		name      string
		at        string
		wantOpen  bool
		wantNext  string
		wantClose string
	}{
		// Fri Mar 6 16:00 CST closes at 22:00Z. The weekend gap ends at the next
		// Sunday 17:00, which after spring-forward is 22:00Z rather than 23:00Z.
		{"March: at Friday close", "2026-03-06T22:00:00Z", false, "2026-03-08T22:00:00Z", "2026-03-09T21:00:00Z"},
		{"March: one second before Sunday open", "2026-03-08T21:59:59Z", false, "2026-03-08T22:00:00Z", "2026-03-09T21:00:00Z"},
		{"March: Sunday open", "2026-03-08T22:00:00Z", true, "2026-03-08T22:00:00Z", "2026-03-09T21:00:00Z"},
		{"March: daily break after transition", "2026-03-09T21:00:00Z", false, "2026-03-09T22:00:00Z", "2026-03-10T21:00:00Z"},
		{"March: daily break before transition", "2026-03-05T22:30:00Z", false, "2026-03-05T23:00:00Z", "2026-03-06T22:00:00Z"},
		// Thu Oct 29 17:00 CDT -> Fri Oct 30 16:00 CDT = 21:00Z; the next open is
		// Sun Nov 1 17:00 CST = 23:00Z.
		{"November: at Friday close", "2026-10-30T21:00:00Z", false, "2026-11-01T23:00:00Z", "2026-11-02T22:00:00Z"},
		{"November: 22:00Z Sunday is still closed", "2026-11-01T22:00:00Z", false, "2026-11-01T23:00:00Z", "2026-11-02T22:00:00Z"},
		{"November: Sunday open", "2026-11-01T23:00:00Z", true, "2026-11-01T23:00:00Z", "2026-11-02T22:00:00Z"},
		{"November: daily break after transition", "2026-11-02T22:00:00Z", false, "2026-11-02T23:00:00Z", "2026-11-03T22:00:00Z"},
	}
	for _, p := range points {
		t.Run(p.name, func(t *testing.T) {
			at := instant(p.at)
			if got := cal.IsOpen(at); got != p.wantOpen {
				t.Errorf("IsOpen = %v, want %v", got, p.wantOpen)
			}
			if got, ok := cal.NextOpen(at); !ok || !got.Equal(instant(p.wantNext)) {
				t.Errorf("NextOpen = %s (ok=%v), want %s", show(got), ok, p.wantNext)
			}
			if got, ok := cal.NextClose(at); !ok || !got.Equal(instant(p.wantClose)) {
				t.Errorf("NextClose = %s (ok=%v), want %s", show(got), ok, p.wantClose)
			}
		})
	}
}

// A session that spans the transition has a different real duration from its
// wall-clock length. Saturday 17:00 to Sunday 16:00 is 23 wall-clock hours; on
// the spring-forward weekend only 22 hours elapse, and on the fall-back weekend
// 24 do.
func TestSessionSpanningTransitionKeepsWallClockEnds(t *testing.T) {
	cal := mustNew(t, Spec{
		Kind:     KindSessions,
		TimeZone: "America/Chicago",
		Weekly:   map[string][]SessionSpec{"saturday": {{Open: "17:00", Close: "16:00"}}},
	}, loadLoc(t, "America/Chicago"))

	// Sat Mar 7 17:00 CST = 23:00Z; Sun Mar 8 16:00 CDT = 21:00Z (22 hours).
	got, err := cal.Sessions(instant("2026-03-07T00:00:00Z"), instant("2026-03-09T00:00:00Z"))
	if want := []Interval{iv("2026-03-07T23:00:00Z", "2026-03-08T21:00:00Z")}; err != nil || !sameIntervals(got, want) {
		t.Errorf("March: Sessions = %v, %v, want %v", showAll(got), err, showAll(want))
	}
	// Sat Oct 31 17:00 CDT = 22:00Z; Sun Nov 1 16:00 CST = 22:00Z (24 hours).
	got, err = cal.Sessions(instant("2026-10-31T00:00:00Z"), instant("2026-11-02T00:00:00Z"))
	if want := []Interval{iv("2026-10-31T22:00:00Z", "2026-11-01T22:00:00Z")}; err != nil || !sameIntervals(got, want) {
		t.Errorf("November: Sessions = %v, %v, want %v", showAll(got), err, showAll(want))
	}
}

// Local times inside a DST gap or overlap are resolved by time.Date. The test
// pins the contract (the package uses time.Date's instant) rather than a Go
// version's current choice.
func TestGapAndOverlapAreResolvedByTimeDate(t *testing.T) {
	chicago := loadLoc(t, "America/Chicago")
	cal := mustNew(t, Spec{
		Kind:     KindSessions,
		TimeZone: "America/Chicago",
		Special: map[string][]SessionSpec{
			"2026-03-08": {{Open: "02:30", Close: "04:00"}}, // open time does not exist
			"2026-11-01": {{Open: "01:30", Close: "03:00"}}, // open time occurs twice
		},
	}, chicago)

	cases := []struct {
		name       string
		from, to   string
		open, shut time.Time
	}{
		{"gap", "2026-03-08T00:00:00Z", "2026-03-09T00:00:00Z",
			time.Date(2026, 3, 8, 2, 30, 0, 0, chicago), time.Date(2026, 3, 8, 4, 0, 0, 0, chicago)},
		{"overlap", "2026-11-01T00:00:00Z", "2026-11-02T00:00:00Z",
			time.Date(2026, 11, 1, 1, 30, 0, 0, chicago), time.Date(2026, 11, 1, 3, 0, 0, 0, chicago)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := cal.Sessions(instant(c.from), instant(c.to))
			want := []Interval{{Start: c.open.UTC(), End: c.shut.UTC()}}
			if err != nil || !sameIntervals(got, want) {
				t.Errorf("Sessions = %v, %v, want %v", showAll(got), err, showAll(want))
			}
		})
	}
}

// A session whose open and close straddle a gap can resolve with the close not
// after the open. The package drops it instead of returning an inverted
// interval, and every interval it does return is well formed.
func TestSessionStraddlingGapIsWellFormed(t *testing.T) {
	chicago := loadLoc(t, "America/Chicago")
	cal := mustNew(t, Spec{
		Kind:     KindSessions,
		TimeZone: "America/Chicago",
		Special:  map[string][]SessionSpec{"2026-03-08": {{Open: "01:50", Close: "02:10"}}},
	}, chicago)
	got, err := cal.Sessions(instant("2026-03-08T00:00:00Z"), instant("2026-03-09T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	open := time.Date(2026, 3, 8, 1, 50, 0, 0, chicago).UTC()
	shut := time.Date(2026, 3, 8, 2, 10, 0, 0, chicago).UTC()
	switch {
	case shut.After(open):
		if want := []Interval{{Start: open, End: shut}}; !sameIntervals(got, want) {
			t.Errorf("Sessions = %v, want %v", showAll(got), showAll(want))
		}
	case len(got) != 0:
		t.Errorf("close is not after open, want the session dropped, got %v", showAll(got))
	}
	for _, i := range got {
		if !i.Start.Before(i.End) {
			t.Errorf("malformed interval %s", showAll([]Interval{i})[0])
		}
	}
}

func TestSessionsMergeAdjacentAndOverlapping(t *testing.T) {
	// 2026-01-05 is a Monday; the range below covers Monday and Tuesday.
	cases := []struct {
		name   string
		weekly map[string][]SessionSpec
		want   []Interval
		at     string // an open instant inside the first period
		close  string // NextClose(at)
	}{
		{
			name:   "touching sessions on one day",
			weekly: map[string][]SessionSpec{"monday": {{Open: "08:00", Close: "12:00"}, {Open: "12:00", Close: "16:00"}}},
			want:   []Interval{iv("2026-01-05T08:00:00Z", "2026-01-05T16:00:00Z")},
			at:     "2026-01-05T09:00:00Z",
			close:  "2026-01-05T16:00:00Z",
		},
		{
			name:   "sessions listed out of order",
			weekly: map[string][]SessionSpec{"monday": {{Open: "12:00", Close: "16:00"}, {Open: "08:00", Close: "12:00"}}},
			want:   []Interval{iv("2026-01-05T08:00:00Z", "2026-01-05T16:00:00Z")},
			at:     "2026-01-05T09:00:00Z",
			close:  "2026-01-05T16:00:00Z",
		},
		{
			name:   "sessions with a break stay separate",
			weekly: map[string][]SessionSpec{"monday": {{Open: "08:00", Close: "12:00"}, {Open: "13:00", Close: "16:00"}}},
			want:   []Interval{iv("2026-01-05T08:00:00Z", "2026-01-05T12:00:00Z"), iv("2026-01-05T13:00:00Z", "2026-01-05T16:00:00Z")},
			at:     "2026-01-05T09:00:00Z",
			close:  "2026-01-05T12:00:00Z",
		},
		{
			name: "midnight crossing meets next day's session",
			weekly: map[string][]SessionSpec{
				"monday":  {{Open: "22:00", Close: "02:00"}},
				"tuesday": {{Open: "02:00", Close: "06:00"}},
			},
			want:  []Interval{iv("2026-01-05T22:00:00Z", "2026-01-06T06:00:00Z")},
			at:    "2026-01-05T23:00:00Z",
			close: "2026-01-06T06:00:00Z",
		},
		{
			name: "midnight crossing overlaps next day's session",
			weekly: map[string][]SessionSpec{
				"monday":  {{Open: "22:00", Close: "04:00"}},
				"tuesday": {{Open: "02:00", Close: "06:00"}},
			},
			want:  []Interval{iv("2026-01-05T22:00:00Z", "2026-01-06T06:00:00Z")},
			at:    "2026-01-05T23:00:00Z",
			close: "2026-01-06T06:00:00Z",
		},
		{
			name:   "close equal to open is a 24 hour session",
			weekly: map[string][]SessionSpec{"monday": {{Open: "09:00", Close: "09:00"}}},
			want:   []Interval{iv("2026-01-05T09:00:00Z", "2026-01-06T09:00:00Z")},
			at:     "2026-01-05T09:00:00Z",
			close:  "2026-01-06T09:00:00Z",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cal := mustNew(t, Spec{Kind: KindSessions, TimeZone: "UTC", Weekly: c.weekly}, time.UTC)
			got, err := cal.Sessions(instant("2026-01-05T00:00:00Z"), instant("2026-01-07T00:00:00Z"))
			if err != nil || !sameIntervals(got, c.want) {
				t.Errorf("Sessions = %v, %v, want %v", showAll(got), err, showAll(c.want))
			}
			if gotClose, ok := cal.NextClose(instant(c.at)); !ok || !gotClose.Equal(instant(c.close)) {
				t.Errorf("NextClose = %s (ok=%v), want %s", show(gotClose), ok, c.close)
			}
		})
	}
}

func TestSessionsClipping(t *testing.T) {
	cal := mustNew(t, exchangeSpec(), loadLoc(t, "Asia/Kolkata"))
	cases := []struct {
		name     string
		from, to string
		want     []Interval
	}{
		{"clipped on both sides", "2026-01-05T05:00:00Z", "2026-01-05T06:00:00Z", []Interval{iv("2026-01-05T05:00:00Z", "2026-01-05T06:00:00Z")}},
		{"clipped at start only", "2026-01-05T08:00:00Z", "2026-01-05T23:00:00Z", []Interval{iv("2026-01-05T08:00:00Z", "2026-01-05T10:00:00Z")}},
		{"clipped at end only", "2026-01-05T00:00:00Z", "2026-01-05T04:00:00Z", []Interval{iv("2026-01-05T03:45:00Z", "2026-01-05T04:00:00Z")}},
		{"range ending exactly at open yields nothing", "2026-01-05T00:00:00Z", "2026-01-05T03:45:00Z", []Interval{}},
		{"range starting exactly at close yields nothing", "2026-01-05T10:00:00Z", "2026-01-05T12:00:00Z", []Interval{}},
		{"empty range", "2026-01-05T05:00:00Z", "2026-01-05T05:00:00Z", []Interval{}},
		{"weekend", "2026-01-10T00:00:00Z", "2026-01-11T04:30:00Z", []Interval{}},
		{"week with an early close and a special sunday", "2026-01-09T00:00:00Z", "2026-01-13T00:00:00Z", []Interval{
			iv("2026-01-09T03:45:00Z", "2026-01-09T06:30:00Z"),
			iv("2026-01-11T04:30:00Z", "2026-01-11T05:30:00Z"),
			iv("2026-01-12T03:45:00Z", "2026-01-12T10:00:00Z"),
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := cal.Sessions(instant(c.from), instant(c.to))
			if err != nil || got == nil || !sameIntervals(got, c.want) {
				t.Errorf("Sessions = %v, %v, want %v", showAll(got), err, showAll(c.want))
			}
		})
	}
}

func TestSessionsRangeErrors(t *testing.T) {
	cal := mustNew(t, exchangeSpec(), loadLoc(t, "Asia/Kolkata"))
	from := instant("2026-01-05T00:00:00Z")
	if _, err := cal.Sessions(from, from.Add(-time.Second)); err == nil {
		t.Error("to before from: want an error")
	}
	if _, err := cal.Sessions(from, from.Add(Horizon+time.Nanosecond)); err == nil {
		t.Error("span beyond the horizon: want an error")
	}
	if _, err := cal.Sessions(from, from.Add(Horizon)); err != nil {
		t.Errorf("span of exactly the horizon: %v", err)
	}
	cont := mustNew(t, Spec{Kind: KindContinuous}, nil)
	if _, err := cont.Sessions(from, from.Add(Horizon+time.Hour)); err == nil {
		t.Error("continuous: span beyond the horizon: want an error")
	}
}

func TestMaintenanceSplitsSessions(t *testing.T) {
	spec := exchangeSpec()
	spec.Maintenance = []WindowSpec{
		{Start: instant("2026-01-05T05:00:00Z"), End: instant("2026-01-05T06:00:00Z"), Reason: "intraday halt"},
		{Start: instant("2026-01-06T09:00:00Z"), End: instant("2026-01-06T12:00:00Z")}, // runs past the close
		{Start: instant("2026-01-07T00:00:00Z"), End: instant("2026-01-07T04:00:00Z")}, // wholly before the open
	}
	cal := mustNew(t, spec, loadLoc(t, "Asia/Kolkata"))

	got, err := cal.Sessions(instant("2026-01-05T00:00:00Z"), instant("2026-01-07T00:00:00Z"))
	want := []Interval{
		iv("2026-01-05T03:45:00Z", "2026-01-05T05:00:00Z"),
		iv("2026-01-05T06:00:00Z", "2026-01-05T10:00:00Z"),
		iv("2026-01-06T03:45:00Z", "2026-01-06T09:00:00Z"),
	}
	if err != nil || !sameIntervals(got, want) {
		t.Fatalf("Sessions = %v, %v\nwant %v", showAll(got), err, showAll(want))
	}

	checks := []struct {
		at   string
		want bool
	}{
		{"2026-01-05T04:59:59.999999999Z", true},
		{"2026-01-05T05:00:00Z", false},
		{"2026-01-05T05:59:59.999999999Z", false},
		{"2026-01-05T06:00:00Z", true},
		{"2026-01-06T08:59:59Z", true},
		{"2026-01-06T09:00:00Z", false},
	}
	for _, c := range checks {
		if got := cal.IsOpen(instant(c.at)); got != c.want {
			t.Errorf("IsOpen(%s) = %v, want %v", c.at, got, c.want)
		}
	}
	// A halt ends the open period: NextClose is the halt start, NextOpen from
	// inside the halt is the halt end.
	if got, ok := cal.NextClose(instant("2026-01-05T04:00:00Z")); !ok || !got.Equal(instant("2026-01-05T05:00:00Z")) {
		t.Errorf("NextClose before halt = %s, %v", show(got), ok)
	}
	if got, ok := cal.NextOpen(instant("2026-01-05T05:30:00Z")); !ok || !got.Equal(instant("2026-01-05T06:00:00Z")) {
		t.Errorf("NextOpen inside halt = %s, %v", show(got), ok)
	}
}

func TestMaintenanceCutsMidnightCrossingSessions(t *testing.T) {
	spec := overnightSpec()
	spec.Maintenance = []WindowSpec{
		// Inside the Mon Mar 9 17:00 CDT session (22:00Z - 21:00Z next day).
		{Start: instant("2026-03-10T14:00:00Z"), End: instant("2026-03-10T15:30:00Z")},
		// Cuts the end of the Tue Mar 10 session (which closes 21:00Z on Mar 11)
		// and runs through the daily break into the start of the Wed Mar 11 session.
		{Start: instant("2026-03-11T20:30:00Z"), End: instant("2026-03-11T22:30:00Z")},
	}
	cal := mustNew(t, spec, loadLoc(t, "America/Chicago"))
	got, err := cal.Sessions(instant("2026-03-09T00:00:00Z"), instant("2026-03-12T00:00:00Z"))
	want := []Interval{
		// Sun Mar 8 session, still running at the range start, ends Mon 21:00Z.
		iv("2026-03-09T00:00:00Z", "2026-03-09T21:00:00Z"),
		iv("2026-03-09T22:00:00Z", "2026-03-10T14:00:00Z"),
		iv("2026-03-10T15:30:00Z", "2026-03-10T21:00:00Z"),
		iv("2026-03-10T22:00:00Z", "2026-03-11T20:30:00Z"),
		iv("2026-03-11T22:30:00Z", "2026-03-12T00:00:00Z"),
	}
	if err != nil || !sameIntervals(got, want) {
		t.Errorf("Sessions = %v, %v\nwant %v", showAll(got), err, showAll(want))
	}
}

func TestNoSessionsAndHorizon(t *testing.T) {
	at := instant("2026-01-05T00:00:00Z") // a midnight, so day offsets are exact

	empty := mustNew(t, Spec{Kind: KindSessions, TimeZone: "UTC"}, time.UTC)
	if empty.IsOpen(at) {
		t.Error("empty calendar must be closed")
	}
	if got, ok := empty.NextOpen(at); ok {
		t.Errorf("NextOpen on empty calendar = %s, want ok=false", show(got))
	}
	if got, ok := empty.NextClose(at); ok {
		t.Errorf("NextClose on empty calendar = %s, want ok=false", show(got))
	}
	if got, err := empty.Sessions(at, at.Add(30*24*time.Hour)); err != nil || len(got) != 0 {
		t.Errorf("Sessions on empty calendar = %v, %v", showAll(got), err)
	}

	// A single special-day session (00:00-06:00) placed d days after `at`. The
	// session is found by NextOpen if it starts within the horizon (d <= 400);
	// NextClose additionally needs it to end within the horizon (d <= 399).
	oneSession := func(days int) Calendar {
		day := at.Add(time.Duration(days) * 24 * time.Hour).Format("2006-01-02")
		return mustNew(t, Spec{
			Kind: KindSessions, TimeZone: "UTC",
			Special: map[string][]SessionSpec{day: {{Open: "00:00", Close: "06:00"}}},
		}, time.UTC)
	}
	for _, days := range []int{3, 11, 60, 330, 399} {
		cal := oneSession(days)
		wantOpen := at.Add(time.Duration(days) * 24 * time.Hour)
		if got, ok := cal.NextOpen(at); !ok || !got.Equal(wantOpen) {
			t.Errorf("%d days out: NextOpen = %s (ok=%v), want %s", days, show(got), ok, show(wantOpen))
		}
		if got, ok := cal.NextClose(at); !ok || !got.Equal(wantOpen.Add(6*time.Hour)) {
			t.Errorf("%d days out: NextClose = %s (ok=%v), want %s", days, show(got), ok, show(wantOpen.Add(6*time.Hour)))
		}
	}
	// Starts exactly at the horizon: found, but its end is beyond it.
	edge := oneSession(400)
	if got, ok := edge.NextOpen(at); !ok || !got.Equal(at.Add(Horizon)) {
		t.Errorf("400 days out: NextOpen = %s (ok=%v), want %s", show(got), ok, show(at.Add(Horizon)))
	}
	if got, ok := edge.NextClose(at); ok {
		t.Errorf("400 days out: NextClose = %s, want ok=false (ends beyond the horizon)", show(got))
	}
	for _, days := range []int{401, 512} {
		cal := oneSession(days)
		if got, ok := cal.NextOpen(at); ok {
			t.Errorf("%d days out: NextOpen = %s, want ok=false (beyond horizon)", days, show(got))
		}
		if got, ok := cal.NextClose(at); ok {
			t.Errorf("%d days out: NextClose = %s, want ok=false (beyond horizon)", days, show(got))
		}
	}

	// Open around the clock: the period never ends within the horizon.
	always := mustNew(t, Spec{
		Kind: KindSessions, TimeZone: "UTC",
		Weekly: onDays([]SessionSpec{{Open: "00:00", Close: "00:00"}}, allWeekdays...),
	}, time.UTC)
	if !always.IsOpen(at) {
		t.Error("round-the-clock calendar must be open")
	}
	if got, ok := always.NextOpen(at); !ok || !got.Equal(at) {
		t.Errorf("round-the-clock NextOpen = %s, %v", show(got), ok)
	}
	if got, ok := always.NextClose(at); ok {
		t.Errorf("round-the-clock NextClose = %s, want ok=false", show(got))
	}
	span, err := always.Sessions(at, at.Add(10*24*time.Hour))
	if err != nil || !sameIntervals(span, []Interval{{Start: at, End: at.Add(10 * 24 * time.Hour)}}) {
		t.Errorf("round-the-clock Sessions = %v, %v", showAll(span), err)
	}
}

func TestNewCopiesTheSpec(t *testing.T) {
	spec := exchangeSpec()
	cal := mustNew(t, spec, loadLoc(t, "Asia/Kolkata"))
	// Mutating the spec afterwards must not change the calendar.
	spec.Weekly["monday"][0].Close = "11:00"
	delete(spec.Weekly, "tuesday")
	spec.Holidays[0] = "2026-01-05"
	spec.Special["2026-01-09"][0].Close = "10:00"
	if !cal.IsOpen(instant("2026-01-05T08:00:00Z")) || !cal.IsOpen(instant("2026-01-06T08:00:00Z")) || !cal.IsOpen(instant("2026-01-09T06:00:00Z")) {
		t.Error("calendar changed after its spec was mutated")
	}
}

func TestSpecJSONDecodesAndBuilds(t *testing.T) {
	const doc = `{
		"kind": "sessions",
		"time_zone": "Asia/Kolkata",
		"weekly": {"monday": [{"open": "09:15", "close": "15:30"}]},
		"holidays": ["2026-01-26"],
		"special": {"2026-01-12": [{"open": "09:15", "close": "12:00"}]},
		"maintenance": [{"start": "2026-01-05T04:00:00Z", "end": "2026-01-05T05:00:00Z", "reason": "upgrade"}]
	}`
	var spec Spec
	if err := json.Unmarshal([]byte(doc), &spec); err != nil {
		t.Fatal(err)
	}
	cal := mustNew(t, spec, loadLoc(t, "Asia/Kolkata"))
	checks := []struct {
		at   string
		want bool
	}{
		{"2026-01-05T03:45:00Z", true},
		{"2026-01-05T04:00:00Z", false}, // maintenance
		{"2026-01-05T05:00:00Z", true},
		{"2026-01-12T06:30:00Z", false}, // special early close
		{"2026-01-26T05:00:00Z", false}, // holiday
	}
	for _, c := range checks {
		if got := cal.IsOpen(instant(c.at)); got != c.want {
			t.Errorf("IsOpen(%s) = %v, want %v", c.at, got, c.want)
		}
	}
	if spec.Maintenance[0].Reason != "upgrade" {
		t.Errorf("reason = %q", spec.Maintenance[0].Reason)
	}
}

func TestErrorsWrapSentinel(t *testing.T) {
	_, err := New(Spec{Kind: "bogus"}, nil)
	if !errors.Is(err, ErrInvalidSpec) {
		t.Errorf("err = %v, want it to wrap ErrInvalidSpec", err)
	}
}
