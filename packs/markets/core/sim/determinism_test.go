// From dedun/core/sim/determinism_test.go, 5 Dec 2026; changes: module path renamed; removed funding events from determinism scripts.

package sim_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// transcript records everything an exchange returned, as JSON, and checks
// that the venue's own timestamps never go backwards.
type transcript struct {
	t    testing.TB
	buf  bytes.Buffer
	all  []order.Event
	last time.Time

	balances  []account.Balance
	positions []account.Position
	stats     struct{ fills, spotFills, liquidations, funding, cancels, exercises, settlements, transfers int }
}

func (r *transcript) record(label string, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		r.t.Fatal(err)
	}
	fmt.Fprintf(&r.buf, "%s %s\n", label, data)
}

func (r *transcript) events(label string, events []order.Event, err error) {
	if err != nil {
		r.record(label+" error", err.Error())
		return
	}
	for _, e := range events {
		var at time.Time
		switch {
		case e.Fill != nil:
			at = e.Fill.Exchange
			r.stats.fills++
			if e.Fill.Instrument == spotID {
				r.stats.spotFills++
			}
			switch e.Fill.Kind {
			case order.LiquidationFill:
				r.stats.liquidations++
			case order.ExerciseFill:
				r.stats.exercises++
			case order.SettlementFill:
				r.stats.settlements++
			}
		case e.CashFlow != nil:
			at = e.CashFlow.Exchange
			switch e.CashFlow.Kind {
			case "funding":
				r.stats.funding++
			case "transfer":
				r.stats.transfers++
			}
		case e.Update != nil:
			at = e.Update.Exchange
			if e.Update.Status == order.Canceled {
				r.stats.cancels++
			}
		}
		if at.Before(r.last) {
			r.t.Fatalf("%s: event stamped %s after one stamped %s", label, at, r.last)
		}
		r.last = at
		r.all = append(r.all, e)
		r.record(label, e)
	}
}

func (r *transcript) final(x *sim.Exchange) {
	balances, err := x.Balances()
	if err != nil {
		r.t.Fatal(err)
	}
	positions, err := x.Positions()
	if err != nil {
		r.t.Fatal(err)
	}
	r.balances, r.positions = balances, positions
	wallets, err := x.Wallets()
	if err != nil {
		r.t.Fatal(err)
	}
	r.record("wallets", wallets)
	r.record("balances", balances)
	r.record("positions", positions)
	r.record("open", x.OpenOrders())
	r.record("shortfalls", x.Shortfalls())
}

func modelByName(t testing.TB, name string) fill.Model {
	switch name {
	case "next_bar":
		return nextBar(t, "1")
	case "at_touch":
		return atTouch(t, "1", "20")
	}
	return bookWalk(t, "1", "20")
}

// binanceScript replays 120 hours of the USDT and BTC-margined perpetuals
// with every kind of market event, random orders and cancels, periodic
// funding and (on a thin account) liquidations.
func binanceScript(t testing.TB, model string, seed uint64) *transcript {
	rng := rand.New(rand.NewPCG(seed, 99))
	perp, coin, spot := binancePerp(t), binanceCoinM(t), binanceSpot(t)
	x, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: modelByName(t, model),
		Latency: sim.Latency{Submit: 250 * time.Millisecond, Report: 40 * time.Millisecond}, Margin: sim.AssumedMargin("binance"),
		Balances:     map[money.Asset]decimal.Decimal{"USDT": d("4000"), "BTC": d("0.08")},
		SpotBalances: map[money.Asset]decimal.Decimal{"USDT": d("6000"), "BTC": d("0.4")}})
	if err != nil {
		t.Fatal(err)
	}
	rec := &transcript{t: t}
	rec.all = append(rec.all, x.OpeningBalances(t0)...)
	price := map[instrument.ID]float64{perp.ID: 65000, coin.ID: 65000, spot.ID: 65000}
	px := func(p float64) string { return fmt.Sprintf("%.1f", float64(int64(p*10+0.5))/10) }
	feed := func(e marketdata.Event) {
		events, err := x.OnMarket(e)
		rec.events(string(e.Kind), events, err)
	}
	live := []order.ClientID{}
	for h := 0; h < 120; h++ {
		at := hour(h + 1)
		for _, spec := range []instrument.Spec{perp, coin, spot} {
			open := price[spec.ID]
			closing := open * (1 + (rng.Float64()-0.5)*0.05)
			hi, lo := max(open, closing)*1.002, min(open, closing)*0.998
			price[spec.ID] = closing
			// Replay order within an instant: book, trade, quote, mark, bar.
			feed(bookEvent("binance", spec.ID, at,
				levels(px(closing-0.1), "4", px(closing-0.2), "6", px(closing-0.3), "9"),
				levels(px(closing+0.1), "3", px(closing+0.2), "5", px(closing+0.3), "8")))
			feed(tradeEvent("binance", spec.ID, at, px(closing-0.1+rng.Float64()*0.2), "2", marketdata.Aggressor([]string{"buy", "sell", ""}[rng.IntN(3)])))
			feed(quoteEvent("binance", spec.ID, at, px(closing-0.1), "4", px(closing+0.1), "3"))
			if spec.ID != spot.ID {
				feed(markEvent("binance", spec.ID, at, px(closing)))
			}
			feed(barEvent("binance", spec.ID, hour(h), time.Hour, px(open), px(hi), px(lo), px(closing), "300"))
		}
		if h%24 == 5 {
			// Move collateral between the wallets and back.
			events, err := x.Transfer(at, fmt.Sprintf("t%d", h), sim.WalletSpot, sim.WalletDerivatives, "USDT", d("150"))
			rec.events("transfer", events, err)
			events, err = x.Transfer(at, fmt.Sprintf("u%d", h), sim.WalletDerivatives, sim.WalletSpot, "USDT", d("40"))
			rec.events("transfer", events, err)
		}
		for _, spec := range []instrument.Spec{perp, coin, spot} {
			if rng.Float64() < 0.5 {
				continue
			}
			id := fmt.Sprintf("s%d-%d", h, len(live))
			side := order.Buy
			if rng.IntN(2) == 0 {
				side = order.Sell
			}
			size := fmt.Sprintf("%d", 1+rng.IntN(30))
			switch spec.ID {
			case perp.ID:
				size = fmt.Sprintf("%.3f", float64(1+rng.IntN(200))/1000)
			case spot.ID:
				size = fmt.Sprintf("%.5f", float64(100+rng.IntN(5000))/100000)
			}
			var req order.Request
			if rng.Float64() < 0.45 {
				req = market(id, spec.ID, side, size)
			} else {
				req = limit(id, spec.ID, side, size, px(price[spec.ID]*(1+(rng.Float64()-0.5)*0.004)))
			}
			req.ReduceOnly = spec.ID != spot.ID && rng.Float64() < 0.1
			ack, events, err := x.Submit(at, req)
			rec.record("ack", ack)
			rec.events("submit", events, err)
			live = append(live, req.ClientID)
		}
		if rng.Float64() < 0.25 && len(live) > 0 {
			victim := live[rng.IntN(len(live))]
			for _, spec := range []instrument.Spec{perp, coin, spot} {
				ack, events, err := x.Cancel(at, spec.ID, victim)
				rec.record("cancel ack", ack)
				rec.events("cancel", events, err)
			}
		}
		if rng.Float64() < 0.05 {
			events, err := x.CancelAll(at, "")
			rec.events("cancel all", events, err)
		}
	}
	events, err := x.Advance(hour(130))
	rec.events("advance", events, err)
	rec.final(x)
	return rec
}

// deribitScript replays two days of the inverse perpetual (continuous
// funding) and a call option that expires on the second day.
func deribitScript(t testing.TB, model string, seed uint64) *transcript {
	rng := rand.New(rand.NewPCG(seed, 7))
	opt := deribitOption(t, instrument.Call, "60000")
	x := exchange(t, deribitRules(t, opt), "deribit", modelByName(t, model), sim.Latency{Submit: 100 * time.Millisecond},
		map[money.Asset]decimal.Decimal{"BTC": d("0.5")})
	rec := &transcript{t: t}
	rec.all = append(rec.all, x.OpeningBalances(t0)...)
	price := 65000.0
	px := func(p float64) string { return fmt.Sprintf("%.1f", float64(int64(p*2+0.5))/2) }
	feed := func(e marketdata.Event) {
		events, err := x.OnMarket(e)
		rec.events(string(e.Kind), events, err)
	}
	for h := 0; h < 34; h++ { // 00:00 on day one through 10:00 on day two
		at := hour(h + 1)
		open := price
		price *= 1 + (rng.Float64()-0.5)*0.02
		feed(bookEvent("deribit", deribitPerpID, at, levels(px(price-0.5), "40000", px(price-1), "60000"), levels(px(price+0.5), "40000", px(price+1), "60000")))
		feed(quoteEvent("deribit", deribitPerpID, at, px(price-0.5), "40000", px(price+0.5), "40000"))
		feed(indexEvent("deribit", "btc_usd", at, px(price)))
		feed(markEvent("deribit", deribitPerpID, at, px(price)))
		feed(optionTicker("deribit", opt.ID, at, "0.0495", "0.0505", "0.05", px(price)))
		feed(quoteEvent("deribit", opt.ID, at, "0.0495", "100", "0.0505", "100"))
		feed(bookEvent("deribit", opt.ID, at, levels("0.0495", "50", "0.049", "80"), levels("0.0505", "50", "0.051", "80")))
		feed(barEvent("deribit", opt.ID, hour(h), time.Hour, "0.05", "0.0505", "0.0495", "0.05", "100"))
		feed(barEvent("deribit", deribitPerpID, hour(h), time.Hour, px(open), px(max(open, price)), px(min(open, price)), px(price), "100000"))
		id := fmt.Sprintf("d%d", h)
		var req order.Request
		switch rng.IntN(4) {
		case 0:
			req = market(id, deribitPerpID, order.Buy, fmt.Sprintf("%d", 10*(1+rng.IntN(500))))
		case 1:
			req = market(id, deribitPerpID, order.Sell, fmt.Sprintf("%d", 10*(1+rng.IntN(500))))
		case 2:
			req = market(id, opt.ID, order.Buy, "0.5")
		default:
			continue
		}
		ack, events, err := x.Submit(at, req)
		rec.record("ack", ack)
		rec.events("submit", events, err)
	}
	events, err := x.Advance(hour(40))
	rec.events("advance", events, err)
	rec.final(x)
	return rec
}

// seedThatLiquidates finds a seed whose Binance script reaches a liquidation
// under the model, so the determinism check covers that path.
func seedThatLiquidates(t *testing.T, model string) uint64 {
	for seed := uint64(1); seed <= 40; seed++ {
		if binanceScript(t, model, seed).stats.liquidations > 0 {
			return seed
		}
	}
	t.Fatalf("no seed up to 40 liquidates under %s", model)
	return 0
}

func TestDeterminism(t *testing.T) {
	for _, model := range []string{"next_bar", "at_touch", "book_walk"} {
		t.Run("binance "+model, func(t *testing.T) {
			seed := seedThatLiquidates(t, model)
			first := binanceScript(t, model, seed)
			if first.stats.fills < 20 || first.stats.spotFills == 0 || first.stats.transfers == 0 || first.stats.cancels == 0 {
				t.Fatalf("the script is too tame to prove anything: %+v", first.stats)
			}
			t.Logf("%s seed %d: %+v, %d bytes", model, seed, first.stats, first.buf.Len())
			// Go randomises map iteration order per run, so a stray unsorted
			// walk shows up as a difference between fresh runs.
			for i := 0; i < 5; i++ {
				again := binanceScript(t, model, seed)
				if !bytes.Equal(first.buf.Bytes(), again.buf.Bytes()) {
					t.Fatalf("run %d differs from the first", i+2)
				}
			}
		})
		t.Run("deribit "+model, func(t *testing.T) {
			first := deribitScript(t, model, 5)
			t.Logf("%s: %+v, %d bytes", model, first.stats, first.buf.Len())
			if first.stats.fills < 3 || first.stats.exercises == 0 {
				t.Fatalf("the script is too tame: %+v", first.stats)
			}
			for i := 0; i < 5; i++ {
				again := deribitScript(t, model, 5)
				if !bytes.Equal(first.buf.Bytes(), again.buf.Bytes()) {
					t.Fatalf("run %d differs from the first", i+2)
				}
			}
		})
	}
}
