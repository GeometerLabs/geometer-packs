package billvault

import (
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// SentReminder records one pre-expiry reminder fired for a bill milestone.
type SentReminder struct {
	BillID        string `json:"bill_id"`
	MilestoneDays int    `json:"milestone_days"`
	UserID        string `json:"user_id"`
	SentAtMs      int64  `json:"sent_at_ms"`
	Message       string `json:"message"`
}

// SpikeAlert records an abnormal utility-bill jump (>40% above the 3-month rolling average).
type SpikeAlert struct {
	AlertID       string  `json:"alert_id"`
	BillID        string  `json:"bill_id"`
	UserID        string  `json:"user_id"`
	Category      string  `json:"category"`
	AmountInr     int64   `json:"amount_inr"`
	RollingAvgInr float64 `json:"rolling_avg_inr"`
	PctAbove      float64 `json:"pct_above"`
	Message       string  `json:"message"`
	CreatedAtMs   int64   `json:"created_at_ms"`
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func (v *Vault) isUtilityCategory(cat string) bool {
	c := normalizeCategory(cat)
	for _, u := range v.Settings.UtilityCategories {
		if normalizeCategory(u) == c {
			return true
		}
	}
	return false
}

// detectAndRecordSpikeTx compares a newly confirmed utility bill against the user's
// 3-month rolling average for the same category. If strictly greater than SpikeThresholdPct
// (default 40%), it records a SpikeAlert and queues a notice to the user (unless stopped).
func (v *Vault) detectAndRecordSpikeTx(tx *sql.Tx, bill Bill, nowMs int64) (*SpikeAlert, error) {
	if !v.isUtilityCategory(bill.Category) {
		return nil, nil
	}
	billDate, err := time.Parse("2006-01-02", bill.PurchaseDate)
	if err != nil {
		return nil, nil
	}
	windowStart := billDate.AddDate(0, -RollingWindowMonths, -5).Format("2006-01-02")

	rows, err := tx.Query(
		`SELECT amount_inr FROM bills
		 WHERE user_id = ? AND category = ? AND bill_id != ?
		   AND purchase_date < ? AND purchase_date >= ?
		 ORDER BY purchase_date DESC LIMIT 3`,
		bill.UserID, bill.Category, bill.BillID, bill.PurchaseDate, windowStart,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var sum int64
	var count int
	for rows.Next() {
		var amt int64
		if err := rows.Scan(&amt); err != nil {
			return nil, err
		}
		sum += amt
		count++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, nil
	}

	avg := float64(sum) / float64(count)
	if avg <= 0 {
		return nil, nil
	}
	pctAbove := ((float64(bill.AmountInr) - avg) / avg) * 100.0
	if pctAbove <= v.Settings.SpikeThresholdPct {
		return nil, nil
	}

	avgRounded := round2(avg)
	pctRounded := round2(pctAbove)
	msg := fmt.Sprintf(
		"Spike alert (%s): Your %s bill of ₹%d is %.1f%% above your %d-bill 3-month average of ₹%.2f. Check meter reading or tariff charges.",
		bill.Category, bill.Item, bill.AmountInr, pctRounded, count, avgRounded,
	)
	alert := &SpikeAlert{
		AlertID:       newID("spike"),
		BillID:        bill.BillID,
		UserID:        bill.UserID,
		Category:      bill.Category,
		AmountInr:     bill.AmountInr,
		RollingAvgInr: avgRounded,
		PctAbove:      pctRounded,
		Message:       msg,
		CreatedAtMs:   nowMs,
	}

	_, err = tx.Exec(
		`INSERT INTO spike_alerts (alert_id, bill_id, user_id, category, amount_inr, rolling_avg_inr, pct_above, message, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		alert.AlertID, alert.BillID, alert.UserID, alert.Category, alert.AmountInr, alert.RollingAvgInr, alert.PctAbove, alert.Message, alert.CreatedAtMs,
	)
	if err != nil {
		return nil, err
	}

	var stopped int
	_ = tx.QueryRow(`SELECT stopped FROM users WHERE user_id = ?`, bill.UserID).Scan(&stopped)
	if stopped == 0 {
		if err := appendOutboxTx(tx, bill.UserID, "spike_alert", msg, nowMs); err != nil {
			return nil, err
		}
	}
	return alert, nil
}

func getSpikeByBillTx(tx *sql.Tx, userID, billID string) (*SpikeAlert, error) {
	var a SpikeAlert
	err := tx.QueryRow(
		`SELECT alert_id, bill_id, user_id, category, amount_inr, rolling_avg_inr, pct_above, message, created_at_ms
		 FROM spike_alerts WHERE bill_id = ? AND user_id = ?`,
		billID, userID,
	).Scan(&a.AlertID, &a.BillID, &a.UserID, &a.Category, &a.AmountInr, &a.RollingAvgInr, &a.PctAbove, &a.Message, &a.CreatedAtMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// daysBetweenDates computes exact calendar days from startDate to endDate (both YYYY-MM-DD).
func daysBetweenDates(startDate, endDate string) (int, error) {
	s, err := time.Parse("2006-01-02", strings.TrimSpace(startDate))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid date %q", ErrInvalidInput, startDate)
	}
	e, err := time.Parse("2006-01-02", strings.TrimSpace(endDate))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid date %q", ErrInvalidInput, endDate)
	}
	return int(e.Sub(s).Hours() / 24), nil
}

// pickMilestone returns the tightest configured milestone m such that 0 <= daysUntil <= m.
// For default milestones [15, 3]:
//   - daysUntil in [4..15] -> milestone 15
//   - daysUntil in [0..3]  -> milestone 3
//   - daysUntil > 15 or < 0 -> (0, false)
func pickMilestone(daysUntil int, milestones []int) (int, bool) {
	if daysUntil < 0 || len(milestones) == 0 {
		return 0, false
	}
	sorted := append([]int(nil), milestones...)
	sort.Ints(sorted) // ascending, e.g. [3, 15]
	for _, m := range sorted {
		if m >= 0 && daysUntil <= m {
			return m, true
		}
	}
	return 0, false
}

// RunDueReminders scans confirmed bills with expiry dates and fires due pre-expiry reminders
// (default 15 days and 3 days before expiry). Each (bill_id, milestone_days) is recorded
// atomically in SQLite with a primary key constraint so a reminder fires at most once
// per milestone even across process restarts. Users who sent STOP or dismissed the bill are skipped.
func (v *Vault) RunDueReminders(todayDate string, nowMs int64) ([]SentReminder, error) {
	if err := validateDate("today", todayDate, true); err != nil {
		return nil, err
	}

	tx, err := v.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	rows, err := tx.Query(
		`SELECT b.bill_id, b.user_id, b.item, b.seller, b.expiry_date, b.category
		 FROM bills b
		 INNER JOIN users u ON u.user_id = b.user_id
		 WHERE b.expiry_date != ''
		   AND b.dismissed_reminders = 0
		   AND u.stopped = 0
		 ORDER BY b.expiry_date ASC, b.bill_id ASC`,
	)
	if err != nil {
		return nil, err
	}

	type candidate struct {
		billID     string
		userID     string
		item       string
		seller     string
		expiryDate string
		category   string
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.billID, &c.userID, &c.item, &c.seller, &c.expiryDate, &c.category); err != nil {
			rows.Close()
			return nil, err
		}
		candidates = append(candidates, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	var fired []SentReminder
	for _, c := range candidates {
		daysUntil, err := daysBetweenDates(todayDate, c.expiryDate)
		if err != nil {
			continue
		}
		milestone, ok := pickMilestone(daysUntil, v.Settings.ReminderDaysBefore)
		if !ok {
			continue
		}

		msg := fmt.Sprintf(
			"Renewal/warranty reminder (%d-day mark): %s (%s, from %s) expires on %s (%d day(s) left). Reply STOP to stop reminders.",
			milestone, c.item, c.category, c.seller, c.expiryDate, daysUntil,
		)
		res, err := tx.Exec(
			`INSERT OR IGNORE INTO sent_reminders (bill_id, milestone_days, user_id, sent_at_ms, message) VALUES (?, ?, ?, ?, ?)`,
			c.billID, milestone, c.userID, nowMs, msg,
		)
		if err != nil {
			return nil, err
		}
		n, _ := res.RowsAffected()
		if n == 0 {
			// Already fired previously (including before a restart).
			continue
		}
		if err := appendOutboxTx(tx, c.userID, "expiry_reminder", msg, nowMs); err != nil {
			return nil, err
		}
		fired = append(fired, SentReminder{
			BillID:        c.billID,
			MilestoneDays: milestone,
			UserID:        c.userID,
			SentAtMs:      nowMs,
			Message:       msg,
		})
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return fired, nil
}

// ListSentReminders lists sent pre-expiry reminders for userID.
func (v *Vault) ListSentReminders(userID string) ([]SentReminder, error) {
	rows, err := v.db.Query(
		`SELECT bill_id, milestone_days, user_id, sent_at_ms, message
		 FROM sent_reminders WHERE user_id = ? ORDER BY sent_at_ms ASC`,
		normalizeUserID(userID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SentReminder
	for rows.Next() {
		var r SentReminder
		if err := rows.Scan(&r.BillID, &r.MilestoneDays, &r.UserID, &r.SentAtMs, &r.Message); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ListSpikeAlerts lists recorded utility spike alerts for userID.
func (v *Vault) ListSpikeAlerts(userID string) ([]SpikeAlert, error) {
	rows, err := v.db.Query(
		`SELECT alert_id, bill_id, user_id, category, amount_inr, rolling_avg_inr, pct_above, message, created_at_ms
		 FROM spike_alerts WHERE user_id = ? ORDER BY created_at_ms ASC`,
		normalizeUserID(userID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SpikeAlert
	for rows.Next() {
		var a SpikeAlert
		if err := rows.Scan(&a.AlertID, &a.BillID, &a.UserID, &a.Category, &a.AmountInr, &a.RollingAvgInr, &a.PctAbove, &a.Message, &a.CreatedAtMs); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
