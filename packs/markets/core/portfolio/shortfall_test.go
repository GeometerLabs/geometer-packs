// From dedun/core/portfolio/shortfall_test.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"encoding/json"
	"testing"

	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/ledger"
	"github.com/GeometerLabs/markets/core/order"
)

// TestShortfallIsPostedAgainstTheArrivalPrice checks the implementation
// shortfall of fills worked by hand, per instrument type:
//
//   - linear perpetual: buy 0.5 BTC at 65010 against arrival 65000 costs
//     0.5 × 10 = 5 USDT; sell 0.2 at 64990 against 65000 costs 2 USDT;
//   - inverse face-value perpetual: buy 1000 USD face at 65010 against
//     65000 costs 1000 × (1/65000 - 1/65010) = 0.00000237 BTC (rounded);
//   - spot: sell 0.1 BTC at 65020 against 65000 gains 2 USDT (credit).
func TestShortfallIsPostedAgainstTheArrivalPrice(t *testing.T) {
	cases := []struct {
		name    string
		spec    instrument.Spec
		side    order.Side
		price   string
		size    string
		arrival string
		asset   string
		want    string
	}{
		{"linear buy", linearPerp(), order.Buy, "65010", "0.5", "65000", "USDT", "5"},
		{"linear sell", linearPerp(), order.Sell, "64990", "0.2", "65000", "USDT", "2"},
		{"inverse buy", faceValuePerp(), order.Buy, "65010", "1000", "65000", "BTC", "0.00000237"},
		{"spot sell gains", spotBTCUSDT(), order.Sell, "65020", "0.1", "65000", "USDT", "-2"},
	}
	for _, c := range cases {
		b := newBook(t)
		if c.spec.Kind == instrument.Spot {
			deposit(t, b, "binance", "BTC", "1")
		}
		f := fill(c.spec, "t1", c.side, c.price, c.size, "")
		if ok, err := b.ApplyFillAt(c.spec, f, "dec-1", d(c.arrival)); err != nil || !ok {
			t.Fatalf("%s: %v %v", c.name, ok, err)
		}
		got, ok := b.Shortfall(c.spec.ID)
		if !ok {
			t.Fatalf("%s: no shortfall", c.name)
		}
		wantAmount(t, c.name, got, c.asset, c.want)
		contra := b.Journal().Balance(ledger.ShortfallContraAccount(c.spec.Venue, c.spec.ID), got.Asset)
		if !contra.Value.Equal(got.Value.Neg()) {
			t.Errorf("%s: contra %s does not offset %s", c.name, contra, got)
		}
		wantBooksBalance(t, b)
	}
}

// TestShortfallChangesNoMoney books the same fills with and without an
// arrival price: cash, realised P&L, fees and positions are identical; only
// the memo pair differs.
func TestShortfallChangesNoMoney(t *testing.T) {
	spec := linearPerp()
	with, without := newBook(t), newBook(t)
	for _, b := range []*Book{with, without} {
		deposit(t, b, "binance", "USDT", "10000")
	}
	fills := []order.Fill{
		fill(spec, "a", order.Buy, "65010", "0.5", "16.25 USDT"),
		fill(spec, "b", order.Sell, "65500", "0.3", "9.825 USDT"),
		fill(spec, "c", order.Sell, "64000", "0.4", "12.8 USDT"),
	}
	arrivals := []string{"65000", "65400", "64100"}
	for i, f := range fills {
		if _, err := with.ApplyFillAt(spec, f, "dec", d(arrivals[i])); err != nil {
			t.Fatal(err)
		}
		mustFill(t, without, spec, f)
	}
	if jsonCash(with) != jsonCash(without) {
		t.Errorf("cash differs: %s vs %s", jsonCash(with), jsonCash(without))
	}
	rw, _ := with.Realized(spec.ID)
	ro, _ := without.Realized(spec.ID)
	if !rw.Total().Value.Equal(ro.Total().Value) || !with.Position(spec.ID).Equal(without.Position(spec.ID)) {
		t.Errorf("realised %s vs %s, position %s vs %s", rw.Total(), ro.Total(), with.Position(spec.ID), without.Position(spec.ID))
	}
	// 0.5 × 10 + 0.3 × (65400 - 65500) + 0.4 × (64100 - 64000) = 5 - 30 + 40.
	got, _ := with.Shortfall(spec.ID)
	wantAmount(t, "total shortfall", got, "USDT", "15")
	if s, _ := without.Shortfall(spec.ID); !s.Value.IsZero() {
		t.Errorf("a fill with no arrival posted a shortfall: %s", s)
	}
	wantBooksBalance(t, with)
}

// TestShortfallSkipsVenueFills: a liquidation has no decision and no
// arrival, so it posts none even when one is passed.
func TestShortfallSkipsVenueFills(t *testing.T) {
	spec := linearPerp()
	b := newBook(t)
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, spec, fill(spec, "open", order.Buy, "65000", "0.1", ""))
	liq := venueFill(spec, order.LiquidationFill, "liq", order.Sell, "60000", "0.1", "")
	if _, err := b.ApplyFillAt(spec, liq, "", d("65000")); err != nil {
		t.Fatal(err)
	}
	if s, _ := b.Shortfall(spec.ID); !s.Value.IsZero() {
		t.Errorf("liquidation posted shortfall %s", s)
	}
	if _, ok := b.Shortfall("binance:perpetual:ETH-USDT:USDT"); ok {
		t.Error("an unseen instrument reported a shortfall")
	}
}

// jsonCash is the book's cash balances as JSON, for comparison.
func jsonCash(b *Book) string {
	data, _ := json.Marshal(b.CashBalances())
	return string(data)
}

// TestApplyCarriesTheArrival routes the arrival price through Apply's
// Context, as the runtime does.
func TestApplyCarriesTheArrival(t *testing.T) {
	spec := linearPerp()
	b := newBook(t)
	f := fill(spec, "t", order.Buy, "65010", "1", "")
	if _, err := b.Apply(order.Event{Fill: &f}, Context{Spec: spec, DecisionID: "d", Arrival: d("65000")}); err != nil {
		t.Fatal(err)
	}
	got, _ := b.Shortfall(spec.ID)
	wantAmount(t, "shortfall", got, "USDT", "10")
}
