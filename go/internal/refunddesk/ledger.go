package refunddesk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

const (
	ActionRefund = "refund"
	ActionCredit = "credit"

	ActionStatusPendingReconciliation = "pending_reconciliation"
	ActionStatusSucceeded             = "succeeded"
	ActionStatusFailedConfirmed       = "failed_confirmed"
)

var (
	// ErrUpstreamUnavailable indicates the billing/order lookup could not be reached.
	ErrUpstreamUnavailable = errors.New("upstream billing lookup unavailable")
	// ErrOrderNotFound indicates the order does not exist in upstream billing.
	ErrOrderNotFound = errors.New("order not found in upstream billing")
	// ErrLostAcknowledgement indicates the payout request was sent but the gateway reply was lost.
	ErrLostAcknowledgement = errors.New("lost acknowledgement from payment gateway; outcome unknown")
	// ErrUpstreamRejected indicates the gateway definitively rejected the payout before moving money.
	ErrUpstreamRejected = errors.New("payment gateway rejected payout")
)

// UpstreamOrderState is the ground-truth payment & prior-action state read from
// the connected billing/order system (or stand-in/imported payout log).
type UpstreamOrderState struct {
	OrderID            string   `json:"order_id"`
	Currency           string   `json:"currency"`
	PaidMinor          int64    `json:"paid_minor"`
	PurchasedAtMs      int64    `json:"purchased_at_ms"`
	PlanTier           string   `json:"plan_tier"`
	RefundedMinor      int64    `json:"refunded_minor"`
	CreditedMinor      int64    `json:"credited_minor"`
	ExternalRefundRefs []string `json:"external_refund_refs,omitempty"`
	ExternalCreditRefs []string `json:"external_credit_refs,omitempty"`
}

// BillingLookup reads authoritative prior payment/refund/credit state from the
// upstream billing system before any evaluation or payout.
type BillingLookup interface {
	LookupOrder(ctx context.Context, orderID, ticketID string) (UpstreamOrderState, error)
}

// PayoutRequest is the deterministic call sent to the upstream payment/credit
// provider (or through geo-guard).
type PayoutRequest struct {
	IdempotencyKey string `json:"idempotency_key"`
	TicketID       string `json:"ticket_id"`
	OrderID        string `json:"order_id"`
	Action         string `json:"action"` // "refund" | "credit"
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	Reason         string `json:"reason"`
	PolicyHash     string `json:"policy_hash"`
	RequestedBy    string `json:"requested_by"`
	ApprovalID     string `json:"approval_id,omitempty"`
}

// PayoutReceipt is returned by PayoutExecutor when an upstream payout succeeds.
type PayoutReceipt struct {
	UpstreamRef string `json:"upstream_ref"`
	Status      string `json:"status"`
}

// PayoutExecutor performs the actual refund or store-credit call.
type PayoutExecutor interface {
	ExecutePayout(ctx context.Context, req PayoutRequest) (PayoutReceipt, error)
}

// ActionRecord is one row in the SQLite action ledger.
type ActionRecord struct {
	IdempotencyKey string `json:"idempotency_key"`
	TicketID       string `json:"ticket_id"`
	OrderID        string `json:"order_id"`
	Action         string `json:"action"`
	AmountMinor    int64  `json:"amount_minor"`
	Currency       string `json:"currency"`
	PolicyID       string `json:"policy_id"`
	PolicyVersion  string `json:"policy_version"`
	PolicyHash     string `json:"policy_hash"`
	Status         string `json:"status"`
	UpstreamRef    string `json:"upstream_ref,omitempty"`
	RequestedBy    string `json:"requested_by"`
	ApprovalID     string `json:"approval_id,omitempty"`
	ErrorMessage   string `json:"error_message,omitempty"`
	CreatedAtMs    int64  `json:"created_at_ms"`
	UpdatedAtMs    int64  `json:"updated_at_ms"`
}

// AuditEvent is an append-only audit line attached to a ticket's dossier.
type AuditEvent struct {
	Seq       int64           `json:"seq"`
	TicketID  string          `json:"ticket_id"`
	OrderID   string          `json:"order_id"`
	EventType string          `json:"event_type"`
	Actor     string          `json:"actor"`
	Detail    json.RawMessage `json:"detail"`
	AtMs      int64           `json:"at_ms"`
}

// ActionSummary merges upstream billing truth and local SQLite ledger records
// for an (order_id, ticket_id) pair.
type ActionSummary struct {
	OrderPaidMinor           int64          `json:"order_paid_minor"`
	AlreadyRefundedMinor     int64          `json:"already_refunded_minor"`
	AlreadyCreditedMinor     int64          `json:"already_credited_minor"`
	RemainingRefundableMinor int64          `json:"remaining_refundable_minor"`
	TicketHasRefund          bool           `json:"ticket_has_refund"`
	TicketHasCredit          bool           `json:"ticket_has_credit"`
	ExternalRefundDetected   bool           `json:"external_refund_detected"`
	PendingReconciliationKey string         `json:"pending_reconciliation_key,omitempty"`
	LocalActions             []ActionRecord `json:"local_actions"`
}

// Ledger is the SQLite-backed crash-safe store for policies, actions, approvals,
// evaluations, and audit events.
type Ledger struct {
	db   *sql.DB
	File string
	mu   sync.Mutex
}

type sqlExec interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// OpenLedger opens (or creates) <dataDir>/refund-desk.db with WAL + FULL sync.
// Pass ":memory:" to open an in-memory SQLite database for tests.
func OpenLedger(dataDir string) (*Ledger, error) {
	var dsn, file string
	if dataDir == ":memory:" {
		dsn = "file::memory:?_txlock=immediate"
		file = ":memory:"
	} else {
		if err := os.MkdirAll(dataDir, 0o700); err != nil {
			return nil, fmt.Errorf("create data dir %s: %w", dataDir, err)
		}
		file = filepath.Join(dataDir, "refund-desk.db")
		dsn = "file:" + file + "?_txlock=immediate"
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// Single connection serializes writers cleanly without SQLITE_BUSY races.
	db.SetMaxOpenConns(1)

	if file != ":memory:" {
		var mode string
		if err := db.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil || strings.ToLower(mode) != "wal" {
			_ = db.Close()
			return nil, fmt.Errorf("sqlite WAL failed for %s (mode=%q, err=%v)", file, mode, err)
		}
		if _, err := db.Exec("PRAGMA synchronous = FULL"); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec("PRAGMA busy_timeout = 5000"); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		_ = db.Close()
		return nil, err
	}

	l := &Ledger{db: db, File: file}
	if err := l.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return l, nil
}

// Close closes the underlying SQLite database.
func (l *Ledger) Close() error {
	if l == nil || l.db == nil {
		return nil
	}
	return l.db.Close()
}

func (l *Ledger) inTx(work func(x sqlExec) error) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	tx, err := l.db.Begin()
	if err != nil {
		return err
	}
	if err := work(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

func (l *Ledger) migrate() error {
	const schema = `
	CREATE TABLE IF NOT EXISTS policies (
		policy_id TEXT NOT NULL,
		version TEXT NOT NULL,
		effective_from_ms INTEGER NOT NULL,
		effective_to_ms INTEGER,
		return_window_days INTEGER NOT NULL,
		auto_cap_minor INTEGER NOT NULL,
		currency TEXT NOT NULL,
		eligible_reasons_json TEXT NOT NULL,
		non_refundable_tiers_json TEXT NOT NULL,
		allow_split INTEGER NOT NULL DEFAULT 0,
		markdown_body TEXT NOT NULL DEFAULT '',
		source_file TEXT NOT NULL DEFAULT '',
		sha256 TEXT NOT NULL,
		PRIMARY KEY (policy_id, version)
	);

	CREATE TABLE IF NOT EXISTS actions (
		idempotency_key TEXT PRIMARY KEY,
		ticket_id TEXT NOT NULL,
		order_id TEXT NOT NULL,
		action TEXT NOT NULL,
		amount_minor INTEGER NOT NULL,
		currency TEXT NOT NULL,
		policy_id TEXT NOT NULL,
		policy_version TEXT NOT NULL,
		policy_hash TEXT NOT NULL,
		status TEXT NOT NULL,
		upstream_ref TEXT NOT NULL DEFAULT '',
		requested_by TEXT NOT NULL,
		approval_id TEXT NOT NULL DEFAULT '',
		error_message TEXT NOT NULL DEFAULT '',
		created_at_ms INTEGER NOT NULL,
		updated_at_ms INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_actions_ticket ON actions(ticket_id);
	CREATE INDEX IF NOT EXISTS idx_actions_order ON actions(order_id);

	CREATE TABLE IF NOT EXISTS approvals (
		approval_id TEXT PRIMARY KEY,
		payload_hash TEXT NOT NULL,
		ticket_id TEXT NOT NULL,
		order_id TEXT NOT NULL,
		action TEXT NOT NULL,
		amount_minor INTEGER NOT NULL,
		currency TEXT NOT NULL,
		policy_hash TEXT NOT NULL,
		requested_by TEXT NOT NULL,
		reviewer_id TEXT NOT NULL DEFAULT '',
		decision TEXT NOT NULL,
		note TEXT NOT NULL DEFAULT '',
		created_at_ms INTEGER NOT NULL,
		decided_at_ms INTEGER NOT NULL DEFAULT 0,
		expires_at_ms INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_approvals_ticket ON approvals(ticket_id);
	CREATE INDEX IF NOT EXISTS idx_approvals_hash ON approvals(payload_hash);

	CREATE TABLE IF NOT EXISTS evaluations (
		eval_id TEXT PRIMARY KEY,
		ticket_id TEXT NOT NULL,
		order_id TEXT NOT NULL,
		created_at_ms INTEGER NOT NULL,
		payload_json TEXT NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_evaluations_ticket ON evaluations(ticket_id, created_at_ms DESC);

	CREATE TABLE IF NOT EXISTS audit_events (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		ticket_id TEXT NOT NULL,
		order_id TEXT NOT NULL,
		event_type TEXT NOT NULL,
		actor TEXT NOT NULL,
		detail_json TEXT NOT NULL,
		at_ms INTEGER NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_audit_ticket ON audit_events(ticket_id, seq ASC);
	`
	_, err := l.db.Exec(schema)
	return err
}

// IdempotencyKey builds the deterministic key for an action on (order_id, ticket_id).
// For refunds this is strictly "refund:<order_id>:<ticket_id>".
func IdempotencyKey(action, orderID, ticketID string) string {
	return fmt.Sprintf("%s:%s:%s", strings.ToLower(strings.TrimSpace(action)), strings.TrimSpace(orderID), strings.TrimSpace(ticketID))
}

func scanActionRow(r rowScanner) (ActionRecord, error) {
	var a ActionRecord
	err := r.Scan(
		&a.IdempotencyKey, &a.TicketID, &a.OrderID, &a.Action,
		&a.AmountMinor, &a.Currency, &a.PolicyID, &a.PolicyVersion, &a.PolicyHash,
		&a.Status, &a.UpstreamRef, &a.RequestedBy, &a.ApprovalID, &a.ErrorMessage,
		&a.CreatedAtMs, &a.UpdatedAtMs,
	)
	return a, err
}

func queryActions(x sqlExec, where string, args ...any) ([]ActionRecord, error) {
	rows, err := x.Query(`
		SELECT idempotency_key, ticket_id, order_id, action,
		       amount_minor, currency, policy_id, policy_version, policy_hash,
		       status, upstream_ref, requested_by, approval_id, error_message,
		       created_at_ms, updated_at_ms
		FROM actions
		WHERE `+where+`
		ORDER BY created_at_ms ASC, idempotency_key ASC
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ActionRecord, 0)
	for rows.Next() {
		a, err := scanActionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// ActionsByTicket returns all ledger action records for a ticket.
func (l *Ledger) ActionsByTicket(ticketID string) ([]ActionRecord, error) {
	return queryActions(l.db, "ticket_id = ?", ticketID)
}

// ActionsByOrder returns all ledger action records for an order.
func (l *Ledger) ActionsByOrder(orderID string) ([]ActionRecord, error) {
	return queryActions(l.db, "order_id = ?", orderID)
}

// GetAction returns a single action by idempotency key.
func (l *Ledger) GetAction(idemKey string) (ActionRecord, bool, error) {
	row := l.db.QueryRow(`
		SELECT idempotency_key, ticket_id, order_id, action,
		       amount_minor, currency, policy_id, policy_version, policy_hash,
		       status, upstream_ref, requested_by, approval_id, error_message,
		       created_at_ms, updated_at_ms
		FROM actions
		WHERE idempotency_key = ?
	`, idemKey)
	a, err := scanActionRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return ActionRecord{}, false, nil
	}
	if err != nil {
		return ActionRecord{}, false, err
	}
	return a, true, nil
}

// computeSummary merges upstream billing totals with local SQLite actions without
// double-counting actions already reflected in upstream refs.
func computeSummary(order UpstreamOrderState, orderActions []ActionRecord, ticketID string) ActionSummary {
	knownRefundRefs := make(map[string]struct{}, len(order.ExternalRefundRefs))
	for _, ref := range order.ExternalRefundRefs {
		if ref != "" {
			knownRefundRefs[ref] = struct{}{}
		}
	}
	knownCreditRefs := make(map[string]struct{}, len(order.ExternalCreditRefs))
	for _, ref := range order.ExternalCreditRefs {
		if ref != "" {
			knownCreditRefs[ref] = struct{}{}
		}
	}

	var localOnlyRefunds int64
	var localOnlyCredits int64
	localRefundTotal := int64(0)
	ticketHasRefund := false
	ticketHasCredit := false
	pendingKey := ""
	ticketActions := make([]ActionRecord, 0)

	for _, a := range orderActions {
		if a.TicketID == ticketID {
			ticketActions = append(ticketActions, a)
		}
		if a.Status == ActionStatusFailedConfirmed {
			continue
		}
		if a.Status == ActionStatusPendingReconciliation && a.TicketID == ticketID && pendingKey == "" {
			pendingKey = a.IdempotencyKey
		}
		switch a.Action {
		case ActionRefund:
			if a.TicketID == ticketID {
				ticketHasRefund = true
			}
			localRefundTotal += a.AmountMinor
			if a.UpstreamRef == "" {
				localOnlyRefunds += a.AmountMinor
			} else if _, seen := knownRefundRefs[a.UpstreamRef]; !seen {
				localOnlyRefunds += a.AmountMinor
			}
		case ActionCredit:
			if a.TicketID == ticketID {
				ticketHasCredit = true
			}
			if a.UpstreamRef == "" {
				localOnlyCredits += a.AmountMinor
			} else if _, seen := knownCreditRefs[a.UpstreamRef]; !seen {
				localOnlyCredits += a.AmountMinor
			}
		}
	}

	alreadyRefunded := order.RefundedMinor + localOnlyRefunds
	alreadyCredited := order.CreditedMinor + localOnlyCredits
	remaining := order.PaidMinor - alreadyRefunded
	if remaining < 0 {
		remaining = 0
	}

	externalRefundDetected := order.RefundedMinor > localRefundTotal

	return ActionSummary{
		OrderPaidMinor:           order.PaidMinor,
		AlreadyRefundedMinor:     alreadyRefunded,
		AlreadyCreditedMinor:     alreadyCredited,
		RemainingRefundableMinor: remaining,
		TicketHasRefund:          ticketHasRefund,
		TicketHasCredit:          ticketHasCredit,
		ExternalRefundDetected:   externalRefundDetected,
		PendingReconciliationKey: pendingKey,
		LocalActions:             ticketActions,
	}
}

// ComputeActionSummary queries local actions for an order and combines them with
// upstream order state.
func (l *Ledger) ComputeActionSummary(order UpstreamOrderState, ticketID string) (ActionSummary, error) {
	orderActions, err := l.ActionsByOrder(order.OrderID)
	if err != nil {
		return ActionSummary{}, err
	}
	return computeSummary(order, orderActions, ticketID), nil
}

// AppendAudit writes an append-only audit event inside an existing transaction or standalone.
func appendAuditTx(x sqlExec, ticketID, orderID, eventType, actor string, detail any, atMs int64) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		raw = []byte("{}")
	}
	_, err = x.Exec(`
		INSERT INTO audit_events (ticket_id, order_id, event_type, actor, detail_json, at_ms)
		VALUES (?, ?, ?, ?, ?, ?)
	`, ticketID, orderID, eventType, actor, string(raw), atMs)
	return err
}

// AppendAudit appends one audit event atomically.
func (l *Ledger) AppendAudit(ticketID, orderID, eventType, actor string, detail any, atMs int64) error {
	return l.inTx(func(x sqlExec) error {
		return appendAuditTx(x, ticketID, orderID, eventType, actor, detail, atMs)
	})
}

// AuditEventsByTicket returns all audit events for a ticket in chronological order.
func (l *Ledger) AuditEventsByTicket(ticketID string) ([]AuditEvent, error) {
	rows, err := l.db.Query(`
		SELECT seq, ticket_id, order_id, event_type, actor, detail_json, at_ms
		FROM audit_events
		WHERE ticket_id = ?
		ORDER BY seq ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AuditEvent, 0)
	for rows.Next() {
		var ev AuditEvent
		var detailStr string
		if err := rows.Scan(&ev.Seq, &ev.TicketID, &ev.OrderID, &ev.EventType, &ev.Actor, &detailStr, &ev.AtMs); err != nil {
			return nil, err
		}
		ev.Detail = json.RawMessage(detailStr)
		out = append(out, ev)
	}
	return out, rows.Err()
}

// SaveEvaluation stores a JSON snapshot of an evaluation for dossier export.
func (l *Ledger) SaveEvaluation(ev Evaluation) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	return l.inTx(func(x sqlExec) error {
		_, err := x.Exec(`
			INSERT INTO evaluations (eval_id, ticket_id, order_id, created_at_ms, payload_json)
			VALUES (?, ?, ?, ?, ?)
		`, ev.EvalID, ev.TicketID, ev.OrderID, ev.EvaluatedAtMs, string(raw))
		return err
	})
}

// LatestEvaluationByTicket returns the most recent stored Evaluation for a ticket.
func (l *Ledger) LatestEvaluationByTicket(ticketID string) (*Evaluation, error) {
	row := l.db.QueryRow(`
		SELECT payload_json
		FROM evaluations
		WHERE ticket_id = ?
		ORDER BY created_at_ms DESC, eval_id DESC
		LIMIT 1
	`, ticketID)
	var raw string
	err := row.Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ev Evaluation
	if err := json.Unmarshal([]byte(raw), &ev); err != nil {
		return nil, err
	}
	return &ev, nil
}
