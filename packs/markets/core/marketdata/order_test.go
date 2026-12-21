// From dedun/core/marketdata/order_test.go, 5 Dec 2026; changes: module path renamed; removed Funding AvailableAt cases.

package marketdata

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

func TestAvailableAt(t *testing.T) {
	start := time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)
	stamp := Times{Exchange: start, Received: start.Add(time.Second)}
	bar := Event{Kind: KindBar, Venue: "binance", Bar: &Bar{Instrument: "x", Start: start, Interval: time.Minute, Times: stamp}}
	if got := bar.AvailableAt(); !got.Equal(start.Add(time.Minute)) {
		t.Errorf("a bar is known at its close, got %v", got)
	}
	index := Event{Kind: KindIndex, Venue: "deribit", Index: &IndexPrice{Index: "btc_usd", Times: stamp}}
	if !index.AvailableAt().Equal(start) || index.Subject() != "btc_usd" || index.Instrument() != "" {
		t.Errorf("index event: %v %q %q", index.AvailableAt(), index.Subject(), index.Instrument())
	}
}

func TestCompareIsATotalDeterministicOrder(t *testing.T) {
	at := time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)
	stamp := func(d time.Duration) Times { return Times{Exchange: at.Add(d), Received: at.Add(d + time.Millisecond)} }
	trade := func(id string, d time.Duration, seq uint64) Event {
		return Event{Kind: KindTrade, Venue: "binance", Sequence: seq, Trade: &Trade{Instrument: "binance:perpetual:BTC-USDT:USDT", ID: id, Price: decimal.MustParse("1"), Size: decimal.MustParse("1"), Times: stamp(d)}}
	}
	events := []Event{
		trade("a", 0, 1), trade("b", 0, 2), trade("c", time.Second, 3),
		// A bar starting a minute earlier closes at the same instant as the
		// first trades and sorts after them.
		{Kind: KindBar, Venue: "binance", Bar: &Bar{Instrument: "binance:perpetual:BTC-USDT:USDT", Start: at.Add(-time.Minute), Interval: time.Minute, Times: stamp(-time.Minute)}},
		{Kind: KindStatus, Venue: "binance", Status: &Status{Kind: Connected, Times: stamp(0)}},
		{Kind: KindMark, Venue: "binance", Mark: &MarkPrice{Instrument: "binance:perpetual:BTC-USDT:USDT", Price: decimal.MustParse("2"), Times: stamp(0)}},
		{Kind: KindMark, Venue: "binance", Mark: &MarkPrice{Instrument: "binance:perpetual:ETH-USDT:USDT", Price: decimal.MustParse("2"), Times: stamp(0)}},
		// Identical but for the price: only the canonical encoding tells them apart.
		{Kind: KindIndex, Venue: "deribit", Index: &IndexPrice{Index: "btc_usd", Price: decimal.MustParse("1"), Times: stamp(0)}},
		{Kind: KindIndex, Venue: "deribit", Index: &IndexPrice{Index: "btc_usd", Price: decimal.MustParse("3"), Times: stamp(0)}},
	}
	want := slices.Clone(events)
	slices.SortFunc(want, Compare)
	if want[0].Kind != KindStatus || want[len(want)-2].Kind != KindBar || want[len(want)-1].Trade.ID != "c" {
		t.Errorf("unexpected order: %v", kinds(want))
	}
	rng := rand.New(rand.NewPCG(7, 8))
	for range 200 {
		shuffled := slices.Clone(events)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		slices.SortFunc(shuffled, Compare)
		for i := range want {
			if string(Canonical(shuffled[i])) != string(Canonical(want[i])) {
				t.Fatalf("order depends on input order at %d", i)
			}
		}
	}
	for i := range events {
		for j := range events {
			if c, r := Compare(events[i], events[j]), Compare(events[j], events[i]); (c == 0) != (i == j) || (c > 0) != (r < 0) && i != j {
				t.Fatalf("Compare(%d, %d) = %d, reverse %d", i, j, c, r)
			}
		}
	}
}

func TestCanonicalNormalisesTimeZones(t *testing.T) {
	at := time.Date(2026, 10, 13, 10, 0, 0, 0, time.UTC)
	ist := time.FixedZone("IST", 5*3600+1800)
	a := Event{Kind: KindTrade, Venue: "v", Trade: &Trade{Instrument: "x", ID: "1", Price: decimal.MustParse("1.50"), Size: decimal.MustParse("2"), Times: Times{Exchange: at, Received: at}}}
	b := Event{Kind: KindTrade, Venue: "v", Trade: &Trade{Instrument: "x", ID: "1", Price: decimal.MustParse("1.5"), Size: decimal.MustParse("2"), Times: Times{Exchange: at.In(ist), Received: at.In(ist)}}}
	if string(Canonical(a)) != string(Canonical(b)) || Compare(a, b) != 0 {
		t.Errorf("equal events encode differently:\n%s\n%s", Canonical(a), Canonical(b))
	}
	if b.Trade.Exchange.Location() != ist {
		t.Error("Canonical must not modify its argument")
	}
}

func kinds(events []Event) []Kind {
	out := make([]Kind, len(events))
	for i, e := range events {
		out[i] = e.Kind
	}
	return out
}
