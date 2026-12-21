// From dedun/core/marketdata/book_test.go, 5 Dec 2026; changes: module path renamed.

package marketdata

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

func bookEvent(at time.Time, bids, asks []Level) Event {
	return Event{Kind: KindBook, Venue: "v", Book: &Book{Instrument: "v:spot:BTC-USDT", Bids: bids, Asks: asks, Times: Times{Exchange: at, Received: at}}}
}

func deltaEvent(at time.Time, bids, asks []Level) Event {
	return Event{Kind: KindBookDelta, Venue: "v", BookDelta: &BookDelta{Instrument: "v:spot:BTC-USDT", Bids: bids, Asks: asks, Times: Times{Exchange: at, Received: at}}}
}

func TestOrderBookDepthWithinBands(t *testing.T) {
	t0 := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)
	var b OrderBook
	if b.Apply(deltaEvent(t0, []Level{lv("99", "1")}, nil)) || b.Synced() {
		t.Fatal("a delta before any snapshot built a book")
	}
	// Mid 100. 10 bps is 0.1, 50 bps is 0.5 either side; levels given out of
	// order and one with zero size.
	b.Apply(bookEvent(t0, []Level{lv("99.5", "4"), lv("99.95", "1"), lv("99.9", "2"), lv("99.4", "8"), lv("99.8", "0")},
		[]Level{lv("100.05", "1"), lv("100.5", "3"), lv("100.1", "2"), lv("101", "9")}))
	mid, ok := b.Mid()
	if !ok || !mid.Equal(decimal.MustParse("100")) {
		t.Fatalf("mid = %s %v", mid, ok)
	}
	bid, ask, _ := b.DepthWithin(decimal.FromInt(10))
	if !bid.Equal(decimal.MustParse("3")) || !ask.Equal(decimal.MustParse("3")) { // 99.95+99.9 and 100.05+100.1, both on or inside the band
		t.Errorf("10 bps: bid %s ask %s", bid, ask)
	}
	bid, ask, _ = b.DepthWithin(decimal.FromInt(50))
	if !bid.Equal(decimal.MustParse("7")) || !ask.Equal(decimal.MustParse("6")) {
		t.Errorf("50 bps: bid %s ask %s", bid, ask)
	}
	// A delta removes a level, changes one and adds one.
	b.Apply(deltaEvent(t0.Add(time.Second), []Level{lv("99.95", "0"), lv("99.9", "5")}, []Level{lv("100.02", "2")}))
	if !b.At().Equal(t0.Add(time.Second)) {
		t.Errorf("at = %s", b.At())
	}
	mid, _ = b.Mid() // (99.9 + 100.02) / 2 = 99.96
	if !mid.Equal(decimal.MustParse("99.96")) {
		t.Errorf("mid after delta = %s", mid)
	}
	snap := b.Snapshot("v:spot:BTC-USDT", decimal.FromInt(10), Times{Exchange: t0, Received: t0})
	// Within 0.09996 of 99.96: the bid at 99.9 and the asks at 100.02 and
	// 100.05; 100.1 is 0.14 away.
	if len(snap.Bids) != 1 || len(snap.Asks) != 2 {
		t.Errorf("snapshot = %+v", snap)
	}
	b.Reset()
	if _, ok := b.Mid(); ok || b.Synced() {
		t.Error("a reset book still has a mid")
	}
}

// The gate's view and the recorder's view are one book: a cut snapshot
// bounds it through events too, a reset keeps the cut, a crossed book has no
// mid, and bands need not be whole basis points.
func TestOrderBookOneStateForEveryReader(t *testing.T) {
	t0 := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)
	b := OrderBook{SnapshotLevels: 2}
	b.Apply(bookEvent(t0, []Level{lv("99.975", "1"), lv("99.974", "2")}, []Level{lv("100.025", "3"), lv("100.03", "4")}))
	// Mid 100; a fractional band of 2.5 bps reaches 0.025 either side: the
	// bid at 99.975 and the ask at 100.025 are on the edges and count, 99.974
	// and 100.03 are outside.
	bid, ask, ok := b.DepthWithin(decimal.MustParse("2.5"))
	if !ok || !bid.Equal(decimal.MustParse("1")) || !ask.Equal(decimal.MustParse("3")) {
		t.Errorf("2.5 bps: %s / %s %v", bid, ask, ok)
	}
	// Both sides were filled to the cut, so a level beyond either edge is not
	// learned and a band past an edge is partial.
	b.Apply(deltaEvent(t0.Add(time.Second), []Level{lv("99", "50")}, []Level{lv("101", "50")}))
	if bids, asks := b.Levels(); bids != 2 || asks != 2 {
		t.Errorf("levels beyond the edges were learned: %d / %d", bids, asks)
	}
	d, err := b.Depth([]int{1, 100})
	if err != nil || d.Bands[0].Partial || !d.Bands[1].Partial {
		t.Errorf("depth = %+v %v", d, err)
	}
	// A reset forgets the book, not the cut; deltas wait for the snapshot.
	b.Reset()
	if b.Synced() || b.SnapshotLevels != 2 || b.Apply(deltaEvent(t0, []Level{lv("99.9", "1")}, nil)) || !b.Empty() {
		t.Errorf("after a reset: %+v", b)
	}
	// A negative size is a removal, as zero is: no level is ever non-positive.
	b.Apply(bookEvent(t0, []Level{lv("99", "1"), lv("98", "-1")}, []Level{lv("101", "1")}))
	b.Apply(deltaEvent(t0, []Level{lv("99", "-3")}, nil))
	if bids, _ := b.Levels(); bids != 0 {
		t.Errorf("a non-positive size left %d bid levels", bids)
	}
	// A crossed or locked book gives no mid and no depth, and a snapshot of it
	// is not cut around a mid it does not have.
	b.Apply(bookEvent(t0, []Level{lv("100", "1"), lv("90", "1")}, []Level{lv("100", "2")}))
	if _, ok := b.Mid(); ok {
		t.Error("a locked book has a mid")
	}
	if _, _, ok := b.DepthWithin(decimal.FromInt(10)); ok {
		t.Error("a locked book has depth")
	}
	if _, err := b.Depth([]int{10}); !errors.Is(err, ErrCrossedBook) {
		t.Errorf("depth of a locked book: %v", err)
	}
	if snap := b.Snapshot("v:spot:BTC-USDT", decimal.FromInt(10), Times{}); len(snap.Bids) != 2 || len(snap.Asks) != 1 {
		t.Errorf("snapshot of a locked book = %+v", snap)
	}
	// Bands outside (0, 10000] are no band.
	b.Apply(bookEvent(t0, []Level{lv("99", "1")}, []Level{lv("101", "1")}))
	for _, bps := range []string{"0", "-1", "10000.5"} {
		if _, _, ok := b.DepthWithin(decimal.MustParse(bps)); ok {
			t.Errorf("%s bps gave depth", bps)
		}
	}
}
