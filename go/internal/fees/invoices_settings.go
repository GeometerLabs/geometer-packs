package fees

// Outstanding invoice follow-up settings (W1.1): optional `invoices` block on fees.Settings.
// Each open invoice becomes one Due under InvoiceBatch ("invoice"), reusing Fees' payment links,
// owner-marked UPI/NEFT/cash records, verified-payment stop, refunds through Guard, and accounting.

import (
	"fmt"
	"sort"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/bookings"
	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/runtime"
)

// InvoiceBatch is the synthetic batch id carried by every invoice Due in the Fees store.
const InvoiceBatch = "invoice"

const (
	InvoiceDefaultDueDays      = 15
	InvoiceDefaultReminderHour = 10
	InvoiceDefaultMaxReminders = 4
	InvoiceDefaultMaxAmountInr = 500_000
	InvoiceMaxSeedCount        = 500
)

// InvoiceSeed is one invoice provided in settings.json (or parsed from CSV).
type InvoiceSeed struct {
	InvoiceNo  string
	BuyerName  string
	BuyerPhone string
	AmountInr  int64
	DueDate    string // YYYY-MM-DD
	BillRef    string
	Language   string
}

// InvoicesSettings is the checked `invoices` block of settings.json.
type InvoicesSettings struct {
	CompanyName            string
	GSTIN                  string // display only; no tax calculation
	DefaultDueDays         int64
	ReminderScheduleDays   []int64 // sorted offsets relative to due date, e.g. [-3, 0, 5, 10]
	ReminderHour           int64
	MaxRemindersPerInvoice int64
	RequireBatchApproval   bool
	AllowBillAttachment    bool
	MaxInvoiceInr          int64
	DeliveryMode           string // "" (auto: manual when WhatsApp is absent, else whatsapp), "manual" (one-tap wa.me), or "whatsapp"
	Seed                   []InvoiceSeed
}

// readInvoices checks the optional `invoices` block of settings.json; returns nil when omitted.
func readInvoices(r *bookings.SettingsReader, in map[string]any, langs []string, owner, fallbackName string) *InvoicesSettings {
	v, given := in["invoices"]
	if !given {
		return nil
	}
	m, ok := isObj(v)
	if !ok {
		r.Add(`The invoices block ("invoices") must be an object like {"companyName": "...", "requireBatchApproval": true}.`)
		return nil
	}
	r.UnknownKeys(m, "/invoices", []string{
		"companyName", "gstin", "defaultDueDays", "reminderScheduleDays",
		"reminderHour", "maxRemindersPerInvoice", "requireBatchApproval",
		"allowBillAttachment", "maxInvoiceInr", "deliveryMode", "seed",
	}, "the invoices settings")

	out := &InvoicesSettings{
		CompanyName:            fallbackName,
		DefaultDueDays:         InvoiceDefaultDueDays,
		ReminderScheduleDays:   []int64{-3, 0, 5, 10},
		ReminderHour:           InvoiceDefaultReminderHour,
		MaxRemindersPerInvoice: InvoiceDefaultMaxReminders,
		RequireBatchApproval:   true,
		AllowBillAttachment:    false,
		MaxInvoiceInr:          InvoiceDefaultMaxAmountInr,
		Seed:                   []InvoiceSeed{},
	}

	if cn, has := m["companyName"]; has && cn != nil {
		s, isS := cn.(string)
		if !isS || language.TrimJS(s) == "" {
			r.Add(`The company name ("invoices.companyName") must be non-empty text.`)
		} else {
			out.CompanyName = language.TrimJS(s)
		}
	}
	if g, has := m["gstin"]; has && g != nil {
		s, isS := g.(string)
		if !isS {
			r.Add(`The GSTIN ("invoices.gstin") must be text (display only; no tax calculation is performed).`)
		} else {
			out.GSTIN = language.TrimJS(s)
		}
	}
	if dd, has := m["defaultDueDays"]; has && dd != nil {
		if n, ok := whole(r, dd, `default due days ("invoices.defaultDueDays")`, 0, 180, ""); ok {
			out.DefaultDueDays = n
		}
	}
	if rsd, has := m["reminderScheduleDays"]; has && rsd != nil {
		list, isL := rsd.([]any)
		good := isL && len(list) > 0 && len(list) <= 12
		seen := map[int64]bool{}
		var days []int64
		for _, item := range list {
			n, w := bookings.IsWhole(item)
			if !w || n < -30 || n > 120 || seen[n] {
				good = false
				break
			}
			seen[n] = true
			days = append(days, n)
		}
		if !good {
			r.Add(`Reminder schedule days ("invoices.reminderScheduleDays") must be a unique list of whole offsets from -30 to 120, for example [-3, 0, 5, 10].`)
		} else {
			sort.Slice(days, func(i, j int) bool { return days[i] < days[j] })
			out.ReminderScheduleDays = days
		}
	}
	if rh, has := m["reminderHour"]; has && rh != nil {
		if n, ok := whole(r, rh, `reminder hour ("invoices.reminderHour")`, 6, 21, ""); ok {
			out.ReminderHour = n
		}
	}
	if mr, has := m["maxRemindersPerInvoice"]; has && mr != nil {
		if n, ok := whole(r, mr, `max reminders per invoice ("invoices.maxRemindersPerInvoice")`, 1, 12, ""); ok {
			out.MaxRemindersPerInvoice = n
		}
	}
	if rba, has := m["requireBatchApproval"]; has && rba != nil {
		b, isB := rba.(bool)
		if !isB {
			r.Add(`"invoices.requireBatchApproval" must be true or false.`)
		} else {
			out.RequireBatchApproval = b
		}
	}
	if aba, has := m["allowBillAttachment"]; has && aba != nil {
		b, isB := aba.(bool)
		if !isB {
			r.Add(`"invoices.allowBillAttachment" must be true or false.`)
		} else {
			out.AllowBillAttachment = b
		}
	}
	if mi, has := m["maxInvoiceInr"]; has && mi != nil {
		if n, ok := whole(r, mi, `max invoice amount ("invoices.maxInvoiceInr")`, 1, 10_000_000, ""); ok {
			out.MaxInvoiceInr = n
		}
	}
	if sv, has := m["seed"]; has && sv != nil {
		list, isL := sv.([]any)
		if !isL || len(list) > InvoiceMaxSeedCount {
			r.Add(`Initial invoices ("invoices.seed") must be a list of at most %d objects.`, InvoiceMaxSeedCount)
		} else {
			seenNo := map[string]bool{}
			for i, raw := range list {
				obj, isO := isObj(raw)
				label := fmt.Sprintf("Invoice number %d", i+1)
				if !isO {
					r.Add(`%s in "invoices.seed" must be an object.`, label)
					continue
				}
				r.UnknownKeys(obj, fmt.Sprintf("/invoices/seed/%d", i), []string{"invoiceNo", "buyerName", "buyerPhone", "amountInr", "dueDate", "billRef", "language"}, label)
				invNo, _ := obj["invoiceNo"].(string)
				invNo = strings.TrimSpace(invNo)
				if invNo == "" || len(invNo) > 64 {
					r.Add(`%s needs a non-empty invoice number ("invoiceNo").`, label)
				} else if seenNo[strings.ToLower(invNo)] {
					r.Add(`Invoice number %q appears twice in "invoices.seed".`, invNo)
				} else {
					seenNo[strings.ToLower(invNo)] = true
				}
				bName, _ := obj["buyerName"].(string)
				bName = strings.TrimSpace(bName)
				if bName == "" || len(bName) > 80 {
					r.Add(`%s needs a buyer name ("buyerName").`, label)
				}
				bPhone, _ := obj["buyerPhone"].(string)
				if !phoneRe.MatchString(bPhone) {
					r.Add(`%s needs a valid WhatsApp number ("buyerPhone"), for example +919800000000.`, label)
				} else if bPhone == owner {
					r.Add(`%s: buyerPhone cannot be the owner's WhatsApp number.`, label)
				}
				amt, amtOK := bookings.IsWhole(obj["amountInr"])
				if !amtOK || amt < 1 || amt > out.MaxInvoiceInr {
					r.Add(`%s needs an amount ("amountInr") in whole rupees from 1 to %d.`, label, out.MaxInvoiceInr)
				}
				dueStr, _ := obj["dueDate"].(string)
				if _, _, _, ok := ParseJoined(dueStr); !ok {
					r.Add(`%s needs a valid due date ("dueDate") written as YYYY-MM-DD.`, label)
				}
				billRef, _ := obj["billRef"].(string)
				lang := ""
				if lv, hasL := obj["language"]; hasL && lv != nil {
					ls, _ := lv.(string)
					if !contains(runtime.LANGUAGES, ls) || !contains(langs, ls) {
						r.Add(`%s's language ("language") must be one of the shop's languages.`, label)
					} else {
						lang = ls
					}
				}
				if invNo != "" && bName != "" && phoneRe.MatchString(bPhone) && bPhone != owner && amtOK && amt >= 1 && amt <= out.MaxInvoiceInr {
					if _, _, _, ok := ParseJoined(dueStr); ok {
						out.Seed = append(out.Seed, InvoiceSeed{
							InvoiceNo:  invNo,
							BuyerName:  bName,
							BuyerPhone: bPhone,
							AmountInr:  amt,
							DueDate:    dueStr,
							BillRef:    strings.TrimSpace(billRef),
							Language:   lang,
						})
					}
				}
			}
		}
	}

	if dm, has := m["deliveryMode"]; has && dm != nil {
		s, isS := dm.(string)
		s = strings.ToLower(language.TrimJS(s))
		if !isS || (s != "manual" && s != "whatsapp") {
			r.Add(`Delivery mode ("invoices.deliveryMode") must be "manual" (one-tap WhatsApp send) or "whatsapp".`)
		} else {
			out.DeliveryMode = s
		}
	}
	if hasKey(in, "batches") || hasKey(in, "students") {
		r.Add(`An invoices desk ("invoices") has no batches or students: leave "batches" and "students" out.`)
	}
	if hasKey(in, "classes") {
		r.Add(`An invoices desk ("invoices") has no classes: leave "classes" out.`)
	}
	return out
}
