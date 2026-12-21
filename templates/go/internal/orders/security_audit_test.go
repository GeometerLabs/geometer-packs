package orders

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/store"
)

const auditOrdersUPISettingsJSON = `{
  "name": "Annapurna Bakery",
  "address": "12 Market Road, Kochi",
  "timezone": "Asia/Kolkata",
  "languages": ["en"],
  "menu": [
    { "id": "cake-choc", "names": { "en": ["chocolate cake", "cake"] }, "priceInr": 500, "dailyStock": 1 }
  ],
  "orders": { "maxPerDay": 50, "maxItemsPerOrder": 5, "daysAhead": 2 },
  "cutoff": { "daysBefore": 0, "time": "22:00" },
  "pickup": {
    "slots": [
      { "id": "evening", "from": "16:00", "to": "20:00", "names": { "en": ["evening"] }, "cutoff": { "daysBefore": 0, "time": "22:00" } }
    ]
  },
  "advance": { "mode": "part", "percent": 50, "holdMinutes": 15 },
  "cancellation": { "windowHours": 2 },
  "refund": { "limitInr": 250 },
  "payment": { "module": "upi", "upi": { "id": "bakery@okaxis", "payee": "Annapurna Bakery" } },
  "owner": { "whatsapp": "+919800000001", "language": "en", "approveOverInr": 0 }
}`

func TestJSONOfUnescapesU2028AndU2029(t *testing.T) {
	got := jsonOf("hello\u2028world\u2029end")
	if bytes.Contains(got, []byte(`\u2028`)) || bytes.Contains(got, []byte(`\u2029`)) {
		t.Fatalf("expected U+2028 and U+2029 to be unescaped, got %s", string(got))
	}
	if !bytes.Contains(got, []byte("\u2028")) || !bytes.Contains(got, []byte("\u2029")) {
		t.Fatalf("expected literal UTF-8 U+2028 and U+2029 in output, got %q", string(got))
	}
}

func TestUPIExpiredHoldRechecksAvailabilityNeverOversells(t *testing.T) {
	// 2026-12-16 10:00:00 IST = 2026-12-16T04:30:00Z
	const t0 int64 = 1797395400000
	dir := t.TempDir()

	var in map[string]any
	if err := json.Unmarshal([]byte(auditOrdersUPISettingsJSON), &in); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	oset, errs := ReadSettings(in, []byte(auditOrdersUPISettingsJSON))
	if len(errs) > 0 {
		t.Fatalf("ReadSettings: %v", errs)
	}
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	now := t0
	nowFn := func() int64 { return now }
	wa := messaging.NewStandIn(messaging.Clock(nowFn), TemplateNames(), func(string) {})
	kit := &Kit{
		Settings: oset,
		Now:      nowFn,
		Ports:    Ports{Capabilities: oset.Capabilities(), WhatsApp: wa},
	}
	client := &runtime.Client{Folder: dir}
	client.Settings.Own = oset
	client.Settings.Name = oset.Name
	client.Settings.Timezone = oset.Timezone
	client.Settings.Language = oset.Languages
	client.Settings.Owner.Whatsapp = oset.Owner.Whatsapp
	client.Settings.Owner.Language = oset.Owner.Language
	client.Settings.Raw = in
	client.Config.DataDir = dir
	client.Config.Mode = "fakes"

	rt, err := runtime.New(runtime.Options{
		Client: client, Store: st, Kit: kit, Now: nowFn, Log: func(string) {},
	})
	if err != nil {
		t.Fatalf("runtime.New: %v", err)
	}
	defer rt.CloseIdle()
	kit.Licence = rt.LicenceNow

	send := func(id, from, text string) {
		t.Helper()
		if err := rt.StepEvent(map[string]any{
			"kind": "message",
			"message": map[string]any{
				"id": id, "from": from, "text": text, "timestamp": float64(now), "noModel": true,
			},
		}); err != nil {
			t.Fatalf("StepEvent(%s): %v", id, err)
		}
	}

	// Buyer 1 orders the single chocolate cake for today evening pickup (holds stock=1).
	send("m1", "+919811111111", "1 chocolate cake today evening pickup")
	ks, _, _ := rt.KitState()
	ost := ks.(*Store)
	o1 := ost.Order("o-1")
	if o1 == nil || o1.State != AwaitingAdvance || o1.HoldExpiresAt == nil {
		t.Fatalf("expected o-1 AwaitingAdvance with hold, got %+v", o1)
	}
	upi := ost.Ledger(false)
	if upi == nil || len(upi.Requests) != 1 || upi.Requests[0].Code == nil {
		t.Fatalf("expected 1 UPI request with code, got %+v", upi)
	}
	code1 := *upi.Requests[0].Code

	// Advance clock to exact hold expiry boundary (now == HoldExpiresAt) without running onTick.
	now = *o1.HoldExpiresAt

	// Buyer 2 legally orders the single chocolate cake now that o-1's hold elapsed.
	send("m2", "+919822222222", "1 chocolate cake today evening pickup")
	ks, _, _ = rt.KitState()
	ost = ks.(*Store)
	o2 := ost.Order("o-2")
	if o2 == nil || o2.State != AwaitingAdvance {
		t.Fatalf("expected o-2 to acquire the 1-unit stock hold, got %+v", o2)
	}

	// Owner now marks Buyer 1's UPI advance received: MUST NOT oversell!
	send("m3", "+919800000001", "received "+code1)
	ks, _, _ = rt.KitState()
	ost = ks.(*Store)
	o1 = ost.Order("o-1")
	if o1.State != Expired {
		t.Fatalf("expected o-1 to move to Expired (never Confirmed/oversold), got state=%s", o1.State)
	}
	if o1.AdvancePaymentID != "" {
		t.Fatalf("expected o-1 AdvancePaymentID to stay empty, got %q", o1.AdvancePaymentID)
	}
	if len(o1.RefundIssues) == 0 || o1.RefundIssues[0].Kind != "late_upi" {
		t.Fatalf("expected late_upi refund issue for o-1, got %+v", o1.RefundIssues)
	}
	upi = ost.Ledger(false)
	if upi == nil || len(upi.Refunds) != 1 || upi.Refunds[0].CaseID != "o-1" {
		t.Fatalf("expected 1 owed refund for o-1, got %+v", upi)
	}
}
