package gauntlet_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/backtest"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/gauntlet"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

const (
	spot = instrument.ID("nse:spot:IDX-INR")
	fut  = instrument.ID("nfo:future:IDX-INR:INR:20260625T1000Z")
)

var t0 = time.Date(2024, 3, 1, 0, 0, 0, 0, time.UTC)

func at(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }

func dec(s string) decimal.Decimal { return decimal.MustParse(s) }

// curve is an hourly equity curve of 21 samples whose equity at hour k is
// 1000 + k*k, so every difference between two samples is different and an
// off-by-one in picking a sample changes the answer.
func curve() []backtest.Point {
	var out []backtest.Point
	for k := 0; k <= 20; k++ {
		out = append(out, backtest.Point{At: at(k), Equity: decimal.FromInt(int64(1000 + k*k))})
	}
	return out
}

func fill(h int, in instrument.ID, side order.Side, size string, feeAsset money.Asset, fee string) order.Fill {
	return order.Fill{Instrument: in, Side: side, Size: dec(size), Price: dec("100"), Fee: money.New(feeAsset, dec(fee)), Exchange: at(h)}
}

// The script, hours from t0:
//
//	2h   buy 1 spot, fee 0.001 IDX; sell 1 fut         pair opens (trade 1)
//	6h   sell 0.999 spot; buy 1 fut                    pair closes: flat
//	9h   buy 2 fut                                     trade 2 opens
//	12h  sell 4 fut: from +2 to -2                     flip: trade 2 closes, trade 3 opens
//	end  trade 3 is open at the last sample (20h)
//
// The spot buy delivers 1 less the fee, 0.999, which is what is sold. Samples
// are taken before a fill at the same instant is booked, so a trade that opens
// at 2h starts at the 2h sample, and one that closes at 6h ends at the sample
// after, 7h. The flip at 12h ends trade 2 at 13h and starts trade 3 there.
func script() []order.Fill {
	return []order.Fill{
		fill(2, spot, order.Buy, "1", "IDX", "0.001"),
		fill(2, fut, order.Sell, "1", "INR", "0.5"),
		fill(6, spot, order.Sell, "0.999", "INR", "0.1"),
		fill(6, fut, order.Buy, "1", "INR", "0.5"),
		fill(9, fut, order.Buy, "2", "INR", "1"),
		fill(12, fut, order.Sell, "4", "INR", "2"),
	}
}

func TestEpisodesOnAScriptedRun(t *testing.T) {
	trades, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: script(), Equity: curve()})
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		opened, closed, from, to int
		pnl                      string
		fills                    int
		still                    bool
	}
	wants := []want{
		{2, 6, 2, 7, "45", 4, false},   // E7 - E2 = 1049 - 1004
		{9, 12, 9, 13, "88", 2, false}, // E13 - E9 = 1169 - 1081
		{12, 20, 13, 20, "231", 1, true},
	}
	if len(trades) != len(wants) {
		t.Fatalf("%d trades, want %d: %+v", len(trades), len(wants), trades)
	}
	var sum decimal.Decimal
	for i, w := range wants {
		g := trades[i]
		if !g.OpenedAt.Equal(at(w.opened)) || !g.ClosedAt.Equal(at(w.closed)) || !g.From.Equal(at(w.from)) || !g.To.Equal(at(w.to)) ||
			!g.PnL.Equal(dec(w.pnl)) || g.Fills != w.fills || g.StillOpen != w.still {
			t.Errorf("trade %d = %+v", i+1, g)
		}
		sum = sum.Add(g.PnL)
	}
	// Trades that follow each other share a boundary, so with a flat gap
	// between them their P&L adds up to the equity change over the trades:
	// (E7-E2) + (E20-E9), the gap from 7h to 9h being flat in this script.
	if want := dec("45").Add(dec("400").Sub(dec("81"))); !sum.Equal(want) {
		t.Errorf("trade P&L sums to %s, want %s", sum, want)
	}
}

// The script above closes its pair only because the base-asset fee is netted
// out of the spot holding (1 bought, 0.999 delivered, 0.999 sold). Selling the
// whole 1 that was bought sells more than is held, so the holding crosses zero
// and flips.
func TestEpisodesSellingMoreThanWasDeliveredFlips(t *testing.T) {
	fills := []order.Fill{
		fill(2, spot, order.Buy, "1", "IDX", "0.001"),
		fill(6, spot, order.Sell, "1", "INR", "0.1"), // sells more than it holds: short 0.001
	}
	trades, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: fills, Equity: curve()})
	if err != nil {
		t.Fatal(err)
	}
	// 0.999 held, 1 sold: the sign flips to -0.001, closing trade 1 and
	// opening a second that stays open.
	if len(trades) != 2 || trades[0].StillOpen || !trades[1].StillOpen {
		t.Fatalf("trades = %+v", trades)
	}
}

func TestEpisodesTreatDustAsFlat(t *testing.T) {
	fills := []order.Fill{
		fill(2, spot, order.Buy, "1", "INR", "0"),
		fill(6, spot, order.Sell, "0.999999", "INR", "0"),
	}
	in := gauntlet.EpisodeInput{Fills: fills, Equity: curve()}
	trades, err := gauntlet.Episodes(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || !trades[0].StillOpen {
		t.Fatalf("without a threshold the dust keeps the trade open: %+v", trades)
	}
	in.Flat = map[instrument.ID]decimal.Decimal{spot: dec("0.00001")}
	trades, err = gauntlet.Episodes(in)
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].StillOpen || !trades[0].PnL.Equal(dec("45")) {
		t.Fatalf("with the quantity step as the threshold: %+v", trades)
	}
}

// A leg that changes sign inside a pair ends the trade even though the other
// leg is still held; a leg that merely appears or goes to zero does not.
func TestEpisodesFlipOfOneLegEndsTheTrade(t *testing.T) {
	fills := []order.Fill{
		fill(2, spot, order.Buy, "1", "INR", "0"),
		fill(2, fut, order.Sell, "1", "INR", "0"),
		fill(5, fut, order.Buy, "1", "INR", "0"),   // future to zero, spot still held: same trade
		fill(8, spot, order.Sell, "3", "INR", "0"), // spot from +1 to -2: flip
	}
	trades, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: fills, Equity: curve()})
	if err != nil {
		t.Fatal(err)
	}
	if len(trades) != 2 {
		t.Fatalf("%d trades, want 2: %+v", len(trades), trades)
	}
	if trades[0].Fills != 4 || !trades[0].ClosedAt.Equal(at(8)) || !trades[0].To.Equal(at(9)) || !trades[1].From.Equal(at(9)) {
		t.Errorf("trade 1 = %+v, trade 2 = %+v", trades[0], trades[1])
	}
}

func TestEpisodesRejectBadInput(t *testing.T) {
	if _, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: script()}); !errors.Is(err, gauntlet.ErrEpisodes) {
		t.Errorf("no equity: %v", err)
	}
	backwards := []order.Fill{fill(6, fut, order.Buy, "1", "INR", "0"), fill(2, fut, order.Sell, "1", "INR", "0")}
	if _, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: backwards, Equity: curve()}); !errors.Is(err, gauntlet.ErrEpisodes) {
		t.Errorf("fills out of order: %v", err)
	}
	bad := curve()
	bad[3].At = bad[2].At
	if _, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: script(), Equity: bad}); !errors.Is(err, gauntlet.ErrEpisodes) {
		t.Errorf("equity out of order: %v", err)
	}
	trades, err := gauntlet.Episodes(gauntlet.EpisodeInput{Equity: curve()})
	if err != nil || len(trades) != 0 {
		t.Errorf("no fills: %v %v", trades, err)
	}
}

func TestEpisodesEquitySymbol(t *testing.T) {
	etf := instrument.ID("NSE:NIFTYBEES")
	fills := []order.Fill{
		fill(2, etf, order.Buy, "10", "INR", "1"),
		fill(6, etf, order.Sell, "10", "INR", "1"),
	}
	trades, err := gauntlet.Episodes(gauntlet.EpisodeInput{Fills: fills, Equity: curve()})
	if err != nil {
		t.Fatalf("Episodes(NSE:NIFTYBEES): %v", err)
	}
	if len(trades) != 1 || trades[0].StillOpen || !trades[0].PnL.Equal(dec("45")) {
		t.Fatalf("trades = %+v", trades)
	}
}
