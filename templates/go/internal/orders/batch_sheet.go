package orders

// W1.3 — Bakery / kitchen production sheet (built into Orders).
//
// Pure, read-only daily production & pickup sheet projected directly from confirmed orders (no second ledger):
//   - Confirmed section: ONLY confirmed/deposit-paid orders (or active held orders when advance.mode == "none").
//   - Pending advance section: unpaid / unapproved orders for the target date, clearly separated ("do not bake yet").
//   - Cancelled, expired, completed, draft enquiry, and monthly-plan-period orders never appear.
//   - Custom notes / cake inscriptions / substitutions are copied verbatim from the order record (never LLM-paraphrased).
//   - Formats both structured JSON (for the owner page) and a phone-readable WhatsApp summary in en, hi, ml, kn (fallback en).
//   - Wired to owner WhatsApp commands ("tomorrow", "kal", "batch", "today", "aaj", "batch YYYY-MM-DD") and an optional
//     once-per-date evening digest (settings.BatchSheet.SendAtHour), persisted in the store & record across restarts.

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/guard"
	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/orders/words"
	"github.com/GeometerLabs/agents/go/internal/runtime"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

// Payment states shown on a batch sheet entry.
const (
	BatchPaymentPaidInFull    = "paid_in_full"
	BatchPaymentAdvancePaid   = "advance_paid"
	BatchPaymentPayAtPickup   = "pay_at_pickup"
	BatchPaymentUnpaidAdvance = "unpaid_advance"
	BatchPaymentAwaitingOwner = "awaiting_owner"
)

// BatchTotal is one aggregated (item, variant) count in the confirmed baking totals.
type BatchTotal struct {
	ItemID    string   `json:"itemId"`
	ItemName  string   `json:"itemName"`
	Variant   string   `json:"variant,omitempty"`
	TotalQty  int64    `json:"totalQty"`
	OrderRefs []string `json:"orderRefs"`
}

// BatchLine is one item line on a scheduled or pending order entry.
type BatchLine struct {
	ItemID   string `json:"itemId"`
	ItemName string `json:"itemName"`
	Variant  string `json:"variant,omitempty"`
	Qty      int64  `json:"qty"`
	Notes    string `json:"notes,omitempty"`
}

// BatchEntry is one order in the chronological pickup/delivery schedule or pending advance list.
type BatchEntry struct {
	OrderRef      string      `json:"orderRef"`
	State         string      `json:"state"`
	CustomerName  string      `json:"customerName"`
	CustomerPhone string      `json:"customerPhone,omitempty"`
	Mode          string      `json:"mode,omitempty"`
	SlotID        string      `json:"slotId,omitempty"`
	SlotLabel     string      `json:"slotLabel,omitempty"`
	SlotStartMs   int64       `json:"slotStartMs,omitempty"`
	SlotEndMs     int64       `json:"slotEndMs,omitempty"`
	Area          string      `json:"area,omitempty"`
	Address       string      `json:"address,omitempty"`
	Lines         []BatchLine `json:"lines"`
	Notes         []string    `json:"notes,omitempty"`
	TotalInr      int64       `json:"totalInr"`
	AdvanceInr    int64       `json:"advanceInr"`
	BalanceDueInr int64       `json:"balanceDueInr"`
	BalancePaid   bool        `json:"balancePaid"`
	PaymentState  string      `json:"paymentState"`
}

// BatchSheet is the deterministic production & pickup sheet for one fulfilment date.
type BatchSheet struct {
	ShopName            string       `json:"shopName,omitempty"`
	TargetDate          string       `json:"targetDate"`
	Timezone            string       `json:"timezone"`
	Language            string       `json:"language"`
	NoAdvance           bool         `json:"noAdvance,omitempty"`
	ConfirmedOrderCount int          `json:"confirmedOrderCount"`
	ConfirmedItemCount  int64        `json:"confirmedItemCount"`
	PendingOrderCount   int          `json:"pendingOrderCount"`
	ConfirmedTotalInr   int64        `json:"confirmedTotalInr"`
	ConfirmedAdvanceInr int64        `json:"confirmedAdvanceInr"`
	ConfirmedBalanceInr int64        `json:"confirmedBalanceInr"`
	Totals              []BatchTotal `json:"totals"`
	Schedule            []BatchEntry `json:"schedule"`
	Pending             []BatchEntry `json:"pending"`
}

// JSON returns the structured JSON representation of the batch sheet for owner page consumption.
func (b BatchSheet) JSON() json.RawMessage {
	return jsonOf(b)
}

// FormatWhatsApp renders the batch sheet as a crisp phone-readable WhatsApp summary in lang (en, hi, ml, kn; fallback en).
func (b BatchSheet) FormatWhatsApp(lang string) string {
	return FormatBatchSheet(b, lang)
}

type batchSheetOpts struct {
	settings *Settings
	lang     string
	nowMs    int64
}

// BatchSheetOption customizes BuildBatchSheet without changing its 3-argument call form.
type BatchSheetOption func(*batchSheetOpts)

// WithSettings provides menu names, slot clocks, shop name, and advance mode ("none" vs advance) to BuildBatchSheet.
func WithSettings(s *Settings) BatchSheetOption {
	return func(o *batchSheetOpts) { o.settings = s }
}

// WithLanguage sets the display language for menu item names on the batch sheet.
func WithLanguage(lang string) BatchSheetOption {
	return func(o *batchSheetOpts) { o.lang = lang }
}

// WithNowMs sets the reference timestamp used to check whether a hold has expired.
func WithNowMs(nowMs int64) BatchSheetOption {
	return func(o *batchSheetOpts) { o.nowMs = nowMs }
}

func normalizeBatchLang(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "en", "hi", "ml", "kn":
		return strings.ToLower(strings.TrimSpace(lang))
	default:
		return "en"
	}
}

// BuildBatchSheet projects a pure, deterministic production & pickup sheet for targetDate ("YYYY-MM-DD") in tz.
//
// Rules enforced:
//   - Only confirmed orders (or active held orders when settings.Advance.Mode == "none") appear in Totals and Schedule.
//   - Unpaid / unapproved advance orders appear ONLY in Pending ("do not bake yet").
//   - Cancelled, expired, completed, draft enquiry, and monthly-plan-period orders never appear.
//   - Custom notes / inscriptions / substitutions are copied verbatim from each order record.
func BuildBatchSheet(orders []*Order, targetDate string, tz string, opts ...BatchSheetOption) BatchSheet {
	var cfg batchSheetOpts
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if tz == "" {
		if cfg.settings != nil && cfg.settings.Timezone != "" {
			tz = cfg.settings.Timezone
		} else {
			tz = "Asia/Kolkata"
		}
	}
	lang := cfg.lang
	if lang == "" && cfg.settings != nil {
		lang = cfg.settings.Owner.Language
	}
	lang = normalizeBatchLang(lang)

	noAdvance := cfg.settings != nil && cfg.settings.NoAdvance()
	shopName := ""
	if cfg.settings != nil {
		shopName = cfg.settings.Name
	}

	sheet := BatchSheet{
		ShopName:   shopName,
		TargetDate: targetDate,
		Timezone:   tz,
		Language:   lang,
		NoAdvance:  noAdvance,
		Totals:     []BatchTotal{},
		Schedule:   []BatchEntry{},
		Pending:    []BatchEntry{},
	}

	if DateOfIso(targetDate) == nil {
		return sheet
	}

	type aggKey struct {
		itemID  string
		variant string
	}
	totalsMap := map[aggKey]*BatchTotal{}

	for _, o := range orders {
		if o == nil || o.Plan != nil {
			continue
		}
		if orderFulfilmentDate(o, tz) != targetDate {
			continue
		}
		bucket := classifyOrderForBatch(o, noAdvance, cfg.nowMs)
		if bucket == batchSkip {
			continue
		}

		entry := buildBatchEntry(o, targetDate, tz, lang, cfg.settings, noAdvance, bucket == batchConfirmed)
		if bucket == batchConfirmed {
			sheet.Schedule = append(sheet.Schedule, entry)
			sheet.ConfirmedOrderCount++
			sheet.ConfirmedTotalInr += entry.TotalInr
			sheet.ConfirmedAdvanceInr += entry.AdvanceInr
			sheet.ConfirmedBalanceInr += entry.BalanceDueInr
			for _, line := range entry.Lines {
				sheet.ConfirmedItemCount += line.Qty
				k := aggKey{itemID: line.ItemID, variant: line.Variant}
				t, ok := totalsMap[k]
				if !ok {
					t = &BatchTotal{
						ItemID:    line.ItemID,
						ItemName:  line.ItemName,
						Variant:   line.Variant,
						OrderRefs: []string{},
					}
					totalsMap[k] = t
				}
				t.TotalQty += line.Qty
				if o.ID != "" && !contains(t.OrderRefs, o.ID) {
					t.OrderRefs = append(t.OrderRefs, o.ID)
				}
			}
		} else {
			sheet.Pending = append(sheet.Pending, entry)
			sheet.PendingOrderCount++
		}
	}

	sortBatchEntries(sheet.Schedule)
	sortBatchEntries(sheet.Pending)

	for _, t := range totalsMap {
		sortOrderRefs(t.OrderRefs)
		sheet.Totals = append(sheet.Totals, *t)
	}
	sort.Slice(sheet.Totals, func(i, j int) bool {
		a, b := sheet.Totals[i], sheet.Totals[j]
		na, nb := strings.ToLower(a.ItemName), strings.ToLower(b.ItemName)
		if na != nb {
			return na < nb
		}
		va, vb := strings.ToLower(a.Variant), strings.ToLower(b.Variant)
		if va != vb {
			return va < vb
		}
		return a.ItemID < b.ItemID
	})

	return sheet
}

type batchBucket int

const (
	batchSkip batchBucket = iota
	batchConfirmed
	batchPending
)

func classifyOrderForBatch(o *Order, noAdvance bool, nowMs int64) batchBucket {
	switch o.State {
	case Cancelled, Expired, Completed, Enquiry:
		return batchSkip
	case Confirmed:
		return batchConfirmed
	case AwaitingAdvance, "held":
		holdActive := nowMs <= 0 || o.HoldExpiresAt == nil || *o.HoldExpiresAt > nowMs
		if noAdvance {
			if holdActive {
				return batchConfirmed
			}
			return batchSkip
		}
		if holdActive {
			return batchPending
		}
		return batchSkip
	case AwaitingOwner:
		return batchPending
	default:
		return batchSkip
	}
}

func orderFulfilmentDate(o *Order, tz string) string {
	if o.Date != nil {
		return KeyOf(*o.Date)
	}
	if o.SlotStartMs != nil {
		d := zone.LocalParts(*o.SlotStartMs, tz).Date
		return KeyOf(DateOf(d))
	}
	return ""
}

func buildBatchEntry(o *Order, targetDate, tz, lang string, s *Settings, noAdvance, confirmed bool) BatchEntry {
	lines := make([]BatchLine, 0, len(o.Lines))
	for _, l := range o.Lines {
		name := l.ItemID
		if s != nil {
			if it := s.ItemOf(l.ItemID); it != nil {
				name = ItemName(it, lang)
			}
		}
		lines = append(lines, BatchLine{
			ItemID:   l.ItemID,
			ItemName: name,
			Variant:  l.Variant,
			Qty:      l.Qty,
			Notes:    l.Notes,
		})
	}

	var startMs, endMs int64
	if o.SlotStartMs != nil {
		startMs = *o.SlotStartMs
	}
	if o.SlotEndMs != nil {
		endMs = *o.SlotEndMs
	}
	slotLabel := ""
	if startMs > 0 {
		sp := zone.LocalParts(startMs, tz)
		if endMs > 0 {
			ep := zone.LocalParts(endMs, tz)
			slotLabel = fmt.Sprintf("%02d:%02d–%02d:%02d", sp.Hour, sp.Minute, ep.Hour, ep.Minute)
		} else {
			slotLabel = fmt.Sprintf("%02d:%02d", sp.Hour, sp.Minute)
		}
	} else if s != nil && o.SlotID != "" {
		if found, ok := s.SlotOf(o.SlotID); ok {
			slotLabel = found.Slot.From + "–" + found.Slot.To
			if d := DateOfIso(targetDate); d != nil {
				startMs = s.at(found.Slot.From, d.Zone())
				endMs = s.at(found.Slot.To, d.Zone())
			}
		}
	}
	if slotLabel == "" && o.SlotID != "" {
		slotLabel = o.SlotID
	}

	mode := o.Mode
	if mode == "" && s != nil && o.SlotID != "" {
		if found, ok := s.SlotOf(o.SlotID); ok {
			mode = found.Mode
		}
	}

	var totalInr int64
	if o.TotalInr != nil {
		totalInr = *o.TotalInr
	} else if s != nil {
		totalInr = s.TotalOf(o.Lines)
	}

	var advanceInr int64
	if o.AdvanceInr != nil {
		advanceInr = *o.AdvanceInr
	} else if s != nil && totalInr > 0 {
		advanceInr = s.AdvanceFor(totalInr)
	}

	balPaid := o.balance() != nil && o.balance().Paid != nil
	var balanceDueInr int64
	var paymentState string

	if confirmed {
		if noAdvance {
			advanceInr = 0
			if balPaid {
				balanceDueInr = 0
				paymentState = BatchPaymentPaidInFull
			} else {
				balanceDueInr = totalInr
				paymentState = BatchPaymentPayAtPickup
			}
		} else {
			rem := max(int64(0), totalInr-advanceInr)
			if balPaid || rem == 0 {
				balanceDueInr = 0
				paymentState = BatchPaymentPaidInFull
			} else {
				balanceDueInr = rem
				paymentState = BatchPaymentAdvancePaid
			}
		}
	} else {
		balanceDueInr = totalInr
		if o.State == AwaitingOwner {
			paymentState = BatchPaymentAwaitingOwner
		} else {
			paymentState = BatchPaymentUnpaidAdvance
		}
	}

	custName, custPhone := batchCustomerIdentity(o)
	notes := extractVerbatimNotes(o)

	return BatchEntry{
		OrderRef:      o.ID,
		State:         o.State,
		CustomerName:  custName,
		CustomerPhone: custPhone,
		Mode:          mode,
		SlotID:        o.SlotID,
		SlotLabel:     slotLabel,
		SlotStartMs:   startMs,
		SlotEndMs:     endMs,
		Area:          o.Area,
		Address:       o.Address,
		Lines:         lines,
		Notes:         notes,
		TotalInr:      totalInr,
		AdvanceInr:    advanceInr,
		BalanceDueInr: balanceDueInr,
		BalancePaid:   balPaid,
		PaymentState:  paymentState,
	}
}

func batchCustomerIdentity(o *Order) (name, phone string) {
	if o.Contact != nil {
		name = o.Contact.Name
		phone = o.Contact.Phone
	}
	if name == "" {
		if raw := o.ExtraOf("customerName"); raw != nil {
			var s string
			if json.Unmarshal(raw, &s) == nil && s != "" {
				name = s
			}
		}
	}
	if phone == "" && !runtime.IsChatConversation(o.Customer) {
		phone = o.Customer
	}
	if name == "" {
		if phone != "" {
			name = phone
		} else {
			name = o.Customer
		}
	}
	return name, phone
}

// extractVerbatimNotes collects custom notes, cake inscriptions, and substitutions verbatim from the order record.
// Never alters, summarizes, or paraphrases customer text.
func extractVerbatimNotes(o *Order) []string {
	var out []string
	add := func(s string) {
		if s == "" || contains(out, s) {
			return
		}
		out = append(out, s)
	}
	add(o.Notes)
	for _, key := range []string{"note", "customNotes", "inscription", "substitutions"} {
		if raw := o.ExtraOf(key); raw != nil {
			var s string
			if json.Unmarshal(raw, &s) == nil {
				add(s)
				continue
			}
			var list []string
			if json.Unmarshal(raw, &list) == nil {
				for _, item := range list {
					add(item)
				}
			}
		}
	}
	for _, l := range o.Lines {
		add(l.Notes)
	}
	return out
}

func orderRefNum(ref string) (int64, bool) {
	if !strings.HasPrefix(ref, "o-") {
		return 0, false
	}
	n, err := strconv.ParseInt(ref[2:], 10, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func compareOrderRefs(a, b string) bool {
	na, aOK := orderRefNum(a)
	nb, bOK := orderRefNum(b)
	if aOK && bOK {
		return na < nb
	}
	return a < b
}

func sortOrderRefs(refs []string) {
	sort.Slice(refs, func(i, j int) bool { return compareOrderRefs(refs[i], refs[j]) })
}

func sortBatchEntries(entries []BatchEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		aTimed, bTimed := a.SlotStartMs > 0, b.SlotStartMs > 0
		if aTimed != bTimed {
			return aTimed
		}
		if a.SlotStartMs != b.SlotStartMs {
			return a.SlotStartMs < b.SlotStartMs
		}
		if a.SlotEndMs != b.SlotEndMs {
			return a.SlotEndMs < b.SlotEndMs
		}
		if a.SlotID != b.SlotID {
			return a.SlotID < b.SlotID
		}
		return compareOrderRefs(a.OrderRef, b.OrderRef)
	})
}

// ---- Phone-readable WhatsApp formatting (en, hi, ml, kn; fallback en) --------------------------------------------------

type batchWords struct {
	title           string
	confirmedTotals string
	schedule        string
	pendingHeader   string
	noOrders        string
	noConfirmed     string
	pickup          string
	delivery        string
	noteLabel       string
	paidInFull      string
	advancePaid     string
	balance         string
	payAtPickup     string
	awaitingAdvance string
	awaitingOwner   string
	orderOne        string
	orderMany       string
	itemOne         string
	itemMany        string
}

var batchWordsByLang = map[string]batchWords{
	"en": {
		title:           "Production Sheet",
		confirmedTotals: "Confirmed baking totals",
		schedule:        "Pickup & delivery schedule",
		pendingHeader:   "Pending advance (do not bake yet)",
		noOrders:        "No confirmed or pending orders for this date.",
		noConfirmed:     "No confirmed orders to bake yet.",
		pickup:          "Pickup",
		delivery:        "Delivery",
		noteLabel:       "Note",
		paidInFull:      "Paid in full",
		advancePaid:     "Advance paid",
		balance:         "Balance",
		payAtPickup:     "Pay at pickup",
		awaitingAdvance: "awaiting advance",
		awaitingOwner:   "awaiting approval",
		orderOne:        "order",
		orderMany:       "orders",
		itemOne:         "item",
		itemMany:        "items",
	},
	"hi": {
		title:           "प्रोडक्शन शीट",
		confirmedTotals: "पक्के ऑर्डर — कुल बेकिंग",
		schedule:        "पिकअप और डिलीवरी समय",
		pendingHeader:   "एडवांस बाकी (अभी बेक न करें)",
		noOrders:        "इस तारीख के लिए कोई पक्का या बाकी ऑर्डर नहीं है।",
		noConfirmed:     "बेक करने के लिए अभी कोई पक्का ऑर्डर नहीं है।",
		pickup:          "पिकअप",
		delivery:        "डिलीवरी",
		noteLabel:       "नोट",
		paidInFull:      "पूरा भुगतान हो गया",
		advancePaid:     "एडवांस मिला",
		balance:         "बाकी",
		payAtPickup:     "पिकअप पर भुगतान",
		awaitingAdvance: "एडवांस बाकी",
		awaitingOwner:   "मंजूरी बाकी",
		orderOne:        "ऑर्डर",
		orderMany:       "ऑर्डर",
		itemOne:         "आइटम",
		itemMany:        "आइटम",
	},
	"ml": {
		title:           "പ്രൊഡക്ഷൻ ഷീറ്റ്",
		confirmedTotals: "ഉറപ്പിച്ച ഓർഡറുകൾ — ആകെ ബേക്കിംഗ്",
		schedule:        "പിക്കപ്പ് & ഡെലിവറി സമയം",
		pendingHeader:   "അഡ്വാൻസ് ബാക്കി (ഇപ്പോൾ ബേക്ക് ചെയ്യരുത്)",
		noOrders:        "ഈ തീയതിയിൽ ഉറപ്പിച്ചതോ ബാക്കിയുള്ളതോ ആയ ഓർഡറുകൾ ഇല്ല.",
		noConfirmed:     "ബേക്ക് ചെയ്യാൻ ഉറപ്പിച്ച ഓർഡറുകൾ ഇതുവരെ ഇല്ല.",
		pickup:          "പിക്കപ്പ്",
		delivery:        "ഡെലിവറി",
		noteLabel:       "കുറിപ്പ്",
		paidInFull:      "മുഴുവൻ തുകയും അടച്ചു",
		advancePaid:     "അഡ്വാൻസ് അടച്ചു",
		balance:         "ബാക്കി",
		payAtPickup:     "പിക്കപ്പിൽ അടയ്ക്കുക",
		awaitingAdvance: "അഡ്വാൻസ് കാത്തിരിക്കുന്നു",
		awaitingOwner:   "അനുമതി കാത്തിരിക്കുന്നു",
		orderOne:        "ഓർഡർ",
		orderMany:       "ഓർഡറുകൾ",
		itemOne:         "ഇനം",
		itemMany:        "ഇനങ്ങൾ",
	},
	"kn": {
		title:           "ಪ್ರೊಡಕ್ಷನ್ ಶೀಟ್",
		confirmedTotals: "ದೃಢಪಟ್ಟ ಆರ್ಡರ್‌ಗಳು — ಒಟ್ಟು ಬೇಕಿಂಗ್",
		schedule:        "ಪಿಕಪ್ ಮತ್ತು ಡೆಲಿವರಿ ವೇಳಾಪಟ್ಟಿ",
		pendingHeader:   "ಅಡ್ವಾನ್ಸ್ ಬಾಕಿ (ಈಗಲೇ ಬೇಕ್ ಮಾಡಬೇಡಿ)",
		noOrders:        "ಈ ದಿನಾಂಕಕ್ಕೆ ಯಾವುದೇ ದೃಢಪಟ್ಟ ಅಥವಾ ಬಾಕಿ ಆರ್ಡರ್‌ಗಳಿಲ್ಲ.",
		noConfirmed:     "ಬೇಕ್ ಮಾಡಲು ಇನ್ನೂ ಯಾವುದೇ ದೃಢಪಟ್ಟ ಆರ್ಡರ್‌ಗಳಿಲ್ಲ.",
		pickup:          "ಪಿಕಪ್",
		delivery:        "ಡೆಲಿವರಿ",
		noteLabel:       "ಸೂಚನೆ",
		paidInFull:      "ಪೂರ್ತಿ ಪಾವತಿಯಾಗಿದೆ",
		advancePaid:     "ಅಡ್ವಾನ್ಸ್ ಪಾವತಿ",
		balance:         "ಬಾಕಿ",
		payAtPickup:     "ಪಿಕಪ್ ಸಮಯದಲ್ಲಿ ಪಾವತಿ",
		awaitingAdvance: "ಅಡ್ವಾನ್ಸ್ ಬಾಕಿ",
		awaitingOwner:   "ಅನುಮೋದನೆ ಬಾಕಿ",
		orderOne:        "ಆರ್ಡರ್",
		orderMany:       "ಆರ್ಡರ್‌ಗಳು",
		itemOne:         "ಐಟಂ",
		itemMany:        "ಐಟಂಗಳು",
	},
}

func formatItemWithVariant(name, variant string) string {
	if variant == "" {
		return name
	}
	if strings.Contains(strings.ToLower(name), strings.ToLower(variant)) {
		return name
	}
	return name + " (" + variant + ")"
}

func pluralWord(n int64, one, many string) string {
	if n == 1 {
		return strconv.FormatInt(n, 10) + " " + one
	}
	return strconv.FormatInt(n, 10) + " " + many
}

func formatBatchDate(targetDate, lang string) string {
	if d := DateOfIso(targetDate); d != nil {
		return language.Formats(lang).Date(d.Year, d.Month, d.Day) + " (" + targetDate + ")"
	}
	return targetDate
}

func formatPaymentState(e BatchEntry, w batchWords) string {
	switch e.PaymentState {
	case BatchPaymentPaidInFull:
		if e.TotalInr > 0 {
			return w.paidInFull + " (" + language.FormatInrWhole(e.TotalInr) + ")"
		}
		return w.paidInFull
	case BatchPaymentAdvancePaid:
		return w.advancePaid + " " + language.FormatInrWhole(e.AdvanceInr) + " · " + w.balance + " " + language.FormatInrWhole(e.BalanceDueInr)
	case BatchPaymentPayAtPickup:
		if e.TotalInr > 0 {
			return w.payAtPickup + " (" + language.FormatInrWhole(e.TotalInr) + ")"
		}
		return w.payAtPickup
	case BatchPaymentAwaitingOwner:
		if e.TotalInr > 0 {
			return w.awaitingOwner + " (" + language.FormatInrWhole(e.TotalInr) + ")"
		}
		return w.awaitingOwner
	default:
		if e.AdvanceInr > 0 {
			return w.awaitingAdvance + " " + language.FormatInrWhole(e.AdvanceInr)
		}
		return w.awaitingAdvance
	}
}

func formatBatchLinesCompact(lines []BatchLine) string {
	parts := make([]string, len(lines))
	for i, l := range lines {
		parts[i] = strconv.FormatInt(l.Qty, 10) + " × " + formatItemWithVariant(l.ItemName, l.Variant)
	}
	return strings.Join(parts, ", ")
}

// FormatBatchSheet renders a crisp, phone-readable WhatsApp production sheet in en, hi, ml, or kn (falling back to en).
func FormatBatchSheet(sheet BatchSheet, lang string) string {
	l := normalizeBatchLang(lang)
	w := batchWordsByLang[l]

	var b strings.Builder
	b.WriteString(w.title)
	b.WriteString(" — ")
	b.WriteString(formatBatchDate(sheet.TargetDate, l))
	if sheet.ShopName != "" {
		b.WriteByte('\n')
		b.WriteString(sheet.ShopName)
	}

	if sheet.ConfirmedOrderCount == 0 && sheet.PendingOrderCount == 0 {
		b.WriteString("\n\n")
		b.WriteString(w.noOrders)
		return b.String()
	}

	if sheet.ConfirmedOrderCount == 0 {
		b.WriteString("\n\n")
		b.WriteString(w.noConfirmed)
	} else {
		b.WriteString("\n\n*")
		b.WriteString(w.confirmedTotals)
		b.WriteString(" (")
		b.WriteString(pluralWord(int64(sheet.ConfirmedOrderCount), w.orderOne, w.orderMany))
		b.WriteString(" · ")
		b.WriteString(pluralWord(sheet.ConfirmedItemCount, w.itemOne, w.itemMany))
		b.WriteString(")*")
		for _, t := range sheet.Totals {
			b.WriteString("\n• ")
			b.WriteString(formatItemWithVariant(t.ItemName, t.Variant))
			b.WriteString(" × ")
			b.WriteString(strconv.FormatInt(t.TotalQty, 10))
		}

		b.WriteString("\n\n*")
		b.WriteString(w.schedule)
		b.WriteString("*")
		for i, e := range sheet.Schedule {
			b.WriteString("\n")
			b.WriteString(strconv.Itoa(i + 1))
			b.WriteString(". ")
			var head []string
			if e.SlotLabel != "" {
				head = append(head, e.SlotLabel)
			}
			if e.Mode == Delivery {
				if e.Area != "" {
					head = append(head, w.delivery+" ("+e.Area+")")
				} else {
					head = append(head, w.delivery)
				}
			} else if e.Mode == Pickup {
				head = append(head, w.pickup)
			}
			if e.OrderRef != "" {
				head = append(head, e.OrderRef)
			}
			if e.CustomerName != "" {
				head = append(head, e.CustomerName)
			}
			b.WriteString(strings.Join(head, " · "))

			if len(e.Lines) > 0 {
				b.WriteString("\n   ")
				b.WriteString(formatBatchLinesCompact(e.Lines))
			}
			for _, note := range e.Notes {
				b.WriteString("\n   ")
				b.WriteString(w.noteLabel)
				b.WriteString(": ")
				b.WriteString(note)
			}
			b.WriteString("\n   ")
			b.WriteString(formatPaymentState(e, w))
		}
	}

	if sheet.PendingOrderCount > 0 {
		b.WriteString("\n\n*")
		b.WriteString(w.pendingHeader)
		b.WriteString(" — ")
		b.WriteString(pluralWord(int64(sheet.PendingOrderCount), w.orderOne, w.orderMany))
		b.WriteString("*")
		for _, e := range sheet.Pending {
			b.WriteString("\n• ")
			var head []string
			if e.SlotLabel != "" {
				head = append(head, e.SlotLabel)
			}
			if e.OrderRef != "" {
				head = append(head, e.OrderRef)
			}
			if e.CustomerName != "" {
				head = append(head, e.CustomerName)
			}
			b.WriteString(strings.Join(head, " · "))
			if len(e.Lines) > 0 {
				b.WriteString(" — ")
				b.WriteString(formatBatchLinesCompact(e.Lines))
			}
			b.WriteString(" (")
			b.WriteString(formatPaymentState(e, w))
			b.WriteString(")")
		}
	}

	return b.String()
}

// ---- Owner WhatsApp command parsing ------------------------------------------------------------------------------------

var batchDateCmd = regexp.MustCompile(`(?i)^` + sp + `*batch` + sp + `+(\d{4}-\d{2}-\d{2})` + sp + `*$`)

// ParseBatchSheetCommand parses owner WhatsApp commands:
//   - "tomorrow", "kal", "batch" (and localized कल / നാളെ / ನಾಳೆ) -> tomorrow's date in tz
//   - "today", "aaj" (and localized आज / ഇന്ന് / ಇಂದು) -> today's date in tz
//   - "batch YYYY-MM-DD" -> that exact ISO date (if valid calendar date)
func ParseBatchSheetCommand(text string, nowMs int64, tz string) (string, bool) {
	if tz == "" {
		tz = "Asia/Kolkata"
	}
	trimmed := language.TrimJS(text)
	if trimmed == "" {
		return "", false
	}
	if m := batchDateCmd.FindStringSubmatch(trimmed); m != nil {
		if DateOfIso(m[1]) == nil {
			return "", false
		}
		return m[1], true
	}
	today := zone.LocalParts(nowMs, tz).Date
	switch strings.ToLower(trimmed) {
	case "tomorrow", "kal", "batch", "कल", "നാളെ", "ನಾಳೆ":
		return KeyOf(DateOf(zone.AddDays(today, 1))), true
	case "today", "aaj", "आज", "ഇന്ന്", "ಇಂದು":
		return KeyOf(DateOf(today)), true
	default:
		return "", false
	}
}

// ---- Store persistence helpers for at-most-once evening digest ---------------------------------------------------------

// HasBatchSheetSent reports whether the scheduled evening production sheet digest has already been sent for targetDate.
func (s *Store) HasBatchSheetSent(targetDate string) bool {
	return contains(s.BatchSheetSent, targetDate)
}

// MarkBatchSheetSent records targetDate as sent (deduplicated, bounded to recent 90 dates).
func (s *Store) MarkBatchSheetSent(targetDate string) {
	if targetDate == "" || contains(s.BatchSheetSent, targetDate) {
		return
	}
	s.BatchSheetSent = append(s.BatchSheetSent, targetDate)
	if len(s.BatchSheetSent) > 90 {
		s.BatchSheetSent = s.BatchSheetSent[len(s.BatchSheetSent)-90:]
	}
}

// ---- Agent integration (owner WhatsApp command + scheduled evening digest) ---------------------------------------------

func (a *Agent) onOwnerBatchSheet(targetDate string) error {
	a.sendOwnerBatchSheet(targetDate, "command")
	return nil
}

func (a *Agent) batchSheetDigestSentInRecord(targetDate string) bool {
	if a.c == nil || a.c.Rec == nil {
		return false
	}
	for _, e := range a.c.Rec.Entries() {
		if e.Action == "batch_sheet_digest" && e.Outcome == "confirmed" && e.Refs["date"] == targetDate {
			return true
		}
	}
	return false
}

// maybeSendBatchSheetDigest fires the optional scheduled evening production sheet digest at or after
// settings.BatchSheet.SendAtHour for tomorrow's orders, at most once per target date even across restarts,
// and skips if there are 0 orders for tomorrow.
func (a *Agent) maybeSendBatchSheetDigest() {
	bs := a.settings.BatchSheet
	if bs == nil || !bs.Enabled {
		return
	}
	if a.c != nil && a.c.Licence() == "stopped" {
		return
	}
	now := a.now()
	lp := zone.LocalParts(now, a.settings.Timezone)
	if int64(lp.Hour) < bs.SendAtHour {
		return
	}
	targetDate := KeyOf(DateOf(zone.AddDays(lp.Date, 1)))
	if a.store.HasBatchSheetSent(targetDate) || a.batchSheetDigestSentInRecord(targetDate) {
		a.store.MarkBatchSheetSent(targetDate)
		return
	}
	lang := normalizeBatchLang(a.settings.Owner.Language)
	sheet := BuildBatchSheet(a.store.Orders, targetDate, a.settings.Timezone, WithSettings(a.settings), WithLanguage(lang), WithNowMs(now))
	if sheet.ConfirmedOrderCount == 0 && sheet.PendingOrderCount == 0 {
		return
	}
	if a.sendOwnerBatchSheet(targetDate, "scheduled") {
		a.store.MarkBatchSheetSent(targetDate)
	}
}

func (a *Agent) sendOwnerBatchSheet(targetDate, trigger string) bool {
	if a.c != nil && a.c.Licence() == "stopped" {
		return false
	}
	lang := normalizeBatchLang(a.settings.Owner.Language)
	now := a.now()
	sheet := BuildBatchSheet(a.store.Orders, targetDate, a.settings.Timezone, WithSettings(a.settings), WithLanguage(lang), WithNowMs(now))
	text := FormatBatchSheet(sheet, lang)
	owner := a.owner()
	if owner == "" || a.msg == nil {
		return false
	}

	var sent *messaging.OutboundMessage
	via := "text"
	var sendErr error
	if open, oerr := a.msg.IsWindowOpen(a.ctx, owner); oerr == nil && open {
		if m, err := a.msg.SendText(a.ctx, owner, text); err == nil {
			sent = &m
		} else {
			var w *guard.WindowClosedError
			if !errors.As(err, &w) {
				sendErr = err
			}
		}
	}
	if sent == nil && sendErr == nil {
		via = "template"
		tm := messaging.TemplateMessage{
			Name:       words.WordsFor("en").Generic.Owner,
			Language:   lang,
			Text:       text,
			Parameters: []string{text},
		}
		if m, err := a.msg.SendTemplate(a.ctx, owner, tm); err == nil {
			sent = &m
		} else {
			sendErr = err
		}
	}

	action := "batch_sheet"
	if trigger == "scheduled" {
		action = "batch_sheet_digest"
	}
	outcome := "confirmed"
	notes := "production sheet sent to owner for " + targetDate
	refs := map[string]string{
		"date":      targetDate,
		"trigger":   trigger,
		"via":       via,
		"confirmed": strconv.Itoa(sheet.ConfirmedOrderCount),
		"pending":   strconv.Itoa(sheet.PendingOrderCount),
	}
	if sent != nil && sent.ID != "" {
		refs["messageId"] = sent.ID
	}
	if sendErr != nil || sent == nil {
		outcome = "failed"
		notes = "production sheet could not be sent to owner for " + targetDate
		if sendErr != nil {
			notes += ": " + sendErr.Error()
		}
	}
	if a.c != nil && a.c.Rec != nil {
		a.log(nil, owner, action, outcome, map[string]any{
			"date":      targetDate,
			"trigger":   trigger,
			"confirmed": sheet.ConfirmedOrderCount,
			"pending":   sheet.PendingOrderCount,
		}, logMore{refs: refs, notes: notes, language: lang})
	}
	return outcome == "confirmed"
}
