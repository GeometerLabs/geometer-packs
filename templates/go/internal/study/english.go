package study

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Feedback modes for English practice.
const (
	FeedbackFull       = "full"
	FeedbackButtonOnly = "button_only"
)

// Session statuses (distinguished explicitly per education-experiment.md).
const (
	SessionDelivered = "delivered"
	SessionStarted   = "started"
	SessionCompleted = "completed"
)

// DeliverLessonRequest triggers a daily English practice delivery (either scheduled nudge or on-demand).
type DeliverLessonRequest struct {
	LearnerID      string `json:"learnerId"`
	PackID         string `json:"packId,omitempty"`
	Day            string `json:"day,omitempty"`  // Optional override YYYY-MM-DD; defaults to store clock day
	Hour           *int   `json:"hour,omitempty"` // Optional override 0..23; defaults to store clock hour
	CheckSchedule  bool   `json:"checkSchedule,omitempty"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
}

// DeliveredPrompt is one prompt presented to the learner.
type DeliveredPrompt struct {
	Index         int               `json:"index"`
	Type          string            `json:"type"`
	Scenario      string            `json:"scenario"`
	Question      string            `json:"question"`
	Buttons       []FormattedButton `json:"buttons,omitempty"`
	RewritePrompt string            `json:"rewritePrompt,omitempty"`
	SampleDraft   string            `json:"sampleDraft,omitempty"`
}

// LessonDeliveryResponse reports the outcome of a daily lesson delivery.
type LessonDeliveryResponse struct {
	Delivered          bool              `json:"delivered"`
	SkippedReason      string            `json:"skippedReason,omitempty"`
	Duplicate          bool              `json:"duplicate"`
	SessionID          string            `json:"sessionId,omitempty"`
	PackID             string            `json:"packId,omitempty"`
	PackVersion        string            `json:"packVersion,omitempty"`
	LessonNumber       int               `json:"lessonNumber,omitempty"`
	LessonTitle        string            `json:"lessonTitle,omitempty"`
	Day                string            `json:"day,omitempty"`
	FeedbackMode       string            `json:"feedbackMode,omitempty"` // "full" or "button_only"
	SwitchedButtonOnly bool              `json:"switchedButtonOnly"`
	Prompts            []DeliveredPrompt `json:"prompts,omitempty"`
	Message            string            `json:"message,omitempty"`
	Budget             BudgetStatus      `json:"budget"`
}

// SubmitAnswerRequest submits one MCQ button tap or rewrite answer for a delivered English session.
type SubmitAnswerRequest struct {
	LearnerID      string `json:"learnerId"`
	SessionID      string `json:"sessionId"`
	PromptIndex    int    `json:"promptIndex"` // 1..5
	Answer         string `json:"answer"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
}

// RewriteFeedback is the strictly bounded rewrite response: original, cleaner version, one simple rule.
type RewriteFeedback struct {
	Original      string `json:"original"`
	Cleaner       string `json:"cleaner"`
	Rule          string `json:"rule"`
	TokensUsed    int    `json:"tokensUsed"`
	WithinCap     bool   `json:"withinCap"`
	ButtonOnlyMsg string `json:"buttonOnlyMsg,omitempty"`
}

// SubmitAnswerResponse returns deterministic MCQ scoring or bounded rewrite feedback plus session status.
type SubmitAnswerResponse struct {
	SessionID          string           `json:"sessionId"`
	PromptIndex        int              `json:"promptIndex"`
	PromptType         string           `json:"promptType"`
	Duplicate          bool             `json:"duplicate"`
	IsCorrect          bool             `json:"isCorrect"`
	Feedback           string           `json:"feedback"`
	Rewrite            *RewriteFeedback `json:"rewrite,omitempty"`
	SwitchedButtonOnly bool             `json:"switchedButtonOnly"`
	SessionStatus      string           `json:"sessionStatus"` // delivered | started | completed
	CompletedSessions  int              `json:"completedSessions"`
	CompletionNote     string           `json:"completionNote,omitempty"`
	Budget             BudgetStatus     `json:"budget"`
}

// PackProgress summarizes completed lessons in one pack.
type PackProgress struct {
	PackID            string `json:"packId"`
	PackVersion       string `json:"packVersion"`
	CompletedSessions int    `json:"completedSessions"`
	DeliveredSessions int    `json:"deliveredSessions"`
}

// ProgressSummary is the honest completion record read directly from SQLite.
type ProgressSummary struct {
	LearnerID         string         `json:"learnerId"`
	CompletedSessions int            `json:"completedSessions"`
	DeliveredOnly     int            `json:"deliveredOnly"`
	StartedOnly       int            `json:"startedOnly"`
	StreakDays        int            `json:"streakDays"`
	CompletionNote    string         `json:"completionNote"`
	Disclaimer        string         `json:"disclaimer"`
	Packs             []PackProgress `json:"packs"`
}

// HonestCompletionDisclaimer ensures completion records never claim fluency, certification, or job placement.
const HonestCompletionDisclaimer = "This records completed practice sessions only. It is not a fluency certificate, accredited proficiency test, or job placement guarantee."

// DeliverDailyLesson delivers one daily lesson at most once per (learner, pack, day) and per idempotencyKey.
func (svc *Service) DeliverDailyLesson(req DeliverLessonRequest) (LessonDeliveryResponse, error) {
	if svc.Settings.Mode != ModeEnglish {
		return LessonDeliveryResponse{}, errors.New("english practice is only available when mode is \"english\"")
	}
	learner, err := svc.Store.CheckAccess(req.LearnerID)
	if err != nil {
		return LessonDeliveryResponse{}, err
	}

	nowMs := svc.Store.NowMs()
	day := strings.TrimSpace(req.Day)
	if day == "" {
		day = svc.Settings.DayString(nowMs)
	}
	hour := svc.Settings.HourOfDay(nowMs)
	if req.Hour != nil {
		hour = *req.Hour
	}

	// Enforce chosen nudge hour if this is a scheduled tick.
	if req.CheckSchedule && hour < svc.Settings.English.DailyNudgeHour {
		return LessonDeliveryResponse{
			Delivered:     false,
			SkippedReason: "before_nudge_hour",
			Day:           day,
		}, nil
	}

	packID := strings.TrimSpace(req.PackID)
	if packID == "" {
		packID = svc.Settings.English.DefaultPackID
	}
	pack, ok := svc.Packs.Get(packID)
	if !ok {
		return LessonDeliveryResponse{}, fmt.Errorf("unknown practice pack %q", packID)
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	if idemKey == "" {
		idemKey = fmt.Sprintf("daily:%s:%s:%s", learner.LearnerID, pack.ID, day)
	}

	svc.Store.mu.Lock()
	defer svc.Store.mu.Unlock()

	tx, err := svc.Store.db.Begin()
	if err != nil {
		return LessonDeliveryResponse{}, err
	}
	defer tx.Rollback()

	// 1. Check idempotency key OR existing (learner, pack, day) session first:
	// retries/duplicate webhooks NEVER consume two sessions or extra budget.
	var existingSessionID, existingMode, existingPackVersion string
	var existingLessonNum int
	err = tx.QueryRow(
		`SELECT s.session_id, s.feedback_mode, s.pack_version, s.lesson_number
		 FROM english_deliveries d
		 JOIN english_sessions s ON s.session_id = d.session_id
		 WHERE d.idempotency_key = ?`,
		idemKey,
	).Scan(&existingSessionID, &existingMode, &existingPackVersion, &existingLessonNum)
	if errors.Is(err, sql.ErrNoRows) {
		err = tx.QueryRow(
			`SELECT session_id, feedback_mode, pack_version, lesson_number
			 FROM english_sessions
			 WHERE learner_id = ? AND pack_id = ? AND day = ?`,
			learner.LearnerID, pack.ID, day,
		).Scan(&existingSessionID, &existingMode, &existingPackVersion, &existingLessonNum)
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return LessonDeliveryResponse{}, err
	}
	if existingSessionID != "" {
		budgetSt, bErr := svc.Store.getDailyBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day)
		if bErr != nil {
			return LessonDeliveryResponse{}, bErr
		}
		lesson := lessonByNumber(pack, existingLessonNum)
		prompts := formatDeliveredPrompts(lesson, learner.PreferredLanguage, existingMode == FeedbackButtonOnly)
		return LessonDeliveryResponse{
			Delivered:          true,
			Duplicate:          true,
			SessionID:          existingSessionID,
			PackID:             pack.ID,
			PackVersion:        existingPackVersion,
			LessonNumber:       lesson.LessonNumber,
			LessonTitle:        lesson.Title,
			Day:                day,
			FeedbackMode:       existingMode,
			SwitchedButtonOnly: existingMode == FeedbackButtonOnly,
			Prompts:            prompts,
			Budget:             budgetSt,
		}, nil
	}

	// 2. Determine next lesson number based on completed count in this pack.
	var completedInPack int
	if err := tx.QueryRow(
		`SELECT COUNT(*) FROM english_sessions WHERE learner_id = ? AND pack_id = ? AND status = ?`,
		learner.LearnerID, pack.ID, SessionCompleted,
	).Scan(&completedInPack); err != nil {
		return LessonDeliveryResponse{}, err
	}
	lesson := pack.Lessons[completedInPack%len(pack.Lessons)]

	// 3. Check budget: charge 1 message for delivery; if rewrite token cap is already reached, switch cleanly to button-only mode!
	budgetSt, err := svc.Store.consumeBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day, 1, 0, 0)
	if err != nil {
		return LessonDeliveryResponse{}, err
	}
	if !budgetSt.Allowed {
		return LessonDeliveryResponse{
			Delivered:     false,
			SkippedReason: budgetSt.Reason,
			Day:           day,
			Message:       budgetLimitMessage(learner.PreferredLanguage, budgetSt),
			Budget:        budgetSt,
		}, nil
	}

	feedbackMode := FeedbackFull
	switchedButtonOnly := false
	if (svc.Settings.DailyBudget.MaxRewriteTokensPerDay > 0 && budgetSt.RewriteTokensUsed >= svc.Settings.DailyBudget.MaxRewriteTokensPerDay) ||
		(svc.Settings.DailyBudget.MaxTokensPerDay > 0 && budgetSt.TokensUsed >= svc.Settings.DailyBudget.MaxTokensPerDay) {
		feedbackMode = FeedbackButtonOnly
		switchedButtonOnly = true
	}

	var totalSessions int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM english_sessions`).Scan(&totalSessions); err != nil {
		return LessonDeliveryResponse{}, err
	}
	sessionID := fmt.Sprintf("eng-%d", totalSessions+1)

	mcqTotal := 0
	for _, p := range lesson.Prompts {
		if p.Type == PromptMCQ {
			mcqTotal++
		}
	}

	if _, err := tx.Exec(
		`INSERT INTO english_sessions (
			session_id, learner_id, pack_id, pack_version, lesson_number, day,
			status, feedback_mode, mcq_correct, mcq_total, rewrite_done,
			delivered_at_ms, started_at_ms, completed_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, 0, ?, 0, 0)`,
		sessionID, learner.LearnerID, pack.ID, pack.Version, lesson.LessonNumber, day,
		SessionDelivered, feedbackMode, mcqTotal, nowMs,
	); err != nil {
		return LessonDeliveryResponse{}, err
	}
	if _, err := tx.Exec(
		`INSERT INTO english_deliveries (idempotency_key, session_id, learner_id, pack_id, day, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?)`,
		idemKey, sessionID, learner.LearnerID, pack.ID, day, nowMs,
	); err != nil {
		return LessonDeliveryResponse{}, err
	}

	prompts := formatDeliveredPrompts(lesson, learner.PreferredLanguage, switchedButtonOnly)
	msgBody := composeLessonMessage(pack, lesson, prompts, switchedButtonOnly)
	if _, err := svc.Store.appendOutboxTx(tx, learner.LearnerID, "english_daily_lesson", msgBody, nowMs); err != nil {
		return LessonDeliveryResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		return LessonDeliveryResponse{}, err
	}

	return LessonDeliveryResponse{
		Delivered:          true,
		Duplicate:          false,
		SessionID:          sessionID,
		PackID:             pack.ID,
		PackVersion:        pack.Version,
		LessonNumber:       lesson.LessonNumber,
		LessonTitle:        lesson.Title,
		Day:                day,
		FeedbackMode:       feedbackMode,
		SwitchedButtonOnly: switchedButtonOnly,
		Prompts:            prompts,
		Message:            msgBody,
		Budget:             budgetSt,
	}, nil
}

// SubmitEnglishAnswer scores a button MCQ deterministically or returns bounded rewrite feedback under the daily cap.
func (svc *Service) SubmitEnglishAnswer(req SubmitAnswerRequest) (SubmitAnswerResponse, error) {
	if svc.Settings.Mode != ModeEnglish {
		return SubmitAnswerResponse{}, errors.New("english practice is only available when mode is \"english\"")
	}
	learner, err := svc.Store.CheckAccess(req.LearnerID)
	if err != nil {
		return SubmitAnswerResponse{}, err
	}

	svc.Store.mu.Lock()
	defer svc.Store.mu.Unlock()

	tx, err := svc.Store.db.Begin()
	if err != nil {
		return SubmitAnswerResponse{}, err
	}
	defer tx.Rollback()

	var packID, day, status, feedbackMode string
	var lessonNum int
	err = tx.QueryRow(
		`SELECT pack_id, lesson_number, day, status, feedback_mode
		 FROM english_sessions WHERE session_id = ? AND learner_id = ?`,
		req.SessionID, learner.LearnerID,
	).Scan(&packID, &lessonNum, &day, &status, &feedbackMode)
	if errors.Is(err, sql.ErrNoRows) {
		return SubmitAnswerResponse{}, errors.New("english session not found")
	}
	if err != nil {
		return SubmitAnswerResponse{}, err
	}

	pack, ok := svc.Packs.Get(packID)
	if !ok {
		return SubmitAnswerResponse{}, fmt.Errorf("pack %q not found", packID)
	}
	lesson := lessonByNumber(pack, lessonNum)
	if req.PromptIndex < 1 || req.PromptIndex > len(lesson.Prompts) {
		return SubmitAnswerResponse{}, fmt.Errorf("promptIndex must be 1..%d", len(lesson.Prompts))
	}
	prompt := lesson.Prompts[req.PromptIndex-1]

	// Idempotent check: if this prompt was already answered, do not double-charge or double-count.
	var prevAns, prevMode string
	var prevCorrect, prevTokens int
	err = tx.QueryRow(
		`SELECT answer_text, is_correct, feedback_mode, tokens_used
		 FROM english_answers WHERE session_id = ? AND prompt_index = ?`,
		req.SessionID, req.PromptIndex,
	).Scan(&prevAns, &prevCorrect, &prevMode, &prevTokens)
	if err == nil {
		budgetSt, _ := svc.Store.getDailyBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day)
		completedCount := countCompletedTx(tx, learner.LearnerID)
		return SubmitAnswerResponse{
			SessionID:          req.SessionID,
			PromptIndex:        req.PromptIndex,
			PromptType:         prompt.Type,
			Duplicate:          true,
			IsCorrect:          prevCorrect == 1,
			Feedback:           "Already recorded for this prompt.",
			SwitchedButtonOnly: prevMode == FeedbackButtonOnly,
			SessionStatus:      status,
			CompletedSessions:  completedCount,
			CompletionNote:     formatCompletionNote(completedCount),
			Budget:             budgetSt,
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return SubmitAnswerResponse{}, err
	}

	nowMs := svc.Store.NowMs()
	var (
		isCorrect          bool
		feedback           string
		rewriteOut         *RewriteFeedback
		usedMode           = feedbackMode
		tokensUsed         = 0
		switchedButtonOnly = false
		budgetSt           BudgetStatus
	)

	switch prompt.Type {
	case PromptMCQ:
		choice := strings.ToUpper(strings.TrimSpace(req.Answer))
		if choice != "A" && choice != "B" && choice != "C" {
			return SubmitAnswerResponse{}, fmt.Errorf("MCQ answer must be A, B, or C, got %q", req.Answer)
		}
		isCorrect = choice == strings.ToUpper(prompt.CorrectOption)
		expl := pickLang(prompt.Explanation, learner.PreferredLanguage)
		if isCorrect {
			feedback = correctPrefix(learner.PreferredLanguage) + " " + expl
		} else {
			feedback = wrongPrefix(learner.PreferredLanguage, prompt.CorrectOption) + " " + expl
		}
		// Deterministic button scoring consumes 0 model tokens.
		budgetSt, err = svc.Store.consumeBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day, 1, 0, 0)
		if err != nil {
			return SubmitAnswerResponse{}, err
		}
		if !budgetSt.Allowed {
			return SubmitAnswerResponse{}, errors.New(budgetLimitMessage(learner.PreferredLanguage, budgetSt))
		}

	case PromptRewrite:
		original := strings.TrimSpace(req.Answer)
		if original == "" {
			return SubmitAnswerResponse{}, errors.New("rewrite answer cannot be empty")
		}
		fbText, cleaner, rule := buildBoundedRewriteFeedback(original, prompt)
		estTokens := EstimateTokens(fbText)
		if svc.Settings.DailyBudget.MaxRewriteTokensPerDay > 0 && estTokens > svc.Settings.DailyBudget.MaxRewriteTokensPerDay {
			// Strictly bound single-response token estimate to cap.
			fbText = truncateToTokenBudget(fbText, svc.Settings.DailyBudget.MaxRewriteTokensPerDay)
			estTokens = EstimateTokens(fbText)
		}

		// Try to consume rewrite tokens. If cap reached, switch cleanly to button-only mode!
		budgetSt, err = svc.Store.consumeBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day, 1, estTokens, estTokens)
		if err != nil {
			return SubmitAnswerResponse{}, err
		}
		if !budgetSt.Allowed && (budgetSt.Reason == "daily_rewrite_tokens_cap" || budgetSt.Reason == "daily_tokens_cap") {
			// Graceful fallback: switch session & future packs today to button-only mode (0 rewrite tokens).
			switchedButtonOnly = true
			usedMode = FeedbackButtonOnly
			tokensUsed = 0
			isCorrect = true
			msg := "Daily rewrite feedback cap reached. Switching cleanly to button-only practice for today (0 model tokens used). Reference model sentence: " + cleaner
			feedback = msg
			rewriteOut = &RewriteFeedback{
				Original:      original,
				Cleaner:       cleaner,
				Rule:          rule,
				TokensUsed:    0,
				WithinCap:     false,
				ButtonOnlyMsg: msg,
			}
			// Update session to button_only so completion counts button prompts cleanly.
			if _, err := tx.Exec(`UPDATE english_sessions SET feedback_mode = ? WHERE session_id = ?`, FeedbackButtonOnly, req.SessionID); err != nil {
				return SubmitAnswerResponse{}, err
			}
			feedbackMode = FeedbackButtonOnly
			// Re-read current budget without failing.
			budgetSt, _ = svc.Store.getDailyBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day)
		} else if !budgetSt.Allowed {
			return SubmitAnswerResponse{}, errors.New(budgetLimitMessage(learner.PreferredLanguage, budgetSt))
		} else {
			tokensUsed = estTokens
			isCorrect = true
			feedback = fbText
			rewriteOut = &RewriteFeedback{
				Original:   original,
				Cleaner:    cleaner,
				Rule:       rule,
				TokensUsed: tokensUsed,
				WithinCap:  true,
			}
		}
	}

	corrInt := 0
	if isCorrect {
		corrInt = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO english_answers (session_id, prompt_index, answer_text, is_correct, feedback_mode, tokens_used, answered_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		req.SessionID, req.PromptIndex, strings.TrimSpace(req.Answer), corrInt, usedMode, tokensUsed, nowMs,
	); err != nil {
		return SubmitAnswerResponse{}, err
	}

	// Recalculate session progress and completion state.
	var answeredMCQs, correctMCQs, rewriteDone int
	rows, err := tx.Query(`SELECT prompt_index, is_correct FROM english_answers WHERE session_id = ?`, req.SessionID)
	if err != nil {
		return SubmitAnswerResponse{}, err
	}
	for rows.Next() {
		var pIdx, pCorr int
		if err := rows.Scan(&pIdx, &pCorr); err != nil {
			rows.Close()
			return SubmitAnswerResponse{}, err
		}
		if pIdx >= 1 && pIdx <= len(lesson.Prompts) {
			if lesson.Prompts[pIdx-1].Type == PromptMCQ {
				answeredMCQs++
				if pCorr == 1 {
					correctMCQs++
				}
			} else {
				rewriteDone = 1
			}
		}
	}
	rows.Close()

	newStatus := SessionStarted
	completedAt := int64(0)
	if (feedbackMode == FeedbackButtonOnly && answeredMCQs >= 4) || (answeredMCQs >= 4 && rewriteDone == 1) {
		newStatus = SessionCompleted
		completedAt = nowMs
	}

	if _, err := tx.Exec(
		`UPDATE english_sessions
		 SET status = ?,
		     mcq_correct = ?,
		     rewrite_done = ?,
		     started_at_ms = CASE WHEN started_at_ms = 0 THEN ? ELSE started_at_ms END,
		     completed_at_ms = CASE WHEN ? > 0 AND completed_at_ms = 0 THEN ? ELSE completed_at_ms END
		 WHERE session_id = ?`,
		newStatus, correctMCQs, rewriteDone, nowMs, completedAt, completedAt, req.SessionID,
	); err != nil {
		return SubmitAnswerResponse{}, err
	}

	completedCount := countCompletedTx(tx, learner.LearnerID)
	completionNote := ""
	outboxBody := feedback
	if newStatus == SessionCompleted {
		completionNote = formatCompletionNote(completedCount)
		outboxBody = fmt.Sprintf("%s\n\n%s\n%s", feedback, completionNote, HonestCompletionDisclaimer)
	}
	if _, err := svc.Store.appendOutboxTx(tx, learner.LearnerID, "english_feedback", outboxBody, nowMs); err != nil {
		return SubmitAnswerResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		return SubmitAnswerResponse{}, err
	}

	return SubmitAnswerResponse{
		SessionID:          req.SessionID,
		PromptIndex:        req.PromptIndex,
		PromptType:         prompt.Type,
		Duplicate:          false,
		IsCorrect:          isCorrect,
		Feedback:           feedback,
		Rewrite:            rewriteOut,
		SwitchedButtonOnly: switchedButtonOnly,
		SessionStatus:      newStatus,
		CompletedSessions:  completedCount,
		CompletionNote:     completionNote,
		Budget:             budgetSt,
	}, nil
}

// GetProgress reads completed sessions, streak, and pack progress directly from SQLite.
// Delivered or merely started sessions are NEVER counted as completed.
func (svc *Service) GetProgress(learnerID string) (ProgressSummary, error) {
	if svc.Settings.Mode != ModeEnglish {
		return ProgressSummary{}, errors.New("progress is only available in english mode")
	}
	learner, err := svc.Store.GetLearner(learnerID)
	if err != nil {
		return ProgressSummary{}, err
	}

	svc.Store.mu.Lock()
	defer svc.Store.mu.Unlock()

	summary := ProgressSummary{
		LearnerID:  learner.LearnerID,
		Disclaimer: HonestCompletionDisclaimer,
		Packs:      []PackProgress{},
	}

	rows, err := svc.Store.db.Query(
		`SELECT pack_id, pack_version, day, status FROM english_sessions WHERE learner_id = ? ORDER BY day ASC`,
		learner.LearnerID,
	)
	if err != nil {
		return ProgressSummary{}, err
	}
	defer rows.Close()

	packMap := map[string]*PackProgress{}
	var packOrder []string
	completedDays := map[string]bool{}

	for rows.Next() {
		var packID, packVer, day, st string
		if err := rows.Scan(&packID, &packVer, &day, &st); err != nil {
			return ProgressSummary{}, err
		}
		pp, ok := packMap[packID]
		if !ok {
			pp = &PackProgress{PackID: packID, PackVersion: packVer}
			packMap[packID] = pp
			packOrder = append(packOrder, packID)
		}
		pp.DeliveredSessions++
		switch st {
		case SessionCompleted:
			summary.CompletedSessions++
			pp.CompletedSessions++
			completedDays[day] = true
		case SessionStarted:
			summary.StartedOnly++
		default:
			summary.DeliveredOnly++
		}
	}
	if err := rows.Err(); err != nil {
		return ProgressSummary{}, err
	}

	for _, id := range packOrder {
		summary.Packs = append(summary.Packs, *packMap[id])
	}
	summary.StreakDays = computeStreak(completedDays)
	summary.CompletionNote = formatCompletionNote(summary.CompletedSessions)
	return summary, nil
}

func computeStreak(days map[string]bool) int {
	if len(days) == 0 {
		return 0
	}
	var parsed []time.Time
	for d := range days {
		t, err := time.Parse("2006-01-02", d)
		if err == nil {
			parsed = append(parsed, t)
		}
	}
	if len(parsed) == 0 {
		return 0
	}
	// Find latest completed day and count consecutive backwards days.
	latest := parsed[0]
	for _, t := range parsed[1:] {
		if t.After(latest) {
			latest = t
		}
	}
	streak := 0
	cur := latest
	for {
		key := cur.Format("2006-01-02")
		if !days[key] {
			break
		}
		streak++
		cur = cur.AddDate(0, 0, -1)
	}
	return streak
}

func countCompletedTx(tx *sql.Tx, learnerID string) int {
	var n int
	_ = tx.QueryRow(`SELECT COUNT(*) FROM english_sessions WHERE learner_id = ? AND status = ?`, learnerID, SessionCompleted).Scan(&n)
	return n
}

func formatCompletionNote(completed int) string {
	if completed == 1 {
		return "Completed 1 practice session"
	}
	return fmt.Sprintf("Completed %d practice sessions", completed)
}

func lessonByNumber(pack PracticePack, num int) PracticeLesson {
	for _, l := range pack.Lessons {
		if l.LessonNumber == num {
			return l
		}
	}
	return pack.Lessons[0]
}

func formatDeliveredPrompts(lesson PracticeLesson, lang string, buttonOnly bool) []DeliveredPrompt {
	out := make([]DeliveredPrompt, 0, len(lesson.Prompts))
	for _, p := range lesson.Prompts {
		if buttonOnly && p.Type == PromptRewrite {
			continue
		}
		dp := DeliveredPrompt{
			Index:         p.Index,
			Type:          p.Type,
			Scenario:      pickLang(p.Scenario, lang),
			Question:      p.Question,
			RewritePrompt: p.RewritePrompt,
			SampleDraft:   p.SampleDraft,
		}
		for _, opt := range p.Options {
			dp.Buttons = append(dp.Buttons, FormattedButton{
				ID:    opt.ID,
				Label: pickLang(opt.Text, lang),
			})
		}
		out = append(out, dp)
	}
	return out
}

func composeLessonMessage(pack PracticePack, lesson PracticeLesson, prompts []DeliveredPrompt, buttonOnly bool) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("Pack: %s (v%s) — Lesson %d: %s\n", pack.Title, pack.Version, lesson.LessonNumber, lesson.Title))
	if buttonOnly {
		b.WriteString("(Button-only mode: daily rewrite cap reached, 0 model tokens.)\n")
	}
	for _, p := range prompts {
		b.WriteString(fmt.Sprintf("\n%d. %s\n   %s\n", p.Index, p.Scenario, p.Question))
		for _, btn := range p.Buttons {
			b.WriteString(fmt.Sprintf("   [%s] %s\n", btn.ID, btn.Label))
		}
		if p.Type == PromptRewrite {
			b.WriteString(fmt.Sprintf("   Rewrite: %s\n", p.RewritePrompt))
		}
	}
	b.WriteString("\nReply STOP anytime to pause daily practice reminders.")
	return b.String()
}

func buildBoundedRewriteFeedback(original string, prompt PracticePrompt) (full string, cleaner string, rule string) {
	// Keep feedback short, sober, structured: Original / Cleaner / Rule — no lecturing.
	orig := strings.TrimSpace(original)
	if len(orig) > 160 {
		orig = orig[:157] + "..."
	}
	cleaner = strings.TrimSpace(prompt.CleanVersion)
	rule = strings.TrimSpace(prompt.Rule)
	full = fmt.Sprintf("Original: %s\nCleaner: %s\nRule: %s", orig, cleaner, rule)
	return full, cleaner, rule
}

func truncateToTokenBudget(text string, maxTokens int) string {
	if maxTokens <= 0 {
		return ""
	}
	maxChars := maxTokens * 4
	if len(text) <= maxChars {
		return text
	}
	if maxChars <= 3 {
		return text[:maxChars]
	}
	return text[:maxChars-3] + "..."
}
