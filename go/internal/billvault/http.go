package billvault

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// Server wraps a Vault with a deterministic HTTP JSON + WhatsApp-inbound interface.
type Server struct {
	Vault *Vault
	Now   func() time.Time
}

// NewHandler constructs the HTTP handler for the vault binary.
func NewHandler(v *Vault, now func() time.Time) http.Handler {
	if now == nil {
		now = time.Now
	}
	s := &Server{Vault: v, Now: now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleHealth)
	mux.HandleFunc("POST /api/proposals", s.handlePropose)
	mux.HandleFunc("PATCH /api/proposals/{id}", s.handleEditProposal)
	mux.HandleFunc("POST /api/proposals/{id}/confirm", s.handleConfirmProposal)
	mux.HandleFunc("POST /api/proposals/{id}/cancel", s.handleCancelProposal)
	mux.HandleFunc("GET /api/bills", s.handleListBills)
	mux.HandleFunc("DELETE /api/bills/{id}", s.handleDeleteBill)
	mux.HandleFunc("POST /api/bills/{id}/dismiss-reminders", s.handleDismissReminders)
	mux.HandleFunc("POST /api/delete-all", s.handleDeleteAll)
	mux.HandleFunc("GET /api/export", s.handleExport)
	mux.HandleFunc("POST /api/reminders/run", s.handleRunReminders)
	mux.HandleFunc("POST /api/claims/draft", s.handleDraftClaim)
	mux.HandleFunc("POST /api/stop", s.handleStop)
	mux.HandleFunc("GET /api/outbox", s.handleOutbox)
	mux.HandleFunc("POST /whatsapp/inbound", s.handleWhatsAppInbound)
	return mux
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidInput):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrUnauthorizedUser):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotPending):
		writeJSON(w, http.StatusConflict, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"service": "vault",
		"name":    s.Vault.Settings.Name,
	})
}

func (s *Server) handlePropose(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID       string `json:"user_id"`
		PhotoRef     string `json:"photo_ref"`
		Item         string `json:"item"`
		Seller       string `json:"seller"`
		AmountInr    int64  `json:"amount_inr"`
		PurchaseDate string `json:"purchase_date"`
		ExpiryDate   string `json:"expiry_date"`
		Category     string `json:"category"`
		SerialNo     string `json:"serial_no"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	p, err := s.Vault.ProposeFromPhoto(req.UserID, req.PhotoRef, ProposalFields{
		Item:         req.Item,
		Seller:       req.Seller,
		AmountInr:    req.AmountInr,
		PurchaseDate: req.PurchaseDate,
		ExpiryDate:   req.ExpiryDate,
		Category:     req.Category,
		SerialNo:     req.SerialNo,
	}, s.Now().UnixMilli())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"saved":    false,
		"proposal": p,
	})
}

func (s *Server) handleEditProposal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		UserID string        `json:"user_id"`
		Patch  ProposalPatch `json:"patch"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	p, err := s.Vault.EditProposal(req.UserID, id, req.Patch)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":    false,
		"proposal": p,
	})
}

func (s *Server) handleConfirmProposal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	bill, spike, err := s.Vault.ConfirmProposal(req.UserID, id, s.Now().UnixMilli())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"saved":       true,
		"bill":        bill,
		"spike_alert": spike,
	})
}

func (s *Server) handleCancelProposal(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if err := s.Vault.CancelProposal(req.UserID, id); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"cancelled": true})
}

func (s *Server) handleListBills(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	bills, err := s.Vault.ListBills(userID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if bills == nil {
		bills = []Bill{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"bills": bills})
}

func (s *Server) handleDeleteBill(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	userID := r.URL.Query().Get("user_id")
	if userID == "" {
		var req struct {
			UserID string `json:"user_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		userID = req.UserID
	}
	res, err := s.Vault.DeleteBill(userID, id)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleDismissReminders(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if err := s.Vault.DismissBillReminders(req.UserID, id); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"dismissed": true})
}

func (s *Server) handleDeleteAll(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	res, err := s.Vault.DeleteAllBills(req.UserID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	exp, err := s.Vault.ExportUserVault(userID, s.Now())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exp)
}

func (s *Server) handleRunReminders(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Today string `json:"today"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.Today) == "" {
		req.Today = s.Now().UTC().Format("2006-01-02")
	}
	sent, err := s.Vault.RunDueReminders(req.Today, s.Now().UnixMilli())
	if err != nil {
		writeErr(w, err)
		return
	}
	if sent == nil {
		sent = []SentReminder{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"today": req.Today,
		"sent":  sent,
	})
}

func (s *Server) handleDraftClaim(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
		BillID string `json:"bill_id"`
		Query  string `json:"query"`
		Issue  string `json:"issue"`
		Today  string `json:"today"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.Today) == "" {
		req.Today = s.Now().UTC().Format("2006-01-02")
	}
	draft, err := s.Vault.DraftWarrantyClaim(req.UserID, req.BillID, req.Query, req.Issue, req.Today, s.Now().UnixMilli())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"auto_sent": false,
		"draft":     draft,
	})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID  string `json:"user_id"`
		Stopped *bool  `json:"stopped"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	stopVal := true
	if req.Stopped != nil {
		stopVal = *req.Stopped
	}
	if err := s.Vault.SetStopped(req.UserID, stopVal, s.Now().UnixMilli()); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user_id": req.UserID, "stopped": stopVal})
}

func (s *Server) handleOutbox(w http.ResponseWriter, r *http.Request) {
	userID := r.URL.Query().Get("user_id")
	msgs, err := s.Vault.ListOutbox(userID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if msgs == nil {
		msgs = []OutboxMessage{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

// handleWhatsAppInbound handles concise WhatsApp commands ("STOP", "delete all my bills",
// "confirm <proposal_id>", "export", or warranty queries like "my inverter stopped working").
func (s *Server) handleWhatsAppInbound(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UserID string `json:"user_id"`
		Text   string `json:"text"`
		Today  string `json:"today"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	userID := normalizeUserID(req.UserID)
	text := strings.TrimSpace(req.Text)
	lower := strings.ToLower(text)
	today := strings.TrimSpace(req.Today)
	if today == "" {
		today = s.Now().UTC().Format("2006-01-02")
	}
	if userID == "" || text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "user_id and text are required"})
		return
	}

	switch {
	case lower == "stop":
		if err := s.Vault.SetStopped(userID, true, s.Now().UnixMilli()); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "stopped", "reply": "Reminders stopped. You will receive no more alerts."})
	case lower == "delete all" || lower == "delete all my bills":
		res, err := s.Vault.DeleteAllBills(userID)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "deleted_all", "result": res})
	case strings.HasPrefix(lower, "confirm "):
		propID := strings.TrimSpace(text[len("confirm "):])
		bill, spike, err := s.Vault.ConfirmProposal(userID, propID, s.Now().UnixMilli())
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "confirmed", "bill": bill, "spike_alert": spike})
	case lower == "export":
		exp, err := s.Vault.ExportUserVault(userID, s.Now())
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "export", "export": exp})
	default:
		draft, err := s.Vault.DraftWarrantyClaim(userID, "", text, text, today, s.Now().UnixMilli())
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "claim_draft", "auto_sent": false, "draft": draft})
	}
}
