// From dedun/core/sim/internal/lob/lob.go, 5 Dec 2026; changes: module path renamed.

// Package lob keeps a limit order book built from marketdata snapshots and
// deltas, shared by the exchange's market view and the book-walking fill
// model so both read the same book.
//
// Invariants:
//   - Bids are sorted best (highest) first and asks best (lowest) first; no
//     level has a non-positive size.
//   - Applying the same snapshot or delta twice leaves the same book.
package lob

import (
	"sort"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
)

// Book is one instrument's displayed levels.
type Book struct {
	Bids, Asks []marketdata.Level
}

// Snapshot replaces the book's levels.
func (b *Book) Snapshot(bids, asks []marketdata.Level) {
	b.Bids = sortLevels(bids, true)
	b.Asks = sortLevels(asks, false)
}

// Delta sets the listed levels, removing those with zero size.
func (b *Book) Delta(bids, asks []marketdata.Level) {
	b.Bids = apply(b.Bids, bids, true)
	b.Asks = apply(b.Asks, asks, false)
}

// Side returns the levels a buyer or seller faces: the asks for a buyer, the
// bids for a seller.
func (b *Book) Side(buyer bool) []marketdata.Level {
	if buyer {
		return b.Asks
	}
	return b.Bids
}

// Displayed returns the size shown at a price on the bid side (bids true) or
// the ask side.
func (b *Book) Displayed(bids bool, price decimal.Decimal) decimal.Decimal {
	levels := b.Asks
	if bids {
		levels = b.Bids
	}
	for _, l := range levels {
		if l.Price.Equal(price) {
			return l.Size
		}
	}
	return decimal.Zero
}

// Take removes size from the level at price on the side a buyer (asks) or
// seller (bids) trades against.
func (b *Book) Take(buyer bool, price, size decimal.Decimal) {
	levels := &b.Bids
	if buyer {
		levels = &b.Asks
	}
	for i := range *levels {
		if (*levels)[i].Price.Equal(price) {
			(*levels)[i].Size = (*levels)[i].Size.Sub(size)
			break
		}
	}
	kept := (*levels)[:0]
	for _, l := range *levels {
		if l.Size.IsPositive() {
			kept = append(kept, l)
		}
	}
	*levels = kept
}

// Reference returns the midpoint of the best bid and ask, or the one side
// that exists.
func (b *Book) Reference() (decimal.Decimal, bool) {
	switch {
	case len(b.Bids) > 0 && len(b.Asks) > 0:
		// Dividing by two cannot fail.
		mid, _ := b.Bids[0].Price.Add(b.Asks[0].Price).Quo(decimal.FromInt(2), 18, decimal.ToNearestEven)
		return mid, true
	case len(b.Bids) > 0:
		return b.Bids[0].Price, true
	case len(b.Asks) > 0:
		return b.Asks[0].Price, true
	}
	return decimal.Zero, false
}

// sortLevels returns the positive-size levels sorted best first.
func sortLevels(levels []marketdata.Level, bids bool) []marketdata.Level {
	out := make([]marketdata.Level, 0, len(levels))
	for _, l := range levels {
		if l.Size.IsPositive() {
			out = append(out, l)
		}
	}
	sortBest(out, bids)
	return out
}

func sortBest(levels []marketdata.Level, bids bool) {
	sort.SliceStable(levels, func(i, j int) bool {
		if bids {
			return levels[i].Price.GreaterThan(levels[j].Price)
		}
		return levels[i].Price.LessThan(levels[j].Price)
	})
}

// apply sets or removes levels of one side and returns it sorted.
func apply(side, changes []marketdata.Level, bids bool) []marketdata.Level {
	out := append([]marketdata.Level(nil), side...)
	for _, c := range changes {
		replaced := false
		for i := range out {
			if out[i].Price.Equal(c.Price) {
				out[i].Size = c.Size
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, c)
		}
	}
	kept := out[:0]
	for _, l := range out {
		if l.Size.IsPositive() {
			kept = append(kept, l)
		}
	}
	sortBest(kept, bids)
	return kept
}
