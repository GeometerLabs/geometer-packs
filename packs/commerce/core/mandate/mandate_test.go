package mandate

import (
	"testing"
	"time"

	"github.com/GeometerLabs/commerce/core/money"
)

func TestVerifyFailClosedOnEmptySessionAndAllowlists(t *testing.T) {
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	base := Mandate{
		MandateID:         "mnd-1",
		Scheme:            SchemeAP2VC,
		Issuer:            "did:web:wallet.example",
		Audience:          "store-1",
		Currency:          money.INR,
		MaxAmountMinor:    500000,
		NotBefore:         now.Add(-time.Minute),
		ExpiresAt:         now.Add(time.Hour),
		BoundSessionID:    "sess-bound",
		SignatureVerified: true,
	}

	// Empty ctx.SessionID must fail when BoundSessionID is set.
	res := Verify(base, CheckContext{
		StoreID:         "store-1",
		SessionID:       "",
		Currency:        money.INR,
		GrandTotalMinor: 100000,
		Now:             now,
	})
	if res.OK || res.RefusalCode != "mandate_invalid" {
		t.Fatalf("expected mandate_invalid when SessionID is empty, got %+v", res)
	}

	// Empty ctx.SKUs must fail when AllowedSKUs is non-empty.
	mSKU := base
	mSKU.BoundSessionID = ""
	mSKU.AllowedSKUs = []string{"TEE-1"}
	resSKU := Verify(mSKU, CheckContext{
		StoreID:         "store-1",
		Currency:        money.INR,
		GrandTotalMinor: 100000,
		Now:             now,
	})
	if resSKU.OK || resSKU.RefusalCode != "mandate_invalid" {
		t.Fatalf("expected mandate_invalid when SKUs is empty and AllowedSKUs non-empty, got %+v", resSKU)
	}

	// Empty ctx.Categories must fail when AllowedCategories is non-empty.
	mCat := base
	mCat.BoundSessionID = ""
	mCat.AllowedCategories = []string{"apparel"}
	resCat := Verify(mCat, CheckContext{
		StoreID:         "store-1",
		Currency:        money.INR,
		GrandTotalMinor: 100000,
		Now:             now,
	})
	if resCat.OK || resCat.RefusalCode != "mandate_invalid" {
		t.Fatalf("expected mandate_invalid when Categories is empty and AllowedCategories non-empty, got %+v", resCat)
	}
}
