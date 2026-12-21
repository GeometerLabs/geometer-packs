package main

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/GeometerLabs/agents/go/internal/refunddesk"
	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

const (
	// 2026-12-15 10:00:00 UTC
	refundDeskT0Ms      int64 = 1797328800000
	refundApprovalTTL   int64 = 60 // 60 seconds
	refundOrderID             = "ord-100"
	refundTicketID            = "tkt-100"
	refundOrderPaidMin  int64 = 10000 // INR 100.00 (exceeds auto cap 50.00 -> requires reviewer approval)
	refundAutoCapMin    int64 = 5000
	refundReviewerID          = "reviewer:priya"
	refundRequesterID         = "support:anita"
)

type refundGateway struct {
	mu                 sync.Mutex
	order              refunddesk.UpstreamOrderState
	dropNextAck        bool
	payoutCalls        int
	totalRefundedMinor int64
	callSeq            int
}

func newRefundGateway() *refundGateway {
	return &refundGateway{
		order: refunddesk.UpstreamOrderState{
			OrderID:       refundOrderID,
			Currency:      "INR",
			PaidMinor:     refundOrderPaidMin,
			PurchasedAtMs: refundDeskT0Ms - 2*24*60*60*1000,
			PlanTier:      "standard",
		},
	}
}

func (g *refundGateway) LookupOrder(_ context.Context, orderID, _ string) (refunddesk.UpstreamOrderState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if orderID != g.order.OrderID {
		return refunddesk.UpstreamOrderState{}, refunddesk.ErrOrderNotFound
	}
	cp := g.order
	cp.ExternalRefundRefs = append([]string(nil), g.order.ExternalRefundRefs...)
	return cp, nil
}

func (g *refundGateway) ExecutePayout(_ context.Context, req refunddesk.PayoutRequest) (refunddesk.PayoutReceipt, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.callSeq++
	g.payoutCalls++
	g.totalRefundedMinor += req.AmountMinor
	ref := fmt.Sprintf("rfnd_gw_%d", g.callSeq)
	if g.dropNextAck {
		g.dropNextAck = false
		// Gateway committed the refund on the provider side, then reply was lost!
		// Upstream billing state does NOT yet reflect the ref until reconciliation.
		return refunddesk.PayoutReceipt{}, refunddesk.ErrLostAcknowledgement
	}
	g.order.RefundedMinor += req.AmountMinor
	g.order.ExternalRefundRefs = append(g.order.ExternalRefundRefs, ref)
	return refunddesk.PayoutReceipt{UpstreamRef: ref, Status: "succeeded"}, nil
}

// refundDeskWorld drives the REAL internal/refunddesk Desk + SQLite Ledger under geo/2 DPOR.
type refundDeskWorld struct {
	bug string

	trialDir string
	ledger   *refunddesk.Ledger
	desk     *refunddesk.Desk
	gw       *refundGateway
	nowMs    int64

	approvalRequested bool
	approvalID        string
	approvalExpiresMs int64
	reviewerDecided   bool
	reviewerApproved  bool
	timerExpired      bool
	supportExecuted   bool
	webhookExecuted   bool
}

func newRefundDeskWorld(bug string) *refundDeskWorld {
	return &refundDeskWorld{bug: bug}
}

func (w *refundDeskWorld) cleanup() {
	if w.ledger != nil {
		_ = w.ledger.Close()
		w.ledger = nil
	}
	if w.trialDir != "" {
		_ = os.RemoveAll(w.trialDir)
		w.trialDir = ""
	}
}

func (w *refundDeskWorld) Reset(_ geocontracts.ExecutionContext) error {
	w.cleanup()

	dir, err := os.MkdirTemp("", "geo-refunddesk-trial-*")
	if err != nil {
		return err
	}
	w.trialDir = dir
	w.nowMs = refundDeskT0Ms

	w.approvalRequested = false
	w.approvalID = ""
	w.approvalExpiresMs = 0
	w.reviewerDecided = false
	w.reviewerApproved = false
	w.timerExpired = false
	w.supportExecuted = false
	w.webhookExecuted = false

	ledger, err := refunddesk.OpenLedger(dir)
	if err != nil {
		return err
	}
	w.ledger = ledger
	w.gw = newRefundGateway()

	desk := refunddesk.NewDesk(refunddesk.DeskConfig{
		CompanyName:        "Geometer Refund Desk",
		LiveMoneyMovement:  true,
		ApprovalTTLSeconds: refundApprovalTTL,
		AllowedReviewers:   []string{refundReviewerID},
	}, ledger, w.gw, w.gw)
	desk.NowMs = func() int64 { return w.nowMs }
	if w.bug == "skip-idempotency" {
		desk.SkipIdempotencyCheck = true
	}
	w.desk = desk

	_, err = desk.Policies.UpsertPolicy(refunddesk.Policy{
		PolicyID:                  "pol-standard",
		Version:                   "1.0",
		EffectiveFromMs:           refundDeskT0Ms - 30*24*60*60*1000,
		ReturnWindowDays:          30,
		AutoCapMinor:              refundAutoCapMin,
		Currency:                  "INR",
		EligibleReasons:           []string{"damaged", "duplicate"},
		NonRefundableTiers:        []string{"final_sale"},
		AllowSplitRefundAndCredit: false,
	})
	return err
}

func (w *refundDeskWorld) ticketReq() refunddesk.TicketRequest {
	return refunddesk.TicketRequest{
		TicketID:        refundTicketID,
		OrderID:         refundOrderID,
		Action:          refunddesk.ActionRefund,
		RequestedMinor:  refundOrderPaidMin,
		Currency:        "INR",
		Reason:          "damaged",
		PlanTier:        "standard",
		PurchaseAtMs:    refundDeskT0Ms - 2*24*60*60*1000,
		TicketCreatedMs: refundDeskT0Ms,
		RequestedBy:     refundRequesterID,
	}
}

func (w *refundDeskWorld) fpApproval() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("ticket", refundTicketID),
		geoadapter.ReadWriteStr("approval", refundTicketID),
		geoadapter.ReadWriteStr("clock", "desk"),
	}
}

func (w *refundDeskWorld) fpExecute() []geocontracts.Footprint {
	return []geocontracts.Footprint{
		geoadapter.ReadWriteStr("order", refundOrderID),
		geoadapter.ReadWriteStr("ticket", refundTicketID),
		geoadapter.ReadWriteStr("approval", refundTicketID),
		geoadapter.ReadWriteStr("gateway", refundOrderID),
		geoadapter.ReadWriteStr("clock", "desk"),
	}
}

func (w *refundDeskWorld) Offer() geoadapter.Offer {
	var el []geocontracts.Alternative
	if !w.approvalRequested {
		el = append(el, geoadapter.Ordinary(
			"support/request-approval",
			"support",
			geoadapter.Op(geocontracts.BoundarySql, "refunddesk.request_approval"),
			w.fpApproval(),
		))
		return geoadapter.Offer{Trigger: "request reviewer approval for over-cap refund", Eligible: el}
	}

	if !w.reviewerDecided {
		el = append(el, geoadapter.Ordinary(
			"reviewer/approve",
			"reviewer",
			geoadapter.Op(geocontracts.BoundarySql, "refunddesk.decide_approval"),
			w.fpApproval(),
			"support/request-approval",
		))
	}

	if !w.timerExpired {
		el = append(el, geoadapter.TimerAlternative(
			"timer/approval-expiry",
			"clock",
			geoadapter.Op(geocontracts.BoundaryTimer, "refunddesk.approval_ttl"),
			"approval_ttl_60s",
			uint64(w.approvalExpiresMs),
			w.fpExecute(),
			"support/request-approval",
		))
	}

	if !w.supportExecuted {
		fp := w.fpExecute()
		el = append(el,
			geoadapter.Ordinary(
				"support/execute",
				"support",
				geoadapter.Op(geocontracts.BoundaryHttp, "refunddesk.execute_payout"),
				fp,
				"support/request-approval",
			),
			geoadapter.FaultAlternative(
				"support/execute+lost-ack",
				"support",
				geoadapter.Op(geocontracts.BoundaryHttp, "refunddesk.execute_payout"),
				geocontracts.FaultClassTimeoutAfterEffect,
				"support/execute",
				fp,
				"support/request-approval",
			),
		)
	}

	if !w.webhookExecuted {
		el = append(el, geoadapter.Ordinary(
			"webhook/execute",
			"webhook",
			geoadapter.Op(geocontracts.BoundaryHttp, "refunddesk.webhook_execute"),
			w.fpExecute(),
			"support/request-approval",
		))
	}

	return geoadapter.Offer{Eligible: el}
}

func (w *refundDeskWorld) Apply(_, choice string) geoadapter.StepResult {
	ctx := context.Background()
	var fp []geocontracts.Footprint
	var detail string

	w.gw.mu.Lock()
	callsBefore := w.gw.payoutCalls
	w.gw.mu.Unlock()

	switch choice {
	case "support/request-approval":
		fp = w.fpApproval()
		w.approvalRequested = true
		ev, err := w.desk.Evaluate(ctx, w.ticketReq())
		if err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		apr, err := w.desk.RequestApproval(ctx, refunddesk.ApprovalRequest{
			TicketID:    ev.TicketID,
			OrderID:     ev.OrderID,
			Action:      ev.Action,
			AmountMinor: ev.RequestedMinor,
			Currency:    ev.Currency,
			PolicyHash:  ev.PolicyHash,
			RequestedBy: ev.RequestedBy,
			Note:        "over auto-cap refund",
		})
		if err != nil {
			return geoadapter.StepResult{
				Accesses: fp,
				Observations: []geoadapter.ObservationSpec{
					geoadapter.Violation("runtime_error", err.Error(), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
				},
			}
		}
		w.approvalID = apr.ApprovalID
		w.approvalExpiresMs = apr.ExpiresAtMs
		detail = fmt.Sprintf("requested approval %s expires=%d", apr.ApprovalID, apr.ExpiresAtMs)

	case "reviewer/approve":
		fp = w.fpApproval()
		w.reviewerDecided = true
		_, err := w.desk.DecideApproval(ctx, w.approvalID, refundReviewerID, refunddesk.ApprovalApproved, "verified")
		if err == nil {
			w.reviewerApproved = true
			detail = "reviewer approved refund"
		} else {
			detail = fmt.Sprintf("reviewer approve rejected: %v", err)
		}

	case "timer/approval-expiry":
		fp = w.fpExecute()
		w.timerExpired = true
		w.nowMs = w.approvalExpiresMs + 1000
		detail = "virtual clock crossed approval expiry deadline"

	case "support/execute", "support/execute+lost-ack":
		fp = w.fpExecute()
		w.supportExecuted = true
		isLostAck := choice == "support/execute+lost-ack"
		if isLostAck {
			w.gw.mu.Lock()
			w.gw.dropNextAck = true
			w.gw.mu.Unlock()
		}
		res, err := w.desk.Execute(ctx, refunddesk.ExecuteRequest{
			Ticket:     w.ticketReq(),
			ApprovalID: w.approvalID,
		})
		// Disarm dropNextAck if Execute rejected before reaching gateway.
		w.gw.mu.Lock()
		w.gw.dropNextAck = false
		w.gw.mu.Unlock()
		if err != nil {
			detail = fmt.Sprintf("support execute returned status=%s err=%v", res.Status, err)
		} else {
			detail = fmt.Sprintf("support execute succeeded status=%s replayed=%v", res.Status, res.Replayed)
		}

	case "webhook/execute":
		fp = w.fpExecute()
		w.webhookExecuted = true
		res, err := w.desk.Execute(ctx, refunddesk.ExecuteRequest{
			Ticket:     w.ticketReq(),
			ApprovalID: w.approvalID,
		})
		if err != nil {
			detail = fmt.Sprintf("webhook execute returned status=%s err=%v", res.Status, err)
		} else {
			detail = fmt.Sprintf("webhook execute succeeded status=%s replayed=%v", res.Status, res.Replayed)
		}

	default:
		return geoadapter.StepResult{
			Observations: []geoadapter.ObservationSpec{
				geoadapter.Violation("unknown_choice", fmt.Sprintf("unknown refund-desk choice %q", choice), map[string]geocontracts.Value{"choice": geocontracts.ValStr(choice)}),
			},
		}
	}

	w.gw.mu.Lock()
	callsAfter := w.gw.payoutCalls
	totalRefunded := w.gw.totalRefundedMinor
	w.gw.mu.Unlock()

	var obs []geoadapter.ObservationSpec
	if callsAfter > 1 {
		obs = append(obs, geoadapter.Violation(
			"at_most_once_refund",
			fmt.Sprintf("order %s ticket %s executed %d upstream refund payouts (total=%d minor, paid=%d minor)",
				refundOrderID, refundTicketID, callsAfter, totalRefunded, refundOrderPaidMin),
			map[string]geocontracts.Value{
				"order_id":             geocontracts.ValStr(refundOrderID),
				"ticket_id":            geocontracts.ValStr(refundTicketID),
				"payout_calls":         geocontracts.ValInt64(int64(callsAfter)),
				"total_refunded_minor": geocontracts.ValInt64(totalRefunded),
			},
		))
	}
	if callsAfter > callsBefore && w.approvalExpiresMs > 0 && w.nowMs > w.approvalExpiresMs {
		obs = append(obs, geoadapter.Violation(
			"no_refund_after_approval_expiry",
			fmt.Sprintf("refund executed at %d after approval expired at %d", w.nowMs, w.approvalExpiresMs),
			map[string]geocontracts.Value{
				"now_ms":        geocontracts.ValInt64(w.nowMs),
				"expires_at_ms": geocontracts.ValInt64(w.approvalExpiresMs),
			},
		))
	}
	if callsAfter > callsBefore && !w.reviewerApproved {
		obs = append(obs, geoadapter.Violation(
			"no_refund_without_approval",
			"over-cap refund executed without reviewer approval",
			map[string]geocontracts.Value{
				"approval_id": geocontracts.ValStr(w.approvalID),
			},
		))
	}

	return geoadapter.StepResult{
		Accesses:     fp,
		Detail:       detail,
		Observations: obs,
	}
}
