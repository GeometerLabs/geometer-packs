package orders

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/orders/words"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

func loadBakerySettings(t *testing.T) *Settings {
	t.Helper()
	path := filepath.Join("..", "..", "..", "templates", "commerce", "orders", "settings", "sweet-crumb-bakery.example.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read example settings: %v", err)
	}
	s, _, errs := CheckSettingsFile(raw)
	if len(errs) > 0 {
		t.Fatalf("sweet-crumb-bakery.example.json invalid: %v", errs)
	}
	return s
}

func makeSlotMs(date LocalDate, fromH, fromM, toH, toM int, tz string) (*int64, *int64) {
	start := zone.ZonedToMs(date.Zone(), fromH, fromM, tz)
	end := zone.ZonedToMs(date.Zone(), toH, toM, tz)
	return &start, &end
}

func TestSweetCrumbBakerySettingsValid(t *testing.T) {
	s := loadBakerySettings(t)
	if s.Name != "Sweet Crumb Bakery" {
		t.Fatalf("got name %q", s.Name)
	}
	if s.BatchSheet == nil || !s.BatchSheet.Enabled || s.BatchSheet.SendAtHour != 20 {
		t.Fatalf("expected BatchSheet enabled at hour 20, got %+v", s.BatchSheet)
	}

	// Invalid batchSheet settings are refused in plain words.
	path := filepath.Join("..", "..", "..", "templates", "commerce", "orders", "settings", "sweet-crumb-bakery.example.json")
	raw, _ := os.ReadFile(path)
	var base map[string]any
	_ = json.Unmarshal(raw, &base)

	badCases := []struct {
		name string
		val  any
		want string
	}{
		{"not object", 20, "batchSheet"},
		{"hour too high", map[string]any{"sendAtHour": 24}, "between 0 and 23"},
		{"hour negative", map[string]any{"sendAtHour": -1}, "between 0 and 23"},
		{"bad enabled", map[string]any{"enabled": "yes"}, "true or false"},
		{"unknown key", map[string]any{"sendAtHour": 20, "foo": 1}, `"foo"`},
	}
	for _, tc := range badCases {
		cp := map[string]any{}
		for k, v := range base {
			cp[k] = v
		}
		cp["batchSheet"] = tc.val
		b, _ := json.Marshal(cp)
		s2, _, errs := CheckSettingsFile(b)
		if s2 != nil || len(errs) == 0 || !strings.Contains(strings.Join(errs, " "), tc.want) {
			t.Errorf("%s: got s=%v errs=%v, want substring %q", tc.name, s2, errs, tc.want)
		}
	}
}

func TestBuildBatchSheetFilteringAggregationAndSchedule(t *testing.T) {
	tz := "Asia/Kolkata"
	s := loadBakerySettings(t)
	target := LocalDate{Year: 2026, Month: 12, Day: 10}
	otherDay := LocalDate{Year: 2026, Month: 12, Day: 11}
	nowMs := zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 18, 0, tz)
	holdFuture := nowMs + 30*Minute

	evStart, evEnd := makeSlotMs(target, 16, 0, 18, 0, tz)
	moStart, moEnd := makeSlotMs(target, 10, 0, 12, 0, tz)
	delStart, delEnd := makeSlotMs(target, 10, 30, 12, 30, tz)
	otherStart, otherEnd := makeSlotMs(otherDay, 10, 0, 12, 0, tz)

	tot1, adv1 := int64(1200), int64(1200)
	tot2, adv2 := int64(2400), int64(1200)
	tot3, adv3 := int64(1300), int64(650)
	totPending, advPending := int64(1200), int64(600)
	totOwner, advOwner := int64(6000), int64(3000)

	// Intentional unsorted order in input to verify chronological sort.
	orders := []*Order{
		// Confirmed evening order (should come 3rd chronologically)
		{
			ID: "o-10", Customer: "+919800000103", State: Confirmed, Date: &target, Mode: Pickup, SlotID: "evening",
			SlotStartMs: evStart, SlotEndMs: evEnd, TotalInr: &tot3, AdvanceInr: &adv3,
			Contact: &Contact{Name: "Meera", Phone: "+919800000103"},
			Lines:   []OrderLine{{ItemID: "eggless-butterscotch-half", Variant: "0.5kg", Qty: 2}},
			Notes:   `Eggless, NO NUTS — write: "Happy 5th Birthday Aarav!"`,
		},
		// Confirmed morning delivery order (should come 2nd chronologically)
		{
			ID: "o-2", Customer: "+919800000102", State: Confirmed, Date: &target, Mode: Delivery, SlotID: "morning-delivery",
			SlotStartMs: delStart, SlotEndMs: delEnd, Area: "Indiranagar", Address: "12 100ft Rd, Indiranagar",
			TotalInr: &tot2, AdvanceInr: &adv2,
			Contact: &Contact{Name: "Rohan", Phone: "+919800000102"},
			Lines:   []OrderLine{{ItemID: "chocolate-truffle-1kg", Variant: "1kg", Qty: 2}},
		},
		// Confirmed morning pickup order (should come 1st chronologically)
		{
			ID: "o-1", Customer: "+919800000101", State: Confirmed, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: moStart, SlotEndMs: moEnd, TotalInr: &tot1, AdvanceInr: &adv1,
			Contact: &Contact{Name: "Ananya", Phone: "+919800000101"},
			Lines:   []OrderLine{{ItemID: "chocolate-truffle-1kg", Variant: "1kg", Qty: 1, Notes: "Less sugar, dark ganache"}},
			Notes:   `Write: "Happy Birthday Diya!"`,
		},
		// Pending unpaid advance — MUST NOT leak into confirmed totals or schedule!
		{
			ID: "o-4", Customer: "+919800000104", State: AwaitingAdvance, Date: &target, Mode: Pickup, SlotID: "evening",
			SlotStartMs: evStart, SlotEndMs: evEnd, HoldExpiresAt: &holdFuture,
			TotalInr: &totPending, AdvanceInr: &advPending,
			Contact: &Contact{Name: "Vikram", Phone: "+919800000104"},
			Lines:   []OrderLine{{ItemID: "chocolate-truffle-1kg", Variant: "1kg", Qty: 1}},
		},
		// Pending big order awaiting owner approval — MUST NOT leak into confirmed!
		{
			ID: "o-5", Customer: "+919800000105", State: AwaitingOwner, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: moStart, SlotEndMs: moEnd, TotalInr: &totOwner, AdvanceInr: &advOwner,
			Contact: &Contact{Name: "Kabir", Phone: "+919800000105"},
			Lines:   []OrderLine{{ItemID: "chocolate-truffle-1kg", Variant: "1kg", Qty: 5}},
		},
		// Cancelled order — MUST NEVER appear anywhere!
		{
			ID: "o-6", Customer: "+919800000106", State: Cancelled, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: moStart, SlotEndMs: moEnd, TotalInr: &tot1, AdvanceInr: &adv1,
			Lines: []OrderLine{{ItemID: "chocolate-truffle-1kg", Variant: "1kg", Qty: 4}},
		},
		// Expired order — MUST NEVER appear!
		{
			ID: "o-7", Customer: "+919800000107", State: Expired, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: moStart, SlotEndMs: moEnd,
			Lines: []OrderLine{{ItemID: "sourdough-loaf", Qty: 3}},
		},
		// Draft enquiry — MUST NEVER appear!
		{
			ID: "o-8", Customer: "+919800000108", State: Enquiry, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: moStart, SlotEndMs: moEnd,
			Lines: []OrderLine{{ItemID: "sourdough-loaf", Qty: 2}},
		},
		// Confirmed order for a different date — MUST NOT appear!
		{
			ID: "o-9", Customer: "+919800000109", State: Confirmed, Date: &otherDay, Mode: Pickup, SlotID: "morning",
			SlotStartMs: otherStart, SlotEndMs: otherEnd, TotalInr: &tot1, AdvanceInr: &adv1,
			Lines: []OrderLine{{ItemID: "chocolate-truffle-1kg", Variant: "1kg", Qty: 2}},
		},
		// Monthly plan period payment — MUST NOT appear!
		{
			ID: "o-11", Customer: "+919800000110", State: Confirmed, Date: &target,
			Plan: &OrderPlan{ID: "p-1", Period: 1, TypeID: "daily-bread"},
		},
	}

	sheet := BuildBatchSheet(orders, "2026-12-10", tz, WithSettings(s), WithLanguage("en"), WithNowMs(nowMs))

	if sheet.ConfirmedOrderCount != 3 {
		t.Fatalf("confirmed order count = %d, want 3", sheet.ConfirmedOrderCount)
	}
	if sheet.ConfirmedItemCount != 5 {
		t.Fatalf("confirmed item count = %d, want 5 (1+2 truffle + 2 butterscotch)", sheet.ConfirmedItemCount)
	}
	if sheet.PendingOrderCount != 2 {
		t.Fatalf("pending order count = %d, want 2 (o-4 awaiting advance + o-5 awaiting owner)", sheet.PendingOrderCount)
	}

	// Verify aggregated totals: unpaid o-4 (1) and o-5 (5) and cancelled o-6 (4) MUST NOT be counted!
	if len(sheet.Totals) != 2 {
		t.Fatalf("totals len = %d, want 2: %+v", len(sheet.Totals), sheet.Totals)
	}
	if sheet.Totals[0].ItemID != "chocolate-truffle-1kg" || sheet.Totals[0].TotalQty != 3 {
		t.Errorf("total[0] = %+v, want chocolate-truffle-1kg qty 3", sheet.Totals[0])
	}
	if sheet.Totals[1].ItemID != "eggless-butterscotch-half" || sheet.Totals[1].TotalQty != 2 {
		t.Errorf("total[1] = %+v, want eggless-butterscotch-half qty 2", sheet.Totals[1])
	}

	// Verify chronological schedule order: o-1 (10:00), o-2 (10:30), o-10 (16:00).
	gotRefs := []string{sheet.Schedule[0].OrderRef, sheet.Schedule[1].OrderRef, sheet.Schedule[2].OrderRef}
	wantRefs := []string{"o-1", "o-2", "o-10"}
	for i := range wantRefs {
		if gotRefs[i] != wantRefs[i] {
			t.Fatalf("schedule order = %v, want %v", gotRefs, wantRefs)
		}
	}

	// Verify payment states & balances.
	if sheet.Schedule[0].PaymentState != BatchPaymentPaidInFull || sheet.Schedule[0].BalanceDueInr != 0 {
		t.Errorf("o-1 payment = %s balance %d, want paid_in_full 0", sheet.Schedule[0].PaymentState, sheet.Schedule[0].BalanceDueInr)
	}
	if sheet.Schedule[1].PaymentState != BatchPaymentAdvancePaid || sheet.Schedule[1].AdvanceInr != 1200 || sheet.Schedule[1].BalanceDueInr != 1200 {
		t.Errorf("o-2 payment = %s adv=%d bal=%d, want advance_paid 1200/1200", sheet.Schedule[1].PaymentState, sheet.Schedule[1].AdvanceInr, sheet.Schedule[1].BalanceDueInr)
	}

	// Verify verbatim custom notes (exact match, never altered).
	if len(sheet.Schedule[0].Notes) != 2 || sheet.Schedule[0].Notes[0] != `Write: "Happy Birthday Diya!"` || sheet.Schedule[0].Notes[1] != "Less sugar, dark ganache" {
		t.Errorf("o-1 verbatim notes = %#v", sheet.Schedule[0].Notes)
	}
	if len(sheet.Schedule[2].Notes) != 1 || sheet.Schedule[2].Notes[0] != `Eggless, NO NUTS — write: "Happy 5th Birthday Aarav!"` {
		t.Errorf("o-10 verbatim notes = %#v", sheet.Schedule[2].Notes)
	}

	// Verify cancellation disappears immediately on next read.
	orders[1].State = Cancelled // cancel o-2 (qty 2 truffle)
	sheetAfterCancel := BuildBatchSheet(orders, "2026-12-10", tz, WithSettings(s), WithLanguage("en"), WithNowMs(nowMs))
	if sheetAfterCancel.ConfirmedOrderCount != 2 || sheetAfterCancel.ConfirmedItemCount != 3 {
		t.Fatalf("after cancel: orders=%d items=%d, want 2 and 3", sheetAfterCancel.ConfirmedOrderCount, sheetAfterCancel.ConfirmedItemCount)
	}
	if sheetAfterCancel.Totals[0].TotalQty != 1 {
		t.Errorf("after cancel: truffle qty = %d, want 1", sheetAfterCancel.Totals[0].TotalQty)
	}
	for _, e := range sheetAfterCancel.Schedule {
		if e.OrderRef == "o-2" {
			t.Errorf("cancelled order o-2 leaked into schedule")
		}
	}
	for _, e := range sheetAfterCancel.Pending {
		if e.OrderRef == "o-2" {
			t.Errorf("cancelled order o-2 leaked into pending")
		}
	}
}

func TestBuildBatchSheetThreeArgVariantAggregationAndExtraNotes(t *testing.T) {
	target := LocalDate{Year: 2026, Month: 12, Day: 12}
	s1, e1 := makeSlotMs(target, 10, 0, 12, 0, "Asia/Kolkata")
	tot := int64(900)
	adv := int64(450)

	o1 := &Order{
		ID: "o-1", Customer: "+919811111111", State: Confirmed, Date: &target, Mode: Pickup,
		SlotStartMs: s1, SlotEndMs: e1, TotalInr: &tot, AdvanceInr: &adv,
		Lines: []OrderLine{
			{ItemID: "truffle", Variant: "1kg", Qty: 2},
			{ItemID: "truffle", Variant: "0.5kg", Qty: 1},
		},
	}
	o1.SetExtra("inscription", json.RawMessage(`"Best Wishes, माँ!"`))
	o1.SetExtra("substitutions", json.RawMessage(`"Almond milk instead of dairy"`))

	o2 := &Order{
		ID: "o-2", Customer: "+919822222222", State: Confirmed, Date: &target, Mode: Pickup,
		SlotStartMs: s1, SlotEndMs: e1, TotalInr: &tot, AdvanceInr: &adv,
		Lines: []OrderLine{
			{ItemID: "truffle", Variant: "1kg", Qty: 1},
		},
	}

	// 3-argument call without options must work purely and deterministically.
	sheet := BuildBatchSheet([]*Order{o1, o2}, "2026-12-12", "Asia/Kolkata")
	if len(sheet.Totals) != 2 {
		t.Fatalf("expected 2 distinct (item, variant) totals, got %+v", sheet.Totals)
	}
	if sheet.Totals[0].Variant != "0.5kg" || sheet.Totals[0].TotalQty != 1 {
		t.Errorf("expected 0.5kg qty 1, got %+v", sheet.Totals[0])
	}
	if sheet.Totals[1].Variant != "1kg" || sheet.Totals[1].TotalQty != 3 {
		t.Errorf("expected 1kg qty 3, got %+v", sheet.Totals[1])
	}
	if len(sheet.Schedule[0].Notes) != 2 || sheet.Schedule[0].Notes[0] != "Best Wishes, माँ!" || sheet.Schedule[0].Notes[1] != "Almond milk instead of dairy" {
		t.Errorf("verbatim extra notes = %#v", sheet.Schedule[0].Notes)
	}
}

func TestBuildBatchSheetNoAdvanceModeIncludesActiveHolds(t *testing.T) {
	tz := "Asia/Kolkata"
	s := loadBakerySettings(t)
	s.Advance.Mode = "none"
	target := LocalDate{Year: 2026, Month: 12, Day: 10}
	nowMs := zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 18, 0, tz)
	futureHold := zone.ZonedToMs(target.Zone(), 12, 0, tz)
	pastHold := nowMs - Hour
	start, end := makeSlotMs(target, 10, 0, 12, 0, tz)
	tot := int64(480)

	orders := []*Order{
		// Active held order in no-advance mode -> Confirmed!
		{
			ID: "o-1", Customer: "+919800000101", State: AwaitingAdvance, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: start, SlotEndMs: end, HoldExpiresAt: &futureHold, TotalInr: &tot,
			Lines: []OrderLine{{ItemID: "red-velvet-cupcakes", Qty: 2}},
		},
		// Expired hold in no-advance mode -> skipped!
		{
			ID: "o-2", Customer: "+919800000102", State: AwaitingAdvance, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: start, SlotEndMs: end, HoldExpiresAt: &pastHold, TotalInr: &tot,
			Lines: []OrderLine{{ItemID: "red-velvet-cupcakes", Qty: 3}},
		},
		// Waiting for owner yes -> Pending!
		{
			ID: "o-3", Customer: "+919800000103", State: AwaitingOwner, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: start, SlotEndMs: end, TotalInr: &tot,
			Lines: []OrderLine{{ItemID: "sourdough-loaf", Qty: 1}},
		},
	}

	sheet := BuildBatchSheet(orders, "2026-12-10", tz, WithSettings(s), WithNowMs(nowMs))
	if sheet.ConfirmedOrderCount != 1 || sheet.ConfirmedItemCount != 2 {
		t.Fatalf("no-advance confirmed = %d orders / %d items, want 1 / 2", sheet.ConfirmedOrderCount, sheet.ConfirmedItemCount)
	}
	if sheet.Schedule[0].PaymentState != BatchPaymentPayAtPickup || sheet.Schedule[0].BalanceDueInr != 480 {
		t.Errorf("no-advance payment = %s bal=%d, want pay_at_pickup 480", sheet.Schedule[0].PaymentState, sheet.Schedule[0].BalanceDueInr)
	}
	if sheet.PendingOrderCount != 1 || sheet.Pending[0].OrderRef != "o-3" {
		t.Errorf("no-advance pending = %+v, want o-3", sheet.Pending)
	}
}

func TestFormatBatchSheetFourLanguagesAndJSON(t *testing.T) {
	s := loadBakerySettings(t)
	target := LocalDate{Year: 2026, Month: 12, Day: 10}
	start, end := makeSlotMs(target, 10, 0, 12, 0, s.Timezone)
	tot, adv := int64(1200), int64(600)
	orders := []*Order{
		{
			ID: "o-14", Customer: "+919800000101", State: Confirmed, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: start, SlotEndMs: end, TotalInr: &tot, AdvanceInr: &adv,
			Contact: &Contact{Name: "Ananya", Phone: "+919800000101"},
			Lines:   []OrderLine{{ItemID: "chocolate-truffle-1kg", Qty: 2}},
			Notes:   "Happy Anniversary!",
		},
		{
			ID: "o-15", Customer: "+919800000102", State: AwaitingAdvance, Date: &target, Mode: Pickup, SlotID: "morning",
			SlotStartMs: start, SlotEndMs: end, TotalInr: &tot, AdvanceInr: &adv,
			Contact: &Contact{Name: "Vikram", Phone: "+919800000102"},
			Lines:   []OrderLine{{ItemID: "sourdough-loaf", Qty: 1}},
		},
	}

	checks := []struct {
		lang            string
		wantTitle       string
		wantTotalsHead  string
		wantPendingHead string
	}{
		{"en", "Production Sheet", "Confirmed baking totals", "Pending advance (do not bake yet)"},
		{"hi", "प्रोडक्शन शीट", "पक्के ऑर्डर — कुल बेकिंग", "एडवांस बाकी (अभी बेक न करें)"},
		{"ml", "പ്രൊഡക്ഷൻ ഷീറ്റ്", "ഉറപ്പിച്ച ഓർഡറുകൾ — ആകെ ബേക്കിംഗ്", "അഡ്വാൻസ് ബാക്കി (ഇപ്പോൾ ബേക്ക് ചെയ്യരുത്)"},
		{"kn", "ಪ್ರೊಡಕ್ಷನ್ ಶೀಟ್", "ದೃಢಪಟ್ಟ ಆರ್ಡರ್‌ಗಳು — ಒಟ್ಟು ಬೇಕಿಂಗ್", "ಅಡ್ವಾನ್ಸ್ ಬಾಕಿ (ಈಗಲೇ ಬೇಕ್ ಮಾಡಬೇಡಿ)"},
		{"fr", "Production Sheet", "Confirmed baking totals", "Pending advance (do not bake yet)"}, // fallback to en
	}
	for _, tc := range checks {
		sheet := BuildBatchSheet(orders, "2026-12-10", s.Timezone, WithSettings(s), WithLanguage(tc.lang))
		text := FormatBatchSheet(sheet, tc.lang)
		for _, sub := range []string{tc.wantTitle, tc.wantTotalsHead, tc.wantPendingHead, "o-14", "Ananya", "Happy Anniversary!", "o-15", "Vikram"} {
			if !strings.Contains(text, sub) {
				t.Errorf("lang %s missing %q in:\n%s", tc.lang, sub, text)
			}
		}
	}

	// Structured JSON output check (non-null slices on empty day too).
	empty := BuildBatchSheet(nil, "2026-12-10", s.Timezone, WithSettings(s))
	raw := empty.JSON()
	if !strings.Contains(string(raw), `"totals":[]`) || !strings.Contains(string(raw), `"schedule":[]`) || !strings.Contains(string(raw), `"pending":[]`) {
		t.Errorf("empty batch sheet JSON should have non-null slices: %s", raw)
	}
}

func TestParseBatchSheetCommand(t *testing.T) {
	tz := "Asia/Kolkata"
	nowMs := zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 14, 30, tz)

	cases := []struct {
		in     string
		want   string
		wantOK bool
	}{
		{"tomorrow", "2026-12-10", true},
		{"  TOMORROW  ", "2026-12-10", true},
		{"kal", "2026-12-10", true},
		{"कल", "2026-12-10", true},
		{"batch", "2026-12-10", true},
		{"today", "2026-12-09", true},
		{"aaj", "2026-12-09", true},
		{"आज", "2026-12-09", true},
		{"batch 2026-12-14", "2026-12-14", true},
		{"  BATCH   2026-12-25 ", "2026-12-25", true},
		{"batch 2026-02-30", "", false}, // invalid calendar date
		{"approve o-1", "", false},
		{"balance o-1 cash", "", false},
		{"", "", false},
	}
	for _, tc := range cases {
		got, ok := ParseBatchSheetCommand(tc.in, nowMs, tz)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("ParseBatchSheetCommand(%q) = (%q, %v), want (%q, %v)", tc.in, got, ok, tc.want, tc.wantOK)
		}
	}
}

func newTestBatchAgent(t *testing.T, s *Settings, st *Store, clock *int64) (*Agent, *messaging.Fake) {
	t.Helper()
	nowFn := func() int64 { return *clock }
	fakeWA := messaging.NewFake(nowFn)
	for _, name := range TemplateNames() {
		for _, lang := range runtime.LANGUAGES {
			fakeWA.Approve(name, lang)
		}
	}
	// Ensure generic owner template is approved.
	g := words.WordsFor("en").Generic.Owner
	for _, lang := range runtime.LANGUAGES {
		fakeWA.Approve(g, lang)
	}
	kit := &Kit{
		Settings: s,
		Now:      nowFn,
		Ports: Ports{
			Capabilities: s.Capabilities(),
			WhatsApp:     fakeWA,
		},
	}
	step := &runtime.StepContext{
		State:    st,
		Settings: &runtime.Settings{Name: s.Name, Timezone: s.Timezone, Language: s.Languages, Own: s},
		Now:      nowFn,
		Owner:    func() (string, string) { return s.Owner.Whatsapp, s.Owner.Language },
		Licence:  func() string { return "" },
	}
	return newAgent(kit, step), fakeWA
}

func TestOwnerBatchCommandsAndScheduledEveningDigestAcrossRestart(t *testing.T) {
	s := loadBakerySettings(t)
	tz := s.Timezone
	// Wed 9 Dec 2026 19:00 IST (before sendAtHour=20)
	clock := zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 19, 0, tz)
	tomorrow := LocalDate{Year: 2026, Month: 12, Day: 10}
	start, end := makeSlotMs(tomorrow, 10, 0, 12, 0, tz)
	tot, adv := int64(1200), int64(600)

	st := NewStore()
	a, wa := newTestBatchAgent(t, s, st, &clock)

	// 1. At 19:00 (before sendAtHour=20), scheduled digest sends nothing.
	a.maybeSendBatchSheetDigest()
	if len(wa.Outbox()) != 0 {
		t.Fatalf("expected 0 messages before sendAtHour, got %d", len(wa.Outbox()))
	}

	// 2. At 20:05 with 0 orders for tomorrow, scheduled digest is SKIPPED.
	clock = zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 20, 5, tz)
	a.maybeSendBatchSheetDigest()
	if len(wa.Outbox()) != 0 {
		t.Fatalf("expected 0 messages when 0 orders for tomorrow, got %d", len(wa.Outbox()))
	}

	// 3. Add a confirmed order for tomorrow + one unpaid pending order.
	o1 := st.Register(NewDraft("+919800000101", "en"))
	o1.State = Confirmed
	o1.Date = &tomorrow
	o1.Mode = Pickup
	o1.SlotID = "morning"
	o1.SlotStartMs, o1.SlotEndMs = start, end
	o1.TotalInr, o1.AdvanceInr = &tot, &adv
	o1.Contact = &Contact{Name: "Ananya", Phone: "+919800000101"}
	o1.Lines = []OrderLine{{ItemID: "chocolate-truffle-1kg", Qty: 2}}
	o1.Notes = "Happy Birthday Diya!"

	o2 := st.Register(NewDraft("+919800000102", "en"))
	o2.State = AwaitingAdvance
	o2.Date = &tomorrow
	o2.Mode = Pickup
	o2.SlotID = "morning"
	o2.SlotStartMs, o2.SlotEndMs = start, end
	o2.TotalInr, o2.AdvanceInr = &tot, &adv
	o2.Contact = &Contact{Name: "Vikram", Phone: "+919800000102"}
	o2.Lines = []OrderLine{{ItemID: "sourdough-loaf", Qty: 3}}

	// 4. Tick at 20:06 fires the scheduled digest ONCE.
	clock = zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 20, 6, tz)
	a.maybeSendBatchSheetDigest()
	if len(wa.Outbox()) != 1 {
		t.Fatalf("expected 1 scheduled digest message, got %d", len(wa.Outbox()))
	}
	msg := wa.Outbox()[0]
	if msg.To != s.Owner.Whatsapp || !strings.Contains(msg.Text, "Chocolate Truffle 1kg × 2") || !strings.Contains(msg.Text, "Happy Birthday Diya!") || !strings.Contains(msg.Text, "Pending advance (do not bake yet)") {
		t.Fatalf("unexpected digest text:\n%s", msg.Text)
	}
	if !st.HasBatchSheetSent("2026-12-10") {
		t.Fatalf("expected store to persist batchSheetSent for 2026-12-10")
	}

	// 5. Another beat at 20:10 does NOT fire again.
	clock = zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 20, 10, tz)
	a.maybeSendBatchSheetDigest()
	if len(wa.Outbox()) != 1 {
		t.Fatalf("expected still 1 digest after second tick, got %d", len(wa.Outbox()))
	}

	// 6. Simulate crash/restart: serialize Store -> ParseStore into a brand new Agent.
	ms, err := st.Members()
	if err != nil {
		t.Fatalf("Members: %v", err)
	}
	restartedStore, err := ParseStore(ms)
	if err != nil {
		t.Fatalf("ParseStore after restart: %v", err)
	}
	if !restartedStore.HasBatchSheetSent("2026-12-10") {
		t.Fatalf("batchSheetSent lost across restart")
	}
	if restartedStore.Order("o-1").Notes != "Happy Birthday Diya!" {
		t.Fatalf("order notes lost across restart: %q", restartedStore.Order("o-1").Notes)
	}

	a2, wa2 := newTestBatchAgent(t, s, restartedStore, &clock)
	clock = zone.ZonedToMs(LocalDate{Year: 2026, Month: 12, Day: 9}.Zone(), 20, 15, tz)
	a2.maybeSendBatchSheetDigest()
	if len(wa2.Outbox()) != 0 {
		t.Fatalf("scheduled digest fired twice across restart: got %d messages", len(wa2.Outbox()))
	}

	// 7. Manual owner WhatsApp commands ("tomorrow", "kal", "today", "aaj", "batch 2026-12-10") always work on demand!
	wa2.Receive(s.Owner.Whatsapp, "kal", messaging.ReceiveOptions{})
	if err := a2.OnMessage(messaging.InboundMessage{ID: "m-1", From: s.Owner.Whatsapp, Text: "kal", Timestamp: clock}); err != nil {
		t.Fatalf("owner command kal: %v", err)
	}
	if len(wa2.Outbox()) != 1 || !strings.Contains(wa2.Outbox()[0].Text, "o-1") {
		t.Fatalf("expected batch sheet reply to 'kal', got %+v", wa2.Outbox())
	}

	if err := a2.OnMessage(messaging.InboundMessage{ID: "m-2", From: s.Owner.Whatsapp, Text: "batch 2026-12-10", Timestamp: clock}); err != nil {
		t.Fatalf("owner command batch YYYY-MM-DD: %v", err)
	}
	if len(wa2.Outbox()) != 2 || !strings.Contains(wa2.Outbox()[1].Text, "2026-12-10") {
		t.Fatalf("expected batch sheet reply to 'batch 2026-12-10', got %+v", wa2.Outbox())
	}

	if err := a2.OnMessage(messaging.InboundMessage{ID: "m-3", From: s.Owner.Whatsapp, Text: "today", Timestamp: clock}); err != nil {
		t.Fatalf("owner command today: %v", err)
	}
	if len(wa2.Outbox()) != 3 || !strings.Contains(wa2.Outbox()[2].Text, "No confirmed or pending orders") {
		t.Fatalf("expected empty sheet for today, got %+v", wa2.Outbox())
	}
}
