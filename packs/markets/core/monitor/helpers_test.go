package monitor_test

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/order"
)

// t0 anchors every test clock; no test reads the wall clock.
var t0 = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func near(t *testing.T, name string, got, want, tol float64) {
	t.Helper()
	if math.IsNaN(got) || math.Abs(got-want) > tol {
		t.Fatalf("%s = %.12g, want %.12g (tol %g)", name, got, want, tol)
	}
}

func mustSpec(t *testing.T, s instrument.Spec) instrument.Spec {
	t.Helper()
	s.ID = s.CanonicalID()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

var testExpiry = time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)

func linearFut(t *testing.T) instrument.Spec {
	return mustSpec(t, instrument.Spec{Symbol: "IDX-FUT", Expiry: testExpiry, Terms: instrument.Terms{Venue: "nse", Segment: "nfo", Kind: instrument.Future,
		ContractType: instrument.Linear, Settlement: instrument.Cash, Base: "IDX", Quote: "USD", Settle: "USD", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.001"), MinQuantity: d("0.001")}})
}

func secFut(t *testing.T) instrument.Spec {
	return mustSpec(t, instrument.Spec{Symbol: "SEC-FUT", Expiry: testExpiry, Terms: instrument.Terms{Venue: "nse", Segment: "nfo", Kind: instrument.Future,
		ContractType: instrument.Linear, Settlement: instrument.Cash, Base: "SEC", Quote: "USD", Settle: "USD", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.001"), MinQuantity: d("0.001")}})
}

func inverseFut(t *testing.T) instrument.Spec {
	return mustSpec(t, instrument.Spec{Symbol: "GLD-INV-FUT", Expiry: testExpiry, Terms: instrument.Terms{Venue: "cme", Kind: instrument.Future,
		ContractType: instrument.Inverse, Settlement: instrument.Cash, Base: "GLD", Quote: "USD", Settle: "GLD", QuantityUnit: instrument.UnitQuote,
		PriceTicks: instrument.TickRule{Size: d("0.5")}, QuantityStep: d("10"), MinQuantity: d("10")}})
}

func spot(t *testing.T) instrument.Spec {
	return mustSpec(t, instrument.Spec{Symbol: "IDXUSD", Terms: instrument.Terms{Venue: "nse", Segment: "spot", Kind: instrument.Spot,
		ContractType: instrument.Linear, Base: "IDX", Quote: "USD", Settle: "USD", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.00001"), MinQuantity: d("0.00001")}})
}

func usd(s string) money.Amount { return money.New("USD", d(s)) }

func fill(client, trade string, id instrument.ID, side order.Side, price, size, fee string, at time.Time) order.Fill {
	return order.Fill{ClientID: order.ClientID(client), VenueOrderID: "v-" + client, TradeID: trade, Instrument: id, Side: side,
		Price: d(price), Size: d(size), Fee: usd(fee), Liquidity: order.Taker, Exchange: at, Received: at.Add(time.Millisecond)}
}

func reasonCodes(rs []monitor.Reason) []monitor.Code {
	out := make([]monitor.Code, 0, len(rs))
	for _, r := range rs {
		out = append(out, r.Code)
	}
	return out
}

func mustContain(t *testing.T, err error, sub string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), sub) {
		t.Fatalf("error %v, want it to contain %q", err, sub)
	}
}

func nan() float64 { return math.NaN() }
