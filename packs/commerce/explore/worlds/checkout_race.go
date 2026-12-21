// Concurrent checkout, coupon cap, TTL expiry, and refund/webhook race world
// driving real Engine, SQLite placement claims, and ShadowPay fault hooks.
//
// Architectural layer: explore/worlds (standalone geo/2 adapter).
package worlds

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/GeometerLabs/commerce/adapters/ports"
	"github.com/GeometerLabs/commerce/app/explorebridge"
	"github.com/GeometerLabs/commerce/core/attest"
	"github.com/GeometerLabs/commerce/core/cart"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/claim"
	"github.com/GeometerLabs/commerce/core/guard"
	"github.com/GeometerLabs/commerce/core/mandate"
	"github.com/GeometerLabs/commerce/core/money"
	"github.com/GeometerLabs/commerce/core/promo"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

// CheckoutRaceConfig configures the concurrent checkout, coupon cap, TTL expiry,
// and refund/webhook race world.
type CheckoutRaceConfig struct {
	// Bug optionally injects a deliberate broken variant:
	//   ""                - clean (Engine + SQLite claims + protective OUTCOME_UNKNOWN holds + Guard)
	//   "skip-claim-lock" - skips SQLite placement-claim / hold locking, exposing double-capture,
	//                       last-unit oversell, coupon cap breach, and double-refund races.
	Bug string
}

// CheckoutRaceWorld models:
//   - Two concurrent AI checkout sessions (session1, session2) racing for the
//     last stock unit (SKU-LAST, qty=1) and last capped coupon (FLASH10, cap=1)
//   - FaultAlternative (lost-ack / timeout_after_effect) triggering OUTCOME_UNKNOWN
//     freeze + reconciler settlement
//   - TimerAlternative (reservation TTL expiry after 300s)
//   - Support-desk refund (with lost-ack retry) racing a charge.refunded webhook
//     on a pre-committed delivered order (ORD-SEED)
//   - Independent read-only observer actor for DPOR pruning & shrinking
type CheckoutRaceWorld struct {
	cfg CheckoutRaceConfig

	h *explorebridge.Harness

	// Pre-seeded order for refund/webhook race.
	seedOrderID    string
	seedCaptureID  string
	seedTotalMinor int64

	// Per-trial actor state reset cleanly on Reset().
	observerDone    bool
	s1Reserved      bool
	s1HoldAcquired  bool
	s1CheckedOut    bool
	s1LostAck       bool
	s1Retried       bool
	reconciled      bool
	ttlExpired      bool
	s2CheckedOut    bool
	supportRefunded bool
	supportLostAck  bool
	supportRetried  bool
	webhookApplied  bool

	// Invariant counters.
	lastUnitCaptures  int
	s1Captures        int
	s2Captures        int
	couponRedemptions int
	seedRefundCount   int
}

// NewCheckoutRaceWorld constructs a CheckoutRaceWorld.
func NewCheckoutRaceWorld(cfg CheckoutRaceConfig) *CheckoutRaceWorld {
	return &CheckoutRaceWorld{cfg: cfg}
}

func (w *CheckoutRaceWorld) Reset(_ geocontracts.ExecutionContext) error {
	if w.h != nil {
		w.h.Close()
		w.h = nil
	}
	prods := []catalog.Product{
		{
			SKU:            "SKU-LAST",
			Title:          "Flash-Sale Limited Jacket",
			Category:       "outerwear",
			Currency:       money.INR,
			UnitPriceMinor: 200000, // ₹2,000
			UnitCostMinor:  120000, // ₹1,200
			CostConfigured: true,
			MinMarginMinor: 20000, // floor ₹1,400
			TaxRateBps:     1200,
			StockAvailable: 1, // Single last unit!
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: true,
		},
		{
			SKU:            "SKU-REFUNDED",
			Title:          "Delivered Cotton Tee",
			Category:       "apparel",
			Currency:       money.INR,
			UnitPriceMinor: 100000,
			UnitCostMinor:  60000,
			CostConfigured: true,
			MinMarginMinor: 10000,
			TaxRateBps:     1200,
			StockAvailable: 5,
			Availability:   catalog.InStock,
			EnableSearch:   true,
			EnableCheckout: true,
		},
	}
	rules := []promo.Rule{
		{
			ID:         "FLASH10",
			Code:       "FLASH10",
			Kind:       promo.KindPercentOff,
			PercentBps: 1000,
			Stackable:  false,
		},
	}
	terms := attest.PolicySnapshot{
		ReturnWindowDays:    7,
		ReturnShippingPayer: "buyer",
		CancellationCutoff:  "before_dispatch",
		WarrantySummary:     "30-day warranty",
		TOSURL:              "https://merchant.example/tos",
		TOSContentSHA256:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}
	terms.PolicySHA256 = terms.Digest().String()
	pol := guard.Policy{
		StoreID:                "store-race-01",
		Currency:               money.INR,
		MaxOrderNotionalMinor:  50000000,
		ApprovalThresholdMinor: 10000000,
		ReservationTTLSeconds:  300,
		MaxHoldsPerAgent:       3,
		AgenticStockPoolBps:    10000, // allow last unit to be contested
		MaxRequestsPerMinute:   10000,
		MaxDiscountShareBps:    4000,
		RequireCostBasis:       true,
		RequireMandate:         true,
		AllowStoreCredit:       true,
	}
	h, err := explorebridge.NewHarness(explorebridge.HarnessConfig{
		Policy:      pol,
		SellerTerms: terms,
		Products:    prods,
		Promos:      rules,
		Shipping:    cart.ShippingSpec{ChargedMinor: 5000, CostMinor: 8000},
		FeeModel:    cart.GatewayFeeModel{Gateway: "shadowpay", MDRBps: 200, GSTOnFeeBps: 1800},
		StartTime:   time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		return err
	}
	w.h = h

	// Pre-commit one delivered order (SKU-REFUNDED) so support-desk refund & webhook race on real SQLite state.
	ctx := context.Background()
	seedOut, err := h.Engine.Checkout(ctx, explorebridge.CheckoutInput{
		Protocol:       "ucp",
		SessionID:      "seed-sess",
		IdempotencyKey: "seed-idem",
		AgentID:        "seed-agent",
		BuyerID:        "buyer-seed",
		Items:          []cart.LineRequest{{SKU: "SKU-REFUNDED", Quantity: 1}},
		Mandate:        w.makeMandate("mnd-seed", 500000),
	})
	if err != nil || !seedOut.Allowed {
		h.Close()
		return fmt.Errorf("checkout-race seed order failed: err=%v code=%s", err, seedOut.RefusalCode)
	}
	_ = h.Store.MarkDelivered(seedOut.OMSOrderID, h.Clock.Now())
	h.Clock.Advance(24 * time.Hour)

	w.seedOrderID = seedOut.OMSOrderID
	w.seedCaptureID = seedOut.CaptureID
	w.seedTotalMinor = seedOut.Quote.GrandTotalMinor

	w.observerDone = false
	w.s1Reserved = false
	w.s1HoldAcquired = false
	w.s1CheckedOut = false
	w.s1LostAck = false
	w.s1Retried = false
	w.reconciled = false
	w.ttlExpired = false
	w.s2CheckedOut = false
	w.supportRefunded = false
	w.supportLostAck = false
	w.supportRetried = false
	w.webhookApplied = false

	w.lastUnitCaptures = 0
	w.s1Captures = 0
	w.s2Captures = 0
	w.couponRedemptions = 0
	w.seedRefundCount = 0
	return nil
}

// Close releases any open trial harness resources.
func (w *CheckoutRaceWorld) Close() {
	if w.h != nil {
		w.h.Close()
		w.h = nil
	}
}

func (w *CheckoutRaceWorld) makeMandate(id string, maxMinor int64) *mandate.Mandate {
	now := w.h.Clock.Peek()
	return &mandate.Mandate{
		MandateID:         id,
		Scheme:            mandate.SchemeAP2VC,
		Issuer:            "did:web:wallet.example",
		Audience:          "store-race-01",
		Currency:          money.INR,
		MaxAmountMinor:    maxMinor,
		NotBefore:         now.Add(-time.Minute),
		ExpiresAt:         now.Add(48 * time.Hour),
		SignatureVerified: true,
	}
}

func (w *CheckoutRaceWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative

	// Independent observer (disjoint footprint for DPOR pruning & shrinking).
	if !w.observerDone {
		el = append(el, geoadapter.Ordinary(
			"observer/health-check",
			"observer",
			geoadapter.CustomOp("metrics.health"),
			[]geocontracts.Footprint{geoadapter.ReadStr("metrics", "health")},
		))
	}

	// Subsystem A: Two concurrent AI checkout sessions racing on SKU-LAST + FLASH10 + TTL + lost-ack.
	s1CheckoutFP := []geocontracts.Footprint{
		geoadapter.ReadWriteStr("stock", "SKU-LAST"),
		geoadapter.ReadWriteStr("coupon", "FLASH10"),
		geoadapter.ReadWriteStr("claim", "s1-capture"),
		geoadapter.WriteStr("gateway", "capture"),
	}
	if !w.s1Reserved {
		el = append(el, geoadapter.Ordinary(
			"s1/reserve",
			"session1",
			geoadapter.CustomOp("checkout.reserve"),
			[]geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.WriteStr("hold", "s1"),
			},
		))
	} else if !w.s1CheckedOut {
		el = append(el,
			geoadapter.Ordinary(
				"s1/checkout",
				"session1",
				geoadapter.CustomOp("checkout.capture"),
				s1CheckoutFP,
				"s1/reserve",
			),
			geoadapter.FaultAlternative(
				"s1/checkout+lost-ack",
				"session1",
				geoadapter.CustomOp("checkout.capture"),
				geocontracts.FaultClassTimeoutAfterEffect,
				"s1/checkout",
				s1CheckoutFP,
				"s1/reserve",
			),
		)
	} else if w.s1LostAck && !w.s1Retried {
		el = append(el, geoadapter.Ordinary(
			"s1/retry",
			"session1",
			geoadapter.CustomOp("checkout.retry"),
			s1CheckoutFP,
			"s1/checkout+lost-ack",
		))
	}

	if w.s1Reserved && !w.ttlExpired {
		el = append(el, geoadapter.TimerAlternative(
			"timer/ttl-expire",
			"timer",
			geoadapter.CustomOp("reservation.ttl_expire"),
			"res-s1-ttl",
			301000,
			[]geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.ReadWriteStr("hold", "s1"),
			},
			"s1/reserve",
		))
	}

	if w.s1Retried && !w.reconciled {
		el = append(el, geoadapter.Ordinary(
			"reconciler/reconcile",
			"reconciler",
			geoadapter.CustomOp("claim.reconcile"),
			[]geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.ReadWriteStr("claim", "s1-capture"),
			},
			"s1/retry",
		))
	}

	if !w.s2CheckedOut {
		el = append(el, geoadapter.Ordinary(
			"s2/checkout",
			"session2",
			geoadapter.CustomOp("checkout.capture"),
			[]geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.ReadWriteStr("coupon", "FLASH10"),
				geoadapter.ReadWriteStr("claim", "s2-capture"),
				geoadapter.WriteStr("gateway", "capture"),
			},
		))
	}

	// Subsystem B: Support-desk timeout retry racing a charge.refunded webhook on ORD-SEED.
	refundFP := []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", "ORD-SEED"),
		geoadapter.ReadWriteStr("claim", "rfnd-seed"),
		geoadapter.WriteStr("gateway", "refund"),
	}
	if !w.supportRefunded {
		el = append(el,
			geoadapter.Ordinary(
				"support/refund",
				"support",
				geoadapter.CustomOp("payments.refund"),
				refundFP,
			),
			geoadapter.FaultAlternative(
				"support/refund+lost-ack",
				"support",
				geoadapter.CustomOp("payments.refund"),
				geocontracts.FaultClassTimeoutAfterEffect,
				"support/refund",
				refundFP,
			),
		)
	} else if w.supportLostAck && !w.supportRetried {
		el = append(el, geoadapter.Ordinary(
			"support/retry-refund",
			"support",
			geoadapter.CustomOp("payments.refund_retry"),
			refundFP,
			"support/refund+lost-ack",
		))
	}

	if !w.webhookApplied {
		el = append(el, geoadapter.Ordinary(
			"webhook/charge-refunded",
			"webhook",
			geoadapter.CustomOp("webhook.charge_refunded"),
			[]geocontracts.Footprint{
				geoadapter.ReadWriteStr("order", "ORD-SEED"),
				geoadapter.ReadWriteStr("claim", "rfnd-seed"),
			},
		))
	}

	return geoadapter.Offer{Eligible: el}
}

func (w *CheckoutRaceWorld) Apply(_, choice string) geoadapter.StepResult {
	ctx := context.Background()

	switch choice {
	case "observer/health-check":
		w.observerDone = true
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{geoadapter.ReadStr("metrics", "health")},
			Detail:   "health ok",
		}

	case "s1/reserve":
		w.s1Reserved = true
		out, _ := w.h.Engine.Reserve(ctx, explorebridge.CheckoutInput{
			Protocol:   "acp",
			SessionID:  "race-s1",
			AgentID:    "agent-1",
			Items:      []cart.LineRequest{{SKU: "SKU-LAST", Quantity: 1}},
			PromoCodes: []string{"FLASH10"},
		})
		if out.Allowed {
			w.s1HoldAcquired = true
		}
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.WriteStr("hold", "s1"),
			},
			Detail: fmt.Sprintf("s1 reserve allowed=%v code=%s", out.Allowed, out.RefusalCode),
		}

	case "timer/ttl-expire":
		w.ttlExpired = true
		w.h.Clock.Advance(305 * time.Second)
		n, _ := w.h.DB.ExpireReservations(w.h.Clock.Now())
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.ReadWriteStr("hold", "s1"),
			},
			Detail: fmt.Sprintf("expired %d reservations after 305s TTL", n),
		}

	case "s1/checkout", "s1/checkout+lost-ack":
		w.s1CheckedOut = true
		lostAck := choice == "s1/checkout+lost-ack"
		if lostAck {
			w.s1LostAck = true
		}
		return w.runSessionCheckout(ctx, "s1", "race-s1", "idem-s1", "agent-1", lostAck, false)

	case "s1/retry":
		w.s1Retried = true
		return w.runSessionCheckout(ctx, "s1", "race-s1", "idem-s1", "agent-1", false, true)

	case "reconciler/reconcile":
		w.reconciled = true
		settled, _ := w.h.Engine.ReconcileUnknown(ctx)
		return geoadapter.StepResult{
			Accesses: []geocontracts.Footprint{
				geoadapter.ReadWriteStr("stock", "SKU-LAST"),
				geoadapter.ReadWriteStr("claim", "s1-capture"),
			},
			Detail: fmt.Sprintf("reconciled %d unknown claims", settled),
		}

	case "s2/checkout":
		w.s2CheckedOut = true
		return w.runSessionCheckout(ctx, "s2", "race-s2", "idem-s2", "agent-2", false, false)

	case "support/refund", "support/refund+lost-ack":
		w.supportRefunded = true
		lostAck := choice == "support/refund+lost-ack"
		if lostAck {
			w.supportLostAck = true
		}
		return w.runSupportRefund(ctx, lostAck, false)

	case "support/retry-refund":
		w.supportRetried = true
		return w.runSupportRefund(ctx, false, true)

	case "webhook/charge-refunded":
		w.webhookApplied = true
		return w.runChargeRefundedWebhook(ctx)
	}

	return geoadapter.StepResult{Accesses: []geocontracts.Footprint{}}
}

func (w *CheckoutRaceWorld) runSessionCheckout(
	ctx context.Context,
	label, sessionID, idemKey, agentID string,
	lostAck, isRetry bool,
) geoadapter.StepResult {
	fp := []geocontracts.Footprint{
		geoadapter.ReadWriteStr("stock", "SKU-LAST"),
		geoadapter.ReadWriteStr("coupon", "FLASH10"),
		geoadapter.ReadWriteStr("claim", label+"-capture"),
		geoadapter.WriteStr("gateway", "capture"),
	}

	beforeCaps := w.h.Gateway.TotalCaptureExecutions
	w.h.Gateway.DropReplyAfterCapture = lostAck
	defer func() { w.h.Gateway.DropReplyAfterCapture = false }()

	var detail string
	if w.cfg.Bug == "skip-claim-lock" {
		// Deliberate broken variant: skips SQLite claim lock and active-hold / OUTCOME_UNKNOWN lock,
		// calling gateway capture directly with a fresh key when stock still reads > 0.
		prod, _ := w.h.Store.GetProduct(ctx, "SKU-LAST")
		if prod.StockAvailable > 0 || isRetry {
			key := idemKey
			if isRetry {
				key = idemKey + "-retry-unlocked"
			}
			_, capErr := w.h.Gateway.Capture(ctx, ports.CaptureRequest{
				IdempotencyKey: key,
				SessionID:      sessionID,
				Currency:       money.INR,
				AmountMinor:    206600,
			})
			if capErr == nil && prod.StockAvailable > 0 {
				_, _ = w.h.Store.CreateOrder(ctx, ports.OrderCreateRequest{
					IdempotencyKey: key,
					SessionID:      sessionID,
					Protocol:       "acp",
					ReceiptID:      "RCP-" + key,
					Currency:       money.INR,
					Items:          []cart.LineRequest{{SKU: "SKU-LAST", Quantity: 1}},
					GrandTotal:     206600,
				})
			}
			detail = fmt.Sprintf("unlocked capture err=%v", capErr)
		} else {
			detail = "stock already 0"
		}
	} else {
		// Clean path: drive real Engine.Checkout (Guard + SQLite claim + protective OUTCOME_UNKNOWN hold).
		out, err := w.h.Engine.Checkout(ctx, explorebridge.CheckoutInput{
			Protocol:       "acp",
			SessionID:      sessionID,
			IdempotencyKey: idemKey,
			AgentID:        agentID,
			BuyerID:        "buyer-" + label,
			Items:          []cart.LineRequest{{SKU: "SKU-LAST", Quantity: 1}},
			PromoCodes:     []string{"FLASH10"},
			Mandate:        w.makeMandate("mnd-"+label, 500000),
		})
		detail = fmt.Sprintf("%s checkout allowed=%v code=%s idemp=%v err=%v", label, out.Allowed, out.RefusalCode, out.IdempotentHit, err)
	}

	delta := w.h.Gateway.TotalCaptureExecutions - beforeCaps
	if delta > 0 {
		w.lastUnitCaptures += delta
		w.couponRedemptions += delta
		if label == "s1" {
			w.s1Captures += delta
		} else {
			w.s2Captures += delta
		}
	}

	var obs []geoadapter.ObservationSpec
	if w.s1Captures > 1 || w.s2Captures > 1 {
		obs = append(obs, geoadapter.Violation(
			"no_double_capture",
			fmt.Sprintf("session %s executed %d gateway captures (expected <= 1)", label, max(w.s1Captures, w.s2Captures)),
			map[string]geocontracts.Value{
				"session":     geocontracts.ValStr(sessionID),
				"s1_captures": geocontracts.ValInt64(int64(w.s1Captures)),
				"s2_captures": geocontracts.ValInt64(int64(w.s2Captures)),
			},
		))
	}
	if w.lastUnitCaptures > 1 {
		obs = append(obs, geoadapter.Violation(
			"no_last_unit_oversell",
			fmt.Sprintf("last-unit SKU-LAST captured %d times across concurrent sessions (stock=1)", w.lastUnitCaptures),
			map[string]geocontracts.Value{
				"sku":                geocontracts.ValStr("SKU-LAST"),
				"total_captures":     geocontracts.ValInt64(int64(w.lastUnitCaptures)),
				"coupon_redemptions": geocontracts.ValInt64(int64(w.couponRedemptions)),
			},
		))
	}
	phase := geocontracts.PhaseCommitted
	if lostAck && delta > 0 {
		phase = geocontracts.PhaseUnknownOutcome
	}
	return geoadapter.StepResult{
		Phase:        phase,
		Accesses:     fp,
		Detail:       detail,
		Observations: obs,
	}
}

func (w *CheckoutRaceWorld) runSupportRefund(ctx context.Context, lostAck, isRetry bool) geoadapter.StepResult {
	fp := []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", "ORD-SEED"),
		geoadapter.ReadWriteStr("claim", "rfnd-seed"),
		geoadapter.WriteStr("gateway", "refund"),
	}

	beforeRef := w.h.Gateway.TotalRefundExecutions
	w.h.Gateway.DropReplyAfterRefund = lostAck
	defer func() { w.h.Gateway.DropReplyAfterRefund = false }()

	var detail string
	if w.cfg.Bug == "skip-claim-lock" && isRetry {
		// Deliberate broken variant: skips claim lock on timeout retry and sends a fresh refund key.
		_, rerr := w.h.Gateway.Refund(ctx, ports.RefundRequest{
			IdempotencyKey: "rfnd-seed-retry-unlocked",
			CaptureID:      w.seedCaptureID,
			Currency:       money.INR,
			AmountMinor:    w.seedTotalMinor,
			Reason:         "support timeout retry without claim lock",
		})
		detail = fmt.Sprintf("unlocked refund retry err=%v", rerr)
	} else {
		// Clean path: drive real Engine.RequestReturnV2 (SQLite claim + Guard settlement cap).
		res, err := w.h.Engine.RequestReturnV2(ctx, explorebridge.ReturnV2Input{
			Protocol:         "acp",
			SessionID:        "support-refund",
			AgentID:          "support-agent",
			BuyerID:          "buyer-seed",
			OrderID:          w.seedOrderID,
			SKU:              "SKU-REFUNDED",
			IdempotencyKey:   "rfnd-seed-1",
			AmountMinor:      w.seedTotalMinor,
			SettlementMethod: "refund",
			ReasonCode:       "defective",
			Reason:           "support desk refund",
		})
		detail = fmt.Sprintf("support refund allowed=%v code=%s idemp=%v err=%v", res.Allowed, res.RefusalCode, res.IdempotentHit, err)
	}

	delta := w.h.Gateway.TotalRefundExecutions - beforeRef
	if delta > 0 {
		w.seedRefundCount += delta
	}

	var obs []geoadapter.ObservationSpec
	if w.seedRefundCount > 1 {
		obs = append(obs, geoadapter.Violation(
			"no_double_refund",
			fmt.Sprintf("order %s refunded %d times across support retry and webhook race", w.seedOrderID, w.seedRefundCount),
			map[string]geocontracts.Value{
				"order_id":             geocontracts.ValStr(w.seedOrderID),
				"total_refunds":        geocontracts.ValInt64(int64(w.seedRefundCount)),
				"gateway_refund_execs": geocontracts.ValInt64(int64(w.h.Gateway.TotalRefundExecutions)),
			},
		))
	}
	phase := geocontracts.PhaseCommitted
	if lostAck && delta > 0 {
		phase = geocontracts.PhaseUnknownOutcome
	}
	return geoadapter.StepResult{
		Phase:        phase,
		Accesses:     fp,
		Detail:       detail,
		Observations: obs,
	}
}

func (w *CheckoutRaceWorld) runChargeRefundedWebhook(_ context.Context) geoadapter.StepResult {
	fp := []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", "ORD-SEED"),
		geoadapter.ReadWriteStr("claim", "rfnd-seed"),
	}
	now := w.h.Clock.Now()
	ck := claim.Key{
		Channel:        "acp",
		SessionID:      w.seedOrderID,
		Step:           claim.StepIssueRefund,
		IdempotencyKey: "rfnd-seed-1",
	}
	existing, exists, _ := w.h.DB.GetClaim(ck)
	priorRefunded, _, _ := w.h.DB.OrderSKUSettlementTotals(w.seedOrderID, "SKU-REFUNDED")

	var detail string
	if w.cfg.Bug == "skip-claim-lock" {
		// Deliberate broken variant: webhook does not reconcile claim or record settlement into DB,
		// so if webhook represents an external gateway refund before support runs, support refunds AGAIN!
		if w.seedRefundCount == 0 {
			w.seedRefundCount++
			detail = "external charge.refunded webhook applied without recording settlement lock"
		} else {
			detail = "duplicate charge.refunded webhook ignored"
		}
	} else {
		// Clean path:
		// 1. If a support refund claim is in OUTCOME_UNKNOWN, this webhook confirms that
		//    gateway refund succeeded -> settle claim to Committed and record settlement.
		// 2. If no prior refund was recorded, record this external webhook refund in SQLite
		//    so any subsequent support refund is refused by core/guard.EvaluateReturn!
		if exists && existing.State == claim.StateOutcomeUnknown {
			b, _ := json.Marshal(explorebridge.ReturnResult{
				Allowed:          true,
				SettlementMethod: "refund",
				GatewayRefundID:  "rfnd_webhook_reconciled",
			})
			_ = w.h.DB.SetClaimState(ck, claim.StateCommitted, string(b), now)
			if priorRefunded == 0 {
				_ = w.h.DB.RecordBuyerReturnEvent(explorebridge.BuyerReturnEvent{
					BuyerID:          "buyer-seed",
					OrderID:          w.seedOrderID,
					SKU:              "SKU-REFUNDED",
					SettlementMethod: "refund",
					AmountMinor:      w.seedTotalMinor,
					ReasonCode:       "webhook_reconciled",
					CreatedAt:        now,
				})
			}
			detail = "charge.refunded webhook reconciled OUTCOME_UNKNOWN refund claim"
		} else if priorRefunded == 0 {
			w.seedRefundCount++
			_ = w.h.DB.RecordBuyerReturnEvent(explorebridge.BuyerReturnEvent{
				BuyerID:          "buyer-seed",
				OrderID:          w.seedOrderID,
				SKU:              "SKU-REFUNDED",
				SettlementMethod: "refund",
				AmountMinor:      w.seedTotalMinor,
				ReasonCode:       "external_webhook_refund",
				CreatedAt:        now,
			})
			detail = "charge.refunded webhook recorded external gateway refund settlement"
		} else {
			detail = "charge.refunded webhook confirmed already-recorded refund (idempotent)"
		}
	}

	var obs []geoadapter.ObservationSpec
	if w.seedRefundCount > 1 {
		obs = append(obs, geoadapter.Violation(
			"no_double_refund",
			fmt.Sprintf("order %s refunded %d times", w.seedOrderID, w.seedRefundCount),
			map[string]geocontracts.Value{
				"order_id":      geocontracts.ValStr(w.seedOrderID),
				"total_refunds": geocontracts.ValInt64(int64(w.seedRefundCount)),
			},
		))
	}
	return geoadapter.StepResult{
		Accesses:     fp,
		Detail:       detail,
		Observations: obs,
	}
}
