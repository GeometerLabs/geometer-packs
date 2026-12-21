// From dedun/core/marketdata/depth_test.go, 5 Dec 2026; changes: module path renamed; removed ADLQuantile event test cases.

package marketdata

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
)

func lv(price, size string) Level {
	return Level{Price: decimal.MustParse(price), Size: decimal.MustParse(size)}
}

// A book around a mid of 100.00: best bid 99.95, best ask 100.05.
func sampleBook() Book {
	return Book{
		// Deliberately out of order: the state sorts.
		Bids: []Level{lv("99.5", "20"), lv("99.95", "10"), lv("99", "100"), lv("99.9", "5")},
		Asks: []Level{lv("100.5", "30"), lv("100.05", "8"), lv("101", "50"), lv("100.1", "4")},
	}
}

func sizes(t *testing.T, d Depth) map[int][2]string {
	t.Helper()
	out := map[int][2]string{}
	for _, b := range d.Bands {
		out[b.Bps] = [2]string{b.BidSize.String(), b.AskSize.String()}
	}
	return out
}

func TestDepthWithinBands(t *testing.T) {
	var s OrderBook
	s.Load(sampleBook())
	d, err := s.Depth([]int{10, 50, 200})
	if err != nil {
		t.Fatal(err)
	}
	if d.Bid.String() != "99.95" || d.Ask.String() != "100.05" {
		t.Errorf("best = %s / %s", d.Bid, d.Ask)
	}
	// Mid 100. 10 bps is 0.10: bids at or above 99.90 (the level on the edge
	// counts) are 10 + 5; asks at or below 100.10 are 8 + 4. 50 bps is 0.50:
	// bids from 99.50 are 10 + 5 + 20, asks to 100.50 are 8 + 4 + 30. 200 bps
	// is 2.00 and takes the whole book: 135 and 92.
	want := map[int][2]string{10: {"15", "12"}, 50: {"35", "42"}, 200: {"135", "92"}}
	got := sizes(t, d)
	for bps, w := range want {
		if got[bps] != w {
			t.Errorf("%d bps = %v, want %v", bps, got[bps], w)
		}
	}
	// Bands are reported in the order asked for.
	if d.Bands[0].Bps != 10 || d.Bands[2].Bps != 200 {
		t.Errorf("bands = %+v", d.Bands)
	}
}

func TestDeltasMoveTheDepth(t *testing.T) {
	var s OrderBook
	s.Load(sampleBook())
	// The 99.9 bid is cancelled, the 100.1 ask grows, a new bid appears inside
	// the 10 bp band, and a removal of a level that is not there changes nothing.
	s.Update(BookDelta{
		Bids: []Level{lv("99.9", "0"), lv("99.92", "7"), lv("98", "0")},
		Asks: []Level{lv("100.1", "9"), lv("100.02", "0")},
	})
	d, err := s.Depth([]int{10, 50})
	if err != nil {
		t.Fatal(err)
	}
	got := sizes(t, d)
	// Mid is unchanged (99.95 / 100.05). 10 bps: bids 99.95 + 99.92 = 17; asks
	// 100.05 + 100.1 = 8 + 9 = 17. 50 bps: bids 10 + 7 + 20 = 37; asks + 30 = 47.
	if got[10] != [2]string{"17", "17"} || got[50] != [2]string{"37", "47"} {
		t.Errorf("after the delta: %v", got)
	}
	// A new best ask moves the mid and the bands with it.
	s.Update(BookDelta{Asks: []Level{lv("100", "1")}})
	d, _ = s.Depth([]int{10})
	if d.Ask.String() != "100" || d.Bid.String() != "99.95" {
		t.Errorf("best = %s / %s", d.Bid, d.Ask)
	}
	// Mid 99.975, 10 bps = 0.099975: bids from 99.875 are 99.95 + 99.92 = 17;
	// asks up to 100.074975 are the 100 level and the 100.05 level, 1 + 8 = 9.
	if got := sizes(t, d); got[10] != [2]string{"17", "9"} {
		t.Errorf("after the new best ask: %v", got)
	}
	// A new snapshot throws the old book away.
	s.Load(Book{Bids: []Level{lv("10", "1")}, Asks: []Level{lv("10.01", "2")}})
	if b, a := s.Levels(); b != 1 || a != 1 {
		t.Errorf("levels after a new snapshot = %d / %d", b, a)
	}
}

func TestDepthRefusesABookItCannotMeasure(t *testing.T) {
	var s OrderBook
	if _, err := s.Depth([]int{10}); !errors.Is(err, ErrNoBook) || !s.Empty() {
		t.Errorf("empty book: %v", err)
	}
	s.Load(Book{Bids: []Level{lv("100", "1")}})
	if _, err := s.Depth([]int{10}); !errors.Is(err, ErrNoBook) {
		t.Errorf("one-sided book: %v", err)
	}
	s.Load(Book{Bids: []Level{lv("100", "1")}, Asks: []Level{lv("100", "1")}})
	if _, err := s.Depth([]int{10}); !errors.Is(err, ErrCrossedBook) {
		t.Errorf("locked book: %v", err)
	}
	s.Load(Book{Bids: []Level{lv("101", "1")}, Asks: []Level{lv("100", "1")}})
	if _, err := s.Depth([]int{10}); !errors.Is(err, ErrCrossedBook) {
		t.Errorf("crossed book: %v", err)
	}
	s.Load(sampleBook())
	for _, bands := range [][]int{{0}, {-5, 10}, {50, 10}, {10, 10}, {10001}} {
		if _, err := s.Depth(bands); !errors.Is(err, ErrBadBands) {
			t.Errorf("bands %v: %v", bands, err)
		}
	}
	// Zero-size levels in a snapshot are not levels.
	s.Load(Book{Bids: []Level{lv("99", "0"), lv("98", "3")}, Asks: []Level{lv("101", "2"), lv("101", "5")}})
	if b, a := s.Levels(); b != 1 || a != 1 {
		t.Errorf("levels = %d / %d", b, a)
	}
	d, err := s.Depth([]int{500})
	if err != nil || d.Bands[0].AskSize.String() != "5" { // a repeated price: the last size wins
		t.Errorf("%+v %v", d, err)
	}
}

// The state agrees with a naive recomputation after a long random sequence of
// deltas, and never holds a zero-size level or an unsorted side.
func TestOrderBookAgreesWithANaiveBook(t *testing.T) {
	var s OrderBook
	naiveBids, naiveAsks := map[string]decimal.Decimal{}, map[string]decimal.Decimal{}
	apply := func(side map[string]decimal.Decimal, l Level) {
		if l.Size.IsZero() {
			delete(side, l.Price.String())
		} else {
			side[l.Price.String()] = l.Size
		}
	}
	s.Load(Book{})
	x := uint64(12345)
	next := func(n uint64) uint64 { x = x*6364136223846793005 + 1442695040888963407; return (x >> 33) % n }
	for step := 0; step < 3000; step++ {
		price := decimal.FromInt(int64(90 + next(10)))
		size := decimal.FromInt(int64(next(4)))
		var d BookDelta
		if next(2) == 0 {
			d.Bids = []Level{{Price: price, Size: size}}
			apply(naiveBids, d.Bids[0])
		} else {
			price = price.Add(decimal.FromInt(10))
			d.Asks = []Level{{Price: price, Size: size}}
			apply(naiveAsks, d.Asks[0])
		}
		s.Update(d)
	}
	b, a := s.Levels()
	if b != len(naiveBids) || a != len(naiveAsks) {
		t.Fatalf("levels %d/%d, naive %d/%d", b, a, len(naiveBids), len(naiveAsks))
	}
	for i := 1; i < len(s.bids); i++ {
		if !s.bids[i-1].Price.GreaterThan(s.bids[i].Price) || s.bids[i].Size.IsZero() {
			t.Fatalf("bids unsorted or with a zero level at %d", i)
		}
	}
	for i := 1; i < len(s.asks); i++ {
		if !s.asks[i-1].Price.LessThan(s.asks[i].Price) || s.asks[i].Size.IsZero() {
			t.Fatalf("asks unsorted or with a zero level at %d", i)
		}
	}
	for p, size := range naiveBids {
		found := false
		for _, l := range s.bids {
			found = found || (l.Price.String() == p && l.Size.Equal(size))
		}
		if !found {
			t.Fatalf("bid %s %s missing", p, size)
		}
	}
}

func TestDepthEventsAreEvents(t *testing.T) {
	at := seqT0
	stamp := Times{Exchange: at, Received: at.Add(5)}
	depth := Event{Kind: KindDepth, Venue: "binance", Depth: &Depth{Instrument: "binance:perpetual:BTC-USDT:USDT",
		Bid: decimal.MustParse("1"), Ask: decimal.MustParse("2"), Bands: []DepthBand{{Bps: 10}}, Times: stamp}}
	if err := depth.Validate(); err != nil {
		t.Errorf("%s: %v", depth.Kind, err)
	}
	if depth.Instrument() != "binance:perpetual:BTC-USDT:USDT" || depth.Subject() != string(depth.Instrument()) || !depth.AvailableAt().Equal(at) {
		t.Errorf("%s: instrument %q subject %q available %v", depth.Kind, depth.Instrument(), depth.Subject(), depth.AvailableAt())
	}
	// Exactly one payload, and the kind must name it.
	delta := Event{Kind: KindBookDelta, Venue: "binance", BookDelta: &BookDelta{Instrument: "binance:perpetual:BTC-USDT:USDT", Times: stamp}}
	wrong := depth
	wrong.BookDelta = delta.BookDelta
	if err := wrong.Validate(); !errors.Is(err, ErrInvalidEvent) {
		t.Errorf("two payloads: %v", err)
	}
	wrong = depth
	wrong.Kind = KindBookDelta
	if err := wrong.Validate(); !errors.Is(err, ErrInvalidEvent) {
		t.Errorf("kind and payload disagree: %v", err)
	}
	// At one instant a depth summary follows the book delta it came from,
	// whatever order they arrive in.
	trade := Event{Kind: KindTrade, Venue: "binance", Trade: &Trade{Instrument: "binance:perpetual:BTC-USDT:USDT", ID: "1", Times: stamp}}
	if Compare(delta, depth) >= 0 || Compare(depth, delta) <= 0 || Compare(depth, trade) >= 0 {
		t.Error("depth must sort after its book delta and before a trade at the same instant")
	}
	if Compare(delta, depth) != -Compare(depth, delta) {
		t.Error("equal-rank kinds must still be totally ordered")
	}
}

// TestACutSnapshotIsKnownOnlyUpToItsEdge: Binance cuts a snapshot at 1000
// levels a side. Beyond the worst level the book is unknown, so a band that
// reaches there is a lower bound and says so.
func TestACutSnapshotIsKnownOnlyUpToItsEdge(t *testing.T) {
	var s OrderBook
	// Three levels a side, cut at three: the bids are known down to 99.5 and
	// the asks up to 100.5.
	snap := Book{
		Bids: []Level{lv("99.95", "10"), lv("99.9", "5"), lv("99.5", "20")},
		Asks: []Level{lv("100.05", "8"), lv("100.1", "4"), lv("100.5", "30")},
	}
	s.SnapshotLevels = 3
	s.Load(snap)
	d, err := s.Depth([]int{10, 50, 51})
	if err != nil {
		t.Fatal(err)
	}
	// 50 bps ends exactly on the edge (99.50 / 100.50), which is known; 51 bps
	// reaches past it.
	if d.Bands[0].Partial || d.Bands[1].Partial || !d.Bands[2].Partial {
		t.Errorf("partial flags = %v %v %v, want false false true", d.Bands[0].Partial, d.Bands[1].Partial, d.Bands[2].Partial)
	}
	// A level appearing beyond the edge is not learned: the book there is
	// unknown, and one level does not make it known.
	s.Update(BookDelta{Bids: []Level{lv("99.4", "1000")}, Asks: []Level{lv("100.6", "1000")}})
	d, _ = s.Depth([]int{51})
	if d.Bands[0].BidSize.String() != "35" || d.Bands[0].AskSize.String() != "42" || !d.Bands[0].Partial {
		t.Errorf("a level beyond the edge changed the band: %+v", d.Bands[0])
	}
	// Levels inside the edge still move.
	s.Update(BookDelta{Bids: []Level{lv("99.6", "7")}})
	d, _ = s.Depth([]int{50})
	if d.Bands[0].BidSize.String() != "42" || d.Bands[0].Partial {
		t.Errorf("after a level inside the edge: %+v", d.Bands[0])
	}
	// As the market moves up, the same snapshot covers less of the band: the
	// near levels go, the best bid becomes 100.2 and the best ask 100.3, so a
	// 50 bps band reaches 99.749 below (inside the known 99.50, where only the
	// 100.2 bid rests) but 100.751
	// above, past the known 100.50.
	s.Update(BookDelta{
		Bids: []Level{lv("99.95", "0"), lv("99.9", "0"), lv("100.2", "1")},
		Asks: []Level{lv("100.05", "0"), lv("100.1", "0"), lv("100.3", "1")},
	})
	d, err = s.Depth([]int{50})
	if err != nil || !d.Bands[0].Partial || d.Bands[0].AskSize.String() != "31" || d.Bands[0].BidSize.String() != "1" {
		t.Errorf("a band reaching past the ask edge must be partial: %+v %v", d.Bands, err)
	}
	// A snapshot shorter than the cut is the whole book.
	s.SnapshotLevels = 4
	s.Load(snap)
	d, _ = s.Depth([]int{10000})
	if d.Bands[0].Partial {
		t.Error("a snapshot under the cut is complete")
	}
	// Zero says the snapshot is whole whatever its length.
	s.SnapshotLevels = 0
	s.Load(snap)
	d, _ = s.Depth([]int{10000})
	if d.Bands[0].Partial {
		t.Error("limit 0 means complete")
	}
}
