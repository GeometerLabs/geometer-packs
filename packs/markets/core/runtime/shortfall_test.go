// From dedun/core/runtime/shortfall_test.go, 5 Dec 2026; changes: module path renamed.

package runtime_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/ledger"
)

// TestFillsPostShortfallAgainstTheDecisionMark: the runtime prices every
// order at the mark when its decision was taken, and the book posts each
// fill's implementation shortfall against it. Long 0.1 decided at 01:00,
// when the latest mark is 50030 (00:45), fills at the next bar's open 50100:
// a cost of 0.1 × 70 = 7 USDT. The sale decided at 03:00 (mark 50230)
// fills at 50300: a gain of 7. A Flatten plan's order is priced when the
// plan acts.
func TestFillsPostShortfallAgainstTheDecisionMark(t *testing.T) {
	spec := perp(t)
	res, e := flattenBacktest(t, map[time.Time]string{hourAt(1): "0.1", hourAt(3): "0"}, nil)
	if len(res.Fills) != 2 || res.Fills[0].Price.String() != "50100" || res.Fills[1].Price.String() != "50300" {
		t.Fatalf("fills = %+v", res.Fills)
	}
	want := map[string]string{res.Fills[0].TradeID: "7", res.Fills[1].TradeID: "-7"}
	for _, entry := range e.Book().Journal().Entries() {
		if entry.Refs.TradeID == "" {
			continue
		}
		got := decimal.Zero
		for _, p := range entry.Postings {
			if p.Account == ledger.ShortfallAccount("binance", spec.ID) {
				got = p.Amount.Value
			}
		}
		if got.String() != want[entry.Refs.TradeID] {
			t.Errorf("fill %s: shortfall %s, want %s", entry.Refs.TradeID, got, want[entry.Refs.TradeID])
		}
	}
	if total, _ := e.Book().Shortfall(spec.ID); !total.Value.IsZero() {
		t.Errorf("total shortfall %s, want 0", total)
	}
	if len(res.Breaks) != 0 {
		t.Errorf("breaks: %v", res.Breaks)
	}
}

func hourAt(h int) time.Time { return t0.Add(time.Duration(h) * time.Hour) }
