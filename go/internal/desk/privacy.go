package desk

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
)

// DefaultDailyModelCapPerUser is the default per-user daily AI/model interaction cap before
// falling back cleanly to the deterministic button menu.
const DefaultDailyModelCapPerUser = 5

// PhotoExtractionRequest represents an uploaded document photo reference passed for checklist extraction.
// The photo bytes and/or temp file path are strictly ephemeral and wiped immediately after extraction.
type PhotoExtractionRequest struct {
	SessionID      string   `json:"session_id"`
	UserID         string   `json:"user_id"`
	FilePath       string   `json:"file_path,omitempty"`
	PhotoBytes     []byte   `json:"photo_bytes,omitempty"`
	CaptionOrText  string   `json:"caption_or_text,omitempty"`
	DetectedDocIDs []string `json:"detected_doc_ids,omitempty"`
}

// PhotoExtractionResult reports which checklist documents were matched and confirms
// that the uploaded photo has been completely wiped from disk and SQLite.
type PhotoExtractionResult struct {
	PhotoID             string   `json:"photo_id"`
	MatchedDocIDs       []string `json:"matched_doc_ids"`
	WipedFromDisk       bool     `json:"wiped_from_disk"`
	WipedFromSQLite     bool     `json:"wiped_from_sqlite"`
	BytesWiped          int      `json:"bytes_wiped"`
	RemainingPhotoCount int      `json:"remaining_photo_count"`
}

// BudgetDecision reports whether a user may use model-assisted parsing or must fall back
// to the zero-cost deterministic button menu.
type BudgetDecision struct {
	UserID      string       `json:"user_id"`
	Day         string       `json:"day"`
	Mode        string       `json:"mode"` // "normal" or "button_menu"
	Capped      bool         `json:"capped"`
	UsedToday   int          `json:"used_today"`
	DailyCap    int          `json:"daily_cap"`
	MenuMessage string       `json:"menu_message,omitempty"`
	Buttons     []MenuButton `json:"buttons,omitempty"`
}

// MenuButton is a deterministic zero-cost button option offered when the daily cap is hit.
type MenuButton struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// StopResult summarizes the effect of a user sending STOP.
type StopResult struct {
	UserID           string `json:"user_id"`
	OptedOut         bool   `json:"opted_out"`
	DeletedReminders int    `json:"deleted_reminders"`
	Message          string `json:"message"`
}

// PrivacyAudit reports verifiable zero-PII-photo invariants and recent non-PII audit events.
type PrivacyAudit struct {
	StoredPhotosCount    int          `json:"stored_photos_count"`
	ActiveRemindersCount int          `json:"active_reminders_count"`
	OptedOutUsersCount   int          `json:"opted_out_users_count"`
	AuditEntries         []AuditEntry `json:"audit_entries"`
}

// AuditEntry is a single append-only audit row (never stores raw photo bytes).
type AuditEntry struct {
	Seq     int64           `json:"seq"`
	AtMs    int64           `json:"at_ms"`
	UserID  string          `json:"user_id"`
	Action  string          `json:"action"`
	Outcome string          `json:"outcome"`
	Details json.RawMessage `json:"details"`
}

// IsStopCommand reports whether text is an opt-out command in English, Hindi, Kannada, or Malayalam.
func IsStopCommand(text string) bool {
	t := strings.ToLower(strings.TrimSpace(text))
	switch t {
	case "stop", "unsubscribe", "cancel reminders", "stop reminders",
		"रुको", "बंद करो", "बंद",
		"ನಿಲ್ಲಿಸಿ", "ಬೇಡ",
		"നിർത്തുക", "വേണ്ട":
		return true
	default:
		return false
	}
}

func hasWord(haystack, needle string) bool {
	if needle == "" {
		return false
	}
	needleSpaced := strings.ReplaceAll(needle, "_", " ")
	for _, candidate := range []string{needle, needleSpaced} {
		idx := 0
		for {
			pos := strings.Index(haystack[idx:], candidate)
			if pos < 0 {
				break
			}
			start := idx + pos
			end := start + len(candidate)
			leftOK := start == 0 || !isAlphaNum(haystack[start-1])
			rightOK := end == len(haystack) || !isAlphaNum(haystack[end])
			if leftOK && rightOK {
				return true
			}
			idx = start + 1
		}
	}
	return false
}

func isAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func randomID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return prefix + "-" + hex.EncodeToString(b[:])
}

// secureRemoveFile overwrites a file on disk with zeros before removing it, ensuring no
// document photo bytes linger in the workspace or temp directory.
func secureRemoveFile(path string) (int, bool, error) {
	if strings.TrimSpace(path) == "" {
		return 0, false, nil
	}
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, true, nil
		}
		return 0, false, err
	}
	size := int(info.Size())
	if size > 0 {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			zeros := make([]byte, size)
			_, _ = f.WriteAt(zeros, 0)
			_ = f.Sync()
			_ = f.Close()
		}
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return size, false, err
	}
	return size, true, nil
}

// ProcessDocumentPhoto extracts document checklist presence from a temporary photo reference
// and immediately wipes the photo bytes from SQLite and disk before returning.
func (d *Desk) ProcessDocumentPhoto(req PhotoExtractionRequest) (*PhotoExtractionResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	if strings.TrimSpace(req.SessionID) == "" {
		return nil, errors.New("session_id is required")
	}
	sess, err := d.loadSessionLocked(req.SessionID)
	if err != nil {
		return nil, err
	}
	cl, err := d.registry.Get(sess.ChecklistID)
	if err != nil {
		return nil, err
	}

	photoID := randomID("ephemeral")
	nowMs := d.now()
	bytesLen := len(req.PhotoBytes)

	// Stage transiently in SQLite if bytes were passed, then guarantee unconditional wipe via defer.
	if len(req.PhotoBytes) > 0 || strings.TrimSpace(req.FilePath) != "" {
		_, err = d.db.Exec(
			`INSERT INTO ephemeral_photos (id, session_id, file_path, bytes, created_at_ms) VALUES (?, ?, ?, ?, ?)`,
			photoID, sess.ID, req.FilePath, req.PhotoBytes, nowMs,
		)
		if err != nil {
			// Even on DB error, ensure any disk file is wiped.
			_, _, _ = secureRemoveFile(req.FilePath)
			return nil, fmt.Errorf("staging ephemeral photo: %w", err)
		}
	}

	// Unconditional cleanup guarantee: overwrite & delete disk file and delete SQLite row.
	wipedDisk := false
	wipedSQLite := false
	var wipeErr error
	cleanup := func() {
		if req.FilePath != "" {
			diskBytes, ok, err := secureRemoveFile(req.FilePath)
			if diskBytes > bytesLen {
				bytesLen = diskBytes
			}
			wipedDisk = ok
			if err != nil {
				wipeErr = err
			}
		} else {
			wipedDisk = true
		}
		if _, err := d.db.Exec(`DELETE FROM ephemeral_photos WHERE id = ? OR session_id = ?`, photoID, sess.ID); err == nil {
			wipedSQLite = true
		} else if wipeErr == nil {
			wipeErr = err
		}
		// Zero in-memory copy passed in request slice.
		for i := range req.PhotoBytes {
			req.PhotoBytes[i] = 0
		}
	}

	// Extract matched document IDs deterministically against the verified checklist only.
	validDocs := map[string]RequiredDoc{}
	for _, doc := range cl.RequiredDocs {
		validDocs[doc.ID] = doc
	}
	matchedSet := map[string]bool{}
	for _, id := range req.DetectedDocIDs {
		clean := strings.TrimSpace(id)
		if _, ok := validDocs[clean]; ok {
			matchedSet[clean] = true
		}
	}
	captionLower := strings.ToLower(req.CaptionOrText)
	if captionLower != "" {
		for _, doc := range cl.RequiredDocs {
			idLower := strings.ToLower(doc.ID)
			if idLower != "photo" && hasWord(captionLower, idLower) {
				matchedSet[doc.ID] = true
				continue
			}
			if strings.Contains(captionLower, strings.ToLower(doc.Name)) {
				matchedSet[doc.ID] = true
				continue
			}
			for _, locName := range doc.Names {
				ln := strings.ToLower(strings.TrimSpace(locName))
				if ln != "" && strings.Contains(captionLower, ln) {
					matchedSet[doc.ID] = true
					break
				}
			}
		}
	}

	// Execute immediate wipe BEFORE persisting session doc updates or returning.
	cleanup()
	if wipeErr != nil {
		return nil, fmt.Errorf("failed to wipe ephemeral photo: %w", wipeErr)
	}

	var matched []string
	for _, doc := range cl.RequiredDocs {
		if matchedSet[doc.ID] {
			matched = append(matched, doc.ID)
			sess.DocStatus[doc.ID] = true
		}
	}
	sess.UpdatedAtMs = nowMs
	if err := d.saveSessionLocked(sess); err != nil {
		return nil, err
	}

	remaining, err := d.storedPhotoCountLocked()
	if err != nil {
		return nil, err
	}

	userID := req.UserID
	if userID == "" {
		userID = sess.UserID
	}
	_ = d.appendAuditLocked(nowMs, userID, "photo_wiped", "ok", map[string]any{
		"photo_id":              photoID,
		"session_id":            sess.ID,
		"matched_docs":          matched,
		"bytes_wiped":           bytesLen,
		"wiped_from_disk":       wipedDisk,
		"wiped_from_sqlite":     wipedSQLite,
		"remaining_photo_count": remaining,
		"reason":                "auto_wipe_after_extraction",
	})

	return &PhotoExtractionResult{
		PhotoID:             photoID,
		MatchedDocIDs:       matched,
		WipedFromDisk:       wipedDisk,
		WipedFromSQLite:     wipedSQLite,
		BytesWiped:          bytesLen,
		RemainingPhotoCount: remaining,
	}, nil
}

// StoredPhotoCount returns the number of photo rows in SQLite (invariant: always 0 after any call).
func (d *Desk) StoredPhotoCount() (int, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.storedPhotoCountLocked()
}

func (d *Desk) storedPhotoCountLocked() (int, error) {
	var n int
	if err := d.db.QueryRow(`SELECT count(*) FROM ephemeral_photos`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// CheckAndConsumeBudget checks the per-user daily model call cap.
// If under cap, increments model_calls and returns Mode="normal".
// If cap reached, increments button_calls (not model_calls) and returns Mode="button_menu"
// with deterministic menu options for all verified checklists.
func (d *Desk) CheckAndConsumeBudget(userID string, lang string) (*BudgetDecision, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.checkAndConsumeBudgetLocked(userID, lang)
}

func (d *Desk) checkAndConsumeBudgetLocked(userID string, lang string) (*BudgetDecision, error) {
	nowMs := d.now()
	day := d.dayString(nowMs)
	capVal := d.cfg.DailyModelCapPerUser
	if capVal <= 0 {
		capVal = DefaultDailyModelCapPerUser
	}

	var used int
	err := d.db.QueryRow(
		`SELECT model_calls FROM daily_budget_usage WHERE user_id = ? AND day_ymd = ?`,
		userID, day,
	).Scan(&used)
	if err != nil && !strings.Contains(err.Error(), "no rows") {
		return nil, err
	}

	if used >= capVal {
		_, err = d.db.Exec(
			`INSERT INTO daily_budget_usage (user_id, day_ymd, model_calls, button_calls, updated_at_ms)
			 VALUES (?, ?, ?, 1, ?)
			 ON CONFLICT(user_id, day_ymd) DO UPDATE SET button_calls = button_calls + 1, updated_at_ms = excluded.updated_at_ms`,
			userID, day, used, nowMs,
		)
		if err != nil {
			return nil, err
		}
		buttons := d.buildButtonMenu(lang)
		_ = d.appendAuditLocked(nowMs, userID, "budget_cap_reached", "button_menu", map[string]any{
			"day":        day,
			"used_today": used,
			"daily_cap":  capVal,
		})
		return &BudgetDecision{
			UserID:      userID,
			Day:         day,
			Mode:        "button_menu",
			Capped:      true,
			UsedToday:   used,
			DailyCap:    capVal,
			MenuMessage: budgetCapMenuText(lang, capVal),
			Buttons:     buttons,
		}, nil
	}

	nextUsed := used + 1
	_, err = d.db.Exec(
		`INSERT INTO daily_budget_usage (user_id, day_ymd, model_calls, button_calls, updated_at_ms)
		 VALUES (?, ?, 1, 0, ?)
		 ON CONFLICT(user_id, day_ymd) DO UPDATE SET model_calls = model_calls + 1, updated_at_ms = excluded.updated_at_ms`,
		userID, day, nowMs,
	)
	if err != nil {
		return nil, err
	}
	return &BudgetDecision{
		UserID:    userID,
		Day:       day,
		Mode:      "normal",
		Capped:    false,
		UsedToday: nextUsed,
		DailyCap:  capVal,
	}, nil
}

func (d *Desk) buildButtonMenu(lang string) []MenuButton {
	var buttons []MenuButton
	for _, cl := range d.registry.List() {
		buttons = append(buttons, MenuButton{
			ID:    "checklist:" + cl.ID,
			Label: cl.LocalizedTitle(lang),
		})
	}
	buttons = append(buttons, MenuButton{
		ID:    "action:token_status",
		Label: buttonLabelTokenStatus(lang),
	})
	return buttons
}

func buttonLabelTokenStatus(lang string) string {
	switch lang {
	case "hi":
		return "टोकन स्थिति जांचें"
	case "kn":
		return "ಟೋಕನ್ ಸ್ಥಿತಿ ಪರಿಶೀಲಿಸಿ"
	case "ml":
		return "ടോക്കൺ നില പരിശോധിക്കുക"
	default:
		return "Check token status"
	}
}

func budgetCapMenuText(lang string, capVal int) string {
	switch lang {
	case "hi":
		return fmt.Sprintf("आज की %d संदेश सीमा पूरी हो गई है। बिना अतिरिक्त खर्च के जारी रखने के लिए नीचे दिए गए बटन मेनू से चुनें:", capVal)
	case "kn":
		return fmt.Sprintf("ಇಂದಿನ %d ಸಂದೇಶಗಳ ಮಿತಿ ಮುಗಿದಿದೆ. ಮುಂದುವರಿಸಲು ಕೆಳಗಿನ ಬಟನ್ ಮೆನುವಿನಿಂದ ಆಯ್ಕೆಮಾಡಿ:", capVal)
	case "ml":
		return fmt.Sprintf("ഇന്നത്തെ %d സന്ദേശ പരിധി പൂർത്തിയായി. തുടരാൻ താഴെയുള്ള ബട്ടൺ മെനുവിൽ നിന്ന് തിരഞ്ഞെടുക്കുക:", capVal)
	default:
		return fmt.Sprintf("Daily free-text limit (%d) reached for today. Choose a verified checklist from the button menu below:", capVal)
	}
}

// HandleStop records an explicit user opt-out and immediately deletes all active reminders
// for that user from SQLite.
func (d *Desk) HandleStop(userID string) (*StopResult, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.handleStopLocked(userID)
}

func (d *Desk) handleStopLocked(userID string) (*StopResult, error) {
	cleanUser := strings.TrimSpace(userID)
	if cleanUser == "" {
		return nil, errors.New("user_id is required")
	}
	nowMs := d.now()

	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.Exec(
		`INSERT INTO opt_outs (user_id, opted_out_at_ms) VALUES (?, ?)
		 ON CONFLICT(user_id) DO UPDATE SET opted_out_at_ms = excluded.opted_out_at_ms`,
		cleanUser, nowMs,
	); err != nil {
		return nil, err
	}

	res, err := tx.Exec(`DELETE FROM token_reminders WHERE user_id = ? AND status = 'active'`, cleanUser)
	if err != nil {
		return nil, err
	}
	deleted, _ := res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	_ = d.appendAuditLocked(nowMs, cleanUser, "user_stop", "opted_out", map[string]any{
		"deleted_reminders": deleted,
	})

	return &StopResult{
		UserID:           cleanUser,
		OptedOut:         true,
		DeletedReminders: int(deleted),
		Message:          "You have opted out (STOP). All active token reminders have been deleted and no further reminders will be sent.",
	}, nil
}

// IsOptedOut checks whether a user has sent STOP.
func (d *Desk) IsOptedOut(userID string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.isOptedOutLocked(userID)
}

func (d *Desk) isOptedOutLocked(userID string) (bool, error) {
	var count int
	if err := d.db.QueryRow(`SELECT count(*) FROM opt_outs WHERE user_id = ?`, strings.TrimSpace(userID)).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// Audit returns the current privacy & zero-photo-storage audit state.
func (d *Desk) Audit(limit int) (*PrivacyAudit, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if limit <= 0 {
		limit = 50
	}
	photos, err := d.storedPhotoCountLocked()
	if err != nil {
		return nil, err
	}
	var activeReminders int
	if err := d.db.QueryRow(`SELECT count(*) FROM token_reminders WHERE status = 'active'`).Scan(&activeReminders); err != nil {
		return nil, err
	}
	var optedOut int
	if err := d.db.QueryRow(`SELECT count(*) FROM opt_outs`).Scan(&optedOut); err != nil {
		return nil, err
	}
	rows, err := d.db.Query(`SELECT seq, at_ms, user_id, action, outcome, details_json FROM audit_log ORDER BY seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var entries []AuditEntry
	for rows.Next() {
		var e AuditEntry
		var detailsStr string
		if err := rows.Scan(&e.Seq, &e.AtMs, &e.UserID, &e.Action, &e.Outcome, &detailsStr); err != nil {
			return nil, err
		}
		e.Details = json.RawMessage(detailsStr)
		entries = append(entries, e)
	}
	return &PrivacyAudit{
		StoredPhotosCount:    photos,
		ActiveRemindersCount: activeReminders,
		OptedOutUsersCount:   optedOut,
		AuditEntries:         entries,
	}, rows.Err()
}
