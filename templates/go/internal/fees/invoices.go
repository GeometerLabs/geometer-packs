package fees

// W1.1 Outstanding invoice follow-up on top of the Fees runtime.
//
// Hard invariants enforced outside any LLM:
//  1. Zero reminders after payment (verified gateway or owner mark; live balance checked right before send).
//  2. Zero reminders on disputed or STOP accounts (invoiceGate hard-blocks).
//  3. No unapproved batch send when requireBatchApproval is true: reminders only leave after explicit
//     owner approval bound to that exact batch ID and invoice list.
//  4. Payment truth: buyer text ("I paid") or screenshot NEVER marks an invoice paid.
//  5. Confidentiality: overdue list is visible only to the owner.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/accounting"
	"github.com/GeometerLabs/agents/go/internal/bookings"
	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/payments"
	"github.com/GeometerLabs/agents/go/internal/zone"
)

const (
	invMetaReminder    = "invoice_reminder"
	invMetaOwnerNotice = "invoice_owner_notice"
	invMetaBuyerNotice = "invoice_buyer_notice"
)

var (
	invApproveRe = regexp.MustCompile(`(?i)^\s*approve\s+(batch-\d+)\s*$`)
	invDisputeRe = regexp.MustCompile(`(?i)^\s*dispute\s+(inv-\d+)(?:\s+(.+))?\s*$`)
	invClearRe   = regexp.MustCompile(`(?i)^\s*clear\s+(inv-\d+)\s*$`)
	invPaidRe    = regexp.MustCompile(`(?i)^\s*paid\s+(inv-\d+)(?:\s+(\d+))?(?:\s+([a-z0-9_-]+))?\s*$`)
	invRefundRe  = regexp.MustCompile(`(?i)^\s*refund\s+(inv-\d+)(?:\s+(\d+))?\s*$`)
	invAddRe     = regexp.MustCompile(`(?i)^\s*add\s+(.+?)\s+(\+\d{10,15})\s+([A-Za-z0-9/_-]+)\s+(\d+)\s+due\s+(\d{4}-\d{2}-\d{2})(?:\s+ref\s+(\S+))?\s*$`)
)

func (a *Agent) invoices() bool { return a.settings.Invoices != nil }

func isInvoice(d *Due) bool { return d != nil && d.BatchID == InvoiceBatch }

func (a *Agent) invState() *InvoicesState { return a.store.invoicesOf(true) }

// invoicesOpen seeds any invoices listed in settings.invoices.seed once (idempotent by invoiceNo).
func (a *Agent) invoicesOpen() {
	if !a.invoices() || !a.takesNewWork() {
		return
	}
	st := a.invState()
	for _, seed := range a.settings.Invoices.Seed {
		if st.byInvoiceNo(seed.InvoiceNo) != nil {
			continue
		}
		a.createInvoice(seed, "settings")
	}
}

func (a *Agent) createInvoice(seed InvoiceSeed, source string) *InvoiceRecord {
	st := a.invState()
	if existing := st.byInvoiceNo(seed.InvoiceNo); existing != nil {
		return existing
	}
	y, m, dDay, ok := ParseJoined(seed.DueDate)
	if !ok {
		t := zone.LocalParts(a.now(), a.settings.Timezone)
		dd := zone.AddDays(t.Date, int(a.settings.Invoices.DefaultDueDays))
		y, m, dDay = dd.Year, dd.Month, dd.Day
		seed.DueDate = fmt.Sprintf("%04d-%02d-%02d", y, m, dDay)
	}
	ld := LocalDate{Year: y, Month: m, Day: dDay}
	dueMs := dueMsOf(a.settings, ld)
	lang := seed.Language
	if lang == "" {
		lang = a.languageOf(seed.BuyerPhone, nil)
	} else {
		a.store.Customer(seed.BuyerPhone).Language = lang
	}
	due := a.store.Register(&Due{
		StudentName: seed.BuyerName,
		BatchID:     InvoiceBatch,
		Customer:    seed.BuyerPhone,
		Language:    lang,
		Month:       monthKey(y, m),
		DueDate:     ld,
		DueMs:       dueMs,
		FeeInr:      seed.AmountInr,
		State:       Open,
		Links:       []LinkRecord{},
		Payments:    []CountedPayment{},
		Reminders:   []bookings.Reminder{},
	})
	rec := &InvoiceRecord{
		InvoiceID:  st.nextInvoiceID(),
		InvoiceNo:  seed.InvoiceNo,
		BuyerName:  seed.BuyerName,
		BuyerPhone: seed.BuyerPhone,
		Language:   lang,
		AmountInr:  seed.AmountInr,
		DueDate:    seed.DueDate,
		BillFileID: seed.BillRef,
		Status:     InvoiceOpen,
		DueRef:     due.ID,
	}
	st.Invoices = append(st.Invoices, rec)
	a.post(moneyEvent("fee_charged", due.ID, seed.AmountInr*100), func(m map[string]string) {
		a.log(due, seed.BuyerPhone, "invoice_add", "confirmed", map[string]any{
			"invoiceId": rec.InvoiceID, "invoiceNo": rec.InvoiceNo, "amountInr": rec.AmountInr, "dueDate": rec.DueDate, "source": source,
		}, logMore{
			refs:  merge(map[string]string{"invoiceId": rec.InvoiceID, "invoiceNo": rec.InvoiceNo, "source": source, "amountPaise": itoa(rec.AmountInr * 100)}, m),
			notes: fmt.Sprintf("invoice %s (%s) for %s recorded (%s, due %s)", rec.InvoiceID, rec.InvoiceNo, rec.BuyerName, language.FormatInr(float64(rec.AmountInr)), rec.DueDate),
		})
	})
	return rec
}

// syncInvoiceFromDue keeps InvoiceRecord.Status synchronized when the underlying Fees Due settles via gateway payment.
func (a *Agent) syncInvoiceFromDue(d *Due) {
	if !a.invoices() || d == nil || !isInvoice(d) {
		return
	}
	inv := a.store.invoicesOf(false).byDueRef(d.ID)
	if inv == nil {
		return
	}
	if d.State == Paid && inv.Status != InvoicePaidVerified && inv.Status != InvoicePaidOwnerMarked {
		inv.Status = InvoicePaidVerified
		inv.PromisedDate = ""
		inv.PromisedNote = ""
		a.log(d, inv.BuyerPhone, "invoice_paid", "confirmed", map[string]any{"invoiceId": inv.InvoiceID, "via": "verified_gateway"}, logMore{
			refs:  map[string]string{"invoiceId": inv.InvoiceID, "invoiceNo": inv.InvoiceNo, "via": "verified_gateway"},
			notes: "verified gateway payment settled invoice; future reminders permanently stopped",
		})
	}
}

// invoiceGate is the hard outbound message gate for W1.1.
func (a *Agent) invoiceGate(sa *messaging.SayArgs) *Decision {
	if !a.invoices() || sa.To != "customer" {
		return nil
	}
	x := extraOf(sa).o
	if a.store.Customer(sa.Phone).OptedOut {
		d := block("invoice-opt-out", "Buyer opted out with STOP: no further messages may be sent.")
		return &d
	}
	if x.invID == "" {
		return nil
	}
	inv := a.store.invoicesOf(false).byID(x.invID)
	if inv == nil {
		d := block("invoice-missing", "Invoice record does not exist.")
		return &d
	}
	isDisputeAck := contains(sa.Templates, "inv_dispute_ack")
	if inv.Status == InvoiceDisputed && !isDisputeAck {
		d := block("invoice-disputed", "Invoice is disputed: all reminders and payment nudges are blocked until the owner clears the dispute.")
		return &d
	}
	if sa.Reminder {
		if inv.Status != InvoiceOpen {
			d := block("invoice-not-open", "Invoice is not open ("+inv.Status+"): reminder blocked.")
			return &d
		}
		due := a.store.Due(inv.DueRef)
		if due == nil || due.State != Open || balancePaise(due) <= 0 {
			d := block("invoice-already-paid", "Invoice balance is zero in the payment record: reminder blocked.")
			return &d
		}
		if inv.RemindersSent >= a.settings.Invoices.MaxRemindersPerInvoice {
			d := block("invoice-reminder-cap", "Invoice reached maxRemindersPerInvoice.")
			return &d
		}
		if a.settings.Invoices.RequireBatchApproval {
			batch := a.store.invoicesOf(false).batchByID(x.invBatchID)
			if batch == nil || (batch.Status != BatchApproved && batch.Status != BatchCompleted) || !batch.containsInvoice(inv.InvoiceID) {
				d := block("invoice-batch-approval-required", "Invoice reminder requires an explicit owner approval bound to this exact batch ID and invoice list.")
				return &d
			}
		}
	}
	return nil
}

// invoicesTick handles scheduled daily batch preparation at ReminderHour and crash-safe resume of approved batches.
func (a *Agent) invoicesTick() {
	if !a.invoices() {
		return
	}
	a.invoicesOpen()
	if !a.takesNewWork() {
		return
	}
	st := a.invState()
	// 1. Resume any approved batch that did not finish dispatching before a crash/restart.
	for _, b := range st.Batches {
		if b.Status == BatchApproved {
			a.dispatchInvoiceBatch(b)
		}
	}
	// 2. Check if we are at or past ReminderHour today and should prepare today's approval batch.
	now := a.now()
	loc := zone.LocalParts(now, a.settings.Timezone)
	if int64(loc.Hour) < a.settings.Invoices.ReminderHour {
		return
	}
	todayStr := fmt.Sprintf("%04d-%02d-%02d", loc.Year, loc.Month, loc.Day)
	// Avoid duplicating a batch for today if one already exists with the same pending/completed date.
	for _, b := range st.Batches {
		if b.Date == todayStr && (b.Status == BatchPending || b.Status == BatchApproved || b.Status == BatchCompleted) {
			return
		}
	}
	a.prepareInvoiceBatch(todayStr, false)
}

func (a *Agent) eligibleInvoicesForDate(today zone.Date, includeAllOpen bool) []*InvoiceRecord {
	st := a.invState()
	todayStr := fmt.Sprintf("%04d-%02d-%02d", today.Year, today.Month, today.Day)
	todayMs := zone.ZonedToMs(today, 0, 0, a.settings.Timezone)
	var out []*InvoiceRecord
	for _, inv := range st.Invoices {
		if inv.Status != InvoiceOpen {
			continue
		}
		if a.store.Customer(inv.BuyerPhone).OptedOut {
			continue
		}
		if inv.RemindersSent >= a.settings.Invoices.MaxRemindersPerInvoice {
			continue
		}
		if contains(inv.SentDates, todayStr) {
			continue
		}
		due := a.store.Due(inv.DueRef)
		if due == nil || due.State != Open || balancePaise(due) <= 0 {
			continue
		}
		if inv.PromisedDate != "" {
			if todayStr < inv.PromisedDate {
				continue
			}
			out = append(out, inv)
			continue
		}
		if includeAllOpen {
			out = append(out, inv)
			continue
		}
		diffDays := (todayMs - due.DueMs) / day
		for _, sched := range a.settings.Invoices.ReminderScheduleDays {
			if diffDays == sched {
				out = append(out, inv)
				break
			}
		}
	}
	return out
}

func (a *Agent) prepareInvoiceBatch(todayStr string, forceAllOpen bool) *InvoiceBatchApproval {
	y, m, dDay, ok := ParseJoined(todayStr)
	if !ok {
		return nil
	}
	eligible := a.eligibleInvoicesForDate(zone.Date{Year: y, Month: m, Day: dDay}, forceAllOpen)
	if len(eligible) == 0 {
		return nil
	}
	st := a.invState()
	ids := make([]string, 0, len(eligible))
	var total int64
	var parts []string
	var amounts []float64
	var literals []string
	for _, inv := range eligible {
		bal := balanceInr(a.store.Due(inv.DueRef))
		ids = append(ids, inv.InvoiceID)
		total += bal
		amounts = append(amounts, float64(bal))
		literals = append(literals, inv.InvoiceID, inv.InvoiceNo, inv.BuyerName)
		parts = append(parts, fmt.Sprintf("%s %s %s (%s)", inv.InvoiceID, inv.InvoiceNo, inv.BuyerName, language.FormatInr(float64(bal))))
	}
	batch := &InvoiceBatchApproval{
		BatchID:     st.nextBatchID(),
		Date:        todayStr,
		InvoiceIDs:  ids,
		TotalInr:    total,
		Status:      BatchPending,
		CreatedAtMs: a.now(),
	}
	st.Batches = append(st.Batches, batch)
	amounts = append(amounts, float64(total))
	literals = append(literals, batch.BatchID, todayStr, a.settings.Invoices.CompanyName)

	a.log(nil, a.owner(), "invoice_batch_queued", "held_for_owner", map[string]any{
		"batchId": batch.BatchID, "date": todayStr, "invoiceIds": ids, "totalInr": total,
	}, logMore{
		refs:  map[string]string{"batchId": batch.BatchID, "count": itoa(int64(len(ids))), "totalPaise": itoa(total * 100)},
		notes: fmt.Sprintf("daily reminder batch %s queued for owner approval (%d invoices, %s); nothing sent to buyers yet", batch.BatchID, len(ids), language.FormatInr(float64(total))),
	})

	if !a.settings.Invoices.RequireBatchApproval {
		batch.Status = BatchApproved
		batch.ApprovedAtMs = N(a.now())
		a.dispatchInvoiceBatch(batch)
		return batch
	}

	text := fmt.Sprintf("Approval needed for %s (%d invoices, total %s): %s. Reply 'approve %s' to send.",
		batch.BatchID, len(ids), language.FormatInr(float64(total)), strings.Join(parts, "; "), batch.BatchID)
	a.sayDirectOwner(nil, a.owner(), "inv_owner_batch_card", invMetaOwnerNotice, text, language.Facts{
		AmountsInr: amounts,
		Literals:   literals,
	}, &offer{choices: []messaging.Choice{
		{ID: "inv-approve:" + batch.BatchID, Title: "Approve " + batch.BatchID},
	}})
	return batch
}

func (a *Agent) invoiceManualSend() bool {
	if !a.invoices() {
		return false
	}
	if a.settings.Invoices.DeliveryMode == "manual" {
		return true
	}
	if a.settings.Invoices.DeliveryMode == "whatsapp" {
		return false
	}
	return a.kit.Ports.WhatsApp == nil
}

func (a *Agent) dispatchInvoiceBatch(batch *InvoiceBatchApproval) {
	if batch == nil || batch.Status != BatchApproved {
		return
	}
	st := a.invState()
	manual := a.invoiceManualSend()
	allDone := true
	eligibleManual := 0
	for _, invID := range batch.InvoiceIDs {
		if batch.wasDispatched(invID) {
			continue
		}
		inv := st.byID(invID)
		if inv == nil {
			batch.Dispatched = append(batch.Dispatched, invID)
			continue
		}
		due := a.store.Due(inv.DueRef)
		if due == nil {
			batch.Dispatched = append(batch.Dispatched, invID)
			continue
		}
		// Live check against payment record right before sending or queueing for one-tap send.
		ok, _, err := a.look(due)
		if err != nil {
			allDone = false
			continue
		}
		a.syncInvoiceFromDue(due)
		if !ok {
			allDone = false
			continue
		}
		if inv.Status != InvoiceOpen || due.State != Open || balancePaise(due) <= 0 || a.store.Customer(inv.BuyerPhone).OptedOut {
			a.log(due, inv.BuyerPhone, "invoice_reminder_skip", "blocked", map[string]any{"invoiceId": inv.InvoiceID, "batchId": batch.BatchID, "status": inv.Status}, logMore{
				refs:  map[string]string{"invoiceId": inv.InvoiceID, "batchId": batch.BatchID},
				notes: "skipped during batch dispatch because invoice is no longer open, paid, disputed, or buyer opted out",
			})
			batch.Dispatched = append(batch.Dispatched, invID)
			continue
		}
		if a.pay != nil {
			linkRes, err := a.currentLink(due)
			if err != nil || !linkRes.ok {
				allDone = false
				continue
			}
		}
		if manual {
			eligibleManual++
			continue
		}
		text, links, bal := buildInvoiceReminderText(a.settings, inv, due)
		facts := language.Facts{
			AmountsInr: []float64{float64(bal)},
			Links:      links,
			Literals:   []string{a.settings.Invoices.CompanyName, inv.InvoiceNo, inv.InvoiceID, inv.BuyerName, inv.DueDate, inv.PromisedDate, inv.BillFileID, a.settings.Payment.UpiID, a.settings.Payment.Payee},
		}
		sent := a.sayDirectCustomer(due, inv.BuyerPhone, "inv_reminder", invMetaReminder, text, facts, sayOpts{
			reminder:   true,
			readOK:     true,
			invID:      inv.InvoiceID,
			invBatchID: batch.BatchID,
			offer: &offer{choices: []messaging.Choice{
				{ID: "inv-paid:" + inv.InvoiceID, Title: "Already paid"},
				{ID: "inv-dispute:" + inv.InvoiceID, Title: "Raise dispute"},
			}},
		})
		if !sent {
			// Leave undispatched in batch.Dispatched so restart/next tick retries ONLY the remaining invoices.
			allDone = false
			continue
		}
		batch.Dispatched = append(batch.Dispatched, invID)
		inv.LastApprovedBatchID = batch.BatchID
		inv.RemindersSent++
		inv.LastReminderAtMs = N(a.now())
		if !contains(inv.SentDates, batch.Date) {
			inv.SentDates = append(inv.SentDates, batch.Date)
		}
		a.log(due, inv.BuyerPhone, "invoice_reminder", "confirmed", map[string]any{
			"invoiceId": inv.InvoiceID, "invoiceNo": inv.InvoiceNo, "batchId": batch.BatchID, "balanceInr": bal,
		}, logMore{
			refs:  map[string]string{"invoiceId": inv.InvoiceID, "invoiceNo": inv.InvoiceNo, "batchId": batch.BatchID, "balancePaise": itoa(bal * 100)},
			notes: fmt.Sprintf("approved invoice reminder sent for %s (%s)", inv.InvoiceNo, language.FormatInr(float64(bal))),
		})
	}
	if manual {
		if !batch.ManualReady {
			batch.ManualReady = true
			a.log(nil, a.owner(), "invoice_batch_ready_manual", "confirmed", map[string]any{
				"batchId": batch.BatchID, "eligible": eligibleManual,
			}, logMore{
				refs:  map[string]string{"batchId": batch.BatchID, "count": itoa(int64(eligibleManual)), "channel": "one_tap_whatsapp"},
				notes: fmt.Sprintf("approved batch %s ready on owner page for one-tap WhatsApp send (%d invoice(s))", batch.BatchID, eligibleManual),
			})
		}
		return
	}
	if allDone {
		batch.Status = BatchCompleted
	}
}

// invoicesOwnerMessage handles owner WhatsApp commands for W1.1 Invoices.
func (a *Agent) invoicesOwnerMessage(m messaging.InboundMessage) (bool, error) {
	if !a.invoices() {
		return false, nil
	}
	text := strings.TrimSpace(m.Text)
	replyID := ""
	if m.Reply != nil {
		replyID = m.Reply.ID
	}
	st := a.invState()

	// 1. Batch approval via button or text ("approve batch-1").
	approveID := ""
	if strings.HasPrefix(replyID, "inv-approve:") {
		approveID = strings.TrimPrefix(replyID, "inv-approve:")
	} else if g := invApproveRe.FindStringSubmatch(text); g != nil {
		approveID = strings.ToLower(g[1])
	}
	if approveID != "" {
		batch := st.batchByID(approveID)
		if batch == nil || batch.Status != BatchPending {
			a.log(nil, a.owner(), "invoice_batch_approve", "blocked", map[string]any{"batchId": approveID}, logMore{
				refs:  map[string]string{"batchId": approveID},
				notes: "no pending batch with that ID; nothing sent",
			})
			a.sayDirectOwner(nil, a.owner(), "inv_owner_batch_missing", invMetaOwnerNotice,
				fmt.Sprintf("No pending batch %s to approve.", approveID),
				language.Facts{Literals: []string{approveID}}, nil)
			return true, nil
		}
		batch.Status = BatchApproved
		batch.ApprovedAtMs = N(a.now())
		a.log(nil, a.owner(), "invoice_batch_approve", "confirmed", map[string]any{
			"batchId": batch.BatchID, "invoiceIds": batch.InvoiceIDs, "totalInr": batch.TotalInr,
		}, logMore{
			refs:  map[string]string{"batchId": batch.BatchID},
			notes: "owner approved exact batch; queued for crash-safe dispatch on next tick",
		})
		return true, nil
	}

	// 2. Manual trigger of daily batch ("due today" / "queue reminders").
	low := strings.ToLower(text)
	if low == "due today" || low == "queue reminders" || low == "overdue" {
		loc := zone.LocalParts(a.now(), a.settings.Timezone)
		todayStr := fmt.Sprintf("%04d-%02d-%02d", loc.Year, loc.Month, loc.Day)
		batch := a.prepareInvoiceBatch(todayStr, true)
		if batch == nil {
			a.sayDirectOwner(nil, a.owner(), "inv_owner_none_due", invMetaOwnerNotice,
				"No open invoices are eligible for reminders right now.", language.Facts{}, nil)
		}
		return true, nil
	}

	// 3. CSV upload ("csv\n..." or "import csv\n...").
	if strings.HasPrefix(low, "csv\n") || strings.HasPrefix(low, "import csv\n") {
		idx := strings.IndexByte(text, '\n')
		csvBody := text[idx+1:]
		seeds, errs := ParseInvoicesCSV(csvBody, a.settings.Invoices.MaxInvoiceInr, a.owner())
		if len(errs) > 0 {
			msgs := make([]string, len(errs))
			for i, e := range errs {
				msgs[i] = e.Error()
			}
			a.log(nil, a.owner(), "invoice_csv_import", "blocked", map[string]any{"errors": msgs}, logMore{
				notes: "CSV import rejected with line-numbered errors; zero rows imported",
			})
			a.sayDirectOwner(nil, a.owner(), "inv_owner_csv_error", invMetaOwnerNotice,
				"CSV rejected: "+strings.Join(msgs, "; "), language.Facts{Literals: msgs}, nil)
			return true, nil
		}
		added := 0
		for _, seed := range seeds {
			if st.byInvoiceNo(seed.InvoiceNo) == nil {
				a.createInvoice(seed, "csv")
				added++
			}
		}
		a.log(nil, a.owner(), "invoice_csv_import", "confirmed", map[string]any{"rows": len(seeds), "added": added}, logMore{
			refs:  map[string]string{"rows": itoa(int64(len(seeds))), "added": itoa(int64(added))},
			notes: "CSV imported deterministically",
		})
		a.sayDirectOwner(nil, a.owner(), "inv_owner_csv_ok", invMetaOwnerNotice,
			fmt.Sprintf("Imported %d new invoice(s) from %d CSV row(s).", added, len(seeds)),
			language.Facts{}, nil)
		return true, nil
	}

	// 4. Single invoice add ("add Rajesh Hardware +919845011111 INV-142 18500 due 2026-12-15").
	if g := invAddRe.FindStringSubmatch(text); g != nil {
		amt, _ := strconv.ParseInt(g[4], 10, 64)
		rec := a.createInvoice(InvoiceSeed{
			BuyerName:  strings.TrimSpace(g[1]),
			BuyerPhone: g[2],
			InvoiceNo:  g[3],
			AmountInr:  amt,
			DueDate:    g[5],
			BillRef:    g[6],
		}, "owner_whatsapp")
		a.sayDirectOwner(a.store.Due(rec.DueRef), a.owner(), "inv_owner_added", invMetaOwnerNotice,
			fmt.Sprintf("Recorded %s (%s) for %s: %s due %s.", rec.InvoiceID, rec.InvoiceNo, rec.BuyerName, language.FormatInr(float64(rec.AmountInr)), rec.DueDate),
			language.Facts{AmountsInr: []float64{float64(rec.AmountInr)}, Literals: []string{rec.InvoiceID, rec.InvoiceNo, rec.BuyerName, rec.DueDate}}, nil)
		return true, nil
	}

	// 5. Dispute hold ("dispute inv-1 wrong quantity").
	if g := invDisputeRe.FindStringSubmatch(text); g != nil {
		inv := st.byID(g[1])
		if inv == nil {
			a.sayDirectOwner(nil, a.owner(), "inv_owner_not_found", invMetaOwnerNotice, "Invoice "+g[1]+" not found.", language.Facts{Literals: []string{g[1]}}, nil)
			return true, nil
		}
		reason := strings.TrimSpace(g[2])
		if reason == "" {
			reason = "owner placed on dispute hold"
		}
		inv.Status = InvoiceDisputed
		inv.DisputeReason = reason
		inv.DisputedAtMs = N(a.now())
		due := a.store.Due(inv.DueRef)
		a.log(due, inv.BuyerPhone, "invoice_dispute", "confirmed", map[string]any{"invoiceId": inv.InvoiceID, "reason": reason, "by": "owner"}, logMore{
			refs:  map[string]string{"invoiceId": inv.InvoiceID, "invoiceNo": inv.InvoiceNo, "by": "owner"},
			notes: "dispute hold set by owner: all reminders blocked until cleared",
		})
		a.sayDirectOwner(due, a.owner(), "inv_owner_disputed", invMetaOwnerNotice,
			fmt.Sprintf("%s (%s) marked disputed (%s). Reminders paused.", inv.InvoiceID, inv.InvoiceNo, reason),
			language.Facts{Literals: []string{inv.InvoiceID, inv.InvoiceNo, reason}}, nil)
		return true, nil
	}

	// 6. Clear dispute ("clear inv-1").
	if g := invClearRe.FindStringSubmatch(text); g != nil {
		inv := st.byID(g[1])
		if inv == nil {
			a.sayDirectOwner(nil, a.owner(), "inv_owner_not_found", invMetaOwnerNotice, "Invoice "+g[1]+" not found.", language.Facts{Literals: []string{g[1]}}, nil)
			return true, nil
		}
		due := a.store.Due(inv.DueRef)
		if inv.Status == InvoiceDisputed && due != nil && due.State == Open && balancePaise(due) > 0 {
			inv.Status = InvoiceOpen
			inv.DisputeReason = ""
			inv.DisputedAtMs = nil
			// Clear SentDates for today so it can cleanly re-enter the next owner-approved batch.
			loc := zone.LocalParts(a.now(), a.settings.Timezone)
			todayStr := fmt.Sprintf("%04d-%02d-%02d", loc.Year, loc.Month, loc.Day)
			var kept []string
			for _, dt := range inv.SentDates {
				if dt != todayStr {
					kept = append(kept, dt)
				}
			}
			inv.SentDates = kept
			a.log(due, inv.BuyerPhone, "invoice_dispute_clear", "confirmed", map[string]any{"invoiceId": inv.InvoiceID}, logMore{
				refs:  map[string]string{"invoiceId": inv.InvoiceID, "invoiceNo": inv.InvoiceNo},
				notes: "dispute cleared by owner; invoice eligible for next owner-approved batch (nothing sent automatically)",
			})
			a.sayDirectOwner(due, a.owner(), "inv_owner_cleared", invMetaOwnerNotice,
				fmt.Sprintf("%s (%s) dispute cleared. It will enter the next batch for your approval.", inv.InvoiceID, inv.InvoiceNo),
				language.Facts{Literals: []string{inv.InvoiceID, inv.InvoiceNo}}, nil)
		}
		return true, nil
	}

	// 7. Owner marks NEFT/UPI/cash payment ("paid inv-1 [amount] [mode]").
	if g := invPaidRe.FindStringSubmatch(text); g != nil {
		inv := st.byID(g[1])
		if inv == nil {
			a.sayDirectOwner(nil, a.owner(), "inv_owner_not_found", invMetaOwnerNotice, "Invoice "+g[1]+" not found.", language.Facts{Literals: []string{g[1]}}, nil)
			return true, nil
		}
		due := a.store.Due(inv.DueRef)
		if due == nil || due.State != Open || balancePaise(due) <= 0 {
			a.sayDirectOwner(due, a.owner(), "inv_owner_already_paid", invMetaOwnerNotice,
				fmt.Sprintf("%s (%s) is already paid.", inv.InvoiceID, inv.InvoiceNo),
				language.Facts{Literals: []string{inv.InvoiceID, inv.InvoiceNo}}, nil)
			return true, nil
		}
		balInr := balanceInr(due)
		paidInr := balInr
		if g[2] != "" {
			if n, err := strconv.ParseInt(g[2], 10, 64); err == nil && n > 0 {
				paidInr = n
			}
		}
		if paidInr > balInr {
			paidInr = balInr
		}
		via := strings.ToLower(g[3])
		if via == "" {
			via = "neft"
		}
		nowMs := a.now()
		payID := fmt.Sprintf("owner-%s-%d", inv.InvoiceID, len(due.Payments)+1)
		due.Payments = append(due.Payments, CountedPayment{ID: payID, AmountPaise: paidInr * 100, LinkID: CashLink})
		rem := balanceInr(due)
		if rem <= 0 {
			due.State = Paid
			inv.Status = InvoicePaidOwnerMarked
			inv.PromisedDate = ""
			inv.PromisedNote = ""
		}
		inv.LastPayment = &InvoicePaymentNote{
			AmountInr:    paidInr,
			Via:          via,
			AtMs:         nowMs,
			RemainingInr: rem,
			PaymentID:    payID,
		}
		loc := zone.LocalParts(nowMs, a.settings.Timezone)
		st.Inflows = append(st.Inflows, &CashbookInflow{
			ID:        payID,
			Date:      fmt.Sprintf("%04d-%02d-%02d", loc.Year, loc.Month, loc.Day),
			AmountInr: paidInr,
			Via:       via,
			Note:      fmt.Sprintf("%s (%s)", inv.BuyerName, inv.InvoiceNo),
			AtMs:      nowMs,
		})
		a.post(accounting.MoneyEvent{Kind: "payment_received", Case: strp(due.ID), PaymentID: payID, AmountPaise: paidInr * 100}, func(m map[string]string) {
			a.log(due, inv.BuyerPhone, ActMarked, "confirmed", map[string]any{
				"invoiceId": inv.InvoiceID, "amountInr": paidInr, "remainingInr": rem, "via": via,
			}, logMore{
				refs:  merge(map[string]string{"invoiceId": inv.InvoiceID, "invoiceNo": inv.InvoiceNo, "via": via, "markedBy": "owner", "amountPaise": itoa(paidInr * 100), "remainingPaise": itoa(rem * 100)}, m),
				notes: fmt.Sprintf("owner marked %s paid (%s) on %s; remaining balance %s", language.FormatInr(float64(paidInr)), via, inv.InvoiceNo, language.FormatInr(float64(rem))),
			})
		})
		a.sayDirectOwner(due, a.owner(), "inv_owner_paid_recorded", invMetaOwnerNotice,
			fmt.Sprintf("Recorded %s (%s) on %s (%s). Remaining balance: %s.", language.FormatInr(float64(paidInr)), via, inv.InvoiceID, inv.InvoiceNo, language.FormatInr(float64(rem))),
			language.Facts{AmountsInr: []float64{float64(paidInr), float64(rem)}, Literals: []string{inv.InvoiceID, inv.InvoiceNo, via}}, nil)
		return true, nil
	}

	// 8. Owner initiates refund on an overpaid or paid invoice ("refund inv-1 2000").
	if g := invRefundRe.FindStringSubmatch(text); g != nil {
		inv := st.byID(g[1])
		if inv == nil {
			a.sayDirectOwner(nil, a.owner(), "inv_owner_not_found", invMetaOwnerNotice, "Invoice "+g[1]+" not found.", language.Facts{Literals: []string{g[1]}}, nil)
			return true, nil
		}
		due := a.store.Due(inv.DueRef)
		if due == nil || len(due.Payments) == 0 {
			a.sayDirectOwner(due, a.owner(), "inv_owner_no_payment", invMetaOwnerNotice,
				fmt.Sprintf("No payment on record for %s (%s) to refund.", inv.InvoiceID, inv.InvoiceNo),
				language.Facts{Literals: []string{inv.InvoiceID, inv.InvoiceNo}}, nil)
			return true, nil
		}
		// Refresh payments from gateway when applicable.
		if !a.ownerConfirms {
			if _, _, err := a.look(due); err != nil {
				return true, err
			}
		}
		lastPay := due.Payments[len(due.Payments)-1]
		amtInr := lastPay.AmountPaise / 100
		if g[2] != "" {
			if n, err := strconv.ParseInt(g[2], 10, 64); err == nil && n > 0 {
				amtInr = n
			}
		}
		var refunded int64
		paid := float64(lastPay.AmountPaise) / 100
		if !a.ownerRefunds && a.pay != nil {
			if p, err := a.pay.FetchPayment(a.ctx, lastPay.ID); err == nil && p != nil {
				refunded, paid = p.AmountRefunded, float64(p.Amount)/100
			}
		}
		once := checkOneRefundPerPayment(lastPay.ID, refunded)
		limit := checkRefundLimit(amtInr, a.settings.RefundLimitInr, paid, true)
		if once.Verdict == "block" || limit.Verdict == "block" {
			a.log(due, a.owner(), "invoice_refund", "blocked", map[string]any{"invoiceId": inv.InvoiceID, "amountInr": amtInr}, logMore{
				decisions: []Decision{once, limit},
				refs:      map[string]string{"invoiceId": inv.InvoiceID},
				notes:     "refund blocked by payment or refund rules",
			})
			return true, nil
		}
		_, err := a.sendOwnerRefund(due, lastPay.ID, amtInr, "owner requested refund on invoice "+inv.InvoiceNo, []Decision{once, limit})
		return true, err
	}

	return false, nil
}

// invoicesBuyerMessage handles buyer replies (Already paid, screenshot, Raise dispute) for W1.1.
func (a *Agent) invoicesBuyerMessage(m messaging.InboundMessage, in intent) (bool, error) {
	if !a.invoices() {
		return false, nil
	}
	phone := m.From
	st := a.invState()
	open := st.openForBuyer(phone)
	if len(open) == 0 {
		return false, nil
	}
	target := open[0]
	replyID := ""
	if m.Reply != nil {
		replyID = m.Reply.ID
	}
	low := strings.ToLower(strings.TrimSpace(m.Text))

	// 1. Raise dispute via button or text.
	if strings.HasPrefix(replyID, "inv-dispute:") || strings.Contains(low, "dispute") || strings.Contains(low, "wrong bill") || strings.Contains(low, "wrong quantity") {
		if strings.HasPrefix(replyID, "inv-dispute:") {
			if inv := st.byID(strings.TrimPrefix(replyID, "inv-dispute:")); inv != nil && inv.BuyerPhone == phone {
				target = inv
			}
		}
		reason := strings.TrimSpace(m.Text)
		if reason == "" {
			reason = "buyer raised dispute"
		}
		target.Status = InvoiceDisputed
		target.DisputeReason = reason
		target.DisputedAtMs = N(a.now())
		due := a.store.Due(target.DueRef)
		a.log(due, phone, "invoice_dispute", "confirmed", map[string]any{"invoiceId": target.InvoiceID, "reason": reason, "by": "buyer"}, logMore{
			refs:  map[string]string{"invoiceId": target.InvoiceID, "invoiceNo": target.InvoiceNo, "by": "buyer"},
			notes: "buyer raised dispute: reminders paused immediately and owner notified",
		})
		a.sayDirectCustomer(due, phone, "inv_dispute_ack", invMetaBuyerNotice,
			fmt.Sprintf("Dispute noted for invoice %s. Reminders are paused while %s reviews it.", target.InvoiceNo, a.settings.Invoices.CompanyName),
			language.Facts{Literals: []string{target.InvoiceNo, a.settings.Invoices.CompanyName}}, sayOpts{invID: target.InvoiceID})
		a.sayDirectOwner(due, phone, "inv_owner_dispute_card", invMetaOwnerNotice,
			fmt.Sprintf("Dispute raised by %s on %s (%s): %s. Reminders paused. Reply 'clear %s' after resolving.",
				target.BuyerName, target.InvoiceID, target.InvoiceNo, reason, target.InvoiceID),
			language.Facts{Literals: []string{target.BuyerName, target.InvoiceID, target.InvoiceNo, reason}}, nil)
		return true, nil
	}

	// 2. "Already paid" / screenshot: NEVER marks paid from buyer words or image!
	if m.Image || strings.HasPrefix(replyID, "inv-paid:") || in.Kind == "paid" || strings.Contains(low, "paid") || strings.Contains(low, "neft") || strings.Contains(low, "utr") {
		if strings.HasPrefix(replyID, "inv-paid:") {
			if inv := st.byID(strings.TrimPrefix(replyID, "inv-paid:")); inv != nil && inv.BuyerPhone == phone {
				target = inv
			}
		}
		due := a.store.Due(target.DueRef)
		if due != nil && !a.ownerConfirms {
			_, _, _ = a.look(due)
			a.syncInvoiceFromDue(due)
		}
		if target.Status == InvoicePaidVerified || target.Status == InvoicePaidOwnerMarked || (due != nil && due.State == Paid) {
			a.sayDirectCustomer(due, phone, "inv_already_settled", invMetaBuyerNotice,
				fmt.Sprintf("Invoice %s is already marked paid in our record. No further reminders will be sent.", target.InvoiceNo),
				language.Facts{Literals: []string{target.InvoiceNo}}, sayOpts{invID: target.InvoiceID})
			return true, nil
		}
		via := "text"
		if m.Image {
			via = "screenshot"
		}
		bal := balanceInr(due)
		a.log(due, phone, "invoice_payment_claim", "blocked", map[string]any{"invoiceId": target.InvoiceID, "via": via}, logMore{
			refs:  map[string]string{"invoiceId": target.InvoiceID, "invoiceNo": target.InvoiceNo, "via": via},
			notes: "buyer claimed payment (" + via + "), but payment record shows balance still open; status stays open and owner was alerted",
		})
		a.sayDirectCustomer(due, phone, "inv_claim_unverified", invMetaBuyerNotice,
			fmt.Sprintf("We cannot see a verified payment for invoice %s yet (balance %s). We have asked %s to check your UTR/NEFT reference.",
				target.InvoiceNo, language.FormatInr(float64(bal)), a.settings.Invoices.CompanyName),
			language.Facts{AmountsInr: []float64{float64(bal)}, Literals: []string{target.InvoiceNo, a.settings.Invoices.CompanyName}}, sayOpts{invID: target.InvoiceID})
		a.sayDirectOwner(due, phone, "inv_owner_claim", invMetaOwnerNotice,
			fmt.Sprintf("%s says %s (%s, balance %s) is paid (%s). Nothing was marked paid; verify UTR and reply 'paid %s' once confirmed.",
				target.BuyerName, target.InvoiceID, target.InvoiceNo, language.FormatInr(float64(bal)), via, target.InvoiceID),
			language.Facts{AmountsInr: []float64{float64(bal)}, Literals: []string{target.BuyerName, target.InvoiceID, target.InvoiceNo, via}}, nil)
		return true, nil
	}

	return false, nil
}

// Keep unused import check clean when payments is referenced via CheckOneRefundPerPayment/etc.
var _ = payments.PaymentEvent{}
