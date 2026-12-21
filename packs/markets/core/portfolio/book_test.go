// From dedun/core/portfolio/book_test.go, 5 Dec 2026; changes: module path renamed; replaced account.Funding flow cases with account.Settlement/Interest.

package portfolio

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/ledger"
	"github.com/GeometerLabs/markets/core/order"
)

// TestLinearPerpLifecycle walks one USDT perpetual through open, increase,
// reduce, flip and close. Fees are 0.04% of notional, in USDT.
func TestLinearPerpLifecycle(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	wantCash(t, b, "binance", "USDT", "10000")

	// 1. Buy 0.5 at 60000, fee 0.04% of 30000 = 12. Opening moves no cash but
	//    the fee. Average entry 60000.
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "0.5", "12 USDT"))
	wantHolding(t, b, perp.ID, "0.5", "60000")
	wantCash(t, b, "binance", "USDT", "9988")

	// 2. Buy 0.5 at 62000, fee 12.4. VWAP = (0.5*60000 + 0.5*62000) / 1 = 61000.
	mustFill(t, b, perp, fill(perp, "2", order.Buy, "62000", "0.5", "12.4 USDT"))
	wantHolding(t, b, perp.ID, "1", "61000")
	wantCash(t, b, "binance", "USDT", "9975.6")

	// 3. Sell 0.4 at 63000, fee 10.08. Reduces: P&L 0.4 * (63000 - 61000) = 800.
	//    Average entry is unchanged by a reduction.
	mustFill(t, b, perp, fill(perp, "3", order.Sell, "63000", "0.4", "10.08 USDT"))
	wantHolding(t, b, perp.ID, "0.6", "61000")
	wantCash(t, b, "binance", "USDT", "10765.52") // 9975.6 + 800 - 10.08

	// 4. Sell 1.0 at 60000, fee 9.6. Closes the 0.6 long: 0.6 * (60000 - 61000)
	//    = -600, and flips to short 0.4 at the fill price.
	mustFill(t, b, perp, fill(perp, "4", order.Sell, "60000", "1", "9.6 USDT"))
	wantHolding(t, b, perp.ID, "-0.4", "60000")
	wantCash(t, b, "binance", "USDT", "10155.92") // 10765.52 - 600 - 9.6
	realized, _ := b.Realized(perp.ID)
	wantAmount(t, "realised so far", realized.Total(), "USDT", "200") // 800 - 600

	// The short 0.4 at 60000 marked at 59000: -0.4 * (59000 - 60000) = +400.
	if got, err := b.Unrealised(perp.ID, d("59000")); err != nil {
		t.Fatal(err)
	} else {
		wantAmount(t, "unrealised at 59000", got, "USDT", "400")
	}

	// 5. Buy 0.4 at 59000, fee 9.44. Closes the short: -0.4 * (59000 - 60000) = 400.
	mustFill(t, b, perp, fill(perp, "5", order.Buy, "59000", "0.4", "9.44 USDT"))
	wantHolding(t, b, perp.ID, "0", "0")
	if h, _ := b.Holding(perp.ID); !h.Flat() {
		t.Error("position should be flat")
	}
	realized, _ = b.Realized(perp.ID)
	wantAmount(t, "realised trading", realized.Trading, "USDT", "600")
	wantAmount(t, "realised liquidation", realized.Liquidation, "USDT", "0")
	wantAmount(t, "realised settlement", realized.Settlement, "USDT", "0")
	// Fees 12 + 12.4 + 10.08 + 9.6 + 9.44 = 53.52; cash = 10000 + 600 - 53.52.
	wantCash(t, b, "binance", "USDT", "10546.48")
	fees := b.Fees("binance")
	if len(fees) != 1 {
		t.Fatalf("fees = %v", fees)
	}
	wantAmount(t, "fees", fees[0], "USDT", "53.52")
	if got, err := b.Unrealised(perp.ID, d("59000")); err != nil || !got.IsZero() || got.Asset != "USDT" {
		t.Errorf("flat unrealised = %v, %v", got, err)
	}
	wantBooksBalance(t, b)

	// Every fill is an entry joined to its decision, order and trade.
	entry, ok := b.Journal().Entry("fill:" + string(perp.ID) + ":4")
	if !ok {
		t.Fatal("fill 4 was not journaled")
	}
	wantRefs := ledger.Refs{DecisionID: "dec-4", ClientOrderID: "c-4", VenueOrderID: "o-4", TradeID: "4", Instrument: perp.ID}
	if entry.Refs != wantRefs || entry.Kind != ledger.EntryTrade || !entry.Time.Equal(t0) {
		t.Errorf("entry 4 = %+v", entry)
	}
	// Fill 4 posts: P&L -600 (cash -600, pnl account +600 debit), fee 9.6.
	postings := map[string]string{}
	for _, p := range entry.Postings {
		postings[p.Account.String()+" "+string(p.Amount.Asset)] = p.Amount.Value.String()
	}
	wantPostings := map[string]string{
		"cash/binance/USDT USDT": "-609.6",
		"fees/binance USDT":      "9.6",
		"pnl/realized/binance/binance:perpetual:BTC-USDT:USDT USDT": "600",
	}
	for k, v := range wantPostings {
		if postings[k] != v {
			t.Errorf("fill 4 posting %s = %q, want %q (all: %v)", k, postings[k], v, postings)
		}
	}
	if len(postings) != len(wantPostings) {
		t.Errorf("fill 4 postings = %v", postings)
	}
	if got := len(b.Journal().Entries()); got != 6 {
		t.Errorf("%d entries, want deposit + 5 fills", got)
	}
}

func TestShortPositionIncreasesAndReduces(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, perp, fill(perp, "1", order.Sell, "60000", "1", ""))
	mustFill(t, b, perp, fill(perp, "2", order.Sell, "62000", "1", ""))
	// Short 2 at VWAP (60000 + 62000) / 2 = 61000.
	wantHolding(t, b, perp.ID, "-2", "61000")
	// Buy 1 at 60000 closes half: -1 * (60000 - 61000) = +1000.
	mustFill(t, b, perp, fill(perp, "3", order.Buy, "60000", "1", ""))
	wantHolding(t, b, perp.ID, "-1", "61000")
	wantCash(t, b, "binance", "USDT", "11000")
	// Buy 3 at 61500: closes the short 1 (-1 * (61500 - 61000) = -500) and
	// flips to long 2 at 61500.
	mustFill(t, b, perp, fill(perp, "4", order.Buy, "61500", "3", ""))
	wantHolding(t, b, perp.ID, "2", "61500")
	wantCash(t, b, "binance", "USDT", "10500")
	wantBooksBalance(t, b)
}

func TestInversePerpHarmonicAverageEntry(t *testing.T) {
	b := newBook(t)
	perp := faceValuePerp() // quantity is USD face value; P&L in BTC
	deposit(t, b, "deribit", "BTC", "1")

	// Buy 10000 USD at 50000, then 10000 USD at 40000. The average entry is
	// total face / sum(face / price) = 20000 / (0.2 + 0.25) = 20000 / 0.45
	// = 44444.444... to 24 places, not the arithmetic 45000.
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "50000", "10000", ""))
	wantHolding(t, b, perp.ID, "10000", "50000")
	mustFill(t, b, perp, fill(perp, "2", order.Buy, "40000", "10000", ""))
	wantHolding(t, b, perp.ID, "20000", "44444."+strings.Repeat("4", 24))
	wantCash(t, b, "deribit", "BTC", "1") // inverse positions move no cash when opened

	// Sell 10000 at 50000: 10000 * (1/avg - 1/50000) = 10000 * (0.0000225 -
	// 0.00002) = 0.025 BTC, since 1/avg = 0.45 / 20000 = 0.0000225 exactly.
	mustFill(t, b, perp, fill(perp, "3", order.Sell, "50000", "10000", ""))
	wantHolding(t, b, perp.ID, "10000", "44444."+strings.Repeat("4", 24))
	wantCash(t, b, "deribit", "BTC", "1.025")
	// Sell the rest at 40000: 10000 * (0.0000225 - 0.000025) = -0.025 BTC.
	mustFill(t, b, perp, fill(perp, "4", order.Sell, "40000", "10000", ""))
	wantHolding(t, b, perp.ID, "0", "0")
	wantCash(t, b, "deribit", "BTC", "1")
	realized, _ := b.Realized(perp.ID)
	wantAmount(t, "realised", realized.Total(), "BTC", "0")
	wantBooksBalance(t, b)

	// A short builds the same harmonic mean: sell 100 at 50000 and 100 at
	// 25000 -> 200 / (100/50000 + 100/25000) = 200 / 0.006 = 33333.33...
	mustFill(t, b, perp, fill(perp, "5", order.Sell, "50000", "100", ""))
	mustFill(t, b, perp, fill(perp, "6", order.Sell, "25000", "100", ""))
	wantHolding(t, b, perp.ID, "-200", "33333."+strings.Repeat("3", 24))
}

func TestContractsPerpPnL(t *testing.T) {
	b := newBook(t)
	perp := contractsPerp() // 100 USD per contract, settles in BTC
	deposit(t, b, "binance", "BTC", "1")
	// Buy 10 contracts (1000 USD face) at 50000, sell at 55000, fees in BTC.
	// P&L = 10 * 100 * (1/50000 - 1/55000) = 1000 * 5000 / 2750000000
	//     = 0.001818181818... -> 0.00181818 BTC at 8 places.
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "50000", "10", "0.000004 BTC"))
	wantCash(t, b, "binance", "BTC", "0.999996")
	mustFill(t, b, perp, fill(perp, "2", order.Sell, "55000", "10", "0.000004 BTC"))
	wantHolding(t, b, perp.ID, "0", "0")
	wantCash(t, b, "binance", "BTC", "1.001810180") // 1 + 0.00181818 - 0.000008
	fees := b.Fees("binance")
	if len(fees) != 1 {
		t.Fatalf("fees = %v", fees)
	}
	wantAmount(t, "fees", fees[0], "BTC", "0.000008")
	wantBooksBalance(t, b)
}

func TestLiquidationFill(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "1", ""))
	// The venue closes 0.25 of the long at 54000 and charges a 0.5% clearance
	// fee on its 13500 notional (67.5): P&L 0.25 * (54000 - 60000) = -1500,
	// booked to the liquidation account, not to trading.
	liq := venueFill(perp, order.LiquidationFill, "L1", order.Sell, "54000", "0.25", "67.5 USDT")
	mustFill(t, b, perp, liq)
	wantHolding(t, b, perp.ID, "0.75", "60000")
	wantCash(t, b, "binance", "USDT", "8432.5") // 10000 - 1500 - 67.5
	r, _ := b.Realized(perp.ID)
	wantAmount(t, "liquidation P&L", r.Liquidation, "USDT", "-1500")
	wantAmount(t, "trading P&L", r.Trading, "USDT", "0")
	entry, _ := b.Journal().Entry("fill:" + string(perp.ID) + ":L1")
	if entry.Kind != ledger.EntryLiquidation || entry.Refs.ClientOrderID != "" {
		t.Errorf("liquidation entry = %+v", entry)
	}
	// The rest, at 52000: 0.75 * (52000 - 60000) = -6000.
	mustFill(t, b, perp, venueFill(perp, order.LiquidationFill, "L2", order.Sell, "52000", "0.75", ""))
	wantHolding(t, b, perp.ID, "0", "0")
	r, _ = b.Realized(perp.ID)
	wantAmount(t, "liquidation P&L", r.Liquidation, "USDT", "-7500")
	wantAmount(t, "total", r.Total(), "USDT", "-7500")
	wantCash(t, b, "binance", "USDT", "2432.5")
	wantBooksBalance(t, b)

	// Venue-initiated fills may only reduce: a liquidation that would flip the
	// position, or open one, is refused and changes nothing.
	mustFill(t, b, perp, fill(perp, "2", order.Buy, "50000", "0.5", ""))
	before := b.Journal().Len()
	for _, bad := range []order.Fill{
		venueFill(perp, order.LiquidationFill, "L3", order.Sell, "49000", "0.6", ""),
		venueFill(perp, order.LiquidationFill, "L4", order.Buy, "49000", "0.1", ""),
	} {
		if applied, err := b.ApplyFill(perp, bad, ""); applied || !errors.Is(err, ErrInvalidFill) {
			t.Errorf("%s: ApplyFill = %v, %v; want ErrInvalidFill", bad.TradeID, applied, err)
		}
	}
	wantHolding(t, b, perp.ID, "0.5", "50000")
	if b.Journal().Len() != before {
		t.Error("a refused fill was journaled")
	}
}

func TestFuturesSettlementFill(t *testing.T) {
	b := newBook(t)
	future := decemberFuture(t)
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, future, fill(future, "1", order.Buy, "60000", "1", ""))
	// Delivery at 61500 closes the long: 1 * (61500 - 60000) = +1500, booked
	// to the settlement account.
	mustFill(t, b, future, venueFill(future, order.SettlementFill, "S1", order.Sell, "61500", "1", ""))
	wantHolding(t, b, future.ID, "0", "0")
	wantCash(t, b, "binance", "USDT", "11500")
	r, _ := b.Realized(future.ID)
	wantAmount(t, "settlement P&L", r.Settlement, "USDT", "1500")
	wantAmount(t, "trading P&L", r.Trading, "USDT", "0")
	entry, _ := b.Journal().Entry("fill:" + string(future.ID) + ":S1")
	if entry.Kind != ledger.EntrySettlement {
		t.Errorf("entry kind = %s", entry.Kind)
	}
	wantBooksBalance(t, b)

	// Settlement and exercise fills for instruments they do not apply to.
	perp := linearPerp()
	if _, err := b.ApplyFill(perp, venueFill(perp, order.SettlementFill, "S2", order.Sell, "1", "1", ""), ""); !errors.Is(err, ErrInvalidFill) {
		t.Errorf("settling a perpetual: %v", err)
	}
	if _, err := b.ApplyFill(future, venueFill(future, order.ExerciseFill, "S3", order.Sell, "1", "1", ""), ""); !errors.Is(err, ErrInvalidFill) {
		t.Errorf("exercising a future: %v", err)
	}
}

func TestFlowsPostToCash(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "1", ""))

	// A session settlement realises P&L in cash and resets the position's
	// entry price to the settlement price: 25 USDT on a long of 1 means it
	// settled at 60025, so entry moves from 60000 to 60025.
	mustFlow(t, b, "binance", flow("s1", account.Settlement, perp.ID, amt("USDT", "25")))
	wantCash(t, b, "binance", "USDT", "10025")
	wantHolding(t, b, perp.ID, "1", "60025")
	wantAmount(t, "settlement account", b.Journal().Balance(ledger.SettlementAccount("binance", perp.ID), "USDT"), "USDT", "-25")

	// A fee flow, interest, and a withdrawal.
	mustFlow(t, b, "binance", flow("x1", account.Fee, "", amt("USDT", "-0.1")))
	mustFlow(t, b, "binance", flow("i1", account.Interest, "", amt("USDT", "0.01")))
	mustFlow(t, b, "binance", flow("w1", account.Transfer, "", amt("USDT", "-1000")))
	wantCash(t, b, "binance", "USDT", "9024.91")
	fees := b.Fees("binance")
	wantAmount(t, "fees", fees[0], "USDT", "0.1")
	wantAmount(t, "capital", b.Journal().Balance(ledger.CapitalAccount("binance"), "USDT"), "USDT", "-9000") // 10000 in, 1000 out
	wantAmount(t, "interest", b.Journal().Balance(ledger.InterestAccount("binance"), "USDT"), "USDT", "-0.01")

	// A flow rounds once to the ledger precision: 0.123456785 -> 0.12345678
	// (nearest even), and one that rounds to nothing is recorded but moves
	// no money.
	mustFlow(t, b, "binance", flow("r1", account.Interest, "", amt("USDT", "0.123456785")))
	wantCash(t, b, "binance", "USDT", "9025.03345678")
	cash := b.Cash("binance", "USDT")
	mustFlow(t, b, "binance", flow("r2", account.Interest, "", amt("USDT", "0.000000001")))
	if !b.Cash("binance", "USDT").Value.Equal(cash.Value) {
		t.Error("a flow below the ledger precision moved cash")
	}
	if _, ok := b.Journal().Entry("cashflow:binance:interest:-:r2"); !ok {
		t.Error("the sub-precision flow was not recorded")
	}
	wantBooksBalance(t, b)
}

func TestRejectsInvalidMessages(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	good := fill(perp, "1", order.Buy, "60000", "1", "")

	fills := map[string]func(*order.Fill){
		"no trade ID":         func(f *order.Fill) { f.TradeID = "" },
		"zero size":           func(f *order.Fill) { f.Size = d("0") },
		"negative size":       func(f *order.Fill) { f.Size = d("-1") },
		"zero price":          func(f *order.Fill) { f.Price = d("0") },
		"unknown side":        func(f *order.Fill) { f.Side = "hold" },
		"no time":             func(f *order.Fill) { f.Exchange = time.Time{} },
		"unknown kind":        func(f *order.Fill) { f.Kind = "bankruptcy" },
		"other instrument":    func(f *order.Fill) { f.Instrument = "binance:perpetual:ETH-USDT:USDT" },
		"bad fee asset":       func(f *order.Fill) { f.Fee = amt("usdt", "1") },
		"unrounded fee asset": func(f *order.Fill) { f.Fee = amt("DOGE", "1") },
	}
	for name, mutate := range fills {
		f := good
		mutate(&f)
		if applied, err := b.ApplyFill(perp, f, ""); applied || err == nil {
			t.Errorf("%s: ApplyFill = %v, %v; want an error", name, applied, err)
		}
	}
	if _, err := b.ApplyFill(instrument.Spec{}, good, ""); !errors.Is(err, ErrInvalidFill) {
		t.Errorf("no spec: %v", err)
	}
	if _, err := b.ApplyFill(perp, fill(perp, "2", order.Buy, "60000", "1", "1 DOGE"), ""); !errors.Is(err, ErrNoRounding) {
		t.Errorf("an asset without ledger rounding: %v", err)
	}
	if b.Journal().Len() != 1 || !b.Position(perp.ID).IsZero() {
		t.Errorf("a rejected fill changed the book: %d entries, position %s", b.Journal().Len(), b.Position(perp.ID))
	}

	flows := map[string]struct {
		venue string
		cf    account.CashFlow
	}{
		"no venue":           {"", flow("a", account.Transfer, "", amt("USDT", "1"))},
		"no ID":              {"binance", flow("", account.Transfer, "", amt("USDT", "1"))},
		"unknown kind":       {"binance", flow("a", "airdrop", "", amt("USDT", "1"))},
		"no time":            {"binance", account.CashFlow{ID: "a", Kind: account.Transfer, Amount: amt("USDT", "1")}},
		"other venue's pair": {"binance", flow("a", account.Settlement, "deribit:perpetual:BTC-USD:BTC", amt("BTC", "1"))},
		"bad asset":          {"binance", flow("a", account.Transfer, "", amt("usdt", "1"))},
	}
	for name, test := range flows {
		if applied, err := b.ApplyCashFlow(test.venue, test.cf); applied || !errors.Is(err, ErrInvalidCashFlow) {
			t.Errorf("%s: ApplyCashFlow = %v, %v; want ErrInvalidCashFlow", name, applied, err)
		}
	}
	if _, err := b.ApplyCashFlow("binance", flow("a", account.Transfer, "", amt("DOGE", "1"))); !errors.Is(err, ErrNoRounding) {
		t.Errorf("flow in an asset without ledger rounding: %v", err)
	}
	if _, err := NewBook(nil); !errors.Is(err, ErrNoRounding) {
		t.Errorf("NewBook(nil) = %v", err)
	}
	if b.Journal().Len() != 1 {
		t.Error("a rejected flow changed the book")
	}
}

func TestApplyEvents(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	f := fill(perp, "1", order.Buy, "60000", "1", "")
	cf := flow("dep", account.Transfer, "", amt("USDT", "10000"))
	settlement := flow("f1", account.Settlement, perp.ID, amt("USDT", "1"))

	// A cash flow with no instrument needs the venue from the context.
	if _, err := b.Apply(order.Event{CashFlow: &cf}, Context{}); !errors.Is(err, ErrInvalidCashFlow) {
		t.Errorf("flow without a venue: %v", err)
	}
	for _, step := range []struct {
		ev      order.Event
		c       Context
		applied bool
	}{
		{order.Event{CashFlow: &cf}, Context{Venue: "binance"}, true},
		{order.Event{Fill: &f}, Context{Spec: perp, DecisionID: "d1"}, true},
		{order.Event{CashFlow: &settlement}, Context{}, true}, // the venue comes from the instrument
		{order.Event{Update: &order.Update{ClientID: "c-1", Status: order.Filled}}, Context{}, false},
		{order.Event{Fill: &f}, Context{Spec: perp, DecisionID: "d1"}, false}, // replay
		{order.Event{CashFlow: &cf}, Context{Venue: "binance"}, false},
	} {
		applied, err := b.Apply(step.ev, step.c)
		if err != nil || applied != step.applied {
			t.Errorf("Apply = %v, %v; want %v", applied, err, step.applied)
		}
	}
	wantCash(t, b, "binance", "USDT", "10001")
	wantHolding(t, b, perp.ID, "1", "60001")
	if _, err := b.Apply(order.Event{}, Context{}); !errors.Is(err, ErrInvalidEvent) {
		t.Errorf("empty event: %v", err)
	}
	if _, err := b.Apply(order.Event{Fill: &f, CashFlow: &cf}, Context{Spec: perp}); !errors.Is(err, ErrInvalidEvent) {
		t.Errorf("two messages: %v", err)
	}
}

func TestReplayedMessages(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	f := fill(perp, "1", order.Buy, "60000", "1", "10 USDT")
	mustFill(t, b, perp, f)
	mustFill(t, b, perp, fill(perp, "2", order.Sell, "61000", "0.5", "5 USDT"))
	snapshot := func() string {
		var sb strings.Builder
		for _, e := range b.Journal().Entries() {
			sb.WriteString(e.ID + ";")
		}
		h, _ := b.Holding(perp.ID)
		return sb.String() + h.Size.String() + "@" + h.AvgEntry.String() + " " + b.Cash("binance", "USDT").String()
	}
	want := snapshot()

	// The venue delivers fill 1 again (a later receive time), possibly after
	// fill 2 moved the position. It is recognised, not re-derived and not
	// booked twice.
	again := f
	again.Received = t0.Add(time.Hour)
	if applied, err := b.ApplyFill(perp, again, "dec-1"); err != nil || applied {
		t.Errorf("replay = %v, %v; want a no-op", applied, err)
	}
	// Even with another decision ID attached: the venue's message is the same.
	if applied, err := b.ApplyFill(perp, again, "other"); err != nil || applied {
		t.Errorf("replay with another decision = %v, %v; want a no-op", applied, err)
	}
	if got := snapshot(); got != want {
		t.Errorf("a replay changed the book:\n%s\n%s", got, want)
	}

	// The same trade ID with different content is an error and changes nothing.
	conflicts := map[string]func(*order.Fill){
		"price":    func(f *order.Fill) { f.Price = d("60001") },
		"size":     func(f *order.Fill) { f.Size = d("0.9") },
		"side":     func(f *order.Fill) { f.Side = order.Sell },
		"fee":      func(f *order.Fill) { f.Fee = amt("USDT", "11") },
		"fee kind": func(f *order.Fill) { f.Fee = amt("BTC", "10") },
		"time":     func(f *order.Fill) { f.Exchange = t0.Add(time.Second) },
		"order":    func(f *order.Fill) { f.VenueOrderID = "o-other" },
		"kind":     func(f *order.Fill) { f.Kind = order.LiquidationFill },
	}
	for name, mutate := range conflicts {
		bad := f
		mutate(&bad)
		if applied, err := b.ApplyFill(perp, bad, ""); applied || !errors.Is(err, ledger.ErrConflict) {
			t.Errorf("conflicting %s: ApplyFill = %v, %v; want ledger.ErrConflict", name, applied, err)
		}
	}
	if got := snapshot(); got != want {
		t.Errorf("a conflicting replay changed the book:\n%s\n%s", got, want)
	}

	// Venues number trades per symbol: the same trade ID on another
	// instrument is another fill.
	other := withID(linearPerp())
	other.Symbol = "ETHUSDT"
	other.Base = "ETH"
	other.ID = other.CanonicalID()
	mustFill(t, b, other, fill(other, "1", order.Buy, "3000", "1", ""))

	// Cash flow replays follow the same rules; the kind and instrument are
	// part of the key, so one venue's flow IDs can't collide across types.
	cf := flow("77", account.Settlement, perp.ID, amt("USDT", "-0.5"))
	mustFlow(t, b, "binance", cf)
	cf.Received = t0.Add(time.Hour)
	if applied, err := b.ApplyCashFlow("binance", cf); err != nil || applied {
		t.Errorf("flow replay = %v, %v", applied, err)
	}
	cf.Amount = amt("USDT", "-0.6")
	if applied, err := b.ApplyCashFlow("binance", cf); applied || !errors.Is(err, ledger.ErrConflict) {
		t.Errorf("conflicting flow = %v, %v", applied, err)
	}
	mustFlow(t, b, "binance", flow("77", account.Interest, "", amt("USDT", "0.1")))
	mustFlow(t, b, "binance", flow("77", account.Transfer, "", amt("USDT", "5")))
	wantBooksBalance(t, b)
}

func TestHoldingsAreSorted(t *testing.T) {
	b := newBook(t)
	deposit(t, b, "binance", "USDT", "10000")
	deposit(t, b, "deribit", "BTC", "1")
	perp, spot, deribit := linearPerp(), spotBTCUSDT(), faceValuePerp()
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "0.1", ""))
	mustFill(t, b, deribit, fill(deribit, "1", order.Sell, "60000", "10", ""))
	mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.01", ""))
	var ids []string
	for _, h := range b.Holdings() {
		ids = append(ids, string(h.Spec.ID))
	}
	// Sorted by ID: binance:perpetual... < binance:spot... < deribit:...
	want := []string{string(perp.ID), string(spot.ID), string(deribit.ID)}
	if strings.Join(ids, " ") != strings.Join(want, " ") {
		t.Errorf("Holdings order = %v, want %v", ids, want)
	}
	if !b.Position("never:seen").IsZero() {
		t.Error("an unseen instrument should have a zero position")
	}
	if _, ok := b.Holding("never:seen"); ok {
		t.Error("an unseen instrument has no holding")
	}
	if _, ok := b.Realized("never:seen"); ok {
		t.Error("an unseen instrument has no realised P&L")
	}
	var cashOrder []string
	for _, c := range b.CashBalances() {
		cashOrder = append(cashOrder, c.Venue+"/"+string(c.Amount.Asset))
	}
	if got := strings.Join(cashOrder, " "); got != "binance/BTC binance/USDT deribit/BTC" {
		t.Errorf("CashBalances order = %q", got)
	}
}

func TestAdjustSize(t *testing.T) {
	tests := []struct {
		name                   string
		size, avg, delta, last string
		wantSize, wantAvg      string
	}{
		{"fee shrinks a long, average kept", "0.1", "60000", "-0.0001", "61000", "0.0999", "60000"},
		{"fee shrinks a short toward zero", "-0.1", "60000", "0.0001", "61000", "-0.0999", "60000"},
		{"rebate grows a long", "0.1", "60000", "0.0001", "61000", "0.1001", "60000"},
		{"fee takes the holding to zero", "0.0001", "60000", "-0.0001", "61000", "0", "0"},
		{"fee takes a long through zero", "0.0001", "60000", "-0.0002", "61000", "-0.0001", "61000"},
		{"fee on a flat holding", "0", "0", "-0.0001", "61000", "-0.0001", "61000"},
	}
	for _, test := range tests {
		size, avg := adjustSize(d(test.size), d(test.avg), d(test.delta), d(test.last))
		if !size.Equal(d(test.wantSize)) || !avg.Equal(d(test.wantAvg)) {
			t.Errorf("%s: size %s avg %s, want %s %s", test.name, size, avg, test.wantSize, test.wantAvg)
		}
	}
}

// TestSettlementFlowResetsEntry: a session settlement pays out the unrealised
// P&L and moves the entry price to the settlement price, so the P&L is
// realised once, not again when the position closes.
func TestSettlementFlowResetsEntry(t *testing.T) {
	marks := func(price string) Marks { return func(instrument.ID) (decimal.Decimal, bool) { return d(price), true } }

	t.Run("linear long", func(t *testing.T) {
		b := newBook(t)
		perp := linearPerp()
		deposit(t, b, "binance", "USDT", "10000")
		mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "1", ""))
		before, _ := b.Equity("USDT", nil, marks("61000")) // 10000 + 1 * (61000 - 60000)
		wantAmount(t, "equity before", before, "USDT", "11000")

		// The venue settles at 61000: +1000 to cash. avg' = 60000 + 1000 / 1.
		mustFlow(t, b, "binance", flow("s1", account.Settlement, perp.ID, amt("USDT", "1000")))
		wantHolding(t, b, perp.ID, "1", "61000")
		wantCash(t, b, "binance", "USDT", "11000")
		after, _ := b.Equity("USDT", nil, marks("61000"))
		wantAmount(t, "equity after", after, "USDT", "11000")
		if u, _ := b.Unrealised(perp.ID, d("61000")); !u.IsZero() {
			t.Errorf("unrealised after settling at the mark = %s", u)
		}

		// Selling at 62000 realises 1 * (62000 - 61000) = 1000 more: 2000 in
		// all, and the cash agrees. Without the reset it would be 3000.
		mustFill(t, b, perp, fill(perp, "2", order.Sell, "62000", "1", ""))
		r, _ := b.Realized(perp.ID)
		wantAmount(t, "trading", r.Trading, "USDT", "1000")
		wantAmount(t, "settlement", r.Settlement, "USDT", "1000")
		wantAmount(t, "total realised", r.Total(), "USDT", "2000")
		wantCash(t, b, "binance", "USDT", "12000")
		wantBooksBalance(t, b)

		// A replay of the flow neither pays nor resets again.
		mustFill(t, b, perp, fill(perp, "3", order.Buy, "62000", "1", ""))
		replay := flow("s1", account.Settlement, perp.ID, amt("USDT", "1000"))
		if applied, err := b.ApplyCashFlow("binance", replay); err != nil || applied {
			t.Errorf("replay = %v, %v", applied, err)
		}
		wantHolding(t, b, perp.ID, "1", "62000")
	})

	t.Run("linear short", func(t *testing.T) {
		b := newBook(t)
		perp := linearPerp()
		deposit(t, b, "binance", "USDT", "10000")
		mustFill(t, b, perp, fill(perp, "1", order.Sell, "60000", "1", ""))
		// A short gains 1000 when the price falls to 59000: avg' =
		// (60000 * -1 + 1000) / -1 = 59000.
		mustFlow(t, b, "binance", flow("s1", account.Settlement, perp.ID, amt("USDT", "1000")))
		wantHolding(t, b, perp.ID, "-1", "59000")
		// And loses 500 when it then rises to 59500: avg' = 59500.
		mustFlow(t, b, "binance", flow("s2", account.Settlement, perp.ID, amt("USDT", "-500")))
		wantHolding(t, b, perp.ID, "-1", "59500")
		wantCash(t, b, "binance", "USDT", "10500")
	})

	t.Run("inverse long", func(t *testing.T) {
		b := newBook(t)
		perp := faceValuePerp()
		deposit(t, b, "deribit", "BTC", "1")
		mustFill(t, b, perp, fill(perp, "1", order.Buy, "50000", "10000", ""))
		// At 55000 the position is worth 10000 * (1/50000 - 1/55000) =
		// 0.018181818... BTC, settled as 0.01818182. The implied settlement
		// price is 10000 * 50000 / (10000 - 0.01818182 * 50000) = 55000.00055
		// (the amount was rounded), and equity holds to the last place.
		before, _ := b.Equity("BTC", nil, marks("55000"))
		wantAmount(t, "equity before", before, "BTC", "1.01818182")
		mustFlow(t, b, "deribit", flow("s1", account.Settlement, perp.ID, amt("BTC", "0.01818182")))
		h, _ := b.Holding(perp.ID)
		if h.AvgEntry.LessThan(d("55000")) || h.AvgEntry.GreaterThan(d("55000.001")) {
			t.Errorf("entry after settlement = %s, want about 55000", h.AvgEntry)
		}
		after, _ := b.Equity("BTC", nil, marks("55000"))
		wantAmount(t, "equity after", after, "BTC", "1.01818182")
		// Closing at 55000 realises nothing more than the settlement did.
		mustFill(t, b, perp, fill(perp, "2", order.Sell, "55000", "10000", ""))
		wantCash(t, b, "deribit", "BTC", "1.01818182")
		wantBooksBalance(t, b)
	})

	t.Run("flows that only move cash", func(t *testing.T) {
		b := newBook(t)
		perp, spot, call := linearPerp(), spotBTCUSDT(), btcCall73000(t)
		deposit(t, b, "binance", "USDT", "10000")
		deposit(t, b, "deribit", "BTC", "1")
		mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "1", ""))
		mustFill(t, b, perp, fill(perp, "2", order.Sell, "60000", "1", "")) // flat
		mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.1", ""))
		mustFill(t, b, call, fill(call, "1", order.Buy, "0.05", "1", ""))
		for _, test := range []struct {
			venue string
			id    instrument.ID
			asset string
			size  string
			avg   string
		}{
			{"binance", perp.ID, "USDT", "0", "0"},
			{"binance", spot.ID, "USDT", "0.1", "60000"},
			{"deribit", call.ID, "BTC", "1", "0.05"},
			{"binance", "binance:perpetual:ETH-USDT:USDT", "USDT", "", ""}, // never traded
		} {
			mustFlow(t, b, test.venue, flow("s-"+string(test.id), account.Settlement, test.id, amt(test.asset, "1")))
			if test.size != "" {
				wantHolding(t, b, test.id, test.size, test.avg)
			}
		}
	})

	t.Run("refused flows change nothing", func(t *testing.T) {
		b := newBook(t)
		perp := linearPerp()
		deposit(t, b, "binance", "USDT", "10000")
		mustFill(t, b, perp, fill(perp, "1", order.Buy, "60000", "1", ""))
		entries := b.Journal().Len()
		for name, cf := range map[string]account.CashFlow{
			"another asset":    flow("a", account.Settlement, perp.ID, amt("BTC", "0.01")),
			"a negative price": flow("b", account.Settlement, perp.ID, amt("USDT", "-70000")),
			"a zero price":     flow("c", account.Settlement, perp.ID, amt("USDT", "-60000")),
		} {
			cf.Exchange = t0
			if applied, err := b.ApplyCashFlow("binance", cf); applied || !errors.Is(err, ErrInvalidCashFlow) {
				t.Errorf("%s: ApplyCashFlow = %v, %v; want ErrInvalidCashFlow", name, applied, err)
			}
		}
		wantHolding(t, b, perp.ID, "1", "60000")
		if b.Journal().Len() != entries {
			t.Error("a refused settlement flow was journaled")
		}
	})
}

// TestInversePerpFlip: one fill closes a long and opens a short, with exact
// BTC P&L for each part.
func TestInversePerpFlip(t *testing.T) {
	b := newBook(t)
	perp := faceValuePerp()
	deposit(t, b, "deribit", "BTC", "1")
	mustFill(t, b, perp, fill(perp, "1", order.Buy, "50000", "10000", ""))
	// Sell 30000 at 40000. The long 10000 closes: 10000 * (1/50000 - 1/40000)
	// = 10000 * -0.000005 = -0.05 BTC. The remaining 20000 open a short at 40000.
	mustFill(t, b, perp, fill(perp, "2", order.Sell, "40000", "30000", ""))
	wantHolding(t, b, perp.ID, "-20000", "40000")
	wantCash(t, b, "deribit", "BTC", "0.95")
	// Buy 20000 at 50000. The short closes: -20000 * (1/40000 - 1/50000) =
	// -20000 * 0.000005 = -0.1 BTC, and the position is flat.
	mustFill(t, b, perp, fill(perp, "3", order.Buy, "50000", "20000", ""))
	wantHolding(t, b, perp.ID, "0", "0")
	wantCash(t, b, "deribit", "BTC", "0.85")
	r, _ := b.Realized(perp.ID)
	wantAmount(t, "realised", r.Total(), "BTC", "-0.15")
	wantBooksBalance(t, b)
}

func TestPhysicalSettlementIsRefused(t *testing.T) {
	b := newBook(t)
	series := quarterlyFutures()
	series.Settlement = instrument.Physical
	future := mustInstrument(t, series, "BTCUSDT_261225", time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC), "", "")
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, future, fill(future, "1", order.Buy, "60000", "1", ""))
	if applied, err := b.ApplyFill(future, venueFill(future, order.SettlementFill, "S1", order.Sell, "61000", "1", ""), ""); applied || !errors.Is(err, ErrInvalidFill) {
		t.Errorf("physical settlement = %v, %v; want ErrInvalidFill", applied, err)
	}
	wantHolding(t, b, future.ID, "1", "60000")
	wantCash(t, b, "binance", "USDT", "10000")
}

// TestADLFill: auto-deleveraging closes part of a profitable short at the
// venue's price. The P&L is the position's own trading P&L, not a
// liquidation's; the entry is a forced one; and like every venue-forced fill
// it may only reduce.
func TestADLFill(t *testing.T) {
	b := newBook(t)
	perp := linearPerp()
	deposit(t, b, "binance", "USDT", "10000")
	mustFill(t, b, perp, fill(perp, "1", order.Sell, "60000", "1", ""))
	// The venue deleverages 0.4 of the short at 50000: 0.4 * (60000 - 50000)
	// = 4000 of profit, with no fee.
	mustFill(t, b, perp, venueFill(perp, order.ADLFill, "A1", order.Buy, "50000", "0.4", ""))
	wantHolding(t, b, perp.ID, "-0.6", "60000")
	wantCash(t, b, "binance", "USDT", "14000")
	r, _ := b.Realized(perp.ID)
	wantAmount(t, "trading P&L", r.Trading, "USDT", "4000")
	wantAmount(t, "liquidation P&L", r.Liquidation, "USDT", "0")
	entry, _ := b.Journal().Entry("fill:" + string(perp.ID) + ":A1")
	if entry.Kind != ledger.EntryLiquidation || entry.Refs.ClientOrderID != "" {
		t.Errorf("auto-deleveraging entry = %+v", entry)
	}
	if applied, err := b.ApplyFill(perp, venueFill(perp, order.ADLFill, "A2", order.Buy, "50000", "0.7", ""), ""); applied || !errors.Is(err, ErrInvalidFill) {
		t.Errorf("an auto-deleveraging past the position: %v, %v; want ErrInvalidFill", applied, err)
	}
	wantBooksBalance(t, b)
}
