// Package mandi implements the W3.6 Mandi net-price & season cost tracker (T22):
// a private per-farmer SQLite season input-cost ledger (kharch.go), a dated official
// mandi modal-rate adapter that refuses stale (>48h) or missing feeds (rates.go),
// and deterministic Go net-in-hand comparison against local trader offers and
// break-even cost per quintal (compare.go).
package mandi

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

var (
	ErrNotFound         = errors.New("mandi: record not found")
	ErrInvalidInput     = errors.New("mandi: invalid input")
	ErrUnauthorizedUser = errors.New("mandi: season belongs to another farmer")
	ErrStopped          = errors.New("mandi: farmer has opted out with STOP")
)

// Settings holds default mandi tracker configuration (e.g. from settings/*.json).
type Settings struct {
	Name              string         `json:"name"`
	Region            string         `json:"region"`
	Timezone          string         `json:"timezone"`
	Languages         []string       `json:"languages"`
	DefaultMandi      string         `json:"default_mandi"`
	MaxFeedAgeHours   float64        `json:"max_feed_age_hours"`
	DefaultDeductions CostDeductions `json:"default_deductions"`
}

// DefaultSettings returns safe defaults when no settings file is given.
func DefaultSettings() Settings {
	return Settings{
		Name:            "Mandi net-price & season cost tracker",
		Region:          "Indore, Madhya Pradesh",
		Timezone:        "Asia/Kolkata",
		Languages:       []string{"en", "hi", "ml", "kn"},
		DefaultMandi:    "Indore APMC",
		MaxFeedAgeHours: DefaultMaxAgeHours,
		DefaultDeductions: CostDeductions{
			TransportPerQuintalInr:     120,
			LoadingHamaliPerQuintalInr: 40,
			CommissionPct:              2.0,
		},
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
	if s.MaxFeedAgeHours <= 0 {
		s.MaxFeedAgeHours = DefaultMaxAgeHours
	}
	return s
}

// Season represents one farmer's crop season on a specified acreage.
type Season struct {
	SeasonID      string  `json:"season_id"`
	FarmerID      string  `json:"farmer_id"`
	Crop          string  `json:"crop"`
	SeasonName    string  `json:"season_name"`
	Acres         float64 `json:"acres"`
	YieldQuintals float64 `json:"yield_quintals"`
	CreatedAtMs   int64   `json:"created_at_ms"`
}

// Expense is a single logged input cost entry for a farmer's season.
type Expense struct {
	ExpenseID    string  `json:"expense_id"`
	SeasonID     string  `json:"season_id"`
	FarmerID     string  `json:"farmer_id"`
	RawText      string  `json:"raw_text"`
	Item         string  `json:"item"`
	Category     string  `json:"category"`
	QuantityNote string  `json:"quantity_note,omitempty"`
	AmountInr    float64 `json:"amount_inr"`
	IncurredDate string  `json:"incurred_date"`
	CreatedAtMs  int64   `json:"created_at_ms"`
}

// ParsedExpense is the deterministic parse of a short WhatsApp expense line
// such as "DAP 2400", "Tractor 3 hrs 1800", or "Labour 1200".
type ParsedExpense struct {
	Item         string  `json:"item"`
	Category     string  `json:"category"`
	QuantityNote string  `json:"quantity_note,omitempty"`
	AmountInr    float64 `json:"amount_inr"`
}

// SeasonSummary holds the deterministic cost breakdown and break-even price per quintal.
type SeasonSummary struct {
	Season                 Season             `json:"season"`
	ExpenseCount           int                `json:"expense_count"`
	Expenses               []Expense          `json:"expenses"`
	CategoryTotalsInr      map[string]float64 `json:"category_totals_inr"`
	TotalCostInr           float64            `json:"total_cost_inr"`
	CostPerAcreInr         float64            `json:"cost_per_acre_inr"`
	HasYield               bool               `json:"has_yield"`
	YieldQuintals          float64            `json:"yield_quintals"`
	BreakEvenPerQuintalInr *float64           `json:"break_even_per_quintal_inr"`
}

// AlertRecord records a daily mandi rate alert sent to a farmer.
type AlertRecord struct {
	ID          int64  `json:"id"`
	FarmerID    string `json:"farmer_id"`
	Kind        string `json:"kind"`
	Body        string `json:"body"`
	CreatedAtMs int64  `json:"created_at_ms"`
}

// Store is the crash-safe SQLite store for private per-farmer season cost ledgers and alert logs.
type Store struct {
	db       *sql.DB
	File     string
	Settings Settings
}

// Open opens or creates <dataDir>/mandi.db in WAL mode with synchronous=FULL.
func Open(dataDir string, settings Settings) (*Store, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	file := filepath.Join(dataDir, "mandi.db")
	db, err := sql.Open("sqlite", "file:"+file+"?_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	var mode string
	if err := db.QueryRow("PRAGMA journal_mode = WAL").Scan(&mode); err != nil || strings.ToLower(mode) != "wal" {
		db.Close()
		return nil, fmt.Errorf("mandi: failed to enable WAL mode on %s (got %q): %w", file, mode, err)
	}
	for _, pragma := range []string{
		"PRAGMA synchronous = FULL",
		"PRAGMA busy_timeout = 5000",
		"PRAGMA foreign_keys = ON",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, fmt.Errorf("mandi: %s: %w", pragma, err)
		}
	}

	s := &Store{db: db, File: file, Settings: settings.normalized()}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close closes the SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	const schema = `
CREATE TABLE IF NOT EXISTS farmers (
	farmer_id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	stopped INTEGER NOT NULL DEFAULT 0,
	stopped_at_ms INTEGER NOT NULL DEFAULT 0,
	language TEXT NOT NULL DEFAULT 'en',
	created_at_ms INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS seasons (
	season_id TEXT PRIMARY KEY,
	farmer_id TEXT NOT NULL,
	crop TEXT NOT NULL,
	season_name TEXT NOT NULL,
	acres REAL NOT NULL,
	yield_quintals REAL NOT NULL DEFAULT 0,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_seasons_farmer ON seasons(farmer_id, created_at_ms);

CREATE TABLE IF NOT EXISTS expenses (
	expense_id TEXT PRIMARY KEY,
	season_id TEXT NOT NULL,
	farmer_id TEXT NOT NULL,
	raw_text TEXT NOT NULL,
	item TEXT NOT NULL,
	category TEXT NOT NULL,
	quantity_note TEXT NOT NULL DEFAULT '',
	amount_inr REAL NOT NULL,
	incurred_date TEXT NOT NULL,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_expenses_season ON expenses(farmer_id, season_id, incurred_date);

CREATE TABLE IF NOT EXISTS alerts_log (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	farmer_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	body TEXT NOT NULL,
	created_at_ms INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_alerts_farmer ON alerts_log(farmer_id, id);
`
	_, err := s.db.Exec(schema)
	return err
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func normalizeID(s string) string {
	return strings.TrimSpace(s)
}

func ensureFarmerTx(tx *sql.Tx, farmerID string, nowMs int64) error {
	_, err := tx.Exec(
		`INSERT OR IGNORE INTO farmers (farmer_id, name, stopped, stopped_at_ms, language, created_at_ms) VALUES (?, '', 0, 0, 'en', ?)`,
		farmerID, nowMs,
	)
	return err
}

var (
	reCurrencyClean   = regexp.MustCompile(`[₹,]`)
	reTrailingNum     = regexp.MustCompile(`^(.*?)[\s:=-]+(?:rs\.?\s*|inr\s*)?(\d+(?:\.\d{1,2})?)\s*(?:rs\.?|inr|rupees?)?$`)
	reTrailingCurrTok = regexp.MustCompile(`(?i)[\s:=-]+(?:rs\.?|inr)$`)
	reLeadingNum      = regexp.MustCompile(`^(?:rs\.?\s*|inr\s*)?(\d+(?:\.\d{1,2})?)\s+(.*)$`)
	reQtyPhrase       = regexp.MustCompile(`(?i)\b(\d+(?:\.\d+)?\s*(?:hrs?|hours?|bags?|kg|kgs|quintals?|qtls?|litres?|liters?|l|days?|acres?|trips?))\b`)
)

func classifyExpenseCategory(item string) string {
	l := strings.ToLower(item)
	switch {
	case strings.Contains(l, "dap") || strings.Contains(l, "urea") || strings.Contains(l, "npk") || strings.Contains(l, "fertil") || strings.Contains(l, "khad") || strings.Contains(l, "potash"):
		return "fertilizer"
	case strings.Contains(l, "tractor") || strings.Contains(l, "harvester") || strings.Contains(l, "thresher") || strings.Contains(l, "diesel") || strings.Contains(l, "plough") || strings.Contains(l, "rotavator"):
		return "machinery"
	case strings.Contains(l, "labour") || strings.Contains(l, "labor") || strings.Contains(l, "majdoor") || strings.Contains(l, "weeding") || strings.Contains(l, "harvesting"):
		return "labour"
	case strings.Contains(l, "seed") || strings.Contains(l, "beej"):
		return "seed"
	case strings.Contains(l, "pesticide") || strings.Contains(l, "spray") || strings.Contains(l, "fungicide") || strings.Contains(l, "herbicide") || strings.Contains(l, "dawai"):
		return "pesticide"
	case strings.Contains(l, "water") || strings.Contains(l, "irrigat") || strings.Contains(l, "pump") || strings.Contains(l, "borewell"):
		return "irrigation"
	case strings.Contains(l, "transport") || strings.Contains(l, "freight") || strings.Contains(l, "trolley") || strings.Contains(l, "tempo"):
		return "transport"
	default:
		return "other"
	}
}

// ParseExpenseText deterministically parses a short input-cost message like
// "DAP 2400", "Tractor 3 hrs 1800", "Labour 1200", or "₹3,200 Soybean seed".
func ParseExpenseText(raw string) (ParsedExpense, error) {
	cleaned := strings.TrimSpace(reCurrencyClean.ReplaceAllString(raw, ""))
	if cleaned == "" {
		return ParsedExpense{}, fmt.Errorf("%w: expense text is empty", ErrInvalidInput)
	}

	var desc, numStr string
	if m := reTrailingNum.FindStringSubmatch(strings.ToLower(cleaned)); m != nil {
		// Re-slice from original cleaned string to preserve item casing.
		idx := strings.LastIndex(strings.ToLower(cleaned), m[2])
		desc = strings.TrimSpace(cleaned[:idx])
		desc = strings.TrimSpace(reTrailingCurrTok.ReplaceAllString(desc, ""))
		desc = strings.TrimRight(desc, " :-=")
		numStr = m[2]
	} else if m := reLeadingNum.FindStringSubmatch(strings.ToLower(cleaned)); m != nil {
		numStr = m[1]
		idx := strings.Index(strings.ToLower(cleaned), m[1])
		desc = strings.TrimSpace(cleaned[idx+len(m[1]):])
	} else {
		return ParsedExpense{}, fmt.Errorf("%w: could not find rupee amount in %q (example: \"DAP 2400\")", ErrInvalidInput, raw)
	}

	amt, err := strconv.ParseFloat(numStr, 64)
	if err != nil || amt <= 0 {
		return ParsedExpense{}, fmt.Errorf("%w: amount must be positive in %q", ErrInvalidInput, raw)
	}
	desc = strings.TrimSpace(desc)
	if desc == "" {
		return ParsedExpense{}, fmt.Errorf("%w: expense item description is missing in %q", ErrInvalidInput, raw)
	}

	qtyNote := ""
	item := desc
	if qm := reQtyPhrase.FindStringSubmatch(desc); qm != nil {
		qtyNote = strings.TrimSpace(qm[1])
		item = strings.TrimSpace(strings.Replace(desc, qm[0], "", 1))
		item = strings.Join(strings.Fields(item), " ")
		if item == "" {
			item = desc
		}
	}

	return ParsedExpense{
		Item:         item,
		Category:     classifyExpenseCategory(desc),
		QuantityNote: qtyNote,
		AmountInr:    round2(amt),
	}, nil
}

// CreateSeason creates a private crop season ledger for farmerID.
func (s *Store) CreateSeason(farmerID, crop, seasonName string, acres float64, nowMs int64) (Season, error) {
	farmerID = normalizeID(farmerID)
	crop = strings.TrimSpace(crop)
	seasonName = strings.TrimSpace(seasonName)
	if farmerID == "" || crop == "" {
		return Season{}, fmt.Errorf("%w: farmer_id and crop are required", ErrInvalidInput)
	}
	if acres <= 0 {
		return Season{}, fmt.Errorf("%w: acres must be greater than 0", ErrInvalidInput)
	}
	if seasonName == "" {
		seasonName = "Current Season"
	}

	sec := Season{
		SeasonID:    newID("ssn"),
		FarmerID:    farmerID,
		Crop:        crop,
		SeasonName:  seasonName,
		Acres:       round2(acres),
		CreatedAtMs: nowMs,
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Season{}, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureFarmerTx(tx, farmerID, nowMs); err != nil {
		return Season{}, err
	}
	_, err = tx.Exec(
		`INSERT INTO seasons (season_id, farmer_id, crop, season_name, acres, yield_quintals, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, 0, ?)`,
		sec.SeasonID, sec.FarmerID, sec.Crop, sec.SeasonName, sec.Acres, sec.CreatedAtMs,
	)
	if err != nil {
		return Season{}, err
	}
	if err := tx.Commit(); err != nil {
		return Season{}, err
	}
	return sec, nil
}

// ListSeasons returns all crop seasons belonging exclusively to farmerID.
func (s *Store) ListSeasons(farmerID string) ([]Season, error) {
	farmerID = normalizeID(farmerID)
	if farmerID == "" {
		return nil, ErrInvalidInput
	}
	rows, err := s.db.Query(
		`SELECT season_id, farmer_id, crop, season_name, acres, yield_quintals, created_at_ms
		 FROM seasons WHERE farmer_id = ? ORDER BY created_at_ms DESC`,
		farmerID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Season
	for rows.Next() {
		var sec Season
		if err := rows.Scan(&sec.SeasonID, &sec.FarmerID, &sec.Crop, &sec.SeasonName, &sec.Acres, &sec.YieldQuintals, &sec.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, sec)
	}
	return out, rows.Err()
}

func (s *Store) getSeasonChecked(farmerID, seasonID string) (Season, error) {
	var sec Season
	err := s.db.QueryRow(
		`SELECT season_id, farmer_id, crop, season_name, acres, yield_quintals, created_at_ms
		 FROM seasons WHERE season_id = ?`,
		strings.TrimSpace(seasonID),
	).Scan(&sec.SeasonID, &sec.FarmerID, &sec.Crop, &sec.SeasonName, &sec.Acres, &sec.YieldQuintals, &sec.CreatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return Season{}, ErrNotFound
	}
	if err != nil {
		return Season{}, err
	}
	if sec.FarmerID != normalizeID(farmerID) {
		return Season{}, ErrUnauthorizedUser
	}
	return sec, nil
}

// LogExpenseFromText parses a short expense message ("DAP 2400", "Tractor 3 hrs 1800") and logs it.
func (s *Store) LogExpenseFromText(farmerID, seasonID, rawText, incurredDate string, nowMs int64) (Expense, error) {
	parsed, err := ParseExpenseText(rawText)
	if err != nil {
		return Expense{}, err
	}
	return s.LogExpense(farmerID, seasonID, Expense{
		RawText:      strings.TrimSpace(rawText),
		Item:         parsed.Item,
		Category:     parsed.Category,
		QuantityNote: parsed.QuantityNote,
		AmountInr:    parsed.AmountInr,
		IncurredDate: incurredDate,
	}, nowMs)
}

// LogExpense logs a structured input expense to farmerID's season.
func (s *Store) LogExpense(farmerID, seasonID string, exp Expense, nowMs int64) (Expense, error) {
	farmerID = normalizeID(farmerID)
	seasonID = strings.TrimSpace(seasonID)
	if farmerID == "" || seasonID == "" {
		return Expense{}, ErrInvalidInput
	}
	if _, err := s.getSeasonChecked(farmerID, seasonID); err != nil {
		return Expense{}, err
	}
	exp.Item = strings.TrimSpace(exp.Item)
	if exp.Item == "" || exp.AmountInr <= 0 {
		return Expense{}, fmt.Errorf("%w: item and positive amount_inr are required", ErrInvalidInput)
	}
	if strings.TrimSpace(exp.Category) == "" {
		exp.Category = classifyExpenseCategory(exp.Item)
	}
	if strings.TrimSpace(exp.RawText) == "" {
		exp.RawText = fmt.Sprintf("%s %.2f", exp.Item, exp.AmountInr)
	}
	exp.ExpenseID = newID("exp")
	exp.SeasonID = seasonID
	exp.FarmerID = farmerID
	exp.AmountInr = round2(exp.AmountInr)
	exp.CreatedAtMs = nowMs

	_, err := s.db.Exec(
		`INSERT INTO expenses (expense_id, season_id, farmer_id, raw_text, item, category, quantity_note, amount_inr, incurred_date, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		exp.ExpenseID, exp.SeasonID, exp.FarmerID, exp.RawText, exp.Item, exp.Category, exp.QuantityNote, exp.AmountInr, exp.IncurredDate, exp.CreatedAtMs,
	)
	if err != nil {
		return Expense{}, err
	}
	return exp, nil
}

// RecordHarvestYield records the farmer's harvest yield (in quintals) and returns the updated summary
// including the exact break-even price per quintal.
func (s *Store) RecordHarvestYield(farmerID, seasonID string, yieldQuintals float64) (SeasonSummary, error) {
	farmerID = normalizeID(farmerID)
	seasonID = strings.TrimSpace(seasonID)
	if yieldQuintals <= 0 {
		return SeasonSummary{}, fmt.Errorf("%w: yield_quintals must be greater than 0", ErrInvalidInput)
	}
	if _, err := s.getSeasonChecked(farmerID, seasonID); err != nil {
		return SeasonSummary{}, err
	}
	if _, err := s.db.Exec(
		`UPDATE seasons SET yield_quintals = ? WHERE season_id = ? AND farmer_id = ?`,
		round2(yieldQuintals), seasonID, farmerID,
	); err != nil {
		return SeasonSummary{}, err
	}
	return s.GetSeasonSummary(farmerID, seasonID)
}

// GetSeasonSummary computes deterministic total cost, cost per acre, and exact break-even
// price per quintal (once harvest yield > 0 is recorded), strictly isolated per farmerID.
func (s *Store) GetSeasonSummary(farmerID, seasonID string) (SeasonSummary, error) {
	farmerID = normalizeID(farmerID)
	sec, err := s.getSeasonChecked(farmerID, seasonID)
	if err != nil {
		return SeasonSummary{}, err
	}

	rows, err := s.db.Query(
		`SELECT expense_id, season_id, farmer_id, raw_text, item, category, quantity_note, amount_inr, incurred_date, created_at_ms
		 FROM expenses WHERE farmer_id = ? AND season_id = ? ORDER BY created_at_ms ASC`,
		farmerID, sec.SeasonID,
	)
	if err != nil {
		return SeasonSummary{}, err
	}
	defer rows.Close()

	expenses := []Expense{}
	catTotals := make(map[string]float64)
	var totalPaise int64
	for rows.Next() {
		var e Expense
		if err := rows.Scan(&e.ExpenseID, &e.SeasonID, &e.FarmerID, &e.RawText, &e.Item, &e.Category, &e.QuantityNote, &e.AmountInr, &e.IncurredDate, &e.CreatedAtMs); err != nil {
			return SeasonSummary{}, err
		}
		expenses = append(expenses, e)
		paise := int64(math.Round(e.AmountInr * 100))
		totalPaise += paise
		catTotals[e.Category] = round2(catTotals[e.Category] + e.AmountInr)
	}
	if err := rows.Err(); err != nil {
		return SeasonSummary{}, err
	}

	totalCost := float64(totalPaise) / 100.0
	costPerAcre := round2(totalCost / sec.Acres)

	var breakEven *float64
	hasYield := sec.YieldQuintals > 0
	if hasYield {
		be := round2(totalCost / sec.YieldQuintals)
		breakEven = &be
	}

	return SeasonSummary{
		Season:                 sec,
		ExpenseCount:           len(expenses),
		Expenses:               expenses,
		CategoryTotalsInr:      catTotals,
		TotalCostInr:           round2(totalCost),
		CostPerAcreInr:         costPerAcre,
		HasYield:               hasYield,
		YieldQuintals:          sec.YieldQuintals,
		BreakEvenPerQuintalInr: breakEven,
	}, nil
}

// SetStopped marks farmerID as opted out via STOP (halts all daily mandi rate alerts).
func (s *Store) SetStopped(farmerID string, stopped bool, nowMs int64) error {
	farmerID = normalizeID(farmerID)
	if farmerID == "" {
		return ErrInvalidInput
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureFarmerTx(tx, farmerID, nowMs); err != nil {
		return err
	}
	flag := 0
	stoppedAt := int64(0)
	if stopped {
		flag = 1
		stoppedAt = nowMs
	}
	if _, err := tx.Exec(`UPDATE farmers SET stopped = ?, stopped_at_ms = ? WHERE farmer_id = ?`, flag, stoppedAt, farmerID); err != nil {
		return err
	}
	return tx.Commit()
}

// IsStopped returns whether farmerID has sent STOP.
func (s *Store) IsStopped(farmerID string) (bool, error) {
	var flag int
	err := s.db.QueryRow(`SELECT stopped FROM farmers WHERE farmer_id = ?`, normalizeID(farmerID)).Scan(&flag)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return flag != 0, nil
}

// ListAlerts returns recorded daily mandi rate alerts for farmerID.
func (s *Store) ListAlerts(farmerID string) ([]AlertRecord, error) {
	rows, err := s.db.Query(
		`SELECT id, farmer_id, kind, body, created_at_ms FROM alerts_log WHERE farmer_id = ? ORDER BY id ASC`,
		normalizeID(farmerID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AlertRecord
	for rows.Next() {
		var a AlertRecord
		if err := rows.Scan(&a.ID, &a.FarmerID, &a.Kind, &a.Body, &a.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
