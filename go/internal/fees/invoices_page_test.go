package fees

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

func TestInvoicesOneTapOwnerPageFlowWithoutWhatsApp(t *testing.T) {
	settingsJSON := `{
		"name": "Sharma Electricals",
		"timezone": "Asia/Kolkata",
		"languages": ["en"],
		"payment": {"module": "upi", "upi": {"id": "sharma@okicici", "payee": "Sharma Electricals"}},
		"refund": {"limitInr": 500},
		"owner": {"whatsapp": "+919900000001", "language": "en"},
		"invoices": {
			"companyName": "Sharma Electricals",
			"gstin": "29ABCDE1234F1Z5",
			"defaultDueDays": 15,
			"reminderScheduleDays": [-3, 0, 5, 10],
			"reminderHour": 10,
			"maxRemindersPerInvoice": 4,
			"requireBatchApproval": true,
			"maxInvoiceInr": 500000,
			"seed": [
				{"invoiceNo": "INV-101", "buyerName": "Rajesh Hardware", "buyerPhone": "+919845011111", "amountInr": 18500, "dueDate": "2026-12-15"},
				{"invoiceNo": "INV-102", "buyerName": "Kiran Cables", "buyerPhone": "+919845022222", "amountInr": 9200, "dueDate": "2026-12-15"}
			]
		}
	}`
	beforeHour := zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 15}, 9, 0, "Asia/Kolkata")
	h := newTestHarness(t, settingsJSON, beforeHour, false)

	// Simulate "Start without WhatsApp": nil WhatsApp transport + Web Push alert callback.
	var pushMu sync.Mutex
	var pushed []string
	h.kit.Ports.WhatsApp = nil
	h.kit.Ports.PushOwner = func(text string) []string {
		pushMu.Lock()
		pushed = append(pushed, text)
		pushMu.Unlock()
		return []string{"phone-1"}
	}
	h.kit.Ports.OwnerRoute = func(hasWA bool) string {
		if !hasWA {
			return "push"
		}
		return "whatsapp"
	}

	submit := func(ev map[string]any) {
		t.Helper()
		if _, _, err := h.rt.SubmitKit([]map[string]any{ev}); err != nil {
			t.Fatalf("SubmitKit: %v", err)
		}
		h.rt.Kick()
		h.waitIdle()
	}

	readOwner := func() (ownerInvoicesSnapshot, []ownerOneTapItem) {
		t.Helper()
		st, sn, entries := h.rt.KitState()
		raw, err := json.Marshal(h.kit.Channel().Owner(st, sn, entries))
		if err != nil {
			t.Fatalf("marshal owner view: %v", err)
		}
		var out struct {
			Invoices ownerInvoicesSnapshot `json:"invoices"`
			OneTap   []ownerOneTapItem     `json:"oneTap"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal owner view: %v", err)
		}
		return out.Invoices, out.OneTap
	}

	// 1. Advance past reminderHour (10:05) -> pending batch queued & Web Push sent without WhatsApp.
	h.setNow(zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 15}, 10, 5, "Asia/Kolkata"))
	h.waitTick()

	snap, oneTap := readOwner()
	if snap.DeliveryMode != "manual" {
		t.Fatalf("expected auto deliveryMode=manual when WhatsApp is nil, got %q", snap.DeliveryMode)
	}
	if snap.PendingBatch == nil || snap.PendingBatch.BatchID != "batch-1" || snap.PendingBatch.TotalInr != 27700 {
		t.Fatalf("expected pending batch-1 for 27700, got %+v", snap.PendingBatch)
	}
	if len(oneTap) != 0 {
		t.Fatalf("nothing may enter one-tap send queue before owner approval; got %d", len(oneTap))
	}
	pushMu.Lock()
	pushCount := len(pushed)
	pushMu.Unlock()
	if pushCount == 0 {
		t.Fatalf("expected Web Push owner alert for pending batch")
	}

	// 2. Owner approves batch-1 via owner_action (digest-bound).
	submit(map[string]any{
		"kind": "owner_action", "id": "act-approve", "action": "invoice_approve",
		"case": snap.PendingBatch.BatchID, "digest": snap.PendingBatch.Digest,
	})
	snap, oneTap = readOwner()
	if snap.PendingBatch != nil {
		t.Fatalf("pending batch should clear after approval")
	}
	if len(snap.SendQueue) != 2 || len(oneTap) != 2 {
		t.Fatalf("expected 2 one-tap send rows after approval, got sendQueue=%d oneTap=%d", len(snap.SendQueue), len(oneTap))
	}
	first := snap.SendQueue[0]
	if !strings.HasPrefix(first.WaURL, "https://wa.me/919845011111?text=") {
		t.Fatalf("unexpected wa.me URL: %s", first.WaURL)
	}
	if strings.Contains(first.WaURL, "+") {
		t.Fatalf("wa.me URL must encode spaces as %%20, not '+': %s", first.WaURL)
	}
	if first.TappedAtMs != nil {
		t.Fatalf("expected nil tappedAtMs before tap")
	}

	// 3. Owner taps "Send on WhatsApp" for inv-1 -> live gate passes, logs handoff, updates tappedAtMs & digest.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-send-1", "action": "invoice_send",
		"case": first.Case, "digest": first.Digest,
	})
	snap2, _ := readOwner()
	if snap2.SendQueue[0].TappedAtMs == nil {
		t.Fatalf("expected tappedAtMs to be recorded after invoice_send")
	}
	if snap2.SendQueue[0].Digest == first.Digest {
		t.Fatalf("expected digest to change after invoice_send")
	}
	_, _, entries := h.rt.KitState()
	foundHandoff := false
	for _, e := range entries {
		if e.Action == "invoice_reminder_handed_to_owner" && e.Outcome == "confirmed" {
			foundHandoff = true
		}
	}
	if !foundHandoff {
		t.Fatalf("expected confirmed invoice_reminder_handed_to_owner record line")
	}

	// 4. Owner marks partial NEFT payment of ₹8,500 on inv-1 -> balance becomes ₹10,000 and reminder text updates.
	var inv1 ownerInvoiceRow
	for _, r := range snap2.Invoices {
		if r.InvoiceID == "inv-1" {
			inv1 = r
		}
	}
	submit(map[string]any{
		"kind": "owner_action", "id": "act-paid-part", "action": "invoice_paid",
		"case": inv1.InvoiceID, "digest": inv1.Digest, "amountPaise": float64(8500 * 100), "via": "neft",
	})
	snap3, _ := readOwner()
	if snap3.SendQueue[0].BalanceInr != 10000 || !strings.Contains(snap3.SendQueue[0].Message, "10,000") {
		t.Fatalf("expected remaining balance 10,000 in updated reminder, got bal=%d msg=%q", snap3.SendQueue[0].BalanceInr, snap3.SendQueue[0].Message)
	}

	// 5. Owner marks inv-2 disputed -> immediately disappears from sendQueue and stale send is blocked.
	var inv2 ownerInvoiceRow
	var send2 ownerInvoiceSendRow
	for _, r := range snap3.Invoices {
		if r.InvoiceID == "inv-2" {
			inv2 = r
		}
	}
	for _, s := range snap3.SendQueue {
		if s.InvoiceID == "inv-2" {
			send2 = s
		}
	}
	submit(map[string]any{
		"kind": "owner_action", "id": "act-dispute", "action": "invoice_dispute",
		"case": inv2.InvoiceID, "digest": inv2.Digest, "reason": "damaged carton",
	})
	snap4, _ := readOwner()
	for _, s := range snap4.SendQueue {
		if s.InvoiceID == "inv-2" {
			t.Fatalf("disputed inv-2 must not remain in sendQueue")
		}
	}
	// Attempting stale invoice_send on disputed inv-2 must be blocked.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-stale-send", "action": "invoice_send",
		"case": send2.Case, "digest": send2.Digest,
	})
	_, _, entriesAfterStale := h.rt.KitState()
	foundBlocked := false
	for _, e := range entriesAfterStale {
		if e.Action == "owner_page_action" && e.Outcome == "blocked" && e.Refs["action"] == "invoice_send" {
			foundBlocked = true
		}
	}
	if !foundBlocked {
		t.Fatalf("expected blocked owner_page_action for stale disputed invoice_send")
	}

	// 6. Owner records STOP on inv-1 -> permanently drops from sendQueue.
	for _, r := range snap4.Invoices {
		if r.InvoiceID == "inv-1" {
			inv1 = r
		}
	}
	submit(map[string]any{
		"kind": "owner_action", "id": "act-stop", "action": "invoice_stop",
		"case": inv1.InvoiceID, "digest": inv1.Digest,
	})
	snap5, oneTap5 := readOwner()
	if len(snap5.SendQueue) != 0 || len(oneTap5) != 0 {
		t.Fatalf("expected empty send queue after dispute + STOP, got %d / %d", len(snap5.SendQueue), len(oneTap5))
	}

	// 7. Owner imports a new invoice via CSV on the owner page (owner_message).
	csvMsg := "csv\nbuyer_name,phone,invoice_no,amount,due_date\nMetro Traders,+919845033333,INV-103,14500,2026-12-20"
	submit(map[string]any{
		"kind": "owner_message", "id": "msg-csv", "text": csvMsg,
	})
	snap6, _ := readOwner()
	found103 := false
	for _, r := range snap6.Invoices {
		if r.InvoiceNo == "INV-103" && r.AmountInr == 14500 {
			found103 = true
		}
	}
	if !found103 {
		t.Fatalf("expected INV-103 imported via owner_message CSV, got %+v", snap6.Invoices)
	}

	// 8. OpenBalances reports cross-part open balances cleanly.
	st, _, _ := h.rt.KitState()
	br := h.kit.Channel().(runtime.CustomerBalanceReader)
	bals := br.OpenBalances(st)
	if bals["+919845033333"].BalancePaise != 14500*100 || bals["+919845033333"].Source != "invoices" {
		t.Fatalf("unexpected OpenBalances for INV-103 buyer: %+v", bals["+919845033333"])
	}
}

func decodeWaText(t *testing.T, waURL string) string {
	t.Helper()
	u, err := url.Parse(waURL)
	if err != nil {
		t.Fatalf("parse waUrl %q: %v", waURL, err)
	}
	return u.Query().Get("text")
}

func TestInvoicesKhatabookFeatures(t *testing.T) {
	settingsJSON := `{
		"name": "Sharma Electricals",
		"timezone": "Asia/Kolkata",
		"languages": ["en"],
		"payment": {"module": "upi", "upi": {"id": "sharma@okicici", "payee": "Sharma Electricals"}},
		"refund": {"limitInr": 500},
		"owner": {"whatsapp": "+919900000001", "language": "en"},
		"invoices": {
			"companyName": "Sharma Electricals",
			"gstin": "29ABCDE1234F1Z5",
			"defaultDueDays": 15,
			"reminderScheduleDays": [-3, 0, 5, 10],
			"reminderHour": 10,
			"maxRemindersPerInvoice": 4,
			"requireBatchApproval": true,
			"maxInvoiceInr": 500000,
			"seed": [
				{"invoiceNo": "INV-201", "buyerName": "Rajesh Hardware", "buyerPhone": "+919845011111", "amountInr": 18500, "dueDate": "2026-12-15"},
				{"invoiceNo": "INV-202", "buyerName": "Rajesh Hardware", "buyerPhone": "+919845011111", "amountInr": 12000, "dueDate": "2026-12-20"},
				{"invoiceNo": "INV-203", "buyerName": "Kiran Cables", "buyerPhone": "+919845022222", "amountInr": 9200, "dueDate": "2026-12-15"},
				{"invoiceNo": "INV-204", "buyerName": "Anand Lights", "buyerPhone": "+919845033333", "amountInr": 15000, "dueDate": "2026-12-15"}
			]
		}
	}`
	beforeHour := zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 15}, 9, 0, "Asia/Kolkata")
	h := newTestHarness(t, settingsJSON, beforeHour, false)
	h.kit.Ports.WhatsApp = nil

	submit := func(ev map[string]any) {
		t.Helper()
		if _, _, err := h.rt.SubmitKit([]map[string]any{ev}); err != nil {
			t.Fatalf("SubmitKit: %v", err)
		}
		h.rt.Kick()
		h.waitIdle()
	}

	readOwner := func() ownerInvoicesSnapshot {
		t.Helper()
		st, sn, entries := h.rt.KitState()
		raw, err := json.Marshal(h.kit.Channel().Owner(st, sn, entries))
		if err != nil {
			t.Fatalf("marshal owner view: %v", err)
		}
		var out struct {
			Invoices ownerInvoicesSnapshot `json:"invoices"`
		}
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal owner view: %v", err)
		}
		return out.Invoices
	}

	findRow := func(snap ownerInvoicesSnapshot, id string) ownerInvoiceRow {
		t.Helper()
		for _, r := range snap.Invoices {
			if r.InvoiceID == id {
				return r
			}
		}
		t.Fatalf("invoice %s not found in snapshot", id)
		return ownerInvoiceRow{}
	}

	// Seed invoices on initial tick before reminderHour.
	h.waitTick()
	snap := readOwner()

	// 1. Promised-to-pay date snooze: snooze inv-1 (due 2026-12-15) to 2026-12-18 (an off-schedule day: +3 days).
	inv1 := findRow(snap, "inv-1")
	// Invalid date must be blocked.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-prom-bad", "action": "invoice_promise",
		"case": inv1.InvoiceID, "digest": inv1.Digest, "promisedDate": "2026-02-30", "reason": "bad date",
	})
	snap = readOwner()
	if got := findRow(snap, "inv-1").PromisedDate; got != "" {
		t.Fatalf("invalid promisedDate should be blocked, got %q", got)
	}

	// Valid promised date sets PromisedDate, PromisedNote, and changes digest.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-prom-1", "action": "invoice_promise",
		"case": inv1.InvoiceID, "digest": inv1.Digest, "promisedDate": "2026-12-18", "reason": "Will pay Friday evening",
	})
	snap = readOwner()
	inv1After := findRow(snap, "inv-1")
	if inv1After.PromisedDate != "2026-12-18" || inv1After.PromisedNote != "Will pay Friday evening" {
		t.Fatalf("expected promised date & note saved, got %+v", inv1After)
	}
	if inv1After.Digest == inv1.Digest {
		t.Fatalf("expected row digest to change when promisedDate changes")
	}

	// Advance to 2026-12-15 10:05 (due date for inv-1, inv-3, inv-4) -> inv-1 must be SNOOZED (skipped), inv-3 & inv-4 queued.
	h.setNow(zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 15}, 10, 5, "Asia/Kolkata"))
	h.waitTick()
	snap = readOwner()
	if snap.PendingBatch == nil {
		t.Fatalf("expected pending batch on 2026-12-15")
	}
	for _, it := range snap.PendingBatch.Invoices {
		if it.InvoiceID == "inv-1" {
			t.Fatalf("snoozed inv-1 must NOT enter batch before promisedDate 2026-12-18")
		}
	}
	if len(snap.PendingBatch.Invoices) != 2 {
		t.Fatalf("expected 2 invoices (inv-3, inv-4) in 2026-12-15 batch, got %+v", snap.PendingBatch.Invoices)
	}

	// Approve 2026-12-15 batch and verify UPI ID is included in reminder text.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-approve-1", "action": "invoice_approve",
		"case": snap.PendingBatch.BatchID, "digest": snap.PendingBatch.Digest,
	})
	snap = readOwner()
	if len(snap.SendQueue) != 2 {
		t.Fatalf("expected 2 items in sendQueue, got %d", len(snap.SendQueue))
	}
	if !strings.Contains(snap.SendQueue[0].Message, "Pay via UPI: sharma@okicici (Sharma Electricals).") {
		t.Fatalf("expected UPI ID in reminder text, got %q", snap.SendQueue[0].Message)
	}

	// Advance to 2026-12-18 10:05 (promisedDate for inv-1, NOT a standard offset day!) -> inv-1 wakes up politely.
	h.setNow(zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 18}, 10, 5, "Asia/Kolkata"))
	h.waitTick()
	snap = readOwner()
	if snap.PendingBatch == nil || len(snap.PendingBatch.Invoices) != 1 || snap.PendingBatch.Invoices[0].InvoiceID != "inv-1" {
		t.Fatalf("expected inv-1 to wake up on promisedDate 2026-12-18, got %+v", snap.PendingBatch)
	}
	submit(map[string]any{
		"kind": "owner_action", "id": "act-approve-2", "action": "invoice_approve",
		"case": snap.PendingBatch.BatchID, "digest": snap.PendingBatch.Digest,
	})
	snap = readOwner()
	var wakeMsg string
	for _, s := range snap.SendQueue {
		if s.InvoiceID == "inv-1" {
			wakeMsg = s.Message
		}
	}
	wantWakePrefix := "Sharma Electricals: As discussed (promised for 2026-12-18), gentle reminder for Invoice INV-201 (Rajesh Hardware). Balance due: ₹18,500."
	if !strings.HasPrefix(wakeMsg, wantWakePrefix) {
		t.Fatalf("unexpected polite wake-up reminder text:\ngot:  %q\nwant prefix: %q", wakeMsg, wantWakePrefix)
	}
	if !strings.Contains(wakeMsg, "Pay via UPI: sharma@okicici (Sharma Electricals).") {
		t.Fatalf("expected UPI ID in promised wake-up reminder text, got %q", wakeMsg)
	}

	// 2. One-tap WhatsApp payment receipts (partial + full) & clearing promisedDate on full payment.
	inv1 = findRow(snap, "inv-1")
	submit(map[string]any{
		"kind": "owner_action", "id": "act-pay-part", "action": "invoice_paid",
		"case": inv1.InvoiceID, "digest": inv1.Digest, "amountPaise": float64(8500 * 100), "via": "upi",
	})
	snap = readOwner()
	inv1 = findRow(snap, "inv-1")
	if inv1.LastPayment == nil || inv1.LastPayment.AmountInr != 8500 || inv1.LastPayment.Via != "upi" || inv1.LastPayment.RemainingInr != 10000 {
		t.Fatalf("unexpected LastPayment after partial payment: %+v", inv1.LastPayment)
	}
	wantPartReceipt := "Sharma Electricals: Payment received! Thank you, Rajesh Hardware. Received ₹8,500 (UPI) towards Invoice INV-201. Remaining balance: ₹10,000."
	if got := decodeWaText(t, inv1.ReceiptWaURL); got != wantPartReceipt {
		t.Fatalf("partial receipt text mismatch:\ngot:  %q\nwant: %q", got, wantPartReceipt)
	}

	// Pay remaining ₹10,000 via cash -> full payment receipt & promisedDate cleared.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-pay-full", "action": "invoice_paid",
		"case": inv1.InvoiceID, "digest": inv1.Digest, "amountPaise": float64(10000 * 100), "via": "cash",
	})
	snap = readOwner()
	inv1 = findRow(snap, "inv-1")
	if inv1.Status != InvoicePaidOwnerMarked || inv1.PromisedDate != "" || inv1.PromisedNote != "" {
		t.Fatalf("expected full payment to clear promisedDate/Note, got %+v", inv1)
	}
	if inv1.LastPayment == nil || inv1.LastPayment.AmountInr != 10000 || inv1.LastPayment.RemainingInr != 0 {
		t.Fatalf("unexpected LastPayment after full payment: %+v", inv1.LastPayment)
	}
	wantFullReceipt := "Sharma Electricals: Payment received! Thank you, Rajesh Hardware. Received ₹10,000 (CASH) for Invoice INV-201. Balance due: ₹0 (Paid in full)."
	if got := decodeWaText(t, inv1.ReceiptWaURL); got != wantFullReceipt {
		t.Fatalf("full receipt text mismatch:\ngot:  %q\nwant: %q", got, wantFullReceipt)
	}

	// Record a NEFT partial payment of ₹4,000 on inv-3 (Kiran Cables) for cashbook bank inflow testing.
	inv3 := findRow(snap, "inv-3")
	submit(map[string]any{
		"kind": "owner_action", "id": "act-pay-neft", "action": "invoice_paid",
		"case": inv3.InvoiceID, "digest": inv3.Digest, "amountPaise": float64(4000 * 100), "via": "neft",
	})
	snap = readOwner()

	// 3. Per-buyer customer statements: opt out Anand Lights (inv-4) -> excluded from Buyers.
	inv4 := findRow(snap, "inv-4")
	submit(map[string]any{
		"kind": "owner_action", "id": "act-stop-4", "action": "invoice_stop",
		"case": inv4.InvoiceID, "digest": inv4.Digest,
	})
	snap = readOwner()

	// Expected actionable buyers sorted by BalanceInr desc:
	// - Rajesh Hardware: INV-201 (18500 paid) + INV-202 (12000 open) -> billed 30500, paid 18500, balance 12000, openCount 1
	// - Kiran Cables: INV-203 (9200, 4000 paid) -> billed 9200, paid 4000, balance 5200, openCount 1
	// - Anand Lights: opted out -> excluded!
	if len(snap.Buyers) != 2 {
		t.Fatalf("expected 2 actionable buyers (excluding opted-out Anand Lights), got %+v", snap.Buyers)
	}
	b0, b1 := snap.Buyers[0], snap.Buyers[1]
	if b0.BuyerName != "Rajesh Hardware" || b0.BalanceInr != 12000 || b0.TotalBilledInr != 30500 || b0.TotalPaidInr != 18500 || b0.OpenCount != 1 {
		t.Fatalf("unexpected top buyer statement: %+v", b0)
	}
	if len(b0.BuyerKey) != 12 || strings.Contains(b0.BuyerKey, "98450") {
		t.Fatalf("buyerKey must be 12-char hash without raw phone: %q", b0.BuyerKey)
	}
	stmt0 := decodeWaText(t, b0.StatementWaURL)
	for _, want := range []string{"INV-202: ₹12,000 due 2026-12-20", "₹30,500", "₹18,500", "₹12,000", "sharma@okicici"} {
		if !strings.Contains(stmt0, want) {
			t.Fatalf("buyer statement missing %q:\n%s", want, stmt0)
		}
	}
	if b1.BuyerName != "Kiran Cables" || b1.BalanceInr != 5200 || b1.TotalBilledInr != 9200 || b1.TotalPaidInr != 4000 {
		t.Fatalf("unexpected second buyer statement: %+v", b1)
	}

	// Add a second open invoice for Rajesh Hardware and verify multi-bill statement aggregation.
	submit(map[string]any{
		"kind": "owner_message", "id": "msg-add-rajesh",
		"text": "add Rajesh Hardware +919845011111 INV-205 6000 due 2026-12-22",
	})
	snap = readOwner()
	b0 = snap.Buyers[0]
	if b0.OpenCount != 2 || b0.BalanceInr != 18000 || len(b0.OpenInvoiceNos) != 2 || b0.OpenInvoiceNos[0] != "INV-202" || b0.OpenInvoiceNos[1] != "INV-205" {
		t.Fatalf("expected multi-bill aggregation for Rajesh Hardware, got %+v", b0)
	}
	stmtMulti := decodeWaText(t, b0.StatementWaURL)
	if !strings.Contains(stmtMulti, "INV-202: ₹12,000 due 2026-12-20") || !strings.Contains(stmtMulti, "INV-205: ₹6,000 due 2026-12-22") {
		t.Fatalf("multi-bill statement missing open bills:\n%s", stmtMulti)
	}

	// 4. Daily Cashbook: today (2026-12-18) has ₹10,000 cash, ₹8,500 upi, ₹4,000 neft (= ₹22,500 total in).
	if snap.Cashbook == nil || snap.Cashbook.Date != "2026-12-18" {
		t.Fatalf("expected cashbook for 2026-12-18, got %+v", snap.Cashbook)
	}
	cb := snap.Cashbook
	if cb.CashInInr != 10000 || cb.UpiInInr != 8500 || cb.BankInInr != 4000 || cb.TotalInInr != 22500 {
		t.Fatalf("unexpected cashbook inflows: %+v", cb)
	}
	if cb.NetCashInr != 10000 || cb.NetTotalInr != 22500 {
		t.Fatalf("unexpected initial net cashbook: %+v", cb)
	}

	// Stale digest expense must be blocked.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-exp-stale", "action": "cashbook_expense",
		"case": "cashbook", "digest": "deadbeef", "amountPaise": float64(500 * 100), "via": "cash", "reason": "Tea & snacks",
	})
	snap = readOwner()
	if len(snap.Cashbook.Expenses) != 0 {
		t.Fatalf("stale digest expense must be blocked")
	}

	// Record ₹1,200 cash expense and ₹800 UPI expense.
	submit(map[string]any{
		"kind": "owner_action", "id": "act-exp-1", "action": "cashbook_expense",
		"case": "cashbook", "digest": snap.Cashbook.Digest, "amountPaise": float64(1200 * 100), "via": "cash", "reason": "Tempo delivery freight",
	})
	snap = readOwner()
	if snap.Cashbook.Digest == cb.Digest {
		t.Fatalf("expected cashbook digest to change after expense")
	}
	submit(map[string]any{
		"kind": "owner_action", "id": "act-exp-2", "action": "cashbook_expense",
		"case": "cashbook", "digest": snap.Cashbook.Digest, "amountPaise": float64(800 * 100), "via": "upi", "reason": "Electricity bill",
	})
	snap = readOwner()
	cb = snap.Cashbook
	if cb.CashOutInr != 1200 || cb.UpiOutInr != 800 || cb.TotalOutInr != 2000 {
		t.Fatalf("unexpected cashbook outflows: %+v", cb)
	}
	if cb.NetCashInr != 8800 || cb.NetTotalInr != 20500 {
		t.Fatalf("unexpected cashbook net totals: netCash=%d netTotal=%d (want 8800 / 20500)", cb.NetCashInr, cb.NetTotalInr)
	}
	if len(cb.Expenses) != 2 || cb.Expenses[0].Note != "Tempo delivery freight" || cb.Expenses[1].Note != "Electricity bill" {
		t.Fatalf("unexpected cashbook expenses: %+v", cb.Expenses)
	}

	// Advancing to the next day (2026-12-19) rolls the daily cashbook cleanly.
	h.setNow(zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 19}, 9, 0, "Asia/Kolkata"))
	snapNext := readOwner()
	if snapNext.Cashbook.Date != "2026-12-19" || snapNext.Cashbook.TotalInInr != 0 || snapNext.Cashbook.TotalOutInr != 0 || len(snapNext.Cashbook.Expenses) != 0 {
		t.Fatalf("expected clean next-day cashbook on 2026-12-19, got %+v", snapNext.Cashbook)
	}
}
