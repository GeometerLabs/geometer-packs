package money

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/commerce/core/decimal"
)

func TestMinorUnitsCurrencies(t *testing.T) {
	inr, err := FromMinorUnits(INR, 149950)
	if err != nil {
		t.Fatalf("FromMinorUnits INR: %v", err)
	}
	if inr.String() != "1499.50 INR" {
		t.Fatalf("got %q, want 1499.50 INR", inr.String())
	}
	minor, err := inr.MinorUnits(decimal.ToNearestEven)
	if err != nil || minor != 149950 {
		t.Fatalf("MinorUnits = %d, err = %v; want 149950", minor, err)
	}

	jpy, err := FromMinorUnits(JPY, 3500)
	if err != nil {
		t.Fatalf("FromMinorUnits JPY: %v", err)
	}
	if jpy.String() != "3500 JPY" {
		t.Fatalf("got %q, want 3500 JPY", jpy.String())
	}
	jpyMinor, err := jpy.MinorUnits(decimal.ToNearestEven)
	if err != nil || jpyMinor != 3500 {
		t.Fatalf("MinorUnits JPY = %d, err = %v; want 3500", jpyMinor, err)
	}

	usd := MustFromMinorUnits(USD, 1999)
	if _, err := inr.Add(usd); !errors.Is(err, ErrAssetMismatch) {
		t.Fatalf("expected ErrAssetMismatch, got %v", err)
	}
}
