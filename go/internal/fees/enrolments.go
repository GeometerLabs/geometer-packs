package fees

// W2.2 Enrolment and access desk on top of the Fees runtime.
//
// Hard invariants enforced outside any LLM:
//  1. No screenshot unlocks: learner text ("I paid") or image attachment NEVER sets paymentStatus=verified_paid
//     or triggers an access link send.
//  2. Entitlement bound to verified payment: enrolmentGate verifies paymentStatus==verified_paid &&
//     paidInr >= cohort.PriceInr && paymentStatus != refunded right before send.
//  3. At-most-once welcome delivery: re-imports or crash retries NEVER double-send to verified_and_sent learners.
//  4. Refund stops & flags access: refunded payment blocks delivery and alerts coordinator to revoke if already sent.
//  5. STOP opt-out respected permanently.

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/messaging"
	"github.com/GeometerLabs/agents/go/internal/payments"
)

const (
	enrolMetaWelcome = "enrolment_welcome"
	enrolMetaNotice  = "enrolment_notice"
)

var (
	enrolApproveRe = regexp.MustCompile(`(?i)^\s*approve\s+(eb-\d+)\s*$`)
	enrolRefundRe  = regexp.MustCompile(`(?i)^\s*refund\s+(\S+)\s*$`)
)

func (a *Agent) enrolments() bool { return a.settings.Enrolments != nil }

func (a *Agent) enrolState() *EnrolmentsState { return a.store.enrolmentsOf(true) }

// enrolmentsOpen ensures enrolments state is initialized when enabled.
func (a *Agent) enrolmentsOpen() {
	if !a.enrolments() {
		return
	}
	_ = a.enrolState()
}

// enrolmentsTick resumes any coordinator-approved dispatch batch that was interrupted by a crash/restart.
func (a *Agent) enrolmentsTick() {
	if !a.enrolments() || !a.takesNewWork() {
		return
	}
	st := a.enrolState()
	for _, b := range st.Batches {
		if b.Status == BatchApproved {
			a.dispatchEnrolmentBatch(b)
		}
	}
}

// enrolmentGate is the hard outbound access-link gate for W2.2.
func (a *Agent) enrolmentGate(sa *messaging.SayArgs) *Decision {
	if !a.enrolments() || sa.To != "customer" {
		return nil
	}
	if a.store.Customer(sa.Phone).OptedOut {
		d := block("enrol-opt-out", "Learner opted out with STOP: no further cohort messages may be sent.")
		return &d
	}
	x := extraOf(sa).o
	if !contains(sa.Templates, "enrol_welcome") {
		return nil
	}
	rec := a.store.enrolmentsOf(false).byID(x.enrolID)
	if rec == nil {
		d := block("enrol-missing", "Enrolment record does not exist.")
		return &d
	}
	cohort := a.settings.Enrolments.CohortByID(rec.CohortID)
	if cohort == nil {
		d := block("enrol-cohort-missing", "Cohort does not exist in settings.")
		return &d
	}
	if rec.PaymentStatus == EnrolPayRefunded {
		d := block("enrol-refunded", "Payment was refunded: access link is blocked.")
		return &d
	}
	if rec.PaymentStatus != EnrolPayVerified || rec.PaidInr < cohort.PriceInr {
		d := block("enrol-unverified-payment", "Access link requires verified full payment; unpaid, partial, or screenshot claims are blocked.")
		return &d
	}
	if rec.AccessStatus == EnrolAccessSent {
		d := block("enrol-already-sent", "Welcome and access link was already delivered once (at-most-once rule).")
		return &d
	}
	if rec.AccessStatus == EnrolAccessRevoked {
		d := block("enrol-revoked", "Access was revoked and cannot be sent.")
		return &d
	}
	if cohort.RequireCoordinatorApproval {
		batch := a.store.enrolmentsOf(false).batchByID(x.enrolBatchID)
		if batch == nil || (batch.Status != BatchApproved && batch.Status != BatchCompleted) || !batch.contains(rec.EnrolmentID) {
			d := block("enrol-approval-required", "Coordinator approval bound to this batch is required before dispatching access links.")
			return &d
		}
	}
	return nil
}

// importRosterRows idempotently merges roster CSV rows into EnrolmentsState.
func (a *Agent) importRosterRows(rows []RosterRow) (added, updated int) {
	st := a.enrolState()
	for _, row := range rows {
		existing := st.byCohortAndPhone(row.CohortID, row.Phone)
		if existing == nil && row.Email != "" {
			existing = st.byCohortAndEmail(row.CohortID, row.Email)
		}
		if existing != nil {
			if existing.LearnerName == "" {
				existing.LearnerName = row.LearnerName
			}
			if existing.LearnerEmail == "" && row.Email != "" {
				existing.LearnerEmail = row.Email
			}
			updated++
			continue
		}
		rec := &EnrolmentRecord{
			EnrolmentID:   st.nextEnrolmentID(),
			CohortID:      row.CohortID,
			LearnerName:   row.LearnerName,
			LearnerPhone:  row.Phone,
			LearnerEmail:  row.Email,
			Source:        "csv",
			PaymentStatus: EnrolPayUnpaid,
			AccessStatus:  EnrolAccessPending,
		}
		st.Records = append(st.Records, rec)
		added++
	}
	return added, updated
}

// applyPaymentRows reconciles verified payment rows deterministically against EnrolmentsState.
func (a *Agent) applyPaymentRows(rows []PaymentRow) (matched, refundedRevocations int) {
	st := a.enrolState()
	for _, row := range rows {
		cohort := a.settings.Enrolments.CohortByID(row.CohortID)
		if cohort == nil {
			continue
		}
		rec := st.byPaymentRef(row.PaymentRef)
		if rec == nil && row.Phone != "" {
			rec = st.byCohortAndPhone(row.CohortID, row.Phone)
		}
		if rec == nil && row.Email != "" {
			rec = st.byCohortAndEmail(row.CohortID, row.Email)
		}
		if rec == nil {
			continue
		}
		matched++
		rec.PaymentRef = row.PaymentRef
		if row.Status == "refunded" {
			if a.markEnrolmentRefunded(rec, "verified_payment_csv") {
				refundedRevocations++
			}
			continue
		}
		// Never resurrect a refunded record automatically without a different non-refunded payment.
		if rec.PaymentStatus == EnrolPayRefunded && rec.PaymentRef == row.PaymentRef {
			continue
		}
		rec.PaidInr = row.AmountInr
		if row.AmountInr >= cohort.PriceInr {
			rec.PaymentStatus = EnrolPayVerified
			// Clear blocked_claim if a verified payment later arrived, but never reset already-sent!
			if rec.AccessStatus == EnrolAccessBlockedClaim {
				rec.AccessStatus = EnrolAccessPending
			}
		} else if row.AmountInr > 0 {
			rec.PaymentStatus = EnrolPayPartial
		}
	}
	return matched, refundedRevocations
}

// markEnrolmentRefunded transitions an enrolment to refunded and emits a revocation alert if access was already sent.
func (a *Agent) markEnrolmentRefunded(rec *EnrolmentRecord, via string) (revokedAfterSend bool) {
	if rec == nil {
		return false
	}
	wasSent := rec.AccessStatus == EnrolAccessSent
	rec.PaymentStatus = EnrolPayRefunded
	if wasSent {
		rec.AccessStatus = EnrolAccessRevoked
		if !rec.RevocationAlerted {
			rec.RevocationAlerted = true
			revokedAfterSend = true
			a.log(nil, rec.LearnerPhone, "enrol_revoke_alert", "confirmed", map[string]any{
				"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "via": via,
			}, logMore{
				refs:  map[string]string{"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "via": via},
				notes: "payment refunded after access link was already sent: coordinator alerted to remove learner from group/cohort",
			})
			a.sayDirectOwner(nil, rec.LearnerPhone, "enrol_owner_revoke", enrolMetaNotice,
				fmt.Sprintf("Revocation needed: %s (%s, %s) was refunded after receiving the access link. Please remove them from the cohort group.",
					rec.LearnerName, rec.EnrolmentID, rec.CohortID),
				language.Facts{Literals: []string{rec.LearnerName, rec.EnrolmentID, rec.CohortID}}, nil)
		}
	} else {
		a.log(nil, rec.LearnerPhone, "enrol_refund_block", "confirmed", map[string]any{
			"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "via": via,
		}, logMore{
			refs:  map[string]string{"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "via": via},
			notes: "payment refunded before access link delivery: access permanently blocked",
		})
	}
	return revokedAfterSend
}

// onEnrolmentPaymentEvent reconciles a gateway webhook refund/payment against enrolments when enabled.
func (a *Agent) onEnrolmentPaymentEvent(e payments.PaymentEvent) {
	if !a.enrolments() {
		return
	}
	st := a.store.enrolmentsOf(false)
	if st == nil {
		return
	}
	if e.Event == "refund.done" && e.Payload.Refund != nil {
		if rec := st.byPaymentRef(e.Payload.Refund.PaymentID); rec != nil {
			a.markEnrolmentRefunded(rec, "webhook")
		}
	}
}

type bucketSummary struct {
	paidMissing     []*EnrolmentRecord
	unpaidOrClaim   []*EnrolmentRecord
	partialRefunded []*EnrolmentRecord
	verifiedSent    []*EnrolmentRecord
}

func (a *Agent) summarizeBuckets(cohortFilter string) bucketSummary {
	var sum bucketSummary
	st := a.enrolState()
	filter := strings.ToLower(strings.TrimSpace(cohortFilter))
	for _, rec := range st.Records {
		if filter != "" && strings.ToLower(rec.CohortID) != filter {
			continue
		}
		cohort := a.settings.Enrolments.CohortByID(rec.CohortID)
		switch ClassifyEnrolment(rec, cohort) {
		case BucketPaidMissingAccess:
			sum.paidMissing = append(sum.paidMissing, rec)
		case BucketUnpaidOrClaim:
			sum.unpaidOrClaim = append(sum.unpaidOrClaim, rec)
		case BucketPartialOrRefunded:
			sum.partialRefunded = append(sum.partialRefunded, rec)
		case BucketVerifiedAndSent:
			sum.verifiedSent = append(sum.verifiedSent, rec)
		}
	}
	return sum
}

func (a *Agent) dispatchEnrolmentBatch(batch *EnrolmentDispatchBatch) {
	if batch == nil || batch.Status != BatchApproved {
		return
	}
	st := a.enrolState()
	allDone := true
	for _, eid := range batch.EnrolmentIDs {
		if batch.wasDispatched(eid) {
			continue
		}
		rec := st.byID(eid)
		if rec == nil {
			batch.Dispatched = append(batch.Dispatched, eid)
			continue
		}
		cohort := a.settings.Enrolments.CohortByID(rec.CohortID)
		if cohort == nil {
			batch.Dispatched = append(batch.Dispatched, eid)
			continue
		}
		// Re-check entitlement live before sending.
		if rec.PaymentStatus != EnrolPayVerified || rec.PaidInr < cohort.PriceInr || rec.AccessStatus == EnrolAccessSent || rec.AccessStatus == EnrolAccessRevoked || a.store.Customer(rec.LearnerPhone).OptedOut {
			a.log(nil, rec.LearnerPhone, "enrol_welcome_skip", "blocked", map[string]any{
				"enrolmentId": rec.EnrolmentID, "paymentStatus": rec.PaymentStatus, "accessStatus": rec.AccessStatus,
			}, logMore{
				refs:  map[string]string{"enrolmentId": rec.EnrolmentID, "batchId": batch.BatchID},
				notes: "skipped access link send: payment not verified, already sent, revoked, or opted out",
			})
			batch.Dispatched = append(batch.Dispatched, eid)
			continue
		}
		prefix := cohort.WelcomeTemplate
		if prefix == "" {
			prefix = fmt.Sprintf("Welcome to %s (starts %s)", cohort.Name, cohort.StartDate)
		}
		text := fmt.Sprintf("%s, %s! Your payment is verified. Join here: %s. Reply STOP to opt out.",
			prefix, rec.LearnerName, cohort.AccessLink)
		facts := language.Facts{
			Links:    []string{cohort.AccessLink},
			Literals: []string{prefix, cohort.Name, cohort.StartDate, rec.LearnerName, rec.EnrolmentID},
		}
		sent := a.sayDirectCustomer(nil, rec.LearnerPhone, "enrol_welcome", enrolMetaWelcome, text, facts, sayOpts{
			enrolID:      rec.EnrolmentID,
			enrolBatchID: batch.BatchID,
		})
		if !sent {
			// Leave undispatched so crash/restart + tick completes ONLY the remaining learners.
			allDone = false
			continue
		}
		rec.AccessStatus = EnrolAccessSent
		rec.AccessSentAtMs = N(a.now())
		batch.Dispatched = append(batch.Dispatched, eid)
		a.log(nil, rec.LearnerPhone, "enrol_welcome", "confirmed", map[string]any{
			"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "batchId": batch.BatchID,
		}, logMore{
			refs:  map[string]string{"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "batchId": batch.BatchID},
			notes: fmt.Sprintf("welcome and access link delivered once to verified learner %s", rec.LearnerName),
		})
	}
	if allDone {
		batch.Status = BatchCompleted
	}
}

// enrolmentsOwnerMessage handles coordinator WhatsApp commands for W2.2.
func (a *Agent) enrolmentsOwnerMessage(m messaging.InboundMessage) (bool, error) {
	if !a.enrolments() {
		return false, nil
	}
	text := strings.TrimSpace(m.Text)
	low := strings.ToLower(text)
	replyID := ""
	if m.Reply != nil {
		replyID = m.Reply.ID
	}
	st := a.enrolState()

	// 1. Import roster CSV ("import roster\n...").
	if strings.HasPrefix(low, "import roster\n") {
		idx := strings.IndexByte(text, '\n')
		rows, errs := ParseRosterCSV(text[idx+1:], a.settings.Enrolments, a.owner())
		if len(errs) > 0 {
			msgs := make([]string, len(errs))
			for i, e := range errs {
				msgs[i] = e.Error()
			}
			a.log(nil, a.owner(), "enrol_import_roster", "blocked", map[string]any{"errors": msgs}, logMore{notes: "roster CSV rejected with line-numbered errors"})
			a.sayDirectOwner(nil, a.owner(), "enrol_owner_csv_err", enrolMetaNotice, "Roster CSV rejected: "+strings.Join(msgs, "; "), language.Facts{Literals: msgs}, nil)
			return true, nil
		}
		added, updated := a.importRosterRows(rows)
		a.log(nil, a.owner(), "enrol_import_roster", "confirmed", map[string]any{"added": added, "updated": updated}, logMore{
			refs:  map[string]string{"added": itoa(int64(added)), "updated": itoa(int64(updated))},
			notes: "roster CSV imported idempotently",
		})
		a.sayDirectOwner(nil, a.owner(), "enrol_owner_roster_ok", enrolMetaNotice,
			fmt.Sprintf("Roster imported: %d new, %d already present.", added, updated), language.Facts{}, nil)
		return true, nil
	}

	// 2. Import verified payments CSV ("import payments\n...").
	if strings.HasPrefix(low, "import payments\n") {
		idx := strings.IndexByte(text, '\n')
		rows, errs := ParsePaymentsCSV(text[idx+1:], a.settings.Enrolments)
		if len(errs) > 0 {
			msgs := make([]string, len(errs))
			for i, e := range errs {
				msgs[i] = e.Error()
			}
			a.log(nil, a.owner(), "enrol_import_payments", "blocked", map[string]any{"errors": msgs}, logMore{notes: "payments CSV rejected with line-numbered errors"})
			a.sayDirectOwner(nil, a.owner(), "enrol_owner_csv_err", enrolMetaNotice, "Payments CSV rejected: "+strings.Join(msgs, "; "), language.Facts{Literals: msgs}, nil)
			return true, nil
		}
		matched, revoked := a.applyPaymentRows(rows)
		a.log(nil, a.owner(), "enrol_import_payments", "confirmed", map[string]any{"matched": matched, "revoked": revoked}, logMore{
			refs:  map[string]string{"matched": itoa(int64(matched)), "revoked": itoa(int64(revoked))},
			notes: "verified payments reconciled against roster",
		})
		a.sayDirectOwner(nil, a.owner(), "enrol_owner_payments_ok", enrolMetaNotice,
			fmt.Sprintf("Payments reconciled: %d matched, %d revocation alert(s).", matched, revoked), language.Facts{}, nil)
		return true, nil
	}

	// 3. Coordinator check & queue ("cohort check" / "cohort check <cohort_id>").
	if low == "cohort check" || strings.HasPrefix(low, "cohort check ") {
		cohortFilter := strings.TrimSpace(strings.TrimPrefix(low, "cohort check"))
		sum := a.summarizeBuckets(cohortFilter)
		var queueIDs []string
		var names []string
		for _, r := range sum.paidMissing {
			if a.store.Customer(r.LearnerPhone).OptedOut {
				continue
			}
			queueIDs = append(queueIDs, r.EnrolmentID)
			names = append(names, r.LearnerName+" ("+r.EnrolmentID+")")
		}
		batchID := ""
		if len(queueIDs) > 0 {
			b := &EnrolmentDispatchBatch{
				BatchID:      st.nextBatchID(),
				CohortID:     cohortFilter,
				EnrolmentIDs: queueIDs,
				Status:       BatchPending,
				CreatedAtMs:  a.now(),
			}
			st.Batches = append(st.Batches, b)
			batchID = b.BatchID
			a.log(nil, a.owner(), "enrol_queue", "held_for_owner", map[string]any{
				"batchId": b.BatchID, "enrolmentIds": queueIDs,
				"paidMissing": len(sum.paidMissing), "unpaidOrClaim": len(sum.unpaidOrClaim),
				"partialOrRefunded": len(sum.partialRefunded), "verifiedAndSent": len(sum.verifiedSent),
			}, logMore{
				refs:  map[string]string{"batchId": b.BatchID, "queued": itoa(int64(len(queueIDs)))},
				notes: "cohort check queued ONLY paid_missing_access learners for coordinator approval",
			})
		} else {
			a.log(nil, a.owner(), "enrol_queue", "confirmed", map[string]any{
				"paidMissing": 0, "unpaidOrClaim": len(sum.unpaidOrClaim),
				"partialOrRefunded": len(sum.partialRefunded), "verifiedAndSent": len(sum.verifiedSent),
			}, logMore{notes: "cohort check found zero verified learners waiting for access links"})
		}
		actionHint := "No verified learners waiting for access links."
		var choices []messaging.Choice
		if batchID != "" {
			actionHint = fmt.Sprintf("Queued %s: %s. Reply 'approve %s' to send access links.", batchID, strings.Join(names, ", "), batchID)
			choices = []messaging.Choice{{ID: "enrol-approve:" + batchID, Title: "Approve " + batchID}}
		}
		text := fmt.Sprintf("Cohort check: paid_missing_access=%d, unpaid_or_screenshot_claim=%d, partial_or_refunded=%d, verified_and_sent=%d. %s",
			len(sum.paidMissing), len(sum.unpaidOrClaim), len(sum.partialRefunded), len(sum.verifiedSent), actionHint)
		var off *offer
		if len(choices) > 0 {
			off = &offer{choices: choices}
		}
		a.sayDirectOwner(nil, a.owner(), "enrol_owner_digest", enrolMetaNotice, text, language.Facts{Literals: append(names, batchID)}, off)
		return true, nil
	}

	// 4. Approve dispatch batch ("approve eb-1" or button "enrol-approve:eb-1").
	approveID := ""
	if strings.HasPrefix(replyID, "enrol-approve:") {
		approveID = strings.TrimPrefix(replyID, "enrol-approve:")
	} else if g := enrolApproveRe.FindStringSubmatch(text); g != nil {
		approveID = strings.ToLower(g[1])
	}
	if approveID != "" {
		batch := st.batchByID(approveID)
		if batch == nil || batch.Status != BatchPending {
			a.log(nil, a.owner(), "enrol_batch_approve", "blocked", map[string]any{"batchId": approveID}, logMore{
				refs:  map[string]string{"batchId": approveID},
				notes: "no pending enrolment batch with that ID",
			})
			return true, nil
		}
		batch.Status = BatchApproved
		batch.ApprovedAtMs = N(a.now())
		a.log(nil, a.owner(), "enrol_batch_approve", "confirmed", map[string]any{"batchId": batch.BatchID, "enrolmentIds": batch.EnrolmentIDs}, logMore{
			refs:  map[string]string{"batchId": batch.BatchID},
			notes: "coordinator approved dispatch batch; queued for crash-safe delivery on next tick",
		})
		return true, nil
	}

	// 5. Coordinator marks refund ("refund e-1" or "refund +91...").
	if g := enrolRefundRe.FindStringSubmatch(text); g != nil {
		key := g[1]
		rec := st.byID(key)
		if rec == nil {
			for _, r := range st.Records {
				if r.LearnerPhone == key || r.PaymentRef == key {
					rec = r
					break
				}
			}
		}
		if rec != nil {
			a.markEnrolmentRefunded(rec, "coordinator_command")
		}
		return true, nil
	}

	return false, nil
}

// enrolmentsLearnerMessage handles learner messages (including "I paid" + screenshot claims).
func (a *Agent) enrolmentsLearnerMessage(m messaging.InboundMessage, in intent) (bool, error) {
	if !a.enrolments() {
		return false, nil
	}
	phone := m.From
	st := a.enrolState()
	recs := st.forPhone(phone)
	low := strings.ToLower(strings.TrimSpace(m.Text))
	isClaim := m.Image || in.Kind == "paid" || strings.Contains(low, "paid") || strings.Contains(low, "link") || strings.Contains(low, "screenshot") || strings.Contains(low, "access")

	if !isClaim {
		return false, nil
	}
	var rec *EnrolmentRecord
	if len(recs) > 0 {
		rec = recs[len(recs)-1]
	} else {
		// Create a tracked unpaid claim record under the first cohort so the coordinator sees it clearly.
		cohortID := a.settings.Enrolments.Cohorts[0].CohortID
		rec = &EnrolmentRecord{
			EnrolmentID:   st.nextEnrolmentID(),
			CohortID:      cohortID,
			LearnerName:   phone,
			LearnerPhone:  phone,
			Source:        "whatsapp",
			PaymentStatus: EnrolPayUnpaid,
			AccessStatus:  EnrolAccessBlockedClaim,
		}
		st.Records = append(st.Records, rec)
	}
	// HARD INVARIANT: never unlock or set verified_paid from learner text or screenshot.
	if rec.PaymentStatus != EnrolPayVerified {
		via := "text"
		if m.Image {
			via = "screenshot"
		}
		note := strings.TrimSpace(m.Text)
		if note == "" {
			note = "payment screenshot"
		}
		rec.AccessStatus = EnrolAccessBlockedClaim
		rec.ClaimNote = note
		rec.ClaimAtMs = N(a.now())
		a.log(nil, phone, "enrol_claim_blocked", "blocked", map[string]any{
			"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "via": via, "paymentStatus": rec.PaymentStatus,
		}, logMore{
			refs:  map[string]string{"enrolmentId": rec.EnrolmentID, "cohortId": rec.CohortID, "via": via},
			notes: "learner claimed payment (" + via + ") with no verified payment on record; access link blocked and coordinator alerted",
		})
		a.sayDirectCustomer(nil, phone, "enrol_claim_wait", enrolMetaNotice,
			fmt.Sprintf("We cannot verify your payment for %s from a message or screenshot. We have alerted the coordinator to check the payment record.", rec.CohortID),
			language.Facts{Literals: []string{rec.CohortID}}, sayOpts{enrolID: rec.EnrolmentID})
		a.sayDirectOwner(nil, phone, "enrol_owner_claim", enrolMetaNotice,
			fmt.Sprintf("Unverified payment claim (%s) from %s (%s, %s, status=%s): %s. Access link was NOT sent.",
				via, rec.LearnerName, rec.EnrolmentID, rec.CohortID, rec.PaymentStatus, note),
			language.Facts{Literals: []string{via, rec.LearnerName, rec.EnrolmentID, rec.CohortID, rec.PaymentStatus, note}}, nil)
		return true, nil
	}

	if rec.AccessStatus == EnrolAccessSent {
		a.sayDirectCustomer(nil, phone, "enrol_already_delivered", enrolMetaNotice,
			fmt.Sprintf("Your access link for %s was already sent earlier.", rec.CohortID),
			language.Facts{Literals: []string{rec.CohortID}}, sayOpts{enrolID: rec.EnrolmentID})
		return true, nil
	}

	// Verified paid, waiting on coordinator approval queue.
	a.sayDirectCustomer(nil, phone, "enrol_waiting_coordinator", enrolMetaNotice,
		fmt.Sprintf("Your payment for %s is verified. Your access link will be sent as soon as the coordinator approves the dispatch queue.", rec.CohortID),
		language.Facts{Literals: []string{rec.CohortID}}, sayOpts{enrolID: rec.EnrolmentID})
	return true, nil
}
