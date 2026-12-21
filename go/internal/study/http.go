package study

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// WhatsAppWebhookEvent is a minimal inbound WhatsApp message payload with idempotent webhookId.
type WhatsAppWebhookEvent struct {
	WebhookID string `json:"webhookId"`
	From      string `json:"from"`
	Text      string `json:"text"`
	PackID    string `json:"packId,omitempty"`
	Day       string `json:"day,omitempty"`
	Hour      *int   `json:"hour,omitempty"`
	Language  string `json:"language,omitempty"`
	Grade     int    `json:"grade,omitempty"`
}

// NewHandler creates the HTTP API handler for both Study Explainer and Everyday English Practice.
// If internalToken is non-empty, /api/* endpoints require "Authorization: Bearer <token>".
// /healthz and /readyz remain unauthenticated for container health checks.
func NewHandler(svc *Service, internalToken string) http.Handler {
	mux := http.NewServeMux()

	healthResp := func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":   true,
			"mode": svc.Settings.Mode,
			"name": svc.Settings.Name,
		})
	}
	mux.HandleFunc("GET /healthz", healthResp)
	mux.HandleFunc("GET /readyz", healthResp)

	auth := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if internalToken != "" {
				got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				if got != internalToken {
					writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized"})
					return
				}
			}
			next(w, r)
		}
	}

	mux.HandleFunc("GET /status", auth(func(w http.ResponseWriter, r *http.Request) {
		audit, err := svc.Store.AuditSchemaNoTracking()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		sourcesCount := 0
		var netCalls int64
		if svc.Sources != nil {
			sourcesCount = svc.Sources.Count()
			netCalls = svc.Sources.NetworkCalls()
		}
		packsCount := 0
		if svc.Packs != nil {
			packsCount = svc.Packs.Count()
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"name":              svc.Settings.Name,
			"mode":              svc.Settings.Mode,
			"offlineOnly":       svc.Settings.OfflineOnly,
			"languages":         svc.Settings.Languages,
			"sourcesLoaded":     sourcesCount,
			"packsLoaded":       packsCount,
			"networkCallsTotal": netCalls,
			"zeroTrackingOk":    audit.ZeroTrackingOK,
		})
	}))

	mux.HandleFunc("POST /api/learners", auth(func(w http.ResponseWriter, r *http.Request) {
		var req RegisterLearnerRequest
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		learner, notice, err := svc.Store.RegisterLearner(svc.Settings, req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{
			"learner":       learner,
			"consentNotice": notice,
		})
	}))

	mux.HandleFunc("POST /api/consent", auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LearnerID   string `json:"learnerId"`
			ParentPhone string `json:"parentPhone"`
			Granted     bool   `json:"granted"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		learner, err := svc.Store.RecordParentConsent(req.LearnerID, req.ParentPhone, req.Granted)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"learner": learner})
	}))

	mux.HandleFunc("POST /api/stop", auth(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			LearnerID string `json:"learnerId"`
		}
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		learner, err := svc.Store.StopLearner(req.LearnerID)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"learner": learner, "stopped": true})
	}))

	mux.HandleFunc("POST /api/explainer/ask", auth(func(w http.ResponseWriter, r *http.Request) {
		var req ExplainRequest
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		resp, err := svc.Explain(r.Context(), req)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/explainer/answer", auth(func(w http.ResponseWriter, r *http.Request) {
		var req AnswerCheckRequest
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		resp, err := svc.AnswerCheck(req)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/english/deliver", auth(func(w http.ResponseWriter, r *http.Request) {
		var req DeliverLessonRequest
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		resp, err := svc.DeliverDailyLesson(req)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("POST /api/english/answer", auth(func(w http.ResponseWriter, r *http.Request) {
		var req SubmitAnswerRequest
		if err := decodeJSON(r, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		resp, err := svc.SubmitEnglishAnswer(req)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}))

	mux.HandleFunc("GET /api/english/progress", auth(func(w http.ResponseWriter, r *http.Request) {
		learnerID := strings.TrimSpace(r.URL.Query().Get("learnerId"))
		if learnerID == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "learnerId query parameter is required"})
			return
		}
		summary, err := svc.GetProgress(learnerID)
		if err != nil {
			writeJSON(w, mapErrorStatus(err), map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, summary)
	}))

	mux.HandleFunc("GET /api/audit/schema", auth(func(w http.ResponseWriter, r *http.Request) {
		audit, err := svc.Store.AuditSchemaNoTracking()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, audit)
	}))

	mux.HandleFunc("GET /api/outbox", auth(func(w http.ResponseWriter, r *http.Request) {
		recipient := r.URL.Query().Get("recipient")
		msgs, err := svc.Store.ListOutbox(recipient)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
	}))

	mux.HandleFunc("POST /api/webhook/whatsapp", auth(func(w http.ResponseWriter, r *http.Request) {
		var ev WhatsAppWebhookEvent
		if err := decodeJSON(r, &ev); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		result, status, err := svc.HandleWhatsAppWebhook(r.Context(), ev)
		if err != nil {
			writeJSON(w, status, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, status, result)
	}))

	return mux
}

// HandleWhatsAppWebhook processes an inbound WhatsApp message with SQLite webhook-ID idempotency.
func (svc *Service) HandleWhatsAppWebhook(ctx context.Context, ev WhatsAppWebhookEvent) (map[string]any, int, error) {
	from := strings.TrimSpace(ev.From)
	text := strings.TrimSpace(ev.Text)
	if from == "" || text == "" {
		return nil, http.StatusBadRequest, errors.New("from and text are required")
	}

	// Idempotent webhook dedup: replaying the same webhookId returns the cached response and never consumes extra sessions/budget.
	if ev.WebhookID != "" {
		svc.Store.mu.Lock()
		var cached string
		err := svc.Store.db.QueryRow(`SELECT response_json FROM webhook_events WHERE webhook_id = ?`, ev.WebhookID).Scan(&cached)
		svc.Store.mu.Unlock()
		if err == nil {
			var parsed map[string]any
			if json.Unmarshal([]byte(cached), &parsed) == nil {
				parsed["duplicateWebhook"] = true
				return parsed, http.StatusOK, nil
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, http.StatusInternalServerError, err
		}
	}

	var result map[string]any
	if strings.EqualFold(text, "STOP") {
		learner, err := svc.Store.StopLearner(from)
		if err != nil {
			return nil, mapErrorStatus(err), err
		}
		result = map[string]any{"action": "stop", "stopped": true, "learner": learner}
	} else if svc.Settings.Mode == ModeExplainer {
		resp, err := svc.Explain(ctx, ExplainRequest{
			LearnerID:      from,
			Query:          text,
			Language:       ev.Language,
			Grade:          ev.Grade,
			IdempotencyKey: ev.WebhookID,
		})
		if err != nil {
			return nil, mapErrorStatus(err), err
		}
		result = map[string]any{"action": "explain", "response": resp}
	} else {
		resp, err := svc.DeliverDailyLesson(DeliverLessonRequest{
			LearnerID:      from,
			PackID:         ev.PackID,
			Day:            ev.Day,
			Hour:           ev.Hour,
			IdempotencyKey: ev.WebhookID,
		})
		if err != nil {
			return nil, mapErrorStatus(err), err
		}
		result = map[string]any{"action": "english_deliver", "response": resp}
	}

	if ev.WebhookID != "" {
		raw, _ := json.Marshal(result)
		svc.Store.mu.Lock()
		_, _ = svc.Store.db.Exec(
			`INSERT OR IGNORE INTO webhook_events (webhook_id, learner_id, response_json, created_at_ms) VALUES (?, ?, ?, ?)`,
			ev.WebhookID, from, string(raw), svc.Store.NowMs(),
		)
		svc.Store.mu.Unlock()
	}
	return result, http.StatusOK, nil
}

func decodeJSON(r *http.Request, dst any) error {
	defer r.Body.Close()
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func mapErrorStatus(err error) int {
	switch {
	case errors.Is(err, ErrLearnerNotFound):
		return http.StatusNotFound
	case errors.Is(err, ErrConsentRequired), errors.Is(err, ErrParentMismatch), errors.Is(err, ErrStopped):
		return http.StatusForbidden
	default:
		return http.StatusBadRequest
	}
}
