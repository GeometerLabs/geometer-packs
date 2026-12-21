package study

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// BudgetStatus describes a learner's remaining daily allowance after a check or charge.
type BudgetStatus struct {
	Day                    string `json:"day"`
	Allowed                bool   `json:"allowed"`
	Reason                 string `json:"reason,omitempty"`
	MessagesUsed           int    `json:"messagesUsed"`
	MaxMessagesPerDay      int    `json:"maxMessagesPerDay"`
	TokensUsed             int    `json:"tokensUsed"`
	MaxTokensPerDay        int    `json:"maxTokensPerDay"`
	RewriteTokensUsed      int    `json:"rewriteTokensUsed"`
	MaxRewriteTokensPerDay int    `json:"maxRewriteTokensPerDay"`
}

// DayString returns YYYY-MM-DD in the configured timezone for the given epoch ms.
func (s Settings) DayString(ms int64) string {
	return time.UnixMilli(ms).In(s.location()).Format("2006-01-02")
}

// HourOfDay returns 0..23 in the configured timezone for the given epoch ms.
func (s Settings) HourOfDay(ms int64) int {
	return time.UnixMilli(ms).In(s.location()).Hour()
}

// GetDailyBudget reads a learner's current usage for day.
func (s *Store) GetDailyBudget(cfg DailyBudgetConfig, learnerID, day string) (BudgetStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getDailyBudgetLocked(cfg, learnerID, day)
}

func (s *Store) getDailyBudgetLocked(cfg DailyBudgetConfig, learnerID, day string) (BudgetStatus, error) {
	return queryDailyBudget(s.db, cfg, learnerID, day)
}

func (s *Store) getDailyBudgetTx(tx *sql.Tx, cfg DailyBudgetConfig, learnerID, day string) (BudgetStatus, error) {
	return queryDailyBudget(tx, cfg, learnerID, day)
}

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

func queryDailyBudget(q rowQuerier, cfg DailyBudgetConfig, learnerID, day string) (BudgetStatus, error) {
	st := BudgetStatus{
		Day:                    day,
		Allowed:                true,
		MaxMessagesPerDay:      cfg.MaxMessagesPerDay,
		MaxTokensPerDay:        cfg.MaxTokensPerDay,
		MaxRewriteTokensPerDay: cfg.MaxRewriteTokensPerDay,
	}
	err := q.QueryRow(
		`SELECT messages_used, tokens_used, rewrite_tokens_used FROM daily_budget WHERE learner_id = ? AND day = ?`,
		learnerID, day,
	).Scan(&st.MessagesUsed, &st.TokensUsed, &st.RewriteTokensUsed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return st, err
	}
	if st.MessagesUsed >= cfg.MaxMessagesPerDay {
		st.Allowed = false
		st.Reason = "daily_messages_cap"
	} else if cfg.MaxTokensPerDay > 0 && st.TokensUsed >= cfg.MaxTokensPerDay {
		st.Allowed = false
		st.Reason = "daily_tokens_cap"
	}
	return st, nil
}

// ConsumeBudgetTx checks hard per-user daily caps and atomically increments usage inside tx.
// If any cap would be exceeded, it returns Allowed=false without modifying the database.
func (s *Store) consumeBudgetTx(tx *sql.Tx, cfg DailyBudgetConfig, learnerID, day string, msgCost, tokenCost, rewriteTokenCost int) (BudgetStatus, error) {
	st := BudgetStatus{
		Day:                    day,
		Allowed:                true,
		MaxMessagesPerDay:      cfg.MaxMessagesPerDay,
		MaxTokensPerDay:        cfg.MaxTokensPerDay,
		MaxRewriteTokensPerDay: cfg.MaxRewriteTokensPerDay,
	}
	err := tx.QueryRow(
		`SELECT messages_used, tokens_used, rewrite_tokens_used FROM daily_budget WHERE learner_id = ? AND day = ?`,
		learnerID, day,
	).Scan(&st.MessagesUsed, &st.TokensUsed, &st.RewriteTokensUsed)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return st, err
	}

	if msgCost > 0 && st.MessagesUsed+msgCost > cfg.MaxMessagesPerDay {
		st.Allowed = false
		st.Reason = "daily_messages_cap"
		return st, nil
	}
	if tokenCost > 0 && cfg.MaxTokensPerDay > 0 && st.TokensUsed+tokenCost > cfg.MaxTokensPerDay {
		st.Allowed = false
		st.Reason = "daily_tokens_cap"
		return st, nil
	}
	if rewriteTokenCost > 0 && cfg.MaxRewriteTokensPerDay > 0 && st.RewriteTokensUsed+rewriteTokenCost > cfg.MaxRewriteTokensPerDay {
		st.Allowed = false
		st.Reason = "daily_rewrite_tokens_cap"
		return st, nil
	}

	_, err = tx.Exec(
		`INSERT INTO daily_budget (learner_id, day, messages_used, tokens_used, rewrite_tokens_used)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(learner_id, day) DO UPDATE SET
		   messages_used = messages_used + excluded.messages_used,
		   tokens_used = tokens_used + excluded.tokens_used,
		   rewrite_tokens_used = rewrite_tokens_used + excluded.rewrite_tokens_used`,
		learnerID, day, msgCost, tokenCost, rewriteTokenCost,
	)
	if err != nil {
		return st, err
	}
	st.MessagesUsed += msgCost
	st.TokensUsed += tokenCost
	st.RewriteTokensUsed += rewriteTokenCost
	return st, nil
}

// EstimateTokens computes a deterministic, conservative token estimate for bounded responses.
func EstimateTokens(text string) int {
	if len(text) == 0 {
		return 0
	}
	// Conservative approximation: ~4 chars per token, minimum 1.
	n := (len(text) + 3) / 4
	if n < 1 {
		return 1
	}
	return n
}

func budgetLimitMessage(lang string, st BudgetStatus) string {
	switch lang {
	case "hi":
		return fmt.Sprintf("आज की दैनिक सीमा पूरी हो गई है (%d/%d संदेश)। कल फिर से अभ्यास करें। रोकने के लिए STOP लिखें।", st.MessagesUsed, st.MaxMessagesPerDay)
	case "kn":
		return fmt.Sprintf("ಇಂದಿನ ದೈನಂದಿನ ಮಿತಿ ಮುಗಿದಿದೆ (%d/%d ಸಂದೇಶಗಳು). ನಾಳೆ ಮತ್ತೆ ಪ್ರಯತ್ನಿಸಿ. ನಿಲ್ಲಿಸಲು STOP ಎಂದು ಕಳುಹಿಸಿ.", st.MessagesUsed, st.MaxMessagesPerDay)
	case "ml":
		return fmt.Sprintf("ഇന്നത്തെ ദൈനംദിന പരിധി പൂർത്തിയായി (%d/%d സന്ദേശങ്ങൾ). നാളെ വീണ്ടും ശ്രമിക്കുക. നിർത്താൻ STOP അയയ്ക്കുക.", st.MessagesUsed, st.MaxMessagesPerDay)
	default:
		return fmt.Sprintf("Daily study limit reached (%d/%d messages, %d/%d tokens). Please continue tomorrow. Reply STOP to end.", st.MessagesUsed, st.MaxMessagesPerDay, st.TokensUsed, st.MaxTokensPerDay)
	}
}
