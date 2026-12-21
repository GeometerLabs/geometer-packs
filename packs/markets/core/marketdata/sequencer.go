// From dedun/core/marketdata/sequencer.go, 5 Dec 2026; changes: module path renamed.

package marketdata

import (
	"slices"
	"time"
)

// Sequencer puts live events from several streams into Compare order, the
// order replays use, so the live runtime sees events exactly as a replay of
// the same events would.
//
// It holds each event until the caller's watermark (the time before which
// no more events are expected) reaches the event's AvailableAt, then
// releases the held events in order. An event that arrives after a later
// event was released is late: Push reports it and does not hold it, so the
// past is never rewritten. The caller decides what a late event means
// (count it, alert, or treat the stream as gapped).
//
// The Sequencer has no clock; the caller passes the watermark, which keeps
// it deterministic.
type Sequencer struct {
	held []Event
	// last is the AvailableAt of the latest released event.
	last     time.Time
	released bool
}

// Push offers an event. It returns false, without holding the event, when
// the event is late.
func (s *Sequencer) Push(e Event) bool {
	if s.released && e.AvailableAt().Before(s.last) {
		return false
	}
	i, _ := slices.BinarySearchFunc(s.held, e, Compare)
	s.held = slices.Insert(s.held, i, e)
	return true
}

// Release returns, in Compare order, every held event available at or
// before the watermark.
func (s *Sequencer) Release(watermark time.Time) []Event {
	n := 0
	for n < len(s.held) && !s.held[n].AvailableAt().After(watermark) {
		n++
	}
	if n == 0 {
		return nil
	}
	out := slices.Clone(s.held[:n])
	s.held = slices.Delete(s.held, 0, n)
	s.last, s.released = out[n-1].AvailableAt(), true
	return out
}

// Held is the number of events waiting for the watermark.
func (s *Sequencer) Held() int { return len(s.held) }

// Last is the AvailableAt of the latest released event, and false before
// any release.
func (s *Sequencer) Last() (time.Time, bool) { return s.last, s.released }
