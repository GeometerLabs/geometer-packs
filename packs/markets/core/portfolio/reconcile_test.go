// From dedun/core/portfolio/reconcile_test.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"testing"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

func balance(asset, total string) account.Balance {
	return account.Balance{Asset: money.Asset(asset), Total: d(total), Available: d(total), Exchange: t0, Received: t0}
}

func position(id instrument.ID, size string) account.Position {
	return account.Position{Instrument: id, Size: d(size), EntryPrice: d("1"), Exchange: t0, Received: t0}
}

// binanceBook holds, at Binance: 4000 USDT and 0.1 BTC in the wallet (10000
// deposited, 0.1 BTC bought spot at 60000), a long of 0.6 on the USDT
// perpetual, and a flat quarterly future it has traded.
func binanceBook(t *testing.T) (b *Book, perp, spot, future instrument.Spec) {
	t.Helper()
	b = newBook(t)
	perp, spot, future = linearPerp(), spotBTCUSDT(), decemberFuture(t)
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.1", ""))
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "0.6", ""))
	mustFill(t, b, future, fill(future, "1", order.Buy, "60000", "1", ""))
	mustFill(t, b, future, fill(future, "2", order.Sell, "60000", "1", ""))
	return b, perp, spot, future
}

func exact(string, money.Asset) decimal.Decimal { return decimal.Zero }

func TestReconcileClean(t *testing.T) {
	b, perp, spot, _ := binanceBook(t)
	balances := []account.Balance{balance("USDT", "4000"), balance("BTC", "0.1")}
	positions := []account.Position{position(perp.ID, "0.6")}
	if breaks := b.Reconcile("binance", balances, positions, exact); breaks != nil {
		t.Errorf("clean books produced breaks: %v", breaks)
	}
	if breaks := b.Reconcile("binance", balances, positions, nil); breaks != nil {
		t.Errorf("nil tolerance produced breaks: %v", breaks)
	}
	// Reporting the flat future at zero and a venue-side spot position changes
	// nothing: flat is flat and spot is reconciled by balance.
	positions = append(positions, position("binance:future:BTC-USDT:USDT:20261225T0800Z", "0"), position(spot.ID, "0.0999"))
	if breaks := b.Reconcile("binance", balances, positions, exact); breaks != nil {
		t.Errorf("flat and spot statements produced breaks: %v", breaks)
	}
	// Another venue's book is its own: nothing of Binance's is missing at Deribit.
	if breaks := b.Reconcile("deribit", nil, nil, exact); breaks != nil {
		t.Errorf("deribit: %v", breaks)
	}
	// An empty book against empty statements.
	if breaks := newBook(t).Reconcile("binance", nil, nil, nil); breaks != nil {
		t.Errorf("empty: %v", breaks)
	}
}

func TestReconcileBalances(t *testing.T) {
	b, perp, _, _ := binanceBook(t)
	positions := []account.Position{position(perp.ID, "0.6")}
	tolerance := func(tol string) func(string, money.Asset) decimal.Decimal {
		return func(venue string, asset money.Asset) decimal.Decimal {
			if venue != "binance" {
				t.Errorf("tolerance asked about venue %q", venue)
			}
			return d(tol)
		}
	}
	tests := []struct {
		name      string
		balances  []account.Balance
		tolerance func(string, money.Asset) decimal.Decimal
		want      []Break
	}{
		{"off by 0.5, exact", []account.Balance{balance("USDT", "3999.5"), balance("BTC", "0.1")}, exact,
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("3999.5")}}},
		{"off by 0.5, nil tolerance", []account.Balance{balance("USDT", "3999.5"), balance("BTC", "0.1")}, nil,
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("3999.5")}}},
		{"off by 0.5, tolerance 0.5", []account.Balance{balance("USDT", "3999.5"), balance("BTC", "0.1")}, tolerance("0.5"), nil},
		{"off by 0.5, tolerance 0.4", []account.Balance{balance("USDT", "3999.5"), balance("BTC", "0.1")}, tolerance("0.4"),
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("3999.5"), Tolerance: d("0.4")}}},
		{"venue is higher", []account.Balance{balance("USDT", "4000.5"), balance("BTC", "0.1")}, tolerance("0.4"),
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("4000.5"), Tolerance: d("0.4")}}},
		{"negative tolerance is exact", []account.Balance{balance("USDT", "4000"), balance("BTC", "0.1")}, tolerance("-5"), nil},
		{"negative tolerance still breaks", []account.Balance{balance("USDT", "3999.99999999"), balance("BTC", "0.1")}, tolerance("-5"),
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("3999.99999999")}}},
		{"the book's asset is missing from the statements", []account.Balance{balance("USDT", "4000")}, exact,
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "BTC", Book: d("0.1")}}},
		{"within tolerance of an omitted asset", []account.Balance{balance("USDT", "4000")}, tolerance("0.1"), nil},
		{"the venue has an asset the book has not", []account.Balance{balance("USDT", "4000"), balance("BTC", "0.1"), balance("BNB", "1")}, exact,
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "BNB", Statement: d("1")}}},
		{"a zero balance for an asset the book lacks", []account.Balance{balance("USDT", "4000"), balance("BTC", "0.1"), balance("BNB", "0")}, exact, nil},
		{"conflicting duplicates both compared", []account.Balance{balance("USDT", "4000"), balance("USDT", "3999"), balance("BTC", "0.1")}, exact,
			[]Break{{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("3999")}}},
		{"sorted by asset", []account.Balance{balance("USDT", "1"), balance("BTC", "1")}, exact, []Break{
			{Kind: BalanceMismatch, Venue: "binance", Asset: "BTC", Book: d("0.1"), Statement: d("1")},
			{Kind: BalanceMismatch, Venue: "binance", Asset: "USDT", Book: d("4000"), Statement: d("1")},
		}},
	}
	for _, test := range tests {
		got := b.Reconcile("binance", test.balances, positions, test.tolerance)
		if !equalBreaks(got, test.want) {
			t.Errorf("%s:\n got %v\nwant %v", test.name, got, test.want)
		}
	}
}

func TestReconcilePositions(t *testing.T) {
	b, perp, spot, future := binanceBook(t)
	balances := []account.Balance{balance("USDT", "4000"), balance("BTC", "0.1")}
	eth := instrument.ID("binance:perpetual:ETH-USDT:USDT")
	foreign := instrument.ID("deribit:perpetual:BTC-USD:BTC")
	tests := []struct {
		name      string
		positions []account.Position
		want      []Break
	}{
		{"size differs", []account.Position{position(perp.ID, "0.5")},
			[]Break{{Kind: SizeMismatch, Venue: "binance", Instrument: perp.ID, Book: d("0.6"), Statement: d("0.5")}}},
		{"opposite sides", []account.Position{position(perp.ID, "-0.6")},
			[]Break{{Kind: SizeMismatch, Venue: "binance", Instrument: perp.ID, Book: d("0.6"), Statement: d("-0.6")}}},
		{"tiny difference is still a break: sizes are exact", []account.Position{position(perp.ID, "0.601")},
			[]Break{{Kind: SizeMismatch, Venue: "binance", Instrument: perp.ID, Book: d("0.6"), Statement: d("0.601")}}},
		{"the venue lists zero for a held position", []account.Position{position(perp.ID, "0")},
			[]Break{{Kind: SizeMismatch, Venue: "binance", Instrument: perp.ID, Book: d("0.6")}}},
		{"the venue does not list a held position", nil,
			[]Break{{Kind: MissingPosition, Venue: "binance", Instrument: perp.ID, Book: d("0.6")}}},
		{"the venue has a position in a flat instrument the book knows", []account.Position{position(perp.ID, "0.6"), position(future.ID, "1")},
			[]Break{{Kind: SizeMismatch, Venue: "binance", Instrument: future.ID, Statement: d("1")}}},
		{"the venue has a position the book has never seen", []account.Position{position(perp.ID, "0.6"), position(eth, "-2")},
			[]Break{{Kind: UnknownInstrument, Venue: "binance", Instrument: eth, Statement: d("-2")}}},
		{"an unseen instrument at zero is nothing", []account.Position{position(perp.ID, "0.6"), position(eth, "0")}, nil},
		{"another venue's instrument in this venue's statement", []account.Position{position(perp.ID, "0.6"), position(foreign, "5")},
			[]Break{{Kind: UnknownInstrument, Venue: "binance", Instrument: foreign, Statement: d("5")}}},
		{"spot statements are ignored", []account.Position{position(perp.ID, "0.6"), position(spot.ID, "123")}, nil},
		{"order: size, missing, unknown", []account.Position{position(eth, "1"), position(future.ID, "2")}, []Break{
			{Kind: SizeMismatch, Venue: "binance", Instrument: future.ID, Statement: d("2")},
			{Kind: MissingPosition, Venue: "binance", Instrument: perp.ID, Book: d("0.6")},
			{Kind: UnknownInstrument, Venue: "binance", Instrument: eth, Statement: d("1")},
		}},
	}
	for _, test := range tests {
		got := b.Reconcile("binance", balances, test.positions, exact)
		if !equalBreaks(got, test.want) {
			t.Errorf("%s:\n got %v\nwant %v", test.name, got, test.want)
		}
	}
}

// TestReconcileExpiredOption: an option the venue has settled and dropped from
// its statement while the book still holds it is a missing position, so no
// new risk is taken until the settlement fill is booked.
func TestReconcileExpiredOption(t *testing.T) {
	b := newBook(t)
	call := btcCall73000(t)
	deposit(t, b, "deribit", "BTC", "1")
	mustFill(t, b, call, fill(call, "1", order.Buy, "0.05", "1", ""))
	balances := []account.Balance{balance("BTC", "0.95")}
	if breaks := b.Reconcile("deribit", balances, []account.Position{position(call.ID, "1")}, nil); breaks != nil {
		t.Fatalf("before expiry: %v", breaks)
	}
	got := b.Reconcile("deribit", balances, nil, nil)
	want := []Break{{Kind: MissingPosition, Venue: "deribit", Instrument: call.ID, Book: d("1")}}
	if !equalBreaks(got, want) {
		t.Errorf("after expiry, got %v want %v", got, want)
	}
	// Booking the settlement fill clears it. The payoff at 75000 is
	// 1 * (75000 - 73000) / 75000 = 0.026666666... -> 0.02666667 BTC, so the
	// wallet is 0.95 + 0.02666667 = 0.97666667.
	mustFill(t, b, call, venueFill(call, order.ExerciseFill, "X1", order.Sell, "75000", "1", ""))
	if breaks := b.Reconcile("deribit", []account.Balance{balance("BTC", "0.97666667")}, nil, nil); breaks != nil {
		t.Errorf("after settlement: %v", breaks)
	}
}

func TestReconcileIsDeterministicAndDoesNotChangeTheBook(t *testing.T) {
	b, perp, _, future := binanceBook(t)
	eth := instrument.ID("binance:perpetual:ETH-USDT:USDT")
	balances := []account.Balance{balance("USDT", "1"), balance("BTC", "2"), balance("BNB", "3")}
	positions := []account.Position{position(eth, "1"), position(future.ID, "2"), position(perp.ID, "9")}
	first := b.Reconcile("binance", balances, positions, nil)
	entries := b.Journal().Len()
	for range 20 {
		if again := b.Reconcile("binance", balances, positions, nil); !equalBreaks(again, first) {
			t.Fatalf("Reconcile is not deterministic:\n%v\n%v", first, again)
		}
	}
	if len(first) != 6 || b.Journal().Len() != entries {
		t.Errorf("%d breaks, %d entries", len(first), b.Journal().Len())
	}
	if got := first[0].String(); got != "binance balance_mismatch BNB: book 0, venue 3 (tolerance 0)" {
		t.Errorf("String = %q", got)
	}
	if got := first[3].String(); got != "binance size_mismatch binance:future:BTC-USDT:USDT:20261225T0800Z: book 0, venue 2" {
		t.Errorf("String = %q", got)
	}
}

func equalBreaks(a, b []Break) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x.Kind != y.Kind || x.Venue != y.Venue || x.Asset != y.Asset || x.Instrument != y.Instrument ||
			!x.Book.Equal(y.Book) || !x.Statement.Equal(y.Statement) || !x.Tolerance.Equal(y.Tolerance) {
			return false
		}
	}
	return true
}
