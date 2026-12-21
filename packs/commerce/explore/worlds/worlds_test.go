package worlds

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

func runSchedule(t *testing.T, w geoadapter.World, choices []string) []geoadapter.ObservationSpec {
	t.Helper()
	ctx := geocontracts.ExecutionContextTestTrial{Trial: "unit", Generation: geocontracts.Ptr(uint64(1))}
	if err := w.Reset(ctx); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	var allObs []geoadapter.ObservationSpec
	for i, ch := range choices {
		offer := w.Offer()
		found := false
		for _, alt := range offer.Eligible {
			if alt.Id == ch {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("step %d: choice %q not offered (eligible=%d)", i, ch, len(offer.Eligible))
		}
		res := w.Apply("d", ch)
		allObs = append(allObs, res.Observations...)
	}
	return allObs
}

func TestPromoArbitrageCleanAndBrokenVariants(t *testing.T) {
	// Clean schedule: zero violations.
	clean := NewPromoArbitrageWorld(PromoArbitrageConfig{})
	defer clean.Close()
	obs := runSchedule(t, clean, []string{
		"observer/audit-catalog",
		"buyer/buy-bundle",
		"buyer/cancel-item-b",
		"buyer/return-a-credit",
		"buyer/double-dip-cash-refund",
		"buyer/reorder-with-credit",
	})
	if len(obs) != 0 {
		t.Fatalf("expected 0 violations in clean promo-arbitrage, got %+v", obs)
	}

	// Broken variant 1: skip-bundle-reprice violates margin_floor_after_sequence.
	bugReprice := NewPromoArbitrageWorld(PromoArbitrageConfig{Bug: "skip-bundle-reprice"})
	defer bugReprice.Close()
	obs = runSchedule(t, bugReprice, []string{
		"buyer/buy-bundle",
		"buyer/cancel-item-b",
	})
	if len(obs) == 0 || obs[0].Values["rule"].Str != "margin_floor_after_sequence" {
		t.Fatalf("expected margin_floor_after_sequence violation, got %+v", obs)
	}

	// Broken variant 2: allow-credit-and-refund violates refund_credit_mutual_exclusion.
	bugDoubleDip := NewPromoArbitrageWorld(PromoArbitrageConfig{Bug: "allow-credit-and-refund"})
	defer bugDoubleDip.Close()
	obs = runSchedule(t, bugDoubleDip, []string{
		"buyer/buy-bundle",
		"buyer/return-a-credit",
		"buyer/double-dip-cash-refund",
	})
	if len(obs) == 0 || obs[0].Values["rule"].Str != "refund_credit_mutual_exclusion" {
		t.Fatalf("expected refund_credit_mutual_exclusion violation, got %+v", obs)
	}
}

func TestPromoArbitrageConfigModeDetectsReturnCreditReorderArbitrage(t *testing.T) {
	dir := t.TempDir()
	// Single orders pass margin floor (100000 - 10000 - 8000 - 2380 = 79620 >= 78000),
	// but buy -> return(store_credit) -> reorder(CREDIT10) loses two shipping subsidies
	// plus gateway fee, dropping cumulative net realization below 78000.
	cfgJSON := `{
  "store_id": "store-seq-test",
  "merchant": "Seq Merchant",
  "mode": "shadow",
  "policy": {
    "store_id": "store-seq-test",
    "currency": "INR",
    "max_order_notional_minor": 50000000,
    "approval_threshold_minor": 10000000,
    "reservation_ttl_seconds": 300,
    "max_holds_per_agent": 5,
    "agentic_stock_pool_bps": 10000,
    "max_requests_per_minute": 1000,
    "max_discount_share_bps": 4000,
    "require_cost_basis": true,
    "require_mandate": false,
    "allow_store_credit": true
  },
  "seller_terms": {
    "return_window_days": 7,
    "return_shipping_payer": "buyer",
    "cancellation_cutoff": "before_dispatch",
    "warranty_summary": "30-day warranty",
    "tos_url": "https://example.test/tos",
    "tos_content_sha256": "1111222233334444555566667777888899990000aaaabbbbccccddddeeeeffff"
  },
  "shipping": { "charged_minor": 0, "cost_minor": 8000 },
  "fee_model": { "gateway": "shadowpay", "mdr_bps": 200, "gst_on_fee_bps": 1800 },
  "products": [
    {
      "sku": "TEE-01",
      "title": "Tee",
      "category": "apparel",
      "currency": "INR",
      "unit_price_minor": 100000,
      "unit_cost_minor": 68000,
      "cost_configured": true,
      "min_margin_minor": 10000,
      "tax_rate_bps": 1200,
      "stock_available": 20,
      "availability": "in_stock",
      "enable_search": true,
      "enable_checkout": true
    }
  ],
  "promos": [
    {
      "id": "CREDIT10",
      "code": "CREDIT10",
      "kind": "percent_off",
      "percent_bps": 1000,
      "stackable": false
    }
  ]
}`
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	w := NewPromoArbitrageWorld(PromoArbitrageConfig{ConfigPath: cfgPath})
	defer w.Close()
	obs := runSchedule(t, w, []string{
		"buyer/buy-bundle",
		"buyer/cancel-item-b",
		"buyer/return-a-credit",
		"buyer/reorder-with-credit",
	})
	if len(obs) == 0 || obs[0].Values["rule"].Str != "margin_floor_after_sequence" {
		t.Fatalf("expected margin_floor_after_sequence on config arbitrage loop, got %+v", obs)
	}
}

func TestCheckoutRaceCleanAndBrokenVariants(t *testing.T) {
	// Clean lost-ack + TTL + concurrent s2 + webhook/support race: zero violations.
	clean := NewCheckoutRaceWorld(CheckoutRaceConfig{})
	defer clean.Close()
	obs := runSchedule(t, clean, []string{
		"s1/reserve",
		"s1/checkout+lost-ack",
		"timer/ttl-expire",
		"s2/checkout",
		"s1/retry",
		"reconciler/reconcile",
		"support/refund+lost-ack",
		"webhook/charge-refunded",
		"support/retry-refund",
	})
	if len(obs) != 0 {
		t.Fatalf("expected 0 violations in clean checkout-race, got %+v", obs)
	}

	// Broken variant: skip-claim-lock triggers no_double_capture / no_last_unit_oversell and no_double_refund.
	broken := NewCheckoutRaceWorld(CheckoutRaceConfig{Bug: "skip-claim-lock"})
	defer broken.Close()
	obs = runSchedule(t, broken, []string{
		"s1/reserve",
		"s1/checkout+lost-ack",
		"s2/checkout",
		"support/refund+lost-ack",
		"support/retry-refund",
	})
	seen := map[string]bool{}
	for _, o := range obs {
		seen[o.Values["rule"].Str] = true
	}
	if !seen["no_last_unit_oversell"] || !seen["no_double_refund"] {
		t.Fatalf("expected no_last_unit_oversell and no_double_refund, got %+v", obs)
	}
}
