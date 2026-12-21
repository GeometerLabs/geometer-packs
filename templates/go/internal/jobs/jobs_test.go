package jobs

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/agents/go/internal/discounts"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/runtime"
)

const repairSettingsJSON = `{
  "mode": "repair",
  "name": "CoolCare AC & Appliance Repair",
  "address": "42 MG Road, Kochi",
  "timezone": "Asia/Kolkata",
  "languages": ["en", "hi", "ml", "kn"],
  "owner": { "whatsapp": "+919000000001", "language": "en" },
  "facts": {
    "visitChargeInr": 300,
    "brands": ["Daikin", "LG", "Voltas", "Samsung"],
    "serviceArea": "Kochi - MG Road, Edappally, Kakkanad",
    "hours": "Mon-Sat 09:00-19:00",
    "note": "Exact repair cost is shared only after technician inspection.",
    "services": [
      { "id": "ac-service", "name": "AC General Service", "basePriceInr": 600 },
      { "id": "gas-topup", "name": "Gas Top-Up", "basePriceInr": 2200 }
    ]
  },
  "visit": {
    "enabled": true,
    "slotMinutes": 60,
    "openHour": "09:00",
    "closeHour": "19:00",
    "advanceInr": 300,
    "technicians": [
      { "id": "tech-ravi", "name": "Ravi", "whatsapp": "+919000000010" },
      { "id": "tech-arun", "name": "Arun", "whatsapp": "+919000000011" }
    ]
  },
  "estimate": {
    "requireCustomerApproval": true,
    "reminderAfterHours": 24,
    "allowDiscounts": true
  },
  "discounts": {
    "capPercent": 10,
    "capInr": 150,
    "floors": {
      "ac-service": 500,
      "gas-topup": 1900
    }
  },
  "staff": [
    { "id": "staff-ravi", "name": "Ravi", "whatsapp": "+919000000010", "role": "technician", "canEstimate": true, "canMarkReady": true, "canHandover": true },
    { "id": "staff-desk", "name": "Anitha", "whatsapp": "+919000000012", "role": "manager", "canEstimate": true, "canMarkReady": false, "canHandover": true }
  ],
  "payment": {
    "module": "upi",
    "upi": { "id": "coolcare@okicici", "payee": "CoolCare Repair" }
  },
  "refund": { "limitInr": 200 }
}`

const alterationSettingsJSON = `{
  "mode": "alteration",
  "name": "Meera Boutique & Alterations",
  "address": "18 Panampilly Nagar, Kochi",
  "timezone": "Asia/Kolkata",
  "languages": ["en", "hi", "ml", "kn"],
  "owner": { "whatsapp": "+919000000002", "language": "en" },
  "facts": {
    "visitChargeInr": 0,
    "garments": ["blouse", "saree fall", "kurta", "lehenga", "dress"],
    "serviceArea": "Panampilly Nagar, Kochi (drop-off at shop)",
    "hours": "Tue-Sun 10:00-20:00",
    "note": "Exact alteration fee and trial date are confirmed after checking the garment."
  },
  "estimate": {
    "requireCustomerApproval": true,
    "reminderAfterHours": 24,
    "allowDiscounts": false
  },
  "staff": [
    { "id": "tailor-meera", "name": "Meera", "whatsapp": "+919000000020", "role": "tailor", "canEstimate": true, "canMarkReady": true, "canHandover": true }
  ],
  "payment": {
    "module": "upi",
    "upi": { "id": "meeraboutique@okhdfcbank", "payee": "Meera Boutique" }
  },
  "refund": { "limitInr": 250 }
}`

func setupTestAgent(t *testing.T, settingsJSON string) (*Agent, *MemoryTransport, *int64, string) {
	t.Helper()
	cfg, errs := ParseSettings([]byte(settingsJSON))
	if len(errs) > 0 {
		t.Fatalf("expected valid settings, got errors: %v", errs)
	}
	dir := t.TempDir()
	st, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	tr := &MemoryTransport{}
	ag := NewAgent(cfg, st, tr, nil, func() int64 { return now })
	return ag, tr, &now, dir
}

func TestSettingsValidation(t *testing.T) {
	cfg, errs := ParseSettings([]byte(repairSettingsJSON))
	if len(errs) > 0 || cfg == nil {
		t.Fatalf("repair settings failed: %v", errs)
	}
	if cfg.Mode != ModeRepair || cfg.Discounts == nil || cfg.Discounts.CapInr != 150 {
		t.Fatalf("unexpected repair settings parsed: %+v", cfg)
	}

	alt, errs := ParseSettings([]byte(alterationSettingsJSON))
	if len(errs) > 0 || alt == nil {
		t.Fatalf("alteration settings failed: %v", errs)
	}
	if alt.Mode != ModeAlteration {
		t.Fatalf("expected alteration mode, got %s", alt.Mode)
	}

	// Reject visit slots enabled in alteration mode and requireCustomerApproval=false
	bad := `{
		"mode": "alteration", "name": "Bad", "address": "Here", "timezone": "Mars/Phobos",
		"languages": ["fr"], "owner": {"whatsapp": "123", "language": "fr"},
		"facts": {"visitChargeInr": -5, "serviceArea": "", "hours": ""},
		"visit": {"enabled": true, "slotMinutes": 5, "openHour": "18:00", "closeHour": "09:00", "technicians": []},
		"estimate": {"requireCustomerApproval": false},
		"staff": [],
		"payment": {"module": "cash"},
		"refund": {"limitInr": -1}
	}`
	_, errs = ParseSettings([]byte(bad))
	if len(errs) < 8 {
		t.Fatalf("expected many validation errors, got %d: %v", len(errs), errs)
	}
}

func TestSituation1_IntakeApprovedFactsOnly(t *testing.T) {
	ag, tr, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	res, err := ag.HandleInbound(ctx, InboundMessage{
		ID: "m1", From: "+919811111111", Name: "Suresh",
		Text: "My Daikin split AC is not cooling, how much to fix?",
	})
	if err != nil {
		t.Fatalf("HandleInbound: %v", err)
	}
	if res.JobID != "j-1" {
		t.Fatalf("expected j-1, got %s", res.JobID)
	}
	if len(tr.Sent) != 1 {
		t.Fatalf("expected 1 sent message, got %d", len(tr.Sent))
	}
	body := tr.Sent[0].Body
	if !strings.Contains(body, "₹300") || !strings.Contains(body, "Daikin") || !strings.Contains(body, "inspection") {
		t.Fatalf("intake reply missing approved facts: %q", body)
	}
	// Must never invent an unapproved repair price like ₹1,800
	if strings.Contains(body, "₹1,800") || strings.Contains(body, "₹2,500") {
		t.Fatalf("intake reply invented a repair price: %q", body)
	}
}

func TestSituation2_VisitSlotLockingNoDoubleBooking(t *testing.T) {
	ag, _, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r1, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "LG AC leaking water"})
	r2, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m2", From: "+919822222222", Text: "Voltas AC noise"})

	vb1, err := ag.BookVisit(ctx, r1.JobID, "tech-ravi", "2026-12-11", "10:00")
	if err != nil {
		t.Fatalf("first BookVisit failed: %v", err)
	}
	if vb1.SlotEnd != "11:00" {
		t.Fatalf("expected 11:00 end, got %s", vb1.SlotEnd)
	}

	// Same technician, same slot -> MUST fail with ErrSlotTaken
	_, err = ag.BookVisit(ctx, r2.JobID, "tech-ravi", "2026-12-11", "10:00")
	if !errors.Is(err, ErrSlotTaken) {
		t.Fatalf("expected ErrSlotTaken on double booking, got %v", err)
	}

	// Different technician, same slot -> succeeds
	vb2, err := ag.BookVisit(ctx, r2.JobID, "tech-arun", "2026-12-11", "10:00")
	if err != nil || vb2.TechnicianID != "tech-arun" {
		t.Fatalf("expected second technician booking to succeed, got %v, %v", vb2, err)
	}
}

func TestSituation3_4_5_EstimateExtraPartsAndStatus(t *testing.T) {
	ag, tr, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "Daikin AC not cooling"})

	// Unauthorized stranger cannot submit estimate
	if _, err := ag.SubmitEstimate(ctx, "+919999999999", r.JobID, []EstimateItem{{Description: "Fake", Qty: 1, UnitInr: 100}}, "", "", false); !errors.Is(err, ErrUnauthorizedStaff) {
		t.Fatalf("expected ErrUnauthorizedStaff, got %v", err)
	}

	// Situation 4: Staff submits est-v1 -> customer approves exact total -> moves to in_progress
	est1, err := ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{
		{Description: "Capacitor", Qty: 1, UnitInr: 1200},
		{Description: "Service labour", Qty: 1, UnitInr: 600},
	}, "Capacitor + labour", "", false)
	if err != nil || est1.Version != "est-v1" || est1.TotalInr != 1800 {
		t.Fatalf("unexpected est1: %+v, err=%v", est1, err)
	}

	// Trying to approve wrong amount (₹1,799 instead of ₹1,800) MUST fail!
	if _, _, err := ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v1", 1799); !errors.Is(err, ErrEstimateMismatch) {
		t.Fatalf("expected ErrEstimateMismatch on ₹1 difference, got %v", err)
	}

	// Exact approval succeeds -> in_progress
	_, job, err := ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v1", 1800)
	if err != nil || job.Status != StatusInProgress || job.ApprovedEstimateVer != "est-v1" || job.ApprovedTotalInr != 1800 {
		t.Fatalf("expected in_progress with est-v1 approved, got %+v, err=%v", job, err)
	}

	// Situation 3: Customer asks "is it ready?" while in_progress -> reads saved state, never says ready!
	stRes, err := ag.HandleInbound(ctx, InboundMessage{ID: "m-status", From: "+919811111111", Text: "is it ready?"})
	if err != nil {
		t.Fatalf("status check failed: %v", err)
	}
	if !strings.Contains(stRes.Reply, "NOT ready") || !strings.Contains(stRes.Reply, "in progress") {
		t.Fatalf("status reply should say not ready / in progress, got: %q", stRes.Reply)
	}

	// Situation 5: Staff adds extra part (est-v2) -> invalidates est-v1 approval, blocks ready until re-approved!
	est2, err := ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{
		{Description: "Capacitor", Qty: 1, UnitInr: 1200},
		{Description: "Service labour", Qty: 1, UnitInr: 600},
		{Description: "PCB relay board", Qty: 1, UnitInr: 950},
	}, "Added PCB relay", "", true)
	if err != nil || est2.Version != "est-v2" || est2.TotalInr != 2750 {
		t.Fatalf("unexpected est2: %+v, err=%v", est2, err)
	}

	job, _ = ag.Store.GetJob(r.JobID)
	if job.Status != StatusExtraWorkPending || job.ApprovedEstimateVer != "" || job.ApprovedTotalInr != 0 {
		t.Fatalf("prior approval was not invalidated: %+v", job)
	}

	// Cannot mark ready while extra work is unapproved
	if _, err := ag.MarkReadyForPickup(ctx, "+919000000010", r.JobID); !errors.Is(err, ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition marking ready with unapproved extra work, got %v", err)
	}
	// Approving stale est-v1 fails
	if _, _, err := ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v1", 1800); !errors.Is(err, ErrEstimateMismatch) {
		t.Fatalf("expected ErrEstimateMismatch for stale est-v1, got %v", err)
	}
	// Fresh approval of est-v2 with exact ₹2,750 succeeds
	_, job, err = ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v2", 2750)
	if err != nil || job.Status != StatusInProgress || job.ApprovedTotalInr != 2750 {
		t.Fatalf("est-v2 approval failed: %+v, err=%v", job, err)
	}

	// Staff without CanMarkReady cannot mark ready
	if _, err := ag.MarkReadyForPickup(ctx, "+919000000012", r.JobID); !errors.Is(err, ErrUnauthorizedStaff) {
		t.Fatalf("expected ErrUnauthorizedStaff for desk staff without CanMarkReady, got %v", err)
	}

	// Situation 7: Authorized staff marks ready -> pickup notice goes out ONCE with exact balance
	_, _ = ag.RecordVerifiedPayment(ctx, "+919000000001", r.JobID, "visit_advance", "upi_owner_marked", "UTR100", 300)
	beforeCount := len(tr.Sent)
	job, err = ag.MarkReadyForPickup(ctx, "+919000000010", r.JobID)
	if err != nil || job.Status != StatusReadyForPickup {
		t.Fatalf("MarkReadyForPickup failed: %+v, err=%v", job, err)
	}
	if len(tr.Sent) != beforeCount+1 {
		t.Fatalf("expected exactly 1 pickup notice, got %d new messages", len(tr.Sent)-beforeCount)
	}
	pickupMsg := tr.Sent[len(tr.Sent)-1]
	if !strings.Contains(pickupMsg.Body, "₹2,450") {
		t.Fatalf("pickup notice should include exact remaining balance ₹2,450 (2750 - 300), got: %q", pickupMsg.Body)
	}
}

func TestSituation6_SingleEstimateReminderAndStopOptOut(t *testing.T) {
	ag, tr, now, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "Samsung fridge issue"})
	_, _ = ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{{Description: "Thermostat", Qty: 1, UnitInr: 1400}}, "", "", false)

	// Tick before 24h -> 0 reminders
	*now += int64(12 * time.Hour / time.Millisecond)
	n, err := ag.Tick(ctx)
	if err != nil || n != 0 {
		t.Fatalf("expected 0 reminders at 12h, got %d, %v", n, err)
	}

	// Tick after 24h -> exactly 1 reminder
	*now += int64(13 * time.Hour / time.Millisecond)
	n, err = ag.Tick(ctx)
	if err != nil || n != 1 {
		t.Fatalf("expected 1 reminder at 25h, got %d, %v", n, err)
	}

	// Tick after another 48h -> 0 additional reminders!
	*now += int64(48 * time.Hour / time.Millisecond)
	n, err = ag.Tick(ctx)
	if err != nil || n != 0 {
		t.Fatalf("expected 0 further reminders, got %d, %v", n, err)
	}

	// STOP halts all future messages immediately
	stopRes, err := ag.HandleInbound(ctx, InboundMessage{ID: "m-stop", From: "+919811111111", Text: "STOP"})
	if err != nil || !stopRes.OptedOut {
		t.Fatalf("expected STOP opt-out, got %+v, %v", stopRes, err)
	}
	sentBefore := len(tr.Sent)
	_, _ = ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{{Description: "Thermostat + fan", Qty: 1, UnitInr: 1900}}, "", "", false)
	if len(tr.Sent) != sentBefore {
		t.Fatalf("expected 0 messages sent after STOP, got %d", len(tr.Sent)-sentBefore)
	}
}

func TestSituation8_AlterationPresetTrialAndPickup(t *testing.T) {
	ag, tr, _, _ := setupTestAgent(t, alterationSettingsJSON)
	ctx := context.Background()

	r, err := ag.HandleInbound(ctx, InboundMessage{
		ID: "m-alt-1", From: "+919833333333", Name: "Divya",
		Text: "Silk blouse sleeve tightening and lining alteration", PhotoRef: "photo://blouse-01.jpg",
		TrialDate: "2026-12-14", Language: "en",
	})
	if err != nil {
		t.Fatalf("alteration intake failed: %v", err)
	}
	job, _ := ag.Store.GetJob(r.JobID)
	if job.PhotoRef != "photo://blouse-01.jpg" || job.TrialDate != "2026-12-14" || job.BrandOrGarment != "blouse" {
		t.Fatalf("garment photo/trial/type not captured: %+v", job)
	}

	// Tailor submits alteration fee + trial date -> customer approves
	_, err = ag.SubmitEstimate(ctx, "+919000000020", r.JobID, []EstimateItem{{Description: "Blouse alteration + lining", Qty: 1, UnitInr: 650}}, "Trial on Dec 14", "2026-12-14", false)
	if err != nil {
		t.Fatalf("SubmitEstimate: %v", err)
	}
	_, _, err = ag.ApproveEstimate(ctx, "+919833333333", r.JobID, "est-v1", 650)
	if err != nil {
		t.Fatalf("ApproveEstimate: %v", err)
	}

	// Before tailor marks trial ready, status says NOT ready
	st, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m-st", From: "+919833333333", Text: "is it ready?"})
	if !strings.Contains(st.Reply, "NOT ready") {
		t.Fatalf("expected NOT ready before tailor mark, got %q", st.Reply)
	}

	// Tailor marks ready_for_trial -> sends ready_for_trial notice
	job, err = ag.MarkReadyForTrial(ctx, "+919000000020", r.JobID)
	if err != nil || job.Status != StatusReadyForTrial {
		t.Fatalf("MarkReadyForTrial failed: %+v, %v", job, err)
	}
	if tr.Sent[len(tr.Sent)-1].Kind != "ready_for_trial" {
		t.Fatalf("expected ready_for_trial notice, got %s", tr.Sent[len(tr.Sent)-1].Kind)
	}

	// Later tailor marks ready_for_pickup separately -> sends ready_for_pickup notice
	job, err = ag.MarkReadyForPickup(ctx, "+919000000020", r.JobID)
	if err != nil || job.Status != StatusReadyForPickup {
		t.Fatalf("MarkReadyForPickup failed: %+v, %v", job, err)
	}
	if tr.Sent[len(tr.Sent)-1].Kind != "ready_for_pickup" {
		t.Fatalf("expected ready_for_pickup notice, got %s", tr.Sent[len(tr.Sent)-1].Kind)
	}
}

func TestSituation9_HandoverSeparateAndUnverifiedPaymentClaim(t *testing.T) {
	ag, tr, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "LG AC repair"})
	_, _ = ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{{Description: "Fan motor", Qty: 1, UnitInr: 1500}}, "", "", false)
	_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v1", 1500)
	_, _ = ag.MarkReadyForPickup(ctx, "+919000000010", r.JobID)

	// Handover recorded while balance is still unpaid -> status becomes handed_over (NOT closed), handover timestamp set
	job, bal, err := ag.RecordHandover(ctx, "+919000000010", r.JobID)
	if err != nil || job.Status != StatusHandedOver || job.HandoverAtMs == 0 || bal != 1500 {
		t.Fatalf("expected handed_over with ₹1,500 unpaid, got status=%s handover=%d bal=%d err=%v", job.Status, job.HandoverAtMs, bal, err)
	}

	// Customer replies "I paid" with screenshot -> owner alerted, balance MUST stay ₹1,500 unpaid!
	claimRes, err := ag.HandleInbound(ctx, InboundMessage{
		ID: "m-paid", From: "+919811111111", Text: "I paid ₹1500 on UPI", PhotoRef: "photo://fake-utr.jpg",
	})
	if err != nil || claimRes.Action != "payment_claim_unverified" {
		t.Fatalf("expected payment_claim_unverified, got %+v, %v", claimRes, err)
	}
	paid, _, remaining, _ := ag.Store.VerifiedBalance(r.JobID)
	if paid != 0 || remaining != 1500 {
		t.Fatalf("customer 'I paid' must not mark balance paid! paid=%d remaining=%d", paid, remaining)
	}
	// Owner alert must be in outbox
	foundOwnerAlert := false
	for _, m := range tr.Sent {
		if m.Kind == "owner_payment_claim_alert" && m.Recipient == ag.Settings.Owner.WhatsApp {
			foundOwnerAlert = true
		}
	}
	if !foundOwnerAlert {
		t.Fatalf("expected owner_payment_claim_alert to owner")
	}

	// Owner verifies UPI payment -> now balance becomes 0 and handed_over job closes cleanly
	_, err = ag.RecordVerifiedPayment(ctx, "+919000000001", r.JobID, "balance", "upi_owner_marked", "UTR-REAL-999", 1500)
	if err != nil {
		t.Fatalf("RecordVerifiedPayment failed: %v", err)
	}
	job, _ = ag.Store.GetJob(r.JobID)
	_, _, remaining, _ = ag.Store.VerifiedBalance(r.JobID)
	if remaining != 0 || job.Status != StatusClosed {
		t.Fatalf("expected closed with 0 remaining after verified payment, got status=%s rem=%d", job.Status, remaining)
	}
}

func TestSituation10_VisitAdvanceRefundCapAndGuardHold(t *testing.T) {
	ag, _, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "Voltas AC check"})
	_, _ = ag.RecordVerifiedPayment(ctx, "+919000000001", r.JobID, "visit_advance", "upi_owner_marked", "UTR-ADV", 300)

	// Above paid amount (₹350 > ₹300) -> blocked!
	if _, err := ag.RequestVisitAdvanceRefund(ctx, "+919000000010", r.JobID, 350, "cancelled"); !errors.Is(err, ErrRefundExceedsPaid) {
		t.Fatalf("expected ErrRefundExceedsPaid, got %v", err)
	}

	// Above refund.limitInr (₹300 > ₹200) -> held for Guard/owner approval code!
	rr, err := ag.RequestVisitAdvanceRefund(ctx, "+919000000010", r.JobID, 300, "customer cancelled visit")
	if err != nil || rr.Status != "held_for_approval" || rr.ApprovalCode == "" {
		t.Fatalf("expected held_for_approval with code, got %+v, err=%v", rr, err)
	}

	// Wrong code rejected
	if _, err := ag.ApproveHeldRefund(ctx, "+919000000001", rr.ID, "WRONG1"); !errors.Is(err, ErrInvalidApproval) {
		t.Fatalf("expected ErrInvalidApproval, got %v", err)
	}
	// Non-owner cannot approve
	if _, err := ag.ApproveHeldRefund(ctx, "+919000000010", rr.ID, rr.ApprovalCode); !errors.Is(err, ErrUnauthorizedStaff) {
		t.Fatalf("expected ErrUnauthorizedStaff for technician approving refund, got %v", err)
	}
	// Owner approves with exact bound code -> completes once
	done, err := ag.ApproveHeldRefund(ctx, "+919000000001", rr.ID, rr.ApprovalCode)
	if err != nil || done.Status != "completed" {
		t.Fatalf("expected completed refund, got %+v, err=%v", done, err)
	}
	// Second refund for ₹100 now exceeds remaining paid (300 - 300 = 0) -> blocked!
	if _, err := ag.RequestVisitAdvanceRefund(ctx, "+919000000001", r.JobID, 100, "duplicate"); !errors.Is(err, ErrRefundExceedsPaid) {
		t.Fatalf("expected ErrRefundExceedsPaid on double refund, got %v", err)
	}
}

func TestSituation11_DisputedJobsStayOpenUntilOwnerResolves(t *testing.T) {
	ag, _, now, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "Daikin AC issue"})
	_, _ = ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{{Description: "Gas refill", Qty: 1, UnitInr: 2200}}, "", "", false)
	_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v1", 2200)

	// Customer raises dispute
	dRes, err := ag.HandleInbound(ctx, InboundMessage{ID: "m-disp", From: "+919811111111", Text: "Dispute: AC still leaking after repair"})
	if err != nil || dRes.Action != "dispute_opened" {
		t.Fatalf("expected dispute_opened, got %+v, %v", dRes, err)
	}

	// Advancing clock & ticking multiple times NEVER auto-closes disputed job
	*now += int64(7 * 24 * time.Hour / time.Millisecond)
	_, _ = ag.Tick(ctx)
	job, _ := ag.Store.GetJob(r.JobID)
	if job.Status != StatusDisputed {
		t.Fatalf("disputed job must stay disputed across ticks, got %s", job.Status)
	}

	// Technician cannot mark ready or resolve dispute
	if _, err := ag.MarkReadyForPickup(ctx, "+919000000010", r.JobID); !errors.Is(err, ErrDisputedJob) {
		t.Fatalf("expected ErrDisputedJob, got %v", err)
	}
	if _, err := ag.ResolveDispute(ctx, "+919000000010", r.JobID, "fixed", StatusClosed); !errors.Is(err, ErrUnauthorizedStaff) {
		t.Fatalf("expected ErrUnauthorizedStaff when technician tries to resolve dispute, got %v", err)
	}

	// Owner resolves dispute explicitly
	resolved, err := ag.ResolveDispute(ctx, "+919000000001", r.JobID, "Re-checked and sealed pipe", StatusReadyForPickup)
	if err != nil || resolved.Status != StatusReadyForPickup {
		t.Fatalf("owner dispute resolution failed: %+v, %v", resolved, err)
	}
}

func TestSituation12_CrashRestartAtMostOnceReadyNotice(t *testing.T) {
	ag, tr, now, dir := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "Daikin AC repair"})
	_, _ = ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{{Description: "Service", Qty: 1, UnitInr: 600}}, "", "", false)
	_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", r.JobID, "est-v1", 600)

	// Simulate crash AFTER SQLite commit (ready_for_pickup + queued outbound) and BEFORE WhatsApp send completes
	tr.FailNext = true
	_, err := ag.MarkReadyForPickup(ctx, "+919000000010", r.JobID)
	if err == nil {
		t.Fatalf("expected simulated transport error")
	}
	// Verify zero ready_for_pickup messages were sent before crash
	for _, m := range tr.Sent {
		if m.Kind == "ready_for_pickup" {
			t.Fatalf("ready_for_pickup should not have been delivered before crash")
		}
	}

	// Close store and reopen fresh (simulating process restart)
	_ = ag.Store.Close()
	st2, err := OpenStore(dir)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer st2.Close()

	tr2 := &MemoryTransport{}
	ag2 := NewAgent(ag.Settings, st2, tr2, nil, func() int64 { return *now })

	// Recovery tick flushes the queued ready notice ONCE
	if _, err := ag2.Tick(ctx); err != nil {
		t.Fatalf("recovery tick failed: %v", err)
	}
	if len(tr2.Sent) != 1 || tr2.Sent[0].Kind != "ready_for_pickup" {
		t.Fatalf("expected 1 recovered ready_for_pickup notice, got %+v", tr2.Sent)
	}

	// Second tick / restart sends ZERO duplicates
	if _, err := ag2.Tick(ctx); err != nil {
		t.Fatalf("second tick failed: %v", err)
	}
	if len(tr2.Sent) != 1 {
		t.Fatalf("expected no duplicate notices after recovery, got %d", len(tr2.Sent))
	}
}

func TestFourLanguagesDiscountsReportAndParts(t *testing.T) {
	ag, _, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	// Test all 4 languages produce distinct localized intake replies
	seenBodies := map[string]bool{}
	for i, lang := range SupportedLanguages {
		res, err := ag.HandleInbound(ctx, InboundMessage{
			ID: "lang-" + lang, From: "+91984444444" + string(rune('1'+i)),
			Text: "Daikin AC check", Language: lang,
		})
		if err != nil {
			t.Fatalf("lang %s intake failed: %v", lang, err)
		}
		if seenBodies[res.Reply] {
			t.Fatalf("duplicate reply for language %s: %q", lang, res.Reply)
		}
		seenBodies[res.Reply] = true
	}

	// Test discounts integration (ac-service list ₹600, floor ₹500, cap 10% = ₹60)
	out1, deal1, err := ag.EvaluateDiscount("j-1", "ac-service", 1, 550)
	if err != nil || out1.Kind != discounts.WithinCap || deal1 == nil || deal1.State != discounts.Agreed {
		t.Fatalf("expected WithinCap discount, got %+v, %+v, %v", out1, deal1, err)
	}
	out2, deal2, err := ag.EvaluateDiscount("j-1", "ac-service", 1, 510)
	if err != nil || out2.Kind != discounts.AskOwner || deal2 == nil || deal2.State != discounts.Asked {
		t.Fatalf("expected AskOwner discount, got %+v, %+v, %v", out2, deal2, err)
	}
	out3, deal3, err := ag.EvaluateDiscount("j-1", "ac-service", 1, 450)
	if err != nil || out3.Kind != discounts.BelowFloor || deal3 != nil {
		t.Fatalf("expected BelowFloor block, got %+v, %+v, %v", out3, deal3, err)
	}

	// Report & parts helpers
	rep, err := ag.Store.BuildReport(ag.Settings)
	if err != nil || rep.JobsOpened != 4 {
		t.Fatalf("unexpected report: %+v, err=%v", rep, err)
	}
	if !OwnsCase("j-14") || OwnsCase("o-3") {
		t.Fatalf("OwnsCase mismatch")
	}
	if c := ag.ClaimOwner(messaging.InboundMessage{Text: "ready j-1"}); c != runtime.ClaimCommand {
		t.Fatalf("expected ClaimCommand for staff command, got %v", c)
	}
}

func TestAuditLogAppendOnlyAndHTTPAdapters(t *testing.T) {
	ag, _, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()
	_, _ = ag.HandleInbound(ctx, InboundMessage{ID: "m1", From: "+919811111111", Text: "Daikin AC check"})

	// Audit log must reject UPDATE and DELETE
	if _, err := ag.Store.db.Exec("UPDATE audit_log SET action = 'tampered' WHERE seq = 1"); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected append-only refusal on UPDATE, got %v", err)
	}
	if _, err := ag.Store.db.Exec("DELETE FROM audit_log WHERE seq = 1"); err == nil || !strings.Contains(err.Error(), "append-only") {
		t.Fatalf("expected append-only refusal on DELETE, got %v", err)
	}
}

type staticGuard struct{ decision GuardDecision }

func (g staticGuard) CheckRefund(_ context.Context, _, _ string, _ int64, _ string) (GuardDecision, error) {
	return g.decision, nil
}

func TestGuardUnknownDecisionFailsClosed(t *testing.T) {
	ag, _, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()

	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m-fc", From: "+919811111111", Text: "AC repair"})
	if _, err := ag.RecordVerifiedPayment(ctx, "+919000000001", r.JobID, "visit_advance", "upi_owner_marked", "ref1", 300); err != nil {
		t.Fatalf("RecordVerifiedPayment: %v", err)
	}

	for _, status := range []string{"", "unknown", "ALLOW"} {
		ag.Guard = staticGuard{decision: GuardDecision{Status: status, Reason: "unexpected"}}
		rr, err := ag.RequestVisitAdvanceRefund(ctx, "+919000000001", r.JobID, 100, "test")
		if err == nil || rr != nil {
			t.Fatalf("status=%q: expected fail-closed error, got rr=%+v err=%v", status, rr, err)
		}
	}
	refs, err := ag.Store.RefundsForJob(r.JobID)
	if err != nil || len(refs) != 0 {
		t.Fatalf("expected 0 saved refunds after unknown Guard statuses, got %+v err=%v", refs, err)
	}
}

func TestSaveEstimateRejectsNegativeAndOverflowAndRandomApprovalCode(t *testing.T) {
	ag, _, _, _ := setupTestAgent(t, repairSettingsJSON)
	ctx := context.Background()
	r, _ := ag.HandleInbound(ctx, InboundMessage{ID: "m-ov", From: "+919811111112", Text: "AC repair"})

	// Negative UnitInr rejected.
	if _, err := ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{
		{Description: "Credit", Qty: 1, UnitInr: -100},
		{Description: "Service", Qty: 1, UnitInr: 600},
	}, "", "", false); err == nil {
		t.Fatal("expected error for negative UnitInr")
	}

	// Qty * UnitInr overflow rejected.
	if _, err := ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{
		{Description: "Huge", Qty: 1 << 40, UnitInr: 1 << 40},
	}, "", "", false); err == nil {
		t.Fatal("expected error for Qty * UnitInr overflow")
	}

	// Sum overflow rejected.
	if _, err := ag.SubmitEstimate(ctx, "+919000000010", r.JobID, []EstimateItem{
		{Description: "A", Qty: 1, UnitInr: 1 << 62},
		{Description: "B", Qty: 1, UnitInr: 1 << 62},
	}, "", "", false); err == nil {
		t.Fatal("expected error for estimate total sum overflow")
	}

	// RefundApprovalCode uses CSPRNG (should not produce identical code across 10 calls for identical inputs).
	seen := map[string]bool{}
	for i := 0; i < 10; i++ {
		c := RefundApprovalCode("j-1", "pay-1", 500)
		if len(c) != 6 {
			t.Fatalf("expected 6-char code, got %q", c)
		}
		seen[c] = true
	}
	if len(seen) < 2 {
		t.Fatalf("expected CSPRNG RefundApprovalCode to vary across calls, got %v", seen)
	}
}
