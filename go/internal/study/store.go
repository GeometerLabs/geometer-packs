package study

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Store is the crash-safe SQLite store for Study Explainer and Everyday English Practice.
// Schema intentionally holds ZERO advertising, profiling, or behavioural tracking columns.
type Store struct {
	db     *sql.DB
	mu     sync.Mutex
	nowFn  func() int64
	dbPath string
}

// OutboxMessage is a durable record of an outbound WhatsApp/channel message.
type OutboxMessage struct {
	ID          string `json:"id"`
	Recipient   string `json:"recipient"`
	Body        string `json:"body"`
	Kind        string `json:"kind"`
	CreatedAtMs int64  `json:"createdAtMs"`
}

// OpenStore opens or creates the SQLite database at dbPath and applies the minimal schema.
func OpenStore(dbPath string, nowFn func() int64) (*Store, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", dbPath, err)
	}
	// Single connection prevents SQLITE_BUSY under concurrent goroutines while preserving WAL durability.
	db.SetMaxOpenConns(1)
	if nowFn == nil {
		nowFn = func() int64 { return time.Now().UnixMilli() }
	}
	s := &Store{db: db, nowFn: nowFn, dbPath: dbPath}
	if err := s.initSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// Close flushes and closes the underlying SQLite database.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// NowMs returns the current timestamp in milliseconds using the store's clock.
func (s *Store) NowMs() int64 {
	return s.nowFn()
}

// SetClock overrides the clock (useful for deterministic testing).
func (s *Store) SetClock(nowFn func() int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if nowFn != nil {
		s.nowFn = nowFn
	}
}

func (s *Store) initSchema() error {
	pragmas := []string{
		"PRAGMA journal_mode = WAL;",
		"PRAGMA synchronous = FULL;",
		"PRAGMA busy_timeout = 5000;",
		"PRAGMA foreign_keys = ON;",
	}
	for _, p := range pragmas {
		if _, err := s.db.Exec(p); err != nil {
			return fmt.Errorf("sqlite pragma %q: %w", p, err)
		}
	}

	ddl := []string{
		// Minimal functional learner record: ZERO profiling, tracking, or ad fields.
		`CREATE TABLE IF NOT EXISTS learners (
			learner_id TEXT PRIMARY KEY,
			age_years INTEGER NOT NULL,
			is_minor INTEGER NOT NULL,
			parent_phone TEXT NOT NULL DEFAULT '',
			consent_status TEXT NOT NULL,
			consent_granted_at_ms INTEGER NOT NULL DEFAULT 0,
			preferred_language TEXT NOT NULL DEFAULT 'en',
			grade INTEGER NOT NULL DEFAULT 8,
			stopped INTEGER NOT NULL DEFAULT 0,
			stopped_at_ms INTEGER NOT NULL DEFAULT 0,
			created_at_ms INTEGER NOT NULL
		);`,
		// Hard per-user daily budget accounting.
		`CREATE TABLE IF NOT EXISTS daily_budget (
			learner_id TEXT NOT NULL,
			day TEXT NOT NULL,
			messages_used INTEGER NOT NULL DEFAULT 0,
			tokens_used INTEGER NOT NULL DEFAULT 0,
			rewrite_tokens_used INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (learner_id, day)
		);`,
		// Grounded study explainer sessions with mandatory source citation metadata.
		`CREATE TABLE IF NOT EXISTS explainer_sessions (
			session_id TEXT PRIMARY KEY,
			learner_id TEXT NOT NULL,
			source_id TEXT NOT NULL,
			source_title TEXT NOT NULL,
			source_ref TEXT NOT NULL,
			revision_date TEXT NOT NULL,
			language TEXT NOT NULL,
			grade INTEGER NOT NULL,
			created_at_ms INTEGER NOT NULL,
			active INTEGER NOT NULL DEFAULT 1
		);`,
		`CREATE TABLE IF NOT EXISTS explainer_answers (
			session_id TEXT NOT NULL,
			question_index INTEGER NOT NULL,
			selected_option TEXT NOT NULL,
			is_correct INTEGER NOT NULL,
			answered_at_ms INTEGER NOT NULL,
			PRIMARY KEY (session_id, question_index)
		);`,
		// Idempotent English session & webhook delivery ledger.
		`CREATE TABLE IF NOT EXISTS english_sessions (
			session_id TEXT PRIMARY KEY,
			learner_id TEXT NOT NULL,
			pack_id TEXT NOT NULL,
			pack_version TEXT NOT NULL,
			lesson_number INTEGER NOT NULL,
			day TEXT NOT NULL,
			status TEXT NOT NULL,
			feedback_mode TEXT NOT NULL DEFAULT 'full',
			mcq_correct INTEGER NOT NULL DEFAULT 0,
			mcq_total INTEGER NOT NULL DEFAULT 0,
			rewrite_done INTEGER NOT NULL DEFAULT 0,
			delivered_at_ms INTEGER NOT NULL,
			started_at_ms INTEGER NOT NULL DEFAULT 0,
			completed_at_ms INTEGER NOT NULL DEFAULT 0,
			UNIQUE (learner_id, pack_id, day)
		);`,
		`CREATE TABLE IF NOT EXISTS english_deliveries (
			idempotency_key TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			learner_id TEXT NOT NULL,
			pack_id TEXT NOT NULL,
			day TEXT NOT NULL,
			created_at_ms INTEGER NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS english_answers (
			session_id TEXT NOT NULL,
			prompt_index INTEGER NOT NULL,
			answer_text TEXT NOT NULL,
			is_correct INTEGER NOT NULL,
			feedback_mode TEXT NOT NULL,
			tokens_used INTEGER NOT NULL DEFAULT 0,
			answered_at_ms INTEGER NOT NULL,
			PRIMARY KEY (session_id, prompt_index)
		);`,
		// Webhook idempotency table for WhatsApp retries.
		`CREATE TABLE IF NOT EXISTS webhook_events (
			webhook_id TEXT PRIMARY KEY,
			learner_id TEXT NOT NULL,
			response_json TEXT NOT NULL,
			created_at_ms INTEGER NOT NULL
		);`,
		// Durable outbox for verifiable delivery inspection.
		`CREATE TABLE IF NOT EXISTS outbox (
			msg_id TEXT PRIMARY KEY,
			recipient TEXT NOT NULL,
			body TEXT NOT NULL,
			kind TEXT NOT NULL,
			created_at_ms INTEGER NOT NULL
		);`,
	}

	for _, stmt := range ddl {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("init schema: %w", err)
		}
	}
	return nil
}

func (s *Store) appendOutboxTx(tx *sql.Tx, recipient, kind, body string, nowMs int64) (OutboxMessage, error) {
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM outbox`).Scan(&count); err != nil {
		return OutboxMessage{}, err
	}
	msg := OutboxMessage{
		ID:          fmt.Sprintf("msg-%d-%d", count+1, nowMs),
		Recipient:   recipient,
		Kind:        kind,
		Body:        body,
		CreatedAtMs: nowMs,
	}
	_, err := tx.Exec(
		`INSERT INTO outbox (msg_id, recipient, body, kind, created_at_ms) VALUES (?, ?, ?, ?, ?)`,
		msg.ID, msg.Recipient, msg.Body, msg.Kind, msg.CreatedAtMs,
	)
	return msg, err
}

// AppendOutbox records an outbound message durably in SQLite.
func (s *Store) AppendOutbox(recipient, kind, body string) (OutboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return OutboxMessage{}, err
	}
	defer tx.Rollback()
	msg, err := s.appendOutboxTx(tx, recipient, kind, body, s.nowFn())
	if err != nil {
		return OutboxMessage{}, err
	}
	if err := tx.Commit(); err != nil {
		return OutboxMessage{}, err
	}
	return msg, nil
}

// ListOutbox returns all recorded outbound messages in insertion order.
func (s *Store) ListOutbox(recipient string) ([]OutboxMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var (
		rows *sql.Rows
		err  error
	)
	if strings.TrimSpace(recipient) != "" {
		rows, err = s.db.Query(`SELECT msg_id, recipient, body, kind, created_at_ms FROM outbox WHERE recipient = ? ORDER BY rowid ASC`, recipient)
	} else {
		rows, err = s.db.Query(`SELECT msg_id, recipient, body, kind, created_at_ms FROM outbox ORDER BY rowid ASC`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxMessage
	for rows.Next() {
		var m OutboxMessage
		if err := rows.Scan(&m.ID, &m.Recipient, &m.Body, &m.Kind, &m.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// SchemaAudit reports every SQLite table and column and verifies zero tracking/profiling/ad fields exist.
type SchemaAudit struct {
	Tables          map[string][]string `json:"tables"`
	ForbiddenFound  []string            `json:"forbiddenFound"`
	ZeroTrackingOK  bool                `json:"zeroTrackingOk"`
}

// AuditSchemaNoTracking inspects live SQLite metadata and guarantees no tracking/profiling/ads columns exist.
func (s *Store) AuditSchemaNoTracking() (SchemaAudit, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	audit := SchemaAudit{
		Tables:         map[string][]string{},
		ForbiddenFound: []string{},
		ZeroTrackingOK: true,
	}
	rows, err := s.db.Query(`SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return audit, err
	}
	var tables []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return audit, err
		}
		tables = append(tables, name)
	}
	rows.Close()

	for _, tbl := range tables {
		crows, err := s.db.Query(fmt.Sprintf(`PRAGMA table_info(%q)`, tbl))
		if err != nil {
			return audit, err
		}
		var cols []string
		for crows.Next() {
			var cid int
			var name, colType string
			var notNull int
			var dflt sql.NullString
			var pk int
			if err := crows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
				crows.Close()
				return audit, err
			}
			cols = append(cols, name)
			lname := strings.ToLower(name)
			for _, bad := range ForbiddenTrackingKeys {
				if lname == bad || strings.Contains(lname, "track") || strings.Contains(lname, "profil") || strings.Contains(lname, "advert") {
					audit.ForbiddenFound = append(audit.ForbiddenFound, tbl+"."+name)
					audit.ZeroTrackingOK = false
					break
				}
			}
		}
		crows.Close()
		audit.Tables[tbl] = cols
	}
	if len(audit.Tables) == 0 {
		return audit, errors.New("no tables found in database")
	}
	return audit, nil
}
