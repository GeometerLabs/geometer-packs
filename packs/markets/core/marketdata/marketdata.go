// From dedun/core/marketdata/marketdata.go, 5 Dec 2026; changes: module path renamed; removed Funding, OpenInterest, and ADLQuantile event kinds and payloads.

// Package marketdata defines canonical public market events: trades, order
// books, bars, mark, index and funding prices, open interest, and the stream
// status changes that tell consumers when data may be missing.
//
// Invariants:
//   - Prices and sizes are exact decimals. Sizes are in the instrument's
//     quantity unit (see core/instrument).
//   - Every event carries the venue's timestamp and the time Dedun received
//     it, so replays can order by either and measure latency.
//   - Gaps, reconnects and staleness are events in the stream, never hidden:
//     a consumer that sees a gap knows its state may be wrong.
//   - There is one rebuilt order book, OrderBook, for every consumer that
//     reads depth (the engine's pipeline, the runtime's depth caps, the
//     recorder's depth summaries), so they cannot disagree on what a band
//     holds.
package marketdata

import (
	"errors"
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

// ErrInvalidEvent is wrapped by every event validation failure.
var ErrInvalidEvent = errors.New("marketdata: invalid event")

// Times records when the venue stamped an event and when Dedun received it.
type Times struct {
	Exchange time.Time `json:"exchange_time"`
	Received time.Time `json:"received_time"`
}

// Aggressor is the side that took liquidity in a trade.
type Aggressor string

// Aggressor sides; Unknown when the venue does not say.
const (
	Buy     Aggressor = "buy"
	Sell    Aggressor = "sell"
	Unknown Aggressor = ""
)

// Trade is one public trade.
type Trade struct {
	Instrument instrument.ID   `json:"instrument"`
	ID         string          `json:"id"`
	Price      decimal.Decimal `json:"price"`
	Size       decimal.Decimal `json:"size"`
	Aggressor  Aggressor       `json:"aggressor,omitempty"`
	Times
}

// Level is one price level of an order book. In a delta, a zero size
// removes the level.
type Level struct {
	Price decimal.Decimal `json:"price"`
	Size  decimal.Decimal `json:"size"`
}

// Book is an order book snapshot: bids best (highest) first, asks best
// (lowest) first, to the depth the venue sent.
type Book struct {
	Instrument instrument.ID `json:"instrument"`
	Bids       []Level       `json:"bids"`
	Asks       []Level       `json:"asks"`
	Times
}

// BookDelta changes some levels of a book.
type BookDelta struct {
	Instrument instrument.ID `json:"instrument"`
	Bids       []Level       `json:"bids,omitempty"`
	Asks       []Level       `json:"asks,omitempty"`
	Times
}

// Quote is the best bid and ask. A zero price means the venue showed no
// order on that side.
type Quote struct {
	Instrument instrument.ID   `json:"instrument"`
	Bid        decimal.Decimal `json:"bid"`
	BidSize    decimal.Decimal `json:"bid_size"`
	Ask        decimal.Decimal `json:"ask"`
	AskSize    decimal.Decimal `json:"ask_size"`
	Times
}

// BarSource names the price series a bar summarises.
type BarSource string

// Bar sources. The empty source means trades, so trade bars need not say so.
const (
	BarOfTrades       BarSource = ""
	BarOfMark         BarSource = "mark"
	BarOfIndex        BarSource = "index"
	BarOfPremiumIndex BarSource = "premium_index"
)

// Bar summarises a price series over [Start, Start+Interval). It is only
// known once the interval has closed; see Event.AvailableAt.
type Bar struct {
	Instrument instrument.ID   `json:"instrument"`
	Source     BarSource       `json:"source,omitempty"`
	Start      time.Time       `json:"start"`
	Interval   time.Duration   `json:"interval"`
	Open       decimal.Decimal `json:"open"`
	High       decimal.Decimal `json:"high"`
	Low        decimal.Decimal `json:"low"`
	Close      decimal.Decimal `json:"close"`
	Volume     decimal.Decimal `json:"volume"`
	Trades     int64           `json:"trades,omitempty"`
	Times
}

// MarkPrice is the venue's mark price for an instrument, which drives
// unrealised P&L, margin and liquidation.
type MarkPrice struct {
	Instrument instrument.ID   `json:"instrument"`
	Price      decimal.Decimal `json:"price"`
	Times
}

// IndexPrice is a venue index, such as "btc_usd".
type IndexPrice struct {
	Index string          `json:"index"`
	Price decimal.Decimal `json:"price"`
	Times
}

// OptionTicker is an option's quote together with the venue's mark price,
// implied volatilities and greeks. Volatilities are annualised fractions
// (0.55 for 55%); adapters convert venues that quote percentages. A zero
// bid or ask means the venue showed no order on that side.
type OptionTicker struct {
	Instrument instrument.ID   `json:"instrument"`
	Bid        decimal.Decimal `json:"bid"`
	BidSize    decimal.Decimal `json:"bid_size"`
	Ask        decimal.Decimal `json:"ask"`
	AskSize    decimal.Decimal `json:"ask_size"`
	// Mark is the venue's mark price, in the option's premium asset.
	Mark   decimal.Decimal `json:"mark"`
	MarkIV decimal.Decimal `json:"mark_iv"`
	BidIV  decimal.Decimal `json:"bid_iv,omitzero"`
	AskIV  decimal.Decimal `json:"ask_iv,omitzero"`
	// UnderlyingPrice is the price the venue priced the option against, and
	// UnderlyingName names it: an index or the matching future.
	UnderlyingPrice decimal.Decimal `json:"underlying_price"`
	UnderlyingName  string          `json:"underlying_name,omitempty"`
	OpenInterest    decimal.Decimal `json:"open_interest"`
	Delta           decimal.Decimal `json:"delta"`
	Gamma           decimal.Decimal `json:"gamma"`
	Vega            decimal.Decimal `json:"vega"`
	Theta           decimal.Decimal `json:"theta"`
	Times
}

// DepthBand is how much rests within Bps basis points of the mid price on
// each side of a book.
type DepthBand struct {
	Bps int `json:"bps"`
	// BidSize is the total size, in the instrument's quantity unit, of the
	// bid levels priced at or above mid × (1 − Bps/10000); AskSize that of the
	// ask levels at or below mid × (1 + Bps/10000).
	BidSize decimal.Decimal `json:"bid_size"`
	AskSize decimal.Decimal `json:"ask_size"`
	// Partial says the band reaches past the part of the book the source
	// knew (a snapshot cut at a level count): the sizes are lower bounds, not
	// the depth.
	Partial bool `json:"partial,omitempty"`
}

// Depth summarises an order book as the size resting within bands around its
// mid price: the figure the depth-based size caps and the crash replays use
// (a share of the book within 10 and 50 bps), kept without the ladder it came
// from. It is derived by OrderBook.Depth from a book Dedun rebuilt itself, so
// it is only as good as that rebuild: a source that lost its place says so
// with a Gap status and emits no depth until it has a fresh snapshot.
type Depth struct {
	Instrument instrument.ID `json:"instrument"`
	// Bid and Ask are the best prices; the mid is their average.
	Bid decimal.Decimal `json:"bid"`
	Ask decimal.Decimal `json:"ask"`
	// Bands are in increasing order of Bps.
	Bands []DepthBand `json:"bands"`
	Times
}

// Band returns the band of the given width in basis points, if the summary
// has one.
func (d Depth) Band(bps int) (DepthBand, bool) {
	for _, b := range d.Bands {
		if b.Bps == bps {
			return b, true
		}
	}
	return DepthBand{}, false
}

// StatusKind is a change in a stream's health.
type StatusKind string

// Stream status kinds.
const (
	// Connected marks the start of data after (re)connecting. State built
	// before it must be rebuilt from a fresh snapshot.
	Connected StatusKind = "connected"
	// Gap means messages were lost between two sequence numbers.
	Gap StatusKind = "gap"
	// Stale means no data arrived for longer than the feed's limit.
	Stale StatusKind = "stale"
)

// Status reports a change in stream health for one instrument, or for the
// whole connection when Instrument is empty. Kinds narrows a connection-level
// status to the event kinds that connection carries, for venues that spread
// one subscription over several connections; empty means every kind.
type Status struct {
	Kind       StatusKind    `json:"kind"`
	Instrument instrument.ID `json:"instrument,omitempty"`
	Kinds      []Kind        `json:"kinds,omitempty"`
	Detail     string        `json:"detail,omitempty"`
	Times
}

// Kind names an event's payload.
type Kind string

// Event kinds, one per payload type.
const (
	KindTrade        Kind = "trade"
	KindBook         Kind = "book"
	KindBookDelta    Kind = "book_delta"
	KindQuote        Kind = "quote"
	KindBar          Kind = "bar"
	KindMark         Kind = "mark"
	KindIndex        Kind = "index"
	KindOptionTicker Kind = "option_ticker"
	KindStatus       Kind = "status"
	KindDepth        Kind = "depth"
)

// Event is one message from a market stream. Exactly the payload named by
// Kind is set.
type Event struct {
	Kind  Kind   `json:"kind"`
	Venue string `json:"venue"`
	// Sequence is the venue's sequence number for the message, or zero when
	// the venue does not sequence it; ordering is then best effort.
	Sequence uint64 `json:"sequence,omitempty"`
	// PrevSequence is the sequence the venue says this message follows, for
	// venues that chain updates explicitly (book deltas). When it is set, the
	// chain is unbroken only if it equals the previous message's Sequence;
	// when it is zero, consecutive messages must step Sequence by one.
	PrevSequence uint64        `json:"prev_sequence,omitempty"`
	Trade        *Trade        `json:"trade,omitempty"`
	Book         *Book         `json:"book,omitempty"`
	BookDelta    *BookDelta    `json:"book_delta,omitempty"`
	Quote        *Quote        `json:"quote,omitempty"`
	Bar          *Bar          `json:"bar,omitempty"`
	Mark         *MarkPrice    `json:"mark,omitempty"`
	Index        *IndexPrice   `json:"index,omitempty"`
	OptionTicker *OptionTicker `json:"option_ticker,omitempty"`
	Status       *Status       `json:"status,omitempty"`
	Depth        *Depth        `json:"depth,omitempty"`
}

// Validate checks that exactly the payload named by Kind is set and that it
// carries both timestamps.
func (e Event) Validate() error {
	if e.Venue == "" {
		return fmt.Errorf("%w: venue is required", ErrInvalidEvent)
	}
	payloads := map[Kind]*Times{}
	add := func(kind Kind, set bool, times func() *Times) {
		if set {
			payloads[kind] = times()
		}
	}
	add(KindTrade, e.Trade != nil, func() *Times { return &e.Trade.Times })
	add(KindBook, e.Book != nil, func() *Times { return &e.Book.Times })
	add(KindBookDelta, e.BookDelta != nil, func() *Times { return &e.BookDelta.Times })
	add(KindQuote, e.Quote != nil, func() *Times { return &e.Quote.Times })
	add(KindBar, e.Bar != nil, func() *Times { return &e.Bar.Times })
	add(KindMark, e.Mark != nil, func() *Times { return &e.Mark.Times })
	add(KindIndex, e.Index != nil, func() *Times { return &e.Index.Times })
	add(KindOptionTicker, e.OptionTicker != nil, func() *Times { return &e.OptionTicker.Times })
	add(KindStatus, e.Status != nil, func() *Times { return &e.Status.Times })
	add(KindDepth, e.Depth != nil, func() *Times { return &e.Depth.Times })
	times, ok := payloads[e.Kind]
	if !ok || len(payloads) != 1 {
		return fmt.Errorf("%w: kind %q needs exactly its own payload, found %d payloads", ErrInvalidEvent, e.Kind, len(payloads))
	}
	if times.Exchange.IsZero() || times.Received.IsZero() {
		return fmt.Errorf("%w: %s event needs exchange and received times", ErrInvalidEvent, e.Kind)
	}
	return nil
}
