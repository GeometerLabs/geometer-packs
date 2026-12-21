package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Transport delivers outbound WhatsApp messages (in-memory fake, stand-in webhook, or live provider).
type Transport interface {
	Send(ctx context.Context, msg OutboundMessage) error
}

// MemoryTransport records sent messages in memory (for unit tests and local runs).
type MemoryTransport struct {
	Sent     []OutboundMessage
	FailNext bool
	FailErr  error
}

func (m *MemoryTransport) Send(_ context.Context, msg OutboundMessage) error {
	if m.FailNext {
		m.FailNext = false
		if m.FailErr != nil {
			return m.FailErr
		}
		return fmt.Errorf("simulated transport outage")
	}
	m.Sent = append(m.Sent, msg)
	return nil
}

// WebhookTransport POSTs each outbound message as JSON to a stand-in or WhatsApp adapter URL.
type WebhookTransport struct {
	URL    string
	Client *http.Client
}

func (w *WebhookTransport) Send(ctx context.Context, msg OutboundMessage) error {
	c := w.Client
	if c == nil {
		c = &http.Client{Timeout: 5 * time.Second}
	}
	body, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", msg.IdempotencyKey)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("outbound webhook answered HTTP %d", resp.StatusCode)
	}
	return nil
}

// GuardDecision is the verdict from geo-guard (or local Guard stand-in) on a refund call.
type GuardDecision struct {
	Status       string `json:"status"` // "allow" | "hold" | "refuse"
	Reason       string `json:"reason,omitempty"`
	ApprovalCode string `json:"approvalCode,omitempty"`
}

// GuardClient checks money-moving calls (refunds) against Guard rules outside the AI.
type GuardClient interface {
	CheckRefund(ctx context.Context, jobID, paymentID string, amountPaise int64, requestedBy string) (GuardDecision, error)
}

// LocalGuard enforces the exact refund ceiling locally when no external geo-guard HTTP proxy is configured.
type LocalGuard struct {
	LimitInr int64
}

func (g LocalGuard) CheckRefund(_ context.Context, jobID, paymentID string, amountPaise int64, _ string) (GuardDecision, error) {
	if amountPaise < 100 {
		return GuardDecision{Status: "refuse", Reason: "refund amount must be at least ₹1"}, nil
	}
	limitPaise := g.LimitInr * 100
	if amountPaise > limitPaise {
		return GuardDecision{
			Status:       "hold",
			Reason:       fmt.Sprintf("refund of %s exceeds refund.limitInr (%s); held for owner approval code", FormatINR(amountPaise/100), FormatINR(g.LimitInr)),
			ApprovalCode: RefundApprovalCode(jobID, paymentID, amountPaise/100),
		}, nil
	}
	return GuardDecision{Status: "allow"}, nil
}

// HTTPGuard calls a real geo-guard (or stand-in Guard HTTP server) on POST /v1/payments/{id}/refund.
type HTTPGuard struct {
	BaseURL string
	Client  *http.Client
}

var defaultHTTPGuardClient = &http.Client{Timeout: 5 * time.Second}

const maxGuardRefundRespBytes = 1 << 20 // 1 MiB

func (g *HTTPGuard) CheckRefund(ctx context.Context, jobID, paymentID string, amountPaise int64, requestedBy string) (GuardDecision, error) {
	c := g.Client
	if c == nil {
		c = defaultHTTPGuardClient
	}
	payload := map[string]any{
		"amount":  amountPaise,
		"receipt": fmt.Sprintf("refund:%s:%s:%d", jobID, paymentID, amountPaise),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return GuardDecision{}, err
	}
	endpoint := strings.TrimRight(g.BaseURL, "/") + "/v1/payments/" + url.PathEscape(paymentID) + "/refund"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return GuardDecision{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Geo-Requested-By", requestedBy)
	req.Header.Set("X-Razorpay-Idempotency-Key", fmt.Sprintf("refund:%s:%s:%d", jobID, paymentID, amountPaise))
	resp, err := c.Do(req)
	if err != nil {
		return GuardDecision{}, err
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxGuardRefundRespBytes+1))
	if err != nil {
		return GuardDecision{}, fmt.Errorf("read guard refund response: %w", err)
	}
	if len(respBody) > maxGuardRefundRespBytes {
		return GuardDecision{}, fmt.Errorf("guard refund response exceeded %d bytes", maxGuardRefundRespBytes)
	}
	var parsed map[string]any
	if len(bytes.TrimSpace(respBody)) > 0 {
		if err := json.Unmarshal(respBody, &parsed); err != nil && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusAccepted) {
			return GuardDecision{}, fmt.Errorf("decode guard refund response: %w", err)
		}
	}
	reason, _ := parsed["reason"].(string)
	code, _ := parsed["approvalCode"].(string)
	switch resp.StatusCode {
	case http.StatusOK, http.StatusCreated:
		return GuardDecision{Status: "allow"}, nil
	case http.StatusAccepted:
		return GuardDecision{Status: "hold", Reason: reason, ApprovalCode: code}, nil
	default:
		if reason == "" {
			reason = fmt.Sprintf("guard refused refund (HTTP %d)", resp.StatusCode)
		}
		return GuardDecision{Status: "refuse", Reason: reason}, nil
	}
}

// InboundMessage is one incoming WhatsApp message from a customer, staff member, or owner.
type InboundMessage struct {
	ID        string `json:"id"`
	From      string `json:"from"`
	Name      string `json:"name,omitempty"`
	Text      string `json:"text"`
	ButtonID  string `json:"buttonId,omitempty"`
	PhotoRef  string `json:"photoRef,omitempty"`
	Language  string `json:"language,omitempty"`
	TrialDate string `json:"trialDate,omitempty"`
}

// InboundResult summarizes what the agent did for an inbound message.
type InboundResult struct {
	Action   string `json:"action"`
	JobID    string `json:"jobId,omitempty"`
	Reply    string `json:"reply,omitempty"`
	OptedOut bool   `json:"optedOut,omitempty"`
}

// Agent runs all Repair & Alteration workflows over SQLite Store with deterministic guards.
type Agent struct {
	Settings  *Settings
	Store     *Store
	Transport Transport
	Guard     GuardClient
	Now       func() int64

	// OnBeforeOutboundFlush is an optional test hook (e.g. crash simulation right after SQLite commit).
	OnBeforeOutboundFlush func(jobID string, target JobStatus)
}

// NewAgent builds an Agent with sensible defaults.
func NewAgent(s *Settings, st *Store, tr Transport, g GuardClient, now func() int64) *Agent {
	if tr == nil {
		tr = &MemoryTransport{}
	}
	if g == nil {
		g = LocalGuard{LimitInr: s.Refund.LimitInr}
	}
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Agent{Settings: s, Store: st, Transport: tr, Guard: g, Now: now}
}

func (a *Agent) pickLanguage(requested string) string {
	if requested != "" && a.Settings.HasLanguage(requested) {
		return requested
	}
	return a.Settings.DefaultLanguage()
}

// queueAndSend enqueues an idempotent outbound message (unless recipient sent STOP) and flushes.
func (a *Agent) queueAndSend(ctx context.Context, msg OutboundMessage) error {
	if msg.Recipient == "" {
		return nil
	}
	// Never send to a customer who sent STOP (owner alerts always go to owner).
	if !a.Settings.IsOwner(msg.Recipient) && a.Store.IsOptedOut(msg.Recipient) {
		_ = a.Store.AppendAudit(a.Now(), msg.JobID, msg.Recipient, "outbound_blocked", "opted_out", "opt-out", map[string]any{
			"key": msg.IdempotencyKey, "kind": msg.Kind,
		})
		return nil
	}
	if msg.CreatedAtMs == 0 {
		msg.CreatedAtMs = a.Now()
	}
	if _, err := a.Store.QueueOutbound(msg); err != nil {
		return err
	}
	return a.FlushPendingOutbound(ctx)
}

// FlushPendingOutbound delivers any queued outbound messages exactly once (crash-recovery path).
func (a *Agent) FlushPendingOutbound(ctx context.Context) error {
	pending, err := a.Store.PendingOutbound()
	if err != nil {
		return err
	}
	for _, msg := range pending {
		if !a.Settings.IsOwner(msg.Recipient) && a.Store.IsOptedOut(msg.Recipient) {
			_ = a.Store.MarkOutboundBlocked(msg.IdempotencyKey)
			continue
		}
		if err := a.Transport.Send(ctx, msg); err != nil {
			return err
		}
		if err := a.Store.MarkOutboundSent(msg.IdempotencyKey, a.Now()); err != nil {
			return err
		}
	}
	return nil
}

// Tick runs periodic maintenance:
// 1. Flushes any queued outbound messages (crash recovery).
// 2. Sends at most 1 reminder for unapproved estimates past ReminderAfterHours.
// 3. Sends warranty and service reminders (at most one per job per kind, aftercare only).
// 4. NEVER auto-closes disputed jobs.
func (a *Agent) Tick(ctx context.Context) (sentReminders int, err error) {
	if err := a.FlushPendingOutbound(ctx); err != nil {
		return 0, err
	}
	remHours := a.Settings.Estimate.ReminderAfterHours
	if remHours <= 0 {
		remHours = 24
	}
	cutoff := a.Now() - int64(remHours)*int64(time.Hour/time.Millisecond)
	due, err := a.Store.DueEstimateReminders(cutoff)
	if err != nil {
		return 0, err
	}
	for _, est := range due {
		j, err := a.Store.GetJob(est.JobID)
		if err != nil {
			continue
		}
		if j.Status == StatusDisputed || j.Status == StatusCancelled || j.Status == StatusClosed {
			continue
		}
		if a.Store.IsOptedOut(j.CustomerPhone) {
			continue
		}
		p := Pack(j.Language)
		body := fmt.Sprintf("%s", strings.TrimSpace(
			fillEstimateReminder(p, j.ID, est.Version, est.TotalInr),
		))
		msg := OutboundMessage{
			IdempotencyKey: fmt.Sprintf("est-reminder:%s:%s", j.ID, est.Version),
			JobID:          j.ID,
			Recipient:      j.CustomerPhone,
			Kind:           "estimate_reminder",
			Language:       j.Language,
			Body:           body,
			Buttons:        estimateButtons(j, est.Version, est.TotalInr),
			CreatedAtMs:    a.Now(),
		}
		claimed, err := a.Store.ClaimEstimateReminder(j.ID, est.Version, msg, a.Now())
		if err != nil {
			return sentReminders, err
		}
		if claimed {
			sentReminders++
		}
	}
	// 3. Warranty-ending and service-due reminders (repair shops that turned aftercare on).
	nAfter, err := a.sendAftercareReminders(ctx)
	sentReminders += nAfter
	if err != nil {
		return sentReminders, err
	}
	if err := a.FlushPendingOutbound(ctx); err != nil {
		return sentReminders, err
	}
	return sentReminders, nil
}

var (
	stopRe        = regexp.MustCompile(`(?i)^\s*(stop|unsubscribe|रुको|बंद करो|നിർത്തൂ|ನಿಲ್ಲಿಸಿ)\s*[!.]*$`)
	statusQueryRe = regexp.MustCompile(`(?i)\b(status|is it ready|ready\??|update|when ready|kab ready|kya hua|तैयार|रेडी|തയ്യാറായോ|റെഡി|ಸಿದ್ಧವಾಗಿದೆಯೇ|ರೆಡಿ)\b`)
	// warrantyQueryRe has no \b on purpose: Go's \b only knows ASCII letters, so it would never match the Hindi, Malayalam and Kannada words.
	warrantyQueryRe = regexp.MustCompile(`(?i)(warranty|वारंटी|गारंटी|വാറന്റി|വാറണ്ടി|ವಾರಂಟಿ)`)
	bookBtnRe       = regexp.MustCompile(`^book:(j-\d+)$`)
	paidClaimRe     = regexp.MustCompile(`(?i)\b(i paid|paid already|payment done|sent upi|upi done|paid ₹?\d+|भुगतान कर दिया|पैसे भेज दिए|പണം അടച്ചു|ಪಾವತಿ ಮಾಡಿದ್ದೇನೆ)\b`)
	disputeRe       = regexp.MustCompile(`(?i)\b(dispute|overcharged|wrong bill|complaint|damaged|not working|issue with bill|विवाद|गलत बिल|പരാതി|ವಿವಾದ)\b`)
	jobRefRe        = regexp.MustCompile(`(?i)\b(j-\d+)\b`)
	approveBtnRe    = regexp.MustCompile(`^approve:(j-\d+):(est-v\d+):(\d+)$`)
	declineBtnRe    = regexp.MustCompile(`^decline:(j-\d+):(est-v\d+)$`)
	approveTextRe   = regexp.MustCompile(`(?i)^\s*(approve|yes|ok|confirm|मंज़ूर|അംഗീകരിക്കുക|ಅನುಮೋದಿಸಿ)\b`)
	declineTextRe   = regexp.MustCompile(`(?i)^\s*(decline|no|reject|cancel estimate|अस्वीकार|നിരസിക്കുക|ನಿರಾಕರಿಸಿ)\b`)
	estimateVerRe   = regexp.MustCompile(`(?i)\b(est-v\d+)\b`)
	rupeeNumberRe   = regexp.MustCompile(`(?:₹|rs\.?\s*)?(\d{2,6})`)
	staffCmdRe      = regexp.MustCompile(`(?i)^\s*(ready|trial-ready|delivered|handed-over|estimate|extra|paid|resolve)\s+(j-\d+)(.*)$`)
)

// HandleInbound routes an inbound WhatsApp message deterministically.
func (a *Agent) HandleInbound(ctx context.Context, msg InboundMessage) (InboundResult, error) {
	from := NormalizePhone(msg.From)
	text := strings.TrimSpace(msg.Text)
	if msg.ID == "" {
		msg.ID = fmt.Sprintf("in-%d", a.Now())
	}

	// 1. STOP opt-out halts all future messages immediately.
	if stopRe.MatchString(text) {
		if err := a.Store.MarkOptOut(from, a.Now()); err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "opt_out", OptedOut: true}, nil
	}

	// 2. Owner or listed staff command shortcut via WhatsApp.
	if a.Settings.IsOwner(from) || a.Settings.FindStaff(from) != nil {
		if m := staffCmdRe.FindStringSubmatch(text); m != nil {
			return a.handleStaffCommand(ctx, from, strings.ToLower(m[1]), strings.ToLower(m[2]), strings.TrimSpace(m[3]))
		}
	}

	// 2b. Owner (or listed staff) pressed "Book a visit" on a follow-up prompt.
	if m := bookBtnRe.FindStringSubmatch(msg.ButtonID); m != nil && (a.Settings.IsOwner(from) || a.Settings.FindStaff(from) != nil) {
		return a.handleBookVisitButton(ctx, from, m[1], msg.ID)
	}

	// 3. Button replies from customer (approve / decline bound strictly to job, version, exact total).
	if msg.ButtonID != "" {
		if m := approveBtnRe.FindStringSubmatch(msg.ButtonID); m != nil {
			tot, _ := strconv.ParseInt(m[3], 10, 64)
			return a.handleCustomerApprove(ctx, from, m[1], m[2], tot, msg.ID)
		}
		if m := declineBtnRe.FindStringSubmatch(msg.ButtonID); m != nil {
			return a.handleCustomerDecline(ctx, from, m[1], m[2], msg.ID)
		}
	}

	// Look up customer's latest job (or explicitly named j-N).
	var job *JobCard
	if ref := jobRefRe.FindStringSubmatch(text); ref != nil {
		if j, err := a.Store.GetJob(strings.ToLower(ref[1])); err == nil && NormalizePhone(j.CustomerPhone) == from {
			job = j
		}
	}
	if job == nil {
		job, _ = a.Store.LatestJobForCustomer(from)
	}

	// 4. Customer raises dispute.
	if job != nil && disputeRe.MatchString(text) {
		j, err := a.RaiseDispute(ctx, from, job.ID, text)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "dispute_opened", JobID: j.ID, Reply: Pack(j.Language).DisputeAck}, nil
	}

	// 5. Customer claims "I paid" (with or without screenshot) -> alert owner, keep balance unpaid.
	if job != nil && paidClaimRe.MatchString(text) {
		reply, err := a.RecordPaymentClaim(ctx, from, job.ID, text, msg.PhotoRef, msg.ID)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "payment_claim_unverified", JobID: job.ID, Reply: reply}, nil
	}

	// 5b. Customer asks about their warranty -> answer from the saved warranty date (aftercare shops only).
	if warrantyQueryRe.MatchString(text) {
		reply, jid, ok, err := a.WarrantyAnswer(ctx, from, msg.ID)
		if err != nil {
			return InboundResult{}, err
		}
		if ok {
			return InboundResult{Action: "warranty_reply", JobID: jid, Reply: reply}, nil
		}
	}

	// 6. Customer asks "status" / "is it ready?" -> read saved state only!
	if statusQueryRe.MatchString(text) {
		reply, jid, err := a.CheckStatus(ctx, from, job, msg.ID, msg.Language)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "status_reply", JobID: jid, Reply: reply}, nil
	}

	// 7. Customer approves or declines pending estimate via text.
	if job != nil && (job.Status == StatusEstimateSent || job.Status == StatusExtraWorkPending) {
		if approveTextRe.MatchString(text) {
			ver := job.CurrentEstimateVersion
			if vm := estimateVerRe.FindStringSubmatch(text); vm != nil {
				ver = strings.ToLower(vm[1])
			}
			expectedTotal := job.EstimateTotalInr
			if nm := rupeeNumberRe.FindStringSubmatch(text); nm != nil {
				if v, err := strconv.ParseInt(nm[1], 10, 64); err == nil {
					expectedTotal = v
				}
			}
			return a.handleCustomerApprove(ctx, from, job.ID, ver, expectedTotal, msg.ID)
		}
		if declineTextRe.MatchString(text) {
			ver := job.CurrentEstimateVersion
			if vm := estimateVerRe.FindStringSubmatch(text); vm != nil {
				ver = strings.ToLower(vm[1])
			}
			return a.handleCustomerDecline(ctx, from, job.ID, ver, msg.ID)
		}
	}

	// 8. Default: new intake (reply strictly from approved facts, never invent repair prices).
	return a.HandleIntake(ctx, msg)
}

func (a *Agent) handleStaffCommand(ctx context.Context, from, cmd, jobID, rest string) (InboundResult, error) {
	switch cmd {
	case "ready":
		j, err := a.MarkReadyForPickup(ctx, from, jobID)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "ready_for_pickup", JobID: j.ID}, nil
	case "trial-ready":
		j, err := a.MarkReadyForTrial(ctx, from, jobID)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "ready_for_trial", JobID: j.ID}, nil
	case "delivered", "handed-over":
		j, _, err := a.RecordHandover(ctx, from, jobID)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "handed_over", JobID: j.ID}, nil
	case "estimate", "extra":
		parts := strings.Fields(rest)
		if len(parts) < 1 {
			return InboundResult{}, fmt.Errorf("usage: %s %s <amount_inr> <description>", cmd, jobID)
		}
		amt, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || amt <= 0 {
			return InboundResult{}, fmt.Errorf("estimate amount must be whole rupees")
		}
		desc := "Service / parts"
		if len(parts) > 1 {
			desc = strings.Join(parts[1:], " ")
		}
		est, err := a.SubmitEstimate(ctx, from, jobID, []EstimateItem{{Description: desc, Qty: 1, UnitInr: amt}}, desc, "", cmd == "extra")
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "estimate_sent", JobID: jobID, Reply: est.Version}, nil
	case "paid":
		parts := strings.Fields(rest)
		if len(parts) < 1 {
			return InboundResult{}, fmt.Errorf("usage: paid %s <amount_inr> [ref]", jobID)
		}
		amt, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || amt <= 0 {
			return InboundResult{}, fmt.Errorf("paid amount must be whole rupees")
		}
		ref := ""
		if len(parts) > 1 {
			ref = strings.Join(parts[1:], " ")
		}
		method := "upi_owner_marked"
		if !a.Settings.OwnerMarked() {
			method = "razorpay_verified"
		}
		_, err = a.RecordVerifiedPayment(ctx, from, jobID, "balance", method, ref, amt)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "payment_verified", JobID: jobID}, nil
	case "resolve":
		j, err := a.ResolveDispute(ctx, from, jobID, rest, StatusClosed)
		if err != nil {
			return InboundResult{}, err
		}
		return InboundResult{Action: "dispute_resolved", JobID: j.ID}, nil
	default:
		return InboundResult{}, fmt.Errorf("unknown staff command %q", cmd)
	}
}
