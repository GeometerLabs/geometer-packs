package jobs

import (
	"context"
	"fmt"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/discounts"
	"github.com/GeometerLabs/agents/go/internal/slots"
)

// SubmitEstimate lets listed staff or the owner submit a versioned estimate (est-v1)
// or extra-parts revision (est-v2). Adding parts supersedes prior estimates, invalidates
// prior customer approval, and sends a fresh approval card bound to (job_id, version, exact_total_inr).
func (a *Agent) SubmitEstimate(ctx context.Context, actorPhone, jobID string, items []EstimateItem, notes, trialDate string, isExtraWork bool) (*Estimate, error) {
	if !a.Settings.CanEstimate(actorPhone) {
		_ = a.Store.AppendAudit(a.Now(), jobID, actorPhone, "estimate_submit", "blocked", "staff-gated-estimate", map[string]any{"reason": "unauthorized"})
		return nil, ErrUnauthorizedStaff
	}
	est, job, err := a.Store.SaveEstimate(jobID, a.Settings.ActorName(actorPhone), items, notes, trialDate, isExtraWork, a.Now())
	if err != nil {
		return nil, err
	}

	p := Pack(job.Language)
	lines := formatEstimateLines(est.Items)
	totalStr := FormatINR(est.TotalInr)
	var body string
	kind := "estimate_sent"
	if job.Status == StatusExtraWorkPending {
		kind = "extra_work_estimate"
		body = slots.Fill(p.ExtraWorkCard, job.ID, est.Version, lines, totalStr)
	} else {
		trialPart := ""
		if est.TrialDate != "" {
			trialPart = fmt.Sprintf(" Trial date: %s.", est.TrialDate)
		}
		body = slots.Fill(p.EstimateCard, job.ID, est.Version, lines, totalStr, trialPart)
	}

	out := OutboundMessage{
		IdempotencyKey: fmt.Sprintf("estimate:%s:%s", job.ID, est.Version),
		JobID:          job.ID,
		Recipient:      job.CustomerPhone,
		Kind:           kind,
		Language:       job.Language,
		Body:           body,
		Buttons:        estimateButtons(job, est.Version, est.TotalInr),
		CreatedAtMs:    a.Now(),
	}
	if err := a.queueAndSend(ctx, out); err != nil {
		return est, err
	}
	return est, nil
}

// ApproveEstimate records explicit customer approval strictly bound to (job_id, version, exact_total_inr).
func (a *Agent) ApproveEstimate(ctx context.Context, customerPhone, jobID, version string, expectedTotalInr int64) (*Estimate, *JobCard, error) {
	est, job, err := a.Store.ApproveEstimate(jobID, customerPhone, version, expectedTotalInr, a.Now())
	if err != nil {
		return nil, nil, err
	}
	p := Pack(job.Language)
	body := slots.Fill(p.EstimateApproved, job.ID, est.Version, FormatINR(est.TotalInr))
	out := OutboundMessage{
		IdempotencyKey: fmt.Sprintf("est-approved:%s:%s", job.ID, est.Version),
		JobID:          job.ID,
		Recipient:      job.CustomerPhone,
		Kind:           "estimate_approved",
		Language:       job.Language,
		Body:           body,
		CreatedAtMs:    a.Now(),
	}
	_ = a.queueAndSend(ctx, out)
	return est, job, nil
}

func (a *Agent) handleCustomerApprove(ctx context.Context, from, jobID, version string, expectedTotalInr int64, msgID string) (InboundResult, error) {
	est, job, err := a.ApproveEstimate(ctx, from, jobID, version, expectedTotalInr)
	if err != nil {
		j, jerr := a.Store.GetJob(jobID)
		if jerr == nil {
			p := Pack(j.Language)
			reply := slots.Fill(p.EstimateMismatch, j.ID, j.CurrentEstimateVersion, FormatINR(j.EstimateTotalInr))
			_ = a.queueAndSend(ctx, OutboundMessage{
				IdempotencyKey: fmt.Sprintf("est-mismatch:%s:%s", j.ID, msgID),
				JobID:          j.ID,
				Recipient:      from,
				Kind:           "estimate_mismatch",
				Language:       j.Language,
				Body:           reply,
				CreatedAtMs:    a.Now(),
			})
			return InboundResult{Action: "estimate_mismatch", JobID: j.ID, Reply: reply}, err
		}
		return InboundResult{}, err
	}
	p := Pack(job.Language)
	return InboundResult{
		Action: "estimate_approved",
		JobID:  job.ID,
		Reply:  slots.Fill(p.EstimateApproved, job.ID, est.Version, FormatINR(est.TotalInr)),
	}, nil
}

func (a *Agent) handleCustomerDecline(ctx context.Context, from, jobID, version, msgID string) (InboundResult, error) {
	job, err := a.Store.DeclineEstimate(jobID, from, version, a.Now())
	if err != nil {
		return InboundResult{}, err
	}
	p := Pack(job.Language)
	reply := slots.Fill(p.EstimateDeclined, job.ID, version)
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("est-declined:%s:%s:%s", job.ID, version, msgID),
		JobID:          job.ID,
		Recipient:      from,
		Kind:           "estimate_declined",
		Language:       job.Language,
		Body:           reply,
		CreatedAtMs:    a.Now(),
	})
	_ = a.queueAndSend(ctx, OutboundMessage{
		IdempotencyKey: fmt.Sprintf("owner-est-declined:%s:%s", job.ID, version),
		JobID:          job.ID,
		Recipient:      a.Settings.Owner.WhatsApp,
		Kind:           "owner_alert",
		Language:       a.Settings.Owner.Language,
		Body:           fmt.Sprintf("Customer declined %s for job %s.", version, job.ID),
		CreatedAtMs:    a.Now(),
	})
	return InboundResult{Action: "estimate_declined", JobID: job.ID, Reply: reply}, nil
}

// EvaluateDiscount delegates discount decisions to the shared internal/discounts package.
func (a *Agent) EvaluateDiscount(jobID, serviceID string, qty, offeredInr int64) (discounts.Outcome, *discounts.Deal, error) {
	if a.Settings.Discounts == nil || !a.Settings.Estimate.AllowDiscounts {
		return discounts.Outcome{
			Kind:    discounts.NoFloor,
			RuleID:  discounts.RuleID,
			Verdict: "block",
			Reason:  "Discounts are not enabled for this shop.",
		}, nil, nil
	}
	svc := a.Settings.FindService(serviceID)
	if svc == nil || svc.BasePriceInr <= 0 {
		return discounts.Outcome{
			Kind:    discounts.NoFloor,
			RuleID:  discounts.RuleID,
			Verdict: "block",
			Reason:  fmt.Sprintf("Service %q has no approved list price.", serviceID),
		}, nil, nil
	}
	ask := discounts.Ask{
		Item:       svc.ID,
		Name:       svc.Name,
		Qty:        qty,
		ListInr:    svc.BasePriceInr,
		OfferedInr: offeredInr,
	}
	outcome := discounts.Decide(a.Settings.Discounts, a.Settings.Discounts.CapsOf(), ask)
	if outcome.Kind == discounts.WithinCap || outcome.Kind == discounts.AskOwner {
		deal := discounts.NewDeal(jobID, ask, outcome, 0, a.Now())
		if outcome.Kind == discounts.WithinCap {
			deal.State = discounts.Agreed
			deal.By = "agent"
		} else {
			deal.State = discounts.Asked
			deal.By = "owner"
		}
		if err := a.Store.SaveDiscount(jobID, deal, a.Now()); err != nil {
			return outcome, nil, err
		}
		return outcome, &deal, nil
	}
	_ = a.Store.AppendAudit(a.Now(), jobID, "agent", discounts.Action, "blocked", discounts.RuleID, map[string]any{
		"item": serviceID, "offeredInr": offeredInr, "reason": outcome.Reason,
	})
	return outcome, nil, nil
}

func estimateButtons(job *JobCard, version string, totalInr int64) []OutboundButton {
	p := Pack(job.Language)
	return []OutboundButton{
		{ID: fmt.Sprintf("approve:%s:%s:%d", job.ID, version, totalInr), Label: fmt.Sprintf("%s %s", p.BtnApprove, FormatINR(totalInr))},
		{ID: fmt.Sprintf("decline:%s:%s", job.ID, version), Label: p.BtnDecline},
		{ID: fmt.Sprintf("talk_owner:%s", job.ID), Label: p.BtnTalkOwner},
	}
}

func fillEstimateReminder(p WordPack, jobID, version string, totalInr int64) string {
	return strings.TrimSpace(slots.Fill(p.EstimateReminder, jobID, version, FormatINR(totalInr)))
}
