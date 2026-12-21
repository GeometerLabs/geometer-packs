package promo

import (
	"math"
	"strings"
	"testing"

	"github.com/GeometerLabs/commerce/core/cart"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/money"
)

func TestSolveExhaustiveFindsMarginLeakAndNonFinding(t *testing.T) {
	prods := []catalog.Product{
		{
			SKU:            "TEE-BLK-M",
			Title:          "Cotton Tee",
			Currency:       money.INR,
			UnitPriceMinor: 100000, // ₹1000
			UnitCostMinor:  70000,  // ₹700
			CostConfigured: true,
			MinMarginMinor: 10000, // ₹100 => floor ₹800
			TaxRateBps:     1200,
			StockAvailable: 100,
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: true,
		},
	}
	ship := cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 8000}
	fee := cart.GatewayFeeModel{Gateway: "razorpay", MDRBps: 200, GSTOnFeeBps: 1800}

	// Planted leak: stackable 20% coupon + free shipping pushes net realization below ₹800 floor.
	leakyRules := []Rule{
		{ID: "WELCOME20", Kind: KindPercentOff, PercentBps: 2000, Stackable: true},
		{ID: "FREESHIP", Kind: KindFreeShipping, Stackable: true},
	}
	rep := SolveExhaustive(money.INR, prods, leakyRules, ship, fee, 5)
	if rep.State != StateCounterexample || rep.CounterexamplesFound == 0 {
		t.Fatalf("expected counterexample, got state=%s count=%d", rep.State, rep.CounterexamplesFound)
	}

	// Leak-free: single 5% coupon keeps realization well above floor.
	safeRules := []Rule{
		{ID: "SAVE5", Kind: KindPercentOff, PercentBps: 500, Stackable: false},
	}
	rep2 := SolveExhaustive(money.INR, prods, safeRules, cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 5000}, fee, 5)
	if rep2.State != StateBoundedNonFinding || rep2.CounterexamplesFound != 0 {
		t.Fatalf("expected bounded_non_finding, got state=%s count=%d", rep2.State, rep2.CounterexamplesFound)
	}

	// Normalizing maxQty <= 0 must appear as 10 in UntestedBoundaries.
	rep3 := SolveExhaustive(money.INR, prods, safeRules, cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 5000}, fee, 0)
	if len(rep3.UntestedBoundaries) == 0 || !strings.Contains(rep3.UntestedBoundaries[0], "up to quantity 10") {
		t.Fatalf("expected normalized quantity 10 in UntestedBoundaries, got %+v", rep3.UntestedBoundaries)
	}
}

func TestEvaluateRejectsNonPositiveQtyOverflowAndTrimsPerRuleHighestSKUFirst(t *testing.T) {
	prods := map[string]catalog.Product{
		"SKU-A": {SKU: "SKU-A", Currency: money.INR, UnitPriceMinor: 10000, EnableCheckout: true},
		"SKU-Z": {SKU: "SKU-Z", Currency: money.INR, UnitPriceMinor: 10000, EnableCheckout: true},
	}

	// Reject non-positive quantity.
	evNeg := Evaluate(prods, []cart.LineRequest{{SKU: "SKU-A", Quantity: -1}}, []Rule{{ID: "R1", Kind: KindPercentOff, PercentBps: 1000}}, 0)
	if !evNeg.StackForbidden {
		t.Fatal("expected Evaluate to reject negative quantity")
	}

	// Reject overflow in line gross.
	evOvf := Evaluate(map[string]catalog.Product{
		"BIG": {SKU: "BIG", Currency: money.INR, UnitPriceMinor: math.MaxInt64 / 2},
	}, []cart.LineRequest{{SKU: "BIG", Quantity: 3}}, []Rule{{ID: "R1", Kind: KindPercentOff, PercentBps: 1000}}, 0)
	if !evOvf.StackForbidden {
		t.Fatal("expected Evaluate to fail closed on gross overflow")
	}

	// Two stackable rules: R1 gives 10% (1000 each) uncapped; R2 gives 20% (2000 each = 4000 total) capped at 2500.
	// Excess of R2 (1500) must be trimmed from R2's highest-SKU line first (SKU-Z: 2000->500, SKU-A: 2000 untouched),
	// without ever reducing R1's discounts!
	// Final expected: SKU-A = 1000 + 2000 = 3000; SKU-Z = 1000 + 500 = 1500.
	rules := []Rule{
		{ID: "R1", Kind: KindPercentOff, PercentBps: 1000, Stackable: true},
		{ID: "R2", Kind: KindPercentOff, PercentBps: 2000, MaxDiscountMinor: 2500, Stackable: true},
	}
	items := []cart.LineRequest{{SKU: "SKU-A", Quantity: 1}, {SKU: "SKU-Z", Quantity: 1}}
	ev := Evaluate(prods, items, rules, 0)
	if ev.StackForbidden {
		t.Fatalf("unexpected forbidden: %s", ev.ForbiddenReason)
	}
	if ev.LineDiscounts["SKU-A"] != 3000 || ev.LineDiscounts["SKU-Z"] != 1500 {
		t.Fatalf("expected SKU-A=3000 SKU-Z=1500, got %+v", ev.LineDiscounts)
	}
}
