// From fairstake/trader/pkg/charges/calculator_test.go &
// independent_derivation_test.go, 5 Dec 2026; changes: adapted to test
// core/costs/india against Fair's verbatim testdata/fair_fixtures.json and
// Geometer Markets' refdata/venues/nse/fees.json + refdata/brokers/zerodha.json.
//
// Purpose: Prove exact paisa (₹0.01) parity between core/costs/india and Fair's
// reference fixtures and independent decimal derivations.

package india_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs/india"
	"github.com/GeometerLabs/markets/core/decimal"
)

type fairFixtureFile struct {
	Provenance string `json:"provenance"`
	RateCard   struct {
		Version       string `json:"version"`
		EffectiveFrom string `json:"effective_from"`
		Currency      string `json:"currency"`
		Segments      struct {
			Options fairSegmentRates `json:"options"`
			Futures fairSegmentRates `json:"futures"`
		} `json:"segments"`
		GSTRate   float64 `json:"gst_rate"`
		Brokerage struct {
			Plans   map[string]fairBrokerageSchedule `json:"plans"`
			Brokers map[string]fairBrokerageSchedule `json:"brokers"`
		} `json:"brokerage"`
	} `json:"rate_card"`
	Rounding []struct {
		Value    float64 `json:"value"`
		DP       int     `json:"dp"`
		Expected float64 `json:"expected"`
	} `json:"rounding"`
	Cases []struct {
		Name    string `json:"name"`
		Request struct {
			Route             string   `json:"route"`
			PlanID            string   `json:"plan_id"`
			IncludeExit       bool     `json:"include_exit"`
			MaxProfit         *float64 `json:"max_profit"`
			MaxLoss           *float64 `json:"max_loss"`
			EstimatedSlippage float64  `json:"estimated_slippage"`
			Legs              []struct {
				Segment  string  `json:"segment"`
				Side     string  `json:"side"`
				Quantity int     `json:"quantity"`
				Price    float64 `json:"price"`
			} `json:"legs"`
		} `json:"request"`
		Expected struct {
			Lines                map[string]float64 `json:"lines"`
			EntryCharges         float64            `json:"entry_charges"`
			ExitCharges          float64            `json:"exit_charges"`
			TotalCharges         float64            `json:"total_charges"`
			PremiumNet           float64            `json:"premium_net"`
			TotalCostOfTrade     float64            `json:"total_cost_of_trade"`
			MaxProfitAfterCosts  *float64           `json:"max_profit_after_costs"`
			MaxLossAfterCosts    *float64           `json:"max_loss_after_costs"`
			BreakevenProbability *float64           `json:"breakeven_probability"`
		} `json:"expected"`
	} `json:"cases"`
}

type fairSegmentRates struct {
	STTSellRate     float64 `json:"stt_sell_rate"`
	STTExerciseRate float64 `json:"stt_exercise_rate"`
	ExchangeTxnRate float64 `json:"exchange_txn_rate"`
	SEBIRate        float64 `json:"sebi_rate"`
	StampBuyRate    float64 `json:"stamp_buy_rate"`
}

type fairBrokerageSchedule struct {
	PerOrder       float64  `json:"per_order"`
	PctCap         float64  `json:"pct_cap"`
	PctCapSegments []string `json:"pct_cap_segments"`
}

func decF(t *testing.T, f float64) decimal.Decimal {
	t.Helper()
	d, err := decimal.FromFloat64(f)
	if err != nil {
		t.Fatalf("FromFloat64(%v): %v", f, err)
	}
	return d
}

func decPtrF(t *testing.T, f *float64) *decimal.Decimal {
	t.Helper()
	if f == nil {
		return nil
	}
	d := decF(t, *f)
	return &d
}

func loadFairFixtures(t *testing.T) fairFixtureFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/fair_fixtures.json")
	if err != nil {
		t.Fatalf("read testdata/fair_fixtures.json: %v", err)
	}
	var f fairFixtureFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatalf("parse testdata/fair_fixtures.json: %v", err)
	}
	if len(f.Cases) != 3 {
		t.Fatalf("expected 3 Fair fixture cases, got %d", len(f.Cases))
	}
	return f
}

func buildRateCardFromFairFixture(t *testing.T, f fairFixtureFile) *india.RateCard {
	t.Helper()
	boolTrue := true
	gstRate := decF(t, f.RateCard.GSTRate)

	makeLines := func(kind india.InstrumentKind, basis india.Basis, r fairSegmentRates) []india.ChargeLine {
		return []india.ChargeLine{
			{Code: india.CodeSTT, Name: "Securities transaction tax", Basis: basis, Side: india.SideSell, Segment: india.SegmentNSEFO, InstrumentKind: kind, Rate: decF(t, r.STTSellRate)},
			{Code: india.CodeExchangeTxn, Name: "Exchange transaction charges", Basis: basis, Side: india.SideBoth, Segment: india.SegmentNSEFO, InstrumentKind: kind, Rate: decF(t, r.ExchangeTxnRate), Taxable: &boolTrue},
			{Code: india.CodeSEBIFee, Name: "SEBI turnover fee", Basis: basis, Side: india.SideBoth, Segment: india.SegmentNSEFO, InstrumentKind: kind, Rate: decF(t, r.SEBIRate), Taxable: &boolTrue},
			{Code: india.CodeStampDuty, Name: "Stamp duty", Basis: basis, Side: india.SideBuy, Segment: india.SegmentNSEFO, InstrumentKind: kind, Rate: decF(t, r.StampBuyRate)},
			{Code: india.CodeGST, Name: "GST", Basis: india.BasisBrokeragePlusTxn, Side: india.SideBoth, Segment: india.SegmentNSEFO, InstrumentKind: kind, Rate: gstRate},
		}
	}

	var lines []india.ChargeLine
	lines = append(lines, makeLines(india.KindOption, india.BasisPremium, f.RateCard.Segments.Options)...)
	lines = append(lines, makeLines(india.KindFuture, india.BasisTurnover, f.RateCard.Segments.Futures)...)

	card := &india.RateCard{
		Venue:    "nse",
		Currency: f.RateCard.Currency,
		Schedules: []india.Schedule{
			{
				Version:         f.RateCard.Version,
				Currency:        f.RateCard.Currency,
				EffectiveFrom:   f.RateCard.EffectiveFrom,
				ExerciseSTTRate: decF(t, f.RateCard.Segments.Options.STTExerciseRate),
				Sources: []india.Source{
					{ID: "fair-fixture", URL: "https://example.invalid/fair-fixture", RetrievedAt: "2026-12-05"},
				},
				Lines: lines,
			},
		},
	}
	if err := card.Validate(); err != nil {
		t.Fatalf("fixture rate card invalid: %v", err)
	}
	return card
}

func buildBrokerageFromFairFixture(t *testing.T, f fairFixtureFile, route, planID string) *india.BrokerageSchedule {
	t.Helper()
	var fs fairBrokerageSchedule
	var id string
	switch route {
	case "paper", "noren":
		var ok bool
		fs, ok = f.RateCard.Brokerage.Plans[planID]
		if !ok {
			t.Fatalf("unknown plan %q", planID)
		}
		id = route + ":" + planID
	default:
		var ok bool
		fs, ok = f.RateCard.Brokerage.Brokers[route]
		if !ok {
			t.Fatalf("unknown broker route %q", route)
		}
		id = route
	}

	var rules []india.BrokerageRule
	if fs.PctCap > 0 {
		capVal := decF(t, fs.PerOrder)
		rateVal := decF(t, fs.PctCap)
		if len(fs.PctCapSegments) == 0 {
			rules = append(rules, india.BrokerageRule{
				Segment: india.SegmentNSEFO,
				Type:    india.BrokeragePercent,
				Rate:    rateVal,
				Cap:     &capVal,
			})
		} else {
			capped := map[string]bool{}
			for _, seg := range fs.PctCapSegments {
				capped[seg] = true
			}
			for _, pair := range []struct {
				fairSeg string
				kind    india.InstrumentKind
			}{
				{"options", india.KindOption},
				{"futures", india.KindFuture},
			} {
				if capped[pair.fairSeg] {
					c := capVal
					rules = append(rules, india.BrokerageRule{
						Segment:        india.SegmentNSEFO,
						InstrumentKind: pair.kind,
						Type:           india.BrokeragePercent,
						Rate:           rateVal,
						Cap:            &c,
					})
				} else {
					rules = append(rules, india.BrokerageRule{
						Segment:        india.SegmentNSEFO,
						InstrumentKind: pair.kind,
						Type:           india.BrokerageFlat,
						Flat:           decF(t, fs.PerOrder),
					})
				}
			}
		}
	} else if fs.PerOrder == 0 {
		rules = append(rules, india.BrokerageRule{
			Segment: india.SegmentNSEFO,
			Type:    india.BrokerageZero,
		})
	} else {
		rules = append(rules, india.BrokerageRule{
			Segment: india.SegmentNSEFO,
			Type:    india.BrokerageFlat,
			Flat:    decF(t, fs.PerOrder),
		})
	}

	sched := &india.BrokerageSchedule{
		BrokerID: id,
		Currency: "INR",
		Rules:    rules,
	}
	if err := sched.Validate(); err != nil {
		t.Fatalf("fixture brokerage invalid: %v", err)
	}
	return sched
}

func assertDecEqFloat(t *testing.T, name string, got decimal.Decimal, want float64) {
	t.Helper()
	w := decF(t, want)
	if !got.Equal(w) {
		t.Errorf("%s = %s, want %s (diff %s)", name, got, w, got.Sub(w))
	}
}

func assertNullableDecEqFloat(t *testing.T, name string, got *decimal.Decimal, want *float64) {
	t.Helper()
	switch {
	case got == nil && want == nil:
	case got == nil || want == nil:
		t.Errorf("%s = %v, want %v", name, got, want)
	default:
		assertDecEqFloat(t, name, *got, *want)
	}
}

func TestFairFixtureRoundingParity(t *testing.T) {
	f := loadFairFixtures(t)
	if len(f.Rounding) == 0 {
		t.Fatal("fair_fixtures.json has no rounding cases")
	}
	for _, tc := range f.Rounding {
		if got := india.Round(tc.Value, tc.DP); got != tc.Expected {
			t.Errorf("Round(%v, %d) = %v, want %v", tc.Value, tc.DP, got, tc.Expected)
		}
		gotDec := india.RoundDecimal(decF(t, tc.Value), int32(tc.DP))
		assertDecEqFloat(t, "RoundDecimal", gotDec, tc.Expected)
	}
}

func TestFairFixtureCasesParity(t *testing.T) {
	f := loadFairFixtures(t)
	card := buildRateCardFromFairFixture(t, f)
	at := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

	for _, tc := range f.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			broker := buildBrokerageFromFairFixture(t, f, tc.Request.Route, tc.Request.PlanID)
			legs := make([]india.Leg, len(tc.Request.Legs))
			for i, l := range tc.Request.Legs {
				side, ok := india.ParseSide(l.Side)
				if !ok {
					t.Fatalf("bad side %q", l.Side)
				}
				var kind india.InstrumentKind
				switch l.Segment {
				case "options":
					kind = india.KindOption
				case "futures":
					kind = india.KindFuture
				default:
					t.Fatalf("unknown fixture segment %q", l.Segment)
				}
				legs[i] = india.Leg{
					Segment:        india.SegmentNSEFO,
					InstrumentKind: kind,
					Side:           side,
					Quantity:       decimal.FromInt(int64(l.Quantity)),
					Price:          decF(t, l.Price),
				}
			}

			got, err := india.Calculate(india.Request{
				Legs:              legs,
				IncludeExit:       tc.Request.IncludeExit,
				EstimatedSlippage: decF(t, tc.Request.EstimatedSlippage),
				MaxProfit:         decPtrF(t, tc.Request.MaxProfit),
				MaxLoss:           decPtrF(t, tc.Request.MaxLoss),
			}, card, broker, at)
			if err != nil {
				t.Fatalf("Calculate: %v", err)
			}

			if len(got.Lines) != len(tc.Expected.Lines) {
				t.Fatalf("got %d lines, want %d", len(got.Lines), len(tc.Expected.Lines))
			}
			for code, wantAmt := range tc.Expected.Lines {
				assertDecEqFloat(t, "line "+code, got.LineAmount(code), wantAmt)
			}
			assertDecEqFloat(t, "entry_charges", got.EntryCharges, tc.Expected.EntryCharges)
			assertDecEqFloat(t, "exit_charges", got.ExitCharges, tc.Expected.ExitCharges)
			assertDecEqFloat(t, "total_charges", got.Total, tc.Expected.TotalCharges)
			assertDecEqFloat(t, "premium_net", got.PremiumNet, tc.Expected.PremiumNet)
			assertDecEqFloat(t, "total_cost_of_trade", got.TotalCostOfTrade, tc.Expected.TotalCostOfTrade)
			assertNullableDecEqFloat(t, "max_profit_after_costs", got.MaxProfitAfterCosts, tc.Expected.MaxProfitAfterCosts)
			assertNullableDecEqFloat(t, "max_loss_after_costs", got.MaxLossAfterCosts, tc.Expected.MaxLossAfterCosts)
			assertNullableDecEqFloat(t, "breakeven_probability", got.BreakevenProbability, tc.Expected.BreakevenProbability)
		})
	}
}

func TestFairCalculatorExtraCasesParity(t *testing.T) {
	f := loadFairFixtures(t)
	card := buildRateCardFromFairFixture(t, f)
	freeBroker := buildBrokerageFromFairFixture(t, f, "paper", "free")
	zerodhaBroker := buildBrokerageFromFairFixture(t, f, "zerodha", "free")
	at := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)

	t.Run("contract line order", func(t *testing.T) {
		got, err := india.Calculate(india.Request{
			Legs: []india.Leg{{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(120)}},
		}, card, freeBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		want := []string{india.CodeBrokerage, india.CodeSTT, india.CodeExchangeTxn, india.CodeSEBIFee, india.CodeStampDuty, india.CodeGST}
		if len(got.Lines) != len(want) {
			t.Fatalf("len(Lines) = %d, want %d", len(got.Lines), len(want))
		}
		for i, w := range want {
			if got.Lines[i].Code != w || got.Lines[i].Name == "" {
				t.Errorf("line %d = %+v, want code %s with non-empty name", i, got.Lines[i], w)
			}
		}
	})

	t.Run("futures round trip", func(t *testing.T) {
		got, err := india.Calculate(india.Request{
			IncludeExit: true,
			Legs:        []india.Leg{{Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture, Side: india.SideBuy, Quantity: decimal.FromInt(50), Price: decimal.FromInt(25010)}},
		}, card, freeBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "brokerage", got.Brokerage, 40)
		assertDecEqFloat(t, "stt", got.STT, 250.1)
		assertDecEqFloat(t, "exchange_txn", got.ExchangeTxn, 50.02)
		assertDecEqFloat(t, "sebi_fee", got.SEBIFee, 2.5)
		assertDecEqFloat(t, "stamp_duty", got.StampDuty, 25.01)
		assertDecEqFloat(t, "gst", got.GST, 16.65)
		assertDecEqFloat(t, "entry_charges", got.EntryCharges, 79.6)
		assertDecEqFloat(t, "exit_charges", got.ExitCharges, 304.69)
		assertDecEqFloat(t, "total", got.Total, 384.28)
		assertDecEqFloat(t, "premium_net", got.PremiumNet, 1250500)
	})

	t.Run("credit spread mirror of case A", func(t *testing.T) {
		mp, ml := decimal.FromInt(3000), decimal.FromInt(4500)
		got, err := india.Calculate(india.Request{
			IncludeExit: true,
			MaxProfit:   &mp,
			MaxLoss:     &ml,
			Legs: []india.Leg{
				{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideSell, Quantity: decimal.FromInt(75), Price: decimal.FromInt(120)},
				{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(80)},
			},
		}, card, freeBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "premium_net", got.PremiumNet, -3000)
		assertDecEqFloat(t, "entry_charges", got.EntryCharges, 65.25)
		assertDecEqFloat(t, "exit_charges", got.ExitCharges, 62.34)
		assertDecEqFloat(t, "total", got.Total, 127.59)
		assertDecEqFloat(t, "max_profit_after_costs", *got.MaxProfitAfterCosts, 2872.41)
		assertDecEqFloat(t, "max_loss_after_costs", *got.MaxLossAfterCosts, 4627.59)
		assertDecEqFloat(t, "breakeven_probability", *got.BreakevenProbability, 0.617)
	})

	t.Run("slippage adds to total cost and breakeven", func(t *testing.T) {
		mp, ml := decimal.FromInt(4500), decimal.FromInt(3000)
		got, err := india.Calculate(india.Request{
			IncludeExit:       true,
			EstimatedSlippage: decimal.FromInt(20),
			MaxProfit:         &mp,
			MaxLoss:           &ml,
			Legs: []india.Leg{
				{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(120)},
				{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideSell, Quantity: decimal.FromInt(75), Price: decimal.FromInt(80)},
			},
		}, card, freeBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "total", got.Total, 127.59)
		assertDecEqFloat(t, "total_cost_of_trade", got.TotalCostOfTrade, 147.59)
		assertDecEqFloat(t, "max_profit_after_costs", *got.MaxProfitAfterCosts, 4352.41)
		assertDecEqFloat(t, "max_loss_after_costs", *got.MaxLossAfterCosts, 3147.59)
		assertDecEqFloat(t, "breakeven_probability", *got.BreakevenProbability, 0.4197)
	})

	t.Run("zero price order allowed", func(t *testing.T) {
		got, err := india.Calculate(india.Request{
			Legs: []india.Leg{{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideSell, Quantity: decimal.FromInt(75), Price: decimal.Zero}},
		}, card, freeBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "total", got.Total, 23.6)
	})

	t.Run("zerodha futures capped vs options flat", func(t *testing.T) {
		optRes, err := india.Calculate(india.Request{
			Legs: []india.Leg{{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(2)}},
		}, card, zerodhaBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "zerodha option flat", optRes.Brokerage, 20)

		smallFutRes, err := india.Calculate(india.Request{
			Legs: []india.Leg{{Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture, Side: india.SideBuy, Quantity: decimal.FromInt(1), Price: decimal.FromInt(1000)}},
		}, card, zerodhaBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "zerodha small future capped", smallFutRes.Brokerage, 0.3)

		bigFutRes, err := india.Calculate(india.Request{
			Legs: []india.Leg{{Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(25000)}},
		}, card, zerodhaBroker, at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "zerodha big future capped at 20", bigFutRes.Brokerage, 20)
	})
}

// TestRefdataMatchesFairIndependentDerivation verifies our real
// refdata/venues/nse/fees.json (nse-2026-04-01) and refdata/brokers/zerodha.json
// against every single case in Fair's independent_derivation_test.go and
// TestExerciseSTT.
func TestRefdataMatchesFairIndependentDerivation(t *testing.T) {
	nseRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "refdata", "venues", "nse", "fees.json"))
	if err != nil {
		t.Fatalf("read refdata/venues/nse/fees.json: %v", err)
	}
	card, err := india.DecodeRateCard(nseRaw)
	if err != nil {
		t.Fatalf("DecodeRateCard: %v", err)
	}

	zerodhaRaw, err := os.ReadFile(filepath.Join("..", "..", "..", "refdata", "brokers", "zerodha.json"))
	if err != nil {
		t.Fatalf("read refdata/brokers/zerodha.json: %v", err)
	}
	zerodha, err := india.DecodeBroker(zerodhaRaw)
	if err != nil {
		t.Fatalf("DecodeBroker: %v", err)
	}

	at := time.Date(2026, 4, 15, 6, 0, 0, 0, time.UTC)

	cases := map[string]struct {
		req   india.Request
		total float64
		lines map[string]float64
	}{
		"options buy+sell with exit": {
			req: india.Request{
				IncludeExit: true,
				Legs: []india.Leg{
					{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideBuy, Quantity: decimal.FromInt(75), Price: decimal.FromInt(100)},
					{Segment: india.SegmentNSEFO, InstrumentKind: india.KindOption, Side: india.SideSell, Quantity: decimal.FromInt(75), Price: decimal.FromInt(40)},
				},
			},
			total: 119.30,
			lines: map[string]float64{
				india.CodeBrokerage: 80, india.CodeSTT: 15.75, india.CodeExchangeTxn: 7.46,
				india.CodeSEBIFee: 0.02, india.CodeStampDuty: 0.32, india.CodeGST: 15.75,
			},
		},
		"future with percentage cap": {
			req: india.Request{
				IncludeExit: true,
				Legs: []india.Leg{
					{Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture, Side: india.SideSell, Quantity: decimal.FromInt(25), Price: decimal.MustParse("24500.55")},
				},
			},
			total: 393.62,
			lines: map[string]float64{
				india.CodeBrokerage: 40, india.CodeSTT: 306.26, india.CodeExchangeTxn: 22.42,
				india.CodeSEBIFee: 1.23, india.CodeStampDuty: 12.25, india.CodeGST: 11.46,
			},
		},
		"small future capped below Rs 20": {
			req: india.Request{
				Legs: []india.Leg{
					{Segment: india.SegmentNSEFO, InstrumentKind: india.KindFuture, Side: india.SideBuy, Quantity: decimal.FromInt(1), Price: decimal.FromInt(100)},
				},
			},
			total: 0.04,
			lines: map[string]float64{
				india.CodeBrokerage: 0.03, india.CodeSTT: 0, india.CodeExchangeTxn: 0,
				india.CodeSEBIFee: 0, india.CodeStampDuty: 0, india.CodeGST: 0.01,
			},
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := india.CalculateWithProfile(tc.req, card, zerodha, at)
			if err != nil {
				t.Fatalf("CalculateWithProfile: %v", err)
			}
			if got.RateCardVersion != "nse-2026-04-01" {
				t.Errorf("RateCardVersion = %q, want nse-2026-04-01", got.RateCardVersion)
			}
			if got.BrokerID != "zerodha" {
				t.Errorf("BrokerID = %q, want zerodha", got.BrokerID)
			}
			assertDecEqFloat(t, "total", got.Total, tc.total)
			for code, wantAmt := range tc.lines {
				assertDecEqFloat(t, code, got.LineAmount(code), wantAmt)
			}
		})
	}

	t.Run("ExerciseSTT NIFTY call", func(t *testing.T) {
		got, err := card.ExerciseSTT(decimal.FromInt(100), decimal.FromInt(65), at)
		if err != nil {
			t.Fatal(err)
		}
		assertDecEqFloat(t, "ExerciseSTT", got, 9.75)

		zero, err := card.ExerciseSTT(decimal.Zero, decimal.FromInt(65), at)
		if err != nil || !zero.IsZero() {
			t.Errorf("ExerciseSTT(0, 65) = %s, %v; want 0", zero, err)
		}
	})
}
