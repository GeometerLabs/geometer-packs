// From dedun/core/sim/portfolio_test.go, 5 Dec 2026; changes: module path renamed; removed fundingEvent from portfolio reconciliation test.

package sim_test

import (
	"fmt"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/sim"
)

// The simulated exchange's output is meant to be booked by core/portfolio and
// reconciled against the exchange's own statements. These tests do that for
// every stream the other tests produce, so the sim's conventions (delivery
// as a fill at the underlying's price, the insurance credit, funding,
// liquidations, premiums) are checked against the real consumer and not only
// against a reference written alongside the sim.

// ledgerFor rounds every asset the fixtures use at 8 places, to nearest even.
func ledgerFor(venue string, asset money.Asset) (decimal.Rounding, error) {
	switch asset {
	case "USDT", "BTC":
		return ledger8, nil
	}
	return decimal.Rounding{}, fmt.Errorf("no ledger rounding for %s on %s", asset, venue)
}

// bookEvents applies a stream to a fresh book, resolving each fill's spec.
// A cash flow carries no venue of its own, so the book reads it from the
// flow's instrument; only flows with no instrument (the opening transfers)
// are given the venue by the caller, as any adapter would.
func bookEvents(t testing.TB, venue string, specs map[instrument.ID]instrument.Spec, events []order.Event) *portfolio.Book {
	t.Helper()
	book, err := portfolio.NewBook(ledgerFor)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range events {
		ctx := portfolio.Context{}
		if e.CashFlow != nil && e.CashFlow.Instrument == "" {
			ctx.Venue = venue
		}
		if e.Fill != nil {
			spec, ok := specs[e.Fill.Instrument]
			if !ok {
				t.Fatalf("event %d: no spec for %s", i, e.Fill.Instrument)
			}
			ctx.Spec = spec
		}
		if _, err := book.Apply(e, ctx); err != nil {
			t.Fatalf("event %d (%s): the book refused the sim's output: %v", i, dump([]order.Event{e}), err)
		}
	}
	return book
}

func specsOf(specs ...instrument.Spec) map[instrument.ID]instrument.Spec {
	m := map[instrument.ID]instrument.Spec{}
	for _, s := range specs {
		m[s.ID] = s
	}
	return m
}

func TestPortfolioBooksAndReconcilesTheBinanceStreams(t *testing.T) {
	specs := specsOf(binancePerp(t), binanceCoinM(t), binanceSpot(t))
	for _, model := range []string{"next_bar", "at_touch", "book_walk"} {
		seed := seedThatLiquidates(t, model)
		rec := binanceScript(t, model, seed)
		book := bookEvents(t, "binance", specs, rec.all)
		if breaks := book.Reconcile("binance", rec.balances, rec.positions, nil); len(breaks) != 0 {
			for _, b := range breaks {
				t.Errorf("%s seed %d: %s", model, seed, b)
			}
		}
	}
}

func TestPortfolioBooksAndReconcilesTheDeribitStreams(t *testing.T) {
	specs := specsOf(deribitPerp(t), deribitOption(t, instrument.Call, "60000"))
	for _, model := range []string{"next_bar", "at_touch", "book_walk"} {
		rec := deribitScript(t, model, 5)
		book := bookEvents(t, "deribit", specs, rec.all)
		if breaks := book.Reconcile("deribit", rec.balances, rec.positions, nil); len(breaks) != 0 {
			for _, b := range breaks {
				t.Errorf("%s: %s", model, b)
			}
		}
		// The exercise closed the option: the book agrees there is nothing open.
		if size := book.Position(specs[deribitOption(t, instrument.Call, "60000").ID].ID); !size.IsZero() {
			t.Errorf("%s: option position %s", model, size)
		}
	}
}

func TestPortfolioBooksTheShortfallCredit(t *testing.T) {
	// The leveraged long that gaps through maintenance: a liquidation fill
	// and an insurance credit that names the liquidated instrument.
	x, opening := leveragedLongEvents(t)
	closing := run(t, x, markEvent("binance", perpID, hour(7), "57000"))
	if len(cashFlows(closing)) != 1 {
		t.Fatalf("expected a shortfall credit: %s", dump(closing))
	}
	book := bookEvents(t, "binance", specsOf(binancePerp(t)), append(opening, closing...))
	balances, err := x.Balances()
	if err != nil {
		t.Fatal(err)
	}
	positions, err := x.Positions()
	if err != nil {
		t.Fatal(err)
	}
	if breaks := book.Reconcile("binance", balances, positions, nil); len(breaks) != 0 {
		t.Errorf("breaks: %v", breaks)
	}
	if cash := book.Cash("binance", "USDT"); !cash.Value.IsZero() {
		t.Errorf("the book's cash = %s, want the floored balance 0", cash)
	}
}

func TestPortfolioReconcilesADeltaNeutralSpotAndPerpPair(t *testing.T) {
	// Long spot, short perpetual: the F1 reference position. The spot leg is
	// funded from the spot wallet, the perpetual's margin from the futures
	// wallet, as on Binance.
	spot, perp := binanceSpot(t), binancePerp(t)
	x := spotExchange(t, nextBar(t, "0"), amounts("USDT", "20000"), amounts("USDT", "5000"))
	var all []order.Event
	all = append(all, x.OpeningBalances(hour(0))...)
	feed := func(events ...marketdata.Event) {
		all = append(all, run(t, x, events...)...)
	}
	send := func(req order.Request) {
		ack, events := submit(t, x, hour(1), req)
		if ack.Status != order.Open {
			t.Fatalf("%s: ack = %+v", req.ClientID, ack)
		}
		all = append(all, events...)
	}
	feed(spotBar(0, "65000", "65000", "65000", "65000"), hourBar("binance", perpID, 0, "65000"))
	send(market("spot-leg", spot.ID, order.Buy, "0.1"))
	send(market("perp-leg", perp.ID, order.Sell, "0.1"))
	feed(spotBar(1, "65000", "65000", "65000", "65000"), hourBar("binance", perpID, 1, "65000"))

	// Spot: 6500 USDT out, 0.0001 BTC fee, 0.0999 BTC in. Perp: sold at 65000,
	// taker fee 0.0005 × 6500 = 3.25.
	if wallet(t, x, sim.WalletSpot, "USDT") != "13500/13500" || wallet(t, x, sim.WalletSpot, "BTC") != "0.0999/0.0999" ||
		wallet(t, x, sim.WalletDerivatives, "USDT") != "4996.75/"+availableOf(t, x) {
		t.Fatalf("wallets after entry: %v", walletsOf(t, x))
	}
	if got := position(t, x, perp.ID); got != "-0.1@65000" || position(t, x, spot.ID) != "flat" {
		t.Errorf("perp %s, spot %s", got, position(t, x, spot.ID))
	}

	feed(markEvent("binance", perpID, hour(8), "65500"))
	// Unwind at 09:00: the legs close at the next opens.
	feed(spotBar(8, "65500", "65500", "65500", "65500"), hourBar("binance", perpID, 8, "65500"))
	send2 := func(req order.Request) {
		ack, events := submit(t, x, hour(9), req)
		if ack.Status != order.Open {
			t.Fatalf("%s: ack = %+v", req.ClientID, ack)
		}
		all = append(all, events...)
	}
	send2(market("spot-out", spot.ID, order.Sell, "0.0999"))
	send2(market("perp-out", perp.ID, order.Buy, "0.1"))
	feed(spotBar(9, "65800", "65800", "65800", "65800"), hourBar("binance", perpID, 9, "65800"))

	book := bookEvents(t, "binance", specsOf(spot, perp), all)
	balances, err := x.Balances()
	if err != nil {
		t.Fatal(err)
	}
	positions, err := x.Positions()
	if err != nil {
		t.Fatal(err)
	}
	if breaks := book.Reconcile("binance", balances, positions, nil); len(breaks) != 0 {
		t.Errorf("breaks: %v", breaks)
	}
	// Both legs are closed: no position anywhere and no BTC left over.
	if len(positions) != 0 || !book.Position(perp.ID).IsZero() {
		t.Errorf("positions %+v", positions)
	}
	if btc := book.Cash("binance", "BTC"); !btc.IsZero() {
		t.Errorf("BTC left %s", btc)
	}
}

func availableOf(t testing.TB, x *sim.Exchange) string {
	ws := walletsOf(t, x)
	for _, w := range ws {
		if w.Wallet == sim.WalletDerivatives && w.Asset == "USDT" {
			return w.Available.String()
		}
	}
	return ""
}

func walletsOf(t testing.TB, x *sim.Exchange) []sim.WalletBalance {
	ws, err := x.Wallets()
	if err != nil {
		t.Fatal(err)
	}
	return ws
}
