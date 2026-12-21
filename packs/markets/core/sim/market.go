// From dedun/core/sim/market.go, 5 Dec 2026; changes: module path renamed; removed Funding event observation.

package sim

import (
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/sim/internal/lob"
)

// marketView is the exchange's own record of the latest prices it has seen,
// used for marks, margin, fees on option underlyings and delivery. It is
// separate from the fill model's view: the model decides executions, the
// exchange values positions.
type marketView struct {
	// marks are venue mark prices: MarkPrice events, option tickers' marks
	// and the close of mark bars.
	marks map[instrument.ID]decimal.Decimal
	// last is the latest traded or quoted price: trade bars' close, trade
	// prints and quote mids. It stands in for a mark until one arrives.
	last map[instrument.ID]decimal.Decimal
	// index is the latest index price by name, such as "btc_usd".
	index map[string]decimal.Decimal
	// underlying is the latest underlying price an option ticker reported.
	underlying map[instrument.ID]decimal.Decimal
	// books are the displayed books, built from snapshots and deltas, whose
	// midpoint stands in for a price when no trade or quote has been seen.
	books map[instrument.ID]*lob.Book
}

func newMarketView() *marketView {
	return &marketView{
		marks:      map[instrument.ID]decimal.Decimal{},
		last:       map[instrument.ID]decimal.Decimal{},
		index:      map[string]decimal.Decimal{},
		underlying: map[instrument.ID]decimal.Decimal{},
		books:      map[instrument.ID]*lob.Book{},
	}
}

var two = decimal.FromInt(2)

// mid returns the midpoint of a bid and ask, or whichever side exists.
func mid(bid, ask decimal.Decimal) (decimal.Decimal, bool) {
	switch {
	case bid.IsPositive() && ask.IsPositive():
		// Dividing by two cannot fail.
		midpoint, _ := bid.Add(ask).Quo(two, 18, decimal.ToNearestEven)
		return midpoint, true
	case bid.IsPositive():
		return bid, true
	case ask.IsPositive():
		return ask, true
	}
	return decimal.Zero, false
}

// observe records an event's prices.
func (m *marketView) observe(e marketdata.Event) {
	switch {
	case e.Mark != nil:
		if e.Mark.Price.IsPositive() {
			m.marks[e.Mark.Instrument] = e.Mark.Price
		}
	case e.Index != nil:
		if e.Index.Price.IsPositive() {
			m.index[e.Index.Index] = e.Index.Price
		}
	case e.Book != nil:
		b := &lob.Book{}
		b.Snapshot(e.Book.Bids, e.Book.Asks)
		m.books[e.Book.Instrument] = b
		if p, ok := b.Reference(); ok {
			m.last[e.Book.Instrument] = p
		}
	case e.BookDelta != nil:
		b := m.books[e.BookDelta.Instrument]
		if b == nil {
			b = &lob.Book{}
			m.books[e.BookDelta.Instrument] = b
		}
		b.Delta(e.BookDelta.Bids, e.BookDelta.Asks)
		if p, ok := b.Reference(); ok {
			m.last[e.BookDelta.Instrument] = p
		}
	case e.Trade != nil:
		if e.Trade.Price.IsPositive() {
			m.last[e.Trade.Instrument] = e.Trade.Price
		}
	case e.Quote != nil:
		if p, ok := mid(e.Quote.Bid, e.Quote.Ask); ok {
			m.last[e.Quote.Instrument] = p
		}
	case e.Bar != nil:
		if !e.Bar.Close.IsPositive() {
			return
		}
		switch e.Bar.Source {
		case marketdata.BarOfTrades:
			m.last[e.Bar.Instrument] = e.Bar.Close
		case marketdata.BarOfMark:
			m.marks[e.Bar.Instrument] = e.Bar.Close
		}
	case e.OptionTicker != nil:
		t := e.OptionTicker
		if t.Mark.IsPositive() {
			m.marks[t.Instrument] = t.Mark
		}
		if t.UnderlyingPrice.IsPositive() {
			m.underlying[t.Instrument] = t.UnderlyingPrice
		}
		if p, ok := mid(t.Bid, t.Ask); ok {
			m.last[t.Instrument] = p
		}
	}
}

// price is the price a position is valued at: the mark if one has been seen,
// otherwise the latest traded or quoted price.
func (m *marketView) price(id instrument.ID) (decimal.Decimal, bool) {
	if p, ok := m.marks[id]; ok {
		return p, true
	}
	p, ok := m.last[id]
	return p, ok
}

// underlyingPrice is the price of an option's underlying: the index named in
// the spec, or failing that the underlying price the option ticker reported.
func (m *marketView) underlyingPrice(spec instrument.Spec) (decimal.Decimal, bool) {
	if p, ok := m.index[spec.Underlying]; ok && spec.Underlying != "" {
		return p, true
	}
	p, ok := m.underlying[spec.ID]
	return p, ok
}
