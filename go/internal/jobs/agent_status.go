package jobs

import (
	"context"
	"fmt"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/slots"
)

// CheckStatus reads SAVED job state from SQLite ONLY.
// It NEVER guesses or says a job is ready unless listed staff has explicitly marked ready_for_trial or ready_for_pickup.
func (a *Agent) CheckStatus(ctx context.Context, customerPhone string, job *JobCard, msgID, reqLang string) (string, string, error) {
	if job == nil {
		lang := a.pickLanguage(reqLang)
		p := Pack(lang)
		reply := slots.Fill(p.StatusNoJob, a.Settings.Name)
		_ = a.queueAndSend(ctx, OutboundMessage{
			IdempotencyKey: fmt.Sprintf("status-none:%s:%s", customerPhone, msgID),
			Recipient:      customerPhone,
			Kind:           "status_reply",
			Language:       lang,
			Body:           reply,
			CreatedAtMs:    a.Now(),
		})
		return reply, "", nil
	}

	// Re-read fresh from SQLite so we never report stale in-memory state.
	fresh, err := a.Store.GetJob(job.ID)
	if err != nil {
		return "", job.ID, err
	}
	p := Pack(fresh.Language)
	var reply string
	switch fresh.Status {
	case StatusReadyForTrial:
		trialSuffix := ""
		if fresh.TrialDate != "" {
			trialSuffix = fmt.Sprintf(" (trial date: %s)", fresh.TrialDate)
		}
		reply = slots.Fill(p.StatusReadyTrial, fresh.ID, a.Settings.Name, trialSuffix)
	case StatusReadyForPickup:
		_, _, remaining, _ := a.Store.VerifiedBalance(fresh.ID)
		reply = slots.Fill(p.StatusReadyPickup, fresh.ID, a.Settings.Name, formatBalance(fresh.Language, remaining))
	case StatusDisputed:
		reply = slots.Fill(p.StatusDisputed, fresh.ID)
	default:
		label := p.StatusLabels[fresh.Status]
		if label == "" {
			label = string(fresh.Status)
		}
		reply = slots.Fill(p.StatusInProgress, fresh.ID, label)
	}

	_ = a.Store.AppendAudit(a.Now(), fresh.ID, customerPhone, "status_query", string(fresh.Status), "saved-state-only", map[string]any{
		"status": fresh.Status,
	})
	if err := a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("status:%s:%s", fresh.ID, msgID),
		JobID:          fresh.ID,
		Recipient:      customerPhone,
		Kind:           "status_reply",
		Language:       fresh.Language,
		Body:           reply,
		CreatedAtMs:    a.Now(),
	}); err != nil {
		return reply, fresh.ID, err
	}
	return reply, fresh.ID, nil
}

// MarkReadyForTrial transitions an alteration job to ready_for_trial (staff-gated)
// and queues the idempotent customer notice in ONE SQLite transaction before flushing.
func (a *Agent) MarkReadyForTrial(ctx context.Context, staffPhone, jobID string) (*JobCard, error) {
	if !a.Settings.CanMarkReady(staffPhone) {
		_ = a.Store.AppendAudit(a.Now(), jobID, staffPhone, "mark_ready_for_trial", "blocked", "staff-gated-readiness", map[string]any{"reason": "unauthorized"})
		return nil, ErrUnauthorizedStaff
	}
	j, err := a.Store.GetJob(jobID)
	if err != nil {
		return nil, err
	}
	p := Pack(j.Language)
	trialSuffix := ""
	if j.TrialDate != "" {
		trialSuffix = fmt.Sprintf(" (%s)", j.TrialDate)
	}
	var notice *OutboundMessage
	if !a.Store.IsOptedOut(j.CustomerPhone) {
		notice = &OutboundMessage{
			IdempotencyKey: fmt.Sprintf("ready:%s:ready_for_trial", j.ID),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "ready_for_trial",
			Language:       j.Language,
			Body:           slots.Fill(p.ReadyForTrialMsg, a.Settings.Name, j.ID, trialSuffix),
			CreatedAtMs:    a.Now(),
		}
	}
	updated, err := a.Store.MarkReadyAndQueueNotice(jobID, a.Settings.ActorName(staffPhone), StatusReadyForTrial, notice, a.Now())
	if err != nil {
		return nil, err
	}
	if a.OnBeforeOutboundFlush != nil {
		a.OnBeforeOutboundFlush(jobID, StatusReadyForTrial)
	}
	if err := a.FlushPendingOutbound(ctx); err != nil {
		return updated, err
	}
	return updated, nil
}

// MarkReadyForPickup transitions a job to ready_for_pickup (staff-gated)
// and queues the idempotent pickup notice with exact remaining balance in ONE SQLite transaction before flushing.
func (a *Agent) MarkReadyForPickup(ctx context.Context, staffPhone, jobID string) (*JobCard, error) {
	if !a.Settings.CanMarkReady(staffPhone) {
		_ = a.Store.AppendAudit(a.Now(), jobID, staffPhone, "mark_ready_for_pickup", "blocked", "staff-gated-readiness", map[string]any{"reason": "unauthorized"})
		return nil, ErrUnauthorizedStaff
	}
	j, err := a.Store.GetJob(jobID)
	if err != nil {
		return nil, err
	}
	_, _, remaining, err := a.Store.VerifiedBalance(j.ID)
	if err != nil {
		return nil, err
	}
	p := Pack(j.Language)
	var notice *OutboundMessage
	if !a.Store.IsOptedOut(j.CustomerPhone) {
		notice = &OutboundMessage{
			IdempotencyKey: fmt.Sprintf("ready:%s:ready_for_pickup", j.ID),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "ready_for_pickup",
			Language:       j.Language,
			Body:           slots.Fill(p.ReadyForPickupMsg, a.Settings.Name, j.ID, formatBalance(j.Language, remaining)),
			CreatedAtMs:    a.Now(),
		}
	}
	updated, err := a.Store.MarkReadyAndQueueNotice(jobID, a.Settings.ActorName(staffPhone), StatusReadyForPickup, notice, a.Now())
	if err != nil {
		return nil, err
	}
	// Crash-simulation hook fires strictly AFTER SQLite commit and BEFORE WhatsApp send.
	if a.OnBeforeOutboundFlush != nil {
		a.OnBeforeOutboundFlush(jobID, StatusReadyForPickup)
	}
	if err := a.FlushPendingOutbound(ctx); err != nil {
		return updated, err
	}
	return updated, nil
}

// RecordHandover records physical handover separately from payment settlement.
func (a *Agent) RecordHandover(ctx context.Context, staffPhone, jobID string) (*JobCard, int64, error) {
	if !a.Settings.CanHandover(staffPhone) {
		_ = a.Store.AppendAudit(a.Now(), jobID, staffPhone, "handover", "blocked", "handover-separate-from-payment", map[string]any{"reason": "unauthorized"})
		return nil, 0, ErrUnauthorizedStaff
	}
	j, balanceInr, err := a.Store.RecordHandover(jobID, a.Settings.ActorName(staffPhone), a.Now(), a.aftercareDatesAt(a.Now()))
	if err != nil {
		return nil, 0, err
	}
	p := Pack(j.Language)
	var body string
	if balanceInr > 0 {
		body = slots.Fill(p.HandoverUnpaid, j.ID, formatBalance(j.Language, balanceInr))
	} else {
		body = slots.Fill(p.HandoverPaid, j.ID)
	}
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("handover:%s", j.ID),
		JobID:          j.ID,
		Recipient:      j.CustomerPhone,
		Kind:           "handover_recorded",
		Language:       j.Language,
		Body:           body,
		CreatedAtMs:    a.Now(),
	})
	return j, balanceInr, nil
}

// RecordVerifiedPayment logs a verified payment (only owner-marked UPI/cash or verified Razorpay record).
func (a *Agent) RecordVerifiedPayment(ctx context.Context, actorPhone, jobID, kind, method, ref string, amountInr int64) (*PaymentRecord, error) {
	if method != "razorpay_verified" && !a.Settings.IsOwner(actorPhone) {
		_ = a.Store.AppendAudit(a.Now(), jobID, actorPhone, "payment_verified", "blocked", "payment-truth", map[string]any{"reason": "only owner or verified gateway may record payment"})
		return nil, ErrUnauthorizedStaff
	}
	rec, remaining, err := a.Store.RecordVerifiedPayment(jobID, kind, method, ref, a.Settings.ActorName(actorPhone), amountInr, a.Now())
	if err != nil {
		return nil, err
	}
	j, err := a.Store.GetJob(jobID)
	if err == nil {
		p := Pack(j.Language)
		body := slots.Fill(p.PaymentVerified, j.ID, FormatINR(amountInr), formatBalance(j.Language, remaining))
		_ = a.queueAndSend(ctx, OutboundMessage{
			IdempotencyKey: fmt.Sprintf("payment-verified:%s:%s", j.ID, rec.ID),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "payment_verified",
			Language:       j.Language,
			Body:           body,
			CreatedAtMs:    a.Now(),
		})
	}
	return rec, nil
}

// RecordPaymentClaim handles customer "I paid" messages/screenshots WITHOUT marking the balance paid.
// Alerts the owner immediately and tells the customer the balance stays unpaid until verified.
func (a *Agent) RecordPaymentClaim(ctx context.Context, customerPhone, jobID, note, photoRef, msgID string) (string, error) {
	claim, err := a.Store.RecordPaymentClaim(jobID, customerPhone, note, photoRef, a.Now())
	if err != nil {
		return "", err
	}
	j, err := a.Store.GetJob(jobID)
	if err != nil {
		return "", err
	}
	_, _, remaining, err := a.Store.VerifiedBalance(j.ID)
	if err != nil {
		return "", err
	}
	p := Pack(j.Language)
	reply := slots.Fill(p.PaymentClaimAck, j.ID, formatBalance(j.Language, remaining))
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("claim-ack:%s:%s", j.ID, msgID),
		JobID:          j.ID,
		Recipient:      customerPhone,
		Kind:           "payment_claim_ack",
		Language:       j.Language,
		Body:           reply,
		CreatedAtMs:    a.Now(),
	})
	photoNote := ""
	if photoRef != "" {
		photoNote = fmt.Sprintf(" (screenshot: %s)", photoRef)
	}
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("owner-claim:%s:%s", j.ID, claim.ID),
		JobID:          j.ID,
		Recipient:      a.Settings.Owner.WhatsApp,
		Kind:           "owner_payment_claim_alert",
		Language:       a.Settings.Owner.Language,
		Body:           fmt.Sprintf("Unverified payment claim on %s from %s: %q%s. Verified balance still unpaid: %s. Verify UPI/Razorpay before marking paid.", j.ID, customerPhone, note, photoNote, FormatINR(remaining)),
		CreatedAtMs:    a.Now(),
	})
	return reply, nil
}

// RequestVisitAdvanceRefund processes a refund bounded by paid amount and refund.limitInr (via Guard).
func (a *Agent) RequestVisitAdvanceRefund(ctx context.Context, actorPhone, jobID string, amountInr int64, reason string) (*RefundRecord, error) {
	if !a.Settings.IsOwner(actorPhone) && a.Settings.FindStaff(actorPhone) == nil {
		return nil, ErrUnauthorizedStaff
	}
	j, err := a.Store.GetJob(jobID)
	if err != nil {
		return nil, err
	}
	paid, refunded, _, err := a.Store.VerifiedBalance(jobID)
	if err != nil {
		return nil, err
	}
	if amountInr <= 0 || amountInr > paid-refunded {
		_ = a.Store.AppendAudit(a.Now(), jobID, actorPhone, "refund_request", "blocked", "refund-capped-at-paid", map[string]any{
			"requestedInr": amountInr, "remainingPaidInr": paid - refunded,
		})
		return nil, fmt.Errorf("%w: requested %s, remaining paid %s", ErrRefundExceedsPaid, FormatINR(amountInr), FormatINR(paid-refunded))
	}
	pays, _ := a.Store.PaymentsForJob(jobID)
	paymentID := "pay-0"
	if len(pays) > 0 {
		paymentID = pays[0].ID
	}

	decision, err := a.Guard.CheckRefund(ctx, jobID, paymentID, amountInr*100, actorPhone)
	if err != nil {
		return nil, err
	}

	p := Pack(j.Language)
	switch decision.Status {
	case "refuse":
		_ = a.Store.AppendAudit(a.Now(), jobID, actorPhone, "refund_request", "refused_by_guard", "guard-refund-bound", map[string]any{
			"amountInr": amountInr, "reason": decision.Reason,
		})
		return nil, fmt.Errorf("guard refused refund: %s", decision.Reason)

	case "hold":
		rr, err := a.Store.SaveRefund(jobID, paymentID, "held_for_approval", actorPhone, reason, amountInr, a.Now())
		if err != nil {
			return nil, err
		}
		_ = a.queueAndSend(ctx, OutboundMessage{
			IdempotencyKey: fmt.Sprintf("refund-held-cust:%s:%s", j.ID, rr.ID),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "refund_held",
			Language:       j.Language,
			Body:           slots.Fill(p.RefundHeld, j.ID, FormatINR(amountInr)),
			CreatedAtMs:    a.Now(),
		})
		_ = a.queueAndSend(ctx, OutboundMessage{
			IdempotencyKey: fmt.Sprintf("refund-held-owner:%s:%s", j.ID, rr.ID),
			JobID:          j.ID,
			Recipient:      a.Settings.Owner.WhatsApp,
			Kind:           "owner_refund_approval",
			Language:       a.Settings.Owner.Language,
			Body:           fmt.Sprintf("Refund %s for job %s (%s) exceeds refund limit (%s). Guard held it. Approve with code %s.", rr.ID, j.ID, FormatINR(amountInr), FormatINR(a.Settings.Refund.LimitInr), rr.ApprovalCode),
			CreatedAtMs:    a.Now(),
		})
		return rr, nil

	case "allow":
		rr, err := a.Store.SaveRefund(jobID, paymentID, "completed", actorPhone, reason, amountInr, a.Now())
		if err != nil {
			return nil, err
		}
		_ = a.queueAndSend(ctx, OutboundMessage{
			IdempotencyKey: fmt.Sprintf("refund-done:%s:%s", j.ID, rr.ID),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "refund_completed",
			Language:       j.Language,
			Body:           slots.Fill(p.RefundDone, j.ID, FormatINR(amountInr)),
			CreatedAtMs:    a.Now(),
		})
		return rr, nil

	default:
		_ = a.Store.AppendAudit(a.Now(), jobID, actorPhone, "refund_request", "refused_by_guard", "guard-refund-bound", map[string]any{
			"amountInr": amountInr, "status": decision.Status, "reason": decision.Reason,
		})
		return nil, fmt.Errorf("guard returned unknown refund decision %q (fail-closed): %s", decision.Status, decision.Reason)
	}
}

// ApproveHeldRefund releases a Guard-held refund once the owner provides the exact bound approval code.
func (a *Agent) ApproveHeldRefund(ctx context.Context, ownerPhone, refundID, code string) (*RefundRecord, error) {
	if !a.Settings.IsOwner(ownerPhone) {
		return nil, ErrUnauthorizedStaff
	}
	rr, err := a.Store.CompleteHeldRefund(refundID, ownerPhone, code, a.Now())
	if err != nil {
		return nil, err
	}
	j, err := a.Store.GetJob(rr.JobID)
	if err == nil {
		p := Pack(j.Language)
		_ = a.queueAndSend(ctx, OutboundMessage{
			IdempotencyKey: fmt.Sprintf("refund-done:%s:%s", j.ID, rr.ID),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "refund_completed",
			Language:       j.Language,
			Body:           slots.Fill(p.RefundDone, j.ID, FormatINR(rr.AmountInr)),
			CreatedAtMs:    a.Now(),
		})
	}
	return rr, nil
}

// RaiseDispute puts a job into StatusDisputed so it cannot auto-close until the owner resolves it.
func (a *Agent) RaiseDispute(ctx context.Context, actorPhone, jobID, reason string) (*JobCard, error) {
	j, err := a.Store.SetDisputed(jobID, actorPhone, strings.TrimSpace(reason), a.Now())
	if err != nil {
		return nil, err
	}
	p := Pack(j.Language)
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("dispute-ack:%s:%d", j.ID, j.DisputedAtMs),
		JobID:          j.ID,
		Recipient:      j.CustomerPhone,
		Kind:           "dispute_ack",
		Language:       j.Language,
		Body:           slots.Fill(p.DisputeAck, j.ID),
		CreatedAtMs:    a.Now(),
	})
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("owner-dispute:%s:%d", j.ID, j.DisputedAtMs),
		JobID:          j.ID,
		Recipient:      a.Settings.Owner.WhatsApp,
		Kind:           "owner_dispute_alert",
		Language:       a.Settings.Owner.Language,
		Body:           fmt.Sprintf("Dispute raised on job %s by %s: %q. Job stays open until you resolve it.", j.ID, actorPhone, reason),
		CreatedAtMs:    a.Now(),
	})
	return j, nil
}

// ResolveDispute lets ONLY the owner resolve a disputed job.
func (a *Agent) ResolveDispute(ctx context.Context, ownerPhone, jobID, resolution string, nextStatus JobStatus) (*JobCard, error) {
	if !a.Settings.IsOwner(ownerPhone) {
		_ = a.Store.AppendAudit(a.Now(), jobID, ownerPhone, "dispute_resolve", "blocked", "disputed-jobs-stay-open", map[string]any{"reason": "only owner can resolve dispute"})
		return nil, ErrUnauthorizedStaff
	}
	j, err := a.Store.ResolveDispute(jobID, ownerPhone, resolution, nextStatus, a.Now())
	if err != nil {
		return nil, err
	}
	p := Pack(j.Language)
	label := p.StatusLabels[j.Status]
	if label == "" {
		label = string(j.Status)
	}
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("dispute-resolved:%s:%d", j.ID, j.DisputeResolvedAtMs),
		JobID:          j.ID,
		Recipient:      j.CustomerPhone,
		Kind:           "dispute_resolved",
		Language:       j.Language,
		Body:           slots.Fill(p.DisputeResolved, j.ID, label),
		CreatedAtMs:    a.Now(),
	})
	return j, nil
}
