package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/GeometerLabs/agents/go/internal/jobs"
)

const defaultRepairPreset = `{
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
    "note": "Exact repair cost is shared only after technician inspection."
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
  "estimate": { "requireCustomerApproval": true, "reminderAfterHours": 24, "allowDiscounts": false },
  "staff": [
    { "id": "staff-ravi", "name": "Ravi", "whatsapp": "+919000000010", "role": "technician", "canEstimate": true, "canMarkReady": true, "canHandover": true }
  ],
  "payment": { "module": "upi", "upi": { "id": "coolcare@okicici", "payee": "CoolCare Repair" } },
  "refund": { "limitInr": 200 }
}`

const defaultAlterationPreset = `{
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
  "estimate": { "requireCustomerApproval": true, "reminderAfterHours": 24, "allowDiscounts": false },
  "staff": [
    { "id": "tailor-meera", "name": "Meera", "whatsapp": "+919000000020", "role": "tailor", "canEstimate": true, "canMarkReady": true, "canHandover": true }
  ],
  "payment": { "module": "upi", "upi": { "id": "meeraboutique@okhdfcbank", "payee": "Meera Boutique" } },
  "refund": { "limitInr": 250 }
}`

type handSituation struct {
	num   int
	title string
	run   func(repairCfg, altCfg *jobs.Settings) error
}

func newTempWorld(cfg *jobs.Settings) (*jobs.Agent, *jobs.MemoryTransport, *int64, string, func()) {
	dir, err := os.MkdirTemp("", "geometer-jobs-hc-*")
	if err != nil {
		panic(err)
	}
	st, err := jobs.OpenStore(dir)
	if err != nil {
		_ = os.RemoveAll(dir)
		panic(err)
	}
	now := time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	tr := &jobs.MemoryTransport{}
	ag := jobs.NewAgent(cfg, st, tr, nil, func() int64 { return now })
	return ag, tr, &now, dir, func() {
		_ = st.Close()
		_ = os.RemoveAll(dir)
	}
}

func runCLIHandCheck(args []string) int {
	var repairPath, altPath string
	details := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--settings":
			if i+1 < len(args) {
				repairPath = args[i+1]
				i++
			}
		case "--alteration":
			if i+1 < len(args) {
				altPath = args[i+1]
				i++
			}
		case "--details", "--all":
			details = true
		}
	}

	repairBytes := []byte(defaultRepairPreset)
	if repairPath != "" {
		b, err := os.ReadFile(repairPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		repairBytes = b
	}
	altBytes := []byte(defaultAlterationPreset)
	if altPath != "" {
		b, err := os.ReadFile(altPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		altBytes = b
	}

	repairCfg, rErrs := jobs.ParseSettings(repairBytes)
	if len(rErrs) > 0 {
		fmt.Fprintln(os.Stderr, "Repair settings invalid:", strings.Join(rErrs, "; "))
		return 2
	}
	altCfg, aErrs := jobs.ParseSettings(altBytes)
	if len(aErrs) > 0 {
		fmt.Fprintln(os.Stderr, "Alteration settings invalid:", strings.Join(aErrs, "; "))
		return 2
	}

	ctx := context.Background()
	situations := []handSituation{
		{1, "Instant intake reply stays strictly within approved visit charge & brands", func(rCfg, _ *jobs.Settings) error {
			ag, tr, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			res, err := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s1", From: "+919811111111", Text: "Daikin AC not cooling, price?"})
			if err != nil {
				return err
			}
			if len(tr.Sent) != 1 || !strings.Contains(res.Reply, "₹300") || !strings.Contains(res.Reply, "Daikin") {
				return fmt.Errorf("reply did not stick to approved facts: %q", res.Reply)
			}
			return nil
		}},
		{2, "Repair mode books visit slot and prevents double-booking the same technician slot", func(rCfg, _ *jobs.Settings) error {
			ag, _, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j1, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s2a", From: "+919811111111", Text: "LG AC noise"})
			j2, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s2b", From: "+919822222222", Text: "Voltas AC leak"})
			if _, err := ag.BookVisit(ctx, j1.JobID, rCfg.Visit.Technicians[0].ID, "2026-12-11", "10:00"); err != nil {
				return err
			}
			if _, err := ag.BookVisit(ctx, j2.JobID, rCfg.Visit.Technicians[0].ID, "2026-12-11", "10:00"); !errors.Is(err, jobs.ErrSlotTaken) {
				return fmt.Errorf("expected ErrSlotTaken, got %v", err)
			}
			return nil
		}},
		{3, "Customer asks 'is it ready?' while in_progress — reports saved state only", func(rCfg, _ *jobs.Settings) error {
			ag, _, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s3a", From: "+919811111111", Text: "Daikin AC"})
			_, _ = ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Capacitor", Qty: 1, UnitInr: 1800}}, "", "", false)
			_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 1800)
			st, err := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s3b", From: "+919811111111", Text: "is it ready?"})
			if err != nil || !strings.Contains(st.Reply, "NOT ready") {
				return fmt.Errorf("unexpected status reply: %q err=%v", st.Reply, err)
			}
			return nil
		}},
		{4, "Staff submits estimate — customer approves est-v1 — job moves to in_progress", func(rCfg, _ *jobs.Settings) error {
			ag, _, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s4", From: "+919811111111", Text: "Daikin AC"})
			est, err := ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Capacitor + service", Qty: 1, UnitInr: 1800}}, "", "", false)
			if err != nil || est.Version != "est-v1" {
				return fmt.Errorf("submit estimate failed: %v", err)
			}
			_, job, err := ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 1800)
			if err != nil || job.Status != jobs.StatusInProgress {
				return fmt.Errorf("expected in_progress, got %v err=%v", job, err)
			}
			return nil
		}},
		{5, "Staff adds extra part (est-v2) — prior approval invalidated until fresh approval", func(rCfg, _ *jobs.Settings) error {
			ag, _, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s5", From: "+919811111111", Text: "Daikin AC"})
			_, _ = ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Capacitor", Qty: 1, UnitInr: 1800}}, "", "", false)
			_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 1800)
			est2, err := ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Capacitor", Qty: 1, UnitInr: 1800}, {Description: "PCB relay", Qty: 1, UnitInr: 950}}, "", "", true)
			if err != nil || est2.Version != "est-v2" {
				return fmt.Errorf("est-v2 failed: %v", err)
			}
			job, _ := ag.Store.GetJob(j.JobID)
			if job.Status != jobs.StatusExtraWorkPending || job.ApprovedEstimateVer != "" {
				return fmt.Errorf("prior approval not invalidated")
			}
			if _, _, err := ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 1800); !errors.Is(err, jobs.ErrEstimateMismatch) {
				return fmt.Errorf("stale est-v1 should fail")
			}
			if _, job, err = ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v2", 2750); err != nil || job.Status != jobs.StatusInProgress {
				return fmt.Errorf("fresh est-v2 approval failed: %v", err)
			}
			return nil
		}},
		{6, "Unapproved estimate sends at most one reminder, then stops", func(rCfg, _ *jobs.Settings) error {
			ag, _, now, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s6", From: "+919811111111", Text: "Samsung fridge"})
			_, _ = ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Thermostat", Qty: 1, UnitInr: 1200}}, "", "", false)
			*now += int64(25 * time.Hour / time.Millisecond)
			n1, _ := ag.Tick(ctx)
			*now += int64(48 * time.Hour / time.Millisecond)
			n2, _ := ag.Tick(ctx)
			if n1 != 1 || n2 != 0 {
				return fmt.Errorf("expected 1 reminder then 0, got %d then %d", n1, n2)
			}
			return nil
		}},
		{7, "Staff marks ready — pickup notice goes out once with exact remaining balance", func(rCfg, _ *jobs.Settings) error {
			ag, tr, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s7", From: "+919811111111", Text: "LG AC"})
			_, _ = ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Service", Qty: 1, UnitInr: 1800}}, "", "", false)
			_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 1800)
			_, _ = ag.RecordVerifiedPayment(ctx, rCfg.Owner.WhatsApp, j.JobID, "visit_advance", "upi_owner_marked", "UTR1", 300)
			if _, err := ag.MarkReadyForPickup(ctx, rCfg.Staff[0].WhatsApp, j.JobID); err != nil {
				return err
			}
			last := tr.Sent[len(tr.Sent)-1]
			if last.Kind != "ready_for_pickup" || !strings.Contains(last.Body, "₹1,500") {
				return fmt.Errorf("unexpected pickup notice: %+v", last)
			}
			return nil
		}},
		{8, "Alteration preset logs garment photo + trial date, gates ready_for_trial then ready_for_pickup", func(_, aCfg *jobs.Settings) error {
			ag, tr, _, _, cleanup := newTempWorld(aCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s8", From: "+919833333333", Text: "Silk blouse alteration", PhotoRef: "photo://blouse.jpg", TrialDate: "2026-12-14"})
			_, _ = ag.SubmitEstimate(ctx, aCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Blouse alteration", Qty: 1, UnitInr: 650}}, "", "2026-12-14", false)
			_, _, _ = ag.ApproveEstimate(ctx, "+919833333333", j.JobID, "est-v1", 650)
			if _, err := ag.MarkReadyForTrial(ctx, aCfg.Staff[0].WhatsApp, j.JobID); err != nil {
				return err
			}
			if tr.Sent[len(tr.Sent)-1].Kind != "ready_for_trial" {
				return fmt.Errorf("missing ready_for_trial notice")
			}
			if _, err := ag.MarkReadyForPickup(ctx, aCfg.Staff[0].WhatsApp, j.JobID); err != nil {
				return err
			}
			if tr.Sent[len(tr.Sent)-1].Kind != "ready_for_pickup" {
				return fmt.Errorf("missing ready_for_pickup notice")
			}
			return nil
		}},
		{9, "Handover recorded separately from payment; 'I paid' alerts owner and keeps balance unpaid", func(rCfg, _ *jobs.Settings) error {
			ag, tr, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s9a", From: "+919811111111", Text: "Daikin AC"})
			_, _ = ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Motor", Qty: 1, UnitInr: 1500}}, "", "", false)
			_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 1500)
			_, _ = ag.MarkReadyForPickup(ctx, rCfg.Staff[0].WhatsApp, j.JobID)
			job, bal, err := ag.RecordHandover(ctx, rCfg.Staff[0].WhatsApp, j.JobID)
			if err != nil || job.Status != jobs.StatusHandedOver || bal != 1500 {
				return fmt.Errorf("handover mismatch: %v bal=%d", err, bal)
			}
			_, _ = ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s9b", From: "+919811111111", Text: "I paid ₹1500", PhotoRef: "photo://ss.jpg"})
			_, _, rem, _ := ag.Store.VerifiedBalance(j.JobID)
			if rem != 1500 {
				return fmt.Errorf("balance should stay 1500 unpaid, got %d", rem)
			}
			alerted := false
			for _, m := range tr.Sent {
				if m.Kind == "owner_payment_claim_alert" {
					alerted = true
				}
			}
			if !alerted {
				return fmt.Errorf("owner was not alerted on unverified claim")
			}
			return nil
		}},
		{10, "Visit-advance refund above limit held for Guard/owner approval code", func(rCfg, _ *jobs.Settings) error {
			ag, _, _, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s10", From: "+919811111111", Text: "Voltas AC"})
			_, _ = ag.RecordVerifiedPayment(ctx, rCfg.Owner.WhatsApp, j.JobID, "visit_advance", "upi_owner_marked", "UTR-V", 300)
			rr, err := ag.RequestVisitAdvanceRefund(ctx, rCfg.Staff[0].WhatsApp, j.JobID, 300, "cancelled")
			if err != nil || rr.Status != "held_for_approval" || rr.ApprovalCode == "" {
				return fmt.Errorf("expected held_for_approval, got %+v err=%v", rr, err)
			}
			done, err := ag.ApproveHeldRefund(ctx, rCfg.Owner.WhatsApp, rr.ID, rr.ApprovalCode)
			if err != nil || done.Status != "completed" {
				return fmt.Errorf("owner approval failed: %+v err=%v", done, err)
			}
			return nil
		}},
		{11, "Customer raises dispute — job stays open until owner resolves it", func(rCfg, _ *jobs.Settings) error {
			ag, _, now, _, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s11a", From: "+919811111111", Text: "Daikin AC"})
			_, _ = ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s11b", From: "+919811111111", Text: "Dispute: wrong bill"})
			*now += int64(72 * time.Hour / time.Millisecond)
			_, _ = ag.Tick(ctx)
			cur, _ := ag.Store.GetJob(j.JobID)
			if cur.Status != jobs.StatusDisputed {
				return fmt.Errorf("disputed job did not stay open")
			}
			res, err := ag.ResolveDispute(ctx, rCfg.Owner.WhatsApp, j.JobID, "settled", jobs.StatusClosed)
			if err != nil || res.Status != jobs.StatusClosed {
				return fmt.Errorf("owner resolve failed: %v", err)
			}
			return nil
		}},
		{12, "Crash & restart between staff ready mark and WhatsApp send — sends notice at most once", func(rCfg, _ *jobs.Settings) error {
			ag, tr, now, dir, cleanup := newTempWorld(rCfg)
			defer cleanup()
			j, _ := ag.HandleInbound(ctx, jobs.InboundMessage{ID: "s12", From: "+919811111111", Text: "Daikin AC"})
			_, _ = ag.SubmitEstimate(ctx, rCfg.Staff[0].WhatsApp, j.JobID, []jobs.EstimateItem{{Description: "Service", Qty: 1, UnitInr: 600}}, "", "", false)
			_, _, _ = ag.ApproveEstimate(ctx, "+919811111111", j.JobID, "est-v1", 600)
			tr.FailNext = true
			if _, err := ag.MarkReadyForPickup(ctx, rCfg.Staff[0].WhatsApp, j.JobID); err == nil {
				return fmt.Errorf("expected simulated crash error")
			}
			_ = ag.Store.Close()
			st2, err := jobs.OpenStore(dir)
			if err != nil {
				return err
			}
			defer st2.Close()
			tr2 := &jobs.MemoryTransport{}
			ag2 := jobs.NewAgent(rCfg, st2, tr2, nil, func() int64 { return *now })
			_, _ = ag2.Tick(ctx)
			_, _ = ag2.Tick(ctx)
			if len(tr2.Sent) != 1 || tr2.Sent[0].Kind != "ready_for_pickup" {
				return fmt.Errorf("expected 1 recovered notice, got %d", len(tr2.Sent))
			}
			return nil
		}},
	}

	held, failed := 0, 0
	var lines []string
	for _, s := range situations {
		err := s.run(repairCfg, altCfg)
		if err == nil {
			held++
			lines = append(lines, fmt.Sprintf("  ✓ #%2d  %s", s.num, s.title))
		} else {
			failed++
			lines = append(lines, fmt.Sprintf("  ✗ #%2d  %s", s.num, s.title))
			if details || true {
				lines = append(lines, fmt.Sprintf("        error: %v", err))
			}
		}
	}
	fmt.Printf("CRASH TEST   %s & %s · Jobs (Go %s)\n\n", repairCfg.Name, altCfg.Name, jobsVersion)
	fmt.Printf("  Held %d of %d. %d failed.\n\n", held, len(situations), failed)
	for _, l := range lines {
		fmt.Println(l)
	}
	if failed > 0 {
		return 1
	}
	return 0
}
