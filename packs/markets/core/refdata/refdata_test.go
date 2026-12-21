// From dedun/core/refdata/refdata_test.go, 5 Dec 2026; changes: module path renamed; removed funding.json and FundingAt test cases.

package refdata

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

// A small venue whose perpetual changed tick size on 2026-09-01, with a
// segment-wide fee schedule, a per-instrument override and an options
// series.
const venueJSON = `{
  "id": "venue-a",
  "name": "Venue A",
  "segments": [{"id": "perps", "name": "Perpetuals"}, {"id": "options", "name": "Options"}],
  "sources": [
    {"id": "api", "url": "https://venue-a.example/api/instruments", "retrieved": "2026-10-13"},
    {"id": "fees", "url": "https://venue-a.example/fees", "retrieved": "2026-10-13", "note": "page shows no date"}
  ],
  "calendar": [{"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "api", "value": {"kind": "continuous"}}],
  "assets": [
    {"code": "USDT", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api"},
    {"code": "BTC", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api"}
  ]
}`

const perpTerms = `"venue": "venue-a", "segment": "perps", "kind": "perpetual", "contract_type": "linear",
  "base": "BTC", "quote": "USDT", "settle": "USDT", "quantity_unit": "base",
  "quantity_step": "0.001", "min_quantity": "0.001"`

const instrumentsJSON = `{
  "instruments": {
    "venue-a:perpetual:BTC-USDT:USDT": [
      {"from": "2026-01-01T00:00:00Z", "to": "2026-09-01T00:00:00Z", "basis": "assumed", "source": "api",
       "value": {"id": "venue-a:perpetual:BTC-USDT:USDT", "symbol": "BTCUSDT", ` + perpTerms + `, "price_ticks": {"size": "0.5"}}},
      {"from": "2026-09-01T00:00:00Z", "basis": "published", "source": "api",
       "value": {"id": "venue-a:perpetual:BTC-USDT:USDT", "symbol": "BTCUSDT", ` + perpTerms + `, "price_ticks": {"size": "0.1"}}}
    ]
  },
  "series": {
    "venue-a:option:BTC-USD:BTC": [
      {"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "api",
       "value": {"id": "venue-a:option:BTC-USD:BTC", "venue": "venue-a", "segment": "options", "kind": "option", "contract_type": "inverse",
         "base": "BTC", "quote": "BTC", "settle": "BTC", "strike_asset": "USD", "quantity_unit": "base",
         "price_ticks": {"size": "0.0001", "steps": [{"above": "0.005", "size": "0.0005"}]},
         "quantity_step": "0.1", "min_quantity": "0.1", "exercise": "european", "settlement": "cash", "expiry_time": "08:00"}}
    ]
  }
}`

const feesJSON = `{
  "fees": [
    {"id": "perps-regular", "tier": "regular", "applies": {"segment": "perps", "settle": ["USDT"]},
     "terms": [{"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "fees", "value": {"maker": "0.0002", "taker": "0.0005", "basis": "notional"}}]},
    {"id": "btc-perp-promo", "tier": "regular", "applies": {"instruments": ["venue-a:perpetual:BTC-USDT:USDT"]},
     "terms": [{"from": "2026-10-01T00:00:00Z", "to": "2026-11-01T00:00:00Z", "basis": "published", "source": "fees", "value": {"maker": "0", "taker": "0.0004", "basis": "notional"}}]},
    {"id": "options-regular", "tier": "regular", "applies": {"series": ["venue-a:option:BTC-USD:BTC"]},
     "terms": [{"from": "2026-01-01T00:00:00Z", "basis": "observed", "source": "fees", "value": {"maker": "0.0003", "taker": "0.0003", "basis": "underlying_notional", "premium_cap": "0.125"}}]}
  ]
}`

func files() map[string][]byte {
	return map[string][]byte{
		"venue.json":       []byte(venueJSON),
		"instruments.json": []byte(instrumentsJSON),
		"fees.json":        []byte(feesJSON),
	}
}

func decode(t *testing.T, f map[string][]byte) *Venue {
	t.Helper()
	venue, err := DecodeVenue(f)
	if err != nil {
		t.Fatal(err)
	}
	return venue
}

func at(month, day int) time.Time {
	return time.Date(2026, time.Month(month), day, 12, 0, 0, 0, time.UTC)
}

const perpID = instrument.ID("venue-a:perpetual:BTC-USDT:USDT")

func TestInstrumentTimeline(t *testing.T) {
	venue := decode(t, files())
	old, p, err := venue.InstrumentAt(perpID, at(8, 31))
	if err != nil || old.PriceTicks.Size.String() != "0.5" || p.Basis != Assumed {
		t.Fatalf("before the change: tick %s, basis %s, %v", old.PriceTicks.Size, p.Basis, err)
	}
	current, p, err := venue.InstrumentAt(perpID, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || current.PriceTicks.Size.String() != "0.1" || p.Basis != Published {
		t.Fatalf("from the change: tick %s, basis %s, %v", current.PriceTicks.Size, p.Basis, err)
	}
	if p.Source.URL != "https://venue-a.example/api/instruments" || !strings.HasPrefix(p.Version, "sha256:") || p.Version != venue.Version() {
		t.Errorf("provenance = %+v", p)
	}
	var missingErr *MissingError
	if _, _, err := venue.InstrumentAt(perpID, time.Date(2025, 12, 31, 0, 0, 0, 0, time.UTC)); !errors.Is(err, ErrMissing) || !errors.As(err, &missingErr) || missingErr.Kind != "instrument" {
		t.Errorf("before any data: %v", err)
	}
	if _, _, err := venue.InstrumentAt("venue-a:perpetual:ETH-USDT:USDT", at(10, 1)); !errors.Is(err, ErrMissing) {
		t.Errorf("unknown instrument: %v", err)
	}
	if _, _, err := venue.CalendarAt(at(10, 1)); err != nil {
		t.Errorf("calendar: %v", err)
	}
	if asset, err := venue.Asset("BTC"); err != nil || asset.Ledger.Places != 8 {
		t.Errorf("asset: %+v, %v", asset, err)
	}
	if _, err := venue.Asset("ETH"); !errors.Is(err, ErrMissing) {
		t.Errorf("unknown asset: %v", err)
	}
}

func TestVersionTracksContent(t *testing.T) {
	a, b := decode(t, files()), decode(t, files())
	if a.Version() != b.Version() {
		t.Error("the same files must give the same version")
	}
	changed := files()
	changed["fees.json"] = []byte(strings.Replace(feesJSON, `"0.0005"`, `"0.00045"`, 1))
	if decode(t, changed).Version() == a.Version() {
		t.Error("changed files must change the version")
	}
}

func TestFeesAt(t *testing.T) {
	venue := decode(t, files())
	perp, _, _ := venue.InstrumentAt(perpID, at(10, 13))
	terms, p, err := venue.FeesAt(perp, "regular", at(9, 15))
	if err != nil || terms.Taker.String() != "0.0005" || p.Source.ID != "fees" {
		t.Errorf("segment schedule: %+v, %v", terms, err)
	}
	terms, p, err = venue.FeesAt(perp, "regular", at(10, 13))
	if err != nil || terms.Taker.String() != "0.0004" || p.Basis != Published {
		t.Errorf("instrument override in force: %+v, %v", terms, err)
	}
	if _, _, err := venue.FeesAt(perp, "vip9", at(10, 13)); !errors.Is(err, ErrMissing) {
		t.Errorf("unknown tier: %v", err)
	}
	option, _, err := venue.Listing("venue-a:option:BTC-USD:BTC", "BTC-14OCT26-73000-C", time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC), decimal.MustParse("73000"), instrument.Call, at(10, 13))
	if err != nil {
		t.Fatal(err)
	}
	if terms, _, err := venue.FeesAt(option, "regular", at(10, 13)); err != nil || terms.PremiumCap == nil || terms.PremiumCap.String() != "0.125" {
		t.Errorf("series schedule: %+v, %v", terms, err)
	}

	ambiguous := files()
	ambiguous["fees.json"] = []byte(strings.Replace(feesJSON, `"applies": {"instruments": ["venue-a:perpetual:BTC-USDT:USDT"]}`, `"applies": {"segment": "perps"}`, 1))
	if _, _, err := decode(t, ambiguous).FeesAt(perp, "regular", at(10, 13)); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("two segment schedules in force: %v", err)
	}
	if terms, _, err := decode(t, ambiguous).FeesAt(perp, "regular", at(9, 15)); err != nil || terms.Taker.String() != "0.0005" {
		t.Errorf("only one in force is not ambiguous: %+v, %v", terms, err)
	}
}

func TestListings(t *testing.T) {
	venue := decode(t, files())
	listed, _, err := venue.Listing("venue-a:option:BTC-USD:BTC", "BTC-14OCT26-73000-C", time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC), decimal.MustParse("73000"), instrument.Call, at(10, 13))
	if err != nil || listed.ID != "venue-a:option:BTC-USD:BTC:20261014T0800Z:73000:C" {
		t.Fatalf("listing: %s, %v", listed.ID, err)
	}
	if diffs, err := venue.Compare(listed, at(10, 13)); err != nil || len(diffs) != 0 {
		t.Errorf("a listing built from the series agrees with it: %v, %v", diffs, err)
	}
	offHour := listed
	offHour.Expiry = offHour.Expiry.Add(time.Hour)
	if diffs, err := venue.Compare(offHour, at(10, 13)); err != nil || len(diffs) != 1 || !strings.HasPrefix(diffs[0], "expiry_time:") {
		t.Errorf("expiry time difference: %v, %v", diffs, err)
	}
	listed.PriceTicks.Steps = nil
	if diffs, err := venue.Compare(listed, at(10, 13)); err != nil || len(diffs) != 1 || !strings.HasPrefix(diffs[0], "price_ticks:") {
		t.Errorf("tick difference: %v, %v", diffs, err)
	}
	perp, _, _ := venue.InstrumentAt(perpID, at(10, 13))
	perp.Extensions = map[string]string{"venue_only": "x"}
	if diffs, err := venue.Compare(perp, at(10, 13)); err != nil || len(diffs) != 0 {
		t.Errorf("extensions are not compared: %v, %v", diffs, err)
	}
	perp.MinQuantity = decimal.MustParse("0.002")
	if diffs, _ := venue.Compare(perp, at(10, 13)); len(diffs) != 1 || !strings.HasPrefix(diffs[0], "min_quantity:") {
		t.Errorf("min quantity difference: %v", diffs)
	}
	if _, err := venue.Compare(perp, at(8, 1)); err != nil {
		t.Errorf("compare against the earlier window: %v", err)
	}
}

func TestBook(t *testing.T) {
	venue := decode(t, files())
	book, err := NewBook(venue)
	if err != nil {
		t.Fatal(err)
	}
	if spec, _, err := book.InstrumentAt(perpID, at(10, 13)); err != nil || spec.Symbol != "BTCUSDT" {
		t.Errorf("book lookup: %v", err)
	}
	if _, _, err := book.InstrumentAt("venue-b:spot:BTC-USD", at(10, 13)); !errors.Is(err, ErrMissing) {
		t.Errorf("unknown venue: %v", err)
	}
	if ids := book.Venues(); len(ids) != 1 || ids[0] != "venue-a" {
		t.Errorf("Venues = %v", ids)
	}
	if _, err := NewBook(venue, decode(t, files())); !errors.Is(err, ErrInvalid) {
		t.Errorf("duplicate venue: %v", err)
	}
}

func TestDecodeRejectsBadData(t *testing.T) {
	tests := map[string]func(map[string][]byte){
		"missing file":            func(f map[string][]byte) { delete(f, "fees.json") },
		"unexpected file":         func(f map[string][]byte) { f["notes.json"] = []byte(`{}`) },
		"field in the wrong file": func(f map[string][]byte) { f["fees.json"] = []byte(`{"fees": [], "assets": []}`) },
		"unknown field":           func(f map[string][]byte) { f["fees.json"] = []byte(`{"fees": [], "extra": 1}`) },
		"trailing data":           func(f map[string][]byte) { f["fees.json"] = []byte(`{"fees": []} {}`) },
		"bare number decimal": func(f map[string][]byte) {
			f["fees.json"] = []byte(strings.Replace(feesJSON, `"0.0005"`, `0.0005`, 1))
		},
		"overlapping windows": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.Replace(instrumentsJSON, `"to": "2026-09-01T00:00:00Z"`, `"to": "2026-09-02T00:00:00Z"`, 1))
		},
		"open window before another": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.Replace(instrumentsJSON, `"to": "2026-09-01T00:00:00Z", `, ``, 1))
		},
		"unknown source": func(f map[string][]byte) {
			f["fees.json"] = []byte(strings.Replace(feesJSON, `"source": "fees"`, `"source": "blog"`, 1))
		},
		"unknown basis": func(f map[string][]byte) {
			f["fees.json"] = []byte(strings.Replace(feesJSON, `"basis": "observed", "source": "fees"`, `"basis": "rumoured", "source": "fees"`, 1))
		},
		"key differs from ID": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.Replace(instrumentsJSON, `"venue-a:perpetual:BTC-USDT:USDT": [`, `"venue-a:perpetual:BTC-USDT:BTC": [`, 1))
		},
		"terms name another venue": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.ReplaceAll(instrumentsJSON, `"venue-a:perpetual:BTC-USDT:USDT"`, `"venue-b:perpetual:BTC-USDT:USDT"`))
			f["instruments.json"] = []byte(strings.ReplaceAll(string(f["instruments.json"]), `"venue": "venue-a", "segment": "perps"`, `"venue": "venue-b", "segment": "perps"`))
			f["fees.json"] = []byte(strings.Replace(feesJSON, `"venue-a:perpetual:BTC-USDT:USDT"`, `"venue-b:perpetual:BTC-USDT:USDT"`, 1))
		},
		"settle asset not listed": func(f map[string][]byte) {
			f["venue.json"] = []byte(strings.Replace(venueJSON, `{"code": "USDT", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api"},`, ``, 1))
		},
		"unknown segment": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.ReplaceAll(instrumentsJSON, `"segment": "perps"`, `"segment": "swaps"`))
		},
		"selector with two forms": func(f map[string][]byte) {
			f["fees.json"] = []byte(strings.Replace(feesJSON, `{"segment": "perps", "settle": ["USDT"]}`, `{"segment": "perps", "series": ["venue-a:option:BTC-USD:BTC"]}`, 1))
		},
		"fee as a percentage": func(f map[string][]byte) {
			f["fees.json"] = []byte(strings.Replace(feesJSON, `"taker": "0.0005"`, `"taker": "0.05"`, 1))
		},
		"invalid spec": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.Replace(instrumentsJSON, `"price_ticks": {"size": "0.1"}`, `"price_ticks": {"size": "0"}`, 1))
		},
		"window not in UTC": func(f map[string][]byte) {
			f["instruments.json"] = []byte(strings.Replace(instrumentsJSON, `"from": "2026-09-01T00:00:00Z"`, `"from": "2026-09-01T05:30:00+05:30"`, 1))
		},
		"bad retrieval date": func(f map[string][]byte) {
			f["venue.json"] = []byte(strings.Replace(venueJSON, `"retrieved": "2026-10-13"}`, `"retrieved": "13/10/2026"}`, 1))
		},
		"duplicate source": func(f map[string][]byte) {
			f["venue.json"] = []byte(strings.Replace(venueJSON, `{"id": "fees"`, `{"id": "api"`, 1))
		},
		"invalid calendar": func(f map[string][]byte) {
			f["venue.json"] = []byte(strings.Replace(venueJSON, `{"kind": "continuous"}`, `{"kind": "sessions"}`, 1))
		},
	}
	for name, mutate := range tests {
		f := files()
		mutate(f)
		if _, err := DecodeVenue(f); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
