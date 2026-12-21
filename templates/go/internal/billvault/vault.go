// Package billvault implements the W3.5 Bill, warranty & renewal vault (T32):
// a private per-user SQLite vault where bill photo extractions stay pending until
// explicit 1-tap user confirmation, pre-expiry reminders fire at most once per
// milestone across restarts, recurring utility bills are checked for >40% spikes
// against a 3-month rolling average, and warranty claim drafts are prepared in
// English without ever being auto-sent to sellers or service centres.
package billvault

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const (
	// DefaultSpikeThresholdPct flags utility bills strictly above +40% of the 3-month rolling average.
	DefaultSpikeThresholdPct = 40.0
	// RollingWindowMonths is the lookback window for recurring utility-bill spike detection.
	RollingWindowMonths = 3
)

// DefaultReminderMilestones are days before expiry when a reminder fires (at most once each).
var DefaultReminderMilestones = []int{15, 3}

// DefaultUtilityCategories are recurring bill categories checked for >40% spikes.
var DefaultUtilityCategories = []string{"electricity", "gas", "water", "telecom", "broadband"}

var (
	ErrNotFound         = errors.New("billvault: record not found")
	ErrInvalidInput     = errors.New("billvault: invalid input")
	ErrNotPending       = errors.New("billvault: proposal is not pending")
	ErrUnauthorizedUser = errors.New("billvault: record belongs to another user")
)

// Settings holds configurable parameters for a vault instance.
type Settings struct {
	Name               string   `json:"name"`
	Timezone           string   `json:"timezone"`
	Languages          []string `json:"languages"`
	ReminderDaysBefore []int    `json:"reminder_days_before"`
	SpikeThresholdPct  float64  `json:"spike_threshold_pct"`
	UtilityCategories  []string `json:"utility_categories"`
}

// DefaultSettings returns sensible defaults when no settings file is provided.
func DefaultSettings() Settings {
	return Settings{
		Name:               "Bill, warranty & renewal vault",
		Timezone:           "Asia/Kolkata",
		Languages:          []string{"en", "hi", "ml", "kn"},
		ReminderDaysBefore: append([]int(nil), DefaultReminderMilestones...),
		SpikeThresholdPct:  DefaultSpikeThresholdPct,
		UtilityCategories:  append([]string(nil), DefaultUtilityCategories...),
	}
}

func (s Settings) normalized() Settings {
	def := DefaultSettings()
	if strings.TrimSpace(s.Name) == "" {
		s.Name = def.Name
	}
	if strings.TrimSpace(s.Timezone) == "" {
		s.Timezone = def.Timezone
	}
	if len(s.Languages) == 0 {
		s.Languages = def.Languages
	}
	if len(s.ReminderDaysBefore) == 0 {
		s.ReminderDaysBefore = def.ReminderDaysBefore
	}
	if s.SpikeThresholdPct <= 0 {
		s.SpikeThresholdPct = def.SpikeThresholdPct
	}
	if len(s.UtilityCategories) == 0 {
		s.UtilityCategories = def.UtilityCategories
	}
	return s
}

// ProposalFields is the structured payload extracted from a bill/warranty/policy photo.
type ProposalFields struct {
	Item         string `json:"item"`
	Seller       string `json:"seller"`
	AmountInr    int64  `json:"amount_inr"`
	PurchaseDate string `json:"purchase_date"` // YYYY-MM-DD
	ExpiryDate   string `json:"expiry_date"`   // YYYY-MM-DD or empty if no expiry/warranty
	Category     string `json:"category"`      // appliance, electronics, vehicle, insurance, electricity, gas, water, telecom, general
	SerialNo     string `json:"serial_no,omitempty"`
}

// Proposal is a pending (unconfirmed) extraction waiting for user Confirm / Edit.
type Proposal struct {
	ProposalID  string `json:"proposal_id"`
	UserID      string `json:"user_id"`
	PhotoRef    string `json:"photo_ref"`
	Item        string `json:"item"`
	Seller      string `json:"seller"`
	AmountInr   int64  `json:"amount_inr"`
	PurchaseDate string `json:"purchase_date"`
	ExpiryDate  string `json:"expiry_date"`
	Category    string `json:"category"`
	SerialNo    string `json:"serial_no,omitempty"`
	Status      string `json:"status"` // pending | confirmed | cancelled
	CreatedAtMs int64  `json:"created_at_ms"`
}

// ProposalPatch updates fields on a pending proposal before confirmation.
type ProposalPatch struct {
	Item         *string `json:"item,omitempty"`
	Seller       *string `json:"seller,omitempty"`
	AmountInr    *int64  `json:"amount_inr,omitempty"`
	PurchaseDate *string `json:"purchase_date,omitempty"`
	ExpiryDate   *string `json:"expiry_date,omitempty"`
	Category     *string `json:"category,omitempty"`
	SerialNo     *string `json:"serial_no,omitempty"`
}

// Bill is a confirmed record stored in the user's private vault.
type Bill struct {
	BillID             string `json:"bill_id"`
	UserID             string `json:"user_id"`
	ProposalID         string `json:"proposal_id"`
	PhotoRef           string `json:"photo_ref"`
	Item               string `json:"item"`
	Seller             string `json:"seller"`
	AmountInr          int64  `json:"amount_inr"`
	PurchaseDate       string `json:"purchase_date"`
	ExpiryDate         string `json:"expiry_date"`
	Category           string `json:"category"`
	SerialNo           string `json:"serial_no,omitempty"`
	DismissedReminders bool   `json:"dismissed_reminders"`
	CreatedAtMs        int64  `json:"created_at_ms"`
}

// OutboxMessage records an outbound WhatsApp message sent strictly to the vault user.
type OutboxMessage struct {
	ID          int64  `json:"id"`
	UserID      string `json:"user_id"`
	Kind        string `json:"kind"` // proposal_prompt | expiry_reminder | spike_alert | claim_draft | system
	Recipient   string `json:"recipient"`
	Body        string `json:"body"`
	CreatedAtMs int64  `json:"created_at_ms"`
}

// UserExport is a complete, private export of one user's vault.
type UserExport struct {
	UserID      string         `json:"user_id"`
	ExportedAt  string         `json:"exported_at"`
	Stopped     bool           `json:"stopped"`
	Bills       []Bill         `json:"bills"`
	Proposals   []Proposal     `json:"proposals"`
	Reminders   []SentReminder `json:"reminders"`
	SpikeAlerts []SpikeAlert   `json:"spike_alerts"`
	ClaimDrafts []ClaimDraft   `json:"claim_drafts"`
}

// DeleteResult reports what was permanently removed by DeleteBill or DeleteAllBills.
type DeleteResult struct {
	BillsDeleted     int      `json:"bills_deleted"`
	ProposalsDeleted int      `json:"proposals_deleted"`
	PhotoRefsRemoved []string `json:"photo_refs_removed"`
}

// Vault is a crash-safe SQLite store for private per-user bills, reminders, and claim drafts.
type Vault struct {
	db       *sql.DB
	File     string
	Settings Settings
}

// Open opens or creates <dataDir>/vault.db in WAL mode with synchronous=FULL.
func Open(dataDir string, settings Settings) (*Vault, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	file := filepath.Join(dataDir, "vault.db")
	db, err := sql.Open("sqlite", "file:"+file+"?_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	var mode string
	if err := db.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil || strings.ToLower(mode) != "wal" {
		db.Close()
		return nil, fmt.Errorf("billvault: failed to enable WAL mode on %s (got %q): %w", file, mode, err)
	}
	for _, pragma := range []string{
		"PRAGMA synchronous = FULL",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("billvault: %s: %w", pragma, err)
		}
	}

	v := &Vault{db: db, File: file, Settings: settings.normalized()}
	if err := v.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return v, nil
}

// Close closes the underlying SQLite connection.
func (v *Vault) Close() error {
	if v == nil || v.db == nil {
		return nil
	}
	return v.db.Close()
}

func (v *Vault) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS users (
	user_id TEXT PRIMARY KEY,
	stopped INTEGER NOT NULL DEFAULT 0,
	stopped_at_ms INTEGER NOT NULL DEFAULT 0,
	language TEXT NOT NULL DEFAULT 'en',
	created_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS proposals (
	proposal_id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	photo_ref TEXT NOT NULL,
	item TEXT NOT NULL,
	seller TEXT NOT NULL,
	amount_inr INTEGER NOT NULL,
	purchase_date TEXT NOT NULL,
	expiry_date TEXT NOT NULL,
	category TEXT NOT NULL,
	serial_no TEXT NOT NULL DEFAULT '',
	status TEXT NOT NULL CHECK (status IN ('pending', 'confirmed', 'cancelled')),
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_proposals_user ON proposals(user_id, status);

CREATE TABLE IF NOT EXISTS bills (
	bill_id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	proposal_id TEXT NOT NULL UNIQUE,
	photo_ref TEXT NOT NULL,
	item TEXT NOT NULL,
	seller TEXT NOT NULL,
	amount_inr INTEGER NOT NULL,
	purchase_date TEXT NOT NULL,
	expiry_date TEXT NOT NULL,
	category TEXT NOT NULL,
	serial_no TEXT NOT NULL DEFAULT '',
	dismissed_reminders INTEGER NOT NULL DEFAULT 0,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bills_user ON bills(user_id, category, purchase_date);
CREATE INDEX IF NOT EXISTS idx_bills_expiry ON bills(expiry_date);

CREATE TABLE IF NOT EXISTS sent_reminders (
	bill_id TEXT NOT NULL,
	milestone_days INTEGER NOT NULL,
	user_id TEXT NOT NULL,
	sent_at_ms INTEGER NOT NULL,
	message TEXT NOT NULL,
	PRIMARY KEY (bill_id, milestone_days)
);
CREATE INDEX IF NOT EXISTS idx_sent_reminders_user ON sent_reminders(user_id);

CREATE TABLE IF NOT EXISTS spike_alerts (
	alert_id TEXT PRIMARY KEY,
	bill_id TEXT NOT NULL UNIQUE,
	user_id TEXT NOT NULL,
	category TEXT NOT NULL,
	amount_inr INTEGER NOT NULL,
	rolling_avg_inr REAL NOT NULL,
	pct_above REAL NOT NULL,
	message TEXT NOT NULL,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_spike_alerts_user ON spike_alerts(user_id);

CREATE TABLE IF NOT EXISTS claim_drafts (
	draft_id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL,
	bill_id TEXT NOT NULL,
	checked_date TEXT NOT NULL,
	warranty_status TEXT NOT NULL CHECK (warranty_status IN ('active', 'expired', 'unknown')),
	subject TEXT NOT NULL,
	body TEXT NOT NULL,
	auto_sent INTEGER NOT NULL DEFAULT 0 CHECK (auto_sent = 0),
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_claim_drafts_user ON claim_drafts(user_id);

CREATE TABLE IF NOT EXISTS outbox (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	recipient TEXT NOT NULL,
	body TEXT NOT NULL,
	created_at_ms INTEGER NOT NULL,
	CHECK (recipient = user_id)
);
CREATE INDEX IF NOT EXISTS idx_outbox_user ON outbox(user_id, id);
`
	_, err := v.db.Exec(schema)
	return err
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func normalizeUserID(userID string) string {
	return strings.TrimSpace(userID)
}

func normalizeCategory(cat string) string {
	c := strings.ToLower(strings.TrimSpace(cat))
	if c == "" {
		return "general"
	}
	return c
}

func validateDate(label, d string, required bool) error {
	d = strings.TrimSpace(d)
	if d == "" {
		if required {
			return fmt.Errorf("%w: %s is required (YYYY-MM-DD)", ErrInvalidInput, label)
		}
		return nil
	}
	if _, err := time.Parse("2006-01-02", d); err != nil {
		return fmt.Errorf("%w: %s must be YYYY-MM-DD (got %q)", ErrInvalidInput, label, d)
	}
	return nil
}

func validateProposalFields(f ProposalFields) (ProposalFields, error) {
	f.Item = strings.TrimSpace(f.Item)
	f.Seller = strings.TrimSpace(f.Seller)
	f.PurchaseDate = strings.TrimSpace(f.PurchaseDate)
	f.ExpiryDate = strings.TrimSpace(f.ExpiryDate)
	f.Category = normalizeCategory(f.Category)
	f.SerialNo = strings.TrimSpace(f.SerialNo)

	if f.Item == "" {
		return f, fmt.Errorf("%w: item is required", ErrInvalidInput)
	}
	if f.Seller == "" {
		return f, fmt.Errorf("%w: seller is required", ErrInvalidInput)
	}
	if f.AmountInr <= 0 {
		return f, fmt.Errorf("%w: amount_inr must be greater than 0", ErrInvalidInput)
	}
	if err := validateDate("purchase_date", f.PurchaseDate, true); err != nil {
		return f, err
	}
	if err := validateDate("expiry_date", f.ExpiryDate, false); err != nil {
		return f, err
	}
	if f.ExpiryDate != "" && f.ExpiryDate < f.PurchaseDate {
		return f, fmt.Errorf("%w: expiry_date (%s) cannot be before purchase_date (%s)", ErrInvalidInput, f.ExpiryDate, f.PurchaseDate)
	}
	return f, nil
}

func ensureUserTx(tx *sql.Tx, userID string, nowMs int64) error {
	_, err := tx.Exec(
		`INSERT OR IGNORE INTO users (user_id, stopped, stopped_at_ms, language, created_at_ms) VALUES (?, 0, 0, 'en', ?)`,
		userID, nowMs,
	)
	return err
}

func appendOutboxTx(tx *sql.Tx, userID, kind, body string, nowMs int64) error {
	// Hard invariant: every outbound message goes strictly to the vault user, never to a seller or service centre.
	_, err := tx.Exec(
		`INSERT INTO outbox (user_id, kind, recipient, body, created_at_ms) VALUES (?, ?, ?, ?, ?)`,
		userID, kind, userID, body, nowMs,
	)
	return err
}

// ProposeFromPhoto creates a pending bill proposal from extracted photo fields.
// Hard invariant: it NEVER inserts into the bills table until the user explicitly confirms.
func (v *Vault) ProposeFromPhoto(userID, photoRef string, fields ProposalFields, nowMs int64) (Proposal, error) {
	userID = normalizeUserID(userID)
	photoRef = strings.TrimSpace(photoRef)
	if userID == "" {
		return Proposal{}, fmt.Errorf("%w: user_id is required", ErrInvalidInput)
	}
	if photoRef == "" {
		return Proposal{}, fmt.Errorf("%w: photo_ref is required", ErrInvalidInput)
	}
	clean, err := validateProposalFields(fields)
	if err != nil {
		return Proposal{}, err
	}

	p := Proposal{
		ProposalID:   newID("prop"),
		UserID:       userID,
		PhotoRef:     photoRef,
		Item:         clean.Item,
		Seller:       clean.Seller,
		AmountInr:    clean.AmountInr,
		PurchaseDate: clean.PurchaseDate,
		ExpiryDate:   clean.ExpiryDate,
		Category:     clean.Category,
		SerialNo:     clean.SerialNo,
		Status:       "pending",
		CreatedAtMs:  nowMs,
	}

	tx, err := v.db.Begin()
	if err != nil {
		return Proposal{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureUserTx(tx, userID, nowMs); err != nil {
		return Proposal{}, err
	}
	_, err = tx.Exec(
		`INSERT INTO proposals (proposal_id, user_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, status, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?)`,
		p.ProposalID, p.UserID, p.PhotoRef, p.Item, p.Seller, p.AmountInr, p.PurchaseDate, p.ExpiryDate, p.Category, p.SerialNo, p.CreatedAtMs,
	)
	if err != nil {
		return Proposal{}, err
	}

	expiryNote := "None"
	if p.ExpiryDate != "" {
		expiryNote = p.ExpiryDate
	}
	prompt := fmt.Sprintf(
		"Check extracted bill (%s):\nItem: %s\nSeller: %s\nAmount: ₹%d\nPurchase date: %s\nExpiry/renewal: %s\nCategory: %s\nNothing is saved yet. Tap [Confirm] or [Edit].",
		p.ProposalID, p.Item, p.Seller, p.AmountInr, p.PurchaseDate, expiryNote, p.Category,
	)
	if err := appendOutboxTx(tx, userID, "proposal_prompt", prompt, nowMs); err != nil {
		return Proposal{}, err
	}

	if err := tx.Commit(); err != nil {
		return Proposal{}, err
	}
	return p, nil
}

// EditProposal edits a pending proposal's extracted fields before confirmation.
func (v *Vault) EditProposal(userID, proposalID string, patch ProposalPatch) (Proposal, error) {
	userID = normalizeUserID(userID)
	proposalID = strings.TrimSpace(proposalID)
	if userID == "" || proposalID == "" {
		return Proposal{}, ErrInvalidInput
	}

	tx, err := v.db.Begin()
	if err != nil {
		return Proposal{}, err
	}
	defer func() { _ = tx.Rollback() }()

	p, err := getProposalTx(tx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.UserID != userID {
		return Proposal{}, ErrUnauthorizedUser
	}
	if p.Status != "pending" {
		return Proposal{}, ErrNotPending
	}

	fields := ProposalFields{
		Item:         p.Item,
		Seller:       p.Seller,
		AmountInr:    p.AmountInr,
		PurchaseDate: p.PurchaseDate,
		ExpiryDate:   p.ExpiryDate,
		Category:     p.Category,
		SerialNo:     p.SerialNo,
	}
	if patch.Item != nil {
		fields.Item = *patch.Item
	}
	if patch.Seller != nil {
		fields.Seller = *patch.Seller
	}
	if patch.AmountInr != nil {
		fields.AmountInr = *patch.AmountInr
	}
	if patch.PurchaseDate != nil {
		fields.PurchaseDate = *patch.PurchaseDate
	}
	if patch.ExpiryDate != nil {
		fields.ExpiryDate = *patch.ExpiryDate
	}
	if patch.Category != nil {
		fields.Category = *patch.Category
	}
	if patch.SerialNo != nil {
		fields.SerialNo = *patch.SerialNo
	}

	clean, err := validateProposalFields(fields)
	if err != nil {
		return Proposal{}, err
	}

	_, err = tx.Exec(
		`UPDATE proposals SET item = ?, seller = ?, amount_inr = ?, purchase_date = ?, expiry_date = ?, category = ?, serial_no = ?
		 WHERE proposal_id = ? AND user_id = ? AND status = 'pending'`,
		clean.Item, clean.Seller, clean.AmountInr, clean.PurchaseDate, clean.ExpiryDate, clean.Category, clean.SerialNo, proposalID, userID,
	)
	if err != nil {
		return Proposal{}, err
	}
	if err := tx.Commit(); err != nil {
		return Proposal{}, err
	}
	p.Item = clean.Item
	p.Seller = clean.Seller
	p.AmountInr = clean.AmountInr
	p.PurchaseDate = clean.PurchaseDate
	p.ExpiryDate = clean.ExpiryDate
	p.Category = clean.Category
	p.SerialNo = clean.SerialNo
	return p, nil
}

// ConfirmProposal performs the 1-tap user confirmation: atomically saves the bill,
// runs utility-bill spike detection (>40% vs 3-month rolling average), and returns
// the saved bill and any spike alert. Re-confirming an already confirmed proposal
// returns the existing bill without creating a duplicate.
func (v *Vault) ConfirmProposal(userID, proposalID string, nowMs int64) (Bill, *SpikeAlert, error) {
	userID = normalizeUserID(userID)
	proposalID = strings.TrimSpace(proposalID)
	if userID == "" || proposalID == "" {
		return Bill{}, nil, ErrInvalidInput
	}

	tx, err := v.db.Begin()
	if err != nil {
		return Bill{}, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	p, err := getProposalTx(tx, proposalID)
	if err != nil {
		return Bill{}, nil, err
	}
	if p.UserID != userID {
		return Bill{}, nil, ErrUnauthorizedUser
	}
	if p.Status == "cancelled" {
		return Bill{}, nil, ErrNotPending
	}
	if p.Status == "confirmed" {
		existing, err := getBillByProposalTx(tx, userID, proposalID)
		if err != nil {
			return Bill{}, nil, err
		}
		spike, _ := getSpikeByBillTx(tx, userID, existing.BillID)
		return existing, spike, nil
	}

	if _, err := tx.Exec(`UPDATE proposals SET status = 'confirmed' WHERE proposal_id = ? AND user_id = ?`, proposalID, userID); err != nil {
		return Bill{}, nil, err
	}

	bill := Bill{
		BillID:             newID("bill"),
		UserID:             userID,
		ProposalID:         proposalID,
		PhotoRef:           p.PhotoRef,
		Item:               p.Item,
		Seller:             p.Seller,
		AmountInr:          p.AmountInr,
		PurchaseDate:       p.PurchaseDate,
		ExpiryDate:         p.ExpiryDate,
		Category:           p.Category,
		SerialNo:           p.SerialNo,
		DismissedReminders: false,
		CreatedAtMs:        nowMs,
	}

	_, err = tx.Exec(
		`INSERT INTO bills (bill_id, user_id, proposal_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, dismissed_reminders, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		bill.BillID, bill.UserID, bill.ProposalID, bill.PhotoRef, bill.Item, bill.Seller, bill.AmountInr, bill.PurchaseDate, bill.ExpiryDate, bill.Category, bill.SerialNo, bill.CreatedAtMs,
	)
	if err != nil {
		return Bill{}, nil, err
	}

	spike, err := v.detectAndRecordSpikeTx(tx, bill, nowMs)
	if err != nil {
		return Bill{}, nil, err
	}

	if err := tx.Commit(); err != nil {
		return Bill{}, nil, err
	}
	return bill, spike, nil
}

// CancelProposal discards a pending proposal without saving any bill.
func (v *Vault) CancelProposal(userID, proposalID string) error {
	userID = normalizeUserID(userID)
	proposalID = strings.TrimSpace(proposalID)
	tx, err := v.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	p, err := getProposalTx(tx, proposalID)
	if err != nil {
		return err
	}
	if p.UserID != userID {
		return ErrUnauthorizedUser
	}
	if p.Status != "pending" {
		return ErrNotPending
	}
	if _, err := tx.Exec(`UPDATE proposals SET status = 'cancelled' WHERE proposal_id = ? AND user_id = ?`, proposalID, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// ListBills returns all confirmed bills belonging exclusively to userID.
func (v *Vault) ListBills(userID string) ([]Bill, error) {
	userID = normalizeUserID(userID)
	if userID == "" {
		return nil, ErrInvalidInput
	}
	rows, err := v.db.Query(
		`SELECT bill_id, user_id, proposal_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, dismissed_reminders, created_at_ms
		 FROM bills WHERE user_id = ? ORDER BY purchase_date DESC, created_at_ms DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Bill
	for rows.Next() {
		var b Bill
		var dismissed int
		if err := rows.Scan(&b.BillID, &b.UserID, &b.ProposalID, &b.PhotoRef, &b.Item, &b.Seller, &b.AmountInr, &b.PurchaseDate, &b.ExpiryDate, &b.Category, &b.SerialNo, &dismissed, &b.CreatedAtMs); err != nil {
			return nil, err
		}
		b.DismissedReminders = dismissed != 0
		out = append(out, b)
	}
	return out, rows.Err()
}

// GetBill fetches a single bill scoped strictly to userID.
func (v *Vault) GetBill(userID, billID string) (Bill, error) {
	userID = normalizeUserID(userID)
	billID = strings.TrimSpace(billID)
	var b Bill
	var dismissed int
	err := v.db.QueryRow(
		`SELECT bill_id, user_id, proposal_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, dismissed_reminders, created_at_ms
		 FROM bills WHERE bill_id = ? AND user_id = ?`,
		billID, userID,
	).Scan(&b.BillID, &b.UserID, &b.ProposalID, &b.PhotoRef, &b.Item, &b.Seller, &b.AmountInr, &b.PurchaseDate, &b.ExpiryDate, &b.Category, &b.SerialNo, &dismissed, &b.CreatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return Bill{}, ErrNotFound
	}
	if err != nil {
		return Bill{}, err
	}
	b.DismissedReminders = dismissed != 0
	return b, nil
}

// ListProposals returns all proposals belonging exclusively to userID.
func (v *Vault) ListProposals(userID string) ([]Proposal, error) {
	userID = normalizeUserID(userID)
	rows, err := v.db.Query(
		`SELECT proposal_id, user_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, status, created_at_ms
		 FROM proposals WHERE user_id = ? ORDER BY created_at_ms DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Proposal
	for rows.Next() {
		var p Proposal
		if err := rows.Scan(&p.ProposalID, &p.UserID, &p.PhotoRef, &p.Item, &p.Seller, &p.AmountInr, &p.PurchaseDate, &p.ExpiryDate, &p.Category, &p.SerialNo, &p.Status, &p.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteBill permanently deletes a single bill, its photo reference, and associated records for userID.
func (v *Vault) DeleteBill(userID, billID string) (DeleteResult, error) {
	userID = normalizeUserID(userID)
	billID = strings.TrimSpace(billID)
	if userID == "" || billID == "" {
		return DeleteResult{}, ErrInvalidInput
	}

	tx, err := v.db.Begin()
	if err != nil {
		return DeleteResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	var proposalID, photoRef string
	err = tx.QueryRow(`SELECT proposal_id, photo_ref FROM bills WHERE bill_id = ? AND user_id = ?`, billID, userID).Scan(&proposalID, &photoRef)
	if errors.Is(err, sql.ErrNoRows) {
		return DeleteResult{}, ErrNotFound
	}
	if err != nil {
		return DeleteResult{}, err
	}

	if _, err := tx.Exec(`DELETE FROM sent_reminders WHERE bill_id = ? AND user_id = ?`, billID, userID); err != nil {
		return DeleteResult{}, err
	}
	if _, err := tx.Exec(`DELETE FROM spike_alerts WHERE bill_id = ? AND user_id = ?`, billID, userID); err != nil {
		return DeleteResult{}, err
	}
	if _, err := tx.Exec(`DELETE FROM claim_drafts WHERE bill_id = ? AND user_id = ?`, billID, userID); err != nil {
		return DeleteResult{}, err
	}
	resBills, err := tx.Exec(`DELETE FROM bills WHERE bill_id = ? AND user_id = ?`, billID, userID)
	if err != nil {
		return DeleteResult{}, err
	}
	resProps, err := tx.Exec(`DELETE FROM proposals WHERE proposal_id = ? AND user_id = ?`, proposalID, userID)
	if err != nil {
		return DeleteResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return DeleteResult{}, err
	}
	nb, _ := resBills.RowsAffected()
	np, _ := resProps.RowsAffected()
	return DeleteResult{
		BillsDeleted:     int(nb),
		ProposalsDeleted: int(np),
		PhotoRefsRemoved: []string{photoRef},
	}, nil
}

// DeleteAllBills permanently removes all bills, proposals, photo references, reminders,
// spike alerts, and claim drafts for userID, leaving all other users untouched.
func (v *Vault) DeleteAllBills(userID string) (DeleteResult, error) {
	userID = normalizeUserID(userID)
	if userID == "" {
		return DeleteResult{}, ErrInvalidInput
	}

	tx, err := v.db.Begin()
	if err != nil {
		return DeleteResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	refSet := make(map[string]struct{})
	for _, q := range []string{
		`SELECT photo_ref FROM bills WHERE user_id = ?`,
		`SELECT photo_ref FROM proposals WHERE user_id = ?`,
	} {
		rows, err := tx.Query(q, userID)
		if err != nil {
			return DeleteResult{}, err
		}
		for rows.Next() {
			var r string
			if err := rows.Scan(&r); err != nil {
				rows.Close()
				return DeleteResult{}, err
			}
			if r != "" {
				refSet[r] = struct{}{}
			}
		}
		rows.Close()
	}

	for _, stmt := range []string{
		`DELETE FROM sent_reminders WHERE user_id = ?`,
		`DELETE FROM spike_alerts WHERE user_id = ?`,
		`DELETE FROM claim_drafts WHERE user_id = ?`,
	} {
		if _, err := tx.Exec(stmt, userID); err != nil {
			return DeleteResult{}, err
		}
	}
	resBills, err := tx.Exec(`DELETE FROM bills WHERE user_id = ?`, userID)
	if err != nil {
		return DeleteResult{}, err
	}
	resProps, err := tx.Exec(`DELETE FROM proposals WHERE user_id = ?`, userID)
	if err != nil {
		return DeleteResult{}, err
	}

	if err := tx.Commit(); err != nil {
		return DeleteResult{}, err
	}

	refs := make([]string, 0, len(refSet))
	for r := range refSet {
		refs = append(refs, r)
	}
	nb, _ := resBills.RowsAffected()
	np, _ := resProps.RowsAffected()
	return DeleteResult{
		BillsDeleted:     int(nb),
		ProposalsDeleted: int(np),
		PhotoRefsRemoved: refs,
	}, nil
}

// ExportUserVault exports every vault record owned by userID.
func (v *Vault) ExportUserVault(userID string, now time.Time) (UserExport, error) {
	userID = normalizeUserID(userID)
	if userID == "" {
		return UserExport{}, ErrInvalidInput
	}
	stopped, err := v.IsStopped(userID)
	if err != nil {
		return UserExport{}, err
	}
	bills, err := v.ListBills(userID)
	if err != nil {
		return UserExport{}, err
	}
	proposals, err := v.ListProposals(userID)
	if err != nil {
		return UserExport{}, err
	}
	reminders, err := v.ListSentReminders(userID)
	if err != nil {
		return UserExport{}, err
	}
	spikes, err := v.ListSpikeAlerts(userID)
	if err != nil {
		return UserExport{}, err
	}
	drafts, err := v.ListClaimDrafts(userID)
	if err != nil {
		return UserExport{}, err
	}
	if bills == nil {
		bills = []Bill{}
	}
	if proposals == nil {
		proposals = []Proposal{}
	}
	if reminders == nil {
		reminders = []SentReminder{}
	}
	if spikes == nil {
		spikes = []SpikeAlert{}
	}
	if drafts == nil {
		drafts = []ClaimDraft{}
	}
	return UserExport{
		UserID:      userID,
		ExportedAt:  now.UTC().Format(time.RFC3339),
		Stopped:     stopped,
		Bills:       bills,
		Proposals:   proposals,
		Reminders:   reminders,
		SpikeAlerts: spikes,
		ClaimDrafts: drafts,
	}, nil
}

// SetStopped marks a user as opted out (STOP) or opted back in.
func (v *Vault) SetStopped(userID string, stopped bool, nowMs int64) error {
	userID = normalizeUserID(userID)
	if userID == "" {
		return ErrInvalidInput
	}
	tx, err := v.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureUserTx(tx, userID, nowMs); err != nil {
		return err
	}
	flag := 0
	stoppedAt := int64(0)
	if stopped {
		flag = 1
		stoppedAt = nowMs
	}
	if _, err := tx.Exec(`UPDATE users SET stopped = ?, stopped_at_ms = ? WHERE user_id = ?`, flag, stoppedAt, userID); err != nil {
		return err
	}
	return tx.Commit()
}

// IsStopped returns whether userID has sent STOP to halt reminders.
func (v *Vault) IsStopped(userID string) (bool, error) {
	userID = normalizeUserID(userID)
	var flag int
	err := v.db.QueryRow(`SELECT stopped FROM users WHERE user_id = ?`, userID).Scan(&flag)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return flag != 0, nil
}

// DismissBillReminders stops all future pre-expiry reminders for one specific bill.
func (v *Vault) DismissBillReminders(userID, billID string) error {
	userID = normalizeUserID(userID)
	billID = strings.TrimSpace(billID)
	res, err := v.db.Exec(`UPDATE bills SET dismissed_reminders = 1 WHERE bill_id = ? AND user_id = ?`, billID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// ListOutbox returns recorded outbound messages for a user (or all users if userID is empty).
func (v *Vault) ListOutbox(userID string) ([]OutboxMessage, error) {
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(userID) == "" {
		rows, err = v.db.Query(`SELECT id, user_id, kind, recipient, body, created_at_ms FROM outbox ORDER BY id ASC`)
	} else {
		rows, err = v.db.Query(`SELECT id, user_id, kind, recipient, body, created_at_ms FROM outbox WHERE user_id = ? ORDER BY id ASC`, normalizeUserID(userID))
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OutboxMessage
	for rows.Next() {
		var m OutboxMessage
		if err := rows.Scan(&m.ID, &m.UserID, &m.Kind, &m.Recipient, &m.Body, &m.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func getProposalTx(tx *sql.Tx, proposalID string) (Proposal, error) {
	var p Proposal
	err := tx.QueryRow(
		`SELECT proposal_id, user_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, status, created_at_ms
		 FROM proposals WHERE proposal_id = ?`,
		proposalID,
	).Scan(&p.ProposalID, &p.UserID, &p.PhotoRef, &p.Item, &p.Seller, &p.AmountInr, &p.PurchaseDate, &p.ExpiryDate, &p.Category, &p.SerialNo, &p.Status, &p.CreatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return Proposal{}, ErrNotFound
	}
	return p, err
}

func getBillByProposalTx(tx *sql.Tx, userID, proposalID string) (Bill, error) {
	var b Bill
	var dismissed int
	err := tx.QueryRow(
		`SELECT bill_id, user_id, proposal_id, photo_ref, item, seller, amount_inr, purchase_date, expiry_date, category, serial_no, dismissed_reminders, created_at_ms
		 FROM bills WHERE proposal_id = ? AND user_id = ?`,
		proposalID, userID,
	).Scan(&b.BillID, &b.UserID, &b.ProposalID, &b.PhotoRef, &b.Item, &b.Seller, &b.AmountInr, &b.PurchaseDate, &b.ExpiryDate, &b.Category, &b.SerialNo, &dismissed, &b.CreatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return Bill{}, ErrNotFound
	}
	b.DismissedReminders = dismissed != 0
	return b, err
}
