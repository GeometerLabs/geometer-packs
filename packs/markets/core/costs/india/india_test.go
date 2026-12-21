// Purpose: Unit and integration tests for core/costs/india covering effective
// date enforcement, equity intraday and delivery charges, IPFT, flat-per-lot
// and cap/floor rules, break-even points/price, validation errors, and strict
// decoding of every refdata/venues/nse/fees.json and refdata/brokers/*.json
// data file.

package india_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs/india"
	"github.com/GeometerLabs/markets/core/decimal"
)

func loadNSERateCard(t *testing.T) *india.RateCard {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "refdata", "venues", "nse", "fees.json"))
	if err != nil {
		t.Fatalf("read fees.json: %v", err)
	}
	card, err := india.DecodeRateCard(raw)
	if err != nil {
		t.Fatalf("DecodeRateCard: %v", err)
	}
	return card
}

func loadBrokerProfile(t *testing.T, id string) *india.BrokerProfile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "refdata", "brokers", id+".json"))
	if err != nil {
		t.Fatalf("read %s.json: %v", id, err)
	}
	profile, err := india.DecodeBroker(raw)
	if err != nil {
		t.Fatalf("DecodeBroker(%s): %v", id, err)
	}
	return profile
}

func TestEffectiveDateEnforcement(t *testing.T) {
	card := loadNSERateCard(t)
	zerodha := loadBrokerProfile(t, "zerodha")
	req := india.Request{
		Legs: []india.Leg{{
			Segment:        india.SegmentNSEFO,
			InstrumentKind: india.KindOption,
			Side:           india.SideBuy,
			Quantity:       decimal.FromInt(75),
			Price:          decimal.FromInt(100),
		}},
	}

	// 2026-04-01 00:00:00 IST == 2026-03-31 18:30:00 UTC -> effective!
	exactStart := time.Date(2026, 3, 31, 18, 30, 0, 0, time.UTC)
	if _, err := india.CalculateWithProfile(req, card, zerodha, exactStart); err != nil {
		t.Fatalf("exact effective_from boundary failed: %v", err)
	}

	// 1 second earlier: 2026-03-31 23:59:59 IST == 2026-03-31 18:29:59 UTC -> error!
	beforeStart := time.Date(2026, 3, 31, 18, 29, 59, 0, time.UTC)
	if _, err := india.Calculate(req, card, &zerodha.Brokerage, beforeStart); !errors.Is(err, india.ErrEffectiveDate) {
		t.Errorf("before effective_from: err = %v, want ErrEffectiveDate", err)
	}

	// Zero time -> error!
	if _, err := india.Calculate(req, card, &zerodha.Brokerage, time.Time{}); !errors.Is(err, india.ErrEffectiveDate) {
		t.Errorf("zero time: err = %v, want ErrEffectiveDate", err)
	}

	// Multi-schedule timeline with effective_to (exclusive).
	multiJSON := []byte(`{
		"venue": "nse",
		"currency": "INR",
		"schedules": [
			{
				"version": "nse-2025-04-01",
				"effective_from": "2025-04-01",
				"effective_to": "2026-04-01",
				"sources": [{"id": "s1", "url": "https://example.invalid/1", "retrieved_at": "2025-04-01"}],
				"lines": [
					{"code": "stt", "name": "STT", "basis": "premium", "side": "sell", "segment": "NSE_FO", "instrument_kind": "option", "rate": "0.001", "source": "s1"}
				]
			},
			{
				"version": "nse-2026-04-01",
				"effective_from": "2026-04-01",
				"effective_to": "2027-04-01",
				"sources": [{"id": "s2", "url": "https://example.invalid/2", "retrieved_at": "2026-04-01"}],
				"lines": [
					{"code": "stt", "name": "STT", "basis": "premium", "side": "sell", "segment": "NSE_FO", "instrument_kind": "option", "rate": "0.0015", "source": "s2"}
				]
			}
		]
	}`)
	multi, err := india.DecodeRateCard(multiJSON)
	if err != nil {
		t.Fatalf("DecodeRateCard(multi): %v", err)
	}
	sellReq := india.Request{
		Legs: []india.Leg{{
			Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideSell,
			Quantity: decimal.FromInt(100), Price: decimal.FromInt(100),
		}},
	}
	resOld, err := india.Calculate(sellReq, multi, &zerodha.Brokerage, time.Date(2026, 3, 31, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("old window: %v", err)
	}
	if resOld.RateCardVersion != "nse-2025-04-01" || !resOld.STT.Equal(decimal.FromInt(10)) {
		t.Errorf("old window got version=%q stt=%s, want nse-2025-04-01 / 10", resOld.RateCardVersion, resOld.STT)
	}
	resNew, err := india.Calculate(sellReq, multi, &zerodha.Brokerage, time.Date(2026, 4, 1, 10, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("new window: %v", err)
	}
	if resNew.RateCardVersion != "nse-2026-04-01" || !resNew.STT.Equal(decimal.FromInt(15)) {
		t.Errorf("new window got version=%q stt=%s, want nse-2026-04-01 / 15", resNew.RateCardVersion, resNew.STT)
	}
	if _, err := india.Calculate(sellReq, multi, &zerodha.Brokerage, time.Date(2027, 4, 1, 10, 0, 0, 0, time.UTC)); !errors.Is(err, india.ErrEffectiveDate) {
		t.Errorf("at effective_to: err = %v, want ErrEffectiveDate", err)
	}
}

func TestNSEEquityIntradayAndDeliveryWithIPFT(t *testing.T) {
	card := loadNSERateCard(t)
	zerodha := loadBrokerProfile(t, "zerodha")
	groww := loadBrokerProfile(t, "groww")
	at := time.Date(2026, 5, 10, 6, 0, 0, 0, time.UTC)

	t.Run("Zerodha equity delivery buy+sell", func(t *testing.T) {
		// 100 shares @ INR 1,000 = INR 1,00,000 each way (round trip 2,00,000).
		// Brokerage: 0
		// STT: 0.1% both sides = 100 + 100 = 200.00
		// Exchange txn: 0.00297% × 2,00,000 = 5.94
		// SEBI: 0.0001% × 2,00,000 = 0.20
		// IPFT: 0.0001% × 2,00,000 = 0.20
		// Stamp duty (buy only): 0.015% × 1,00,000 = 15.00
		// GST: 18% × (0 + 5.94 + 0.20 + 0.20) = 18% × 6.34 = 1.1412 -> 1.14
		// Total = 200 + 5.94 + 0.20 + 0.20 + 15.00 + 1.14 = 222.48
		// BreakEvenPoints = 222.48 / 100 = 2.2248; BreakEvenPrice = 1002.2248
		got, err := india.CalculateWithProfile(india.Request{
			IncludeExit: true,
			Legs: []india.Leg{{
				Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity, Product: india.ProductDelivery,
				Side: india.SideBuy, Quantity: decimal.FromInt(100), Price: decimal.FromInt(1000),
			}},
		}, card, zerodha, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "brokerage", got.Brokerage, 0)
		assertDecEqFloat(t, "stt", got.STT, 200)
		assertDecEqFloat(t, "exchange_txn", got.ExchangeTxn, 5.94)
		assertDecEqFloat(t, "sebi_fee", got.SEBIFee, 0.20)
		assertDecEqFloat(t, "ipft", got.IPFT, 0.20)
		assertDecEqFloat(t, "stamp_duty", got.StampDuty, 15.00)
		assertDecEqFloat(t, "gst", got.GST, 1.14)
		assertDecEqFloat(t, "total", got.Total, 222.48)
		if got.BreakEvenPoints == nil || got.BreakEvenPrice == nil {
			t.Fatalf("expected BreakEvenPoints and BreakEvenPrice for single-leg order")
		}
		assertDecEqFloat(t, "break_even_points", *got.BreakEvenPoints, 2.2248)
		assertDecEqFloat(t, "break_even_price", *got.BreakEvenPrice, 1002.2248)
	})

	t.Run("Zerodha equity intraday sell-first round trip", func(t *testing.T) {
		// 100 shares @ INR 500 = INR 50,000 each way (round trip 1,00,000).
		// Brokerage: min(0.03% × 50,000 = 15, 20) = 15 each way -> 30.00
		// STT (sell only): 0.025% × 50,000 = 12.50
		// Exchange txn: 0.00297% × 1,00,000 = 2.97
		// SEBI: 0.0001% × 1,00,000 = 0.10
		// IPFT: 0.0001% × 1,00,000 = 0.10
		// Stamp duty (buy only): 0.003% × 50,000 = 1.50
		// GST: 18% × (30 + 2.97 + 0.10 + 0.10) = 18% × 33.17 = 5.9706 -> 5.97
		// Total = 30 + 12.50 + 2.97 + 0.10 + 0.10 + 1.50 + 5.97 = 53.14
		// BreakEvenPoints = 53.14 / 100 = 0.5314; short sell BreakEvenPrice = 500 - 0.5314 = 499.4686
		got, err := india.CalculateWithProfile(india.Request{
			IncludeExit: true,
			Legs: []india.Leg{{
				Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity, Product: india.ProductIntraday,
				Side: india.SideSell, Quantity: decimal.FromInt(100), Price: decimal.FromInt(500),
			}},
		}, card, zerodha, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "brokerage", got.Brokerage, 30)
		assertDecEqFloat(t, "stt", got.STT, 12.50)
		assertDecEqFloat(t, "exchange_txn", got.ExchangeTxn, 2.97)
		assertDecEqFloat(t, "sebi_fee", got.SEBIFee, 0.10)
		assertDecEqFloat(t, "ipft", got.IPFT, 0.10)
		assertDecEqFloat(t, "stamp_duty", got.StampDuty, 1.50)
		assertDecEqFloat(t, "gst", got.GST, 5.97)
		assertDecEqFloat(t, "total", got.Total, 53.14)
		assertDecEqFloat(t, "break_even_points", *got.BreakEvenPoints, 0.5314)
		assertDecEqFloat(t, "break_even_price", *got.BreakEvenPrice, 499.4686)
	})

	t.Run("Groww equity brokerage floor and cap", func(t *testing.T) {
		// Small order INR 1,000: 0.1% = INR 1 -> clamped up to floor INR 5.
		small, err := india.CalculateWithProfile(india.Request{
			Legs: []india.Leg{{
				Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity, Product: india.ProductDelivery,
				Side: india.SideBuy, Quantity: decimal.FromInt(10), Price: decimal.FromInt(100),
			}},
		}, card, groww, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "groww floor", small.Brokerage, 5)

		// Large order INR 1,00,000: 0.1% = INR 100 -> clamped down to cap INR 20.
		large, err := india.CalculateWithProfile(india.Request{
			Legs: []india.Leg{{
				Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity, Product: india.ProductDelivery,
				Side: india.SideBuy, Quantity: decimal.FromInt(100), Price: decimal.FromInt(1000),
			}},
		}, card, groww, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "groww cap", large.Brokerage, 20)
	})
}

func TestFlatPerOrderFlatPerLotAndCaps(t *testing.T) {
	raw := []byte(`{
		"venue": "custom",
		"currency": "INR",
		"schedules": [{
			"version": "custom-2026-04-01",
			"effective_from": "2026-04-01",
			"sources": [{"id": "s1", "url": "https://example.invalid/custom", "retrieved_at": "2026-04-01"}],
			"lines": [
				{"code": "exchange_txn", "name": "Clearing", "basis": "flat_per_lot", "side": "both", "segment": "NSE_FO", "instrument_kind": "option", "rate": "2.5", "taxable": true, "source": "s1"},
				{"code": "handling", "name": "Handling", "basis": "flat_per_order", "side": "both", "segment": "NSE_FO", "instrument_kind": "option", "rate": "5", "cap": "5", "floor": "1", "taxable": true, "source": "s1"},
				{"code": "gst", "name": "GST", "basis": "brokerage_plus_txn", "side": "both", "segment": "NSE_FO", "instrument_kind": "option", "rate": "0.18", "source": "s1"}
			]
		}]
	}`)
	card, err := india.DecodeRateCard(raw)
	if err != nil {
		t.Fatalf("DecodeRateCard: %v", err)
	}
	broker := &india.BrokerageSchedule{
		BrokerID: "per-lot-broker",
		Currency: "INR",
		Rules: []india.BrokerageRule{
			{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Type: india.BrokerageFlatPerLot, Flat: decimal.FromInt(10)},
		},
	}
	at := time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC)

	// 4 lots: brokerage 40, exchange_txn 10, handling 5, GST = 18% × 55 = 9.90, total = 64.90.
	res, err := india.Calculate(india.Request{
		Legs: []india.Leg{{
			Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy,
			Quantity: decimal.FromInt(300), Lots: 4, Price: decimal.FromInt(100),
		}},
	}, card, broker, at)
	if err != nil {
		t.Fatal(err)
	}
	assertDecEqFloat(t, "brokerage", res.Brokerage, 40)
	assertDecEqFloat(t, "exchange_txn", res.ExchangeTxn, 10)
	assertDecEqFloat(t, "handling", res.LineAmount("handling"), 5)
	assertDecEqFloat(t, "gst", res.GST, 9.90)
	assertDecEqFloat(t, "total", res.Total, 64.90)

	// Omitting Lots must fail validation when flat_per_lot applies.
	_, err = india.Calculate(india.Request{
		Legs: []india.Leg{{
			Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy,
			Quantity: decimal.FromInt(300), Lots: 0, Price: decimal.FromInt(100),
		}},
	}, card, broker, at)
	var ve *india.ValidationError
	if !errors.As(err, &ve) || ve.Field != "lots" {
		t.Errorf("missing lots: err = %v, want *ValidationError on lots", err)
	}
}

func TestValidationAndFailClosed(t *testing.T) {
	card := loadNSERateCard(t)
	zerodha := loadBrokerProfile(t, "zerodha")
	at := time.Date(2026, 5, 1, 6, 0, 0, 0, time.UTC)

	t.Run("NSE_EQ without product fails closed", func(t *testing.T) {
		_, err := india.CalculateWithProfile(india.Request{
			Legs: []india.Leg{{
				Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity,
				Side: india.SideBuy, Quantity: decimal.FromInt(10), Price: decimal.FromInt(100),
			}},
		}, card, zerodha, at)
		var ve *india.ValidationError
		if !errors.As(err, &ve) {
			t.Errorf("err = %v, want *ValidationError when NSE_EQ product omitted", err)
		}
	})

	t.Run("missing brokerage rule fails closed", func(t *testing.T) {
		narrowBroker := &india.BrokerageSchedule{
			BrokerID: "options-only",
			Currency: "INR",
			Rules: []india.BrokerageRule{
				{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Type: india.BrokerageFlat, Flat: decimal.FromInt(20)},
			},
		}
		_, err := india.Calculate(india.Request{
			Legs: []india.Leg{{
				Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture,
				Side: india.SideBuy, Quantity: decimal.FromInt(50), Price: decimal.FromInt(25000),
			}},
		}, card, narrowBroker, at)
		if !errors.Is(err, india.ErrNoBrokerageRule) {
			t.Errorf("err = %v, want ErrNoBrokerageRule", err)
		}
	})

	t.Run("reject overlapping schedules and unknown fields", func(t *testing.T) {
		overlap := []byte(`{
			"venue": "nse", "currency": "INR",
			"schedules": [
				{"version": "v1", "effective_from": "2026-01-01", "effective_to": "2026-06-01", "sources": [{"id": "s", "url": "https://example.invalid", "retrieved_at": "2026-01-01"}], "lines": [{"code": "stt", "name": "STT", "basis": "turnover", "side": "sell", "segment": "NSE_FO", "rate": "0.001"}]},
				{"version": "v2", "effective_from": "2026-05-01", "sources": [{"id": "s", "url": "https://example.invalid", "retrieved_at": "2026-05-01"}], "lines": [{"code": "stt", "name": "STT", "basis": "turnover", "side": "sell", "segment": "NSE_FO", "rate": "0.001"}]}
			]
		}`)
		if _, err := india.DecodeRateCard(overlap); !errors.Is(err, india.ErrInvalidSchedule) {
			t.Errorf("overlap err = %v, want ErrInvalidSchedule", err)
		}

		unknown := []byte(`{"venue": "nse", "currency": "INR", "bogus": true, "schedules": []}`)
		if _, err := india.DecodeRateCard(unknown); !errors.Is(err, india.ErrInvalidSchedule) {
			t.Errorf("unknown field err = %v, want ErrInvalidSchedule", err)
		}
	})
}

func TestAllRefdataBrokerFilesDecodeAndValidate(t *testing.T) {
	expectedBrokers := []string{"zerodha", "upstox", "dhan", "angelone", "composite", "xts", "noren", "fyers", "groww"}
	card := loadNSERateCard(t)
	at := time.Date(2026, 6, 1, 6, 0, 0, 0, time.UTC)

	sampleLegs := []india.Leg{
		{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Product: india.ProductCarry, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(120)},
		{Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture, Product: india.ProductCarry, Side: india.SideSell, Quantity: decimal.FromInt(50), Price: decimal.FromInt(24000)},
		{Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity, Product: india.ProductIntraday, Side: india.SideBuy, Quantity: decimal.FromInt(100), Price: decimal.FromInt(500)},
		{Segment: india.SegmentNSEEQ, InstrumentKind: india.KindEquity, Product: india.ProductDelivery, Side: india.SideBuy, Quantity: decimal.FromInt(10), Price: decimal.FromInt(1500)},
	}

	for _, id := range expectedBrokers {
		t.Run(id, func(t *testing.T) {
			b := loadBrokerProfile(t, id)
			if b.ID != id {
				t.Errorf("ID = %q, want %q", b.ID, id)
			}
			if b.IPCheckedBeforePriceBand {
				t.Errorf("broker %s: ip_checked_before_price_band must stay false until Phase 3 live verification", id)
			}
			if id == "fyers" && (b.IPv6 || b.IPv6Status != "unsupported") {
				t.Errorf("fyers must record ipv6=false and ipv6_status=unsupported, got %v / %q", b.IPv6, b.IPv6Status)
			}
			if id == "zerodha" {
				if !b.AsyncOMS {
					t.Errorf("zerodha must have async_oms=true")
				}
				if b.IntradaySquareOffIST != "15:20" {
					t.Errorf("zerodha intraday_squareoff_ist = %q, want 15:20", b.IntradaySquareOffIST)
				}
				if !b.EchoesOrderTag {
					t.Errorf("zerodha echoes_order_tag must be true")
				}
			}
			for _, leg := range sampleLegs {
				res, err := india.CalculateWithProfile(india.Request{Legs: []india.Leg{leg}, IncludeExit: true}, card, b, at)
				if err != nil {
					t.Fatalf("broker %s leg %+v: %v", id, leg, err)
				}
				if !res.Total.IsPositive() {
					t.Errorf("broker %s leg %+v: expected positive total charges, got %s", id, leg, res.Total)
				}
			}
		})
	}
}
