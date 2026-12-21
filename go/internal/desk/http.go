package desk

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// NewHandler wires the HTTP API for a Desk instance.
func NewHandler(d *Desk) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		handleHealth(d, w, r)
	})
	mux.HandleFunc("/readyz", func(w http.ResponseWriter, r *http.Request) {
		handleHealth(d, w, r)
	})
	mux.HandleFunc("/api/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		audit, err := d.Audit(1)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                     true,
			"program":                "desk",
			"name":                   d.cfg.Name,
			"mode":                   d.cfg.Mode,
			"checklists_count":       len(d.registry.List()),
			"stored_photos_count":    audit.StoredPhotosCount,
			"active_reminders_count": audit.ActiveRemindersCount,
			"opted_out_users_count":  audit.OptedOutUsersCount,
			"disclaimer":             DisclaimerEN,
		})
	})

	mux.HandleFunc("/api/checklists", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"checklists": d.registry.List(),
			"disclaimer": DisclaimerEN,
		})
	})

	mux.HandleFunc("/api/sessions", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		var req StartSessionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
			return
		}
		rep, err := d.StartSession(req)
		if err != nil {
			var unknown *UnknownSchemeError
			if errors.As(err, &unknown) {
				writeJSON(w, http.StatusNotFound, map[string]any{
					"error":      "unknown_scheme",
					"message":    unknown.Error(),
					"available":  unknown.Available,
					"disclaimer": DisclaimerEN,
				})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, rep)
	})

	mux.HandleFunc("/api/sessions/", func(w http.ResponseWriter, r *http.Request) {
		rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
		parts := strings.Split(strings.Trim(rest, "/"), "/")
		if len(parts) == 0 || parts[0] == "" {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
			return
		}
		sessionID := parts[0]
		if len(parts) == 1 && r.Method == http.MethodGet {
			rep, err := d.GetPreVisitReport(sessionID)
			if err != nil {
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, rep)
			return
		}
		if len(parts) == 2 && r.Method == http.MethodPost {
			switch parts[1] {
			case "docs":
				var body struct {
					HaveDocs  []string        `json:"have_docs"`
					DocStatus map[string]bool `json:"doc_status"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
					return
				}
				rep, err := d.UpdateDocs(sessionID, body.HaveDocs, body.DocStatus)
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, rep)
				return

			case "photo":
				var body struct {
					UserID         string   `json:"user_id"`
					FilePath       string   `json:"file_path"`
					PhotoBase64    string   `json:"photo_base64"`
					CaptionOrText  string   `json:"caption_or_text"`
					DetectedDocIDs []string `json:"detected_doc_ids"`
				}
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
					return
				}
				var rawBytes []byte
				if body.PhotoBase64 != "" {
					dec, err := base64.StdEncoding.DecodeString(body.PhotoBase64)
					if err != nil {
						writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_base64", "message": err.Error()})
						return
					}
					rawBytes = dec
				}
				res, err := d.ProcessDocumentPhoto(PhotoExtractionRequest{
					SessionID:      sessionID,
					UserID:         body.UserID,
					FilePath:       body.FilePath,
					PhotoBytes:     rawBytes,
					CaptionOrText:  body.CaptionOrText,
					DetectedDocIDs: body.DetectedDocIDs,
				})
				if err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "photo_error", "message": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, res)
				return

			case "letter":
				var req LetterRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
					return
				}
				req.SessionID = sessionID
				draft, err := d.RenderLetter(req)
				if err != nil {
					if errors.Is(err, ErrMissingMandatoryDocs) {
						writeJSON(w, http.StatusConflict, map[string]any{
							"error":   "missing_mandatory_docs",
							"message": err.Error(),
							"draft":   draft,
						})
						return
					}
					writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, draft)
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
	})

	mux.HandleFunc("/api/tokens", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			list, err := d.ActiveReminders(r.URL.Query().Get("user_id"))
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
			if list == nil {
				list = []TokenReminder{}
			}
			writeJSON(w, http.StatusOK, map[string]any{"reminders": list})
		case http.MethodPost:
			var req RegisterTokenRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
				return
			}
			rem, err := d.RegisterToken(req)
			if err != nil {
				if errors.Is(err, ErrUserOptedOut) {
					writeJSON(w, http.StatusForbidden, map[string]any{"error": "opted_out", "message": err.Error()})
					return
				}
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": err.Error()})
				return
			}
			writeJSON(w, http.StatusOK, rem)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		}
	})

	mux.HandleFunc("/api/reminders/tick", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		var body struct {
			NowMs int64 `json:"now_ms"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		dispatches, err := d.ProcessDueReminders(body.NowMs)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if dispatches == nil {
			dispatches = []ReminderDispatch{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"dispatches": dispatches})
	})

	mux.HandleFunc("/api/messages", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		var req MessageRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
			return
		}
		resp, err := d.HandleMessage(req)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, resp)
	})

	mux.HandleFunc("/api/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		var body struct {
			UserID string `json:"user_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
			return
		}
		res, err := d.HandleStop(body.UserID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad_request", "message": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, res)
	})

	mux.HandleFunc("/api/privacy/audit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		audit, err := d.Audit(50)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, audit)
	})

	return mux
}

func handleHealth(d *Desk, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	photos, err := d.StoredPhotoCount()
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"program":             "desk",
		"checklists":          len(d.registry.List()),
		"stored_photos_count": photos,
	})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
