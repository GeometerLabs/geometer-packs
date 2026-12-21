package fees

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/payments"
	"github.com/GeometerLabs/agents/go/internal/payments/razorpay"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/store"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

type waSent struct {
	id, to, text string
}

type fakeWA struct {
	mu         sync.Mutex
	sent       []waSent
	failTo     map[string]bool
	failOnceTo map[string]bool
}

func (f *fakeWA) SendText(_ context.Context, to, text string) (messaging.OutboundMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failTo[to] {
		return messaging.OutboundMessage{}, errors.New("simulated send failure")
	}
	if f.failOnceTo[to] {
		delete(f.failOnceTo, to)
		return messaging.OutboundMessage{}, errors.New("simulated crash mid-batch")
	}
	id := "wa-" + itoa(int64(len(f.sent)+1))
	f.sent = append(f.sent, waSent{id: id, to: to, text: text})
	return messaging.OutboundMessage{ID: id, To: to, Text: text}, nil
}

func (f *fakeWA) SendTemplate(ctx context.Context, to string, t messaging.TemplateMessage) (messaging.OutboundMessage, error) {
	return f.SendText(ctx, to, t.Text)
}

func (f *fakeWA) SendInteractive(ctx context.Context, to string, i messaging.InteractiveMessage) (messaging.OutboundMessage, error) {
	return f.SendText(ctx, to, i.Body)
}

func (f *fakeWA) IsWindowOpen(context.Context, string) (bool, error) { return true, nil }
func (f *fakeWA) GetMessage(_ context.Context, id string) (*messaging.OutboundMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.sent {
		if m.id == id {
			return &messaging.OutboundMessage{ID: m.id, To: m.to, Text: m.text}, nil
		}
	}
	return nil, nil
}

func (f *fakeWA) toPhone(phone string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.sent {
		if m.to == phone {
			out = append(out, m.text)
		}
	}
	return out
}

// testHarness runs a real runtime.Runtime backed by SQLite agent.db, supporting real restart/reopen.
type testHarness struct {
	t        *testing.T
	dbPath   string
	folder   string
	settings *Settings
	client   *runtime.Client
	kit      *Kit
	rt       *runtime.Runtime
	db       *store.Store
	store    *Store
	wa       *fakeWA
	pay      *payments.Fake
	gateway  bool
	mu       sync.Mutex
	nowMs    int64
	seq      int64
}

func newTestHarness(t *testing.T, settingsJSON string, startMs int64, gateway bool) *testHarness {
	t.Helper()
	var in map[string]any
	if err := json.Unmarshal([]byte(settingsJSON), &in); err != nil {
		t.Fatalf("bad settings json: %v", err)
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "agent.db")
	kit := &Kit{}
	shared := runtime.Settings{}
	own, errs := kit.ReadSettings(in, []byte(settingsJSON), &shared)
	if len(errs) > 0 {
		t.Fatalf("settings rejected: %v", errs)
	}
	s := own.(*Settings)
	shared.Own = s
	kit.Settings = s
	wa := &fakeWA{failTo: map[string]bool{}, failOnceTo: map[string]bool{}}
	h := &testHarness{
		t:        t,
		dbPath:   dbPath,
		folder:   dir,
		settings: s,
		client: &runtime.Client{
			Folder:   dir,
			Settings: shared,
			Config:   runtime.Config{Mode: "fakes", Host: "127.0.0.1", Port: 0, DataDir: dir, TickSeconds: 3600},
			Lock:     struct{ Pathway, Version string }{Pathway: Pathway, Version: Version},
		},
		kit:     kit,
		wa:      wa,
		gateway: gateway,
		nowMs:   startMs,
	}
	if gateway {
		h.pay = payments.NewFake(h.now)
	}
	h.startRuntime()
	t.Cleanup(func() { h.stopRuntime() })
	return h
}

func (h *testHarness) now() int64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.nowMs
}

func (h *testHarness) setNow(ms int64) {
	h.mu.Lock()
	h.nowMs = ms
	h.mu.Unlock()
}

func (h *testHarness) startRuntime() {
	h.t.Helper()
	db, err := store.Open(h.folder)
	if err != nil {
		h.t.Fatalf("store.Open: %v", err)
	}
	h.db = db
	h.kit.Now = h.now
	h.kit.Ports = Ports{WhatsApp: h.wa}
	if h.gateway {
		h.kit.Ports.Payments = h.pay
		h.kit.Ports.Capabilities = razorpay.Capabilities
	}
	rt, err := runtime.New(runtime.Options{
		Client:    h.client,
		Store:     db,
		RecordKey: []byte("0123456789abcdef0123456789abcdef"),
		Now:       h.now,
		Kit:       h.kit,
		Log:       func(string) {},
	})
	if err != nil {
		h.t.Fatalf("runtime.New: %v", err)
	}
	h.rt = rt
	h.kit.LastSnap = func() *runtime.Snap { _, snap, _ := rt.KitState(); return snap }
	h.kit.Licence = rt.LicenceNow
	rt.Start(10 * time.Millisecond)
	h.waitTick()
	h.syncStore()
}

func (h *testHarness) stopRuntime() {
	if h.rt != nil {
		h.rt.Close()
		h.rt = nil
	}
	if h.db != nil {
		_ = h.db.Close()
		h.db = nil
	}
}

func (h *testHarness) persistRoundTrip() {
	h.t.Helper()
	h.stopRuntime()
	h.startRuntime()
}

func (h *testHarness) syncStore() {
	st, _, _ := h.rt.KitState()
	if s, ok := st.(*Store); ok {
		h.store = s
	}
}

func (h *testHarness) waitIdle() {
	h.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		counts, err := h.db.TaskCounts()
		if err == nil && counts.Pending == 0 {
			h.syncStore()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("runtime queue did not settle")
}

func (h *testHarness) waitTick() {
	h.t.Helper()
	st0, _ := h.rt.Status()
	before, _ := st0["ticks"].(int64)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, err := h.rt.Status()
		counts, cerr := h.db.TaskCounts()
		if err == nil && cerr == nil {
			ticks, _ := st["ticks"].(int64)
			if ticks > before && counts.Pending == 0 {
				h.syncStore()
				return
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatalf("runtime tick did not advance")
}

func (h *testHarness) send(from, text string, image bool, replyID string) {
	h.t.Helper()
	h.seq++
	msg := map[string]any{
		"id":    "m-" + itoa(h.seq),
		"from":  from,
		"text":  text,
		"image": image,
		"atMs":  h.now(),
	}
	if replyID != "" {
		msg["reply"] = map[string]any{"id": replyID, "kind": "button"}
	}
	if _, _, err := h.rt.SubmitKit([]map[string]any{{"kind": "message", "message": msg}}); err != nil {
		h.t.Fatalf("SubmitKit: %v", err)
	}
	h.rt.Kick()
	h.waitIdle()
}

func (h *testHarness) tick() {
	h.t.Helper()
	h.waitTick()
}

func TestInvoicesCSVValidation(t *testing.T) {
	goodCSV := "buyer_name,phone,invoice_no,amount,due_date,bill_ref\n" +
		"Rajesh Hardware,+919845011111,INV-2026-001,18500,2026-12-15,bill-001\n" +
		"Mehta Traders,+919845022222,INV-2026-002,9200,2026-12-18,\n"
	seeds, errs := ParseInvoicesCSV(goodCSV, 500_000, "+919845000000")
	if len(errs) != 0 || len(seeds) != 2 {
		t.Fatalf("expected 2 valid rows, got %d seeds, errs=%v", len(seeds), errs)
	}

	badCSV := "buyer_name,phone,invoice_no,amount,due_date\n" +
		"Good Buyer,+919845011111,INV-1,5000,2026-12-15\n" +
		",98450,INV-1,-10,2026-02-30\n"
	_, errs = ParseInvoicesCSV(badCSV, 500_000, "+919845000000")
	if len(errs) != 1 || errs[0].Line != 3 {
		t.Fatalf("expected line-3 error, got %v", errs)
	}
	msg := errs[0].Error()
	for _, want := range []string{"line 3:", "buyer_name", "phone", "duplicate invoice_no", "amount", "due_date"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q missing %q", msg, want)
		}
	}
}

func TestInvoicesEndToEndInvariants(t *testing.T) {
	const owner = "+919845000000"
	const buyer1 = "+919845011111"
	const buyer2 = "+919845022222"
	cfg := `{
		"name": "Sharma Electricals",
		"timezone": "Asia/Kolkata",
		"languages": ["en", "hi"],
		"invoices": {
			"companyName": "Sharma Electricals",
			"gstin": "29ABCDE1234F1Z5",
			"defaultDueDays": 15,
			"reminderScheduleDays": [-3, 0, 5, 10],
			"reminderHour": 10,
			"maxRemindersPerInvoice": 4,
			"requireBatchApproval": true,
			"allowBillAttachment": true,
			"maxInvoiceInr": 500000,
			"seed": [
				{"invoiceNo": "INV-2026-101", "buyerName": "Rajesh Hardware", "buyerPhone": "` + buyer1 + `", "amountInr": 18500, "dueDate": "2026-12-15", "billRef": "bill-101"},
				{"invoiceNo": "INV-2026-102", "buyerName": "Mehta Traders", "buyerPhone": "` + buyer2 + `", "amountInr": 12000, "dueDate": "2026-12-15"}
			]
		},
		"refund": {"limitInr": 1000},
		"payment": {"module": "upi", "upi": {"id": "sharma@oksbi", "payee": "Sharma Electricals"}},
		"owner": {"whatsapp": "` + owner + `", "language": "en"}
	}`
	// 12 Dec 2026 10:05 IST = -3 days from 15 Dec 2026!
	startMs := zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 12}, 10, 5, "Asia/Kolkata")
	h := newTestHarness(t, cfg, startMs, false)

	// 1. Nothing sends to buyers before owner approves batch.
	h.tick()
	if len(h.wa.toPhone(buyer1)) != 0 || len(h.wa.toPhone(buyer2)) != 0 {
		t.Fatalf("buyers should receive 0 messages before approval")
	}
	if len(h.wa.toPhone(owner)) == 0 || !strings.Contains(h.wa.toPhone(owner)[0], "batch-1") {
		t.Fatalf("owner should receive batch-1 approval card, got %v", h.wa.toPhone(owner))
	}

	// 2 & 3. Simulate crash mid-batch (buyer2 unavailable), approve batch-1, tick, restart with buyer2 back -> buyer1 sent once, buyer2 sent on recovery!
	h.wa.mu.Lock()
	h.wa.failTo[buyer2] = true
	h.wa.mu.Unlock()
	h.send(owner, "approve batch-1", false, "")
	h.tick()
	if len(h.wa.toPhone(buyer1)) != 1 || len(h.wa.toPhone(buyer2)) != 0 {
		t.Fatalf("expected buyer1=1, buyer2=0 mid-batch, got %d, %d", len(h.wa.toPhone(buyer1)), len(h.wa.toPhone(buyer2)))
	}
	if !strings.Contains(h.wa.toPhone(buyer1)[0], "INV-2026-101") || !strings.Contains(h.wa.toPhone(buyer1)[0], "18,500") {
		t.Fatalf("reminder missing invoice details: %q", h.wa.toPhone(buyer1)[0])
	}
	// Simulate crash/restart and restore connectivity before recovery tick:
	h.wa.mu.Lock()
	delete(h.wa.failTo, buyer2)
	h.wa.mu.Unlock()
	h.persistRoundTrip()
	h.tick()
	if len(h.wa.toPhone(buyer1)) != 1 || len(h.wa.toPhone(buyer2)) != 1 {
		t.Fatalf("expected crash recovery to send buyer2 once without duplicating buyer1, got %d, %d", len(h.wa.toPhone(buyer1)), len(h.wa.toPhone(buyer2)))
	}

	// 5. Buyer1 says "I paid" with screenshot -> stays open, owner alerted, no paid confirmation.
	h.send(buyer1, "I paid by NEFT", true, "")
	inv1 := h.store.invoicesOf(false).byID("inv-1")
	if inv1.Status != InvoiceOpen {
		t.Fatalf("screenshot claim must NEVER mark invoice paid; got %s", inv1.Status)
	}

	// 6. Buyer2 raises dispute -> status=disputed, blocked from next batch!
	h.send(buyer2, "wrong quantity on 4 boxes", false, "inv-dispute:inv-2")
	inv2 := h.store.invoicesOf(false).byID("inv-2")
	if inv2.Status != InvoiceDisputed {
		t.Fatalf("expected inv-2 disputed, got %s", inv2.Status)
	}

	// 8. Partial payment on inv-1 (₹8,500 paid -> ₹10,000 remaining).
	h.send(owner, "paid inv-1 8500 neft", false, "")
	if bal := balanceInr(h.store.Due(inv1.DueRef)); bal != 10000 {
		t.Fatalf("expected remaining balance 10000, got %d", bal)
	}

	// Move to due date (15 Dec 2026 10:05 IST): batch-2 should include ONLY inv-1 (with ₹10,000), NOT disputed inv-2!
	h.setNow(zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 15}, 10, 5, "Asia/Kolkata"))
	h.tick()
	b2 := h.store.invoicesOf(false).batchByID("batch-2")
	if b2 == nil || len(b2.InvoiceIDs) != 1 || b2.InvoiceIDs[0] != "inv-1" || b2.TotalInr != 10000 {
		t.Fatalf("expected batch-2 to contain only inv-1 for 10000, got %+v", b2)
	}
	h.send(owner, "approve batch-2", false, "")
	h.tick()
	lastB1 := h.wa.toPhone(buyer1)[len(h.wa.toPhone(buyer1))-1]
	if !strings.Contains(lastB1, "10,000") {
		t.Fatalf("partial payment reminder must carry exact remaining balance 10,000: %q", lastB1)
	}

	// 4. Owner marks remaining ₹10,000 paid -> inv-1 paid_owner_marked, skipped on future cycles.
	h.send(owner, "paid inv-1", false, "")
	if h.store.invoicesOf(false).byID("inv-1").Status != InvoicePaidOwnerMarked {
		t.Fatalf("expected inv-1 paid_owner_marked")
	}

	// 7. Owner clears dispute on inv-2 -> does not send immediately, enters next approval batch!
	beforeB2 := len(h.wa.toPhone(buyer2))
	h.send(owner, "clear inv-2", false, "")
	if len(h.wa.toPhone(buyer2)) != beforeB2 {
		t.Fatalf("clearing dispute must not auto-send without owner batch approval")
	}
	h.setNow(zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 20}, 10, 5, "Asia/Kolkata"))
	h.tick()
	b3 := h.store.invoicesOf(false).batchByID("batch-3")
	if b3 == nil || len(b3.InvoiceIDs) != 1 || b3.InvoiceIDs[0] != "inv-2" {
		t.Fatalf("expected cleared inv-2 in batch-3, got %+v", b3)
	}

	// 9. Buyer2 sends STOP -> approving batch-3 sends nothing to buyer2!
	h.send(buyer2, "STOP", false, "")
	h.send(owner, "approve batch-3", false, "")
	h.tick()
	if len(h.wa.toPhone(buyer2)) != beforeB2 {
		t.Fatalf("STOP must block all future messages permanently")
	}
}

var _ = time.UTC
