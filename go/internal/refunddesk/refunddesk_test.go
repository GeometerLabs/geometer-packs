package refunddesk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func setupTestDesk(t *testing.T, live bool) (*Desk, *mockBillingGateway, string) {
	t.Helper()
	dir := t.TempDir()
	ledger, err := OpenLedger(dir)
	if err != nil {
		t.Fatalf("OpenLedger: %v", err)
	}
	t.Cleanup(func() { _ = ledger.Close() })

	gw := newMockBillingGateway()
	desk := NewDesk(DeskConfig{
		CompanyName:        "Acme SaaS",
		LiveMoneyMovement:  live,
		ApprovalTTLSeconds: 3600,
		AllowedReviewers:   []string{"reviewer:priya", "reviewer:karthik"},
	}, ledger, gw, gw)

	oct1 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	nov1 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	desk.NowMs = func() int64 { return nov15 }

	_, err = desk.Policies.UpsertPolicy(Policy{
		PolicyID:           "acme-refund-policy",
		Version:            "v1-2026-10",
		EffectiveFromMs:    oct1,
		EffectiveToMs:      &nov1,
		ReturnWindowDays:   30,
		AutoCapMinor:       250000,
		Currency:           "INR",
		EligibleReasons:    []string{"billing_error", "duplicate_charge", "service_outage", "cancelled_within_window"},
		NonRefundableTiers: []string{"enterprise_custom", "addon_onboarding"},
		MarkdownBody:       "# Policy v1\n30 days, INR 2,500 cap.",
	})
	if err != nil {
		t.Fatalf("upsert v1: %v", err)
	}
	_, err = desk.Policies.UpsertPolicy(Policy{
		PolicyID:           "acme-refund-policy",
		Version:            "v2-2026-11",
		EffectiveFromMs:    nov1,
		EffectiveToMs:      nil,
		ReturnWindowDays:   14,
		AutoCapMinor:       150000,
		Currency:           "INR",
		EligibleReasons:    []string{"billing_error", "duplicate_charge", "service_outage"},
		NonRefundableTiers: []string{"enterprise_custom", "addon_onboarding"},
		MarkdownBody:       "# Policy v2\n14 days, INR 1,500 cap.",
	})
	if err != nil {
		t.Fatalf("upsert v2: %v", err)
	}
	return desk, gw, dir
}

func TestPolicyAtAndDigest(t *testing.T) {
	desk, _, _ := setupTestDesk(t, true)
	oct15 := time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC).UnixMilli()
	nov1 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	sep15 := time.Date(2026, 9, 15, 12, 0, 0, 0, time.UTC).UnixMilli()

	p1, err := desk.Policies.PolicyAt(oct15)
	if err != nil || p1.Version != "v1-2026-10" || p1.SHA256 == "" {
		t.Fatalf("expected v1-2026-10 on Oct 15, got %+v err=%v", p1, err)
	}
	p2, err := desk.Policies.PolicyAt(nov1)
	if err != nil || p2.Version != "v2-2026-11" || p2.SHA256 == p1.SHA256 {
		t.Fatalf("expected v2-2026-11 on Nov 1 boundary with distinct hash, got %+v err=%v", p2, err)
	}
	if _, err := desk.Policies.PolicyAt(sep15); !errors.Is(err, ErrNoActivePolicy) {
		t.Fatalf("expected ErrNoActivePolicy before Oct 1, got %v", err)
	}

	// Reject forged SHA256 on upsert.
	bad := p2
	bad.SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	if _, err := desk.Policies.UpsertPolicy(bad); !errors.Is(err, ErrInvalidPolicy) {
		t.Fatalf("expected ErrInvalidPolicy on mismatched sha256, got %v", err)
	}
}

func TestSituation1_EligibleWithinLimitAndDossier(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-1"] = UpstreamOrderState{
		OrderID: "ord-1", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
	}

	ticket := TicketRequest{
		TicketID: "tkt-1", OrderID: "ord-1", Action: ActionRefund, RequestedMinor: 100000,
		Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	res, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.Status != ActionStatusSucceeded || res.Replayed || gw.callsFor("refund:ord-1:tkt-1") != 1 {
		t.Fatalf("unexpected execute result: %+v calls=%d", res, gw.callsFor("refund:ord-1:tkt-1"))
	}

	// Idempotent replay on identical ticket does NOT double-refund.
	res2, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if err != nil || !res2.Replayed || gw.callsFor("refund:ord-1:tkt-1") != 1 {
		t.Fatalf("expected idempotent replay with 1 total call, got res=%+v err=%v calls=%d", res2, err, gw.callsFor("refund:ord-1:tkt-1"))
	}

	// Verify exportable dossier JSON + tamper detection + HTML.
	dos, err := desk.ExportDossier(context.Background(), "tkt-1")
	if err != nil {
		t.Fatalf("ExportDossier: %v", err)
	}
	if dos.Policy == nil || dos.Policy.Version != "v2-2026-11" || dos.Policy.SHA256 == "" {
		t.Fatalf("expected pinned policy in dossier: %+v", dos.Policy)
	}
	raw, err := RenderDossierJSON(dos)
	if err != nil {
		t.Fatalf("RenderDossierJSON: %v", err)
	}
	ok, err := VerifyDossierJSON(raw)
	if err != nil || !ok {
		t.Fatalf("VerifyDossierJSON failed: ok=%t err=%v", ok, err)
	}
	tampered := bytes.Replace(raw, []byte("100000"), []byte("100100"), 1)
	ok, err = VerifyDossierJSON(tampered)
	if err != nil || ok {
		t.Fatalf("expected tampered dossier to fail verification, got ok=%t err=%v", ok, err)
	}
	htmlDoc := RenderDossierHTML(dos)
	if !strings.Contains(htmlDoc, dos.Policy.SHA256) || !strings.Contains(htmlDoc, dos.DossierSHA256) {
		t.Fatalf("HTML dossier missing policy or dossier sha256")
	}
}

func TestSituation2_PolicyChangeBetweenTicketAndReviewDate(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	oct10 := time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	oct25 := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()

	gw.orders["ord-2"] = UpstreamOrderState{
		OrderID: "ord-2", Currency: "INR", PaidMinor: 240000, PurchasedAtMs: oct10, PlanTier: "pro",
	}

	ev, err := desk.Evaluate(context.Background(), TicketRequest{
		TicketID: "tkt-2", OrderID: "ord-2", Action: ActionRefund, RequestedMinor: 200000,
		Currency: "INR", Reason: "cancelled_within_window",
		PurchaseAtMs: oct10, TicketCreatedMs: oct25, ReviewedAtMs: nov15,
		RequestedBy: "agent:refund-desk",
	})
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if ev.PolicyVersion != "v1-2026-10" {
		t.Fatalf("expected v1-2026-10 active on Oct 25, got %s", ev.PolicyVersion)
	}
	if ev.Verdict != VerdictEligibleWithinLimit {
		t.Fatalf("expected eligible_within_limit under v1-2026-10, got %s (%v)", ev.Verdict, ev.Reasons)
	}
}

func TestSituation3_ExternalRefundBlocked(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-3"] = UpstreamOrderState{
		OrderID: "ord-3", Currency: "INR", PaidMinor: 120000, PurchasedAtMs: nov10, PlanTier: "pro",
		RefundedMinor: 120000, ExternalRefundRefs: []string{"stripe_re_existing"},
	}

	ticket := TicketRequest{
		TicketID: "tkt-3", OrderID: "ord-3", Action: ActionRefund, RequestedMinor: 120000,
		Currency: "INR", Reason: "duplicate_charge", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	ev, err := desk.Evaluate(context.Background(), ticket)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if ev.Verdict != VerdictBlockedAlreadyActed || ev.PriorActions.RemainingRefundableMinor != 0 {
		t.Fatalf("expected blocked_already_acted and remaining=0, got %+v", ev)
	}
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket}); !errors.Is(err, ErrAlreadyActed) {
		t.Fatalf("expected ErrAlreadyActed, got %v", err)
	}
	if gw.callsFor("refund:ord-3:tkt-3") != 0 {
		t.Fatalf("expected 0 upstream payouts, got %d", gw.callsFor("refund:ord-3:tkt-3"))
	}
}

func TestSituation4_MutualExclusionRefundAndCredit(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()

	// Direction A: credit then refund
	gw.orders["ord-4a"] = UpstreamOrderState{
		OrderID: "ord-4a", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
	}
	creditReq := TicketRequest{
		TicketID: "tkt-4a", OrderID: "ord-4a", Action: ActionCredit, RequestedMinor: 100000,
		Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: creditReq}); err != nil {
		t.Fatalf("credit execute: %v", err)
	}
	refundReq := creditReq
	refundReq.Action = ActionRefund
	ev, _ := desk.Evaluate(context.Background(), refundReq)
	if ev.Verdict != VerdictBlockedAlreadyActed {
		t.Fatalf("expected blocked_already_acted on refund after credit, got %s", ev.Verdict)
	}
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: refundReq}); !errors.Is(err, ErrMutualExclusion) {
		t.Fatalf("expected ErrMutualExclusion, got %v", err)
	}
	if gw.callsFor("refund:ord-4a:tkt-4a") != 0 {
		t.Fatalf("expected 0 refund calls")
	}

	// Direction B: refund then credit
	gw.orders["ord-4b"] = UpstreamOrderState{
		OrderID: "ord-4b", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
	}
	refReqB := TicketRequest{
		TicketID: "tkt-4b", OrderID: "ord-4b", Action: ActionRefund, RequestedMinor: 100000,
		Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: refReqB}); err != nil {
		t.Fatalf("refund execute: %v", err)
	}
	credReqB := refReqB
	credReqB.Action = ActionCredit
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: credReqB}); !errors.Is(err, ErrMutualExclusion) {
		t.Fatalf("expected ErrMutualExclusion on credit after refund, got %v", err)
	}
}

func TestSituation5_LostAckAndCrashRestartReconciliation(t *testing.T) {
	desk, gw, dir := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-5"] = UpstreamOrderState{
		OrderID: "ord-5", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
	}
	gw.loseAckFor["refund:ord-5:tkt-5"] = true

	ticket := TicketRequest{
		TicketID: "tkt-5", OrderID: "ord-5", Action: ActionRefund, RequestedMinor: 100000,
		Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	_, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if !errors.Is(err, ErrLostAcknowledgement) {
		t.Fatalf("expected ErrLostAcknowledgement, got %v", err)
	}

	// Simulate process crash & restart by closing and reopening SQLite ledger!
	if err := desk.Ledger.Close(); err != nil {
		t.Fatalf("close ledger: %v", err)
	}
	reopened, err := OpenLedger(dir)
	if err != nil {
		t.Fatalf("reopen ledger: %v", err)
	}
	defer reopened.Close()

	desk2 := NewDesk(desk.Config, reopened, gw, gw)
	desk2.NowMs = func() int64 { return nov15 + 5000 }

	_, retryErr := desk2.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if !errors.Is(retryErr, ErrPendingReconciliation) {
		t.Fatalf("expected retry after restart to be held pending reconciliation, got %v", retryErr)
	}
	if gw.callsFor("refund:ord-5:tkt-5") != 1 {
		t.Fatalf("expected gateway called strictly once, got %d", gw.callsFor("refund:ord-5:tkt-5"))
	}

	// Reconcile as happened -> subsequent call replays cleanly without calling gateway again.
	rec, err := desk2.ReconcilePending(context.Background(), "refund:ord-5:tkt-5", "happened", "gw_refund_reconciled", "reviewer:priya")
	if err != nil || rec.Status != ActionStatusSucceeded {
		t.Fatalf("ReconcilePending failed: %+v err=%v", rec, err)
	}
	res, err := desk2.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if err != nil || !res.Replayed || gw.callsFor("refund:ord-5:tkt-5") != 1 {
		t.Fatalf("expected replay after reconciliation, got res=%+v err=%v calls=%d", res, err, gw.callsFor("refund:ord-5:tkt-5"))
	}
}

func TestSituations6_7_8_ApprovalsTamperAndSelfApproval(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-6"] = UpstreamOrderState{
		OrderID: "ord-6", Currency: "INR", PaidMinor: 500000, PurchasedAtMs: nov10, PlanTier: "pro",
	}

	ticket := TicketRequest{
		TicketID: "tkt-6", OrderID: "ord-6", Action: ActionRefund, RequestedMinor: 350000,
		Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "reviewer:karthik",
	}
	ev, err := desk.Evaluate(context.Background(), ticket)
	if err != nil || ev.Verdict != VerdictHoldForReviewer {
		t.Fatalf("expected hold_for_reviewer above cap, got %+v err=%v", ev, err)
	}
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket}); !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired without approval_id, got %v", err)
	}

	apr, err := desk.RequestApproval(context.Background(), ApprovalRequest{
		TicketID: ticket.TicketID, OrderID: ticket.OrderID, Action: ticket.Action,
		AmountMinor: ticket.RequestedMinor, Currency: ticket.Currency, PolicyHash: ev.PolicyHash,
		RequestedBy: ticket.RequestedBy,
	})
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}

	// Situation 8: Self-approval rejected (even with different casing).
	if _, err := desk.DecideApproval(context.Background(), apr.ApprovalID, "REVIEWER:KARTHIK", ApprovalApproved, "self"); !errors.Is(err, ErrSelfApprovalRejected) {
		t.Fatalf("expected ErrSelfApprovalRejected, got %v", err)
	}
	// Unauthorized reviewer rejected.
	if _, err := desk.DecideApproval(context.Background(), apr.ApprovalID, "random:stranger", ApprovalApproved, "nope"); !errors.Is(err, ErrUnauthorizedReviewer) {
		t.Fatalf("expected ErrUnauthorizedReviewer, got %v", err)
	}
	// Valid named reviewer approves.
	decided, err := desk.DecideApproval(context.Background(), apr.ApprovalID, "reviewer:priya", ApprovalApproved, "Verified outage")
	if err != nil || decided.Decision != ApprovalApproved {
		t.Fatalf("DecideApproval: %+v err=%v", decided, err)
	}

	// Situation 7: Modify amount by ₹1 (100 paise) -> rejected!
	tampered := ticket
	tampered.RequestedMinor = 350100
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: tampered, ApprovalID: apr.ApprovalID}); !errors.Is(err, ErrApprovalPayloadMismatch) {
		t.Fatalf("expected ErrApprovalPayloadMismatch on +₹1 tamper, got %v", err)
	}
	if gw.callsFor("refund:ord-6:tkt-6") != 0 {
		t.Fatalf("expected 0 payouts after tampered attempt")
	}

	// Situation 6: Exact approved payload executes once.
	res, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket, ApprovalID: apr.ApprovalID})
	if err != nil || res.Status != ActionStatusSucceeded || gw.callsFor("refund:ord-6:tkt-6") != 1 {
		t.Fatalf("approved exact payload failed: res=%+v err=%v calls=%d", res, err, gw.callsFor("refund:ord-6:tkt-6"))
	}
}

func TestSituation9_ConcurrentWorkersRace(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-9"] = UpstreamOrderState{
		OrderID: "ord-9", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
	}
	gw.payoutDelay = 30 * time.Millisecond

	ticket := TicketRequest{
		TicketID: "tkt-9", OrderID: "ord-9", Action: ActionRefund, RequestedMinor: 100000,
		Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	const workers = 5
	var wg sync.WaitGroup
	var freshSuccess atomic.Int32
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
			if err == nil && res.Status == ActionStatusSucceeded && !res.Replayed {
				freshSuccess.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if gw.callsFor("refund:ord-9:tkt-9") != 1 || freshSuccess.Load() != 1 {
		t.Fatalf("expected strictly 1 upstream payout under %d-worker race, got calls=%d fresh=%d",
			workers, gw.callsFor("refund:ord-9:tkt-9"), freshSuccess.Load())
	}
}

func TestSituation10_PilotReviewOnlyMode(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, false)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-10"] = UpstreamOrderState{
		OrderID: "ord-10", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
	}

	ticket := TicketRequest{
		TicketID: "tkt-10", OrderID: "ord-10", Action: ActionRefund, RequestedMinor: 100000,
		Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	}
	ev, err := desk.Evaluate(context.Background(), ticket)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if ev.Verdict != VerdictEligibleWithinLimit || !ev.PilotMode || ev.CanExecuteLive {
		t.Fatalf("unexpected pilot evaluation: %+v", ev)
	}
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket}); !errors.Is(err, ErrPilotModeBlocked) {
		t.Fatalf("expected ErrPilotModeBlocked, got %v", err)
	}
	if gw.callsFor("refund:ord-10:tkt-10") != 0 {
		t.Fatalf("expected 0 upstream payouts in pilot mode")
	}
	dos, err := desk.ExportDossier(context.Background(), "tkt-10")
	if err != nil || dos.LiveMoneyMovement || dos.DossierSHA256 == "" {
		t.Fatalf("expected complete pilot dossier, got %+v err=%v", dos, err)
	}
}

func TestOutOfPolicyNonRefundableAndExceedsBalance(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-nr"] = UpstreamOrderState{
		OrderID: "ord-nr", Currency: "INR", PaidMinor: 100000, PurchasedAtMs: nov10, PlanTier: "enterprise_custom",
	}
	ev, err := desk.Evaluate(context.Background(), TicketRequest{
		TicketID: "tkt-nr", OrderID: "ord-nr", Action: ActionRefund, RequestedMinor: 50000,
		Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	})
	if err != nil || ev.Verdict != VerdictBlockedOutOfPolicy {
		t.Fatalf("expected blocked_out_of_policy for non-refundable tier, got %+v err=%v", ev, err)
	}

	gw.orders["ord-over"] = UpstreamOrderState{
		OrderID: "ord-over", Currency: "INR", PaidMinor: 50000, PurchasedAtMs: nov10, PlanTier: "pro",
	}
	ev2, err := desk.Evaluate(context.Background(), TicketRequest{
		TicketID: "tkt-over", OrderID: "ord-over", Action: ActionRefund, RequestedMinor: 60000,
		Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
	})
	if err != nil || ev2.Verdict != VerdictBlockedOutOfPolicy {
		t.Fatalf("expected blocked_out_of_policy when requested > paid, got %+v err=%v", ev2, err)
	}
}

func TestHTTPAPIAndBuiltinHandCheck(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-http"] = UpstreamOrderState{
		OrderID: "ord-http", Currency: "INR", PaidMinor: 400000, PurchasedAtMs: nov10, PlanTier: "pro",
	}

	h := NewHandler(desk)
	doReq := func(method, target string, body []byte) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// GET /health
	rec := doReq(http.MethodGet, "/health", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /evaluate
	evalBody := map[string]any{
		"ticket_id": "tkt-http", "order_id": "ord-http", "action": "refund",
		"requested_minor": 300000, "currency": "INR", "reason": "service_outage",
		"ticket_created_at_ms": nov15, "requested_by": "rep:ananya",
	}
	raw, _ := json.Marshal(evalBody)
	rec = doReq(http.MethodPost, "/evaluate", raw)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /evaluate failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ev Evaluation
	_ = json.NewDecoder(rec.Body).Decode(&ev)
	if ev.Verdict != VerdictHoldForReviewer {
		t.Fatalf("expected hold_for_reviewer via HTTP, got %s", ev.Verdict)
	}

	// POST /approve (request + approve)
	aprBody, _ := json.Marshal(map[string]any{
		"ticket_id": "tkt-http", "order_id": "ord-http", "action": "refund",
		"amount_minor": 300000, "currency": "INR", "policy_hash": ev.PolicyHash,
		"requested_by": "rep:ananya", "reviewer_id": "reviewer:priya", "decision": "approved",
	})
	rec = doReq(http.MethodPost, "/approve", aprBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /approve failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var apr ApprovalRecord
	_ = json.NewDecoder(rec.Body).Decode(&apr)

	// POST /execute
	execBody, _ := json.Marshal(map[string]any{"ticket": evalBody, "approval_id": apr.ApprovalID})
	rec = doReq(http.MethodPost, "/execute", execBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /execute failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET /dossier/:ticketId (JSON and HTML)
	rec = doReq(http.MethodGet, "/dossier/tkt-http", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /dossier JSON failed: status=%d", rec.Code)
	}
	if ok, err := VerifyDossierJSON(rec.Body.Bytes()); err != nil || !ok {
		t.Fatalf("HTTP dossier failed verification: ok=%t err=%v", ok, err)
	}

	rec = doReq(http.MethodGet, "/dossier/tkt-http?format=html", nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("GET /dossier HTML failed: status=%d ct=%s", rec.Code, rec.Header().Get("Content-Type"))
	}

	// RunBuiltinHandCheck covers all 10 situations cleanly.
	report, err := RunBuiltinHandCheck(t.TempDir(), nil)
	if err != nil {
		t.Fatalf("RunBuiltinHandCheck: %v", err)
	}
	if report.Total != 10 || report.Held != 10 || report.Failed != 0 {
		t.Fatalf("expected 10/10 held, got %+v", report)
	}
}

func TestApprovalExpiryEnforcedAgainstDeskClockAndCommitted(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	nowMs := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	desk.NowMs = func() int64 { return nowMs }
	desk.Config.ApprovalTTLSeconds = 60

	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-exp-1"] = UpstreamOrderState{
		OrderID: "ord-exp-1", Currency: "INR", PaidMinor: 500000, PurchasedAtMs: nov10, PlanTier: "pro",
	}

	ticket := TicketRequest{
		TicketID: "tkt-exp-1", OrderID: "ord-exp-1", Action: ActionRefund, RequestedMinor: 350000,
		Currency: "INR", Reason: "service_outage", TicketCreatedMs: nowMs, RequestedBy: "rep:ananya",
	}
	ev, err := desk.Evaluate(context.Background(), ticket)
	if err != nil || ev.Verdict != VerdictHoldForReviewer {
		t.Fatalf("expected hold_for_reviewer, got %+v err=%v", ev, err)
	}
	apr, err := desk.RequestApproval(context.Background(), ApprovalRequest{
		TicketID: ticket.TicketID, OrderID: ticket.OrderID, Action: ticket.Action,
		AmountMinor: ticket.RequestedMinor, Currency: ticket.Currency, PolicyHash: ev.PolicyHash,
		RequestedBy: ticket.RequestedBy,
	})
	if err != nil {
		t.Fatalf("RequestApproval: %v", err)
	}
	if _, err := desk.DecideApproval(context.Background(), apr.ApprovalID, "reviewer:priya", ApprovalApproved, "ok"); err != nil {
		t.Fatalf("DecideApproval: %v", err)
	}

	// Advance authoritative desk clock past approval expiry.
	nowMs = apr.ExpiresAtMs + 1000

	// Caller attempts to bypass expiry by forging reviewed_at_ms = 1.
	forged := ticket
	forged.ReviewedAtMs = 1
	if _, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: forged, ApprovalID: apr.ApprovalID}); !errors.Is(err, ErrApprovalExpired) {
		t.Fatalf("expected ErrApprovalExpired despite forged reviewed_at_ms=1, got %v", err)
	}
	if gw.callsFor("refund:ord-exp-1:tkt-exp-1") != 0 {
		t.Fatalf("expired approval must never execute upstream payout")
	}
	// Verify 'expired' status was durably committed in SQLite (not rolled back).
	aprs, err := desk.Ledger.ApprovalsByTicket(ticket.TicketID)
	if err != nil || len(aprs) != 1 || aprs[0].Decision != ApprovalExpired {
		t.Fatalf("expected approval decision persisted as %q, got %+v err=%v", ApprovalExpired, aprs, err)
	}

	// Also verify DecideApproval after expiry persists 'expired' in SQLite.
	apr2, err := desk.RequestApproval(context.Background(), ApprovalRequest{
		TicketID: "tkt-exp-2", OrderID: ticket.OrderID, Action: ticket.Action,
		AmountMinor: ticket.RequestedMinor, Currency: ticket.Currency, PolicyHash: ev.PolicyHash,
		RequestedBy: ticket.RequestedBy,
	})
	if err != nil {
		t.Fatalf("RequestApproval 2: %v", err)
	}
	nowMs = apr2.ExpiresAtMs + 1000
	if _, err := desk.DecideApproval(context.Background(), apr2.ApprovalID, "reviewer:priya", ApprovalApproved, "late"); !errors.Is(err, ErrApprovalExpired) {
		t.Fatalf("expected ErrApprovalExpired on late DecideApproval, got %v", err)
	}
	aprs2, err := desk.Ledger.ApprovalsByTicket("tkt-exp-2")
	if err != nil || len(aprs2) != 1 || aprs2[0].Decision != ApprovalExpired {
		t.Fatalf("expected second approval persisted as %q, got %+v err=%v", ApprovalExpired, aprs2, err)
	}
}

type guard202Executor struct {
	holdNext bool
	calls    int
}

func (e *guard202Executor) ExecutePayout(_ context.Context, _ PayoutRequest) (PayoutReceipt, error) {
	e.calls++
	if e.holdNext {
		e.holdNext = false
		return PayoutReceipt{}, fmt.Errorf("%w: held by guard (202)", ErrApprovalRequired)
	}
	return PayoutReceipt{UpstreamRef: "rfnd_after_guard", Status: "succeeded"}, nil
}

func TestGuard202NotMisclassifiedAsLostAcknowledgement(t *testing.T) {
	desk, gw, _ := setupTestDesk(t, true)
	exec := &guard202Executor{holdNext: true}
	desk.Executor = exec

	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()
	gw.orders["ord-202"] = UpstreamOrderState{
		OrderID: "ord-202", Currency: "INR", PaidMinor: 100000, PurchasedAtMs: nov10, PlanTier: "pro",
	}
	ticket := TicketRequest{
		TicketID: "tkt-202", OrderID: "ord-202", Action: ActionRefund, RequestedMinor: 50000,
		Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "rep:ananya",
	}

	_, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if !errors.Is(err, ErrApprovalRequired) || errors.Is(err, ErrLostAcknowledgement) {
		t.Fatalf("expected ErrApprovalRequired (not ErrLostAcknowledgement), got %v", err)
	}
	status, code := mapDeskError(err)
	if status != http.StatusAccepted || code != "approval_required" {
		t.Fatalf("expected HTTP 202 approval_required, got %d %s", status, code)
	}

	// Ticket must NOT be stuck in pending_reconciliation; subsequent retry after Guard approves succeeds cleanly.
	res, err := desk.Execute(context.Background(), ExecuteRequest{Ticket: ticket})
	if err != nil || res.Status != ActionStatusSucceeded || res.UpstreamRef != "rfnd_after_guard" {
		t.Fatalf("expected retry after Guard 202 to succeed, got res=%+v err=%v", res, err)
	}
}
