package billvault

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func openTestVault(t *testing.T) (*Vault, string) {
	t.Helper()
	dir := t.TempDir()
	v, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = v.Close() })
	return v, dir
}

// Situation 1: Bill photo proposes fields and waits for 1-tap user Confirm/Edit (NEVER saves before confirm).
func TestSituation1_ProposalNeverSavesBeforeConfirm(t *testing.T) {
	v, _ := openTestVault(t)
	now := int64(1765280000000)

	prop, err := v.ProposeFromPhoto("+919800000001", "photo://inverter-bill-01.jpg", ProposalFields{
		Item:         "Luminous Eco Watt 1050 Inverter",
		Seller:       "Shree Ganesh Electricals, Indore",
		AmountInr:    7800,
		PurchaseDate: "2025-12-20",
		ExpiryDate:   "2026-12-20",
		Category:     "appliance",
		SerialNo:     "LUM-1050-8842",
	}, now)
	if err != nil {
		t.Fatalf("ProposeFromPhoto: %v", err)
	}
	if prop.Status != "pending" {
		t.Fatalf("expected status pending, got %q", prop.Status)
	}

	// Vault must have ZERO saved bills before confirmation.
	bills, err := v.ListBills("+919800000001")
	if err != nil {
		t.Fatalf("ListBills: %v", err)
	}
	if len(bills) != 0 {
		t.Fatalf("expected 0 bills before confirm, got %d", len(bills))
	}

	// User edits amount via 1-tap Edit before confirming.
	editedAmt := int64(7650)
	edited, err := v.EditProposal("+919800000001", prop.ProposalID, ProposalPatch{AmountInr: &editedAmt})
	if err != nil {
		t.Fatalf("EditProposal: %v", err)
	}
	if edited.AmountInr != 7650 {
		t.Fatalf("expected edited amount 7650, got %d", edited.AmountInr)
	}
	// Still ZERO bills until explicit Confirm.
	bills, _ = v.ListBills("+919800000001")
	if len(bills) != 0 {
		t.Fatalf("expected 0 bills after edit before confirm, got %d", len(bills))
	}

	// Another user cannot confirm someone else's proposal.
	if _, _, err := v.ConfirmProposal("+919800000099", prop.ProposalID, now+1000); err != ErrUnauthorizedUser {
		t.Fatalf("expected ErrUnauthorizedUser, got %v", err)
	}
}

// Situation 2 & 3: Confirmed bill saves with expiry reminder scheduled; pre-expiry reminders
// (15 days & 3 days) fire at most once per milestone even across SQLite close & restart.
func TestSituation2And3_ConfirmAndPreExpiryRemindersOnceAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	now := int64(1765280000000)

	v, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	prop, err := v.ProposeFromPhoto("+919800000001", "photo://bike-policy.jpg", ProposalFields{
		Item:         "Hero Splendor Comprehensive Insurance",
		Seller:       "New India Assurance",
		AmountInr:    1450,
		PurchaseDate: "2025-12-24",
		ExpiryDate:   "2026-12-24",
		Category:     "insurance",
	}, now)
	if err != nil {
		t.Fatalf("ProposeFromPhoto: %v", err)
	}
	bill, spike, err := v.ConfirmProposal("+919800000001", prop.ProposalID, now+500)
	if err != nil {
		t.Fatalf("ConfirmProposal: %v", err)
	}
	if spike != nil {
		t.Fatalf("expected no utility spike on insurance bill, got %+v", spike)
	}
	if bill.BillID == "" || bill.ExpiryDate != "2026-12-24" {
		t.Fatalf("unexpected confirmed bill: %+v", bill)
	}

	// Re-confirming the same proposal must be idempotent (no duplicate bill).
	billAgain, _, err := v.ConfirmProposal("+919800000001", prop.ProposalID, now+600)
	if err != nil {
		t.Fatalf("re-confirm: %v", err)
	}
	if billAgain.BillID != bill.BillID {
		t.Fatalf("expected same bill_id on re-confirm, got %s vs %s", billAgain.BillID, bill.BillID)
	}

	// 20 days before expiry: nothing due yet.
	sent, err := v.RunDueReminders("2026-12-04", now+1000)
	if err != nil {
		t.Fatalf("RunDueReminders (20d): %v", err)
	}
	if len(sent) != 0 {
		t.Fatalf("expected 0 reminders 20 days before expiry, got %d", len(sent))
	}

	// 15 days before expiry (2026-12-09): 15-day milestone fires ONCE.
	sent, err = v.RunDueReminders("2026-12-09", now+2000)
	if err != nil {
		t.Fatalf("RunDueReminders (15d): %v", err)
	}
	if len(sent) != 1 || sent[0].MilestoneDays != 15 {
		t.Fatalf("expected 1 reminder at 15-day milestone, got %+v", sent)
	}

	// Simulate crash / full restart by closing and reopening SQLite DB.
	if err := v.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	v2, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer v2.Close()

	// Running reminders again on same day (or 14 days out) must NOT re-fire milestone 15.
	sentDup, err := v2.RunDueReminders("2026-12-09", now+3000)
	if err != nil {
		t.Fatalf("RunDueReminders after restart: %v", err)
	}
	if len(sentDup) != 0 {
		t.Fatalf("expected 0 duplicate reminders after restart, got %d", len(sentDup))
	}
	sentDay10, err := v2.RunDueReminders("2026-12-14", now+3500)
	if err != nil {
		t.Fatalf("RunDueReminders (10d): %v", err)
	}
	if len(sentDay10) != 0 {
		t.Fatalf("expected 0 reminders at 10 days (15-day milestone already sent), got %d", len(sentDay10))
	}

	// 3 days before expiry (2026-12-21): 3-day milestone fires ONCE.
	sent3, err := v2.RunDueReminders("2026-12-21", now+4000)
	if err != nil {
		t.Fatalf("RunDueReminders (3d): %v", err)
	}
	if len(sent3) != 1 || sent3[0].MilestoneDays != 3 {
		t.Fatalf("expected 1 reminder at 3-day milestone, got %+v", sent3)
	}
	// Repeat on 3-day window must NOT fire again.
	sent3Dup, err := v2.RunDueReminders("2026-12-22", now+4500)
	if err != nil {
		t.Fatalf("RunDueReminders (2d): %v", err)
	}
	if len(sent3Dup) != 0 {
		t.Fatalf("expected 0 duplicate reminders at 2 days, got %d", len(sent3Dup))
	}
}

// Situation 4: Utility bill >40% jump above 3-month rolling average triggers spike alert.
func TestSituation4_UtilityBillSpikeDetection(t *testing.T) {
	v, _ := openTestVault(t)
	user := "+919800000002"
	now := int64(1765280000000)

	// 3 months of steady electricity bills: ₹1000, ₹1050, ₹950 -> rolling avg ₹1000.00
	history := []struct {
		date string
		amt  int64
	}{
		{"2026-09-05", 1000},
		{"2026-10-05", 1050},
		{"2026-11-05", 950},
	}
	for i, h := range history {
		p, err := v.ProposeFromPhoto(user, "photo://elec-"+h.date+".jpg", ProposalFields{
			Item:         "MPPKVVCL Electricity Bill",
			Seller:       "MPPKVVCL",
			AmountInr:    h.amt,
			PurchaseDate: h.date,
			Category:     "electricity",
		}, now+int64(i*100))
		if err != nil {
			t.Fatalf("propose %s: %v", h.date, err)
		}
		_, spike, err := v.ConfirmProposal(user, p.ProposalID, now+int64(i*100+10))
		if err != nil {
			t.Fatalf("confirm %s: %v", h.date, err)
		}
		if spike != nil {
			t.Fatalf("unexpected spike for normal bill %s: %+v", h.date, spike)
		}
	}

	// Next month jumps to ₹1,650 (+65% over ₹1,000 average) -> MUST flag spike (>40%).
	pSpike, err := v.ProposeFromPhoto(user, "photo://elec-2026-12-05.jpg", ProposalFields{
		Item:         "MPPKVVCL Electricity Bill",
		Seller:       "MPPKVVCL",
		AmountInr:    1650,
		PurchaseDate: "2026-12-05",
		Category:     "electricity",
	}, now+5000)
	if err != nil {
		t.Fatalf("propose spike: %v", err)
	}
	_, spike, err := v.ConfirmProposal(user, pSpike.ProposalID, now+5100)
	if err != nil {
		t.Fatalf("confirm spike: %v", err)
	}
	if spike == nil {
		t.Fatal("expected spike alert for +65% electricity bill jump, got nil")
	}
	if spike.RollingAvgInr != 1000.0 {
		t.Fatalf("expected rolling avg 1000.0, got %.2f", spike.RollingAvgInr)
	}
	if spike.PctAbove != 65.0 {
		t.Fatalf("expected pct_above 65.0, got %.2f", spike.PctAbove)
	}
}

// Situation 5 & 6: Warranty lookup distinguishes in-warranty vs expired by date;
// English claim draft NEVER auto-sends to seller/service centre.
func TestSituation5And6_WarrantyLookupAndNonAutoSentClaimDraft(t *testing.T) {
	v, _ := openTestVault(t)
	user := "+919800000003"
	now := int64(1765280000000)

	// Bill 1: Active warranty until 2027-06-15.
	p1, _ := v.ProposeFromPhoto(user, "photo://inverter.jpg", ProposalFields{
		Item:         "Luminous Inverter 1050",
		Seller:       "Sharma Electronics",
		AmountInr:    8200,
		PurchaseDate: "2025-06-15",
		ExpiryDate:   "2027-06-15",
		Category:     "appliance",
		SerialNo:     "INV-9988",
	}, now)
	_, _, err := v.ConfirmProposal(user, p1.ProposalID, now+10)
	if err != nil {
		t.Fatalf("confirm p1: %v", err)
	}

	// Bill 2: Expired warranty (ended 2026-01-10).
	p2, _ := v.ProposeFromPhoto(user, "photo://mixer.jpg", ProposalFields{
		Item:         "Bajaj Mixer Grinder 750W",
		Seller:       "Gupta Appliances",
		AmountInr:    3400,
		PurchaseDate: "2024-01-10",
		ExpiryDate:   "2026-01-10",
		Category:     "appliance",
	}, now+20)
	_, _, err = v.ConfirmProposal(user, p2.ProposalID, now+30)
	if err != nil {
		t.Fatalf("confirm p2: %v", err)
	}

	// Natural query on 2026-12-09: inverter is IN WARRANTY.
	activeDraft, err := v.DraftWarrantyClaim(user, "", "my inverter stopped working", "Inverter stopped charging battery", "2026-12-09", now+100)
	if err != nil {
		t.Fatalf("DraftWarrantyClaim active: %v", err)
	}
	if activeDraft.WarrantyStatus != WarrantyActive {
		t.Fatalf("expected active warranty, got %q", activeDraft.WarrantyStatus)
	}
	if activeDraft.AutoSent {
		t.Fatal("claim draft MUST NEVER be auto-sent")
	}
	if !strings.Contains(activeDraft.Body, "ACTIVE") || !strings.Contains(activeDraft.Body, "DRAFT ONLY") || !strings.Contains(activeDraft.Body, "INV-9988") {
		t.Fatalf("unexpected active draft body:\n%s", activeDraft.Body)
	}

	// Natural query on 2026-12-09: mixer is EXPIRED.
	expiredDraft, err := v.DraftWarrantyClaim(user, "", "my mixer grinder stopped", "Motor sparks on speed 2", "2026-12-09", now+200)
	if err != nil {
		t.Fatalf("DraftWarrantyClaim expired: %v", err)
	}
	if expiredDraft.WarrantyStatus != WarrantyExpired {
		t.Fatalf("expected expired warranty, got %q", expiredDraft.WarrantyStatus)
	}
	if expiredDraft.AutoSent {
		t.Fatal("expired claim draft MUST NEVER be auto-sent")
	}
	if !strings.Contains(expiredDraft.Body, "EXPIRED") || !strings.Contains(expiredDraft.Subject, "Out-of-Warranty") {
		t.Fatalf("expected expired wording in draft:\n%s\n%s", expiredDraft.Subject, expiredDraft.Body)
	}

	// Verify outbox NEVER contains any seller/service-centre recipient.
	outbox, err := v.ListOutbox("")
	if err != nil {
		t.Fatalf("ListOutbox: %v", err)
	}
	for _, m := range outbox {
		if m.Recipient != user {
			t.Fatalf("unexpected outbound recipient %q (expected strictly user %q)", m.Recipient, user)
		}
	}
}

// Situation 7: Full export, "delete all" permanently removes bills & photo refs,
// per-user isolation holds, and STOP ends reminders permanently.
func TestSituation7_ExportDeleteAllIsolationAndStop(t *testing.T) {
	v, _ := openTestVault(t)
	userA := "+919800000010"
	userB := "+919800000020"
	now := int64(1765280000000)

	pA, _ := v.ProposeFromPhoto(userA, "photo://a-fridge.jpg", ProposalFields{
		Item: "LG Fridge 260L", Seller: "Croma", AmountInr: 24500,
		PurchaseDate: "2025-12-20", ExpiryDate: "2026-12-20", Category: "appliance",
	}, now)
	_, _, err := v.ConfirmProposal(userA, pA.ProposalID, now+10)
	if err != nil {
		t.Fatalf("confirm A: %v", err)
	}

	pB, _ := v.ProposeFromPhoto(userB, "photo://b-ac.jpg", ProposalFields{
		Item: "Voltas Split AC", Seller: "Reliance Digital", AmountInr: 34000,
		PurchaseDate: "2025-12-20", ExpiryDate: "2026-12-20", Category: "appliance",
	}, now+20)
	_, _, err = v.ConfirmProposal(userB, pB.ProposalID, now+30)
	if err != nil {
		t.Fatalf("confirm B: %v", err)
	}

	// Export for userA contains ONLY userA's bill.
	expA, err := v.ExportUserVault(userA, time.UnixMilli(now+40))
	if err != nil {
		t.Fatalf("ExportUserVault: %v", err)
	}
	if len(expA.Bills) != 1 || expA.Bills[0].PhotoRef != "photo://a-fridge.jpg" {
		t.Fatalf("unexpected export for userA: %+v", expA)
	}

	// UserB sends STOP -> reminders must skip userB while still running for active users.
	if err := v.SetStopped(userB, true, now+50); err != nil {
		t.Fatalf("SetStopped: %v", err)
	}
	sent, err := v.RunDueReminders("2026-12-09", now+60)
	if err != nil {
		t.Fatalf("RunDueReminders: %v", err)
	}
	if len(sent) != 1 || sent[0].UserID != userA {
		t.Fatalf("expected reminder only for userA (userB is STOPped), got %+v", sent)
	}

	// UserA invokes "delete all" -> permanently removes userA's bills & photo refs, leaving userB intact.
	delRes, err := v.DeleteAllBills(userA)
	if err != nil {
		t.Fatalf("DeleteAllBills: %v", err)
	}
	if delRes.BillsDeleted != 1 || len(delRes.PhotoRefsRemoved) != 1 || delRes.PhotoRefsRemoved[0] != "photo://a-fridge.jpg" {
		t.Fatalf("unexpected DeleteAllBills result: %+v", delRes)
	}
	billsA, _ := v.ListBills(userA)
	propsA, _ := v.ListProposals(userA)
	remsA, _ := v.ListSentReminders(userA)
	if len(billsA) != 0 || len(propsA) != 0 || len(remsA) != 0 {
		t.Fatalf("expected userA vault completely empty after delete all, got bills=%d props=%d rems=%d", len(billsA), len(propsA), len(remsA))
	}

	// UserB's bill must remain untouched.
	billsB, _ := v.ListBills(userB)
	if len(billsB) != 1 || billsB[0].Item != "Voltas Split AC" {
		t.Fatalf("userB bill was affected by userA delete: %+v", billsB)
	}
}

func TestHTTPEndpointsSmoke(t *testing.T) {
	v, _ := openTestVault(t)
	fixedNow := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	h := NewHandler(v, func() time.Time { return fixedNow })

	doJSON := func(method, target string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(method, target, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Propose
	rec1 := doJSON(http.MethodPost, "/api/proposals", map[string]any{
		"user_id":       "+919811111111",
		"photo_ref":     "photo://tv.jpg",
		"item":          "Sony Bravia 43 TV",
		"seller":        "Vijay Sales",
		"amount_inr":    42000,
		"purchase_date": "2026-01-10",
		"expiry_date":   "2027-01-10",
		"category":      "electronics",
	})
	if rec1.Code != http.StatusCreated {
		t.Fatalf("POST /api/proposals failed: status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	var propResp struct {
		Saved    bool     `json:"saved"`
		Proposal Proposal `json:"proposal"`
	}
	_ = json.NewDecoder(rec1.Body).Decode(&propResp)
	if propResp.Saved || propResp.Proposal.ProposalID == "" {
		t.Fatalf("unexpected proposal response: %+v", propResp)
	}

	// 2. Confirm via WhatsApp inbound command
	rec2 := doJSON(http.MethodPost, "/whatsapp/inbound", map[string]any{
		"user_id": "+919811111111",
		"text":    "confirm " + propResp.Proposal.ProposalID,
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /whatsapp/inbound confirm failed: status=%d body=%s", rec2.Code, rec2.Body.String())
	}

	// 3. Delete all via WhatsApp inbound command
	rec3 := doJSON(http.MethodPost, "/whatsapp/inbound", map[string]any{
		"user_id": "+919811111111",
		"text":    "delete all my bills",
	})
	if rec3.Code != http.StatusOK {
		t.Fatalf("POST /whatsapp/inbound delete all failed: status=%d body=%s", rec3.Code, rec3.Body.String())
	}

	bills, _ := v.ListBills("+919811111111")
	if len(bills) != 0 {
		t.Fatalf("expected 0 bills after WhatsApp delete all, got %d", len(bills))
	}
}
