// From dedun/core/portfolio/instruments_test.go, 5 Dec 2026; changes: module path renamed; removed TestFundingOnInversePerp.

package portfolio

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/ledger"
	"github.com/GeometerLabs/markets/core/order"
)

// TestSpotCashMovements: buying 0.1 BTC at 60000 USDT with the fee taken from
// the BTC received, then selling it all with the fee taken from the USDT
// received, as Binance spot does.
func TestSpotCashMovements(t *testing.T) {
	b := newBook(t)
	spot := spotBTCUSDT()
	deposit(t, b, "binance", "USDT", "10000")

	// Buy 0.1 at 60000: USDT -6000, BTC +0.1 less the 0.0001 BTC fee = 0.0999.
	// The position follows the wallet: 0.0999, entered at the fill price.
	mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.1", "0.0001 BTC"))
	wantCash(t, b, "binance", "USDT", "4000")
	wantCash(t, b, "binance", "BTC", "0.0999")
	wantHolding(t, b, spot.ID, "0.0999", "60000")
	fees := b.Fees("binance")
	if len(fees) != 1 {
		t.Fatalf("fees = %v", fees)
	}
	wantAmount(t, "fee", fees[0], "BTC", "0.0001")
	// inventory: BTC -0.1 (gross traded), USDT +6000 (cost basis).
	inv := ledger.InventoryAccount("binance", spot.ID)
	wantAmount(t, "inventory BTC", b.Journal().Balance(inv, "BTC"), "BTC", "-0.1")
	wantAmount(t, "inventory USDT", b.Journal().Balance(inv, "USDT"), "USDT", "6000")
	// Unrealised on the holding at 65000: 0.0999 * 5000 = 499.5.
	if u, err := b.Unrealised(spot.ID, d("65000")); err != nil {
		t.Fatal(err)
	} else {
		wantAmount(t, "unrealised", u, "USDT", "499.5")
	}

	// Sell 0.0999 at 65000: USDT +6493.5, BTC -0.0999; fee 0.1% of 6493.5 =
	// 6.4935 USDT. Realised 0.0999 * (65000 - 60000) = 499.5.
	mustFill(t, b, spot, fill(spot, "2", order.Sell, "65000", "0.0999", "6.4935 USDT"))
	wantCash(t, b, "binance", "BTC", "0")
	wantCash(t, b, "binance", "USDT", "10487.0065") // 4000 + 6493.5 - 6.4935
	wantHolding(t, b, spot.ID, "0", "0")
	r, _ := b.Realized(spot.ID)
	wantAmount(t, "realised", r.Trading, "USDT", "499.5")
	// The USDT cost basis is released except the 6 USDT paid for the fee's
	// 0.0001 BTC at the entry price, which the BTC left in inventory mirrors.
	wantAmount(t, "inventory BTC", b.Journal().Balance(inv, "BTC"), "BTC", "-0.0001")
	wantAmount(t, "inventory USDT", b.Journal().Balance(inv, "USDT"), "USDT", "6")
	// Round trip economics: realised 499.5 less fees (0.0001 BTC at 60000 = 6,
	// plus 6.4935) = 487.0065, and the wallet agrees.
	eq, err := b.Equity("USDT", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity", eq, "USDT", "10487.0065")
	wantBooksBalance(t, b)
}

func TestSpotFeeInQuoteLeavesPositionGross(t *testing.T) {
	b := newBook(t)
	spot := spotBTCUSDT()
	deposit(t, b, "binance", "USDT", "10000")
	// A fee charged in USDT (or in BNB) is not taken from the BTC received.
	mustFill(t, b, spot, fill(spot, "1", order.Buy, "60000", "0.1", "6 USDT"))
	wantHolding(t, b, spot.ID, "0.1", "60000")
	wantCash(t, b, "binance", "BTC", "0.1")
	wantCash(t, b, "binance", "USDT", "3994")
	mustFill(t, b, spot, fill(spot, "2", order.Buy, "62000", "0.1", "0.00001 BNB"))
	wantHolding(t, b, spot.ID, "0.2", "61000") // VWAP of the two buys
	wantCash(t, b, "binance", "BNB", "-0.00001")
	// Sell 0.15 at 63000: 0.15 * (63000 - 61000) = 300; position 0.05 stays.
	mustFill(t, b, spot, fill(spot, "3", order.Sell, "63000", "0.15", ""))
	wantHolding(t, b, spot.ID, "0.05", "61000")
	r, _ := b.Realized(spot.ID)
	wantAmount(t, "realised", r.Total(), "USDT", "300")
	wantBooksBalance(t, b)
}

// TestInverseOptionLifecycle: Deribit BTC call, strike 73000, premium and
// settlement in BTC.
func TestInverseOptionLifecycle(t *testing.T) {
	b := newBook(t)
	call := btcCall73000(t)
	deposit(t, b, "deribit", "BTC", "1")
	inv := ledger.InventoryAccount("deribit", call.ID)

	// Buy 1.0 at 0.05 BTC: premium 1 * 0.05 = 0.05 BTC paid at trade time,
	// fee 0.0003 BTC.
	mustFill(t, b, call, fill(call, "1", order.Buy, "0.05", "1", "0.0003 BTC"))
	wantCash(t, b, "deribit", "BTC", "0.9497")
	wantHolding(t, b, call.ID, "1", "0.05")
	wantAmount(t, "inventory", b.Journal().Balance(inv, "BTC"), "BTC", "0.05")
	// Marked at the price paid, equity falls by exactly the fee: the premium
	// left cash but the option is worth it. 0.9497 + 1 * 0.05 = 0.9997.
	eq, err := b.Equity("BTC", nil, func(id instrument.ID) (decimal.Decimal, bool) { return d("0.05"), id == call.ID })
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity at the premium paid", eq, "BTC", "0.9997")

	// Sell 0.4 at 0.07: proceeds 0.4 * 0.07 = 0.028, P&L 0.4 * (0.07 - 0.05) =
	// 0.008, fee 0.0002. Cash 0.9497 + 0.028 - 0.0002 = 0.9775. Cost basis
	// released 0.028 - 0.008 = 0.02 of 0.05, leaving 0.03.
	mustFill(t, b, call, fill(call, "2", order.Sell, "0.07", "0.4", "0.0002 BTC"))
	wantCash(t, b, "deribit", "BTC", "0.9775")
	wantHolding(t, b, call.ID, "0.6", "0.05")
	wantAmount(t, "inventory", b.Journal().Balance(inv, "BTC"), "BTC", "0.03")
	r, _ := b.Realized(call.ID)
	wantAmount(t, "trading P&L", r.Trading, "BTC", "0.008")
	// Equity at a premium of 0.06: cash 0.9775 + 0.6 * 0.06 = 1.0135, which is
	// deposit 1 + realised 0.008 + unrealised 0.6 * (0.06 - 0.05) = 0.006 - fees 0.0005.
	marks := func(id instrument.ID) (decimal.Decimal, bool) { return d("0.06"), id == call.ID }
	eq, err = b.Equity("BTC", nil, marks)
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity", eq, "BTC", "1.0135")
	if u, err := b.Unrealised(call.ID, d("0.06")); err != nil {
		t.Fatal(err)
	} else {
		wantAmount(t, "unrealised", u, "BTC", "0.006")
	}

	// Expiry in the money: the underlying settles at 75000, so the remaining
	// 0.6 pay 0.6 * (75000 - 73000) / 75000 = 0.016 BTC. The premium cost of
	// 0.6 was 0.03, so the settlement P&L is -0.014 and inventory is empty.
	mustFill(t, b, call, venueFill(call, order.ExerciseFill, "X1", order.Sell, "75000", "0.6", ""))
	wantHolding(t, b, call.ID, "0", "0")
	wantCash(t, b, "deribit", "BTC", "0.9935")
	wantAmount(t, "inventory", b.Journal().Balance(inv, "BTC"), "BTC", "0")
	r, _ = b.Realized(call.ID)
	wantAmount(t, "settlement P&L", r.Settlement, "BTC", "-0.014")
	wantAmount(t, "total realised", r.Total(), "BTC", "-0.006")
	// Cash = deposit 1 + total realised -0.006 - fees 0.0005.
	entry, _ := b.Journal().Entry("fill:" + string(call.ID) + ":X1")
	if entry.Kind != ledger.EntryExercise {
		t.Errorf("entry kind = %s", entry.Kind)
	}
	wantBooksBalance(t, b)
}

func TestOptionExpiringWorthless(t *testing.T) {
	b := newBook(t)
	call := btcCall73000(t)
	deposit(t, b, "deribit", "BTC", "1")
	mustFill(t, b, call, fill(call, "1", order.Buy, "0.05", "0.6", ""))
	wantCash(t, b, "deribit", "BTC", "0.97") // premium 0.6 * 0.05 = 0.03
	// Settles at 70000, below the strike: payoff 0, the 0.03 cost basis is lost
	// and no cash moves. Spec.PnL could not express this: it rejects a zero
	// exit price.
	mustFill(t, b, call, venueFill(call, order.SettlementFill, "X1", order.Sell, "70000", "0.6", ""))
	wantHolding(t, b, call.ID, "0", "0")
	wantCash(t, b, "deribit", "BTC", "0.97")
	r, _ := b.Realized(call.ID)
	wantAmount(t, "settlement P&L", r.Settlement, "BTC", "-0.03")
	wantAmount(t, "inventory", b.Journal().Balance(ledger.InventoryAccount("deribit", call.ID), "BTC"), "BTC", "0")
	wantBooksBalance(t, b)
}

func TestShortOptionPositions(t *testing.T) {
	b := newBook(t)
	put := btcPut60000(t)
	deposit(t, b, "deribit", "BTC", "1")
	// Sell 1.0 put at 0.02: premium 0.02 received, fee 0.0003.
	mustFill(t, b, put, fill(put, "1", order.Sell, "0.02", "1", "0.0003 BTC"))
	wantCash(t, b, "deribit", "BTC", "1.0197")
	wantHolding(t, b, put.ID, "-1", "0.02")
	wantAmount(t, "inventory", b.Journal().Balance(ledger.InventoryAccount("deribit", put.ID), "BTC"), "BTC", "-0.02")
	// A short option is a liability: marked at 0.03 it is worth -0.03, so
	// equity = 1.0197 - 0.03 = 0.9897.
	eq, err := b.Equity("BTC", nil, func(id instrument.ID) (decimal.Decimal, bool) { return d("0.03"), true })
	if err != nil {
		t.Fatal(err)
	}
	wantAmount(t, "equity", eq, "BTC", "0.9897")

	// Buy back 0.5 at 0.01: pays 0.005, P&L = -0.5 * (0.01 - 0.02) = +0.005.
	mustFill(t, b, put, fill(put, "2", order.Buy, "0.01", "0.5", ""))
	wantCash(t, b, "deribit", "BTC", "1.0147")
	wantHolding(t, b, put.ID, "-0.5", "0.02")
	// The remaining 0.5 short expires in the money at 50000. The long's payoff
	// is 0.5 * (60000 - 50000) / 50000 = 0.1; the short pays it:
	// -0.1 BTC. The premium received was 0.5 * 0.02 = 0.01, so P&L = -0.1 + 0.01.
	mustFill(t, b, put, venueFill(put, order.ExerciseFill, "X1", order.Buy, "50000", "0.5", ""))
	wantHolding(t, b, put.ID, "0", "0")
	wantCash(t, b, "deribit", "BTC", "0.9147")
	r, _ := b.Realized(put.ID)
	wantAmount(t, "trading P&L", r.Trading, "BTC", "0.005")
	wantAmount(t, "settlement P&L", r.Settlement, "BTC", "-0.09")
	wantAmount(t, "inventory", b.Journal().Balance(ledger.InventoryAccount("deribit", put.ID), "BTC"), "BTC", "0")
	// Cash = deposit 1 + realised (0.005 - 0.09) - fee 0.0003.
	wantBooksBalance(t, b)

	// A short that expires out of the money keeps its premium: sell 1 at 0.02,
	// the underlying settles at 65000 above the 60000 put strike.
	mustFill(t, b, put, fill(put, "3", order.Sell, "0.02", "1", ""))
	mustFill(t, b, put, venueFill(put, order.SettlementFill, "X2", order.Buy, "65000", "1", ""))
	r, _ = b.Realized(put.ID)
	wantAmount(t, "settlement P&L", r.Settlement, "BTC", "-0.07") // -0.09 + 0.02
	wantBooksBalance(t, b)

	// Exercise fills that would open or flip are refused.
	if _, err := b.ApplyFill(put, venueFill(put, order.ExerciseFill, "X3", order.Buy, "65000", "1", ""), ""); !errors.Is(err, ErrInvalidFill) {
		t.Errorf("exercising nothing: %v", err)
	}
}

func TestLinearOptionExpiry(t *testing.T) {
	b := newBook(t)
	call := mustInstrument(t, linearOptions(), "BTC-261014-72500-C", expiry, "72500", "call")
	deposit(t, b, "binance", "USDT", "1000")
	// Buy 0.1 at 500 USDT: premium 0.1 * 500 = 50 USDT.
	mustFill(t, b, call, fill(call, "1", order.Buy, "500", "0.1", ""))
	wantCash(t, b, "binance", "USDT", "950")
	// Settles at 74000: payoff 0.1 * (74000 - 72500) = 150, P&L 150 - 50 = 100.
	mustFill(t, b, call, venueFill(call, order.ExerciseFill, "X1", order.Sell, "74000", "0.1", ""))
	wantCash(t, b, "binance", "USDT", "1100")
	r, _ := b.Realized(call.ID)
	wantAmount(t, "settlement P&L", r.Settlement, "USDT", "100")
	wantBooksBalance(t, b)
}

// TestOptionFlip: selling more than the long held closes it and opens a
// short, with the premium of the whole fill moving once.
func TestOptionFlip(t *testing.T) {
	b := newBook(t)
	call := btcCall73000(t)
	deposit(t, b, "deribit", "BTC", "1")
	mustFill(t, b, call, fill(call, "1", order.Buy, "0.05", "1", ""))
	// Sell 1.5 at 0.06: receives 1.5 * 0.06 = 0.09. Closes the long 1.0:
	// P&L 1 * (0.06 - 0.05) = 0.01. Opens a short 0.5 at 0.06.
	mustFill(t, b, call, fill(call, "2", order.Sell, "0.06", "1.5", ""))
	wantHolding(t, b, call.ID, "-0.5", "0.06")
	wantCash(t, b, "deribit", "BTC", "1.04") // 1 - 0.05 + 0.09
	r, _ := b.Realized(call.ID)
	wantAmount(t, "P&L", r.Trading, "BTC", "0.01")
	// Inventory = cost basis of the open short: -0.5 * 0.06 = -0.03.
	wantAmount(t, "inventory", b.Journal().Balance(ledger.InventoryAccount("deribit", call.ID), "BTC"), "BTC", "-0.03")
	wantBooksBalance(t, b)
}
