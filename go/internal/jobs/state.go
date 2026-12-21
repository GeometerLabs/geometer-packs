package jobs

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/discounts"
	_ "modernc.org/sqlite"
)

// JobStatus is the exact persisted state of a job card.
type JobStatus string

const (
	StatusIntake           JobStatus = "intake"
	StatusVisitBooked      JobStatus = "visit_booked"
	StatusEstimateSent     JobStatus = "estimate_sent"
	StatusEstimateApproved JobStatus = "estimate_approved"
	StatusInProgress       JobStatus = "in_progress"
	StatusExtraWorkPending JobStatus = "extra_work_pending"
	StatusReadyForTrial    JobStatus = "ready_for_trial"
	StatusReadyForPickup   JobStatus = "ready_for_pickup"
	StatusHandedOver       JobStatus = "handed_over"
	StatusClosed           JobStatus = "closed"
	StatusDisputed         JobStatus = "disputed"
	StatusCancelled        JobStatus = "cancelled"
)

// Common domain errors enforced outside any AI.
var (
	ErrJobNotFound       = errors.New("job card not found")
	ErrUnauthorizedStaff = errors.New("sender is not authorized for this action")
	ErrSlotTaken         = errors.New("technician slot is already booked")
	ErrInvalidTransition = errors.New("invalid job state transition")
	ErrEstimateMismatch  = errors.New("estimate version or exact total does not match active estimate")
	ErrRefundExceedsPaid = errors.New("refund amount exceeds verified paid advance")
	ErrInvalidApproval   = errors.New("approval code does not match held refund")
	ErrDisputedJob       = errors.New("job is disputed and requires owner resolution")
	ErrOptedOut          = errors.New("customer has opted out with STOP")
)

// JobCard is the full persisted record of one repair or alteration job.
type JobCard struct {
	ID                     string          `json:"id"`
	Mode                   Mode            `json:"mode"`
	CustomerPhone          string          `json:"customerPhone"`
	CustomerName           string          `json:"customerName,omitempty"`
	Language               string          `json:"language"`
	ItemDesc               string          `json:"itemDesc"`
	BrandOrGarment         string          `json:"brandOrGarment,omitempty"`
	FaultOrNotes           string          `json:"faultOrNotes,omitempty"`
	PhotoRef               string          `json:"photoRef,omitempty"`
	TrialDate              string          `json:"trialDate,omitempty"`
	Status                 JobStatus       `json:"status"`
	PrevStatusBeforeDisput JobStatus       `json:"prevStatusBeforeDispute,omitempty"`
	DisputeReason          string          `json:"disputeReason,omitempty"`
	DisputedAtMs           int64           `json:"disputedAtMs,omitempty"`
	DisputeResolvedBy      string          `json:"disputeResolvedBy,omitempty"`
	DisputeResolvedAtMs    int64           `json:"disputeResolvedAtMs,omitempty"`
	CurrentEstimateVersion string          `json:"currentEstimateVersion,omitempty"`
	ApprovedEstimateVer    string          `json:"approvedEstimateVersion,omitempty"`
	ApprovedTotalInr       int64           `json:"approvedTotalInr"`
	ApprovedTotalHash      string          `json:"approvedTotalHash,omitempty"`
	EstimateTotalInr       int64           `json:"estimateTotalInr"`
	Discount               *discounts.Deal `json:"discount,omitempty"`
	HandoverAtMs           int64           `json:"handoverAtMs,omitempty"`
	HandoverBy             string          `json:"handoverBy,omitempty"`
	// WarrantyUntil and NextServiceOn are shop-local dates (YYYY-MM-DD) set at handover when the
	// shop turned on the "aftercare" block. Empty means no warranty / no service contract on this job.
	WarrantyUntil string `json:"warrantyUntil,omitempty"`
	NextServiceOn string `json:"nextServiceOn,omitempty"`
	// FollowsJobID is set when this job card was opened by a customer replying to a service
	// reminder for that earlier job; empty for every other job.
	FollowsJobID string `json:"followsJobId,omitempty"`
	CreatedAtMs  int64  `json:"createdAtMs"`
	UpdatedAtMs  int64  `json:"updatedAtMs"`
}

// EstimateItem is one line item of a repair estimate or alteration fee.
type EstimateItem struct {
	Description string `json:"description"`
	Qty         int64  `json:"qty"`
	UnitInr     int64  `json:"unitInr"`
}

// CheckedLineTotal validates non-negative UnitInr and computes Qty * UnitInr with int64 overflow checking.
func (e EstimateItem) CheckedLineTotal() (int64, error) {
	if e.UnitInr < 0 {
		return 0, fmt.Errorf("estimate item %q has negative unit price %d", e.Description, e.UnitInr)
	}
	q := e.Qty
	if q < 1 {
		q = 1
	}
	if e.UnitInr > 0 && q > math.MaxInt64/e.UnitInr {
		return 0, fmt.Errorf("estimate item %q line total overflows int64", e.Description)
	}
	return q * e.UnitInr, nil
}

// LineTotal computes deterministic whole-rupee line total (clamped on invalid/overflowing inputs;
// callers persisting estimates must validate with CheckedLineTotal).
func (e EstimateItem) LineTotal() int64 {
	if e.UnitInr <= 0 {
		return 0
	}
	q := e.Qty
	if q < 1 {
		q = 1
	}
	if q > math.MaxInt64/e.UnitInr {
		return math.MaxInt64
	}
	return q * e.UnitInr
}

// Estimate is one versioned estimate (est-v1, est-v2, ...) bound to exact total & hash.
type Estimate struct {
	JobID             string         `json:"jobId"`
	Version           string         `json:"version"`
	VersionNum        int            `json:"versionNum"`
	Items             []EstimateItem `json:"items"`
	TotalInr          int64          `json:"totalInr"`
	TotalHash         string         `json:"totalHash"`
	Notes             string         `json:"notes,omitempty"`
	TrialDate         string         `json:"trialDate,omitempty"`
	CreatedBy         string         `json:"createdBy"`
	CreatedAtMs       int64          `json:"createdAtMs"`
	Status            string         `json:"status"` // "pending" | "approved" | "declined" | "superseded"
	ApprovedAtMs      int64          `json:"approvedAtMs,omitempty"`
	ApprovedByPhone   string         `json:"approvedByPhone,omitempty"`
	ReminderSentCount int            `json:"reminderSentCount"`
	ReminderSentAtMs  int64          `json:"reminderSentAtMs,omitempty"`
}

// VisitBooking is an atomically locked technician visit slot (repair mode).
type VisitBooking struct {
	ID           string `json:"id"`
	JobID        string `json:"jobId"`
	TechnicianID string `json:"technicianId"`
	SlotDate     string `json:"slotDate"`  // YYYY-MM-DD
	SlotStart    string `json:"slotStart"` // HH:MM
	SlotEnd      string `json:"slotEnd"`   // HH:MM
	Status       string `json:"status"`    // "booked" | "completed" | "cancelled"
	AdvanceInr   int64  `json:"advanceInr"`
	CreatedAtMs  int64  `json:"createdAtMs"`
}

// PaymentRecord is a verified payment (owner-marked UPI/cash or verified Razorpay record).
type PaymentRecord struct {
	ID          string `json:"id"`
	JobID       string `json:"jobId"`
	Kind        string `json:"kind"` // "visit_advance" | "balance" | "full"
	AmountInr   int64  `json:"amountInr"`
	Method      string `json:"method"` // "upi_owner_marked" | "razorpay_verified" | "cash_owner_marked"
	Reference   string `json:"reference,omitempty"`
	VerifiedBy  string `json:"verifiedBy"`
	Verified    bool   `json:"verified"`
	CreatedAtMs int64  `json:"createdAtMs"`
}

// PaymentClaim records an unverified customer "I paid" message/screenshot (never marks paid).
type PaymentClaim struct {
	ID            string `json:"id"`
	JobID         string `json:"jobId"`
	CustomerPhone string `json:"customerPhone"`
	Note          string `json:"note"`
	PhotoRef      string `json:"photoRef,omitempty"`
	CreatedAtMs   int64  `json:"createdAtMs"`
}

// RefundRecord is a visit-advance or balance refund, bounded by paid amount and refund.limitInr.
type RefundRecord struct {
	ID            string `json:"id"`
	JobID         string `json:"jobId"`
	PaymentID     string `json:"paymentId"`
	AmountInr     int64  `json:"amountInr"`
	Status        string `json:"status"` // "completed" | "held_for_approval" | "rejected"
	ApprovalCode  string `json:"approvalCode,omitempty"`
	ApprovalHash  string `json:"approvalHash,omitempty"`
	RequestedBy   string `json:"requestedBy"`
	ApprovedBy    string `json:"approvedBy,omitempty"`
	Reason        string `json:"reason,omitempty"`
	CreatedAtMs   int64  `json:"createdAtMs"`
	CompletedAtMs int64  `json:"completedAtMs,omitempty"`
}

// OutboundButton is a WhatsApp quick-reply button.
type OutboundButton struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// OutboundMessage is a crash-safe, idempotency-keyed message waiting to be sent or already sent.
type OutboundMessage struct {
	IdempotencyKey string           `json:"idempotencyKey"`
	JobID          string           `json:"jobId,omitempty"`
	Recipient      string           `json:"recipient"`
	Kind           string           `json:"kind"`
	Language       string           `json:"language"`
	Body           string           `json:"body"`
	Buttons        []OutboundButton `json:"buttons,omitempty"`
	Status         string           `json:"status"` // "queued" | "sent" | "failed"
	CreatedAtMs    int64            `json:"createdAtMs"`
	SentAtMs       int64            `json:"sentAtMs,omitempty"`
}

// AuditEntry is one append-only line in the SQLite audit log.
type AuditEntry struct {
	Seq     int64  `json:"seq"`
	AtMs    int64  `json:"atMs"`
	JobID   string `json:"jobId,omitempty"`
	Actor   string `json:"actor"`
	Action  string `json:"action"`
	Outcome string `json:"outcome"`
	RuleID  string `json:"ruleId,omitempty"`
	Details string `json:"details,omitempty"`
}

const codeAlphabet = "ABCDEFGHJKMNPQRSTUVWXYZ23456789"

// EstimateHash binds (job_id, estimate_version, exact_total_inr, items) into a SHA-256 hex digest.
func EstimateHash(jobID, version string, totalInr int64, items []EstimateItem) string {
	b, _ := json.Marshal([]any{"job-estimate", jobID, version, totalInr, items})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RefundApprovalHash binds a held refund to exact (job_id, payment_id, amount_inr).
func RefundApprovalHash(jobID, paymentID string, amountInr int64) string {
	b, _ := json.Marshal([]any{"job-refund", jobID, paymentID, amountInr})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// RefundApprovalCode generates a cryptographically random 6-character approval code
// persisted per held refund row so it cannot be predicted or recomputed offline from
// (jobID, paymentID, amountInr). RefundApprovalHash binds the stored row to exact parameters.
func RefundApprovalCode(jobID, paymentID string, amountInr int64) string {
	const maxByte = 256 - (256 % len(codeAlphabet))
	out := make([]byte, 6)
	var buf [16]byte
	pos := 0
	for pos < len(out) {
		if _, err := rand.Read(buf[:]); err != nil {
			panic("crypto/rand failed generating refund approval code: " + err.Error())
		}
		for _, b := range buf {
			if int(b) >= maxByte {
				continue
			}
			out[pos] = codeAlphabet[int(b)%len(codeAlphabet)]
			pos++
			if pos == len(out) {
				break
			}
		}
	}
	return string(out)
}

// Store is the crash-safe SQLite store for job cards.
type Store struct {
	db   *sql.DB
	File string
}

// OpenStore opens (or creates) <dataDir>/jobs.db in WAL + synchronous=FULL mode.
func OpenStore(dataDir string) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	file := filepath.Join(dataDir, "jobs.db")
	db, err := sql.Open("sqlite", "file:"+file+"?_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var mode string
	if err := db.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil || mode != "wal" {
		db.Close()
		return nil, fmt.Errorf("SQLite would not switch %s to WAL mode (got %q)", file, mode)
	}
	for _, p := range []string{"PRAGMA synchronous = FULL", "PRAGMA busy_timeout = 5000", "PRAGMA foreign_keys = ON"} {
		if _, err := db.Exec(p); err != nil {
			db.Close()
			return nil, err
		}
	}
	s := &Store{db: db, File: file}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error { return s.db.Close() }

// Ping verifies database readability.
func (s *Store) Ping() error {
	var n int
	return s.db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&n)
}

type sqlExec interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) inTx(fn func(tx *sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

const jobsSchema = `
CREATE TABLE IF NOT EXISTS counters (
	name TEXT PRIMARY KEY,
	val  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS jobs (
	id                         TEXT PRIMARY KEY,
	mode                       TEXT NOT NULL,
	customer_phone             TEXT NOT NULL,
	customer_name              TEXT NOT NULL DEFAULT '',
	language                   TEXT NOT NULL DEFAULT 'en',
	item_desc                  TEXT NOT NULL,
	brand_or_garment           TEXT NOT NULL DEFAULT '',
	fault_or_notes             TEXT NOT NULL DEFAULT '',
	photo_ref                  TEXT NOT NULL DEFAULT '',
	trial_date                 TEXT NOT NULL DEFAULT '',
	status                     TEXT NOT NULL,
	prev_status_before_dispute TEXT NOT NULL DEFAULT '',
	dispute_reason             TEXT NOT NULL DEFAULT '',
	disputed_at_ms             INTEGER NOT NULL DEFAULT 0,
	dispute_resolved_by        TEXT NOT NULL DEFAULT '',
	dispute_resolved_at_ms     INTEGER NOT NULL DEFAULT 0,
	current_estimate_version   TEXT NOT NULL DEFAULT '',
	approved_estimate_version  TEXT NOT NULL DEFAULT '',
	approved_total_inr         INTEGER NOT NULL DEFAULT 0,
	approved_total_hash        TEXT NOT NULL DEFAULT '',
	estimate_total_inr         INTEGER NOT NULL DEFAULT 0,
	discount_json              TEXT NOT NULL DEFAULT '',
	handover_at_ms             INTEGER NOT NULL DEFAULT 0,
	handover_by                TEXT NOT NULL DEFAULT '',
	created_at_ms              INTEGER NOT NULL,
	updated_at_ms              INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_jobs_customer ON jobs(customer_phone, created_at_ms DESC);

CREATE TABLE IF NOT EXISTS estimates (
	job_id              TEXT NOT NULL REFERENCES jobs(id),
	version             TEXT NOT NULL,
	version_num         INTEGER NOT NULL,
	items_json          TEXT NOT NULL,
	total_inr           INTEGER NOT NULL,
	total_hash          TEXT NOT NULL,
	notes               TEXT NOT NULL DEFAULT '',
	trial_date          TEXT NOT NULL DEFAULT '',
	created_by          TEXT NOT NULL,
	created_at_ms       INTEGER NOT NULL,
	status              TEXT NOT NULL,
	approved_at_ms      INTEGER NOT NULL DEFAULT 0,
	approved_by_phone   TEXT NOT NULL DEFAULT '',
	reminder_sent_count INTEGER NOT NULL DEFAULT 0,
	reminder_sent_at_ms INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (job_id, version)
);

CREATE TABLE IF NOT EXISTS visit_bookings (
	id            TEXT PRIMARY KEY,
	job_id        TEXT NOT NULL REFERENCES jobs(id),
	technician_id TEXT NOT NULL,
	slot_date     TEXT NOT NULL,
	slot_start    TEXT NOT NULL,
	slot_end      TEXT NOT NULL,
	status        TEXT NOT NULL,
	advance_inr   INTEGER NOT NULL DEFAULT 0,
	created_at_ms INTEGER NOT NULL
);

-- Atomic slot locking: at most one active booked visit per technician per (slot_date, slot_start).
CREATE UNIQUE INDEX IF NOT EXISTS idx_visit_slot_active
	ON visit_bookings(technician_id, slot_date, slot_start)
	WHERE status = 'booked';

CREATE TABLE IF NOT EXISTS payments (
	id            TEXT PRIMARY KEY,
	job_id        TEXT NOT NULL REFERENCES jobs(id),
	kind          TEXT NOT NULL,
	amount_inr    INTEGER NOT NULL,
	method        TEXT NOT NULL,
	reference     TEXT NOT NULL DEFAULT '',
	verified_by   TEXT NOT NULL,
	verified      INTEGER NOT NULL DEFAULT 1,
	created_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS payment_claims (
	id             TEXT PRIMARY KEY,
	job_id         TEXT NOT NULL REFERENCES jobs(id),
	customer_phone TEXT NOT NULL,
	note           TEXT NOT NULL,
	photo_ref      TEXT NOT NULL DEFAULT '',
	created_at_ms  INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS refunds (
	id              TEXT PRIMARY KEY,
	job_id          TEXT NOT NULL REFERENCES jobs(id),
	payment_id      TEXT NOT NULL,
	amount_inr      INTEGER NOT NULL,
	status          TEXT NOT NULL,
	approval_code   TEXT NOT NULL DEFAULT '',
	approval_hash   TEXT NOT NULL DEFAULT '',
	requested_by    TEXT NOT NULL,
	approved_by     TEXT NOT NULL DEFAULT '',
	reason          TEXT NOT NULL DEFAULT '',
	created_at_ms   INTEGER NOT NULL,
	completed_at_ms INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS outbound_messages (
	idempotency_key TEXT PRIMARY KEY,
	job_id          TEXT NOT NULL DEFAULT '',
	recipient       TEXT NOT NULL,
	kind            TEXT NOT NULL,
	language        TEXT NOT NULL,
	body            TEXT NOT NULL,
	buttons_json    TEXT NOT NULL DEFAULT '[]',
	status          TEXT NOT NULL,
	created_at_ms   INTEGER NOT NULL,
	sent_at_ms      INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS opt_outs (
	phone           TEXT PRIMARY KEY,
	opted_out_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS audit_log (
	seq          INTEGER PRIMARY KEY AUTOINCREMENT,
	at_ms        INTEGER NOT NULL,
	job_id       TEXT NOT NULL DEFAULT '',
	actor        TEXT NOT NULL,
	action       TEXT NOT NULL,
	outcome      TEXT NOT NULL,
	rule_id      TEXT NOT NULL DEFAULT '',
	details_json TEXT NOT NULL DEFAULT '{}'
);

CREATE TRIGGER IF NOT EXISTS audit_log_no_update
BEFORE UPDATE ON audit_log
BEGIN
	SELECT RAISE(ABORT, 'audit_log is append-only');
END;

CREATE TRIGGER IF NOT EXISTS audit_log_no_delete
BEFORE DELETE ON audit_log
BEGIN
	SELECT RAISE(ABORT, 'audit_log is append-only');
END;
`

// aftercareColumns are the job-card columns added after the first release (warranty and service
// reminders). They are added with ALTER TABLE, never in jobsSchema, so a database created by an
// older build keeps working: the same migration runs on a new file and on an old one.
var aftercareColumns = []struct{ name, ddl string }{
	{"warranty_until", "TEXT NOT NULL DEFAULT ''"},
	{"next_service_on", "TEXT NOT NULL DEFAULT ''"},
	// 0 = the reminder has not been claimed yet; otherwise the time it was queued (at-most-once marker).
	{"warranty_reminder_sent_at_ms", "INTEGER NOT NULL DEFAULT 0"},
	{"service_reminder_sent_at_ms", "INTEGER NOT NULL DEFAULT 0"},
	// The earlier job whose service reminder this job answers ('' = not a follow-up).
	{"follows_job_id", "TEXT NOT NULL DEFAULT ''"},
}

func (s *Store) migrate() error {
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(jobsSchema); err != nil {
			return err
		}
		// Add any aftercare column the table does not have yet (idempotent, safe on existing data).
		have := map[string]bool{}
		rows, err := tx.Query("SELECT name FROM pragma_table_info('jobs')")
		if err != nil {
			return err
		}
		for rows.Next() {
			var n string
			if err := rows.Scan(&n); err != nil {
				rows.Close()
				return err
			}
			have[n] = true
		}
		if err := rows.Close(); err != nil {
			return err
		}
		for _, c := range aftercareColumns {
			if !have[c.name] {
				if _, err := tx.Exec("ALTER TABLE jobs ADD COLUMN " + c.name + " " + c.ddl); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func nextIDTx(tx *sql.Tx, counterName, prefix string) (string, error) {
	_, err := tx.Exec("INSERT INTO counters (name, val) VALUES (?, 1) ON CONFLICT(name) DO UPDATE SET val = val + 1", counterName)
	if err != nil {
		return "", err
	}
	var v int64
	if err := tx.QueryRow("SELECT val FROM counters WHERE name = ?", counterName).Scan(&v); err != nil {
		return "", err
	}
	return fmt.Sprintf("%s-%d", prefix, v), nil
}

func appendAuditTx(tx *sql.Tx, atMs int64, jobID, actor, action, outcome, ruleID string, details any) error {
	raw := "{}"
	if details != nil {
		if b, err := json.Marshal(details); err == nil {
			raw = string(b)
		}
	}
	_, err := tx.Exec(
		"INSERT INTO audit_log (at_ms, job_id, actor, action, outcome, rule_id, details_json) VALUES (?, ?, ?, ?, ?, ?, ?)",
		atMs, jobID, actor, action, outcome, ruleID, raw,
	)
	return err
}

// AppendAudit records an append-only audit entry outside a multi-step transaction.
func (s *Store) AppendAudit(atMs int64, jobID, actor, action, outcome, ruleID string, details any) error {
	return s.inTx(func(tx *sql.Tx) error {
		return appendAuditTx(tx, atMs, jobID, actor, action, outcome, ruleID, details)
	})
}

// AuditEntries returns all append-only audit entries in order.
func (s *Store) AuditEntries() ([]AuditEntry, error) {
	rows, err := s.db.Query("SELECT seq, at_ms, job_id, actor, action, outcome, rule_id, details_json FROM audit_log ORDER BY seq")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEntry
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.Seq, &e.AtMs, &e.JobID, &e.Actor, &e.Action, &e.Outcome, &e.RuleID, &e.Details); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// MarkOptOut records that phone sent STOP; all future messages to this number are blocked.
func (s *Store) MarkOptOut(phone string, nowMs int64) error {
	p := NormalizePhone(phone)
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO opt_outs (phone, opted_out_at_ms) VALUES (?, ?)", p, nowMs); err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, "", p, "opt_out", "blocked_future", "opt-out", map[string]any{"phone": p})
	})
}

// IsOptedOut reports whether phone has opted out via STOP.
func (s *Store) IsOptedOut(phone string) bool {
	var at int64
	err := s.db.QueryRow("SELECT opted_out_at_ms FROM opt_outs WHERE phone = ?", NormalizePhone(phone)).Scan(&at)
	return err == nil
}

// CreateJob inserts a new job card in StatusIntake.
func (s *Store) CreateJob(j *JobCard) error {
	return s.inTx(func(tx *sql.Tx) error {
		if j.ID == "" {
			id, err := nextIDTx(tx, "jobs", "j")
			if err != nil {
				return err
			}
			j.ID = id
		}
		if j.Status == "" {
			j.Status = StatusIntake
		}
		_, err := tx.Exec(`INSERT INTO jobs (
			id, mode, customer_phone, customer_name, language, item_desc, brand_or_garment,
			fault_or_notes, photo_ref, trial_date, status, follows_job_id, created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			j.ID, string(j.Mode), NormalizePhone(j.CustomerPhone), j.CustomerName, j.Language,
			j.ItemDesc, j.BrandOrGarment, j.FaultOrNotes, j.PhotoRef, j.TrialDate,
			string(j.Status), j.FollowsJobID, j.CreatedAtMs, j.UpdatedAtMs,
		)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, j.CreatedAtMs, j.ID, j.CustomerPhone, "intake", "created", "approved-facts-only", map[string]any{
			"mode": j.Mode, "item": j.ItemDesc, "brandOrGarment": j.BrandOrGarment, "photoRef": j.PhotoRef,
		})
	})
}

func scanJob(row interface{ Scan(...any) error }) (*JobCard, error) {
	var j JobCard
	var modeStr, statusStr, prevStr, discJSON string
	err := row.Scan(
		&j.ID, &modeStr, &j.CustomerPhone, &j.CustomerName, &j.Language,
		&j.ItemDesc, &j.BrandOrGarment, &j.FaultOrNotes, &j.PhotoRef, &j.TrialDate,
		&statusStr, &prevStr, &j.DisputeReason, &j.DisputedAtMs, &j.DisputeResolvedBy, &j.DisputeResolvedAtMs,
		&j.CurrentEstimateVersion, &j.ApprovedEstimateVer, &j.ApprovedTotalInr, &j.ApprovedTotalHash,
		&j.EstimateTotalInr, &discJSON, &j.HandoverAtMs, &j.HandoverBy, &j.WarrantyUntil, &j.NextServiceOn, &j.FollowsJobID, &j.CreatedAtMs, &j.UpdatedAtMs,
	)
	if err != nil {
		return nil, err
	}
	j.Mode = Mode(modeStr)
	j.Status = JobStatus(statusStr)
	j.PrevStatusBeforeDisput = JobStatus(prevStr)
	if discJSON != "" {
		var d discounts.Deal
		if err := json.Unmarshal([]byte(discJSON), &d); err == nil {
			j.Discount = &d
		}
	}
	return &j, nil
}

const jobSelectCols = `id, mode, customer_phone, customer_name, language,
	item_desc, brand_or_garment, fault_or_notes, photo_ref, trial_date,
	status, prev_status_before_dispute, dispute_reason, disputed_at_ms, dispute_resolved_by, dispute_resolved_at_ms,
	current_estimate_version, approved_estimate_version, approved_total_inr, approved_total_hash,
	estimate_total_inr, discount_json, handover_at_ms, handover_by, warranty_until, next_service_on, follows_job_id, created_at_ms, updated_at_ms`

// GetJob loads one job card by ID.
func (s *Store) GetJob(id string) (*JobCard, error) {
	j, err := scanJob(s.db.QueryRow("SELECT "+jobSelectCols+" FROM jobs WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrJobNotFound
	}
	return j, err
}

func getJobTx(tx *sql.Tx, id string) (*JobCard, error) {
	j, err := scanJob(tx.QueryRow("SELECT "+jobSelectCols+" FROM jobs WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrJobNotFound
	}
	return j, err
}

// LatestJobForCustomer returns the most recent job card for a customer phone, or nil if none.
func (s *Store) LatestJobForCustomer(phone string) (*JobCard, error) {
	j, err := scanJob(s.db.QueryRow("SELECT "+jobSelectCols+" FROM jobs WHERE customer_phone = ? ORDER BY created_at_ms DESC, id DESC LIMIT 1", NormalizePhone(phone)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return j, err
}

// ListJobs returns all job cards newest first.
func (s *Store) ListJobs() ([]*JobCard, error) {
	rows, err := s.db.Query("SELECT " + jobSelectCols + " FROM jobs ORDER BY created_at_ms DESC, id DESC")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*JobCard
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// CountJobsByStatus returns counts per job status.
func (s *Store) CountJobsByStatus() (map[string]int, error) {
	rows, err := s.db.Query("SELECT status, count(*) FROM jobs GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, err
		}
		out[st] = n
	}
	return out, rows.Err()
}

// BookVisitSlot atomically books a technician slot using SQLite's partial unique index.
func (s *Store) BookVisitSlot(jobID, techID, slotDate, slotStart, slotEnd string, advanceInr, nowMs int64) (*VisitBooking, error) {
	var vb *VisitBooking
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if j.Status == StatusDisputed {
			return ErrDisputedJob
		}
		if j.Status != StatusIntake && j.Status != StatusVisitBooked {
			return fmt.Errorf("%w: cannot book visit in status %s", ErrInvalidTransition, j.Status)
		}
		vid, err := nextIDTx(tx, "visits", "v")
		if err != nil {
			return err
		}
		_, err = tx.Exec(
			"INSERT INTO visit_bookings (id, job_id, technician_id, slot_date, slot_start, slot_end, status, advance_inr, created_at_ms) VALUES (?, ?, ?, ?, ?, ?, 'booked', ?, ?)",
			vid, jobID, techID, slotDate, slotStart, slotEnd, advanceInr, nowMs,
		)
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") || strings.Contains(err.Error(), "unique") {
				return ErrSlotTaken
			}
			return err
		}
		if _, err := tx.Exec("UPDATE jobs SET status = ?, updated_at_ms = ? WHERE id = ?", string(StatusVisitBooked), nowMs, jobID); err != nil {
			return err
		}
		vb = &VisitBooking{
			ID: vid, JobID: jobID, TechnicianID: techID,
			SlotDate: slotDate, SlotStart: slotStart, SlotEnd: slotEnd,
			Status: "booked", AdvanceInr: advanceInr, CreatedAtMs: nowMs,
		}
		return appendAuditTx(tx, nowMs, jobID, j.CustomerPhone, "visit_book", "booked", "no-double-booking", vb)
	})
	return vb, err
}

// VisitsForJob returns all visit bookings for a job.
func (s *Store) VisitsForJob(jobID string) ([]VisitBooking, error) {
	rows, err := s.db.Query("SELECT id, job_id, technician_id, slot_date, slot_start, slot_end, status, advance_inr, created_at_ms FROM visit_bookings WHERE job_id = ? ORDER BY created_at_ms", jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []VisitBooking
	for rows.Next() {
		var v VisitBooking
		if err := rows.Scan(&v.ID, &v.JobID, &v.TechnicianID, &v.SlotDate, &v.SlotStart, &v.SlotEnd, &v.Status, &v.AdvanceInr, &v.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// SaveEstimate creates the next versioned estimate (est-v1, est-v2, ...).
// When revising or adding extra parts, prior estimates are marked "superseded" and prior approval is cleared.
func (s *Store) SaveEstimate(jobID, actor string, items []EstimateItem, notes, trialDate string, isExtraWork bool, nowMs int64) (*Estimate, *JobCard, error) {
	var est *Estimate
	var updatedJob *JobCard
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if j.Status == StatusDisputed {
			return ErrDisputedJob
		}
		if j.Status == StatusClosed || j.Status == StatusCancelled || j.Status == StatusHandedOver {
			return fmt.Errorf("%w: cannot submit estimate in status %s", ErrInvalidTransition, j.Status)
		}
		var maxVer int
		if err := tx.QueryRow("SELECT COALESCE(MAX(version_num), 0) FROM estimates WHERE job_id = ?", jobID).Scan(&maxVer); err != nil {
			return err
		}
		nextVerNum := maxVer + 1
		ver := fmt.Sprintf("est-v%d", nextVerNum)

		var total int64
		for i := range items {
			if items[i].Qty < 1 {
				items[i].Qty = 1
			}
			lineTotal, err := items[i].CheckedLineTotal()
			if err != nil {
				return err
			}
			if lineTotal > math.MaxInt64-total {
				return errors.New("estimate total overflows int64")
			}
			total += lineTotal
		}
		if total <= 0 {
			return errors.New("estimate total must be at least ₹1")
		}
		hash := EstimateHash(jobID, ver, total, items)
		itemsRaw, _ := json.Marshal(items)

		// Supersede any prior pending/approved estimates
		if _, err := tx.Exec("UPDATE estimates SET status = 'superseded' WHERE job_id = ? AND status IN ('pending', 'approved')", jobID); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO estimates (
			job_id, version, version_num, items_json, total_inr, total_hash, notes, trial_date, created_by, created_at_ms, status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
			jobID, ver, nextVerNum, string(itemsRaw), total, hash, notes, trialDate, actor, nowMs,
		); err != nil {
			return err
		}

		nextStatus := StatusEstimateSent
		if isExtraWork || nextVerNum > 1 && (j.Status == StatusInProgress || j.Status == StatusEstimateApproved || j.Status == StatusExtraWorkPending) {
			nextStatus = StatusExtraWorkPending
		}
		newTrialDate := j.TrialDate
		if trialDate != "" {
			newTrialDate = trialDate
		}
		// Crucial invariant: adding parts / new version INVALIDATES any prior approval!
		if _, err := tx.Exec(`UPDATE jobs SET
			status = ?, trial_date = ?, current_estimate_version = ?,
			approved_estimate_version = '', approved_total_inr = 0, approved_total_hash = '',
			estimate_total_inr = ?, updated_at_ms = ?
		WHERE id = ?`,
			string(nextStatus), newTrialDate, ver, total, nowMs, jobID,
		); err != nil {
			return err
		}

		est = &Estimate{
			JobID: jobID, Version: ver, VersionNum: nextVerNum, Items: items,
			TotalInr: total, TotalHash: hash, Notes: notes, TrialDate: trialDate,
			CreatedBy: actor, CreatedAtMs: nowMs, Status: "pending",
		}
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, actor, "estimate_submit", string(nextStatus), "exact-estimate-binding", map[string]any{
			"version": ver, "totalInr": total, "hash": hash, "isExtraWork": nextStatus == StatusExtraWorkPending,
		})
	})
	return est, updatedJob, err
}

// ApproveEstimate binds customer approval strictly to (job_id, version, exact_total_inr, hash).
func (s *Store) ApproveEstimate(jobID, customerPhone, version string, expectedTotalInr int64, nowMs int64) (*Estimate, *JobCard, error) {
	var est *Estimate
	var updatedJob *JobCard
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if NormalizePhone(j.CustomerPhone) != NormalizePhone(customerPhone) {
			return ErrUnauthorizedStaff
		}
		if j.Status == StatusDisputed {
			return ErrDisputedJob
		}
		if j.Status != StatusEstimateSent && j.Status != StatusExtraWorkPending {
			return fmt.Errorf("%w: no pending estimate in status %s", ErrInvalidTransition, j.Status)
		}
		if j.CurrentEstimateVersion != version {
			return fmt.Errorf("%w: active estimate is %s, not %s", ErrEstimateMismatch, j.CurrentEstimateVersion, version)
		}
		e, err := getEstimateTx(tx, jobID, version)
		if err != nil {
			return err
		}
		if e.Status != "pending" {
			return fmt.Errorf("%w: estimate %s is %s", ErrEstimateMismatch, version, e.Status)
		}
		if expectedTotalInr != e.TotalInr {
			return fmt.Errorf("%w: expected ₹%d, active total is ₹%d", ErrEstimateMismatch, expectedTotalInr, e.TotalInr)
		}
		recomputed := EstimateHash(jobID, version, e.TotalInr, e.Items)
		if recomputed != e.TotalHash {
			return fmt.Errorf("%w: estimate hash mismatch", ErrEstimateMismatch)
		}

		if _, err := tx.Exec("UPDATE estimates SET status = 'approved', approved_at_ms = ?, approved_by_phone = ? WHERE job_id = ? AND version = ?",
			nowMs, NormalizePhone(customerPhone), jobID, version); err != nil {
			return err
		}
		// Moves through estimate_approved directly into in_progress once customer approves exact total.
		if _, err := tx.Exec(`UPDATE jobs SET
			status = ?, approved_estimate_version = ?, approved_total_inr = ?, approved_total_hash = ?, updated_at_ms = ?
		WHERE id = ?`,
			string(StatusInProgress), version, e.TotalInr, e.TotalHash, nowMs, jobID,
		); err != nil {
			return err
		}
		e.Status = "approved"
		e.ApprovedAtMs = nowMs
		e.ApprovedByPhone = NormalizePhone(customerPhone)
		est = e
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if err := appendAuditTx(tx, nowMs, jobID, customerPhone, "estimate_approve", string(StatusEstimateApproved), "exact-estimate-binding", map[string]any{
			"version": version, "totalInr": e.TotalInr, "hash": e.TotalHash,
		}); err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, customerPhone, "work_start", string(StatusInProgress), "exact-estimate-binding", map[string]any{
			"version": version,
		})
	})
	return est, updatedJob, err
}

// DeclineEstimate records a customer declining the active estimate.
func (s *Store) DeclineEstimate(jobID, customerPhone, version string, nowMs int64) (*JobCard, error) {
	var updatedJob *JobCard
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if NormalizePhone(j.CustomerPhone) != NormalizePhone(customerPhone) {
			return ErrUnauthorizedStaff
		}
		if j.Status == StatusDisputed {
			return ErrDisputedJob
		}
		if j.Status != StatusEstimateSent && j.Status != StatusExtraWorkPending {
			return fmt.Errorf("%w: no pending estimate to decline in status %s", ErrInvalidTransition, j.Status)
		}
		if j.CurrentEstimateVersion != version {
			return ErrEstimateMismatch
		}
		e, err := getEstimateTx(tx, jobID, version)
		if err != nil {
			return err
		}
		if e.Status != "pending" {
			return fmt.Errorf("%w: estimate %s is %s", ErrEstimateMismatch, version, e.Status)
		}
		if _, err := tx.Exec("UPDATE estimates SET status = 'declined' WHERE job_id = ? AND version = ?", jobID, version); err != nil {
			return err
		}
		if _, err := tx.Exec("UPDATE jobs SET status = ?, updated_at_ms = ? WHERE id = ?", string(StatusCancelled), nowMs, jobID); err != nil {
			return err
		}
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, customerPhone, "estimate_decline", string(StatusCancelled), "exact-estimate-binding", map[string]any{"version": version})
	})
	return updatedJob, err
}

func getEstimateTx(tx *sql.Tx, jobID, version string) (*Estimate, error) {
	var e Estimate
	var itemsJSON string
	err := tx.QueryRow(`SELECT job_id, version, version_num, items_json, total_inr, total_hash, notes, trial_date,
		created_by, created_at_ms, status, approved_at_ms, approved_by_phone, reminder_sent_count, reminder_sent_at_ms
		FROM estimates WHERE job_id = ? AND version = ?`, jobID, version).Scan(
		&e.JobID, &e.Version, &e.VersionNum, &itemsJSON, &e.TotalInr, &e.TotalHash, &e.Notes, &e.TrialDate,
		&e.CreatedBy, &e.CreatedAtMs, &e.Status, &e.ApprovedAtMs, &e.ApprovedByPhone, &e.ReminderSentCount, &e.ReminderSentAtMs,
	)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(itemsJSON), &e.Items)
	return &e, nil
}

// EstimatesForJob returns all estimate versions for a job in ascending version order.
func (s *Store) EstimatesForJob(jobID string) ([]Estimate, error) {
	rows, err := s.db.Query(`SELECT job_id, version, version_num, items_json, total_inr, total_hash, notes, trial_date,
		created_by, created_at_ms, status, approved_at_ms, approved_by_phone, reminder_sent_count, reminder_sent_at_ms
		FROM estimates WHERE job_id = ? ORDER BY version_num ASC`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Estimate
	for rows.Next() {
		var e Estimate
		var itemsJSON string
		if err := rows.Scan(
			&e.JobID, &e.Version, &e.VersionNum, &itemsJSON, &e.TotalInr, &e.TotalHash, &e.Notes, &e.TrialDate,
			&e.CreatedBy, &e.CreatedAtMs, &e.Status, &e.ApprovedAtMs, &e.ApprovedByPhone, &e.ReminderSentCount, &e.ReminderSentAtMs,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(itemsJSON), &e.Items)
		out = append(out, e)
	}
	return out, rows.Err()
}

// DueEstimateReminders finds pending unapproved estimates older than cutoffMs that have received 0 reminders.
func (s *Store) DueEstimateReminders(cutoffMs int64) ([]Estimate, error) {
	rows, err := s.db.Query(`SELECT e.job_id, e.version, e.version_num, e.items_json, e.total_inr, e.total_hash, e.notes, e.trial_date,
		e.created_by, e.created_at_ms, e.status, e.approved_at_ms, e.approved_by_phone, e.reminder_sent_count, e.reminder_sent_at_ms
		FROM estimates e
		JOIN jobs j ON j.id = e.job_id
		WHERE e.status = 'pending'
		  AND e.version = j.current_estimate_version
		  AND e.reminder_sent_count = 0
		  AND e.created_at_ms <= ?
		  AND j.status IN ('estimate_sent', 'extra_work_pending')
		ORDER BY e.created_at_ms ASC`, cutoffMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Estimate
	for rows.Next() {
		var e Estimate
		var itemsJSON string
		if err := rows.Scan(
			&e.JobID, &e.Version, &e.VersionNum, &itemsJSON, &e.TotalInr, &e.TotalHash, &e.Notes, &e.TrialDate,
			&e.CreatedBy, &e.CreatedAtMs, &e.Status, &e.ApprovedAtMs, &e.ApprovedByPhone, &e.ReminderSentCount, &e.ReminderSentAtMs,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(itemsJSON), &e.Items)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ClaimEstimateReminder atomically increments reminder_sent_count from 0 -> 1 and queues the reminder outbound message.
func (s *Store) ClaimEstimateReminder(jobID, version string, msg OutboundMessage, nowMs int64) (bool, error) {
	claimed := false
	err := s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(
			"UPDATE estimates SET reminder_sent_count = 1, reminder_sent_at_ms = ? WHERE job_id = ? AND version = ? AND status = 'pending' AND reminder_sent_count = 0",
			nowMs, jobID, version,
		)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			return nil
		}
		if err := queueOutboundTx(tx, msg); err != nil {
			return err
		}
		claimed = true
		return appendAuditTx(tx, nowMs, jobID, "system", "estimate_reminder", "queued", "max-one-estimate-reminder", map[string]any{"version": version})
	})
	return claimed, err
}

// aftercareStatuses are the statuses after physical handover. "closed" is included on purpose:
// a job paid in full at handover goes straight to closed, and it still carries a warranty.
const aftercareStatuses = "('handed_over', 'closed')"

// aftercareColumn maps a reminder kind to its date column and its sent-marker column. The names
// come from this fixed switch only, never from user input, so they are safe to put into SQL.
func aftercareColumn(kind string) (dateCol, sentCol string, ok bool) {
	switch kind {
	case reminderWarranty:
		return "warranty_until", "warranty_reminder_sent_at_ms", true
	case reminderService:
		return "next_service_on", "service_reminder_sent_at_ms", true
	}
	return "", "", false
}

// JobsWithAftercareDate lists handed-over repair jobs that have a date for this reminder kind and
// have not been reminded yet. The agent then decides which are close enough to the date.
func (s *Store) JobsWithAftercareDate(kind string) ([]*JobCard, error) {
	dateCol, sentCol, ok := aftercareColumn(kind)
	if !ok {
		return nil, fmt.Errorf("unknown aftercare reminder kind %q", kind)
	}
	rows, err := s.db.Query("SELECT " + jobSelectCols + " FROM jobs WHERE mode = 'repair' AND " + dateCol +
		" <> '' AND " + sentCol + " = 0 AND status IN " + aftercareStatuses + " ORDER BY " + dateCol + ", id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*JobCard
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// ServiceReminderJobToFollow returns the customer's job whose service reminder was sent at or
// after sinceMs and has not yet been answered by a follow-up job card. "Not yet answered" keeps it
// to one owner prompt per reminder: a second message from the same customer is an ordinary intake.
func (s *Store) ServiceReminderJobToFollow(phone string, sinceMs int64) (*JobCard, error) {
	j, err := scanJob(s.db.QueryRow("SELECT "+jobSelectCols+" FROM jobs WHERE customer_phone = ? AND service_reminder_sent_at_ms >= ? AND service_reminder_sent_at_ms > 0"+
		" AND NOT EXISTS (SELECT 1 FROM jobs f WHERE f.follows_job_id = jobs.id)"+
		" ORDER BY service_reminder_sent_at_ms DESC LIMIT 1", NormalizePhone(phone), sinceMs))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrJobNotFound
	}
	return j, err
}

// SlotBooked reports whether a technician already has an active booking at that date and time.
// It lets the owner button probe for a free slot without triggering BookVisit's "slot taken"
// message to a customer.
func (s *Store) SlotBooked(techID, slotDate, slotStart string) bool {
	var n int
	_ = s.db.QueryRow("SELECT count(*) FROM visit_bookings WHERE technician_id = ? AND slot_date = ? AND slot_start = ? AND status = 'booked'", techID, slotDate, slotStart).Scan(&n)
	return n > 0
}

// LatestWarrantyJob returns the customer's most recent handed-over repair job that carries a
// warranty date, or ErrJobNotFound. "Latest" is by handover time because that is when the
// warranty started.
func (s *Store) LatestWarrantyJob(phone string) (*JobCard, error) {
	j, err := scanJob(s.db.QueryRow("SELECT "+jobSelectCols+" FROM jobs WHERE customer_phone = ? AND mode = 'repair' AND warranty_until <> '' AND status IN "+
		aftercareStatuses+" ORDER BY handover_at_ms DESC, id DESC LIMIT 1", NormalizePhone(phone)))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrJobNotFound
	}
	return j, err
}

// ClaimAftercareReminder is the at-most-once gate, same pattern as ClaimEstimateReminder: flip the
// sent marker from 0 and queue the message in ONE transaction. A second tick, a restart or a crash
// in between finds the marker already set (or nothing queued) and never sends a duplicate. The
// status is re-checked here so a dispute raised since the list was read blocks the reminder.
func (s *Store) ClaimAftercareReminder(jobID, kind string, msg OutboundMessage, nowMs int64) (bool, error) {
	_, sentCol, ok := aftercareColumn(kind)
	if !ok {
		return false, fmt.Errorf("unknown aftercare reminder kind %q", kind)
	}
	claimed := false
	err := s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec("UPDATE jobs SET "+sentCol+" = ? WHERE id = ? AND "+sentCol+" = 0 AND status IN "+aftercareStatuses, nowMs, jobID)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		if err := queueOutboundTx(tx, msg); err != nil {
			return err
		}
		claimed = true
		return appendAuditTx(tx, nowMs, jobID, "system", kind+"_reminder", "queued", "max-one-aftercare-reminder-per-kind", map[string]any{"kind": kind})
	})
	return claimed, err
}

// SaveDiscount persists a discount deal on the job card.
func (s *Store) SaveDiscount(jobID string, deal discounts.Deal, nowMs int64) error {
	raw, _ := json.Marshal(deal)
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("UPDATE jobs SET discount_json = ?, updated_at_ms = ? WHERE id = ?", string(raw), nowMs, jobID); err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, deal.By, discounts.Action, deal.State, discounts.RuleID, deal)
	})
}

// MarkReadyAndQueueNotice atomically transitions a job to ready_for_trial or ready_for_pickup
// AND enqueues the idempotent outbound notice in ONE SQLite transaction (crash-safe at-most-once).
func (s *Store) MarkReadyAndQueueNotice(jobID, actor string, target JobStatus, notice *OutboundMessage, nowMs int64) (*JobCard, error) {
	var updatedJob *JobCard
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if j.Status == StatusDisputed {
			return ErrDisputedJob
		}
		if j.Status == StatusExtraWorkPending || j.Status == StatusEstimateSent {
			return fmt.Errorf("%w: pending estimate %s must be approved before marking ready", ErrInvalidTransition, j.CurrentEstimateVersion)
		}
		if target == StatusReadyForTrial {
			if j.Mode != ModeAlteration {
				return fmt.Errorf("%w: ready_for_trial is only for alteration mode", ErrInvalidTransition)
			}
			if j.Status != StatusInProgress && j.Status != StatusEstimateApproved && j.Status != StatusIntake {
				return fmt.Errorf("%w: cannot mark ready_for_trial from %s", ErrInvalidTransition, j.Status)
			}
		} else if target == StatusReadyForPickup {
			if j.Status != StatusInProgress && j.Status != StatusEstimateApproved && j.Status != StatusReadyForTrial {
				return fmt.Errorf("%w: cannot mark ready_for_pickup from %s", ErrInvalidTransition, j.Status)
			}
		} else {
			return fmt.Errorf("%w: unexpected target %s", ErrInvalidTransition, target)
		}

		if _, err := tx.Exec("UPDATE jobs SET status = ?, updated_at_ms = ? WHERE id = ?", string(target), nowMs, jobID); err != nil {
			return err
		}
		if notice != nil {
			if err := queueOutboundTx(tx, *notice); err != nil {
				return err
			}
		}
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, actor, "mark_"+string(target), string(target), "staff-gated-readiness", map[string]any{
			"actor": actor, "target": target,
		})
	})
	return updatedJob, err
}

// RecordHandover records physical handover separately from payment settlement.
// after carries the warranty and next-service dates (empty strings when the shop has no aftercare);
// they are written in the SAME transaction as the status change so a crash can never leave a
// handed-over job without its dates.
func (s *Store) RecordHandover(jobID, actor string, nowMs int64, after AftercareDates) (*JobCard, int64, error) {
	var updatedJob *JobCard
	var balanceInr int64
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if j.Status == StatusDisputed {
			return ErrDisputedJob
		}
		if j.Status != StatusReadyForPickup && j.Status != StatusReadyForTrial && j.Status != StatusInProgress {
			return fmt.Errorf("%w: cannot record handover from status %s", ErrInvalidTransition, j.Status)
		}
		paid, refunded, err := verifiedTotalsTx(tx, jobID)
		if err != nil {
			return err
		}
		netPaid := paid - refunded
		balanceInr = max(j.ApprovedTotalInr-netPaid, 0)

		// Handover is ALWAYS recorded separately from payment; status becomes handed_over
		// (moves to closed only when balance is explicitly settled and verified).
		nextStatus := StatusHandedOver
		if j.ApprovedTotalInr > 0 && balanceInr == 0 {
			nextStatus = StatusClosed
		}
		if _, err := tx.Exec("UPDATE jobs SET status = ?, handover_at_ms = ?, handover_by = ?, updated_at_ms = ? WHERE id = ?",
			string(nextStatus), nowMs, actor, nowMs, jobID); err != nil {
			return err
		}
		if after.WarrantyUntil != "" || after.NextServiceOn != "" {
			if _, err := tx.Exec("UPDATE jobs SET warranty_until = ?, next_service_on = ? WHERE id = ?",
				after.WarrantyUntil, after.NextServiceOn, jobID); err != nil {
				return err
			}
		}
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, actor, "handover", string(nextStatus), "handover-separate-from-payment", map[string]any{
			"handoverBy": actor, "balanceInr": balanceInr,
		})
	})
	return updatedJob, balanceInr, err
}

// RecordVerifiedPayment saves a verified payment record (owner-marked UPI/cash or gateway-verified).
func (s *Store) RecordVerifiedPayment(jobID, kind, method, ref, verifiedBy string, amountInr, nowMs int64) (*PaymentRecord, int64, error) {
	if amountInr <= 0 {
		return nil, 0, errors.New("payment amount must be positive whole rupees")
	}
	var rec *PaymentRecord
	var remaining int64
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		pid, err := nextIDTx(tx, "payments", "pay")
		if err != nil {
			return err
		}
		_, err = tx.Exec(
			"INSERT INTO payments (id, job_id, kind, amount_inr, method, reference, verified_by, verified, created_at_ms) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?)",
			pid, jobID, kind, amountInr, method, ref, verifiedBy, nowMs,
		)
		if err != nil {
			return err
		}
		paid, refunded, err := verifiedTotalsTx(tx, jobID)
		if err != nil {
			return err
		}
		remaining = max(j.ApprovedTotalInr-(paid-refunded), 0)
		// If job was already handed over and not disputed, settling full balance closes it.
		if j.Status == StatusHandedOver && j.ApprovedTotalInr > 0 && remaining == 0 {
			if _, err := tx.Exec("UPDATE jobs SET status = ?, updated_at_ms = ? WHERE id = ?", string(StatusClosed), nowMs, jobID); err != nil {
				return err
			}
		}
		rec = &PaymentRecord{
			ID: pid, JobID: jobID, Kind: kind, AmountInr: amountInr,
			Method: method, Reference: ref, VerifiedBy: verifiedBy, Verified: true, CreatedAtMs: nowMs,
		}
		return appendAuditTx(tx, nowMs, jobID, verifiedBy, "payment_verified", "recorded", "payment-truth", map[string]any{
			"paymentId": pid, "kind": kind, "amountInr": amountInr, "method": method, "remainingInr": remaining,
		})
	})
	return rec, remaining, err
}

// RecordPaymentClaim saves an unverified customer "I paid" claim (NEVER alters verified balance).
func (s *Store) RecordPaymentClaim(jobID, customerPhone, note, photoRef string, nowMs int64) (*PaymentClaim, error) {
	var claim *PaymentClaim
	err := s.inTx(func(tx *sql.Tx) error {
		if _, err := getJobTx(tx, jobID); err != nil {
			return err
		}
		cid, err := nextIDTx(tx, "claims", "clm")
		if err != nil {
			return err
		}
		if _, err := tx.Exec(
			"INSERT INTO payment_claims (id, job_id, customer_phone, note, photo_ref, created_at_ms) VALUES (?, ?, ?, ?, ?, ?)",
			cid, jobID, NormalizePhone(customerPhone), note, photoRef, nowMs,
		); err != nil {
			return err
		}
		claim = &PaymentClaim{
			ID: cid, JobID: jobID, CustomerPhone: NormalizePhone(customerPhone),
			Note: note, PhotoRef: photoRef, CreatedAtMs: nowMs,
		}
		return appendAuditTx(tx, nowMs, jobID, customerPhone, "payment_claim", "unverified_alerted_owner", "payment-truth", claim)
	})
	return claim, err
}

func verifiedTotalsTx(tx *sql.Tx, jobID string) (paidInr, refundedInr int64, err error) {
	if err = tx.QueryRow("SELECT COALESCE(SUM(amount_inr), 0) FROM payments WHERE job_id = ? AND verified = 1", jobID).Scan(&paidInr); err != nil {
		return
	}
	err = tx.QueryRow("SELECT COALESCE(SUM(amount_inr), 0) FROM refunds WHERE job_id = ? AND status = 'completed'", jobID).Scan(&refundedInr)
	return
}

// VerifiedBalance returns (verifiedPaidInr, refundedInr, remainingBalanceInr) for a job.
func (s *Store) VerifiedBalance(jobID string) (paidInr, refundedInr, remainingInr int64, err error) {
	j, err := s.GetJob(jobID)
	if err != nil {
		return 0, 0, 0, err
	}
	if err := s.db.QueryRow("SELECT COALESCE(SUM(amount_inr), 0) FROM payments WHERE job_id = ? AND verified = 1", jobID).Scan(&paidInr); err != nil {
		return 0, 0, 0, err
	}
	if err := s.db.QueryRow("SELECT COALESCE(SUM(amount_inr), 0) FROM refunds WHERE job_id = ? AND status = 'completed'", jobID).Scan(&refundedInr); err != nil {
		return 0, 0, 0, err
	}
	totalDue := j.ApprovedTotalInr
	if totalDue == 0 {
		totalDue = j.EstimateTotalInr
	}
	remainingInr = max(totalDue-(paidInr-refundedInr), 0)
	return paidInr, refundedInr, remainingInr, nil
}

// PaymentsForJob returns verified payment records for a job.
func (s *Store) PaymentsForJob(jobID string) ([]PaymentRecord, error) {
	rows, err := s.db.Query("SELECT id, job_id, kind, amount_inr, method, reference, verified_by, verified, created_at_ms FROM payments WHERE job_id = ? ORDER BY created_at_ms", jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PaymentRecord
	for rows.Next() {
		var p PaymentRecord
		var v int
		if err := rows.Scan(&p.ID, &p.JobID, &p.Kind, &p.AmountInr, &p.Method, &p.Reference, &p.VerifiedBy, &v, &p.CreatedAtMs); err != nil {
			return nil, err
		}
		p.Verified = v == 1
		out = append(out, p)
	}
	return out, rows.Err()
}

// ClaimsForJob returns unverified payment claims for a job.
func (s *Store) ClaimsForJob(jobID string) ([]PaymentClaim, error) {
	rows, err := s.db.Query("SELECT id, job_id, customer_phone, note, photo_ref, created_at_ms FROM payment_claims WHERE job_id = ? ORDER BY created_at_ms", jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PaymentClaim
	for rows.Next() {
		var c PaymentClaim
		if err := rows.Scan(&c.ID, &c.JobID, &c.CustomerPhone, &c.Note, &c.PhotoRef, &c.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// SaveRefund persists a completed or held_for_approval refund after verifying it never exceeds paid amount.
func (s *Store) SaveRefund(jobID, paymentID, status, requestedBy, reason string, amountInr, nowMs int64) (*RefundRecord, error) {
	if amountInr <= 0 {
		return nil, errors.New("refund amount must be positive whole rupees")
	}
	var rr *RefundRecord
	err := s.inTx(func(tx *sql.Tx) error {
		if _, err := getJobTx(tx, jobID); err != nil {
			return err
		}
		paid, refunded, err := verifiedTotalsTx(tx, jobID)
		if err != nil {
			return err
		}
		if paymentID == "" {
			_ = tx.QueryRow("SELECT id FROM payments WHERE job_id = ? AND verified = 1 ORDER BY created_at_ms ASC LIMIT 1", jobID).Scan(&paymentID)
		}
		if amountInr > paid-refunded {
			return fmt.Errorf("%w: requested ₹%d but remaining paid is ₹%d", ErrRefundExceedsPaid, amountInr, paid-refunded)
		}
		rid, err := nextIDTx(tx, "refunds", "ref")
		if err != nil {
			return err
		}
		code := RefundApprovalCode(jobID, paymentID, amountInr)
		hash := RefundApprovalHash(jobID, paymentID, amountInr)
		completedAt := int64(0)
		if status == "completed" {
			completedAt = nowMs
		}
		if _, err := tx.Exec(`INSERT INTO refunds (
			id, job_id, payment_id, amount_inr, status, approval_code, approval_hash, requested_by, reason, created_at_ms, completed_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			rid, jobID, paymentID, amountInr, status, code, hash, requestedBy, reason, nowMs, completedAt,
		); err != nil {
			return err
		}
		rr = &RefundRecord{
			ID: rid, JobID: jobID, PaymentID: paymentID, AmountInr: amountInr,
			Status: status, ApprovalCode: code, ApprovalHash: hash,
			RequestedBy: requestedBy, Reason: reason, CreatedAtMs: nowMs, CompletedAtMs: completedAt,
		}
		return appendAuditTx(tx, nowMs, jobID, requestedBy, "refund_request", status, "refund-cap-and-limit", map[string]any{
			"refundId": rid, "amountInr": amountInr, "status": status, "approvalCode": code,
		})
	})
	return rr, err
}

// CompleteHeldRefund releases a held refund once owner supplies the exact bound approval code.
func (s *Store) CompleteHeldRefund(refundID, ownerPhone, code string, nowMs int64) (*RefundRecord, error) {
	var rr *RefundRecord
	err := s.inTx(func(tx *sql.Tx) error {
		var r RefundRecord
		err := tx.QueryRow(`SELECT id, job_id, payment_id, amount_inr, status, approval_code, approval_hash,
			requested_by, approved_by, reason, created_at_ms, completed_at_ms FROM refunds WHERE id = ?`, refundID).Scan(
			&r.ID, &r.JobID, &r.PaymentID, &r.AmountInr, &r.Status, &r.ApprovalCode, &r.ApprovalHash,
			&r.RequestedBy, &r.ApprovedBy, &r.Reason, &r.CreatedAtMs, &r.CompletedAtMs,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return errors.New("refund not found")
		}
		if err != nil {
			return err
		}
		if r.Status != "held_for_approval" {
			return fmt.Errorf("refund %s is already %s", r.ID, r.Status)
		}
		expectedHash := RefundApprovalHash(r.JobID, r.PaymentID, r.AmountInr)
		givenCode := strings.ToUpper(strings.TrimSpace(code))
		if subtle.ConstantTimeCompare([]byte(givenCode), []byte(r.ApprovalCode)) != 1 ||
			subtle.ConstantTimeCompare([]byte(expectedHash), []byte(r.ApprovalHash)) != 1 {
			return ErrInvalidApproval
		}
		paid, refunded, err := verifiedTotalsTx(tx, r.JobID)
		if err != nil {
			return err
		}
		if r.AmountInr > paid-refunded {
			return ErrRefundExceedsPaid
		}
		if _, err := tx.Exec("UPDATE refunds SET status = 'completed', approved_by = ?, completed_at_ms = ? WHERE id = ?",
			NormalizePhone(ownerPhone), nowMs, r.ID); err != nil {
			return err
		}
		r.Status = "completed"
		r.ApprovedBy = NormalizePhone(ownerPhone)
		r.CompletedAtMs = nowMs
		rr = &r
		return appendAuditTx(tx, nowMs, r.JobID, ownerPhone, "refund_approve", "completed", "refund-cap-and-limit", map[string]any{
			"refundId": r.ID, "amountInr": r.AmountInr, "code": r.ApprovalCode,
		})
	})
	return rr, err
}

// RefundsForJob lists all refunds for a job.
func (s *Store) RefundsForJob(jobID string) ([]RefundRecord, error) {
	rows, err := s.db.Query(`SELECT id, job_id, payment_id, amount_inr, status, approval_code, approval_hash,
		requested_by, approved_by, reason, created_at_ms, completed_at_ms FROM refunds WHERE job_id = ? ORDER BY created_at_ms`, jobID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RefundRecord
	for rows.Next() {
		var r RefundRecord
		if err := rows.Scan(&r.ID, &r.JobID, &r.PaymentID, &r.AmountInr, &r.Status, &r.ApprovalCode, &r.ApprovalHash,
			&r.RequestedBy, &r.ApprovedBy, &r.Reason, &r.CreatedAtMs, &r.CompletedAtMs); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SetDisputed transitions any open job into StatusDisputed; stays open until owner explicitly resolves.
func (s *Store) SetDisputed(jobID, actor, reason string, nowMs int64) (*JobCard, error) {
	var updatedJob *JobCard
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if j.Status == StatusDisputed {
			updatedJob = j
			return nil
		}
		if j.Status == StatusClosed || j.Status == StatusCancelled {
			return fmt.Errorf("%w: cannot dispute a %s job", ErrInvalidTransition, j.Status)
		}
		if _, err := tx.Exec(`UPDATE jobs SET
			prev_status_before_dispute = ?, status = ?, dispute_reason = ?, disputed_at_ms = ?, updated_at_ms = ?
		WHERE id = ?`, string(j.Status), string(StatusDisputed), reason, nowMs, nowMs, jobID); err != nil {
			return err
		}
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, actor, "dispute_open", string(StatusDisputed), "disputed-jobs-stay-open", map[string]any{
			"reason": reason, "prevStatus": j.Status,
		})
	})
	return updatedJob, err
}

// ResolveDispute lets ONLY the owner resolve a disputed job into an explicit next status.
func (s *Store) ResolveDispute(jobID, ownerPhone, resolution string, nextStatus JobStatus, nowMs int64) (*JobCard, error) {
	var updatedJob *JobCard
	err := s.inTx(func(tx *sql.Tx) error {
		j, err := getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		if j.Status != StatusDisputed {
			return fmt.Errorf("%w: job %s is not disputed", ErrInvalidTransition, jobID)
		}
		if nextStatus == "" {
			nextStatus = j.PrevStatusBeforeDisput
			if nextStatus == "" {
				nextStatus = StatusInProgress
			}
		}
		if nextStatus == StatusDisputed {
			return fmt.Errorf("%w: next status cannot be disputed", ErrInvalidTransition)
		}
		if _, err := tx.Exec(`UPDATE jobs SET
			status = ?, dispute_resolved_by = ?, dispute_resolved_at_ms = ?, updated_at_ms = ?
		WHERE id = ?`, string(nextStatus), NormalizePhone(ownerPhone), nowMs, nowMs, jobID); err != nil {
			return err
		}
		updatedJob, err = getJobTx(tx, jobID)
		if err != nil {
			return err
		}
		return appendAuditTx(tx, nowMs, jobID, ownerPhone, "dispute_resolve", string(nextStatus), "disputed-jobs-stay-open", map[string]any{
			"resolution": resolution, "nextStatus": nextStatus,
		})
	})
	return updatedJob, err
}

// ---- Idempotent crash-safe outbound queue ----

func queueOutboundTx(tx *sql.Tx, m OutboundMessage) error {
	btnJSON := "[]"
	if len(m.Buttons) > 0 {
		b, _ := json.Marshal(m.Buttons)
		btnJSON = string(b)
	}
	if m.Status == "" {
		m.Status = "queued"
	}
	_, err := tx.Exec(`INSERT OR IGNORE INTO outbound_messages (
		idempotency_key, job_id, recipient, kind, language, body, buttons_json, status, created_at_ms, sent_at_ms
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.IdempotencyKey, m.JobID, NormalizePhone(m.Recipient), m.Kind, m.Language, m.Body, btnJSON, m.Status, m.CreatedAtMs, m.SentAtMs,
	)
	return err
}

// QueueOutbound inserts an outbound message idempotently (returns true if newly inserted).
func (s *Store) QueueOutbound(m OutboundMessage) (bool, error) {
	inserted := false
	err := s.inTx(func(tx *sql.Tx) error {
		btnJSON := "[]"
		if len(m.Buttons) > 0 {
			b, _ := json.Marshal(m.Buttons)
			btnJSON = string(b)
		}
		if m.Status == "" {
			m.Status = "queued"
		}
		res, err := tx.Exec(`INSERT OR IGNORE INTO outbound_messages (
			idempotency_key, job_id, recipient, kind, language, body, buttons_json, status, created_at_ms, sent_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.IdempotencyKey, m.JobID, NormalizePhone(m.Recipient), m.Kind, m.Language, m.Body, btnJSON, m.Status, m.CreatedAtMs, m.SentAtMs,
		)
		if err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		inserted = n > 0
		return nil
	})
	return inserted, err
}

// PendingOutbound returns all outbound messages with status='queued' in FIFO order.
func (s *Store) PendingOutbound() ([]OutboundMessage, error) {
	return s.listOutbound("WHERE status = 'queued' ORDER BY created_at_ms ASC, idempotency_key ASC")
}

// AllOutbound returns all outbound messages (queued, sent, failed).
func (s *Store) AllOutbound() ([]OutboundMessage, error) {
	return s.listOutbound("ORDER BY created_at_ms ASC, idempotency_key ASC")
}

func (s *Store) listOutbound(where string) ([]OutboundMessage, error) {
	rows, err := s.db.Query("SELECT idempotency_key, job_id, recipient, kind, language, body, buttons_json, status, created_at_ms, sent_at_ms FROM outbound_messages " + where)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboundMessage
	for rows.Next() {
		var m OutboundMessage
		var btnJSON string
		if err := rows.Scan(&m.IdempotencyKey, &m.JobID, &m.Recipient, &m.Kind, &m.Language, &m.Body, &btnJSON, &m.Status, &m.CreatedAtMs, &m.SentAtMs); err != nil {
			return nil, err
		}
		if btnJSON != "" && btnJSON != "[]" {
			_ = json.Unmarshal([]byte(btnJSON), &m.Buttons)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MarkOutboundSent marks an idempotency-keyed outbound message as sent.
func (s *Store) MarkOutboundSent(key string, sentAtMs int64) error {
	_, err := s.db.Exec("UPDATE outbound_messages SET status = 'sent', sent_at_ms = ? WHERE idempotency_key = ?", sentAtMs, key)
	return err
}

// MarkOutboundBlocked marks an outbound message as blocked (e.g. customer sent STOP after it was queued).
func (s *Store) MarkOutboundBlocked(key string) error {
	_, err := s.db.Exec("UPDATE outbound_messages SET status = 'blocked' WHERE idempotency_key = ?", key)
	return err
}
