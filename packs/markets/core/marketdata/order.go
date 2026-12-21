// From dedun/core/marketdata/order.go, 5 Dec 2026; changes: module path renamed; removed Funding, OpenInterest, and ADLQuantile event handling.

package marketdata

import (
	"bytes"
	"encoding/json"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
)

// Instrument returns the instrument an event is about, or "" for index
// prices and connection-level status events.
func (e Event) Instrument() instrument.ID {
	switch {
	case e.Trade != nil:
		return e.Trade.Instrument
	case e.Book != nil:
		return e.Book.Instrument
	case e.BookDelta != nil:
		return e.BookDelta.Instrument
	case e.Quote != nil:
		return e.Quote.Instrument
	case e.Bar != nil:
		return e.Bar.Instrument
	case e.Mark != nil:
		return e.Mark.Instrument
	case e.OptionTicker != nil:
		return e.OptionTicker.Instrument
	case e.Status != nil:
		return e.Status.Instrument
	case e.Depth != nil:
		return e.Depth.Instrument
	}
	return ""
}

// Subject returns what the event is about: the instrument, or the index name
// for index prices.
func (e Event) Subject() string {
	if e.Index != nil {
		return e.Index.Index
	}
	return string(e.Instrument())
}

// times returns the payload's timestamps.
func (e Event) times() Times {
	switch {
	case e.Trade != nil:
		return e.Trade.Times
	case e.Book != nil:
		return e.Book.Times
	case e.BookDelta != nil:
		return e.BookDelta.Times
	case e.Quote != nil:
		return e.Quote.Times
	case e.Bar != nil:
		return e.Bar.Times
	case e.Mark != nil:
		return e.Mark.Times
	case e.Index != nil:
		return e.Index.Times
	case e.OptionTicker != nil:
		return e.OptionTicker.Times
	case e.Status != nil:
		return e.Status.Times
	case e.Depth != nil:
		return e.Depth.Times
	}
	return Times{}
}

// AvailableAt is the earliest time a strategy may know the event, which is
// what replays order by:
//   - a bar at the end of its interval, never its start, since its close,
//     high and low are unknown until then;
//   - a settled funding rate at its funding time;
//   - everything else at the venue's timestamp.
//
// Using the venue's time rather than Dedun's receive time makes recorded
// and downloaded history replay the same way; simulators add latency on
// top.
func (e Event) AvailableAt() time.Time {
	if e.Bar != nil {
		return e.Bar.Start.Add(e.Bar.Interval)
	}
	return e.times().Exchange
}

// kindRank orders kinds that become available at the same instant: state
// changes before prices, prices before derived values, bars last so a bar
// never precedes the ticks inside it. A depth summary shares the rank of the
// book deltas it is derived from; kinds of equal rank are ordered by name.
var kindRank = map[Kind]int{
	KindStatus: 0, KindBook: 1, KindBookDelta: 2, KindTrade: 3, KindQuote: 4,
	KindIndex: 5, KindMark: 6, KindOptionTicker: 7, KindBar: 10,
	KindDepth: 2,
}

// Compare is the total order replays use: by AvailableAt, then kind, venue,
// subject and sequence, and finally by canonical encoding, so two different
// events never compare equal and every replay of the same events yields the
// same sequence.
func Compare(a, b Event) int {
	if c := a.AvailableAt().Compare(b.AvailableAt()); c != 0 {
		return c
	}
	ra, okA := kindRank[a.Kind]
	rb, okB := kindRank[b.Kind]
	if !okA {
		ra = len(kindRank)
	}
	if !okB {
		rb = len(kindRank)
	}
	if ra != rb {
		return ra - rb
	}
	if a.Kind != b.Kind {
		return strings.Compare(string(a.Kind), string(b.Kind))
	}
	if c := strings.Compare(a.Venue, b.Venue); c != 0 {
		return c
	}
	if c := strings.Compare(a.Subject(), b.Subject()); c != 0 {
		return c
	}
	if a.Sequence != b.Sequence {
		if a.Sequence < b.Sequence {
			return -1
		}
		return 1
	}
	return bytes.Compare(Canonical(a), Canonical(b))
}

// Canonical returns the event's canonical JSON encoding, the form digests of
// event streams are computed over. Decimals are normalised and times are
// RFC 3339 in UTC, so equal events always encode identically.
func Canonical(e Event) []byte {
	data, err := json.Marshal(normalised(e))
	if err != nil {
		// Every field is a plain value, decimal or time; Marshal cannot fail.
		panic(err)
	}
	return data
}

// normalised returns a copy of e with every timestamp in UTC.
func normalised(e Event) Event {
	utc := func(t *Times) {
		t.Exchange = t.Exchange.UTC()
		t.Received = t.Received.UTC()
	}
	switch {
	case e.Trade != nil:
		v := *e.Trade
		utc(&v.Times)
		e.Trade = &v
	case e.Book != nil:
		v := *e.Book
		utc(&v.Times)
		e.Book = &v
	case e.BookDelta != nil:
		v := *e.BookDelta
		utc(&v.Times)
		e.BookDelta = &v
	case e.Quote != nil:
		v := *e.Quote
		utc(&v.Times)
		e.Quote = &v
	case e.Bar != nil:
		v := *e.Bar
		utc(&v.Times)
		v.Start = v.Start.UTC()
		e.Bar = &v
	case e.Mark != nil:
		v := *e.Mark
		utc(&v.Times)
		e.Mark = &v
	case e.Index != nil:
		v := *e.Index
		utc(&v.Times)
		e.Index = &v
	case e.OptionTicker != nil:
		v := *e.OptionTicker
		utc(&v.Times)
		e.OptionTicker = &v
	case e.Status != nil:
		v := *e.Status
		utc(&v.Times)
		e.Status = &v
	case e.Depth != nil:
		v := *e.Depth
		utc(&v.Times)
		e.Depth = &v
	}
	return e
}
