// From dedun/core/marketdata/book.go, 5 Dec 2026; changes: module path renamed.

package marketdata

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

// Errors returned by OrderBook.
var (
	// ErrNoBook is returned when a book has no bid or no ask, so it has no mid
	// price to measure depth around.
	ErrNoBook = errors.New("marketdata: book has no best bid and ask")
	// ErrCrossedBook is returned when the best bid is not below the best ask:
	// the book was rebuilt wrongly, or the venue's data is inconsistent, and
	// no depth is read from it.
	ErrCrossedBook = errors.New("marketdata: best bid is not below best ask")
	// ErrBadBands is returned for depth bands that are not positive, at most
	// 10000 basis points, and strictly increasing.
	ErrBadBands = errors.New("marketdata: depth bands must be positive, at most 10000 and increasing")
)

// OrderBook is one instrument's order book rebuilt from a venue's snapshot
// and the deltas that follow it, the way a venue's stream defines it: a
// level's size replaces the old size, and a size of zero removes the level.
// It is the one book state Dedun keeps: the engine's pipeline folds every
// snapshot and delta into one and forwards conflated snapshots of it
// (Snapshot), the runtime's market view keeps one for the gate's depth caps
// (DepthWithin), and the recorder's depth source summarises one as Depth
// events (Depth).
//
// It holds only what it is told: whether the deltas continue the snapshot
// is the stream's business (sequence numbers, Gap statuses). A consumer that
// sees a gap or a reconnect calls Reset, and the book then ignores deltas
// until the next snapshot: a book built from deltas alone is not the
// venue's.
//
// A venue's snapshot may be cut at a number of levels (Binance's is 1000 a
// side at most on futures, which for a 0.1 tick on BTC is under 17 bps).
// Beyond the worst level of a cut snapshot the book is unknown, not empty,
// and a delta there cannot repair that: on a side the snapshot filled to
// SnapshotLevels the book ignores levels beyond the edge of what it was
// given, and Depth reports a band that reaches past that edge as Partial, a
// lower bound, never as exact. DepthWithin and Snapshot read the same
// levels, so their sizes there are lower bounds too.
//
// Invariants: bids are sorted best (highest) first and asks best (lowest)
// first, one level per price; no level has a non-positive size; band edges
// are compared in exact decimal arithmetic, with no division; a crossed or
// locked book has no mid and gives no depth.
//
// The zero value is an empty, unsynced book whose snapshots are taken as
// whole. It is not safe for concurrent use.
type OrderBook struct {
	// SnapshotLevels is the number of levels per side the venue cuts a
	// snapshot at: a snapshot side with that many levels or more may continue
	// beyond what it shows, and is bounded at its worst level. Zero says
	// snapshots are the whole book. Set it before the first snapshot.
	SnapshotLevels int

	bids []Level // best (highest) first
	asks []Level // best (lowest) first

	// A side is bounded when its snapshot was cut at a level count: the book
	// is known only up to edge, the price of the worst level the snapshot had.
	bidBounded, askBounded bool
	bidEdge, askEdge       decimal.Decimal

	at     time.Time
	synced bool
}

// Apply folds a Book or BookDelta event into the book and reports whether it
// changed it: a snapshot always does, a delta only once a snapshot is behind
// it. Other events are ignored.
func (b *OrderBook) Apply(e Event) bool {
	switch {
	case e.Book != nil:
		b.Load(*e.Book)
		return true
	case e.BookDelta != nil:
		return b.Update(*e.BookDelta)
	}
	return false
}

// Load replaces the book with a snapshot. Levels of non-positive size are
// dropped, as are repeats of a price (the last one wins); the order the venue
// sent them in does not matter. A side the snapshot filled to SnapshotLevels
// is bounded at its worst level.
func (b *OrderBook) Load(snapshot Book) {
	b.bids = collect(snapshot.Bids, true)
	b.asks = collect(snapshot.Asks, false)
	b.bidBounded, b.askBounded = false, false
	b.bidEdge, b.askEdge = decimal.Zero, decimal.Zero
	if limit := b.SnapshotLevels; limit > 0 && len(snapshot.Bids) >= limit && len(b.bids) > 0 {
		b.bidBounded, b.bidEdge = true, b.bids[len(b.bids)-1].Price
	}
	if limit := b.SnapshotLevels; limit > 0 && len(snapshot.Asks) >= limit && len(b.asks) > 0 {
		b.askBounded, b.askEdge = true, b.asks[len(b.asks)-1].Price
	}
	b.at, b.synced = snapshot.Exchange, true
}

// Update applies a delta and reports whether it did: a delta before the
// first snapshot, or after a Reset, is ignored. On a bounded side, levels
// beyond the edge are ignored.
func (b *OrderBook) Update(d BookDelta) bool {
	if !b.synced {
		return false
	}
	for _, l := range d.Bids {
		if !b.bidBounded || !l.Price.LessThan(b.bidEdge) {
			b.bids = upsert(b.bids, l, true)
		}
	}
	for _, l := range d.Asks {
		if !b.askBounded || !l.Price.GreaterThan(b.askEdge) {
			b.asks = upsert(b.asks, l, false)
		}
	}
	b.at = d.Exchange
	return true
}

// Reset forgets the book until the next snapshot. SnapshotLevels is kept.
func (b *OrderBook) Reset() { *b = OrderBook{SnapshotLevels: b.SnapshotLevels} }

// Synced reports whether the book has a snapshot behind it.
func (b *OrderBook) Synced() bool { return b.synced }

// At is the exchange time of the latest snapshot or delta applied.
func (b *OrderBook) At() time.Time { return b.at }

// Empty reports whether the book has no levels at all.
func (b *OrderBook) Empty() bool { return len(b.bids) == 0 && len(b.asks) == 0 }

// Levels returns the numbers of bid and ask levels held.
func (b *OrderBook) Levels() (bids, asks int) { return len(b.bids), len(b.asks) }

// Best returns the best bid and ask prices, or ErrNoBook when a side is empty
// and ErrCrossedBook when the book is crossed or locked.
func (b *OrderBook) Best() (bid, ask decimal.Decimal, err error) {
	if len(b.bids) == 0 || len(b.asks) == 0 {
		return decimal.Zero, decimal.Zero, ErrNoBook
	}
	bid, ask = b.bids[0].Price, b.asks[0].Price
	if !bid.LessThan(ask) {
		return decimal.Zero, decimal.Zero, fmt.Errorf("%w: %s / %s", ErrCrossedBook, bid, ask)
	}
	return bid, ask, nil
}

// Mid is the midpoint of the best bid and ask; false unless the book is
// synced, both sides show an order and the book is not crossed or locked.
func (b *OrderBook) Mid() (decimal.Decimal, bool) {
	if !b.synced {
		return decimal.Zero, false
	}
	bid, ask, err := b.Best()
	if err != nil {
		return decimal.Zero, false
	}
	mid, err := bid.Add(ask).Quo(decimal.FromInt(2), 18, decimal.ToNearestEven)
	return mid, err == nil
}

// Depth summarises the book as the size within each band of basis points
// around the mid price, (best bid + best ask) / 2. A bid level is within b
// bps when its price is at least mid × (1 − b/10000), an ask level when it is
// at most mid × (1 + b/10000); a level exactly on the edge counts. The
// comparison is exact decimal arithmetic. A band whose edge lies beyond what
// the book knows (see OrderBook) is marked Partial. The result has no Times
// and no Instrument: the caller stamps it.
func (b *OrderBook) Depth(bands []int) (Depth, error) {
	prev := 0
	for _, bps := range bands {
		if bps <= prev || bps > 10000 {
			return Depth{}, fmt.Errorf("%w: %v", ErrBadBands, bands)
		}
		prev = bps
	}
	bid, ask, err := b.Best()
	if err != nil {
		return Depth{}, err
	}
	out := Depth{Bid: bid, Ask: ask, Bands: make([]DepthBand, len(bands))}
	for i, bps := range bands {
		e := edgesOf(bid, ask, decimal.FromInt(int64(bps)))
		band := DepthBand{Bps: bps, BidSize: total(b.bids[:e.bidCount(b.bids)]), AskSize: total(b.asks[:e.askCount(b.asks)])}
		// The band is known only if it ends inside the snapshot's range.
		band.Partial = (b.bidBounded && e.bidBeyond(b.bidEdge)) || (b.askBounded && e.askBeyond(b.askEdge))
		out.Bands[i] = band
	}
	return out, nil
}

// DepthWithin returns the size resting on each side within bps basis points
// of the mid, by the rule and the exact comparison of Depth; bps need not be
// whole. It is false when the book has no mid (see Mid) or bps is not in
// (0, 10000]. On a side bounded by a cut snapshot a band that reaches past
// the edge gives a lower bound, which can only tighten a cap read from it.
func (b *OrderBook) DepthWithin(bps decimal.Decimal) (bid, ask decimal.Decimal, ok bool) {
	if !bps.IsPositive() || bps.GreaterThan(decimal.FromInt(10000)) {
		return decimal.Zero, decimal.Zero, false
	}
	if _, ok := b.Mid(); !ok {
		return decimal.Zero, decimal.Zero, false
	}
	e := edgesOf(b.bids[0].Price, b.asks[0].Price, bps)
	return total(b.bids[:e.bidCount(b.bids)]), total(b.asks[:e.askCount(b.asks)]), true
}

// Snapshot returns the book as a Book event payload holding the levels
// within bps of the mid on each side (every level when bps is zero or the
// book has no mid), stamped with the times given. A consumer that only
// reads depth near the touch needs no more, and a conflated snapshot stays
// small.
func (b *OrderBook) Snapshot(id instrument.ID, bps decimal.Decimal, times Times) Book {
	bids, asks := slices.Clone(b.bids), slices.Clone(b.asks)
	if _, ok := b.Mid(); ok && bps.IsPositive() {
		e := edgesOf(b.bids[0].Price, b.asks[0].Price, bps)
		bids, asks = bids[:e.bidCount(bids)], asks[:e.askCount(asks)]
	}
	if bids == nil {
		bids = []Level{}
	}
	if asks == nil {
		asks = []Level{}
	}
	return Book{Instrument: id, Bids: bids, Asks: asks, Times: times}
}

// bandEdges are a band's limits scaled so a price is compared with them
// without dividing: a level at price p is within the band on the bid side
// when 20000·p >= (bid+ask)·(10000 − bps), on the ask side when
// 20000·p <= (bid+ask)·(10000 + bps).
type bandEdges struct {
	lo, hi decimal.Decimal
}

func edgesOf(bid, ask, bps decimal.Decimal) bandEdges {
	twiceMid, tenK := bid.Add(ask), decimal.FromInt(10000)
	return bandEdges{lo: twiceMid.Mul(tenK.Sub(bps)), hi: twiceMid.Mul(tenK.Add(bps))}
}

// scaled is a price on the scale of bandEdges.
func scaled(p decimal.Decimal) decimal.Decimal { return p.Mul(decimal.FromInt(20000)) }

// bidCount and askCount are the numbers of levels, counted from the best,
// within the band: the sides are sorted away from the mid.
func (e bandEdges) bidCount(bids []Level) int {
	return sort.Search(len(bids), func(i int) bool { return scaled(bids[i].Price).LessThan(e.lo) })
}

func (e bandEdges) askCount(asks []Level) int {
	return sort.Search(len(asks), func(i int) bool { return scaled(asks[i].Price).GreaterThan(e.hi) })
}

// bidBeyond reports whether the band's lower edge lies below a bounded bid
// side's edge, so the band reaches into the part of the book a cut snapshot
// did not show; askBeyond is the same for the asks.
func (e bandEdges) bidBeyond(edge decimal.Decimal) bool { return scaled(edge).GreaterThan(e.lo) }
func (e bandEdges) askBeyond(edge decimal.Decimal) bool { return scaled(edge).LessThan(e.hi) }

func total(levels []Level) decimal.Decimal {
	sum := decimal.Zero
	for _, l := range levels {
		sum = sum.Add(l.Size)
	}
	return sum
}

// collect builds one side from a snapshot: sorted best first, without
// non-positive levels or repeated prices.
func collect(levels []Level, bids bool) []Level {
	out := make([]Level, 0, len(levels))
	for _, l := range levels {
		out = upsert(out, l, bids)
	}
	return out
}

// upsert sets a level's size in a side sorted best first (descending for
// bids, ascending for asks), removing the level when the size is not
// positive.
func upsert(side []Level, l Level, bids bool) []Level {
	i := sort.Search(len(side), func(i int) bool {
		if bids {
			return !side[i].Price.GreaterThan(l.Price)
		}
		return !side[i].Price.LessThan(l.Price)
	})
	found := i < len(side) && side[i].Price.Equal(l.Price)
	switch {
	case found && !l.Size.IsPositive():
		return append(side[:i], side[i+1:]...)
	case found:
		side[i].Size = l.Size
		return side
	case !l.Size.IsPositive():
		return side
	}
	side = append(side, Level{})
	copy(side[i+1:], side[i:])
	side[i] = l
	return side
}
