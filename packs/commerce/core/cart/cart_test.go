package cart

import (
	"math"
	"testing"

	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/money"
)

func TestCheckedMathAndOverflow(t *testing.T) {
	if _, ok := SafeAddInt64(math.MaxInt64, 1); ok {
		t.Fatal("expected SafeAddInt64 overflow")
	}
	if _, ok := SafeAddInt64(math.MinInt64, -1); ok {
		t.Fatal("expected SafeAddInt64 underflow")
	}
	if _, ok := SafeSubInt64(math.MinInt64, 1); ok {
		t.Fatal("expected SafeSubInt64 underflow")
	}
	if _, ok := SafeMulInt64(math.MaxInt64/2+1, 2); ok {
		t.Fatal("expected SafeMulInt64 overflow")
	}
	if v, ok := SafeMulInt64(math.MinInt64, 1); !ok || v != math.MinInt64 {
		t.Fatalf("SafeMulInt64(MinInt64, 1) = (%d, %v)", v, ok)
	}
	if _, ok := SafeMulInt64(math.MinInt64, -1); ok {
		t.Fatal("expected SafeMulInt64(MinInt64, -1) overflow")
	}

	// MulDivBpsCeil should handle large amounts without intermediate overflow!
	v, ok := MulDivBpsCeil(math.MaxInt64, 200)
	if !ok || v <= 0 {
		t.Fatalf("expected valid 2%% of MaxInt64 without intermediate overflow, got (%d, %v)", v, ok)
	}
	// Overflow when bps > 10000 pushes result past MaxInt64.
	if _, ok := MulDivBpsCeil(math.MaxInt64, 20000); ok {
		t.Fatal("expected MulDivBpsCeil overflow for 200% of MaxInt64")
	}

	// EstimateFeeMinor saturates fail-closed on overflow.
	feeModel := GatewayFeeModel{Gateway: "test", MDRBps: 20000, FixedMinor: 100, GSTOnFeeBps: 1800}
	if _, err := feeModel.EstimateFeeMinorChecked(math.MaxInt64); err == nil {
		t.Fatal("expected EstimateFeeMinorChecked overflow error")
	}
	if got := feeModel.EstimateFeeMinor(math.MaxInt64); got != math.MaxInt64 {
		t.Fatalf("expected fail-closed MaxInt64 saturation, got %d", got)
	}
}

func TestCanonicalizeItemsAndQuoteOverflow(t *testing.T) {
	merged, err := CanonicalizeItems([]LineRequest{
		{SKU: "B", Quantity: 2},
		{SKU: "A", Quantity: 1},
		{SKU: "A", Quantity: 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 2 || merged[0].SKU != "A" || merged[0].Quantity != 4 || merged[1].SKU != "B" || merged[1].Quantity != 2 {
		t.Fatalf("unexpected canonical items: %+v", merged)
	}
	if _, err := CanonicalizeItems([]LineRequest{{SKU: "A", Quantity: math.MaxInt64}, {SKU: "A", Quantity: 1}}); err == nil {
		t.Fatal("expected quantity overflow merging duplicate SKUs")
	}

	prods := map[string]catalog.Product{
		"BIG": {
			SKU:            "BIG",
			Currency:       money.INR,
			UnitPriceMinor: math.MaxInt64 / 2,
			UnitCostMinor:  100,
			CostConfigured: true,
			EnableCheckout: true,
		},
	}
	if _, err := ComputeQuote(money.INR, prods, []LineRequest{{SKU: "BIG", Quantity: 3}}, nil, 0, nil, ShippingSpec{}, GatewayFeeModel{}); err == nil {
		t.Fatal("expected ComputeQuote overflow error")
	}
}

func TestArbitrageSharedHelpers(t *testing.T) {
	orig := Quote{GrossItemTotalMinor: 300000, TotalDiscountMinor: 50000, NetRealizationMinor: 240000}
	rem := Quote{GrossItemTotalMinor: 100000, TotalDiscountMinor: 0, NetRealizationMinor: 95000}
	refund, retained := RepricePartialCancel(orig, rem)
	if refund != 150000 || retained != 90000 {
		t.Fatalf("RepricePartialCancel = (%d, %d), want (150000, 90000)", refund, retained)
	}

	reorder := Quote{
		GrossItemTotalMinor:  100000,
		TotalDiscountMinor:   10000,
		GrandTotalMinor:      105800,
		ShippingChargedMinor: 5000,
		ShippingSubsidyMinor: 3000,
	}
	fee := GatewayFeeModel{Gateway: "test", MDRBps: 200, GSTOnFeeBps: 1800}
	netDelta, used := StoreCreditReorderNetDelta(reorder, 100000, 100000, fee, 8000)
	// reorderItemNet=90000, used=90000, cashTopUp=15800, fee=316+57=373
	// netDelta = (90000 - 100000) + 5000 - 3000 - 373 - 8000 = -16373
	if used != 90000 || netDelta != -16373 {
		t.Fatalf("StoreCreditReorderNetDelta = (%d, %d), want (-16373, 90000)", netDelta, used)
	}
}
