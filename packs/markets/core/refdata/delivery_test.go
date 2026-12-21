// From dedun/core/refdata/delivery_test.go, 5 Dec 2026; changes: module path renamed; updated wrong-file check from funding.json to instruments.json.

package refdata

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

// deliveryJSON adds delivery fees to the test venue's fees file: options
// charge 0.015% of the underlying capped at 12.5% of the settled value, the
// rate moving to 0.02% on 2026-11-01; futures of the perps segment pay 0.01%
// of their notional.
const deliveryJSON = `{
  "delivery_fees": [
    {"id": "options-delivery", "tier": "regular", "applies": {"series": ["venue-a:option:BTC-USD:BTC"]},
     "terms": [{"from": "2026-01-01T00:00:00Z", "to": "2026-11-01T00:00:00Z", "basis": "assumed", "source": "fees",
                "value": {"rate": "0.00015", "basis": "underlying_notional", "value_cap": "0.125"}},
               {"from": "2026-11-01T00:00:00Z", "basis": "published", "source": "fees",
                "value": {"rate": "0.0002", "basis": "underlying_notional", "value_cap": "0.125"}}]},
    {"id": "futures-delivery", "tier": "regular", "applies": {"segment": "perps", "kinds": ["future"]},
     "terms": [{"from": "2026-01-01T00:00:00Z", "basis": "assumed", "source": "fees",
                "value": {"rate": "0.0001", "basis": "notional"}}]}
  ]
}`

func withDelivery(t *testing.T, mutate ...func(string) string) *Venue {
	t.Helper()
	f := files()
	fees := deliveryJSON
	for _, m := range mutate {
		fees = m(fees)
	}
	// A fees file with both sections: the trading schedules and the delivery ones.
	merged := strings.TrimSuffix(strings.TrimSpace(feesJSON), "}") + "," + strings.TrimPrefix(strings.TrimSpace(fees), "{")
	f["fees.json"] = []byte(merged)
	v, err := DecodeVenue(f)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func listedOption(t *testing.T, v *Venue) instrument.Spec {
	t.Helper()
	spec, _, err := v.Listing("venue-a:option:BTC-USD:BTC", "BTC-14OCT26-73000-C", time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC), decimal.MustParse("73000"), instrument.Call, at(10, 13))
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

func TestDeliveryFeesAreDatedAndSourced(t *testing.T) {
	v := withDelivery(t)
	option := listedOption(t, v)
	terms, p, err := v.DeliveryFeesAt(option, "regular", at(10, 13))
	if err != nil || terms.Rate.String() != "0.00015" || terms.Basis != costs.DeliveryOnUnderlying || terms.ValueCap == nil || terms.ValueCap.String() != "0.125" {
		t.Fatalf("terms = %+v, %v", terms, err)
	}
	if p.Basis != Assumed || p.Source.ID != "fees" || p.Version != v.Version() || !p.To.Equal(time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("provenance = %+v", p)
	}
	// A rate change is a new dated version; the old one still answers for its time.
	later, p, err := v.DeliveryFeesAt(option, "regular", at(11, 2))
	if err != nil || later.Rate.String() != "0.0002" || p.Basis != Published {
		t.Errorf("after the change: %+v %+v %v", later, p, err)
	}
	// The fee itself, through costs: 1 BTC underlying × 0.00015.
	fee, err := costs.DeliveryFee(option, terms, decimal.MustParse("1"), decimal.MustParse("80000"), decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven})
	if err != nil || fee.String() != "-0.00015 BTC" {
		t.Errorf("fee = %s, %v", fee, err)
	}
	// Futures of the segment are priced by their own schedule.
	future := listedOption(t, v)
	future.Kind = instrument.Future
	future.Segment = "perps"
	if got, _, err := v.DeliveryFeesAt(future, "regular", at(10, 13)); err != nil || got.Basis != costs.DeliveryOnNotional || got.Rate.String() != "0.0001" {
		t.Errorf("future terms = %+v, %v", got, err)
	}
}

func TestDeliveryFeesAreMissingNotDefaulted(t *testing.T) {
	v := withDelivery(t)
	option := listedOption(t, v)
	perp, _, _ := v.InstrumentAt(perpID, at(10, 13))
	for name, c := range map[string]struct {
		spec instrument.Spec
		tier string
		at   time.Time
	}{
		"an unknown tier":          {option, "vip9", at(10, 13)},
		"before the first window":  {option, "regular", time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)},
		"a perpetual is delivered": {perp, "regular", at(10, 13)},
	} {
		if _, _, err := v.DeliveryFeesAt(c.spec, c.tier, c.at); !errors.Is(err, ErrMissing) {
			t.Errorf("%s: err = %v, want ErrMissing", name, err)
		}
	}
	// A venue with no delivery fees at all answers the same way, so callers can
	// tell "not in the data" from an error.
	bare := decode(t, files())
	if _, _, err := bare.DeliveryFeesAt(option, "regular", at(10, 13)); !errors.Is(err, ErrMissing) {
		t.Errorf("a venue without delivery fees: %v", err)
	}
}

func TestDeliveryFeeSchedulesMustNotBeAmbiguous(t *testing.T) {
	v := withDelivery(t, func(s string) string {
		return strings.Replace(s, `"applies": {"segment": "perps", "kinds": ["future"]}`, `"applies": {"series": ["venue-a:option:BTC-USD:BTC"]}`, 1)
	})
	if _, _, err := v.DeliveryFeesAt(listedOption(t, v), "regular", at(10, 13)); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("two schedules for one option: %v", err)
	}
}

func TestDeliveryFeeDataIsValidated(t *testing.T) {
	bad := map[string]func(string) string{
		"a perpetual kind": func(s string) string {
			return strings.Replace(s, `"kinds": ["future"]`, `"kinds": ["perpetual"]`, 1)
		},
		"a spot kind": func(s string) string { return strings.Replace(s, `"kinds": ["future"]`, `"kinds": ["spot"]`, 1) },
		"an instrument that is never delivered": func(s string) string {
			return strings.Replace(s, `"applies": {"segment": "perps", "kinds": ["future"]}`, `"applies": {"instruments": ["venue-a:perpetual:BTC-USDT:USDT"]}`, 1)
		},
		"a rate typed as a percentage": func(s string) string { return strings.Replace(s, `"rate": "0.0001"`, `"rate": "0.05"`, 1) },
		"an unknown basis":             func(s string) string { return strings.Replace(s, `"basis": "notional"`, `"basis": "volume"`, 1) },
		"a cap on the notional basis": func(s string) string {
			return strings.Replace(s, `"value": {"rate": "0.0001", "basis": "notional"}`, `"value": {"rate": "0.0001", "basis": "notional", "value_cap": "0.1"}`, 1)
		},
		"an unknown source": func(s string) string { return strings.Replace(s, `"source": "fees"`, `"source": "blog"`, 1) },
		"a schedule without a tier": func(s string) string {
			return strings.Replace(s, `"tier": "regular", "applies": {"segment"`, `"tier": "", "applies": {"segment"`, 1)
		},
		"a schedule listed twice": func(s string) string {
			return strings.Replace(s, `"id": "futures-delivery"`, `"id": "options-delivery"`, 1)
		},
		"an unknown segment": func(s string) string { return strings.Replace(s, `"segment": "perps"`, `"segment": "swaps"`, 1) },
	}
	for name, mutate := range bad {
		f := files()
		fees := mutate(deliveryJSON)
		f["fees.json"] = []byte(strings.TrimSuffix(strings.TrimSpace(feesJSON), "}") + "," + strings.TrimPrefix(strings.TrimSpace(fees), "{"))
		if _, err := DecodeVenue(f); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: DecodeVenue = %v", name, err)
		}
	}
	// The section belongs to fees.json and to no other file.
	f := files()
	f["instruments.json"] = []byte(`{"instruments": {}, "delivery_fees": []}`)
	if _, err := DecodeVenue(f); err == nil {
		t.Error("delivery_fees accepted in instruments.json")
	}
	// The content version covers it.
	if withDelivery(t).Version() == decode(t, files()).Version() {
		t.Error("delivery fees did not change the content version")
	}
}
