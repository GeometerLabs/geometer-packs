// From dedun/core/refdata/collateral_test.go, 5 Dec 2026; changes: module path renamed.

package refdata

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// classified is venueJSON with asset classes, a peg and margin terms on the
// perpetuals segment.
func classified() map[string][]byte {
	f := files()
	v := strings.Replace(venueJSON,
		`{"id": "perps", "name": "Perpetuals"}`,
		`{"id": "perps", "name": "Perpetuals", "margin": [
		  {"from": "2026-01-01T00:00:00Z", "to": "2026-09-01T00:00:00Z", "basis": "assumed", "source": "api", "value": {"modes": ["cross"]}},
		  {"from": "2026-09-01T00:00:00Z", "basis": "observed", "source": "api", "value": {"modes": ["cross", "isolated"]}}]}`, 1)
	v = strings.Replace(v,
		`{"code": "USDT", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api"}`,
		`{"code": "USDT", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api", "class": "fiat_stablecoin", "class_source": "api", "peg": {"asset": "USD", "redemption": "1"}}`, 1)
	v = strings.Replace(v,
		`{"code": "BTC", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api"}`,
		`{"code": "BTC", "ledger": {"places": 8, "mode": "to_nearest_even"}, "source": "api", "class": "coin", "class_source": "api"}`, 1)
	f["venue.json"] = []byte(v)
	return f
}

func TestAssetClassesAndPegsAreData(t *testing.T) {
	venue := decode(t, classified())
	usdt, err := venue.Asset("USDT")
	if err != nil || usdt.Class != ClassFiatStablecoin || usdt.Peg == nil || usdt.Peg.Asset != "USD" || usdt.Peg.Redemption.String() != "1" {
		t.Fatalf("USDT = %+v, %v", usdt, err)
	}
	if btc, _ := venue.Asset("BTC"); btc.Class != ClassCoin || btc.Peg != nil {
		t.Errorf("BTC = %+v", btc)
	}
	for _, c := range AssetClasses() {
		if !c.Valid() {
			t.Errorf("%s is listed but not valid", c)
		}
	}
	if AssetClass("lst").Valid() {
		t.Error("an unlisted class is valid")
	}
}

func TestMarginTermsAreDatedPerSegment(t *testing.T) {
	venue := decode(t, classified())
	early, p, err := venue.MarginAt("perps", time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || early.Offers(MarginIsolated) || !early.Offers(MarginCross) || p.Basis != Assumed {
		t.Fatalf("before the change: %+v %+v %v", early, p, err)
	}
	late, p, err := venue.MarginAt("perps", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || !late.Offers(MarginIsolated) || late.Offers(MarginPortfolio) || p.Basis != Observed {
		t.Fatalf("after the change: %+v %+v %v", late, p, err)
	}
	if _, _, err := venue.MarginAt("options", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)); !errors.Is(err, ErrMissing) {
		t.Errorf("a segment without margin terms: %v", err)
	}
	if _, _, err := venue.MarginAt("", time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)); !errors.Is(err, ErrMissing) {
		t.Errorf("a segmented venue has no venue-wide terms: %v", err)
	}
}

func TestCollateralAttributesAreValidated(t *testing.T) {
	tests := map[string]func(string) string{
		"unknown class": func(v string) string { return strings.Replace(v, `"class": "coin"`, `"class": "lst"`, 1) },
		"class without a source": func(v string) string {
			return strings.Replace(v, `"class": "coin", "class_source": "api"`, `"class": "coin"`, 1)
		},
		"class cites an unknown source": func(v string) string {
			return strings.Replace(v, `"class": "coin", "class_source": "api"`, `"class": "coin", "class_source": "blog"`, 1)
		},
		"stablecoin without a peg": func(v string) string {
			return strings.Replace(v, `, "peg": {"asset": "USD", "redemption": "1"}`, ``, 1)
		},
		"coin with a peg": func(v string) string {
			return strings.Replace(v, `"class": "coin", "class_source": "api"`, `"class": "coin", "class_source": "api", "peg": {"asset": "USD", "redemption": "1"}`, 1)
		},
		"peg to itself": func(v string) string {
			return strings.Replace(v, `"peg": {"asset": "USD"`, `"peg": {"asset": "USDT"`, 1)
		},
		"zero redemption": func(v string) string {
			return strings.Replace(v, `"redemption": "1"`, `"redemption": "0"`, 1)
		},
		"unknown margin mode": func(v string) string { return strings.Replace(v, `"modes": ["cross"]`, `"modes": ["hedge"]`, 1) },
		"mode listed twice": func(v string) string {
			return strings.Replace(v, `"modes": ["cross"]`, `"modes": ["cross", "cross"]`, 1)
		},
		"no mode": func(v string) string { return strings.Replace(v, `"modes": ["cross"]`, `"modes": []`, 1) },
		"venue terms beside segments": func(v string) string {
			return strings.Replace(v, `"assets": [`, `"margin": [{"from": "2026-01-01T00:00:00Z", "basis": "assumed", "source": "api", "value": {"modes": ["cross"]}}], "assets": [`, 1)
		},
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			f := classified()
			before := string(f["venue.json"])
			f["venue.json"] = []byte(edit(before))
			if string(f["venue.json"]) == before {
				t.Fatal("the edit changed nothing")
			}
			if _, err := DecodeVenue(f); !errors.Is(err, ErrInvalid) {
				t.Fatalf("err = %v, want ErrInvalid", err)
			}
		})
	}
}
