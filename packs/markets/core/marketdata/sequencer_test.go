// From dedun/core/marketdata/sequencer_test.go, 5 Dec 2026; changes: module path renamed.

package marketdata

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

var seqT0 = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)

func seqTrade(id string, inst instrument.ID, ms int) Event {
	at := seqT0.Add(time.Duration(ms) * time.Millisecond)
	return Event{Kind: KindTrade, Venue: "binance", Trade: &Trade{Instrument: inst, ID: id, Price: decimal.MustParse("100"), Size: decimal.MustParse("1"),
		Times: Times{Exchange: at, Received: at.Add(5 * time.Millisecond)}}}
}

func ids(events []Event) []string {
	out := make([]string, len(events))
	for i, e := range events {
		out[i] = e.Trade.ID
	}
	return out
}

func TestSequencerReleasesInCompareOrderUpToTheWatermark(t *testing.T) {
	var s Sequencer
	btc, eth := instrument.ID("binance:perpetual:BTC-USDT:USDT"), instrument.ID("binance:perpetual:ETH-USDT:USDT")
	// The ETH stream runs a little ahead of the BTC stream.
	for _, e := range []Event{seqTrade("e1", eth, 101), seqTrade("e2", eth, 140), seqTrade("b1", btc, 100), seqTrade("b2", btc, 120)} {
		if !s.Push(e) {
			t.Fatalf("%s refused", e.Trade.ID)
		}
	}
	if got := ids(s.Release(seqT0.Add(125 * time.Millisecond))); !slices.Equal(got, []string{"b1", "e1", "b2"}) {
		t.Fatalf("released %v", got)
	}
	if s.Held() != 1 {
		t.Fatalf("held %d", s.Held())
	}
	// A trade from before the last released one is late and is not held.
	if s.Push(seqTrade("b0", btc, 110)) {
		t.Error("an event before a released one must be reported late")
	}
	// At the same instant as the last released event is not late.
	if !s.Push(seqTrade("b3", btc, 120)) {
		t.Error("an event at the last released instant is not late")
	}
	if got := ids(s.Release(seqT0.Add(time.Second))); !slices.Equal(got, []string{"b3", "e2"}) {
		t.Fatalf("released %v", got)
	}
	if last, ok := s.Last(); !ok || !last.Equal(seqT0.Add(140*time.Millisecond)) {
		t.Errorf("last = %s %v", last, ok)
	}
	if s.Release(seqT0.Add(2*time.Second)) != nil {
		t.Error("nothing held, nothing released")
	}
}

// Whatever order the events arrive in, if none is late the released stream
// equals sorting them: the live order is the replay order.
func TestSequencerMatchesSortingWhateverTheArrivalOrder(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	insts := []instrument.ID{"binance:perpetual:BTC-USDT:USDT", "binance:perpetual:ETH-USDT:USDT", "binance:spot:BTC-USDT:USDT"}
	for round := range 50 {
		var all []Event
		for i := range 60 {
			all = append(all, seqTrade(string(rune('a'+i%26))+string(rune('0'+i/26)), insts[rng.IntN(3)], rng.IntN(50)))
		}
		want := slices.Clone(all)
		slices.SortFunc(want, Compare)
		rng.Shuffle(len(all), func(i, j int) { all[i], all[j] = all[j], all[i] })
		var s Sequencer
		for _, e := range all {
			if !s.Push(e) {
				t.Fatalf("round %d: nothing was released yet, so nothing is late", round)
			}
		}
		got := append(s.Release(seqT0.Add(25*time.Millisecond)), s.Release(seqT0.Add(time.Hour))...)
		if !slices.EqualFunc(got, want, func(a, b Event) bool { return Compare(a, b) == 0 }) {
			t.Fatalf("round %d: released order differs from sorted order", round)
		}
	}
}

func TestSequencerHoldsBarsUntilTheyClose(t *testing.T) {
	var s Sequencer
	id := instrument.ID("binance:perpetual:BTC-USDT:USDT")
	bar := Event{Kind: KindBar, Venue: "binance", Bar: &Bar{Instrument: id, Start: seqT0, Interval: time.Hour,
		Open: decimal.MustParse("1"), High: decimal.MustParse("1"), Low: decimal.MustParse("1"), Close: decimal.MustParse("1"),
		Times: Times{Exchange: seqT0, Received: seqT0.Add(time.Hour)}}}
	s.Push(bar)
	if got := s.Release(seqT0.Add(59 * time.Minute)); got != nil {
		t.Fatal("a bar is available only at its close")
	}
	if got := s.Release(seqT0.Add(time.Hour)); len(got) != 1 {
		t.Fatal("the bar is released at its close")
	}
}
