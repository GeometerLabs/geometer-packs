// From dedun/core/sim/spot_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

const spotID = "binance:spot:BTC-USDT"

// spotExchange builds a Binance exchange with separate spot and derivatives
// wallets.
func spotExchange(t testing.TB, model fill.Model, spotBalances, derivBalances map[money.Asset]decimal.Decimal) *sim.Exchange {
	t.Helper()
	x, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: model,
		Margin: sim.AssumedMargin("binance"), Balances: derivBalances, SpotBalances: spotBalances})
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func amounts(pairs ...string) map[money.Asset]decimal.Decimal {
	m := map[money.Asset]decimal.Decimal{}
	for i := 0; i+1 < len(pairs); i += 2 {
		m[money.Asset(pairs[i])] = d(pairs[i+1])
	}
	return m
}

func spotBar(start int, o, h, l, c string) marketdata.Event {
	return barEvent("binance", spotID, hour(start), time.Hour, o, h, l, c, "1000")
}

// wallet returns "total/available" of one asset in one wallet.
func wallet(t testing.TB, x *sim.Exchange, w sim.Wallet, asset money.Asset) string {
	t.Helper()
	ws, err := x.Wallets()
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range ws {
		if b.Wallet == w && b.Asset == asset {
			return b.Total.String() + "/" + b.Available.String()
		}
	}
	return "none"
}

func TestSpotTradesMoveTwoAssetsAndChargeFeesInTheAssetReceived(t *testing.T) {
	// 10 000 USDT of spot and, in the separate futures wallet, 1 000 USDT.
	x := spotExchange(t, nextBar(t, "0"), amounts("USDT", "10000"), amounts("USDT", "1000"))
	run(t, x, spotBar(0, "65000", "65200", "64900", "65100"))

	// Buy 0.1 BTC at market at 01:00. It is matched against the next bar
	// (01:00-02:00, open 65000) and reported at 02:00. The notional is
	// 0.1 × 65000 = 6500 USDT out; the fee is 0.1% of the BTC received,
	// 0.0001 BTC, so 0.1 − 0.0001 = 0.0999 BTC arrives.
	submit(t, x, hour(1), market("a-buy", spotID, order.Buy, "0.1"))
	events := run(t, x, spotBar(1, "65000", "65800", "64800", "65500"))
	f := onlyFill(t, events)
	if f.Price.String() != "65000" || f.Size.String() != "0.1" || f.Fee.String() != "0.0001 BTC" || f.Liquidity != order.Taker || f.Side != order.Buy {
		t.Fatalf("buy fill = %+v", f)
	}
	if got := wallet(t, x, sim.WalletSpot, "USDT"); got != "3500/3500" {
		t.Errorf("spot USDT = %s", got)
	}
	if got := wallet(t, x, sim.WalletSpot, "BTC"); got != "0.0999/0.0999" {
		t.Errorf("spot BTC = %s", got)
	}
	// The futures wallet is untouched. The venue statement sums the wallets
	// per asset, and lists no spot position.
	if got := wallet(t, x, sim.WalletDerivatives, "USDT"); got != "1000/1000" {
		t.Errorf("derivatives USDT = %s", got)
	}
	if total, _ := balance(t, x, "USDT"); total != "4500" {
		t.Errorf("USDT statement = %s", total)
	}
	if total, _ := balance(t, x, "BTC"); total != "0.0999" {
		t.Errorf("BTC statement = %s", total)
	}
	if ps, _ := x.Positions(); len(ps) != 0 {
		t.Errorf("spot is a balance, not a position: %+v", ps)
	}

	// At 02:00 sell 0.05 BTC at market and rest a sell of 0.0499 at 67000;
	// together they cover the whole 0.0999 BTC, so both are accepted. Both are
	// matched against the bar 02:00-03:00 (open 66000, high 67500).
	submit(t, x, hour(2), market("b-sell", spotID, order.Sell, "0.05"))
	submit(t, x, hour(2), limit("c-rest", spotID, order.Sell, "0.0499", "67000"))
	// Every BTC is spoken for: another sell is refused.
	ack, _ := submit(t, x, hour(2), market("d-over", spotID, order.Sell, "0.00001"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInsufficientBalance {
		t.Fatalf("over-sell ack = %+v", ack)
	}
	events = run(t, x, spotBar(2, "66000", "67500", "65900", "67000"))
	fs := fills(events)
	if len(fs) != 2 {
		t.Fatalf("fills = %s", dump(events))
	}
	// The market sell takes the open 66000: 0.05 × 66000 = 3300 USDT in, fee
	// 0.1% of the USDT received = 3.3 USDT.
	if fs[0].ClientID != "b-sell" || fs[0].Price.String() != "66000" || fs[0].Fee.String() != "3.3 USDT" || fs[0].Side != order.Sell {
		t.Errorf("market sell = %+v", fs[0])
	}
	// The resting sell is traded through (high 67500 > 67000): maker at its
	// limit. 0.0499 × 67000 = 3343.3 USDT in, fee 3.3433 USDT.
	if fs[1].ClientID != "c-rest" || fs[1].Price.String() != "67000" || fs[1].Fee.String() != "3.3433 USDT" || fs[1].Liquidity != order.Maker {
		t.Errorf("resting sell = %+v", fs[1])
	}
	// 3500 + 3300 − 3.3 + 3343.3 − 3.3433 = 10136.6567 USDT; no BTC left.
	if got := wallet(t, x, sim.WalletSpot, "USDT"); got != "10136.6567/10136.6567" {
		t.Errorf("spot USDT = %s", got)
	}
	if got := wallet(t, x, sim.WalletSpot, "BTC"); got != "0/0" {
		t.Errorf("spot BTC = %s", got)
	}
}

func TestSpotOrdersMustBeCoveredByFreeBalance(t *testing.T) {
	x := spotExchange(t, nextBar(t, "0"), amounts("USDT", "10000", "BTC", "0.5"), amounts("USDT", "100000"))
	run(t, x, spotBar(0, "65000", "65200", "64900", "65000"))

	// 100 000 USDT sits in the futures wallet, but spot cannot use it.
	ack, events := submit(t, x, hour(1), market("big-buy", spotID, order.Buy, "1"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInsufficientBalance || len(events) != 0 {
		t.Fatalf("ack %+v events %s", ack, dump(events))
	}
	// A resting buy reserves its notional (0.1 × 60000 = 6000), leaving 4000.
	if ack, _ := submit(t, x, hour(1), limit("rest", spotID, order.Buy, "0.1", "60000")); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	if got := wallet(t, x, sim.WalletSpot, "USDT"); got != "10000/4000" {
		t.Errorf("spot USDT = %s", got)
	}
	if ack, _ := submit(t, x, hour(1), limit("too-much", spotID, order.Buy, "0.1", "50000")); ack.Status != order.Rejected {
		t.Errorf("5000 does not fit in the 4000 left: %+v", ack)
	}
	if ack, _ := submit(t, x, hour(1), limit("fits", spotID, order.Buy, "0.07", "50000")); ack.Status != order.Open {
		t.Errorf("3500 fits: %+v", ack)
	}
	// Reduce-only has no meaning for spot.
	ro := market("ro", spotID, order.Sell, "0.1")
	ro.ReduceOnly = true
	if ack, _ := submit(t, x, hour(1), ro); ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInvalidRequest {
		t.Errorf("reduce-only ack = %+v", ack)
	}
	// Cancelling releases the reservation.
	if ack, _, _ := x.Cancel(hour(1), spotID, "rest"); ack.Status != order.Canceled {
		t.Fatal("cancel failed")
	}
	if got := wallet(t, x, sim.WalletSpot, "USDT"); got != "10000/6500" {
		t.Errorf("after the cancel: spot USDT = %s", got)
	}
}

func TestSpotExecutionIsCutToWhatTheWalletCanPayFor(t *testing.T) {
	// 6510.5 USDT covers 0.1 BTC at the last price 65100 (6510), so the order
	// is accepted, but the next bar opens at 66000: 0.1 BTC would cost 6600.
	x := spotExchange(t, nextBar(t, "0"), amounts("USDT", "6510.5"), nil)
	run(t, x, spotBar(0, "65000", "65200", "64900", "65100"))
	if ack, _ := submit(t, x, hour(1), market("m", spotID, order.Buy, "0.1")); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
	events := run(t, x, spotBar(1, "66000", "66100", "65900", "66000"))
	f := onlyFill(t, events)
	// 6510.5 ÷ 66000 = 0.0986439..., cut down to the lot step 0.00001:
	// 0.09864 BTC costs 6510.24 USDT and 0.1% of the BTC is 0.00009864.
	if f.Size.String() != "0.09864" || f.Fee.String() != "0.00009864 BTC" {
		t.Fatalf("fill = %+v", f)
	}
	u := updates(events)
	if last := u[len(u)-1]; last.Status != order.Canceled || sim.ReasonOf(last.Reason) != sim.ReasonInsufficientBalance {
		t.Errorf("the rest should be cancelled: %+v", last)
	}
	if got := wallet(t, x, sim.WalletSpot, "USDT"); got != "0.26/0.26" {
		t.Errorf("spot USDT = %s", got)
	}
}

func TestTransfersMoveFundsBetweenWallets(t *testing.T) {
	x := spotExchange(t, nextBar(t, "0"), amounts("USDT", "10000"), amounts("USDT", "1000"))
	run(t, x, spotBar(0, "65000", "65200", "64900", "65000"))

	events, err := x.Transfer(hour(1), "t1", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("2500"))
	if err != nil {
		t.Fatal(err)
	}
	cf := cashFlows(events)
	if len(cf) != 2 || cf[0].CashFlow.ID != "transfer:t1:out" || cf[0].CashFlow.Amount.String() != "-2500 USDT" ||
		cf[1].CashFlow.ID != "transfer:t1:in" || cf[1].CashFlow.Amount.String() != "2500 USDT" || cf[0].CashFlow.Kind != "transfer" {
		t.Fatalf("events = %s", dump(events))
	}
	if wallet(t, x, sim.WalletSpot, "USDT") != "7500/7500" || wallet(t, x, sim.WalletDerivatives, "USDT") != "3500/3500" {
		t.Errorf("spot %s, derivatives %s", wallet(t, x, sim.WalletSpot, "USDT"), wallet(t, x, sim.WalletDerivatives, "USDT"))
	}
	// The statement per asset does not change: the money stayed in the account.
	if total, _ := balance(t, x, "USDT"); total != "11000" {
		t.Errorf("USDT statement = %s", total)
	}
	// Repeating the ID does nothing; reusing it for another amount is an error.
	if events, err := x.Transfer(hour(1), "t1", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("2500")); err != nil || len(events) != 0 {
		t.Errorf("repeat: %s, %v", dump(events), err)
	}
	if _, err := x.Transfer(hour(1), "t1", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("1")); !errors.Is(err, sim.ErrInvalidTransfer) {
		t.Errorf("conflicting reuse: %v", err)
	}
	// More than is free is refused, as is moving funds an open order reserves.
	if _, err := x.Transfer(hour(1), "t2", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("7501")); !errors.Is(err, sim.ErrInsufficientBalance) {
		t.Errorf("over-transfer: %v", err)
	}
	submit(t, x, hour(1), limit("rest", spotID, order.Buy, "0.1", "60000")) // reserves 6000
	if _, err := x.Transfer(hour(1), "t3", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("1501")); !errors.Is(err, sim.ErrInsufficientBalance) {
		t.Errorf("reserved funds moved: %v", err)
	}
	if _, err := x.Transfer(hour(1), "t4", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("1500")); err != nil {
		t.Errorf("the free 1500 can move: %v", err)
	}
	for name, bad := range map[string]func() error{
		"same wallet": func() error {
			_, err := x.Transfer(hour(1), "t5", sim.WalletSpot, sim.WalletSpot, "USDT", d("1"))
			return err
		},
		"no amount": func() error {
			_, err := x.Transfer(hour(1), "t6", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("0"))
			return err
		},
		"finer than 8": func() error {
			_, err := x.Transfer(hour(1), "t7", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("0.000000001"))
			return err
		},
		"no id": func() error {
			_, err := x.Transfer(hour(1), "", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("1"))
			return err
		},
		"unknown asset": func() error {
			_, err := x.Transfer(hour(1), "t8", sim.WalletSpot, sim.WalletDerivatives, "DOGE", d("1"))
			return err
		},
	} {
		if err := bad(); !errors.Is(err, sim.ErrInvalidTransfer) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDerivativeMarginIgnoresTheSpotWallet(t *testing.T) {
	// 100 000 USDT of spot cannot back a futures order from a 100 USDT wallet.
	x := spotExchange(t, nextBar(t, "0"), amounts("USDT", "100000"), amounts("USDT", "100"))
	run(t, x, hourBar("binance", perpID, 0, "65000"))
	ack, _ := submit(t, x, hour(1), market("perp", perpID, order.Buy, "0.1"))
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonInsufficientMargin {
		t.Fatalf("ack = %+v", ack)
	}
	// After a transfer it fits (a new client ID: the refused one is remembered).
	if _, err := x.Transfer(hour(1), "fund", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("1000")); err != nil {
		t.Fatal(err)
	}
	if ack, _ := submit(t, x, hour(1), market("perp-2", perpID, order.Buy, "0.1")); ack.Status != order.Open {
		t.Fatalf("ack = %+v", ack)
	}
}

func TestSharedWalletPutsSpotAndDerivativesInOneAccount(t *testing.T) {
	x, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: nextBar(t, "0"),
		Margin: sim.AssumedMargin("binance"), Balances: amounts("USDT", "10000"), SharedWallet: true})
	if err != nil {
		t.Fatal(err)
	}
	run(t, x, spotBar(0, "65000", "65200", "64900", "65000"), hourBar("binance", perpID, 0, "65000"))
	submit(t, x, hour(1), market("spot", spotID, order.Buy, "0.1"))
	run(t, x, spotBar(1, "65000", "65000", "65000", "65000"), hourBar("binance", perpID, 1, "65000"))
	// The spot buy came out of the one USDT balance, which the futures
	// margin shares: 10000 − 6500 = 3500, and BTC is the 0.0999 received.
	if wallet(t, x, sim.WalletDerivatives, "USDT") != "3500/3500" || wallet(t, x, sim.WalletDerivatives, "BTC") != "0.0999/0.0999" {
		t.Errorf("USDT %s, BTC %s", wallet(t, x, sim.WalletDerivatives, "USDT"), wallet(t, x, sim.WalletDerivatives, "BTC"))
	}
	if wallet(t, x, sim.WalletSpot, "USDT") != "none" {
		t.Error("there is no separate spot wallet")
	}
	// A futures order sees only the 3500 left: 0.1 BTC needs 653 of margin and
	// fees, 0.6 needs 3918.
	if ack, _ := submit(t, x, hour(2), market("perp-ok", perpID, order.Buy, "0.1")); ack.Status != order.Open {
		t.Errorf("ack = %+v", ack)
	}
	if ack, _ := submit(t, x, hour(2), market("perp-big", perpID, order.Buy, "0.6")); sim.ReasonOf(ack.Reason) != sim.ReasonInsufficientMargin {
		t.Errorf("ack = %+v", ack)
	}
	if _, err := x.Transfer(hour(2), "x", sim.WalletSpot, sim.WalletDerivatives, "USDT", d("1")); !errors.Is(err, sim.ErrInvalidTransfer) {
		t.Errorf("a shared wallet has nowhere to transfer to: %v", err)
	}
	if _, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: nextBar(t, "0"),
		Margin: sim.AssumedMargin("binance"), SpotBalances: amounts("USDT", "1"), SharedWallet: true}); !errors.Is(err, sim.ErrInvalidConfig) {
		t.Errorf("spot balances with a shared wallet: %v", err)
	}
}

func TestSpotWithAtTouch(t *testing.T) {
	x := spotExchange(t, atTouch(t, "4", "100"), amounts("USDT", "200000"), nil)
	run(t, x, quoteEvent("binance", spotID, sec(0), "65000", "3", "65000.01", "2"))
	// Buy 2.5: the displayed 2 at the ask 65000.01, then 0.5 at the slipped
	// price: participation 0.5 ÷ 2 = 0.25, √ = 0.5, 4 + 50 = 54 bps,
	// 65000.01 × 1.0054 = 65351.010054, rounded up to the 0.01 tick: 65351.02.
	_, events := submit(t, x, sec(0), market("m", spotID, order.Buy, "2.5"))
	fs := fills(events)
	if len(fs) != 2 || fs[0].Price.String() != "65000.01" || fs[0].Size.String() != "2" ||
		fs[1].Price.String() != "65351.02" || fs[1].Size.String() != "0.5" {
		t.Fatalf("fills = %s", dump(events))
	}
	// Fees are 0.1% of the BTC received: 0.002 and 0.0005.
	if fs[0].Fee.String() != "0.002 BTC" || fs[1].Fee.String() != "0.0005 BTC" {
		t.Errorf("fees %s, %s", fs[0].Fee, fs[1].Fee)
	}
	// BTC 2.5 − 0.0025 = 2.4975; USDT 200000 − 130000.02 − 32675.51 = 37324.47.
	if wallet(t, x, sim.WalletSpot, "BTC") != "2.4975/2.4975" || wallet(t, x, sim.WalletSpot, "USDT") != "37324.47/37324.47" {
		t.Errorf("BTC %s, USDT %s", wallet(t, x, sim.WalletSpot, "BTC"), wallet(t, x, sim.WalletSpot, "USDT"))
	}
	// A resting sell fills at its limit, as maker, when a trade prints through.
	submit(t, x, sec(0), limit("sell", spotID, order.Sell, "1", "65400"))
	f := onlyFill(t, run(t, x, tradeEvent("binance", spotID, sec(1), "65400.01", "5", "buy")))
	// 65400 USDT in, fee 0.1% = 65.4 USDT.
	if f.Price.String() != "65400" || f.Fee.String() != "65.4 USDT" || f.Liquidity != order.Maker {
		t.Errorf("fill = %+v", f)
	}
	if wallet(t, x, sim.WalletSpot, "USDT") != "102659.07/102659.07" { // 37324.47 + 65400 − 65.4
		t.Errorf("USDT %s", wallet(t, x, sim.WalletSpot, "USDT"))
	}
}

func TestSpotWithBookWalk(t *testing.T) {
	x := spotExchange(t, bookWalk(t, "4", "100"), amounts("USDT", "400000"), nil)
	run(t, x, bookEvent("binance", spotID, sec(0), levels("65000", "3"), levels("65000.01", "2", "65000.02", "4")))
	// Buy 5 walks 2 at 65000.01 and 3 at 65000.02.
	_, events := submit(t, x, sec(0), market("m", spotID, order.Buy, "5"))
	fs := fills(events)
	if len(fs) != 2 || fs[0].Price.String() != "65000.01" || fs[1].Price.String() != "65000.02" || fs[1].Size.String() != "3" {
		t.Fatalf("fills = %s", dump(events))
	}
	// 130000.02 + 195000.06 = 325000.08 USDT; fees 0.002 + 0.003 BTC.
	if wallet(t, x, sim.WalletSpot, "USDT") != "74999.92/74999.92" || wallet(t, x, sim.WalletSpot, "BTC") != "4.995/4.995" {
		t.Errorf("USDT %s, BTC %s", wallet(t, x, sim.WalletSpot, "USDT"), wallet(t, x, sim.WalletSpot, "BTC"))
	}
	// A sell queues behind the 3 displayed at... no bid at 65000.5: it rests
	// alone and fills when a trade prints through.
	submit(t, x, sec(0), limit("sell", spotID, order.Sell, "1", "65000.50"))
	f := onlyFill(t, run(t, x, tradeEvent("binance", spotID, sec(1), "65000.51", "0.1", "buy")))
	if f.Price.String() != "65000.5" || f.Size.String() != "1" || f.Liquidity != order.Maker {
		t.Errorf("fill = %+v", f)
	}
}
