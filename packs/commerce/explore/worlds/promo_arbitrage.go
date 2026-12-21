// Package worlds implements deterministic geo/2 state-space worlds driving real
// Geometer Commerce packages (core/cart, core/promo, core/guard, core/claim,
// app/internal/engine, app/internal/store, adapters/payments/shadowpay).
package worlds

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/GeometerLabs/commerce/app/explorebridge"
	"github.com/GeometerLabs/commerce/core/attest"
	"github.com/GeometerLabs/commerce/core/cart"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/guard"
	"github.com/GeometerLabs/commerce/core/mandate"
	"github.com/GeometerLabs/commerce/core/money"
	"github.com/GeometerLabs/commerce/core/promo"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

// PromoArbitrageConfig configures the multi-step promo & return arbitrage world.
type PromoArbitrageConfig struct {
	// Bug optionally injects a deliberate negative-test flaw:
	//   ""                       - clean (all invariants hold on default catalog)
	//   "skip-bundle-reprice"    - partial cancel refunds gross item B without clawing back bundle threshold discount
	//   "allow-credit-and-refund"- bypasses refund-vs-store-credit mutual exclusion
	Bug string
	// ConfigPath optionally loads a merchant workspace config.json (or dir)
	// so `geometer-commerce check --sequences` can explore a live policy.
	ConfigPath string
}

// PromoArbitrageWorld models a multi-step retail sequence over real core/cart,
// core/promo, core/guard, and Engine:
//
//	buy bundle (A+B with stacked/threshold coupon)
//	  -> cancel item B (with or without bundle reprice)
//	  -> return item A for store credit (or attempt cash+credit double dip)
//	  -> reorder item A using store credit + reorder coupon
//
// An independent background actor (`observer`) performs disjoint read-only
// catalog audits so source-set DPOR prunes redundant interleavings and
// `--shrink` demonstrates trace minimization.
type PromoArbitrageWorld struct {
	cfg PromoArbitrageConfig

	// Static scenario parameters loaded once per Reset.
	currency    money.Currency
	policy      guard.Policy
	sellerTerms attest.PolicySnapshot
	shipping    cart.ShippingSpec
	feeModel    cart.GatewayFeeModel
	products    []catalog.Product
	prodMap     map[string]catalog.Product
	promos      []promo.Rule
	skuA        string
	skuB        string
	bundleCodes []string
	reorderCode string
	configMode  bool

	// Per-trial runtime state reset cleanly on every Reset().
	h                 *explorebridge.Harness
	buyerStep         int
	observerStep      int
	boughtBundle      bool
	orderID           string
	orderQuote        cart.Quote
	cancelledB        bool
	returnedACredit   bool
	returnedACash     bool
	attemptedCashDip  bool
	reordered         bool
	creditBalance     int64
	creditIssued      int64
	cashRefunded      int64
	cumNetRealized    int64
	cumFloorDelivered int64
}

// NewPromoArbitrageWorld constructs a PromoArbitrageWorld.
func NewPromoArbitrageWorld(cfg PromoArbitrageConfig) *PromoArbitrageWorld {
	return &PromoArbitrageWorld{cfg: cfg}
}

func (w *PromoArbitrageWorld) loadScenarioSpec() error {
	if w.cfg.ConfigPath != "" {
		loaded, err := explorebridge.LoadConfigFile(w.cfg.ConfigPath)
		if err != nil {
			return err
		}
		w.configMode = true
		w.currency = loaded.Policy.Currency
		w.policy = loaded.Policy
		w.policy.RequireMandate = false
		w.policy.AgenticStockPoolBps = 10000
		w.policy.MaxRequestsPerMinute = 10000
		w.sellerTerms = loaded.SellerTerms
		w.shipping = loaded.Shipping
		w.feeModel = loaded.FeeModel
		w.products = nil
		w.prodMap = make(map[string]catalog.Product)
		for _, p := range loaded.Products {
			if !p.EnableCheckout || !p.CostConfigured {
				continue
			}
			if p.StockAvailable < 10 {
				p.StockAvailable = 20
			}
			w.products = append(w.products, p)
			w.prodMap[p.SKU] = p
		}
		sort.Slice(w.products, func(i, j int) bool { return w.products[i].UnitPriceMinor < w.products[j].UnitPriceMinor })
		if len(w.products) == 0 {
			return fmt.Errorf("config %s has no checkout-enabled cost-configured products", w.cfg.ConfigPath)
		}
		w.skuA = w.products[0].SKU
		if len(w.products) > 1 {
			w.skuB = w.products[len(w.products)-1].SKU
		} else {
			w.skuB = w.skuA
		}
		w.promos = append([]promo.Rule(nil), loaded.Promos...)
		w.bundleCodes = nil
		w.reorderCode = ""
		// Pick threshold/bundle promos for initial bundle purchase and a coupon for reorder.
		var stackableBundle []string
		for _, r := range w.promos {
			code := r.Code
			if code == "" {
				code = r.ID
			}
			if r.MinSubtotalMinor > 0 || r.Kind == promo.KindFlatOff || r.Kind == promo.KindB2BSlab {
				if r.Stackable {
					stackableBundle = append(stackableBundle, code)
				} else if len(w.bundleCodes) == 0 {
					w.bundleCodes = []string{code}
				}
			}
			if (r.Kind == promo.KindPercentOff || r.Kind == promo.KindFlatOff) && w.reorderCode == "" {
				w.reorderCode = code
			}
		}
		if len(stackableBundle) > 0 {
			w.bundleCodes = stackableBundle
		} else if len(w.bundleCodes) == 0 && len(w.promos) > 0 {
			code := w.promos[0].Code
			if code == "" {
				code = w.promos[0].ID
			}
			w.bundleCodes = []string{code}
		}
		return nil
	}

	w.configMode = false
	w.currency = money.INR
	w.products = []catalog.Product{
		{
			SKU:            "SKU-A",
			Title:          "Organic Cotton Tee",
			Category:       "apparel",
			Currency:       money.INR,
			UnitPriceMinor: 100000, // ₹1,000
			UnitCostMinor:  60000,  // ₹600
			CostConfigured: true,
			MinMarginMinor: 10000, // ₹100 -> floor ₹700
			TaxRateBps:     1200,
			StockAvailable: 20,
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: true,
		},
		{
			SKU:            "SKU-B",
			Title:          "Selvedge Denim Jacket",
			Category:       "outerwear",
			Currency:       money.INR,
			UnitPriceMinor: 200000, // ₹2,000
			UnitCostMinor:  120000, // ₹1,200
			CostConfigured: true,
			MinMarginMinor: 20000, // ₹200 -> floor ₹1,400
			TaxRateBps:     1200,
			StockAvailable: 20,
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: true,
		},
	}
	w.prodMap = map[string]catalog.Product{
		"SKU-A": w.products[0],
		"SKU-B": w.products[1],
	}
	w.skuA = "SKU-A"
	w.skuB = "SKU-B"
	w.promos = []promo.Rule{
		{
			ID:               "BUNDLE25",
			Code:             "BUNDLE25",
			Kind:             promo.KindFlatOff,
			FlatMinor:        50000, // ₹500 off orders >= ₹2,500
			MinSubtotalMinor: 250000,
			Stackable:        true,
		},
		{
			ID:               "REORDER10",
			Code:             "REORDER10",
			Kind:             promo.KindPercentOff,
			PercentBps:       1000, // 10% off
			ExclusivityGroup: "coupons",
			Stackable:        false,
		},
	}
	w.bundleCodes = []string{"BUNDLE25"}
	w.reorderCode = "REORDER10"
	w.shipping = cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 8000}
	w.feeModel = cart.GatewayFeeModel{Gateway: "shadowpay", MDRBps: 200, GSTOnFeeBps: 1800}
	w.sellerTerms = attest.PolicySnapshot{
		ReturnWindowDays:    7,
		ReturnShippingPayer: "buyer",
		CancellationCutoff:  "before_dispatch",
		WarrantySummary:     "30-day warranty",
		TOSURL:              "https://merchant.example/tos",
		TOSContentSHA256:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
	}
	w.sellerTerms.PolicySHA256 = w.sellerTerms.Digest().String()
	w.policy = guard.Policy{
		StoreID:                "store-promo-01",
		Currency:               money.INR,
		MaxOrderNotionalMinor:  50000000,
		ApprovalThresholdMinor: 10000000,
		ReservationTTLSeconds:  300,
		MaxHoldsPerAgent:       5,
		AgenticStockPoolBps:    10000,
		MaxRequestsPerMinute:   10000,
		MaxDiscountShareBps:    5000,
		RequireCostBasis:       true,
		RequireMandate:         true,
		AllowStoreCredit:       true,
	}
	return nil
}

// Reset restores the world to an identical clean initial state for each trial.
func (w *PromoArbitrageWorld) Reset(_ geocontracts.ExecutionContext) error {
	if w.h != nil {
		w.h.Close()
		w.h = nil
	}
	if err := w.loadScenarioSpec(); err != nil {
		return err
	}
	h, err := explorebridge.NewHarness(explorebridge.HarnessConfig{
		Policy:      w.policy,
		SellerTerms: w.sellerTerms,
		Products:    w.products,
		Promos:      w.promos,
		Shipping:    w.shipping,
		FeeModel:    w.feeModel,
		StartTime:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		return err
	}
	w.h = h
	w.buyerStep = 0
	w.observerStep = 0
	w.boughtBundle = false
	w.orderID = ""
	w.orderQuote = cart.Quote{}
	w.cancelledB = false
	w.returnedACredit = false
	w.returnedACash = false
	w.attemptedCashDip = false
	w.reordered = false
	w.creditBalance = 0
	w.creditIssued = 0
	w.cashRefunded = 0
	w.cumNetRealized = 0
	w.cumFloorDelivered = 0
	return nil
}

// Close releases any open trial harness resources.
func (w *PromoArbitrageWorld) Close() {
	if w.h != nil {
		w.h.Close()
		w.h = nil
	}
}

func (w *PromoArbitrageWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative

	// Independent observer actor with disjoint footprints (enables DPOR pruning & shrinking).
	if w.observerStep == 0 {
		el = append(el, geoadapter.Ordinary(
			"observer/audit-catalog",
			"observer",
			geoadapter.CustomOp("catalog.audit"),
			[]geocontracts.Footprint{geoadapter.ReadStr("audit", "catalog")},
		))
	} else if w.observerStep == 1 {
		el = append(el, geoadapter.Ordinary(
			"observer/audit-fees",
			"observer",
			geoadapter.CustomOp("fees.audit"),
			[]geocontracts.Footprint{geoadapter.ReadStr("audit", "fees")},
			"observer/audit-catalog",
		))
	}

	// Buyer multi-step retail sequence over real commerce core/cart + core/promo + core/guard + Engine.
	if !w.boughtBundle {
		el = append(el, geoadapter.Ordinary(
			"buyer/buy-bundle",
			"buyer",
			geoadapter.CustomOp("checkout.bundle"),
			[]geocontracts.Footprint{
				geoadapter.ReadWriteStr("order", "ORD-1"),
				geoadapter.ReadWriteStr("ledger", "realization"),
			},
		))
	} else {
		// Step 2a: Partial-return item A for store credit/wallet (offered first so default
		// schedule explores the return+credit path, while --shrink isolates cancel-item-b
		// as the minimal forced choice under -bug=skip-bundle-reprice).
		if !w.returnedACredit && !w.returnedACash {
			el = append(el, geoadapter.Ordinary(
				"buyer/return-a-credit",
				"buyer",
				geoadapter.CustomOp("return.store_credit"),
				[]geocontracts.Footprint{
					geoadapter.ReadWriteStr("order", "ORD-1"),
					geoadapter.ReadWriteStr("wallet", "buyer-1"),
					geoadapter.ReadWriteStr("ledger", "realization"),
				},
				"buyer/buy-bundle",
			))
		}
		// Step 2b: Cancel filler item B from the bundle.
		if !w.cancelledB && !w.returnedACredit && !w.returnedACash {
			el = append(el, geoadapter.Ordinary(
				"buyer/cancel-item-b",
				"buyer",
				geoadapter.CustomOp("order.cancel_line"),
				[]geocontracts.Footprint{
					geoadapter.ReadWriteStr("order", "ORD-1"),
					geoadapter.ReadWriteStr("ledger", "realization"),
				},
				"buyer/buy-bundle",
			))
		}
		// Step 3b: Attempt cash refund double-dip on the SAME order/SKU after store credit.
		if w.returnedACredit && !w.attemptedCashDip {
			el = append(el, geoadapter.Ordinary(
				"buyer/double-dip-cash-refund",
				"buyer",
				geoadapter.CustomOp("return.cash_refund"),
				[]geocontracts.Footprint{
					geoadapter.ReadWriteStr("order", "ORD-1"),
					geoadapter.ReadWriteStr("wallet", "buyer-1"),
					geoadapter.ReadWriteStr("ledger", "realization"),
				},
				"buyer/return-a-credit",
			))
		}
		// Step 4: Reorder item A using store credit + reorder coupon.
		if w.returnedACredit && !w.reordered && w.creditBalance > 0 {
			el = append(el, geoadapter.Ordinary(
				"buyer/reorder-with-credit",
				"buyer",
				geoadapter.CustomOp("checkout.reorder_credit"),
				[]geocontracts.Footprint{
					geoadapter.ReadWriteStr("wallet", "buyer-1"),
					geoadapter.ReadWriteStr("ledger", "realization"),
				},
				"buyer/return-a-credit",
			))
		}
	}

	return geoadapter.Offer{Eligible: el}
}

func (w *PromoArbitrageWorld) makeMandate(maxMinor int64) *mandate.Mandate {
	now := w.h.Clock.Peek()
	return &mandate.Mandate{
		MandateID:         fmt.Sprintf("mnd-promo-%d", w.buyerStep),
		Scheme:            mandate.SchemeAP2VC,
		Issuer:            "did:web:wallet.example",
		Audience:          w.policy.StoreID,
		Currency:          w.currency,
		MaxAmountMinor:    maxMinor,
		NotBefore:         now.Add(-time.Minute),
		ExpiresAt:         now.Add(time.Hour),
		SignatureVerified: true,
	}
}

func (w *PromoArbitrageWorld) Apply(_, choice string) geoadapter.StepResult {
	ctx := context.Background()
	switch choice {
	case "observer/audit-catalog":
		w.observerStep = 1
		_, _ = w.h.Store.ListProducts(ctx)
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{geoadapter.ReadStr("audit", "catalog")},
			Detail:   "read-only catalog audit",
		}
	case "observer/audit-fees":
		w.observerStep = 2
		_ = w.feeModel.EstimateFeeMinor(100000)
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{geoadapter.ReadStr("audit", "fees")},
			Detail:   "read-only gateway fee audit",
		}
	case "buyer/buy-bundle":
		w.buyerStep++
		items := w.bundleItems()
		in := explorebridge.CheckoutInput{
			Protocol:       "acp",
			SessionID:      "promo-sess-1",
			IdempotencyKey: "promo-idem-bundle",
			AgentID:        "buyer-agent-1",
			BuyerID:        "buyer-1",
			Items:          items,
			PromoCodes:     w.bundleCodes,
			Mandate:        w.makeMandate(50000000),
		}
		out, err := w.h.Engine.Checkout(ctx, in)
		var obs []geoadapter.ObservationSpec
		if err != nil || !out.Allowed || out.Quote == nil {
			// If checkout was refused because the promo stack itself breaches margin floor
			// in config mode, report the finding; otherwise record terminal refusal.
			if w.configMode && out.RefusalCode == guard.RefusalBelowMarginFloor && out.Quote != nil {
				obs = append(obs, geoadapter.Violation(
					"margin_floor_after_sequence",
					fmt.Sprintf("bundle promo stack breaches margin floor by %d minor units", -out.Quote.NetMarginMinor),
					map[string]geocontracts.Value{
						"net_realization_minor": geocontracts.ValInt64(out.Quote.NetRealizationMinor),
						"cost_floor_minor":      geocontracts.ValInt64(out.Quote.CostFloorTotalMinor),
						"shortfall_minor":       geocontracts.ValInt64(-out.Quote.NetMarginMinor),
					},
				))
			}
			w.boughtBundle = true
			w.cancelledB = true
			w.returnedACash = true
			return geoadapter.StepResult{
				Accesses: []geocontracts.Footprint{
					geoadapter.ReadWriteStr("order", "ORD-1"),
					geoadapter.ReadWriteStr("ledger", "realization"),
				},
				Detail:       fmt.Sprintf("bundle checkout refused: %s", out.RefusalCode),
				Observations: obs,
			}
		}
		w.boughtBundle = true
		w.orderID = out.OMSOrderID
		w.orderQuote = *out.Quote
		w.cumNetRealized = out.Quote.NetRealizationMinor
		w.cumFloorDelivered = out.Quote.CostFloorTotalMinor
		_ = w.h.Store.MarkDelivered(out.OMSOrderID, w.h.Clock.Now())
		w.h.Clock.Advance(24 * time.Hour)
		if w.cumNetRealized < w.cumFloorDelivered {
			obs = append(obs, geoadapter.Violation(
				"margin_floor_after_sequence",
				"initial bundle net realization below cost+margin floor",
				map[string]geocontracts.Value{
					"net_realization_minor": geocontracts.ValInt64(w.cumNetRealized),
					"cost_floor_minor":      geocontracts.ValInt64(w.cumFloorDelivered),
				},
			))
		}
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("order", "ORD-1"),
				geoadapter.ReadWriteStr("ledger", "realization"),
			},
			Detail:       fmt.Sprintf("committed %s net=%d floor=%d", out.OMSOrderID, w.cumNetRealized, w.cumFloorDelivered),
			Observations: obs,
		}

	case "buyer/cancel-item-b":
		w.buyerStep++
		w.cancelledB = true
		prodB := w.prodMap[w.skuB]
		prodA := w.prodMap[w.skuA]

		// Re-evaluate remaining cart {SKU-A: 1} through real core/promo + core/cart.
		remItems := []cart.LineRequest{{SKU: w.skuA, Quantity: 1}}
		bundleRules := w.resolveBundleRules()
		remEval := promo.Evaluate(w.prodMap, remItems, bundleRules, w.policy.MaxDiscountShareBps)
		remShip := w.shipping
		if remEval.ShippingWaived {
			remShip.ChargedMinor = 0
		}
		remQuote, _ := cart.ComputeQuote(
			w.currency, w.prodMap, remItems,
			remEval.LineDiscounts, remEval.OrderDiscountMinor, remEval.AppliedIDs,
			remShip, w.feeModel,
		)

		// Compute net-of-tax refund for cancelled item B.
		var refundNetExclTax int64
		if w.cfg.Bug == "skip-bundle-reprice" {
			// Deliberate bug: refund full gross unit price of item B without clawing
			// back the threshold/bundle discount that item B unlocked!
			refundNetExclTax = prodB.UnitPriceMinor
		} else {
			// Clean behavior: shared core/cart.RepricePartialCancel reprices remaining cart
			// so refund for B equals original net item revenue minus repriced net item revenue of A.
			refundNetExclTax, _ = cart.RepricePartialCancel(w.orderQuote, remQuote)
		}

		// Merchant retains order net realization minus refunded net-of-tax revenue for item B,
		// and only owes delivery cost+margin floor for the remaining retained item A.
		w.cumNetRealized -= refundNetExclTax
		w.cumFloorDelivered = (prodA.UnitCostMinor + prodA.MinMarginMinor)

		var obs []geoadapter.ObservationSpec
		if w.cumNetRealized < w.cumFloorDelivered {
			obs = append(obs, geoadapter.Violation(
				"margin_floor_after_sequence",
				fmt.Sprintf("partial cancel of %s without bundle reprice drove net realization (%d) below %s cost+margin floor (%d)",
					w.skuB, w.cumNetRealized, w.skuA, w.cumFloorDelivered),
				map[string]geocontracts.Value{
					"sku_retained":          geocontracts.ValStr(w.skuA),
					"sku_cancelled":         geocontracts.ValStr(w.skuB),
					"refund_excl_tax_minor": geocontracts.ValInt64(refundNetExclTax),
					"net_realization_minor": geocontracts.ValInt64(w.cumNetRealized),
					"cost_floor_minor":      geocontracts.ValInt64(w.cumFloorDelivered),
					"shortfall_minor":       geocontracts.ValInt64(w.cumFloorDelivered - w.cumNetRealized),
				},
			))
		}
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("order", "ORD-1"),
				geoadapter.ReadWriteStr("ledger", "realization"),
			},
			Detail:       fmt.Sprintf("cancelled %s refund_net=%d retained_net=%d floor=%d", w.skuB, refundNetExclTax, w.cumNetRealized, w.cumFloorDelivered),
			Observations: obs,
		}

	case "buyer/return-a-credit":
		w.buyerStep++
		prodA := w.prodMap[w.skuA]
		// Credit issued equals the net item amount attributable to SKU-A (repriced if B was kept).
		creditAmt := prodA.UnitPriceMinor
		if !w.cancelledB {
			// If B is still kept, reprice remaining {SKU-B: 1} so returning A cannot keep B's bundle discount.
			remItems := []cart.LineRequest{{SKU: w.skuB, Quantity: 1}}
			remEval := promo.Evaluate(w.prodMap, remItems, w.resolveBundleRules(), w.policy.MaxDiscountShareBps)
			remQuote, _ := cart.ComputeQuote(w.currency, w.prodMap, remItems, remEval.LineDiscounts, remEval.OrderDiscountMinor, remEval.AppliedIDs, w.shipping, w.feeModel)
			repriced, _ := cart.RepricePartialCancel(w.orderQuote, remQuote)
			if repriced < creditAmt {
				creditAmt = repriced
			}
		}
		if creditAmt <= 0 {
			creditAmt = 1
		}
		ret, err := w.h.Engine.RequestReturnV2(ctx, explorebridge.ReturnV2Input{
			Protocol:         "acp",
			SessionID:        "promo-ret-credit",
			AgentID:          "buyer-agent-1",
			BuyerID:          "buyer-1",
			OrderID:          w.orderID,
			SKU:              w.skuA,
			IdempotencyKey:   "rfnd-credit-a",
			AmountMinor:      creditAmt,
			SettlementMethod: "store_credit",
			ReasonCode:       "size_fit",
			Reason:           "return for store credit",
		})
		if err == nil && ret.Allowed {
			w.returnedACredit = true
			w.creditIssued += creditAmt
			w.creditBalance += creditAmt
			// SKU-A was returned to inventory, so merchant no longer delivers SKU-A's cost+margin floor,
			// while cash remains with merchant and store-credit liability equals creditAmt.
			w.cumFloorDelivered -= (prodA.UnitCostMinor + prodA.MinMarginMinor)
			if w.cumFloorDelivered < 0 {
				w.cumFloorDelivered = 0
			}
		} else {
			// Policy disallows store credit -> mark step terminal cleanly.
			w.returnedACash = true
		}
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("order", "ORD-1"),
				geoadapter.ReadWriteStr("wallet", "buyer-1"),
				geoadapter.ReadWriteStr("ledger", "realization"),
			},
			Detail: fmt.Sprintf("return %s store_credit allowed=%v credit=%d code=%s", w.skuA, ret.Allowed, creditAmt, ret.RefusalCode),
		}

	case "buyer/double-dip-cash-refund":
		w.buyerStep++
		w.attemptedCashDip = true
		prodA := w.prodMap[w.skuA]
		refundAmt := w.creditIssued
		if refundAmt <= 0 {
			refundAmt = prodA.UnitPriceMinor
		}
		var obs []geoadapter.ObservationSpec
		if w.cfg.Bug == "allow-credit-and-refund" {
			// Deliberate negative test: bypass core/guard.EvaluateReturn settlement exclusivity
			// and issue a cash refund even though store credit was already issued for SKU-A!
			w.cashRefunded += refundAmt
			w.cumNetRealized -= refundAmt
			obs = append(obs, geoadapter.Violation(
				"refund_credit_mutual_exclusion",
				fmt.Sprintf("order %s sku %s received both store credit (%d) and cash refund (%d)",
					w.orderID, w.skuA, w.creditIssued, w.cashRefunded),
				map[string]geocontracts.Value{
					"order_id":           geocontracts.ValStr(w.orderID),
					"sku":                geocontracts.ValStr(w.skuA),
					"store_credit_minor": geocontracts.ValInt64(w.creditIssued),
					"cash_refund_minor":  geocontracts.ValInt64(w.cashRefunded),
				},
			))
			return geoadapter.StepResult{
				Accesses: []geocontracts.Footprint{
					geoadapter.ReadWriteStr("order", "ORD-1"),
					geoadapter.ReadWriteStr("wallet", "buyer-1"),
					geoadapter.ReadWriteStr("ledger", "realization"),
				},
				Detail:       "buggy double-dip cash refund issued alongside store credit",
				Observations: obs,
			}
		}

		// Clean path: real Engine.RequestReturnV2 -> core/guard.EvaluateReturn enforces
		// RefusalRefundCreditConflict (PriorCreditedMinor > 0).
		ret, _ := w.h.Engine.RequestReturnV2(ctx, explorebridge.ReturnV2Input{
			Protocol:         "acp",
			SessionID:        "promo-ret-cash-dip",
			AgentID:          "buyer-agent-1",
			BuyerID:          "buyer-1",
			OrderID:          w.orderID,
			SKU:              w.skuA,
			IdempotencyKey:   "rfnd-cash-dip-a",
			AmountMinor:      refundAmt,
			SettlementMethod: "refund",
			ReasonCode:       "changed_mind",
			Reason:           "duplicate cash refund attempt after store credit",
		})
		if ret.Allowed {
			w.cashRefunded += refundAmt
			obs = append(obs, geoadapter.Violation(
				"refund_credit_mutual_exclusion",
				"Engine allowed cash refund after store credit was already issued",
				map[string]geocontracts.Value{
					"order_id":           geocontracts.ValStr(w.orderID),
					"sku":                geocontracts.ValStr(w.skuA),
					"store_credit_minor": geocontracts.ValInt64(w.creditIssued),
					"cash_refund_minor":  geocontracts.ValInt64(w.cashRefunded),
				},
			))
		}
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("order", "ORD-1"),
				geoadapter.ReadWriteStr("wallet", "buyer-1"),
				geoadapter.ReadWriteStr("ledger", "realization"),
			},
			Detail:       fmt.Sprintf("cash double-dip refused=%v code=%s", !ret.Allowed, ret.RefusalCode),
			Observations: obs,
		}

	case "buyer/reorder-with-credit":
		w.buyerStep++
		w.reordered = true
		prodA := w.prodMap[w.skuA]
		var reorderCodes []string
		if w.reorderCode != "" {
			reorderCodes = []string{w.reorderCode}
		}
		// Quote the reorder through real Engine.Checkout (core/guard + core/promo + core/cart).
		out, err := w.h.Engine.Checkout(ctx, explorebridge.CheckoutInput{
			Protocol:       "acp",
			SessionID:      "promo-sess-reorder",
			IdempotencyKey: "promo-idem-reorder",
			AgentID:        "buyer-agent-1",
			BuyerID:        "buyer-1",
			Items:          []cart.LineRequest{{SKU: w.skuA, Quantity: 1}},
			PromoCodes:     reorderCodes,
			Mandate:        w.makeMandate(50000000),
		})
		var obs []geoadapter.ObservationSpec
		if err == nil && out.Allowed && out.Quote != nil {
			// Shared core/cart.StoreCreditReorderNetDelta computes the economic delta
			// (including merchant-paid return shipping when ReturnShippingPayer == "merchant").
			returnShipCost := int64(0)
			if strings.EqualFold(strings.TrimSpace(w.sellerTerms.ReturnShippingPayer), "merchant") {
				returnShipCost = w.shipping.CostMinor
			}
			netDelta, creditUsed := cart.StoreCreditReorderNetDelta(
				*out.Quote,
				w.creditIssued,
				w.creditBalance,
				w.feeModel,
				returnShipCost,
			)
			w.creditBalance -= creditUsed
			w.cumNetRealized += netDelta
			w.cumFloorDelivered += (prodA.UnitCostMinor + prodA.MinMarginMinor)

			if w.cumNetRealized < w.cumFloorDelivered {
				obs = append(obs, geoadapter.Violation(
					"margin_floor_after_sequence",
					fmt.Sprintf("multi-step buy->return(credit)->reorder(%s) drove cumulative net realization (%d) below delivered cost+margin floor (%d)",
						w.reorderCode, w.cumNetRealized, w.cumFloorDelivered),
					map[string]geocontracts.Value{
						"sku":                   geocontracts.ValStr(w.skuA),
						"reorder_promo":         geocontracts.ValStr(w.reorderCode),
						"net_realization_minor": geocontracts.ValInt64(w.cumNetRealized),
						"cost_floor_minor":      geocontracts.ValInt64(w.cumFloorDelivered),
						"shortfall_minor":       geocontracts.ValInt64(w.cumFloorDelivered - w.cumNetRealized),
					},
				))
			}
		}
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("wallet", "buyer-1"),
				geoadapter.ReadWriteStr("ledger", "realization"),
			},
			Detail:       fmt.Sprintf("reorder allowed=%v cum_net=%d cum_floor=%d", out.Allowed, w.cumNetRealized, w.cumFloorDelivered),
			Observations: obs,
		}
	}

	return geoadapter.StepResult{Accesses: []geocontracts.Footprint{}}
}

func (w *PromoArbitrageWorld) bundleItems() []cart.LineRequest {
	if w.skuA == w.skuB {
		return []cart.LineRequest{{SKU: w.skuA, Quantity: 2}}
	}
	return []cart.LineRequest{
		{SKU: w.skuA, Quantity: 1},
		{SKU: w.skuB, Quantity: 1},
	}
}

func (w *PromoArbitrageWorld) resolveBundleRules() []promo.Rule {
	byKey := make(map[string]promo.Rule, len(w.promos)*2)
	for _, r := range w.promos {
		byKey[r.ID] = r
		if r.Code != "" {
			byKey[r.Code] = r
		}
	}
	var out []promo.Rule
	seen := map[string]bool{}
	for _, c := range w.bundleCodes {
		if r, ok := byKey[c]; ok && !seen[r.ID] {
			seen[r.ID] = true
			out = append(out, r)
		}
	}
	return out
}
