package desk

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Config holds runtime configuration for a Desk instance.
type Config struct {
	Name                 string `json:"name"`
	Town                 string `json:"town,omitempty"`
	State                string `json:"state,omitempty"`
	Timezone             string `json:"timezone,omitempty"`
	DailyModelCapPerUser int    `json:"dailyModelCapPerUser,omitempty"`
	Mode                 string `json:"mode,omitempty"` // "fakes" or "live"
}

// Desk is the SQLite-backed Official Letter & Document Checklist Desk engine.
type Desk struct {
	mu       sync.Mutex
	db       *sql.DB
	dbPath   string
	registry *Registry
	cfg      Config
	loc      *time.Location
	nowFn    func() int64
}

// Options configures Open.
type Options struct {
	DataDir  string
	Registry *Registry
	Config   Config
	Now      func() int64
}

// Open opens (or creates) <DataDir>/desk.db in WAL mode and runs schema migrations.
func Open(opts Options) (*Desk, error) {
	if opts.Registry == nil {
		return nil, errors.New("checklist registry is required")
	}
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("data dir is required")
	}
	if err := os.MkdirAll(opts.DataDir, 0o700); err != nil {
		return nil, fmt.Errorf("creating data dir: %w", err)
	}
	dbPath := filepath.Join(opts.DataDir, "desk.db")
	db, err := sql.Open("sqlite", "file:"+dbPath+"?_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode = WAL`).Scan(&mode); err != nil || strings.ToLower(mode) != "wal" {
		_ = db.Close()
		return nil, fmt.Errorf("failed to enable SQLite WAL mode on %s (got %q): %v", dbPath, mode, err)
	}
	for _, pragma := range []string{`PRAGMA synchronous = FULL`, `PRAGMA busy_timeout = 5000`} {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	loc := time.UTC
	if tz := strings.TrimSpace(opts.Config.Timezone); tz != "" {
		if loaded, err := time.LoadLocation(tz); err == nil {
			loc = loaded
		} else if tz == "Asia/Kolkata" {
			loc = time.FixedZone("IST", 5*3600+30*60)
		}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixMilli() }
	}
	cfg := opts.Config
	if cfg.DailyModelCapPerUser <= 0 {
		cfg.DailyModelCapPerUser = DefaultDailyModelCapPerUser
	}
	if cfg.Name == "" {
		cfg.Name = "Jan Suvidha Letter & Checklist Desk"
	}

	d := &Desk{
		db:       db,
		dbPath:   dbPath,
		registry: opts.Registry,
		cfg:      cfg,
		loc:      loc,
		nowFn:    nowFn,
	}
	if err := d.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return d, nil
}

// Close closes the underlying SQLite database.
func (d *Desk) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.db != nil {
		return d.db.Close()
	}
	return nil
}

// DBPath returns the SQLite database file path.
func (d *Desk) DBPath() string { return d.dbPath }

// Registry returns the loaded verified checklist registry.
func (d *Desk) Registry() *Registry { return d.registry }

// SetNow overrides the clock function (for deterministic tests/stand-ins).
func (d *Desk) SetNow(fn func() int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if fn != nil {
		d.nowFn = fn
	}
}

func (d *Desk) now() int64 { return d.nowFn() }

func (d *Desk) dayString(ms int64) string {
	return time.UnixMilli(ms).In(d.loc).Format("2006-01-02")
}

func (d *Desk) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	checklist_id TEXT NOT NULL,
	checklist_version TEXT NOT NULL,
	language TEXT NOT NULL,
	doc_status_json TEXT NOT NULL,
	fields_json TEXT NOT NULL,
	state TEXT NOT NULL,
	created_at_ms INTEGER NOT NULL,
	updated_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS letters (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	user_id TEXT NOT NULL,
	checklist_id TEXT NOT NULL,
	checklist_version TEXT NOT NULL,
	last_verified_date TEXT NOT NULL,
	language TEXT NOT NULL,
	subject_en TEXT NOT NULL,
	text_en TEXT NOT NULL,
	subject_local TEXT NOT NULL,
	text_local TEXT NOT NULL,
	html_printable TEXT NOT NULL,
	disclaimer TEXT NOT NULL,
	created_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS token_reminders (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	session_id TEXT NOT NULL,
	checklist_id TEXT NOT NULL,
	applicant_name TEXT NOT NULL,
	office TEXT NOT NULL,
	token_number TEXT NOT NULL,
	submitted_date TEXT NOT NULL,
	due_date TEXT NOT NULL,
	expected_due_ms INTEGER NOT NULL,
	language TEXT NOT NULL,
	status TEXT NOT NULL,
	reminder_sent_at_ms INTEGER,
	created_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS ephemeral_photos (
	id TEXT PRIMARY KEY,
	session_id TEXT NOT NULL,
	file_path TEXT NOT NULL,
	bytes BLOB,
	created_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS daily_budget_usage (
	user_id TEXT NOT NULL,
	day_ymd TEXT NOT NULL,
	model_calls INTEGER NOT NULL DEFAULT 0,
	button_calls INTEGER NOT NULL DEFAULT 0,
	updated_at_ms INTEGER NOT NULL,
	PRIMARY KEY (user_id, day_ymd)
);

CREATE TABLE IF NOT EXISTS opt_outs (
	user_id TEXT PRIMARY KEY,
	opted_out_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_log (
	seq INTEGER PRIMARY KEY AUTOINCREMENT,
	at_ms INTEGER NOT NULL,
	user_id TEXT NOT NULL,
	action TEXT NOT NULL,
	outcome TEXT NOT NULL,
	details_json TEXT NOT NULL
);
`
	_, err := d.db.Exec(schema)
	return err
}

func (d *Desk) appendAuditLocked(atMs int64, userID, action, outcome string, details map[string]any) error {
	raw, _ := json.Marshal(details)
	_, err := d.db.Exec(
		`INSERT INTO audit_log (at_ms, user_id, action, outcome, details_json) VALUES (?, ?, ?, ?, ?)`,
		atMs, userID, action, outcome, string(raw),
	)
	return err
}

// Session tracks one user's pre-visit document check and letter drafting state.
type Session struct {
	ID               string            `json:"id"`
	UserID           string            `json:"user_id"`
	ChecklistID      string            `json:"checklist_id"`
	ChecklistVersion string            `json:"checklist_version"`
	Language         string            `json:"language"`
	DocStatus        map[string]bool   `json:"doc_status"`
	Fields           map[string]string `json:"fields"`
	State            string            `json:"state"`
	CreatedAtMs      int64             `json:"created_at_ms"`
	UpdatedAtMs      int64             `json:"updated_at_ms"`
}

// StartSessionRequest initiates a pre-visit checklist session.
type StartSessionRequest struct {
	UserID   string `json:"user_id"`
	Scheme   string `json:"scheme"` // checklist ID or user query
	Language string `json:"language,omitempty"`
}

// PreVisitReport reports exact present and missing documents BEFORE the user travels to the office.
type PreVisitReport struct {
	SessionID            string        `json:"session_id"`
	ChecklistID          string        `json:"checklist_id"`
	ChecklistVersion     string        `json:"checklist_version"`
	ChecklistSHA256      string        `json:"checklist_sha256"`
	Title                string        `json:"title"`
	State                string        `json:"state"`
	Office               string        `json:"office"`
	SourceURL            string        `json:"source_url"`
	LastVerifiedDate     string        `json:"last_verified_date"`
	Language             string        `json:"language"`
	PresentDocs          []RequiredDoc `json:"present_docs"`
	MissingMandatoryDocs []RequiredDoc `json:"missing_mandatory_docs"`
	MissingOptionalDocs  []RequiredDoc `json:"missing_optional_docs"`
	ReadyToVisit         bool          `json:"ready_to_visit"`
	Advice               string        `json:"advice"`
	Disclaimer           string        `json:"disclaimer"`
	DisclaimerLocal      string        `json:"disclaimer_local,omitempty"`
}

// LetterRequest requests a formal letter draft from a session.
type LetterRequest struct {
	SessionID       string            `json:"session_id"`
	Language        string            `json:"language,omitempty"`
	Fields          map[string]string `json:"fields"`
	AllowIncomplete bool              `json:"allow_incomplete,omitempty"`
}

// LetterDraft is a rendered formal letter in English, optional local language, and printable A4 HTML.
type LetterDraft struct {
	ID                   string        `json:"id"`
	SessionID            string        `json:"session_id"`
	ChecklistID          string        `json:"checklist_id"`
	ChecklistVersion     string        `json:"checklist_version"`
	SourceURL            string        `json:"source_url"`
	LastVerifiedDate     string        `json:"last_verified_date"`
	Language             string        `json:"language"`
	ReadyToVisit         bool          `json:"ready_to_visit"`
	MissingMandatoryDocs []RequiredDoc `json:"missing_mandatory_docs"`
	Warning              string        `json:"warning,omitempty"`
	SubjectEN            string        `json:"subject_en"`
	TextEN               string        `json:"text_en"`
	SubjectLocal         string        `json:"subject_local,omitempty"`
	TextLocal            string        `json:"text_local,omitempty"`
	HTMLPrintable        string        `json:"html_printable"`
	Disclaimer           string        `json:"disclaimer"`
	DisclaimerLocal      string        `json:"disclaimer_local,omitempty"`
	AutoSubmitted        bool          `json:"auto_submitted"` // always false
	CreatedAtMs          int64         `json:"created_at_ms"`
}

// RegisterTokenRequest stores an office acknowledgement/token number and expected resolution date.
type RegisterTokenRequest struct {
	UserID        string `json:"user_id"`
	SessionID     string `json:"session_id,omitempty"`
	ChecklistID   string `json:"checklist_id"`
	ApplicantName string `json:"applicant_name"`
	Office        string `json:"office,omitempty"`
	TokenNumber   string `json:"token_number"`
	SubmittedDate string `json:"submitted_date,omitempty"` // YYYY-MM-DD
	DueDate       string `json:"due_date"`                 // YYYY-MM-DD
	Language      string `json:"language,omitempty"`
}

// TokenReminder represents a tracked office acknowledgement token.
type TokenReminder struct {
	ID               string `json:"id"`
	UserID           string `json:"user_id"`
	SessionID        string `json:"session_id"`
	ChecklistID      string `json:"checklist_id"`
	ApplicantName    string `json:"applicant_name"`
	Office           string `json:"office"`
	TokenNumber      string `json:"token_number"`
	SubmittedDate    string `json:"submitted_date"`
	DueDate          string `json:"due_date"`
	ExpectedDueMs    int64  `json:"expected_due_ms"`
	Language         string `json:"language"`
	Status           string `json:"status"` // active, sent, completed, cancelled
	ReminderSentAtMs *int64 `json:"reminder_sent_at_ms,omitempty"`
	CreatedAtMs      int64  `json:"created_at_ms"`
}

// ReminderDispatch is emitted at most once when a tracked token reaches or passes its due date.
type ReminderDispatch struct {
	Reminder         TokenReminder `json:"reminder"`
	Message          string        `json:"message"`
	EscalationTextEN string        `json:"escalation_text_en"`
	EscalationHTML   string        `json:"escalation_html"`
	Disclaimer       string        `json:"disclaimer"`
	AutoSubmitted    bool          `json:"auto_submitted"` // always false
}

// MessageRequest models an incoming citizen message (WhatsApp/chat/CLI).
type MessageRequest struct {
	UserID   string `json:"user_id"`
	Text     string `json:"text"`
	Language string `json:"language,omitempty"`
}

// MessageResponse is the desk's structured reply to an incoming citizen message.
type MessageResponse struct {
	Kind           string          `json:"kind"` // "stop", "button_menu", "unknown_scheme", "checklist_started"
	Mode           string          `json:"mode"` // "normal" or "button_menu"
	Reply          string          `json:"reply"`
	Buttons        []MenuButton    `json:"buttons,omitempty"`
	Report         *PreVisitReport `json:"report,omitempty"`
	Stop           *StopResult     `json:"stop,omitempty"`
	Budget         *BudgetDecision `json:"budget,omitempty"`
	AvailableIDs   []string        `json:"available_ids,omitempty"`
	Disclaimer     string          `json:"disclaimer"`
	AutoSubmitted  bool            `json:"auto_submitted"`
}

// ErrMissingMandatoryDocs is returned if a caller tries to draft a letter while mandatory
// documents are missing and allow_incomplete is false.
var ErrMissingMandatoryDocs = errors.New("mandatory documents missing before visit")

// ErrUserOptedOut is returned when attempting to schedule reminders for a user who sent STOP.
var ErrUserOptedOut = errors.New("user has opted out via STOP")

func normalizeLanguage(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch l {
	case "hi", "kn", "ml", "en":
		return l
	default:
		return "en"
	}
}

// StartSession resolves a verified checklist (refusing unknown schemes cleanly) and opens a session.
func (d *Desk) StartSession(req StartSessionRequest) (*PreVisitReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		return nil, errors.New("user_id is required")
	}
	lang := normalizeLanguage(req.Language)
	nowMs := d.now()

	cl, err := d.registry.Resolve(req.Scheme)
	if err != nil {
		_ = d.appendAuditLocked(nowMs, userID, "scheme_refused", "unknown_scheme", map[string]any{
			"query":     req.Scheme,
			"available": d.registry.IDs(),
		})
		return nil, err
	}

	docStatus := make(map[string]bool, len(cl.RequiredDocs))
	for _, doc := range cl.RequiredDocs {
		docStatus[doc.ID] = false
	}

	sess := &Session{
		ID:               randomID("sess"),
		UserID:           userID,
		ChecklistID:      cl.ID,
		ChecklistVersion: cl.Version,
		Language:         lang,
		DocStatus:        docStatus,
		Fields:           map[string]string{},
		State:            "checking_docs",
		CreatedAtMs:      nowMs,
		UpdatedAtMs:      nowMs,
	}
	if err := d.saveSessionLocked(sess); err != nil {
		return nil, err
	}
	_ = d.appendAuditLocked(nowMs, userID, "session_started", "ok", map[string]any{
		"session_id":         sess.ID,
		"checklist_id":       cl.ID,
		"checklist_version":  cl.Version,
		"last_verified_date": cl.LastVerifiedDate,
	})
	return buildPreVisitReport(sess, cl), nil
}

// UpdateDocs records which checklist documents the user currently has and returns the updated
// pre-visit report highlighting exact missing mandatory items BEFORE travel.
func (d *Desk) UpdateDocs(sessionID string, haveDocs []string, explicitStatus map[string]bool) (*PreVisitReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	sess, err := d.loadSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	cl, err := d.registry.Get(sess.ChecklistID)
	if err != nil {
		return nil, err
	}
	valid := map[string]bool{}
	for _, doc := range cl.RequiredDocs {
		valid[doc.ID] = true
	}
	for _, id := range haveDocs {
		clean := strings.TrimSpace(id)
		if valid[clean] {
			sess.DocStatus[clean] = true
		}
	}
	for id, present := range explicitStatus {
		clean := strings.TrimSpace(id)
		if valid[clean] {
			sess.DocStatus[clean] = present
		}
	}
	sess.UpdatedAtMs = d.now()
	if err := d.saveSessionLocked(sess); err != nil {
		return nil, err
	}
	return buildPreVisitReport(sess, cl), nil
}

// GetPreVisitReport returns the current pre-visit checklist report for an existing session.
func (d *Desk) GetPreVisitReport(sessionID string) (*PreVisitReport, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	sess, err := d.loadSessionLocked(sessionID)
	if err != nil {
		return nil, err
	}
	cl, err := d.registry.Get(sess.ChecklistID)
	if err != nil {
		return nil, err
	}
	return buildPreVisitReport(sess, cl), nil
}

func buildPreVisitReport(sess *Session, cl *Checklist) *PreVisitReport {
	var present, missingMandatory, missingOptional []RequiredDoc
	for _, doc := range cl.RequiredDocs {
		if sess.DocStatus[doc.ID] {
			present = append(present, doc)
		} else if doc.Mandatory {
			missingMandatory = append(missingMandatory, doc)
		} else {
			missingOptional = append(missingOptional, doc)
		}
	}
	ready := len(missingMandatory) == 0
	var advice string
	if ready {
		advice = fmt.Sprintf(
			"All %d required documents are ready for %s (%s). Checklist last verified on %s. You may draft your letter and visit the office.",
			len(present), cl.Office, cl.State, cl.LastVerifiedDate,
		)
	} else {
		names := make([]string, len(missingMandatory))
		for i, doc := range missingMandatory {
			names[i] = doc.LocalizedName(sess.Language)
		}
		advice = fmt.Sprintf(
			"Do not travel yet — missing %d required document(s): %s. Arrange these before visiting %s (checklist last verified %s).",
			len(missingMandatory), strings.Join(names, ", "), cl.Office, cl.LastVerifiedDate,
		)
	}
	localDisc := ""
	if sess.Language != "en" {
		localDisc = DisclaimersByLang[sess.Language]
	}
	return &PreVisitReport{
		SessionID:            sess.ID,
		ChecklistID:          cl.ID,
		ChecklistVersion:     cl.Version,
		ChecklistSHA256:      cl.SHA256,
		Title:                cl.LocalizedTitle(sess.Language),
		State:                cl.State,
		Office:               cl.LocalizedOffice(sess.Language),
		SourceURL:            cl.SourceURL,
		LastVerifiedDate:     cl.LastVerifiedDate,
		Language:             sess.Language,
		PresentDocs:          present,
		MissingMandatoryDocs: missingMandatory,
		MissingOptionalDocs:  missingOptional,
		ReadyToVisit:         ready,
		Advice:               advice,
		Disclaimer:           DisclaimerEN,
		DisclaimerLocal:      localDisc,
	}
}

// RenderLetter generates a clean formal letter in English + local language (plain text and
// printable A4 HTML), preserving all user-supplied names, account numbers, and references verbatim.
// If mandatory documents are missing and AllowIncomplete is false, it flags the missing items and
// returns ErrMissingMandatoryDocs alongside the draft warning details.
func (d *Desk) RenderLetter(req LetterRequest) (*LetterDraft, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	sess, err := d.loadSessionLocked(req.SessionID)
	if err != nil {
		return nil, err
	}
	cl, err := d.registry.Get(sess.ChecklistID)
	if err != nil {
		return nil, err
	}
	lang := sess.Language
	if strings.TrimSpace(req.Language) != "" {
		lang = normalizeLanguage(req.Language)
		sess.Language = lang
	}

	// Merge user fields verbatim — never trim internal whitespace, change case, or normalize account numbers.
	for k, v := range req.Fields {
		sess.Fields[k] = v
	}

	report := buildPreVisitReport(sess, cl)
	if !report.ReadyToVisit && !req.AllowIncomplete {
		missingNames := make([]string, len(report.MissingMandatoryDocs))
		for i, doc := range report.MissingMandatoryDocs {
			missingNames[i] = doc.Name
		}
		return &LetterDraft{
			SessionID:            sess.ID,
			ChecklistID:          cl.ID,
			ChecklistVersion:     cl.Version,
			SourceURL:            cl.SourceURL,
			LastVerifiedDate:     cl.LastVerifiedDate,
			Language:             lang,
			ReadyToVisit:         false,
			MissingMandatoryDocs: report.MissingMandatoryDocs,
			Warning:              fmt.Sprintf("Cannot finalize visit packet yet: missing required document(s) before travel: %s", strings.Join(missingNames, ", ")),
			Disclaimer:           DisclaimerEN,
			DisclaimerLocal:      report.DisclaimerLocal,
			AutoSubmitted:        false,
		}, fmt.Errorf("%w: %s", ErrMissingMandatoryDocs, strings.Join(missingNames, ", "))
	}

	nowMs := d.now()
	dateStr := d.dayString(nowMs)

	// Build placeholder map with exact verbatim user values.
	valuesEN := buildFieldValues(cl, sess, report, "en", dateStr)
	subjectEN := substituteExact(cl.LetterTemplate.Subject["en"], valuesEN)
	salutationEN := substituteExact(fallbackMap(cl.LetterTemplate.Salutation, "en", "Respected Sir/Madam,"), valuesEN)
	bodyEN := substituteExact(cl.LetterTemplate.Body["en"], valuesEN)
	closingEN := substituteExact(fallbackMap(cl.LetterTemplate.Closing, "en", "Yours faithfully,"), valuesEN)

	textEN := formatPlainLetter(cl.Office, dateStr, subjectEN, salutationEN, bodyEN, closingEN, sess.Fields["applicant_name"], cl.SourceURL, cl.LastVerifiedDate, DisclaimerEN)

	subjectLocal := ""
	textLocal := ""
	localDisclaimer := ""
	if lang != "en" {
		localDisclaimer = DisclaimersByLang[lang]
		valuesLoc := buildFieldValues(cl, sess, report, lang, dateStr)
		subjTmpl := fallbackMap(cl.LetterTemplate.Subject, lang, cl.LetterTemplate.Subject["en"])
		salTmpl := fallbackMap(cl.LetterTemplate.Salutation, lang, fallbackMap(cl.LetterTemplate.Salutation, "en", "Respected Sir/Madam,"))
		bodyTmpl := fallbackMap(cl.LetterTemplate.Body, lang, cl.LetterTemplate.Body["en"])
		closeTmpl := fallbackMap(cl.LetterTemplate.Closing, lang, fallbackMap(cl.LetterTemplate.Closing, "en", "Yours faithfully,"))

		subjectLocal = substituteExact(subjTmpl, valuesLoc)
		salLoc := substituteExact(salTmpl, valuesLoc)
		bodyLoc := substituteExact(bodyTmpl, valuesLoc)
		closeLoc := substituteExact(closeTmpl, valuesLoc)
		textLocal = formatPlainLetter(cl.LocalizedOffice(lang), dateStr, subjectLocal, salLoc, bodyLoc, closeLoc, sess.Fields["applicant_name"], cl.SourceURL, cl.LastVerifiedDate, localDisclaimer+"\n"+DisclaimerEN)
	}

	htmlDoc := renderPrintableHTML(cl, report, dateStr, subjectEN, textEN, subjectLocal, textLocal, lang)

	letterID := randomID("ltr")
	sess.State = "letter_drafted"
	sess.UpdatedAtMs = nowMs
	if err := d.saveSessionLocked(sess); err != nil {
		return nil, err
	}

	_, err = d.db.Exec(
		`INSERT INTO letters (id, session_id, user_id, checklist_id, checklist_version, last_verified_date, language, subject_en, text_en, subject_local, text_local, html_printable, disclaimer, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		letterID, sess.ID, sess.UserID, cl.ID, cl.Version, cl.LastVerifiedDate, lang,
		subjectEN, textEN, subjectLocal, textLocal, htmlDoc, DisclaimerEN, nowMs,
	)
	if err != nil {
		return nil, err
	}

	warning := ""
	if !report.ReadyToVisit {
		missingNames := make([]string, len(report.MissingMandatoryDocs))
		for i, doc := range report.MissingMandatoryDocs {
			missingNames[i] = doc.Name
		}
		warning = fmt.Sprintf("Draft generated with incomplete documents — still missing: %s", strings.Join(missingNames, ", "))
	}

	_ = d.appendAuditLocked(nowMs, sess.UserID, "letter_drafted", "ok", map[string]any{
		"letter_id":          letterID,
		"session_id":         sess.ID,
		"checklist_id":       cl.ID,
		"last_verified_date": cl.LastVerifiedDate,
		"language":           lang,
		"auto_submitted":     false,
	})

	return &LetterDraft{
		ID:                   letterID,
		SessionID:            sess.ID,
		ChecklistID:          cl.ID,
		ChecklistVersion:     cl.Version,
		SourceURL:            cl.SourceURL,
		LastVerifiedDate:     cl.LastVerifiedDate,
		Language:             lang,
		ReadyToVisit:         report.ReadyToVisit,
		MissingMandatoryDocs: report.MissingMandatoryDocs,
		Warning:              warning,
		SubjectEN:            subjectEN,
		TextEN:               textEN,
		SubjectLocal:         subjectLocal,
		TextLocal:            textLocal,
		HTMLPrintable:        htmlDoc,
		Disclaimer:           DisclaimerEN,
		DisclaimerLocal:      localDisclaimer,
		AutoSubmitted:        false,
		CreatedAtMs:          nowMs,
	}, nil
}

func buildFieldValues(cl *Checklist, sess *Session, report *PreVisitReport, lang, dateStr string) map[string]string {
	vals := map[string]string{
		"office":             cl.LocalizedOffice(lang),
		"state":              cl.State,
		"date":               dateStr,
		"last_verified_date": cl.LastVerifiedDate,
		"source_url":         cl.SourceURL,
	}
	var enclosed []string
	for _, doc := range report.PresentDocs {
		enclosed = append(enclosed, "- "+doc.LocalizedName(lang))
	}
	if len(enclosed) == 0 {
		for _, doc := range cl.RequiredDocs {
			enclosed = append(enclosed, "- "+doc.LocalizedName(lang))
		}
	}
	vals["enclosed_docs"] = strings.Join(enclosed, "\n")

	// Copy user-supplied fields VERBATIM.
	for k, v := range sess.Fields {
		vals[k] = v
	}
	return vals
}

func substituteExact(tmpl string, values map[string]string) string {
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := tmpl
	for _, k := range keys {
		out = strings.ReplaceAll(out, "{{"+k+"}}", values[k])
	}
	return out
}

func fallbackMap(m map[string]string, lang, def string) string {
	if m != nil {
		if v := strings.TrimSpace(m[lang]); v != "" {
			return v
		}
		if v := strings.TrimSpace(m["en"]); v != "" {
			return v
		}
	}
	return def
}

func formatPlainLetter(office, dateStr, subject, salutation, body, closing, applicantName, sourceURL, lastVerifiedDate, disclaimer string) string {
	var b strings.Builder
	b.WriteString("To,\n")
	b.WriteString(office + "\n")
	b.WriteString("Date: " + dateStr + "\n\n")
	b.WriteString("Subject: " + subject + "\n\n")
	b.WriteString(salutation + "\n\n")
	b.WriteString(body + "\n\n")
	b.WriteString(closing + "\n")
	if applicantName != "" {
		b.WriteString(applicantName + "\n")
	}
	b.WriteString("\n---\n")
	b.WriteString("Checklist source: " + sourceURL + " (last verified: " + lastVerifiedDate + ")\n")
	b.WriteString("NOTE: " + disclaimer + "\n")
	return b.String()
}

func renderPrintableHTML(cl *Checklist, report *PreVisitReport, dateStr, subjectEN, textEN, subjectLocal, textLocal, lang string) string {
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n")
	b.WriteString("<title>" + html.EscapeString(subjectEN) + "</title>\n")
	b.WriteString("<style>\n")
	b.WriteString("@page { size: A4; margin: 18mm; }\n")
	b.WriteString("body { font-family: system-ui, -apple-system, 'Noto Sans', 'Noto Sans Devanagari', 'Noto Sans Kannada', 'Noto Sans Malayalam', sans-serif; color: #111; line-height: 1.55; max-width: 780px; margin: 0 auto; padding: 16px; }\n")
	b.WriteString(".disclaimer { border: 1.5px solid #444; background: #f7f7f2; padding: 10px 14px; font-size: 0.92rem; margin-bottom: 18px; }\n")
	b.WriteString(".meta { font-size: 0.86rem; color: #444; margin-bottom: 14px; }\n")
	b.WriteString(".letter-block { border: 1px solid #ccc; padding: 18px; margin-bottom: 18px; white-space: pre-wrap; font-family: inherit; }\n")
	b.WriteString("h1, h2 { font-size: 1.1rem; margin: 0 0 8px 0; }\n")
	b.WriteString(".checklist { font-size: 0.92rem; border-top: 1px solid #ddd; padding-top: 10px; }\n")
	b.WriteString("</style>\n</head>\n<body>\n")
	b.WriteString("<div class=\"disclaimer\"><strong>Important:</strong> " + html.EscapeString(DisclaimerEN))
	if lang != "en" && DisclaimersByLang[lang] != "" {
		b.WriteString("<br>" + html.EscapeString(DisclaimersByLang[lang]))
	}
	b.WriteString("</div>\n")
	b.WriteString("<div class=\"meta\">Checklist: <strong>" + html.EscapeString(cl.Title) + "</strong> (v" + html.EscapeString(cl.Version) + ") &middot; State: " + html.EscapeString(cl.State) + " &middot; Last verified: <strong>" + html.EscapeString(cl.LastVerifiedDate) + "</strong> &middot; Source: " + html.EscapeString(cl.SourceURL) + " &middot; Prepared: " + html.EscapeString(dateStr) + "</div>\n")
	b.WriteString("<h1>Formal Application (English)</h1>\n")
	b.WriteString("<div class=\"letter-block\">" + html.EscapeString(textEN) + "</div>\n")
	if textLocal != "" {
		b.WriteString("<h2>Local Language Copy (" + html.EscapeString(strings.ToUpper(lang)) + " — " + html.EscapeString(subjectLocal) + ")</h2>\n")
		b.WriteString("<div class=\"letter-block\">" + html.EscapeString(textLocal) + "</div>\n")
	}
	b.WriteString("<div class=\"checklist\"><h2>Document Checklist Before Visit</h2><ul>\n")
	for _, doc := range report.PresentDocs {
		b.WriteString("<li>[READY] " + html.EscapeString(doc.Name) + "</li>\n")
	}
	for _, doc := range report.MissingMandatoryDocs {
		b.WriteString("<li>[MISSING - REQUIRED] " + html.EscapeString(doc.Name) + "</li>\n")
	}
	for _, doc := range report.MissingOptionalDocs {
		b.WriteString("<li>[OPTIONAL] " + html.EscapeString(doc.Name) + "</li>\n")
	}
	b.WriteString("</ul></div>\n")
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

// RegisterToken records an office acknowledgement/token number and expected due date.
// Refuses if the user has already opted out via STOP.
func (d *Desk) RegisterToken(req RegisterTokenRequest) (*TokenReminder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		return nil, errors.New("user_id is required")
	}
	optedOut, err := d.isOptedOutLocked(userID)
	if err != nil {
		return nil, err
	}
	if optedOut {
		return nil, ErrUserOptedOut
	}
	if strings.TrimSpace(req.TokenNumber) == "" {
		return nil, errors.New("token_number is required")
	}
	dueTime, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(req.DueDate), d.loc)
	if err != nil {
		return nil, fmt.Errorf("due_date must be YYYY-MM-DD: %w", err)
	}
	// Due reminder triggers from 09:00 local time on the expected due date.
	expectedDueMs := dueTime.Add(9 * time.Hour).UnixMilli()

	office := req.Office
	if strings.TrimSpace(office) == "" && req.ChecklistID != "" {
		if cl, err := d.registry.Get(req.ChecklistID); err == nil {
			office = cl.Office
		}
	}
	if strings.TrimSpace(office) == "" {
		office = "Issuing Office"
	}

	nowMs := d.now()
	submitted := strings.TrimSpace(req.SubmittedDate)
	if submitted == "" {
		submitted = d.dayString(nowMs)
	}
	lang := normalizeLanguage(req.Language)

	rem := &TokenReminder{
		ID:            randomID("tok"),
		UserID:        userID,
		SessionID:     strings.TrimSpace(req.SessionID),
		ChecklistID:   strings.TrimSpace(req.ChecklistID),
		ApplicantName: req.ApplicantName, // verbatim
		Office:        office,
		TokenNumber:   req.TokenNumber, // verbatim
		SubmittedDate: submitted,
		DueDate:       strings.TrimSpace(req.DueDate),
		ExpectedDueMs: expectedDueMs,
		Language:      lang,
		Status:        "active",
		CreatedAtMs:   nowMs,
	}

	_, err = d.db.Exec(
		`INSERT INTO token_reminders (id, user_id, session_id, checklist_id, applicant_name, office, token_number, submitted_date, due_date, expected_due_ms, language, status, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rem.ID, rem.UserID, rem.SessionID, rem.ChecklistID, rem.ApplicantName, rem.Office,
		rem.TokenNumber, rem.SubmittedDate, rem.DueDate, rem.ExpectedDueMs, rem.Language, rem.Status, rem.CreatedAtMs,
	)
	if err != nil {
		return nil, err
	}
	_ = d.appendAuditLocked(nowMs, userID, "token_registered", "active", map[string]any{
		"reminder_id":  rem.ID,
		"token_number": rem.TokenNumber,
		"due_date":     rem.DueDate,
	})
	return rem, nil
}

// ProcessDueReminders finds active reminders due at or before nowMs for non-opted-out users,
// atomically marks them 'sent' in SQLite so each token fires AT MOST ONCE (even across restarts),
// and drafts a polite status/escalation letter for each overdue token.
func (d *Desk) ProcessDueReminders(nowMs int64) ([]ReminderDispatch, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if nowMs <= 0 {
		nowMs = d.now()
	}

	tx, err := d.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(`
		SELECT r.id, r.user_id, r.session_id, r.checklist_id, r.applicant_name, r.office,
		       r.token_number, r.submitted_date, r.due_date, r.expected_due_ms, r.language, r.status, r.created_at_ms
		FROM token_reminders r
		WHERE r.status = 'active'
		  AND r.expected_due_ms <= ?
		  AND NOT EXISTS (SELECT 1 FROM opt_outs o WHERE o.user_id = r.user_id)
		ORDER BY r.expected_due_ms ASC, r.id ASC
	`, nowMs)
	if err != nil {
		return nil, err
	}
	var due []TokenReminder
	for rows.Next() {
		var r TokenReminder
		if err := rows.Scan(
			&r.ID, &r.UserID, &r.SessionID, &r.ChecklistID, &r.ApplicantName, &r.Office,
			&r.TokenNumber, &r.SubmittedDate, &r.DueDate, &r.ExpectedDueMs, &r.Language, &r.Status, &r.CreatedAtMs,
		); err != nil {
			rows.Close()
			return nil, err
		}
		due = append(due, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var dispatches []ReminderDispatch
	todayStr := d.dayString(nowMs)
	for i := range due {
		r := &due[i]
		res, err := tx.Exec(
			`UPDATE token_reminders SET status = 'sent', reminder_sent_at_ms = ? WHERE id = ? AND status = 'active'`,
			nowMs, r.ID,
		)
		if err != nil {
			return nil, err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			continue
		}
		r.Status = "sent"
		sentAt := nowMs
		r.ReminderSentAtMs = &sentAt

		escText, escHTML := d.draftEscalationLetterLocked(r, todayStr)
		msg := fmt.Sprintf(
			"Follow-up reminder (1 of 1): Your application token %s at %s had expected due date %s. A polite status/escalation letter draft is ready below. (%s)",
			r.TokenNumber, r.Office, r.DueDate, DisclaimerEN,
		)
		dispatches = append(dispatches, ReminderDispatch{
			Reminder:         *r,
			Message:          msg,
			EscalationTextEN: escText,
			EscalationHTML:   escHTML,
			Disclaimer:       DisclaimerEN,
			AutoSubmitted:    false,
		})
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}

	for _, disp := range dispatches {
		_ = d.appendAuditLocked(nowMs, disp.Reminder.UserID, "token_reminder_sent", "sent", map[string]any{
			"reminder_id":    disp.Reminder.ID,
			"token_number":   disp.Reminder.TokenNumber,
			"due_date":       disp.Reminder.DueDate,
			"auto_submitted": false,
		})
	}
	return dispatches, nil
}

func (d *Desk) draftEscalationLetterLocked(r *TokenReminder, todayStr string) (string, string) {
	subject := fmt.Sprintf("Polite Status Inquiry / Follow-up on Acknowledgement Token %s", r.TokenNumber)
	body := fmt.Sprintf(
		"I submitted my application at %s on %s and received acknowledgement/token number %s.\n\n"+
			"The expected resolution date noted on the acknowledgement was %s. As the due date has passed, I kindly request an update on the current status of my application or guidance on any pending step needed from my side.\n\n"+
			"Applicant Name: %s\nAcknowledgement / Token Number: %s\nSubmission Date: %s\nExpected Due Date: %s",
		r.Office, r.SubmittedDate, r.TokenNumber, r.DueDate, r.ApplicantName, r.TokenNumber, r.SubmittedDate, r.DueDate,
	)

	sourceURL := "verified-local-desk"
	lastVerified := todayStr
	if r.ChecklistID != "" {
		if cl, err := d.registry.Get(r.ChecklistID); err == nil {
			sourceURL = cl.SourceURL
			lastVerified = cl.LastVerifiedDate
			vals := map[string]string{
				"applicant_name": r.ApplicantName,
				"office":         r.Office,
				"token_number":   r.TokenNumber,
				"submitted_date": r.SubmittedDate,
				"due_date":       r.DueDate,
				"date":           todayStr,
			}
			if s := strings.TrimSpace(cl.LetterTemplate.EscalationSubject["en"]); s != "" {
				subject = substituteExact(s, vals)
			}
			if b := strings.TrimSpace(cl.LetterTemplate.EscalationBody["en"]); b != "" {
				body = substituteExact(b, vals)
			}
		}
	}

	plain := formatPlainLetter(r.Office, todayStr, subject, "Respected Sir/Madam,", body, "Yours faithfully,", r.ApplicantName, sourceURL, lastVerified, DisclaimerEN)
	htmlOut := "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><title>" +
		html.EscapeString(subject) +
		"</title><style>body{font-family:system-ui,sans-serif;max-width:780px;margin:0 auto;padding:16px;line-height:1.55}.disclaimer{border:1.5px solid #444;background:#f7f7f2;padding:10px 14px;margin-bottom:16px}.letter{border:1px solid #ccc;padding:18px;white-space:pre-wrap}</style></head><body>" +
		"<div class=\"disclaimer\"><strong>Important:</strong> " + html.EscapeString(DisclaimerEN) + "</div>" +
		"<div class=\"letter\">" + html.EscapeString(plain) + "</div></body></html>\n"
	return plain, htmlOut
}

// ActiveReminders lists all currently active reminders (optionally filtered by userID).
func (d *Desk) ActiveReminders(userID string) ([]TokenReminder, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(userID) != "" {
		rows, err = d.db.Query(
			`SELECT id, user_id, session_id, checklist_id, applicant_name, office, token_number, submitted_date, due_date, expected_due_ms, language, status, created_at_ms
			 FROM token_reminders WHERE user_id = ? AND status = 'active' ORDER BY expected_due_ms ASC`,
			strings.TrimSpace(userID),
		)
	} else {
		rows, err = d.db.Query(
			`SELECT id, user_id, session_id, checklist_id, applicant_name, office, token_number, submitted_date, due_date, expected_due_ms, language, status, created_at_ms
			 FROM token_reminders WHERE status = 'active' ORDER BY expected_due_ms ASC`,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []TokenReminder
	for rows.Next() {
		var r TokenReminder
		if err := rows.Scan(
			&r.ID, &r.UserID, &r.SessionID, &r.ChecklistID, &r.ApplicantName, &r.Office,
			&r.TokenNumber, &r.SubmittedDate, &r.DueDate, &r.ExpectedDueMs, &r.Language, &r.Status, &r.CreatedAtMs,
		); err != nil {
			return nil, err
		}
		list = append(list, r)
	}
	return list, rows.Err()
}

// HandleMessage processes an incoming chat/WhatsApp message:
// 1. STOP immediately opts out the user and deletes active reminders.
// 2. Checks per-user daily budget cap; if reached, falls back gracefully to deterministic button menu.
// 3. Resolves verified checklist or cleanly refuses unknown/unverified schemes.
func (d *Desk) HandleMessage(req MessageRequest) (*MessageResponse, error) {
	userID := strings.TrimSpace(req.UserID)
	if userID == "" {
		return nil, errors.New("user_id is required")
	}
	lang := normalizeLanguage(req.Language)

	// 1. STOP always works immediately, regardless of budget cap.
	if IsStopCommand(req.Text) {
		stopRes, err := d.HandleStop(userID)
		if err != nil {
			return nil, err
		}
		return &MessageResponse{
			Kind:          "stop",
			Mode:          "normal",
			Reply:         stopRes.Message,
			Stop:          stopRes,
			Disclaimer:    DisclaimerEN,
			AutoSubmitted: false,
		}, nil
	}

	// Button-menu taps ("checklist:<id>") bypass model budget completely!
	trimmed := strings.TrimSpace(req.Text)
	if strings.HasPrefix(trimmed, "checklist:") {
		id := strings.TrimPrefix(trimmed, "checklist:")
		report, err := d.StartSession(StartSessionRequest{UserID: userID, Scheme: id, Language: lang})
		if err != nil {
			return &MessageResponse{
				Kind:          "unknown_scheme",
				Mode:          "button_menu",
				Reply:         fmt.Sprintf("Checklist %q is not verified on this desk. Choose from verified checklists only.", id),
				AvailableIDs:  d.registry.IDs(),
				Disclaimer:    DisclaimerEN,
				AutoSubmitted: false,
			}, nil
		}
		return &MessageResponse{
			Kind:          "checklist_started",
			Mode:          "button_menu",
			Reply:         fmt.Sprintf("%s (last verified %s, source: %s). %s", report.Title, report.LastVerifiedDate, report.SourceURL, report.Advice),
			Report:        report,
			Disclaimer:    DisclaimerEN,
			AutoSubmitted: false,
		}, nil
	}

	// 2. Enforce per-user daily budget cap before free-text processing.
	budgetDec, err := d.CheckAndConsumeBudget(userID, lang)
	if err != nil {
		return nil, err
	}
	if budgetDec.Capped {
		return &MessageResponse{
			Kind:          "button_menu",
			Mode:          "button_menu",
			Reply:         budgetDec.MenuMessage,
			Buttons:       budgetDec.Buttons,
			Budget:        budgetDec,
			Disclaimer:    DisclaimerEN,
			AutoSubmitted: false,
		}, nil
	}

	// 3. Resolve verified checklist or refuse cleanly without inventing rules.
	report, err := d.StartSession(StartSessionRequest{UserID: userID, Scheme: trimmed, Language: lang})
	if err != nil {
		if errors.Is(err, ErrUnknownScheme) {
			return &MessageResponse{
				Kind: "unknown_scheme",
				Mode: "normal",
				Reply: fmt.Sprintf(
					"I do not have a verified checklist for %q, so I will not guess eligibility or document rules. Verified checklists currently available: %s. %s",
					trimmed, strings.Join(d.registry.IDs(), ", "), DisclaimerEN,
				),
				Buttons:       d.buildButtonMenu(lang),
				Budget:        budgetDec,
				AvailableIDs:  d.registry.IDs(),
				Disclaimer:    DisclaimerEN,
				AutoSubmitted: false,
			}, nil
		}
		return nil, err
	}

	return &MessageResponse{
		Kind: "checklist_started",
		Mode: "normal",
		Reply: fmt.Sprintf(
			"%s — %s (%s). Last verified: %s (%s). %s",
			report.Title, report.Office, report.State, report.LastVerifiedDate, report.SourceURL, report.Advice,
		),
		Report:        report,
		Budget:        budgetDec,
		Disclaimer:    DisclaimerEN,
		AutoSubmitted: false,
	}, nil
}

func (d *Desk) saveSessionLocked(s *Session) error {
	docsJSON, err := json.Marshal(s.DocStatus)
	if err != nil {
		return err
	}
	fieldsJSON, err := json.Marshal(s.Fields)
	if err != nil {
		return err
	}
	_, err = d.db.Exec(
		`INSERT INTO sessions (id, user_id, checklist_id, checklist_version, language, doc_status_json, fields_json, state, created_at_ms, updated_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET
		   language = excluded.language,
		   doc_status_json = excluded.doc_status_json,
		   fields_json = excluded.fields_json,
		   state = excluded.state,
		   updated_at_ms = excluded.updated_at_ms`,
		s.ID, s.UserID, s.ChecklistID, s.ChecklistVersion, s.Language, string(docsJSON), string(fieldsJSON), s.State, s.CreatedAtMs, s.UpdatedAtMs,
	)
	return err
}

func (d *Desk) loadSessionLocked(id string) (*Session, error) {
	var s Session
	var docsStr, fieldsStr string
	err := d.db.QueryRow(
		`SELECT id, user_id, checklist_id, checklist_version, language, doc_status_json, fields_json, state, created_at_ms, updated_at_ms
		 FROM sessions WHERE id = ?`,
		strings.TrimSpace(id),
	).Scan(&s.ID, &s.UserID, &s.ChecklistID, &s.ChecklistVersion, &s.Language, &docsStr, &fieldsStr, &s.State, &s.CreatedAtMs, &s.UpdatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("session %q not found", id)
	}
	if err != nil {
		return nil, err
	}
	s.DocStatus = map[string]bool{}
	s.Fields = map[string]string{}
	if err := json.Unmarshal([]byte(docsStr), &s.DocStatus); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(fieldsStr), &s.Fields); err != nil {
		return nil, err
	}
	return &s, nil
}
