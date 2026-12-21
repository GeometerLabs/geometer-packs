package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/GeometerLabs/agents/go/internal/jobs"
)

type httpServer struct {
	agent         *jobs.Agent
	internalToken string
	testClock     bool
	clockMs       *atomic.Int64
	mu            sync.Mutex
	ticks         int64
}

func newHTTPServer(agent *jobs.Agent, token string, testClock bool, clockMs *atomic.Int64) *httpServer {
	return &httpServer{
		agent:         agent,
		internalToken: token,
		testClock:     testClock,
		clockMs:       clockMs,
	}
}

func (s *httpServer) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleHealth)
	mux.HandleFunc("GET /status", s.auth(s.handleStatus))
	mux.HandleFunc("POST /inbound", s.auth(s.handleInbound))
	mux.HandleFunc("POST /tick", s.auth(s.handleTick))
	mux.HandleFunc("POST /clock", s.auth(s.handleClock))
	mux.HandleFunc("POST /jobs/visit", s.auth(s.handleVisit))
	mux.HandleFunc("POST /jobs/estimate", s.auth(s.handleEstimate))
	mux.HandleFunc("POST /jobs/estimate/approve", s.auth(s.handleEstimateApprove))
	mux.HandleFunc("POST /jobs/ready", s.auth(s.handleReady))
	mux.HandleFunc("POST /jobs/handover", s.auth(s.handleHandover))
	mux.HandleFunc("POST /jobs/payment", s.auth(s.handlePayment))
	mux.HandleFunc("POST /jobs/refund", s.auth(s.handleRefund))
	mux.HandleFunc("POST /jobs/refund/approve", s.auth(s.handleRefundApprove))
	mux.HandleFunc("POST /jobs/dispute", s.auth(s.handleDispute))
	mux.HandleFunc("POST /jobs/dispute/resolve", s.auth(s.handleDisputeResolve))
	mux.HandleFunc("GET /jobs", s.auth(s.handleListJobs))
	mux.HandleFunc("GET /jobs/{id}", s.auth(s.handleGetJob))
	mux.HandleFunc("GET /outbox", s.auth(s.handleOutbox))
	mux.HandleFunc("GET /report", s.auth(s.handleReport))
	mux.HandleFunc("GET /audit", s.auth(s.handleAudit))
	return mux
}

func (s *httpServer) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.internalToken != "" {
			got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if got != s.internalToken {
				writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
				return
			}
		}
		next(w, r)
	}
}

func (s *httpServer) handleHealth(w http.ResponseWriter, _ *http.Request) {
	if err := s.agent.Store.Ping(); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "pathway": "jobs", "version": jobsVersion, "mode": s.agent.Settings.Mode})
}

func (s *httpServer) handleStatus(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts, err := s.agent.Store.CountJobsByStatus()
	if err != nil {
		writeErr(w, err)
		return
	}
	pending, _ := s.agent.Store.PendingOutbound()
	writeJSON(w, http.StatusOK, map[string]any{
		"pathway":         "jobs",
		"version":         jobsVersion,
		"shop":            s.agent.Settings.Name,
		"mode":            s.agent.Settings.Mode,
		"jobs":            counts,
		"pendingOutbound": len(pending),
		"ticks":           s.ticks,
		"nowMs":           s.agent.Now(),
	})
}

func (s *httpServer) handleClock(w http.ResponseWriter, r *http.Request) {
	if !s.testClock {
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "test clock is disabled"})
		return
	}
	var req struct {
		NowMs     int64 `json:"nowMs"`
		AdvanceMs int64 `json:"advanceMs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.NowMs > 0 {
		s.clockMs.Store(req.NowMs)
	} else if req.AdvanceMs != 0 {
		cur := s.agent.Now()
		s.clockMs.Store(cur + req.AdvanceMs)
	}
	writeJSON(w, http.StatusOK, map[string]any{"nowMs": s.agent.Now()})
}

func (s *httpServer) handleInbound(w http.ResponseWriter, r *http.Request) {
	var msg jobs.InboundMessage
	if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.agent.HandleInbound(r.Context(), msg)
	if err != nil {
		writeJSON(w, statusCodeForErr(err), map[string]any{"error": err.Error(), "result": res})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *httpServer) handleTick(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.agent.Tick(r.Context())
	s.ticks++
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "remindersSent": n, "ticks": s.ticks})
}

func (s *httpServer) handleVisit(w http.ResponseWriter, r *http.Request) {
	var req struct {
		JobID        string `json:"jobId"`
		TechnicianID string `json:"technicianId"`
		SlotDate     string `json:"slotDate"`
		SlotStart    string `json:"slotStart"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	vb, err := s.agent.BookVisit(r.Context(), req.JobID, req.TechnicianID, req.SlotDate, req.SlotStart)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, vb)
}

func (s *httpServer) handleEstimate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActorPhone  string              `json:"actorPhone"`
		JobID       string              `json:"jobId"`
		Items       []jobs.EstimateItem `json:"items"`
		Notes       string              `json:"notes"`
		TrialDate   string              `json:"trialDate"`
		IsExtraWork bool                `json:"isExtraWork"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	est, err := s.agent.SubmitEstimate(r.Context(), req.ActorPhone, req.JobID, req.Items, req.Notes, req.TrialDate, req.IsExtraWork)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, est)
}

func (s *httpServer) handleEstimateApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CustomerPhone    string `json:"customerPhone"`
		JobID            string `json:"jobId"`
		Version          string `json:"version"`
		ExpectedTotalInr int64  `json:"expectedTotalInr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	est, job, err := s.agent.ApproveEstimate(r.Context(), req.CustomerPhone, req.JobID, req.Version, req.ExpectedTotalInr)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"estimate": est, "job": job})
}

func (s *httpServer) handleReady(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StaffPhone string `json:"staffPhone"`
		JobID      string `json:"jobId"`
		Kind       string `json:"kind"` // "ready_for_trial" | "ready_for_pickup" (default)
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var (
		job *jobs.JobCard
		err error
	)
	if req.Kind == string(jobs.StatusReadyForTrial) {
		job, err = s.agent.MarkReadyForTrial(r.Context(), req.StaffPhone, req.JobID)
	} else {
		job, err = s.agent.MarkReadyForPickup(r.Context(), req.StaffPhone, req.JobID)
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *httpServer) handleHandover(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StaffPhone string `json:"staffPhone"`
		JobID      string `json:"jobId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	job, bal, err := s.agent.RecordHandover(r.Context(), req.StaffPhone, req.JobID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job, "balanceInr": bal})
}

func (s *httpServer) handlePayment(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActorPhone string `json:"actorPhone"`
		JobID      string `json:"jobId"`
		Kind       string `json:"kind"`
		Method     string `json:"method"`
		Reference  string `json:"reference"`
		AmountInr  int64  `json:"amountInr"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	if req.Kind == "" {
		req.Kind = "balance"
	}
	if req.Method == "" {
		if s.agent.Settings.OwnerMarked() {
			req.Method = "upi_owner_marked"
		} else {
			req.Method = "razorpay_verified"
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, err := s.agent.RecordVerifiedPayment(r.Context(), req.ActorPhone, req.JobID, req.Kind, req.Method, req.Reference, req.AmountInr)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rec)
}

func (s *httpServer) handleRefund(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActorPhone string `json:"actorPhone"`
		JobID      string `json:"jobId"`
		AmountInr  int64  `json:"amountInr"`
		Reason     string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rr, err := s.agent.RequestVisitAdvanceRefund(r.Context(), req.ActorPhone, req.JobID, req.AmountInr, req.Reason)
	if err != nil {
		writeErr(w, err)
		return
	}
	code := http.StatusOK
	if rr.Status == "held_for_approval" {
		code = http.StatusAccepted
	}
	writeJSON(w, code, rr)
}

func (s *httpServer) handleRefundApprove(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OwnerPhone string `json:"ownerPhone"`
		RefundID   string `json:"refundId"`
		Code       string `json:"code"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	rr, err := s.agent.ApproveHeldRefund(r.Context(), req.OwnerPhone, req.RefundID, req.Code)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rr)
}

func (s *httpServer) handleDispute(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ActorPhone string `json:"actorPhone"`
		JobID      string `json:"jobId"`
		Reason     string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	job, err := s.agent.RaiseDispute(r.Context(), req.ActorPhone, req.JobID, req.Reason)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *httpServer) handleDisputeResolve(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OwnerPhone string         `json:"ownerPhone"`
		JobID      string         `json:"jobId"`
		Resolution string         `json:"resolution"`
		NextStatus jobs.JobStatus `json:"nextStatus"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	job, err := s.agent.ResolveDispute(r.Context(), req.OwnerPhone, req.JobID, req.Resolution, req.NextStatus)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *httpServer) handleListJobs(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.agent.Store.ListJobs()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list})
}

func (s *httpServer) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.agent.Store.GetJob(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	ests, _ := s.agent.Store.EstimatesForJob(id)
	visits, _ := s.agent.Store.VisitsForJob(id)
	pays, _ := s.agent.Store.PaymentsForJob(id)
	claims, _ := s.agent.Store.ClaimsForJob(id)
	refs, _ := s.agent.Store.RefundsForJob(id)
	paid, refunded, remaining, _ := s.agent.Store.VerifiedBalance(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"job":          j,
		"estimates":    ests,
		"visits":       visits,
		"payments":     pays,
		"claims":       claims,
		"refunds":      refs,
		"paidInr":      paid,
		"refundedInr":  refunded,
		"remainingInr": remaining,
	})
}

func (s *httpServer) handleOutbox(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all, err := s.agent.Store.AllOutbound()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": all})
}

func (s *httpServer) handleReport(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.agent.Store.BuildReport(s.agent.Settings)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func (s *httpServer) handleAudit(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := s.agent.Store.AuditEntries()
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}

func statusCodeForErr(err error) int {
	switch {
	case errors.Is(err, jobs.ErrJobNotFound):
		return http.StatusNotFound
	case errors.Is(err, jobs.ErrUnauthorizedStaff):
		return http.StatusForbidden
	case errors.Is(err, jobs.ErrSlotTaken), errors.Is(err, jobs.ErrEstimateMismatch), errors.Is(err, jobs.ErrInvalidTransition), errors.Is(err, jobs.ErrDisputedJob), errors.Is(err, jobs.ErrRefundExceedsPaid), errors.Is(err, jobs.ErrInvalidApproval):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

func writeErr(w http.ResponseWriter, err error) {
	writeJSON(w, statusCodeForErr(err), map[string]any{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
