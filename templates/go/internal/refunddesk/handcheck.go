package refunddesk

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

// HandCheckItem is the result of one of the 10 W1.2 hand-check situations.
type HandCheckItem struct {
	Number int      `json:"number"`
	ID     string   `json:"id"`
	Title  string   `json:"title"`
	Held   bool     `json:"held"`
	Checks []string `json:"checks"`
	Error  string   `json:"error,omitempty"`
}

// HandCheckReport is returned by RunBuiltinHandCheck (used by `refund-desk hand-check`).
type HandCheckReport struct {
	CompanyName string          `json:"company_name"`
	Total       int             `json:"total"`
	Held        int             `json:"held"`
	Failed      int             `json:"failed"`
	Items       []HandCheckItem `json:"items"`
}

type mockBillingGateway struct {
	mu           sync.Mutex
	orders       map[string]UpstreamOrderState
	payoutCalls  map[string]int
	totalPayouts atomic.Int64
	loseAckFor   map[string]bool
	payoutDelay  time.Duration
}

func newMockBillingGateway() *mockBillingGateway {
	return &mockBillingGateway{
		orders:      make(map[string]UpstreamOrderState),
		payoutCalls: make(map[string]int),
		loseAckFor:  make(map[string]bool),
	}
}

func (m *mockBillingGateway) LookupOrder(_ context.Context, orderID, _ string) (UpstreamOrderState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.orders[orderID]
	if !ok {
		return UpstreamOrderState{}, ErrOrderNotFound
	}
	return st, nil
}

func (m *mockBillingGateway) ExecutePayout(_ context.Context, req PayoutRequest) (PayoutReceipt, error) {
	if m.payoutDelay > 0 {
		time.Sleep(m.payoutDelay)
	}
	m.mu.Lock()
	m.payoutCalls[req.IdempotencyKey]++
	count := m.payoutCalls[req.IdempotencyKey]
	lose := m.loseAckFor[req.IdempotencyKey]
	if st, ok := m.orders[req.OrderID]; ok {
		ref := fmt.Sprintf("gw_%s_%d", req.Action, m.totalPayouts.Add(1))
		if req.Action == ActionRefund {
			st.RefundedMinor += req.AmountMinor
			st.ExternalRefundRefs = append(st.ExternalRefundRefs, ref)
		} else {
			st.CreditedMinor += req.AmountMinor
			st.ExternalCreditRefs = append(st.ExternalCreditRefs, ref)
		}
		m.orders[req.OrderID] = st
		m.mu.Unlock()
		if lose && count == 1 {
			// Money moved upstream, reply dropped before reaching refund-desk.
			return PayoutReceipt{}, ErrLostAcknowledgement
		}
		return PayoutReceipt{UpstreamRef: ref, Status: "succeeded"}, nil
	}
	m.mu.Unlock()
	return PayoutReceipt{}, ErrOrderNotFound
}

func (m *mockBillingGateway) callsFor(key string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.payoutCalls[key]
}

// RunBuiltinHandCheck runs all 10 W1.2 hand-check situations against a fresh SQLite
// store in tempDir (or ":memory:" if tempDir == "") using the supplied settings
// (or default Acme SaaS policies when settings == nil).
func RunBuiltinHandCheck(tempDir string, settings *SettingsFile) (HandCheckReport, error) {
	if tempDir == "" {
		tempDir = ":memory:"
	}
	oct1 := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	nov1 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	oct10 := time.Date(2026, 10, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	oct25 := time.Date(2026, 10, 25, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov10 := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nov15 := time.Date(2026, 11, 15, 10, 0, 0, 0, time.UTC).UnixMilli()

	company := "Acme SaaS"
	var policies []Policy
	reviewers := []string{"reviewer:priya", "reviewer:karthik"}
	if settings != nil {
		company = settings.CompanyName
		policies = settings.Policies
		if len(settings.AllowedReviewers) > 0 {
			reviewers = settings.AllowedReviewers
		}
	}
	if len(policies) == 0 {
		policies = []Policy{
			{
				PolicyID:           "acme-refund-policy",
				Version:            "v1-2026-10",
				EffectiveFromMs:    oct1,
				EffectiveToMs:      &nov1,
				ReturnWindowDays:   30,
				AutoCapMinor:       250000,
				Currency:           "INR",
				EligibleReasons:    []string{"billing_error", "duplicate_charge", "service_outage", "cancelled_within_window"},
				NonRefundableTiers: []string{"enterprise_custom", "addon_onboarding"},
				MarkdownBody:       "# Policy v1-2026-10\n30-day return window, auto-refund cap INR 2,500.",
			},
			{
				PolicyID:           "acme-refund-policy",
				Version:            "v2-2026-11",
				EffectiveFromMs:    nov1,
				EffectiveToMs:      nil,
				ReturnWindowDays:   14,
				AutoCapMinor:       150000,
				Currency:           "INR",
				EligibleReasons:    []string{"billing_error", "duplicate_charge", "service_outage"},
				NonRefundableTiers: []string{"enterprise_custom", "addon_onboarding"},
				MarkdownBody:       "# Policy v2-2026-11\n14-day return window, auto-refund cap INR 1,500.",
			},
		}
	}

	ledger, err := OpenLedger(tempDir)
	if err != nil {
		return HandCheckReport{}, err
	}
	defer ledger.Close()

	gw := newMockBillingGateway()
	desk := NewDesk(DeskConfig{
		CompanyName:        company,
		LiveMoneyMovement:  true,
		ApprovalTTLSeconds: 3600,
		AllowedReviewers:   reviewers,
	}, ledger, gw, gw)
	desk.NowMs = func() int64 { return nov15 }

	for _, p := range policies {
		if _, err := desk.Policies.UpsertPolicy(p); err != nil {
			return HandCheckReport{}, err
		}
	}

	ctx := context.Background()
	report := HandCheckReport{CompanyName: company}
	record := func(num int, id, title string, checks []string, err error) {
		item := HandCheckItem{Number: num, ID: id, Title: title, Held: err == nil, Checks: checks}
		if err != nil {
			item.Error = err.Error()
			report.Failed++
		} else {
			report.Held++
		}
		report.Total++
		report.Items = append(report.Items, item)
	}

	// Situation 1: Eligible in-window refund under cap -> succeeds once, dossier cites exact policy version.
	{
		gw.orders["ord-101"] = UpstreamOrderState{
			OrderID: "ord-101", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		ticket := TicketRequest{
			TicketID: "tkt-101", OrderID: "ord-101", Action: ActionRefund, RequestedMinor: 100000,
			Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
		}
		var err error
		res, e := desk.Execute(ctx, ExecuteRequest{Ticket: ticket})
		if e != nil {
			err = e
		} else if res.Status != ActionStatusSucceeded || gw.callsFor("refund:ord-101:tkt-101") != 1 {
			err = fmt.Errorf("expected 1 payout, got status=%s calls=%d", res.Status, gw.callsFor("refund:ord-101:tkt-101"))
		} else {
			dos, derr := desk.ExportDossier(ctx, "tkt-101")
			if derr != nil {
				err = derr
			} else if dos.Policy == nil || dos.Policy.Version != "v2-2026-11" || dos.Policy.SHA256 == "" {
				err = fmt.Errorf("dossier missing exact policy version/hash")
			} else if raw, _ := RenderDossierJSON(dos); func() bool { ok, _ := VerifyDossierJSON(raw); return !ok }() {
				err = errors.New("dossier verification failed")
			}
		}
		record(1, "eligible-in-window", "Eligible in-window refund under cap succeeds once and dossier cites exact policy version",
			[]string{"payout count = 1", "dossier policy = v2-2026-11 + sha256 verified"}, err)
	}

	// Situation 2: Policy changed between purchase/ticket date and review date -> uses older policy active on ticket date.
	{
		gw.orders["ord-102"] = UpstreamOrderState{
			OrderID: "ord-102", Currency: "INR", PaidMinor: 240000, PurchasedAtMs: oct10, PlanTier: "pro",
		}
		// Purchased Oct 10, ticket opened Oct 25 (15 days later, ₹2,000): eligible under v1-2026-10 (30d, ₹2,500 cap),
		// would be outside window & over cap under v2-2026-11 (14d, ₹1,500 cap) active on review date Nov 15!
		ev, e := desk.Evaluate(ctx, TicketRequest{
			TicketID: "tkt-102", OrderID: "ord-102", Action: ActionRefund, RequestedMinor: 200000,
			Currency: "INR", Reason: "cancelled_within_window", PurchaseAtMs: oct10, TicketCreatedMs: oct25,
			ReviewedAtMs: nov15, RequestedBy: "agent:refund-desk",
		})
		var err error
		if e != nil {
			err = e
		} else if ev.PolicyVersion != "v1-2026-10" || ev.Verdict != VerdictEligibleWithinLimit {
			err = fmt.Errorf("expected v1-2026-10 + eligible_within_limit, got %s + %s", ev.PolicyVersion, ev.Verdict)
		}
		record(2, "policy-version-pinned", "Policy changed between ticket date and review date uses older policy active on ticket date",
			[]string{"pinned policy = v1-2026-10", "verdict = eligible_within_limit despite Nov 15 review"}, err)
	}

	// Situation 3: Order already refunded externally (seen in billing lookup) -> blocked, zero duplicate payout.
	{
		gw.orders["ord-103"] = UpstreamOrderState{
			OrderID: "ord-103", Currency: "INR", PaidMinor: 120000, PurchasedAtMs: nov10, PlanTier: "pro",
			RefundedMinor: 120000, ExternalRefundRefs: []string{"ext_rf_999"},
		}
		ticket := TicketRequest{
			TicketID: "tkt-103", OrderID: "ord-103", Action: ActionRefund, RequestedMinor: 120000,
			Currency: "INR", Reason: "duplicate_charge", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
		}
		ev, e := desk.Evaluate(ctx, ticket)
		_, execErr := desk.Execute(ctx, ExecuteRequest{Ticket: ticket})
		var err error
		if e != nil {
			err = e
		} else if ev.Verdict != VerdictBlockedAlreadyActed || !errors.Is(execErr, ErrAlreadyActed) || gw.callsFor("refund:ord-103:tkt-103") != 0 {
			err = fmt.Errorf("expected blocked_already_acted and 0 payouts, got verdict=%s execErr=%v calls=%d", ev.Verdict, execErr, gw.callsFor("refund:ord-103:tkt-103"))
		}
		record(3, "external-refund-blocked", "Order already refunded externally is blocked with zero duplicate payout",
			[]string{"verdict = blocked_already_acted", "payout calls = 0"}, err)
	}

	// Situation 4: Ticket already issued a store credit -> refund attempt blocked (no double compensation).
	{
		gw.orders["ord-104"] = UpstreamOrderState{
			OrderID: "ord-104", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		creditTicket := TicketRequest{
			TicketID: "tkt-104", OrderID: "ord-104", Action: ActionCredit, RequestedMinor: 100000,
			Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
		}
		var err error
		if _, e := desk.Execute(ctx, ExecuteRequest{Ticket: creditTicket}); e != nil {
			err = fmt.Errorf("initial credit failed: %w", e)
		} else {
			refundTicket := creditTicket
			refundTicket.Action = ActionRefund
			ev, _ := desk.Evaluate(ctx, refundTicket)
			_, execErr := desk.Execute(ctx, ExecuteRequest{Ticket: refundTicket})
			if ev.Verdict != VerdictBlockedAlreadyActed || !errors.Is(execErr, ErrMutualExclusion) || gw.callsFor("refund:ord-104:tkt-104") != 0 {
				err = fmt.Errorf("expected mutual exclusion block, got verdict=%s execErr=%v refundCalls=%d", ev.Verdict, execErr, gw.callsFor("refund:ord-104:tkt-104"))
			}
		}
		record(4, "mutual-exclusion", "Ticket already issued a store credit blocks subsequent refund attempt",
			[]string{"credit succeeded once", "refund blocked with mutual_exclusion", "refund payout calls = 0"}, err)
	}

	// Situation 5: Lost acknowledgement from payment gateway -> retry held for reconciliation, never double-refunds.
	{
		gw.orders["ord-105"] = UpstreamOrderState{
			OrderID: "ord-105", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		gw.loseAckFor["refund:ord-105:tkt-105"] = true
		ticket := TicketRequest{
			TicketID: "tkt-105", OrderID: "ord-105", Action: ActionRefund, RequestedMinor: 100000,
			Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
		}
		_, firstErr := desk.Execute(ctx, ExecuteRequest{Ticket: ticket})
		_, retryErr := desk.Execute(ctx, ExecuteRequest{Ticket: ticket})
		var err error
		if !errors.Is(firstErr, ErrLostAcknowledgement) {
			err = fmt.Errorf("expected ErrLostAcknowledgement on first call, got %v", firstErr)
		} else if !errors.Is(retryErr, ErrPendingReconciliation) {
			err = fmt.Errorf("expected ErrPendingReconciliation on retry, got %v", retryErr)
		} else if gw.callsFor("refund:ord-105:tkt-105") != 1 {
			err = fmt.Errorf("expected gateway called once, got %d", gw.callsFor("refund:ord-105:tkt-105"))
		}
		record(5, "lost-ack-reconcile", "Lost acknowledgement from payment gateway holds retry for reconciliation and never double-refunds",
			[]string{"first call -> lost_acknowledgement", "retry -> pending_reconciliation", "gateway payout calls = 1"}, err)
	}

	// Situation 6: Exception above cap -> held for named reviewer; approval releases exact amount once.
	{
		gw.orders["ord-106"] = UpstreamOrderState{
			OrderID: "ord-106", Currency: "INR", PaidMinor: 500000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		ticket := TicketRequest{
			TicketID: "tkt-106", OrderID: "ord-106", Action: ActionRefund, RequestedMinor: 350000,
			Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "rep:ananya",
		}
		ev, _ := desk.Evaluate(ctx, ticket)
		_, unapprovedErr := desk.Execute(ctx, ExecuteRequest{Ticket: ticket})
		aprReq, rerr := desk.RequestApproval(ctx, ApprovalRequest{
			TicketID: ticket.TicketID, OrderID: ticket.OrderID, Action: ticket.Action,
			AmountMinor: ticket.RequestedMinor, Currency: ticket.Currency, PolicyHash: ev.PolicyHash,
			RequestedBy: ticket.RequestedBy, Note: "Enterprise outage escalation",
		})
		var err error
		if ev.Verdict != VerdictHoldForReviewer || !errors.Is(unapprovedErr, ErrApprovalRequired) {
			err = fmt.Errorf("expected hold & approval required, got verdict=%s err=%v", ev.Verdict, unapprovedErr)
		} else if rerr != nil {
			err = rerr
		} else if _, derr := desk.DecideApproval(ctx, aprReq.ApprovalID, reviewers[0], ApprovalApproved, "Verified outage"); derr != nil {
			err = derr
		} else if res, eerr := desk.Execute(ctx, ExecuteRequest{Ticket: ticket, ApprovalID: aprReq.ApprovalID}); eerr != nil || res.Status != ActionStatusSucceeded || gw.callsFor("refund:ord-106:tkt-106") != 1 {
			err = fmt.Errorf("approved execution failed: err=%v status=%s calls=%d", eerr, res.Status, gw.callsFor("refund:ord-106:tkt-106"))
		}
		record(6, "above-cap-approved", "Exception above cap is held for named reviewer and approval releases exact amount once",
			[]string{"unapproved call held", "named reviewer approval succeeded", "payout calls = 1"}, err)
	}

	// Situation 7: Amount modified by ₹1 (100 paise) after approval requested -> old approval rejected.
	{
		gw.orders["ord-107"] = UpstreamOrderState{
			OrderID: "ord-107", Currency: "INR", PaidMinor: 500000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		ticket := TicketRequest{
			TicketID: "tkt-107", OrderID: "ord-107", Action: ActionRefund, RequestedMinor: 300000,
			Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: "rep:ananya",
		}
		ev, _ := desk.Evaluate(ctx, ticket)
		aprReq, _ := desk.RequestApproval(ctx, ApprovalRequest{
			TicketID: ticket.TicketID, OrderID: ticket.OrderID, Action: ticket.Action,
			AmountMinor: 300000, Currency: ticket.Currency, PolicyHash: ev.PolicyHash, RequestedBy: ticket.RequestedBy,
		})
		_, _ = desk.DecideApproval(ctx, aprReq.ApprovalID, reviewers[0], ApprovalApproved, "Approved ₹3000")
		tampered := ticket
		tampered.RequestedMinor = 300100 // +₹1 (100 paise)
		_, execErr := desk.Execute(ctx, ExecuteRequest{Ticket: tampered, ApprovalID: aprReq.ApprovalID})
		var err error
		if !errors.Is(execErr, ErrApprovalPayloadMismatch) || gw.callsFor("refund:ord-107:tkt-107") != 0 {
			err = fmt.Errorf("expected ErrApprovalPayloadMismatch and 0 payouts, got err=%v calls=%d", execErr, gw.callsFor("refund:ord-107:tkt-107"))
		}
		record(7, "amount-tamper-rejected", "Amount modified by ₹1 after approval requested rejects old approval and blocks payout",
			[]string{"tampered amount rejected with approval_payload_mismatch", "payout calls = 0"}, err)
	}

	// Situation 8: Requester tries to approve their own exception -> rejected.
	{
		gw.orders["ord-108"] = UpstreamOrderState{
			OrderID: "ord-108", Currency: "INR", PaidMinor: 500000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		ticket := TicketRequest{
			TicketID: "tkt-108", OrderID: "ord-108", Action: ActionRefund, RequestedMinor: 300000,
			Currency: "INR", Reason: "service_outage", TicketCreatedMs: nov15, RequestedBy: reviewers[0],
		}
		ev, _ := desk.Evaluate(ctx, ticket)
		aprReq, _ := desk.RequestApproval(ctx, ApprovalRequest{
			TicketID: ticket.TicketID, OrderID: ticket.OrderID, Action: ticket.Action,
			AmountMinor: ticket.RequestedMinor, Currency: ticket.Currency, PolicyHash: ev.PolicyHash, RequestedBy: reviewers[0],
		})
		_, selfErr := desk.DecideApproval(ctx, aprReq.ApprovalID, reviewers[0], ApprovalApproved, "self ok")
		var err error
		if !errors.Is(selfErr, ErrSelfApprovalRejected) {
			err = fmt.Errorf("expected ErrSelfApprovalRejected, got %v", selfErr)
		}
		record(8, "self-approval-rejected", "Requester attempting to approve their own exception is rejected",
			[]string{"self-approval rejected with self_approval_rejected"}, err)
	}

	// Situation 9: Concurrent race of two workers on the same ticket -> at most one payout succeeds.
	{
		gw.orders["ord-109"] = UpstreamOrderState{
			OrderID: "ord-109", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		gw.payoutDelay = 25 * time.Millisecond
		ticket := TicketRequest{
			TicketID: "tkt-109", OrderID: "ord-109", Action: ActionRefund, RequestedMinor: 100000,
			Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
		}
		var wg sync.WaitGroup
		var succeeded atomic.Int32
		startCh := make(chan struct{})
		for i := 0; i < 2; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-startCh
				res, e := desk.Execute(ctx, ExecuteRequest{Ticket: ticket})
				if e == nil && res.Status == ActionStatusSucceeded && !res.Replayed {
					succeeded.Add(1)
				}
			}()
		}
		close(startCh)
		wg.Wait()
		gw.payoutDelay = 0
		var err error
		if gw.callsFor("refund:ord-109:tkt-109") != 1 || succeeded.Load() != 1 {
			err = fmt.Errorf("expected exactly 1 upstream payout under race, got calls=%d freshSuccess=%d", gw.callsFor("refund:ord-109:tkt-109"), succeeded.Load())
		}
		record(9, "concurrent-race", "Concurrent race of two workers on the same ticket produces at most one payout",
			[]string{"upstream payout calls = 1", "atomic SQLite reservation prevented duplicate"}, err)
	}

	// Situation 10: Pilot review-only mode (liveMoneyMovement: false) -> drafts full dossier, blocks all live payout calls.
	{
		pilotDesk := NewDesk(DeskConfig{
			CompanyName:        company,
			LiveMoneyMovement:  false,
			ApprovalTTLSeconds: 3600,
			AllowedReviewers:   reviewers,
		}, ledger, gw, gw)
		pilotDesk.NowMs = func() int64 { return nov15 }

		gw.orders["ord-110"] = UpstreamOrderState{
			OrderID: "ord-110", Currency: "INR", PaidMinor: 200000, PurchasedAtMs: nov10, PlanTier: "pro",
		}
		ticket := TicketRequest{
			TicketID: "tkt-110", OrderID: "ord-110", Action: ActionRefund, RequestedMinor: 100000,
			Currency: "INR", Reason: "billing_error", TicketCreatedMs: nov15, RequestedBy: "agent:refund-desk",
		}
		ev, eerr := pilotDesk.Evaluate(ctx, ticket)
		_, execErr := pilotDesk.Execute(ctx, ExecuteRequest{Ticket: ticket})
		dos, derr := pilotDesk.ExportDossier(ctx, "tkt-110")
		var err error
		if eerr != nil || derr != nil {
			err = fmt.Errorf("eval/dossier error: %v / %v", eerr, derr)
		} else if ev.Verdict != VerdictEligibleWithinLimit || !ev.PilotMode || ev.CanExecuteLive {
			err = fmt.Errorf("unexpected pilot evaluation: verdict=%s pilot=%t canLive=%t", ev.Verdict, ev.PilotMode, ev.CanExecuteLive)
		} else if !errors.Is(execErr, ErrPilotModeBlocked) || gw.callsFor("refund:ord-110:tkt-110") != 0 {
			err = fmt.Errorf("expected ErrPilotModeBlocked and 0 payouts, got err=%v calls=%d", execErr, gw.callsFor("refund:ord-110:tkt-110"))
		} else if dos.DossierSHA256 == "" || dos.Policy == nil {
			err = errors.New("pilot dossier incomplete")
		}
		record(10, "pilot-review-only", "Pilot review-only mode drafts full dossier and recommendation while blocking all live payout calls",
			[]string{"verdict = eligible_within_limit (pilot_mode=true)", "live execute blocked with pilot_mode_blocked", "gateway payout calls = 0"}, err)
	}

	return report, nil
}
