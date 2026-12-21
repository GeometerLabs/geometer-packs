// From dedun/core/sim/internal/lob/lob_test.go, 5 Dec 2026; changes: module path renamed.

package lob

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
)

func lv(price, size string) marketdata.Level {
	return marketdata.Level{Price: decimal.MustParse(price), Size: decimal.MustParse(size)}
}

func prices(levels []marketdata.Level) string {
	out := ""
	for _, l := range levels {
		out += l.Price.String() + "x" + l.Size.String() + " "
	}
	return out
}

func TestSnapshotSortsAndDropsEmptyLevels(t *testing.T) {
	var b Book
	b.Snapshot([]marketdata.Level{lv("99", "1"), lv("100", "2"), lv("98", "0")}, []marketdata.Level{lv("102", "1"), lv("101", "3")})
	if got := prices(b.Bids); got != "100x2 99x1 " {
		t.Errorf("bids = %s", got)
	}
	if got := prices(b.Asks); got != "101x3 102x1 " {
		t.Errorf("asks = %s", got)
	}
	mid, ok := b.Reference()
	if !ok || mid.String() != "100.5" {
		t.Errorf("reference = %s, %v", mid, ok)
	}
}

func TestDeltaSetsAndRemovesAndIsIdempotent(t *testing.T) {
	var b Book
	b.Snapshot([]marketdata.Level{lv("100", "2"), lv("99", "1")}, []marketdata.Level{lv("101", "3")})
	delta := func() {
		b.Delta([]marketdata.Level{lv("100", "0"), lv("98", "5")}, []marketdata.Level{lv("101", "4"), lv("100.5", "1")})
	}
	delta()
	first := prices(b.Bids) + "/" + prices(b.Asks)
	delta()
	if again := prices(b.Bids) + "/" + prices(b.Asks); again != first || first != "99x1 98x5 /100.5x1 101x4 " {
		t.Errorf("book = %s then %s", first, again)
	}
}

func TestTakeRemovesSizeFromTheSideBeingTraded(t *testing.T) {
	var b Book
	b.Snapshot([]marketdata.Level{lv("100", "2")}, []marketdata.Level{lv("101", "3"), lv("102", "1")})
	b.Take(true, decimal.MustParse("101"), decimal.MustParse("3"))
	b.Take(false, decimal.MustParse("100"), decimal.MustParse("0.5"))
	if prices(b.Asks) != "102x1 " || prices(b.Bids) != "100x1.5 " {
		t.Errorf("asks %s bids %s", prices(b.Asks), prices(b.Bids))
	}
	if got := b.Displayed(true, decimal.MustParse("100")); got.String() != "1.5" {
		t.Errorf("displayed = %s", got)
	}
	if _, ok := (&Book{}).Reference(); ok {
		t.Error("an empty book has no reference price")
	}
}
