package bookings

import (
	"encoding/json"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/calendar"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/payments"
	"github.com/GeometerLabs/agents/go/internal/payments/razorpay"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/store"
)

const auditUPISettingsJSON = `{
  "name": "Glow Salon UPI",
  "address": "12 MG Road, Kochi",
  "timezone": "Asia/Kolkata",
  "services": [
    {
      "id": "haircut",
      "names": { "en": ["haircut", "hair cut"] },
      "priceInr": 450,
      "durationMinutes": 45
    }
  ],
  "openingHours": {
    "mon": { "open": "10:00", "close": "20:00" },
    "tue": { "open": "10:00", "close": "20:00" },
    "wed": { "open": "10:00", "close": "20:00" },
    "thu": { "open": "10:00", "close": "20:00" },
    "fri": { "open": "10:00", "close": "20:00" },
    "sat": { "open": "10:00", "close": "21:00" },
    "sun": null
  },
  "slotMinutes": 30,
  "bufferMinutes": 10,
  "deposit": { "amountInr": 200, "holdMinutes": 15 },
  "cancellation": { "windowHours": 24, "refundLimitInr": 200 },
  "languages": ["en"],
  "owner": { "whatsapp": "+919000000000", "language": "en" },
  "reminders": { "hoursBefore": [24, 2] },
  "payment": { "module": "upi", "upi": { "id": "glow@okicici", "payee": "Glow Salon" } }
}`

const auditRazorpaySettingsJSON = `{
  "name": "Glow Salon",
  "address": "12 MG Road, Kochi",
  "timezone": "Asia/Kolkata",
  "services": [
    {
      "id": "haircut",
      "names": { "en": ["haircut", "hair cut"] },
      "priceInr": 450,
      "durationMinutes": 45
    }
  ],
  "openingHours": {
    "mon": { "open": "10:00", "close": "20:00" },
    "tue": { "open": "10:00", "close": "20:00" },
    "wed": { "open": "10:00", "close": "20:00" },
    "thu": { "open": "10:00", "close": "20:00" },
    "fri": { "open": "10:00", "close": "20:00" },
    "sat": { "open": "10:00", "close": "21:00" },
    "sun": null
  },
  "slotMinutes": 30,
  "bufferMinutes": 10,
  "deposit": { "amountInr": 200, "holdMinutes": 15 },
  "cancellation": { "windowHours": 24, "refundLimitInr": 200 },
  "languages": ["en"],
  "owner": { "whatsapp": "+919000000000", "language": "en" },
  "reminders": { "hoursBefore": [24, 2] },
  "payment": { "module": "razorpay" }
}`

func setupAuditBookingsRuntime(t *testing.T, settingsJSON string, startMs int64) (*runtime.Runtime, *store.Store, *Kit, *calendar.Fake, *payments.Fake, *int64) {
	t.Helper()
	dir := t.TempDir()
	var in map[string]any
	if err := json.Unmarshal([]byte(settingsJSON), &in); err != nil {
		t.Fatalf("unmarshal settings: %v", err)
	}
	s, errs := ReadSettings(in, []byte(settingsJSON))
	if len(errs) > 0 {
		t.Fatalf("read settings: %v", errs)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	now := startMs
	nowFn := func() int64 { return now }
	cal := calendar.NewFake()
	wa := messaging.NewStandIn(messaging.Clock(nowFn), TemplateNames(), func(string) {})
	var fakePay *payments.Fake
	ports := Ports{Calendar: cal, WhatsApp: wa}
	if s.Payment.Module == "upi" {
		ports.Capabilities = payments.Capabilities{}
	} else {
		fakePay = payments.NewFake(nowFn)
		ports.Payments = fakePay
		ports.FakePayments = fakePay
		ports.Capabilities = razorpay.Capabilities
	}
	kit := &Kit{Settings: s, Now: nowFn, Ports: ports}
	client := &runtime.Client{Folder: dir}
	client.Settings.Own = s
	client.Settings.Name = s.Name
	client.Settings.Timezone = s.Timezone
	client.Settings.Language = s.Languages
	client.Settings.Owner.Whatsapp = s.Owner.Whatsapp
	client.Settings.Owner.Language = s.Owner.Language
	client.Config.DataDir = dir
	client.Config.Mode = "fakes"

	rt, err := runtime.New(runtime.Options{
		Client: client, Store: st, Kit: kit, Now: nowFn, Log: func(string) {},
	})
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}
	t.Cleanup(rt.CloseIdle)
	kit.Licence = rt.LicenceNow
	return rt, st, kit, cal, fakePay, &now
}

func msgEv(id, from, text string, ts int64) map[string]any {
	return map[string]any{
		"kind": "message",
		"message": map[string]any{
			"id": id, "from": from, "text": text, "timestamp": float64(ts), "noModel": true,
		},
	}
}

func TestUPIExpiredHoldRechecksSlotRulesNeverDoubleBooks(t *testing.T) {
	// 2026-12-15 10:00:00 IST
	const t0 int64 = 1797309000000
	rt, _, _, _, _, now := setupAuditBookingsRuntime(t, auditUPISettingsJSON, t0)

	// Customer A holds the haircut tomorrow 2pm slot on a UPI shop.
	if err := rt.StepEvent(msgEv("m1", "+919811111111", "haircut tomorrow 2pm", *now)); err != nil {
		t.Fatalf("custA book: %v", err)
	}
	ks, _, _ := rt.KitState()
	bs := ks.(*Store)
	bA := bs.Booking("b-1")
	if bA == nil || bA.State != AwaitingDeposit || bA.HoldExpiresAt == nil {
		t.Fatalf("expected custA AwaitingDeposit with hold, got %+v", bA)
	}
	upi, err := bs.UpiState()
	if err != nil || len(upi.Requests) != 1 || upi.Requests[0].Code == nil {
		t.Fatalf("expected 1 UPI request with code, got %+v err=%v", upi, err)
	}
	codeA := *upi.Requests[0].Code

	// Advance virtual clock to the EXACT expiry boundary (now == HoldExpiresAt) without running onTick.
	*now = *bA.HoldExpiresAt

	// Customer B legally claims the same slot now that A's hold elapsed.
	if err := rt.StepEvent(msgEv("m2", "+919822222222", "haircut tomorrow 2pm", *now)); err != nil {
		t.Fatalf("custB book: %v", err)
	}
	ks, _, _ = rt.KitState()
	bs = ks.(*Store)
	bB := bs.Booking("b-2")
	if bB == nil || bB.State != AwaitingDeposit {
		t.Fatalf("expected custB to acquire hold, got %+v", bB)
	}

	// Owner now marks Customer A's UPI deposit received: MUST NOT double-book!
	if err := rt.StepEvent(msgEv("m3", "+919000000000", "received "+codeA, *now)); err != nil {
		t.Fatalf("owner mark custA: %v", err)
	}
	ks, _, _ = rt.KitState()
	bs = ks.(*Store)
	bA = bs.Booking("b-1")
	if bA.State != Expired {
		t.Fatalf("expected custA to move to Expired (not Confirmed), got state=%s", bA.State)
	}
	if bA.DepositPaymentID != "" {
		t.Fatalf("expected custA DepositPaymentID to remain empty, got %q", bA.DepositPaymentID)
	}
	if len(bA.RefundIssues) == 0 || bA.RefundIssues[0].Kind != "late_upi" {
		t.Fatalf("expected late_upi refund issue for custA, got %+v", bA.RefundIssues)
	}
	upi, err = bs.UpiState()
	if err != nil || len(upi.Refunds) != 1 || upi.Refunds[0].CaseID != "b-1" || upi.Refunds[0].AmountPaise != 20000 {
		t.Fatalf("expected 1 owed refund of 20000 paise for b-1, got %+v err=%v", upi.Refunds, err)
	}
}

func TestRecoveryRetryBookingExpiredHoldRechecksSlotAndNilGuards(t *testing.T) {
	const t0 int64 = 1797309000000
	rt, st, kit, _, fakePay, now := setupAuditBookingsRuntime(t, auditRazorpaySettingsJSON, t0)

	// Customer A holds the slot.
	if err := rt.StepEvent(msgEv("m1", "+919811111111", "haircut tomorrow 2pm", *now)); err != nil {
		t.Fatalf("custA book: %v", err)
	}
	ks, _, _ := rt.KitState()
	bs := ks.(*Store)
	bA := bs.Booking("b-1")
	if bA == nil || bA.HoldExpiresAt == nil || bA.LinkID == "" {
		t.Fatalf("expected custA hold + link, got %+v", bA)
	}

	// Customer A pays on Razorpay; clock reaches exact expiry boundary; Customer B takes the slot.
	pmt, err := fakePay.CustomerPays(bA.LinkID, 0)
	if err != nil {
		t.Fatalf("CustomerPays: %v", err)
	}
	*now = *bA.HoldExpiresAt
	if err := rt.StepEvent(msgEv("m2", "+919822222222", "haircut tomorrow 2pm", *now)); err != nil {
		t.Fatalf("custB book: %v", err)
	}

	// Simulate b-1 having DepositPaymentID recorded while still in AwaitingDeposit (with nil DepositInr
	// to also prove refundUnbookable handles nil DepositInr without panicking), persisted in SQLite.
	ks, snap, _ := rt.KitState()
	bs = ks.(*Store)
	bA = bs.Booking("b-1")
	bA.DepositPaymentID = pmt.ID
	bA.DepositInr = nil
	rawSnap, err := snap.Serialize()
	if err != nil {
		t.Fatalf("serialize snap: %v", err)
	}
	if err := st.CommitStep(store.Step{Snapshot: rawSnap, NowMs: *now}); err != nil {
		t.Fatalf("commit modified snap: %v", err)
	}

	// Reopen Runtime over the same SQLite store so it loads the modified snapshot, then dispatch recovery retry_booking.
	client := &runtime.Client{Folder: t.TempDir()}
	client.Settings.Own = kit.Settings
	client.Settings.Name = kit.Settings.Name
	client.Settings.Timezone = kit.Settings.Timezone
	client.Settings.Language = kit.Settings.Languages
	client.Settings.Owner.Whatsapp = kit.Settings.Owner.Whatsapp
	client.Settings.Owner.Language = kit.Settings.Owner.Language
	client.Config.Mode = "fakes"
	rt2, err := runtime.New(runtime.Options{
		Client: client, Store: st, Kit: kit, Now: func() int64 { return *now }, Log: func(string) {},
	})
	if err != nil {
		t.Fatalf("runtime.New rt2: %v", err)
	}
	defer rt2.CloseIdle()

	if err := rt2.StepEvent(map[string]any{"kind": "recovery", "id": "rec-1", "case": "b-1", "action": "retry_booking"}); err != nil {
		t.Fatalf("recovery retry_booking: %v", err)
	}
	ks2, _, _ := rt2.KitState()
	bs2 := ks2.(*Store)
	if bs2.Booking("b-1").State == Confirmed {
		t.Fatalf("retry_booking double-booked an expired hold whose slot was taken by b-2!")
	}
	if bs2.Booking("b-1").State != Cancelled {
		t.Fatalf("expected b-1 to be Cancelled after slot_gone refund, got %s", bs2.Booking("b-1").State)
	}

	// Direct check: completeBooking must return an error (not panic) when StartMs/EndMs are nil.
	ag := &Agent{}
	if err := ag.completeBooking(&Booking{ID: "b-nil", State: AwaitingDeposit}); err == nil {
		t.Fatalf("expected error from completeBooking when StartMs/EndMs are nil")
	}
}
