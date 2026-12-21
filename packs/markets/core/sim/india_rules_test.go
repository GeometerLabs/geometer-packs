// Purpose: Unit, determinism, and no-perpetual-leakage tests for Indian market
// simulator rules in core/sim (T+1 delivery settlement, broker intraday auto
// square-off and cut-off, day circuit price bands, and tick-size rejection).
//
// Why: Verifies Phase 4 Stream 4b and Implementation Plan Section 7 guarantees:
// Indian cash equity and F&O runs are byte-for-byte deterministic and never
// leak perpetual funding, margin-call, or liquidation events.

package sim_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/calendar"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

var testIST = time.FixedZone("IST", 5*3600+30*60)

func istTime(year int, month time.Month, day, hour, minute int) time.Time {
	return time.Date(year, month, day, hour, minute, 0, 0, testIST).UTC()
}

func nseTestCalendar(t *testing.T, holidays []string) calendar.Calendar {
	t.Helper()
	spec := calendar.Spec{
		Kind:     calendar.KindSessions,
		TimeZone: "IST",
		Weekly: map[string][]calendar.SessionSpec{
			"monday":    {{Open: "09:15", Close: "15:30"}},
			"tuesday":   {{Open: "09:15", Close: "15:30"}},
			"wednesday": {{Open: "09:15", Close: "15:30"}},
			"thursday":  {{Open: "09:15", Close: "15:30"}},
			"friday":    {{Open: "09:15", Close: "15:30"}},
		},
		Holidays: holidays,
	}
	cal, err := calendar.New(spec, testIST)
	if err != nil {
		t.Fatalf("calendar.New: %v", err)
	}
	return cal
}

func nseSpotETF(t *testing.T) instrument.Spec {
	t.Helper()
	spec := instrument.Spec{
		Symbol: "NIFTYBEES",
		Terms: instrument.Terms{
			Venue:        "nse",
			Segment:      instrument.SegmentNSEEQ,
			Kind:         instrument.Spot,
			ContractType: instrument.Linear,
			Base:         "NIFTYBEES",
			Quote:        "INR",
			Settle:       "INR",
			QuantityUnit: instrument.UnitBase,
			PriceTicks: instrument.TickRule{
				Size:  d("0.01"),
				Steps: []instrument.TickStep{{Above: d("250"), Size: d("0.05")}},
			},
			QuantityStep: d("1"),
			MinQuantity:  d("1"),
		},
	}
	spec.ID = spec.CanonicalID()
	if err := spec.Validate(); err != nil {
		t.Fatalf("nseSpotETF: %v", err)
	}
	return spec
}

func nseNiftyFuture(t *testing.T, expiry time.Time) instrument.Spec {
	t.Helper()
	spec := instrument.Spec{
		Symbol: "NIFTY26JUNFUT",
		Terms: instrument.Terms{
			Venue:             "nse",
			Segment:           instrument.SegmentNSEFO,
			Kind:              instrument.Future,
			ContractType:      instrument.Linear,
			Base:              "NIFTY",
			Quote:             "INR",
			Settle:            "INR",
			QuantityUnit:      instrument.UnitContracts,
			ContractSize:      d("75"),
			ContractSizeAsset: "NIFTY",
			PriceTicks:        instrument.TickRule{Size: d("0.05")},
			QuantityStep:      d("1"),
			MinQuantity:       d("1"),
			Underlying:        "nifty_50",
			Settlement:        instrument.Cash,
		},
		Expiry: expiry.UTC(),
	}
	spec.ID = spec.CanonicalID()
	if err := spec.Validate(); err != nil {
		t.Fatalf("nseNiftyFuture: %v", err)
	}
	return spec
}

func nseNiftyOption(t *testing.T, expiry time.Time, strike string, right instrument.Right) instrument.Spec {
	t.Helper()
	spec := instrument.Spec{
		Symbol: fmt.Sprintf("NIFTY26JUN%s", strike),
		Terms: instrument.Terms{
			Venue:             "nse",
			Segment:           instrument.SegmentNSEFO,
			Kind:              instrument.Option,
			ContractType:      instrument.Linear,
			Base:              "NIFTY",
			Quote:             "INR",
			Settle:            "INR",
			QuantityUnit:      instrument.UnitContracts,
			ContractSize:      d("75"),
			ContractSizeAsset: "NIFTY",
			PriceTicks:        instrument.TickRule{Size: d("0.05")},
			QuantityStep:      d("1"),
			MinQuantity:       d("1"),
			Underlying:        "nifty_50",
			StrikeAsset:       "INR",
			Exercise:          instrument.European,
			Settlement:        instrument.Cash,
		},
		Expiry: expiry.UTC(),
		Strike: d(strike),
		Right:  right,
	}
	spec.ID = spec.CanonicalID()
	if err := spec.Validate(); err != nil {
		t.Fatalf("nseNiftyOption: %v", err)
	}
	return spec
}

func nseTestRules(t *testing.T, specs ...instrument.Spec) *sim.StaticRules {
	t.Helper()
	r := sim.NewStaticRules()
	must(t, r.SetLedger("INR", decimal.Rounding{Places: 2, Mode: decimal.ToNearestEven}))
	must(t, r.SetLedger("NIFTYBEES", decimal.Rounding{Places: 0, Mode: decimal.ToZero}))
	for _, s := range specs {
		must(t, r.AddInstrument(s))
		terms := costs.FeeTerms{Maker: d("0.0003"), Taker: d("0.0003"), Basis: costs.OnNotional}
		if s.Kind == instrument.Option {
			terms = costs.FeeTerms{Maker: d("0.0005"), Taker: d("0.0005"), Basis: costs.OnUnderlying, PremiumCap: dp("0.125")}
		}
		must(t, r.SetFees("standard", s.ID, terms))
	}
	return r
}

func nseQuote(id instrument.ID, at time.Time, bid, ask string) marketdata.Event {
	return quoteEvent("nse", id, at, bid, "10000", ask, "10000")
}

func newNSEExchange(t *testing.T, rules sim.Rules, indiaCfg *sim.IndiaConfig, inrBalance string) *sim.Exchange {
	t.Helper()
	x, err := sim.New(sim.Config{
		Venue:        "nse",
		Rules:        rules,
		FeeTier:      "standard",
		Fill:         atTouch(t, "1", "0"),
		Margin:       sim.AssumedMargin("nse"),
		Balances:     map[money.Asset]decimal.Decimal{"INR": d(inrBalance)},
		SharedWallet: true,
		India:        indiaCfg,
	})
	if err != nil {
		t.Fatalf("sim.New: %v", err)
	}
	return x
}

func TestIndiaT1DeliverySettlement(t *testing.T) {
	etf := nseSpotETF(t)
	// Monday 2026-06-15 is a holiday; Friday 2026-06-12 delivery buy must
	// remain unsettled until Tuesday 2026-06-16!
	cal := nseTestCalendar(t, []string{"2026-06-15"})
	x := newNSEExchange(t, nseTestRules(t, etf), &sim.IndiaConfig{
		Calendar:             cal,
		IntradaySquareOffIST: "15:20",
	}, "500000")

	fri1000 := istTime(2026, time.June, 12, 10, 0)
	if _, err := x.OnMarket(nseQuote(etf.ID, fri1000, "265.00", "265.05")); err != nil {
		t.Fatalf("OnMarket: %v", err)
	}

	// Buy 10 shares as ProductDelivery on Friday.
	buyDel := order.Request{
		ClientID: "del-buy-1", Instrument: etf.ID, Side: order.Buy, Type: order.Market,
		Size: d("10"), Product: order.ProductDelivery,
	}
	ack, evs, err := x.Submit(fri1000, buyDel)
	if err != nil || ack.Status != order.Open {
		t.Fatalf("delivery buy failed: ack=%+v err=%v", ack, err)
	}
	if len(evs) == 0 || !x.UnsettledDelivery("NIFTYBEES").Equal(d("10")) {
		t.Fatalf("expected 10 unsettled NIFTYBEES, got %s", x.UnsettledDelivery("NIFTYBEES"))
	}

	// Same-day ProductDelivery sell of unsettled shares MUST be rejected with unsettled_delivery_t1.
	fri1100 := istTime(2026, time.June, 12, 11, 0)
	sellSameDay := order.Request{
		ClientID: "del-sell-same-day", Instrument: etf.ID, Side: order.Sell, Type: order.Market,
		Size: d("10"), Product: order.ProductDelivery,
	}
	ack, _, err = x.Submit(fri1100, sellSameDay)
	if err != nil {
		t.Fatalf("Submit same-day delivery sell: %v", err)
	}
	if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonUnsettledDeliveryT1 {
		t.Fatalf("same-day delivery sell: got status=%s reason=%q, want rejected/%s", ack.Status, ack.Reason, sim.ReasonUnsettledDeliveryT1)
	}

	// Same-day ProductIntraday buy + square-off sell works normally alongside unsettled delivery!
	buyIntra := order.Request{
		ClientID: "mis-buy-1", Instrument: etf.ID, Side: order.Buy, Type: order.Market,
		Size: d("5"), Product: order.ProductIntraday,
	}
	if ack, _, err := x.Submit(fri1100, buyIntra); err != nil || ack.Status != order.Open {
		t.Fatalf("intraday buy failed: ack=%+v err=%v", ack, err)
	}
	// ProductDelivery sell still cannot consume those 5 intraday shares while delivery shares are unsettled.
	ack, _, err = x.Submit(fri1100, order.Request{
		ClientID: "del-sell-blocked", Instrument: etf.ID, Side: order.Sell, Type: order.Market,
		Size: d("5"), Product: order.ProductDelivery,
	})
	if err != nil || ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonUnsettledDeliveryT1 {
		t.Fatalf("delivery sell consuming intraday shares: got ack=%+v err=%v", ack, err)
	}
	// ProductIntraday sell squares off the 5 intraday shares cleanly!
	fri1200 := istTime(2026, time.June, 12, 12, 0)
	if ack, _, err := x.Submit(fri1200, order.Request{
		ClientID: "mis-sell-1", Instrument: etf.ID, Side: order.Sell, Type: order.Market,
		Size: d("5"), Product: order.ProductIntraday,
	}); err != nil || ack.Status != order.Open {
		t.Fatalf("intraday square-off sell failed: ack=%+v err=%v", ack, err)
	}

	// On Monday 2026-06-15 (exchange holiday), Friday's delivery shares are STILL unsettled!
	mon1000 := istTime(2026, time.June, 15, 10, 0)
	if _, err := x.Advance(mon1000); err != nil {
		t.Fatalf("Advance holiday: %v", err)
	}
	if !x.UnsettledDelivery("NIFTYBEES").Equal(d("10")) {
		t.Fatalf("expected 10 still unsettled on holiday Monday, got %s", x.UnsettledDelivery("NIFTYBEES"))
	}
	ack, _, err = x.Submit(mon1000, order.Request{
		ClientID: "del-sell-holiday", Instrument: etf.ID, Side: order.Sell, Type: order.Market,
		Size: d("10"), Product: order.ProductDelivery,
	})
	if err != nil || ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonUnsettledDeliveryT1 {
		t.Fatalf("holiday delivery sell: got ack=%+v err=%v, want rejected/%s", ack, err, sim.ReasonUnsettledDeliveryT1)
	}

	// On Tuesday 2026-06-16 (T+1 trading day), delivery shares are settled and sell succeeds!
	tue0930 := istTime(2026, time.June, 16, 9, 30)
	if _, err := x.OnMarket(nseQuote(etf.ID, tue0930, "268.00", "268.05")); err != nil {
		t.Fatalf("OnMarket T+1: %v", err)
	}
	if !x.UnsettledDelivery("NIFTYBEES").IsZero() {
		t.Fatalf("expected 0 unsettled on T+1 Tuesday, got %s", x.UnsettledDelivery("NIFTYBEES"))
	}
	ack, evs, err = x.Submit(tue0930, order.Request{
		ClientID: "del-sell-t1", Instrument: etf.ID, Side: order.Sell, Type: order.Market,
		Size: d("10"), Product: order.ProductDelivery,
	})
	if err != nil || ack.Status != order.Open {
		t.Fatalf("T+1 delivery sell failed: ack=%+v err=%v", ack, err)
	}
	var filled bool
	for _, ev := range evs {
		if ev.Fill != nil && ev.Fill.Side == order.Sell && ev.Fill.Size.Equal(d("10")) {
			filled = true
		}
	}
	if !filled {
		t.Fatalf("expected T+1 delivery sell fill, got events %+v", evs)
	}
}

func TestIndiaIntradayAutoSquareOffAndCutoff(t *testing.T) {
	etf := nseSpotETF(t)
	futExpiry := istTime(2026, time.June, 25, 15, 30)
	fut := nseNiftyFuture(t, futExpiry)
	x := newNSEExchange(t, nseTestRules(t, etf, fut), &sim.IndiaConfig{
		IntradaySquareOffIST: "15:20",
	}, "2000000")

	day1Open := istTime(2026, time.June, 16, 9, 30)
	if _, err := x.OnMarket(nseQuote(etf.ID, day1Open, "265.00", "265.05")); err != nil {
		t.Fatal(err)
	}
	if _, err := x.OnMarket(nseQuote(fut.ID, day1Open, "24500.00", "24500.50")); err != nil {
		t.Fatal(err)
	}

	// Open:
	// 1. Intraday spot buy (20 NIFTYBEES) -> MUST auto square-off at 15:20 IST.
	// 2. Delivery spot buy (10 NIFTYBEES) -> MUST remain open.
	// 3. Intraday future buy (1 lot NIFTY) -> MUST auto square-off at 15:20 IST.
	// 4. Carry future buy (1 lot NIFTY) -> MUST remain open.
	// 5. Resting intraday limit order -> MUST be cancelled with intraday_squareoff at 15:20 IST.
	orders := []order.Request{
		{ClientID: "spot-mis", Instrument: etf.ID, Side: order.Buy, Type: order.Market, Size: d("20"), Product: order.ProductIntraday},
		{ClientID: "spot-cnc", Instrument: etf.ID, Side: order.Buy, Type: order.Market, Size: d("10"), Product: order.ProductDelivery},
		{ClientID: "fut-mis", Instrument: fut.ID, Side: order.Buy, Type: order.Market, Size: d("1"), Product: order.ProductIntraday},
		{ClientID: "fut-nrml", Instrument: fut.ID, Side: order.Buy, Type: order.Market, Size: d("1"), Product: order.ProductCarry},
		{ClientID: "fut-mis-rest", Instrument: fut.ID, Side: order.Buy, Type: order.Limit, Price: d("24000.00"), TimeInForce: order.GoodTillCancel, Size: d("1"), Product: order.ProductIntraday},
	}
	for _, req := range orders {
		ack, _, err := x.Submit(day1Open, req)
		if err != nil || ack.Status != order.Open {
			t.Fatalf("submit %s failed: ack=%+v err=%v", req.ClientID, ack, err)
		}
	}

	// Market event at 15:19 IST: before cut-off, nothing squared off yet.
	at1519 := istTime(2026, time.June, 16, 15, 19)
	evs, err := x.OnMarket(nseQuote(etf.ID, at1519, "267.00", "267.05"))
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 0 || len(x.SquareOffs()) != 0 {
		t.Fatalf("unexpected square-off before 15:20 IST: evs=%d sq=%d", len(evs), len(x.SquareOffs()))
	}

	// Market event at 15:20 IST: triggers auto square-off at current market prices!
	at1520 := istTime(2026, time.June, 16, 15, 20)
	evs, err = x.OnMarket(nseQuote(etf.ID, at1520, "268.00", "268.10"))
	if err != nil {
		t.Fatal(err)
	}

	var sqFills, sqUpdates, sqCancels int
	for _, ev := range evs {
		if ev.Fill != nil {
			if ev.Fill.Kind == order.LiquidationFill || ev.Fill.Kind.VenueForced() {
				t.Fatalf("auto square-off leaked liquidation fill: %+v", ev.Fill)
			}
			sqFills++
		}
		if ev.Update != nil && sim.ReasonOf(ev.Update.Reason) == sim.ReasonIntradaySquareOff {
			if ev.Update.Status == order.Filled {
				sqUpdates++
			}
			if ev.Update.Status == order.Canceled {
				sqCancels++
			}
		}
	}
	if sqFills != 2 || sqUpdates != 2 || sqCancels != 1 {
		t.Fatalf("at 15:20 IST: got sqFills=%d sqUpdates=%d sqCancels=%d, want 2/2/1", sqFills, sqUpdates, sqCancels)
	}
	if len(x.SquareOffs()) != 2 {
		t.Fatalf("expected 2 SquareOff records, got %+v", x.SquareOffs())
	}

	// Verify ProductCarry future position (1 lot) survived untouched while ProductIntraday closed!
	positions, err := x.Positions()
	if err != nil {
		t.Fatal(err)
	}
	if len(positions) != 1 || positions[0].Instrument != fut.ID || !positions[0].Size.Equal(d("1")) {
		t.Fatalf("expected only 1 carry NIFTY future lot remaining, got %+v", positions)
	}

	// Verify ProductDelivery spot shares (10 NIFTYBEES) survived untouched!
	balances, err := x.Balances()
	if err != nil {
		t.Fatal(err)
	}
	var niftyBees decimal.Decimal
	for _, b := range balances {
		if b.Asset == "NIFTYBEES" {
			niftyBees = b.Total
		}
	}
	if !niftyBees.Equal(d("10")) {
		t.Fatalf("expected 10 delivery NIFTYBEES remaining after intraday square-off, got %s", niftyBees)
	}

	// New opening ProductIntraday orders at 15:20 and 15:25 IST MUST be rejected with intraday_cutoff!
	for _, ts := range []time.Time{at1520, istTime(2026, time.June, 16, 15, 25)} {
		ack, _, err := x.Submit(ts, order.Request{
			ClientID: order.ClientID(fmt.Sprintf("late-mis-%d", ts.Unix())), Instrument: etf.ID,
			Side: order.Buy, Type: order.Market, Size: d("5"), Product: order.ProductIntraday,
		})
		if err != nil {
			t.Fatal(err)
		}
		if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != sim.ReasonIntradayCutoff {
			t.Fatalf("post-cutoff intraday order at %s: got status=%s reason=%q, want rejected/%s", ts, ack.Status, ack.Reason, sim.ReasonIntradayCutoff)
		}
	}

	// ProductCarry order after 15:20 IST (still before 15:30 close) is allowed.
	ack, _, err := x.Submit(istTime(2026, time.June, 16, 15, 25), order.Request{
		ClientID: "late-nrml", Instrument: fut.ID, Side: order.Sell, Type: order.Market, Size: d("1"), Product: order.ProductCarry,
	})
	if err != nil || ack.Status != order.Open {
		t.Fatalf("carry order after intraday cutoff failed: ack=%+v err=%v", ack, err)
	}

	// Next trading day at 09:15 IST: new ProductIntraday orders are accepted again!
	nextDay := istTime(2026, time.June, 17, 9, 15)
	if _, err := x.OnMarket(nseQuote(etf.ID, nextDay, "269.00", "269.05")); err != nil {
		t.Fatal(err)
	}
	ack, _, err = x.Submit(nextDay, order.Request{
		ClientID: "nextday-mis", Instrument: etf.ID, Side: order.Buy, Type: order.Market, Size: d("5"), Product: order.ProductIntraday,
	})
	if err != nil || ack.Status != order.Open {
		t.Fatalf("next-day intraday order failed: ack=%+v err=%v", ack, err)
	}
}

func TestIndiaPriceBandAndTickSizeRejection(t *testing.T) {
	etf := nseSpotETF(t)
	futExpiry := istTime(2026, time.June, 25, 15, 30)
	fut := nseNiftyFuture(t, futExpiry)

	x := newNSEExchange(t, nseTestRules(t, etf, fut), &sim.IndiaConfig{
		PriceBands: map[instrument.ID]sim.PriceBand{
			etf.ID: {Lower: d("240.00"), Upper: d("290.00")},
			fut.ID: {Lower: d("22000.00"), Upper: d("27000.00")},
		},
	}, "1000000")

	now := istTime(2026, time.June, 16, 10, 0)
	if _, err := x.OnMarket(nseQuote(etf.ID, now, "265.00", "265.05")); err != nil {
		t.Fatal(err)
	}
	if _, err := x.OnMarket(nseQuote(fut.ID, now, "24500.00", "24500.50")); err != nil {
		t.Fatal(err)
	}

	// 1. Circuit band rejections (below lower, above upper).
	cases := []struct {
		name   string
		req    order.Request
		reason sim.Reason
	}{
		{
			name: "etf below lower circuit",
			req: order.Request{
				ClientID: "band-lo", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
				Price: d("239.99"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
			},
			reason: sim.ReasonPriceBandCircuit,
		},
		{
			name: "etf above upper circuit",
			req: order.Request{
				ClientID: "band-hi", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
				Price: d("290.05"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
			},
			reason: sim.ReasonPriceBandCircuit,
		},
		{
			name: "etf off-tick above 250 (0.05 grid)",
			req: order.Request{
				ClientID: "tick-etf-hi", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
				Price: d("260.02"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
			},
			reason: sim.ReasonInvalidTickSize,
		},
		{
			name: "etf off-tick below 250 (0.01 grid)",
			req: order.Request{
				ClientID: "tick-etf-lo", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
				Price: d("245.005"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
			},
			reason: sim.ReasonInvalidTickSize,
		},
		{
			name: "future off-tick limit",
			req: order.Request{
				ClientID: "tick-fut-lim", Instrument: fut.ID, Side: order.Buy, Type: order.Limit,
				Price: d("24500.02"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductCarry,
			},
			reason: sim.ReasonInvalidTickSize,
		},
		{
			name: "future off-tick stop trigger",
			req: order.Request{
				ClientID: "tick-fut-stop", Instrument: fut.ID, Side: order.Sell, Type: order.StopMarket,
				TriggerPrice: d("24400.03"), Size: d("1"), Product: order.ProductCarry,
			},
			reason: sim.ReasonInvalidTickSize,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ack, _, err := x.Submit(now, tc.req)
			if err != nil {
				t.Fatalf("Submit: %v", err)
			}
			if ack.Status != order.Rejected || sim.ReasonOf(ack.Reason) != tc.reason {
				t.Fatalf("got status=%s reason=%q, want rejected/%s", ack.Status, ack.Reason, tc.reason)
			}
		})
	}

	// Boundary prices (exact lower band on 0.01 grid, valid 0.05 grid above 250) succeed.
	validOrders := []order.Request{
		{
			ClientID: "ok-lo", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
			Price: d("240.00"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
		},
		{
			ClientID: "ok-sub250-001", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
			Price: d("249.99"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
		},
		{
			ClientID: "ok-hi", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
			Price: d("290.00"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
		},
	}
	for _, req := range validOrders {
		ack, _, err := x.Submit(now, req)
		if err != nil || ack.Status != order.Open {
			t.Fatalf("valid order %s rejected: ack=%+v err=%v", req.ClientID, ack, err)
		}
	}

	// Dynamic SetPriceBand and ClearPriceBand.
	must(t, x.SetPriceBand(etf.ID, sim.PriceBand{Lower: d("255.00"), Upper: d("275.00")}))
	ack, _, err := x.Submit(now, order.Request{
		ClientID: "new-band-rej", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
		Price: d("250.00"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
	})
	if err != nil || sim.ReasonOf(ack.Reason) != sim.ReasonPriceBandCircuit {
		t.Fatalf("updated band should reject 250.00: ack=%+v err=%v", ack, err)
	}
	x.ClearPriceBand(etf.ID)
	ack, _, err = x.Submit(now, order.Request{
		ClientID: "cleared-band-ok", Instrument: etf.ID, Side: order.Buy, Type: order.Limit,
		Price: d("250.00"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
	})
	if err != nil || ack.Status != order.Open {
		t.Fatalf("cleared band should accept 250.00: ack=%+v err=%v", ack, err)
	}
}

// runIndiaSimulation executes a deterministic multi-day NSE cash equity + F&O
// (future + option) script and returns its canonical transcript bytes, SHA-256
// digest, and all emitted events for determinism and no-perp-leakage assertions.
func runIndiaSimulation(t *testing.T) ([]byte, string, []order.Event, *sim.Exchange) {
	t.Helper()
	etf := nseSpotETF(t)
	expiry := istTime(2026, time.June, 18, 15, 30)
	fut := nseNiftyFuture(t, expiry)
	opt := nseNiftyOption(t, expiry, "24500", instrument.Call)

	cal := nseTestCalendar(t, nil)
	x := newNSEExchange(t, nseTestRules(t, etf, fut, opt), &sim.IndiaConfig{
		Calendar:             cal,
		IntradaySquareOffIST: "15:20",
		PriceBands: map[instrument.ID]sim.PriceBand{
			etf.ID: {Lower: d("240.00"), Upper: d("290.00")},
			fut.ID: {Lower: d("22000.00"), Upper: d("27000.00")},
		},
	}, "5000000")

	var buf bytes.Buffer
	var allEvents []order.Event
	rec := func(label string, v any) {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&buf, "%s %s\n", label, raw)
	}
	emit := func(label string, evs []order.Event, err error) {
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		for _, e := range evs {
			allEvents = append(allEvents, e)
			rec(label, e)
		}
	}

	feed := func(label string, e marketdata.Event) {
		evs, err := x.OnMarket(e)
		emit(label, evs, err)
	}

	// Day 1 (Tue 2026-06-16): delivery buy, intraday buy, carry future + long option.
	d1_0930 := istTime(2026, time.June, 16, 9, 30)
	feed("m1", nseQuote(etf.ID, d1_0930, "265.00", "265.05"))
	feed("m2", nseQuote(fut.ID, d1_0930, "24500.00", "24501.00"))
	feed("m3", indexEvent("nse", "nifty_50", d1_0930, "24500.00"))
	feed("m4", nseQuote(opt.ID, d1_0930, "180.00", "181.00"))

	sub := func(at time.Time, req order.Request) {
		ack, evs, err := x.Submit(at, req)
		if err != nil {
			t.Fatalf("submit %s: %v", req.ClientID, err)
		}
		rec("ack", ack)
		emit("sub", evs, nil)
	}

	sub(d1_0930, order.Request{ClientID: "d1-etf-del", Instrument: etf.ID, Side: order.Buy, Type: order.Market, Size: d("50"), Product: order.ProductDelivery})
	sub(d1_0930, order.Request{ClientID: "d1-etf-mis", Instrument: etf.ID, Side: order.Buy, Type: order.Market, Size: d("20"), Product: order.ProductIntraday})
	sub(d1_0930, order.Request{ClientID: "d1-fut-mis", Instrument: fut.ID, Side: order.Buy, Type: order.Market, Size: d("1"), Product: order.ProductIntraday})
	sub(d1_0930, order.Request{ClientID: "d1-fut-nrml", Instrument: fut.ID, Side: order.Buy, Type: order.Market, Size: d("1"), Product: order.ProductCarry})
	sub(d1_0930, order.Request{ClientID: "d1-opt-nrml", Instrument: opt.ID, Side: order.Buy, Type: order.Market, Size: d("1"), Product: order.ProductCarry})
	// Expected rejections (captured in transcript for determinism).
	sub(d1_0930, order.Request{ClientID: "d1-rej-t1", Instrument: etf.ID, Side: order.Sell, Type: order.Market, Size: d("50"), Product: order.ProductDelivery})
	sub(d1_0930, order.Request{ClientID: "d1-rej-band", Instrument: etf.ID, Side: order.Buy, Type: order.Limit, Price: d("200.00"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery})
	sub(d1_0930, order.Request{ClientID: "d1-rej-tick", Instrument: fut.ID, Side: order.Buy, Type: order.Limit, Price: d("24500.03"), Size: d("1"), TimeInForce: order.GoodTillCancel, Product: order.ProductCarry})

	// Day 1 at 15:20 IST -> auto square-off of both intraday positions!
	d1_1520 := istTime(2026, time.June, 16, 15, 20)
	feed("m5", nseQuote(etf.ID, d1_1520, "267.50", "267.55"))
	feed("m6", nseQuote(fut.ID, d1_1520, "24560.00", "24561.00"))
	sub(d1_1520, order.Request{ClientID: "d1-rej-cut", Instrument: etf.ID, Side: order.Buy, Type: order.Market, Size: d("5"), Product: order.ProductIntraday})

	// Day 2 (Wed 2026-06-17, T+1): delivery shares settled, sell them cleanly!
	d2_1000 := istTime(2026, time.June, 17, 10, 0)
	feed("m7", nseQuote(etf.ID, d2_1000, "269.00", "269.05"))
	sub(d2_1000, order.Request{ClientID: "d2-etf-sell", Instrument: etf.ID, Side: order.Sell, Type: order.Market, Size: d("50"), Product: order.ProductDelivery})

	// Day 3 (Thu 2026-06-18): F&O expiry settlement at 15:30 IST.
	d3_1529 := istTime(2026, time.June, 18, 15, 29)
	feed("m8", indexEvent("nse", "nifty_50", d3_1529, "24750.00"))
	feed("m9", nseQuote(fut.ID, d3_1529, "24750.00", "24750.50"))
	feed("m10", nseQuote(opt.ID, d3_1529, "250.00", "251.00"))
	advEvs, advErr := x.Advance(istTime(2026, time.June, 18, 15, 30))
	emit("adv", advEvs, advErr)

	bals, err := x.Balances()
	if err != nil {
		t.Fatal(err)
	}
	pos, err := x.Positions()
	if err != nil {
		t.Fatal(err)
	}
	rec("balances", bals)
	rec("positions", pos)
	rec("square_offs", x.SquareOffs())
	rec("shortfalls", x.Shortfalls())

	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:]), allEvents, x
}

func TestIndiaDeterminismAndNoPerpLeakage(t *testing.T) {
	firstBytes, firstDigest, events, x := runIndiaSimulation(t)

	// 1. Determinism: repeated fresh runs must yield byte-identical transcripts and digests.
	for run := 2; run <= 5; run++ {
		againBytes, againDigest, _, _ := runIndiaSimulation(t)
		if againDigest != firstDigest || !bytes.Equal(firstBytes, againBytes) {
			t.Fatalf("run %d diverged: digest %s != %s", run, againDigest, firstDigest)
		}
	}

	// 2. Verify meaningful activity occurred (fills, auto square-offs, F&O expiry settlements).
	var fills, settlements, exercises int
	for _, ev := range events {
		if ev.Fill != nil {
			fills++
			switch ev.Fill.Kind {
			case order.SettlementFill:
				settlements++
			case order.ExerciseFill:
				exercises++
			case order.LiquidationFill, order.ADLFill:
				t.Fatalf("Plan Section 7 violation: unexpected perpetual/forced fill kind %q: %+v", ev.Fill.Kind, ev.Fill)
			}
		}
		if ev.CashFlow != nil {
			if ev.CashFlow.Kind == "funding" {
				t.Fatalf("Plan Section 7 violation: unexpected funding cash flow: %+v", ev.CashFlow)
			}
		}
		if ev.Update != nil {
			if sim.ReasonOf(ev.Update.Reason) == sim.ReasonLiquidation {
				t.Fatalf("Plan Section 7 violation: unexpected liquidation update: %+v", ev.Update)
			}
		}
	}
	if len(x.Shortfalls()) != 0 {
		t.Fatalf("Plan Section 7 violation: unexpected liquidation shortfalls: %+v", x.Shortfalls())
	}
	if fills < 8 || len(x.SquareOffs()) != 2 || settlements != 1 || exercises != 1 {
		t.Fatalf("simulation too sparse: fills=%d squareOffs=%d settlements=%d exercises=%d",
			fills, len(x.SquareOffs()), settlements, exercises)
	}
}
