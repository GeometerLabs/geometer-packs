// From dedun/core/runtime/market.go, 5 Dec 2026; changes: module path renamed.

package runtime

import (
	"math"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/risk"
)

// Market is the runtime's view of prices, built only from events it has
// seen, so it never knows more than the event being processed.
//
// Marks come from the venue's mark price when it publishes one, otherwise
// from the latest trade-bar close, quote midpoint or trade, in that order of
// preference. Volume over the last 24 hours and daily volatility come from
// trade bars. Order books, when the feed carries them, are kept for the
// gate's depth caps.
type Market struct {
	last        time.Time
	instruments map[instrument.ID]*quoteState
	indexes     map[string]decimal.Decimal
	indexAt     map[string]time.Time
	// books holds the order books built from Book and BookDelta events, for
	// the gate's depth caps. A book does not move the mark or the market's
	// activity time: marks never rest on it.
	books map[instrument.ID]*marketdata.OrderBook
}

type quoteState struct {
	venueMark          decimal.Decimal // from MarkPrice events
	derivedMark        decimal.Decimal // latest bar close, mid or trade
	bid, ask           decimal.Decimal
	volume             []volumeBucket // trade-bar volume within the last 24h
	prevClose          float64
	ewmaVariance       float64 // of bar log returns, per bar
	barsSeen           int
	barInterval        time.Duration
	lastMarkUpdate     time.Time
	lastMarketActivity time.Time
}

type volumeBucket struct {
	end    time.Time
	volume decimal.Decimal
}

// volatilityHalfLife is the half-life, in bars, of the volatility estimate.
const volatilityHalfLife = 24.0

// NewMarket returns an empty market view.
func NewMarket() *Market {
	return &Market{instruments: map[instrument.ID]*quoteState{}, indexes: map[string]decimal.Decimal{},
		indexAt: map[string]time.Time{}, books: map[instrument.ID]*marketdata.OrderBook{}}
}

func (m *Market) state(id instrument.ID) *quoteState {
	s, ok := m.instruments[id]
	if !ok {
		s = &quoteState{}
		m.instruments[id] = s
	}
	return s
}

// Update folds one event into the view. Events must arrive in
// marketdata.Compare order.
func (m *Market) Update(e marketdata.Event) {
	at := e.AvailableAt()
	if at.After(m.last) {
		m.last = at
	}
	switch {
	case e.Mark != nil:
		s := m.state(e.Mark.Instrument)
		s.venueMark, s.lastMarkUpdate, s.lastMarketActivity = e.Mark.Price, at, at
	case e.Index != nil:
		m.indexes[e.Index.Index], m.indexAt[e.Index.Index] = e.Index.Price, at
	case e.Book != nil, e.BookDelta != nil:
		id := instrument.ID("")
		if e.Book != nil {
			id = e.Book.Instrument
		} else {
			id = e.BookDelta.Instrument
		}
		b, ok := m.books[id]
		if !ok {
			b = &marketdata.OrderBook{}
			m.books[id] = b
		}
		b.Apply(e)
	case e.Status != nil:
		m.status(e.Status)
	case e.Quote != nil:
		s := m.state(e.Quote.Instrument)
		s.bid, s.ask, s.lastMarketActivity = e.Quote.Bid, e.Quote.Ask, at
		if e.Quote.Bid.IsPositive() && e.Quote.Ask.IsPositive() {
			mid, _ := e.Quote.Bid.Add(e.Quote.Ask).Quo(decimal.FromInt(2), 18, decimal.ToNearestEven)
			s.derivedMark = mid
		}
	case e.OptionTicker != nil:
		// An option's ticker carries the venue's mark and the touch. The mark is
		// the venue's own, as a MarkPrice event is; a one-sided or empty touch
		// is kept as the venue showed it, and the mark alone prices the option.
		t := e.OptionTicker
		s := m.state(t.Instrument)
		s.bid, s.ask, s.lastMarketActivity = t.Bid, t.Ask, at
		if t.Mark.IsPositive() {
			s.venueMark, s.lastMarkUpdate = t.Mark, at
		}
	case e.Trade != nil:
		s := m.state(e.Trade.Instrument)
		s.derivedMark, s.lastMarketActivity = e.Trade.Price, at
	case e.Bar != nil:
		m.updateBar(e.Bar, at)
	}
}

// status forgets the books a reconnect or gap may have broken: depth that
// cannot be trusted is no depth, until the next snapshot.
func (m *Market) status(st *marketdata.Status) {
	if st.Kind != marketdata.Connected && st.Kind != marketdata.Gap {
		return
	}
	if len(st.Kinds) > 0 && !slices.Contains(st.Kinds, marketdata.KindBook) && !slices.Contains(st.Kinds, marketdata.KindBookDelta) {
		return
	}
	for id, b := range m.books {
		if st.Instrument == "" || st.Instrument == id {
			b.Reset()
		}
	}
}

func (m *Market) updateBar(b *marketdata.Bar, at time.Time) {
	s := m.state(b.Instrument)
	// Any bar for the instrument shows its feed is alive, whichever series
	// it summarises; at one instant the trade bar sorts after the mark and
	// index bars, so counting only trade bars would make the earlier events
	// of the instant look an interval old.
	s.lastMarketActivity = at
	switch b.Source {
	case marketdata.BarOfMark:
		s.venueMark, s.lastMarkUpdate = b.Close, at
		return
	case marketdata.BarOfIndex, marketdata.BarOfPremiumIndex:
		return
	}
	s.derivedMark, s.lastMarketActivity, s.barInterval = b.Close, at, b.Interval
	s.volume = append(s.volume, volumeBucket{end: at, volume: b.Volume})
	cutoff := at.Add(-24 * time.Hour)
	drop := 0
	for drop < len(s.volume) && !s.volume[drop].end.After(cutoff) {
		drop++
	}
	s.volume = s.volume[drop:]
	if c := b.Close.Float64(); c > 0 {
		if s.prevClose > 0 {
			r := math.Log(c / s.prevClose)
			alpha := 1 - math.Pow(0.5, 1/volatilityHalfLife)
			if s.barsSeen == 1 {
				s.ewmaVariance = r * r
			} else {
				s.ewmaVariance = (1-alpha)*s.ewmaVariance + alpha*r*r
			}
		}
		s.prevClose = c
		s.barsSeen++
	}
}

// Now is the availability time of the latest event seen.
func (m *Market) Now() time.Time { return m.last }

// Mark returns the instrument's mark: the venue's own mark if it publishes
// one, otherwise the latest close, mid or trade.
func (m *Market) Mark(id instrument.ID) (decimal.Decimal, bool) {
	s, ok := m.instruments[id]
	if !ok {
		return decimal.Zero, false
	}
	if s.venueMark.IsPositive() {
		return s.venueMark, true
	}
	if s.derivedMark.IsPositive() {
		return s.derivedMark, true
	}
	return decimal.Zero, false
}

// Touch returns the best bid and ask, zero when unknown.
func (m *Market) Touch(id instrument.ID) (bid, ask decimal.Decimal) {
	if s, ok := m.instruments[id]; ok {
		return s.bid, s.ask
	}
	return decimal.Zero, decimal.Zero
}

// Index returns a venue index price by name.
func (m *Market) Index(name string) (decimal.Decimal, bool) {
	p, ok := m.indexes[name]
	return p, ok
}

// IndexAt returns a venue index price by name and when it was last seen.
func (m *Market) IndexAt(name string) (decimal.Decimal, time.Time, bool) {
	p, ok := m.indexes[name]
	return p, m.indexAt[name], ok
}

// Depth returns the size shown within the near and far bands (basis points
// of the mid) of an instrument's book, in the gate's form; false when no
// synced book with both sides is known.
func (m *Market) Depth(id instrument.ID, near, far decimal.Decimal) (risk.BookDepth, bool) {
	b, ok := m.books[id]
	if !ok {
		return risk.BookDepth{}, false
	}
	mid, ok := b.Mid()
	if !ok {
		return risk.BookDepth{}, false
	}
	bn, an, _ := b.DepthWithin(near)
	bf, af, _ := b.DepthWithin(far)
	return risk.BookDepth{At: b.At(), Mid: mid, NearBPS: near, FarBPS: far, BidNear: bn, AskNear: an, BidFar: bf, AskFar: af}, true
}

// Volume24h is the instrument's trade-bar volume over the 24 hours before
// the latest event, in its quantity unit.
func (m *Market) Volume24h(id instrument.ID) decimal.Decimal {
	s, ok := m.instruments[id]
	if !ok {
		return decimal.Zero
	}
	total := decimal.Zero
	for _, b := range s.volume {
		total = total.Add(b.volume)
	}
	return total
}

// DailyVolatility is the exponentially weighted volatility of bar returns
// scaled to one day, as a fraction of price; zero until two bars are seen.
func (m *Market) DailyVolatility(id instrument.ID) decimal.Decimal {
	s, ok := m.instruments[id]
	if !ok || s.barsSeen < 2 || s.barInterval <= 0 {
		return decimal.Zero
	}
	perDay := float64(24*time.Hour) / float64(s.barInterval)
	v, err := decimal.FromFloat64(math.Sqrt(s.ewmaVariance * perDay))
	if err != nil {
		return decimal.Zero
	}
	return v.Round(8, decimal.ToNearestEven)
}

// LastActivity is when the instrument last traded or was quoted.
func (m *Market) LastActivity(id instrument.ID) time.Time {
	if s, ok := m.instruments[id]; ok {
		return s.lastMarketActivity
	}
	return time.Time{}
}
