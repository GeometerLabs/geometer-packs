// From dedun/core/calendar/build.go, 5 Dec 2026; changes: module path renamed.

package calendar

import (
	"fmt"
	"slices"
	"sort"
	"time"
)

// New builds a Calendar from a spec. It validates the spec first, so a returned
// error from a malformed spec wraps ErrInvalidSpec.
//
// For KindSessions, loc must be non-nil and loc.String() must equal s.TimeZone;
// the caller resolves the zone (for example from the zone database) and the
// package never does. For KindContinuous loc is ignored and may be nil.
//
// Each session is built by passing its local date and wall-clock time to
// time.Date in loc, so offsets and DST transitions come from loc. A session
// belongs to the local date on which it opens: holidays and special days are
// keyed by that date, and a holiday does not truncate a midnight-crossing
// session that opened the evening before. Sessions from different days are
// unioned, so a session that overlaps or touches another is merged into one
// open period.
//
// A local time that does not exist (inside a spring-forward gap) or occurs
// twice (inside a fall-back overlap) is resolved by time.Date's normalisation,
// which Go leaves unspecified between the two candidate offsets. The package
// uses whatever instant time.Date returns, so results are deterministic for a
// given Go release and zone data but should not be relied on. With current Go a
// gap time is read with the offset in force after the transition (02:30 on the
// US spring-forward day becomes 01:30 standard time, an hour earlier on the
// wall clock) and an overlap time resolves to its first, daylight-time,
// occurrence. As a consequence a session whose open and close straddle a gap
// can resolve to a close that is not after its open; such a session is dropped.
// Avoid scheduling session boundaries inside the local transition hour.
func New(s Spec, loc *time.Location) (Calendar, error) {
	p, err := s.plan()
	if err != nil {
		return nil, err
	}
	c := &calendar{plan: p}
	if p.continuous {
		return c, nil
	}
	if loc == nil {
		return nil, invalid("kind %q requires a non-nil location for time_zone %q", s.Kind, s.TimeZone)
	}
	if loc.String() != s.TimeZone {
		return nil, invalid("location %q does not match time_zone %q", loc.String(), s.TimeZone)
	}
	c.loc = loc
	return c, nil
}

// calendar is the immutable implementation of Calendar for both kinds.
type calendar struct {
	plan
	loc *time.Location // nil for a continuous venue
}

// initialSpan is the first window a search scans. It doubles until it reaches
// Horizon, so the common case (the answer is days away) stays cheap while a
// long closure is still found.
const initialSpan = 8 * 24 * time.Hour

// continuousMargin is how far past the end of a query a continuous venue's
// open time is generated, matching the extra day the session case generates.
const continuousMargin = 24 * time.Hour

func (c *calendar) IsOpen(t time.Time) bool {
	ivs, _ := c.generate(t, t.Add(time.Nanosecond))
	for _, iv := range ivs {
		if iv.Contains(t) {
			return true
		}
	}
	return false
}

func (c *calendar) NextOpen(t time.Time) (time.Time, bool) {
	iv, ok := c.search(t, false)
	if !ok {
		return time.Time{}, false
	}
	if iv.Start.After(t) {
		return iv.Start, true
	}
	return t.UTC(), true
}

func (c *calendar) NextClose(t time.Time) (time.Time, bool) {
	iv, ok := c.search(t, true)
	if !ok {
		return time.Time{}, false
	}
	return iv.End, true
}

func (c *calendar) Sessions(from, to time.Time) ([]Interval, error) {
	if to.Before(from) {
		return nil, fmt.Errorf("calendar: sessions range end %s is before start %s",
			to.UTC().Format(time.RFC3339), from.UTC().Format(time.RFC3339))
	}
	if to.Sub(from) > Horizon {
		return nil, fmt.Errorf("calendar: sessions range %s to %s exceeds the horizon of %s",
			from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339), Horizon)
	}
	out := []Interval{}
	if !from.Before(to) {
		return out, nil
	}
	ivs, _ := c.generate(from, to)
	for _, iv := range ivs {
		start, end := iv.Start, iv.End
		if start.Before(from) {
			start = from.UTC()
		}
		if end.After(to) {
			end = to.UTC()
		}
		if start.Before(end) {
			out = append(out, Interval{Start: start, End: end})
		}
	}
	return out, nil
}

// search returns the first merged open interval whose End is after t and whose
// Start is no later than t+Horizon. When needEnd is set the interval's End must
// also be no later than t+Horizon and final, that is, known to be the end of
// the whole merged period rather than the edge of the generated window; a
// period still open at t+Horizon is reported as not found.
func (c *calendar) search(t time.Time, needEnd bool) (Interval, bool) {
	limit := t.Add(Horizon)
	span := initialSpan
	for {
		to := t.Add(span)
		if to.After(limit) {
			to = limit
		}
		ivs, covered := c.generate(t, to)
		for _, iv := range ivs {
			if !iv.End.After(t) {
				continue
			}
			if iv.Start.After(limit) {
				return Interval{}, false
			}
			if needEnd {
				if iv.End.After(limit) {
					return Interval{}, false
				}
				if !iv.End.Before(covered) {
					break // may continue past the window: widen and retry
				}
			}
			return iv, true
		}
		if !to.Before(limit) {
			return Interval{}, false
		}
		span *= 2
	}
}

// generate returns the merged open intervals, with maintenance subtracted, that
// overlap [from, to), in UTC and ascending order, together with covered, which
// is always after to: all open time before covered is included, so an interval
// ending before covered is complete. Intervals are not clipped; one that began
// before from may have its Start truncated to the first generated day, which
// never matters because such a Start is always before from.
//
// A session opening on a local date lasts at most a day plus a DST shift, so
// only dates from the day before from's local date through the day after to's
// local date can matter. The extra trailing day lets a session that touches the
// end of the window merge with its successor.
func (c *calendar) generate(from, to time.Time) ([]Interval, time.Time) {
	if c.continuous {
		// Like the session case, look a little past to so that an interval
		// ending exactly at to can be told apart from one cut off by the window.
		covered := to.Add(continuousMargin).UTC()
		return subtract([]Interval{{Start: from.UTC(), End: covered}}, c.cuts), covered
	}
	first := dateOf(from.In(c.loc)).addDays(-1)
	last := dateOf(to.In(c.loc)).addDays(1)
	var raw []Interval
	for d := first; !last.before(d); d = d.addDays(1) {
		for _, s := range c.sessionsOn(d) {
			start := d.at(s.open, c.loc)
			closeDay := d
			if s.close <= s.open {
				closeDay = d.addDays(1)
			}
			end := closeDay.at(s.close, c.loc)
			if end.After(start) {
				raw = append(raw, Interval{Start: start.UTC(), End: end.UTC()})
			}
		}
	}
	covered := last.addDays(1).at(0, c.loc).UTC()
	return subtract(mergeIntervals(raw), c.cuts), covered
}

// sessionsOn returns the sessions that open on local date d: the special-day
// list if one exists, otherwise none on a holiday, otherwise the weekly list.
func (c *calendar) sessionsOn(d civilDate) []session {
	if special, ok := c.special[d]; ok {
		return special
	}
	if _, ok := c.holidays[d]; ok {
		return nil
	}
	return c.weekly[d.weekday()]
}

// mergeIntervals sorts ivs in place by Start and merges overlapping or touching
// intervals. The result reuses ivs' backing array.
func mergeIntervals(ivs []Interval) []Interval {
	if len(ivs) < 2 {
		return ivs
	}
	slices.SortFunc(ivs, func(a, b Interval) int { return a.Start.Compare(b.Start) })
	out := ivs[:1]
	for _, iv := range ivs[1:] {
		last := &out[len(out)-1]
		if !iv.Start.After(last.End) {
			if iv.End.After(last.End) {
				last.End = iv.End
			}
			continue
		}
		out = append(out, iv)
	}
	return out
}

// subtract removes the cuts from ivs. Both must be sorted and internally
// disjoint (merged); cuts must also be non-touching, which mergeIntervals
// guarantees. A cut inside an interval splits it in two.
func subtract(ivs, cuts []Interval) []Interval {
	if len(ivs) == 0 || len(cuts) == 0 {
		return ivs
	}
	out := make([]Interval, 0, len(ivs)+len(cuts))
	j := sort.Search(len(cuts), func(i int) bool { return cuts[i].End.After(ivs[0].Start) })
	for _, iv := range ivs {
		for j < len(cuts) && !cuts[j].End.After(iv.Start) {
			j++
		}
		start := iv.Start
		for k := j; k < len(cuts) && cuts[k].Start.Before(iv.End); k++ {
			if cuts[k].Start.After(start) {
				out = append(out, Interval{Start: start, End: cuts[k].Start})
			}
			start = cuts[k].End
		}
		if start.Before(iv.End) {
			out = append(out, Interval{Start: start, End: iv.End})
		}
	}
	return out
}

// civilDate is a calendar date with no time zone attached.
type civilDate struct {
	year  int
	month time.Month
	day   int
}

func dateOf(t time.Time) civilDate {
	year, month, day := t.Date()
	return civilDate{year: year, month: month, day: day}
}

// parseDate parses a strict "2006-01-02" local date.
func parseDate(s string) (civilDate, bool) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return civilDate{}, false
	}
	return dateOf(t), true
}

func (d civilDate) utcMidnight() time.Time {
	return time.Date(d.year, d.month, d.day, 0, 0, 0, 0, time.UTC)
}

func (d civilDate) addDays(n int) civilDate {
	return dateOf(time.Date(d.year, d.month, d.day+n, 0, 0, 0, 0, time.UTC))
}

func (d civilDate) weekday() time.Weekday { return d.utcMidnight().Weekday() }

// before reports whether d is an earlier date than other.
func (d civilDate) before(other civilDate) bool {
	return d.utcMidnight().Before(other.utcMidnight())
}

// at returns the instant of the given minutes after local midnight on d in loc,
// resolved by time.Date.
func (d civilDate) at(minutes int, loc *time.Location) time.Time {
	return time.Date(d.year, d.month, d.day, minutes/60, minutes%60, 0, 0, loc)
}
