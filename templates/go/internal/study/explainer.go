package study

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Citation is the mandatory source footer attached to every explanation.
type Citation struct {
	Title        string `json:"title"`
	Reference    string `json:"reference"`    // URL or NCERT chapter
	RevisionDate string `json:"revisionDate"` // Revision or snapshot date
	Kind         string `json:"kind"`
	License      string `json:"license,omitempty"`
}

// FormattedQuestion is a localized check question returned to the learner.
type FormattedQuestion struct {
	Index   int               `json:"index"`
	Prompt  string            `json:"prompt"`
	Buttons []FormattedButton `json:"buttons"`
}

// FormattedButton is a deterministic MCQ option button.
type FormattedButton struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// ExplainRequest asks the Study Explainer to explain a topic from grounded sources only.
type ExplainRequest struct {
	LearnerID      string `json:"learnerId"`
	Query          string `json:"query"`
	Language       string `json:"language,omitempty"`
	Grade          int    `json:"grade,omitempty"`
	IdempotencyKey string `json:"idempotencyKey,omitempty"`
}

// ExplainResponse is the strictly grounded explanation + 3 check questions + mandatory source footer.
type ExplainResponse struct {
	SessionID         string              `json:"sessionId,omitempty"`
	Refused           bool                `json:"refused"`
	RefusalReason     string              `json:"refusalReason,omitempty"`
	BudgetExceeded    bool                `json:"budgetExceeded"`
	Language          string              `json:"language"`
	Grade             int                 `json:"grade"`
	Explanation       string              `json:"explanation"`
	KeyTerms          []KeyTerm           `json:"keyTerms,omitempty"`
	CheckQuestions    []FormattedQuestion `json:"checkQuestions,omitempty"`
	Citation          *Citation           `json:"citation,omitempty"`
	Footer            string              `json:"footer,omitempty"`
	FullMessage       string              `json:"fullMessage"`
	FetchedFromOnline bool                `json:"fetchedFromOnline"`
	NetworkCallsTotal int64               `json:"networkCallsTotal"`
	Budget            BudgetStatus        `json:"budget"`
}

// AnswerCheckRequest submits a learner's button choice for one of the 3 check questions.
type AnswerCheckRequest struct {
	LearnerID      string `json:"learnerId"`
	SessionID      string `json:"sessionId"`
	QuestionIndex  int    `json:"questionIndex"` // 1..3
	SelectedOption string `json:"selectedOption"`
}

// AnswerCheckResponse reports deterministic scoring and a plain-language explanation from the source.
type AnswerCheckResponse struct {
	SessionID      string `json:"sessionId"`
	QuestionIndex  int    `json:"questionIndex"`
	SelectedOption string `json:"selectedOption"`
	CorrectOption  string `json:"correctOption"`
	IsCorrect      bool   `json:"isCorrect"`
	Feedback       string `json:"feedback"`
	ScoreSoFar     int    `json:"scoreSoFar"`
	AnsweredSoFar  int    `json:"answeredSoFar"`
	TotalQuestions int    `json:"totalQuestions"`
}

// Service coordinates Store, Settings, SourceLoader, and PackLoader for both W3.3 and W3.4.
type Service struct {
	Settings Settings
	Store    *Store
	Sources  *SourceLoader
	Packs    *PackLoader
}

// NewService constructs a Service for either explainer or english mode.
func NewService(settings Settings, store *Store, sources *SourceLoader, packs *PackLoader) (*Service, error) {
	if err := ValidateSettings(settings); err != nil {
		return nil, err
	}
	if store == nil {
		return nil, errors.New("store is required")
	}
	return &Service{
		Settings: settings,
		Store:    store,
		Sources:  sources,
		Packs:    packs,
	}, nil
}

// Explain handles a Study Explainer query strictly from grounded sources.
func (svc *Service) Explain(ctx context.Context, req ExplainRequest) (ExplainResponse, error) {
	if svc.Settings.Mode != ModeExplainer {
		return ExplainResponse{}, errors.New("explainer is only available when mode is \"explainer\"")
	}
	learner, err := svc.Store.CheckAccess(req.LearnerID)
	if err != nil {
		return ExplainResponse{}, err
	}

	lang := strings.TrimSpace(req.Language)
	if lang == "" {
		lang = learner.PreferredLanguage
	}
	if !IsSupportedLanguage(lang) {
		return ExplainResponse{}, fmt.Errorf("unsupported language %q", lang)
	}
	grade := req.Grade
	if grade == 0 {
		grade = learner.Grade
	}
	if grade < svc.Settings.Explainer.MinGrade || grade > svc.Settings.Explainer.MaxGrade {
		return ExplainResponse{}, fmt.Errorf("grade must be between %d and %d", svc.Settings.Explainer.MinGrade, svc.Settings.Explainer.MaxGrade)
	}

	nowMs := svc.Store.NowMs()
	day := svc.Settings.DayString(nowMs)

	// Check daily budget before any source lookup or explanation.
	svc.Store.mu.Lock()
	curBudget, err := svc.Store.getDailyBudgetLocked(svc.Settings.DailyBudget, learner.LearnerID, day)
	svc.Store.mu.Unlock()
	if err != nil {
		return ExplainResponse{}, err
	}
	if !curBudget.Allowed {
		limitMsg := budgetLimitMessage(lang, curBudget)
		_, _ = svc.Store.AppendOutbox(learner.LearnerID, "budget_limit", limitMsg)
		return ExplainResponse{
			Refused:           true,
			RefusalReason:     curBudget.Reason,
			BudgetExceeded:    true,
			Language:          lang,
			Grade:             grade,
			Explanation:       limitMsg,
			FullMessage:       limitMsg,
			NetworkCallsTotal: svc.Sources.NetworkCalls(),
			Budget:            curBudget,
		}, nil
	}

	// Grounded lookup: refuses cleanly if no approved source matches (never answers from open model weights).
	doc, err := svc.Sources.Lookup(ctx, req.Query)
	if err != nil {
		refusal := ungroundedRefusalMessage(lang, req.Query)
		// Still charge 1 message against daily message cap (0 model tokens).
		svc.Store.mu.Lock()
		tx, txErr := svc.Store.db.Begin()
		if txErr != nil {
			svc.Store.mu.Unlock()
			return ExplainResponse{}, txErr
		}
		budgetSt, bErr := svc.Store.consumeBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day, 1, 0, 0)
		if bErr == nil && budgetSt.Allowed {
			_, bErr = svc.Store.appendOutboxTx(tx, learner.LearnerID, "explainer_refusal", refusal, nowMs)
		}
		if bErr != nil {
			tx.Rollback()
			svc.Store.mu.Unlock()
			return ExplainResponse{}, bErr
		}
		if cErr := tx.Commit(); cErr != nil {
			svc.Store.mu.Unlock()
			return ExplainResponse{}, cErr
		}
		svc.Store.mu.Unlock()

		return ExplainResponse{
			Refused:           true,
			RefusalReason:     "no_approved_source",
			Language:          lang,
			Grade:             grade,
			Explanation:       refusal,
			FullMessage:       refusal,
			NetworkCallsTotal: svc.Sources.NetworkCalls(),
			Budget:            budgetSt,
		}, nil
	}

	explanationText := renderGroundedExplanation(doc, lang, grade)
	citation := &Citation{
		Title:        doc.Title,
		Reference:    doc.SourceRef,
		RevisionDate: doc.RevisionDate,
		Kind:         doc.Kind,
		License:      doc.License,
	}
	footer := formatMandatoryFooter(lang, *citation)
	questions := formatCheckQuestions(doc.CheckQuestions, lang)
	fullMsg := composeExplainerMessage(explanationText, doc.KeyTerms, lang, questions, footer)
	tokenCost := EstimateTokens(explanationText)

	// Atomically enforce budget, persist explainer session, and log outbox message.
	svc.Store.mu.Lock()
	defer svc.Store.mu.Unlock()

	tx, err := svc.Store.db.Begin()
	if err != nil {
		return ExplainResponse{}, err
	}
	defer tx.Rollback()

	budgetSt, err := svc.Store.consumeBudgetTx(tx, svc.Settings.DailyBudget, learner.LearnerID, day, 1, tokenCost, 0)
	if err != nil {
		return ExplainResponse{}, err
	}
	if !budgetSt.Allowed {
		limitMsg := budgetLimitMessage(lang, budgetSt)
		if _, err := svc.Store.appendOutboxTx(tx, learner.LearnerID, "budget_limit", limitMsg, nowMs); err != nil {
			return ExplainResponse{}, err
		}
		if err := tx.Commit(); err != nil {
			return ExplainResponse{}, err
		}
		return ExplainResponse{
			Refused:           true,
			RefusalReason:     budgetSt.Reason,
			BudgetExceeded:    true,
			Language:          lang,
			Grade:             grade,
			Explanation:       limitMsg,
			FullMessage:       limitMsg,
			NetworkCallsTotal: svc.Sources.NetworkCalls(),
			Budget:            budgetSt,
		}, nil
	}

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM explainer_sessions`).Scan(&count); err != nil {
		return ExplainResponse{}, err
	}
	sessionID := fmt.Sprintf("exp-%d", count+1)
	if _, err := tx.Exec(
		`INSERT INTO explainer_sessions (
			session_id, learner_id, source_id, source_title, source_ref, revision_date, language, grade, created_at_ms, active
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1)`,
		sessionID, learner.LearnerID, doc.ID, doc.Title, doc.SourceRef, doc.RevisionDate, lang, grade, nowMs,
	); err != nil {
		return ExplainResponse{}, err
	}
	if _, err := svc.Store.appendOutboxTx(tx, learner.LearnerID, "explainer_lesson", fullMsg, nowMs); err != nil {
		return ExplainResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		return ExplainResponse{}, err
	}

	return ExplainResponse{
		SessionID:         sessionID,
		Refused:           false,
		Language:          lang,
		Grade:             grade,
		Explanation:       explanationText,
		KeyTerms:          doc.KeyTerms,
		CheckQuestions:    questions,
		Citation:          citation,
		Footer:            footer,
		FullMessage:       fullMsg,
		FetchedFromOnline: doc.FetchedFromOnline,
		NetworkCallsTotal: svc.Sources.NetworkCalls(),
		Budget:            budgetSt,
	}, nil
}

// AnswerCheck scores one of the 3 deterministic check buttons against the session's grounded source.
func (svc *Service) AnswerCheck(req AnswerCheckRequest) (AnswerCheckResponse, error) {
	if svc.Settings.Mode != ModeExplainer {
		return AnswerCheckResponse{}, errors.New("explainer check is only available in explainer mode")
	}
	learner, err := svc.Store.CheckAccess(req.LearnerID)
	if err != nil {
		return AnswerCheckResponse{}, err
	}
	if req.QuestionIndex < 1 || req.QuestionIndex > 3 {
		return AnswerCheckResponse{}, fmt.Errorf("questionIndex must be 1..3, got %d", req.QuestionIndex)
	}
	choice := strings.ToUpper(strings.TrimSpace(req.SelectedOption))
	if choice != "A" && choice != "B" && choice != "C" {
		return AnswerCheckResponse{}, fmt.Errorf("selectedOption must be A, B, or C, got %q", req.SelectedOption)
	}

	svc.Store.mu.Lock()
	defer svc.Store.mu.Unlock()

	var sourceID, lang string
	var activeInt int
	err = svc.Store.db.QueryRow(
		`SELECT source_id, language, active FROM explainer_sessions WHERE session_id = ? AND learner_id = ?`,
		req.SessionID, learner.LearnerID,
	).Scan(&sourceID, &lang, &activeInt)
	if errors.Is(err, sql.ErrNoRows) {
		return AnswerCheckResponse{}, errors.New("explainer session not found")
	}
	if err != nil {
		return AnswerCheckResponse{}, err
	}
	if activeInt == 0 {
		return AnswerCheckResponse{}, ErrStopped
	}

	doc, ok := svc.Sources.GetByID(sourceID)
	if !ok {
		return AnswerCheckResponse{}, fmt.Errorf("grounded source %q no longer loaded", sourceID)
	}
	q := doc.CheckQuestions[req.QuestionIndex-1]
	isCorrect := choice == strings.ToUpper(q.CorrectOption)
	expl := pickLang(q.Explanation, lang)
	var feedback string
	if isCorrect {
		feedback = correctPrefix(lang) + " " + expl
	} else {
		feedback = wrongPrefix(lang, q.CorrectOption) + " " + expl
	}

	nowMs := svc.Store.NowMs()
	tx, err := svc.Store.db.Begin()
	if err != nil {
		return AnswerCheckResponse{}, err
	}
	defer tx.Rollback()

	corrInt := 0
	if isCorrect {
		corrInt = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO explainer_answers (session_id, question_index, selected_option, is_correct, answered_at_ms)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(session_id, question_index) DO NOTHING`,
		req.SessionID, req.QuestionIndex, choice, corrInt, nowMs,
	); err != nil {
		return AnswerCheckResponse{}, err
	}
	var score, answered int
	if err := tx.QueryRow(
		`SELECT COALESCE(SUM(is_correct), 0), COUNT(*) FROM explainer_answers WHERE session_id = ?`,
		req.SessionID,
	).Scan(&score, &answered); err != nil {
		return AnswerCheckResponse{}, err
	}
	if _, err := svc.Store.appendOutboxTx(tx, learner.LearnerID, "explainer_check_feedback", feedback, nowMs); err != nil {
		return AnswerCheckResponse{}, err
	}
	if err := tx.Commit(); err != nil {
		return AnswerCheckResponse{}, err
	}

	return AnswerCheckResponse{
		SessionID:      req.SessionID,
		QuestionIndex:  req.QuestionIndex,
		SelectedOption: choice,
		CorrectOption:  q.CorrectOption,
		IsCorrect:      isCorrect,
		Feedback:       feedback,
		ScoreSoFar:     score,
		AnsweredSoFar:  answered,
		TotalQuestions: len(doc.CheckQuestions),
	}, nil
}

func gradeBand(grade int) string {
	switch {
	case grade <= 7:
		return "5-7"
	case grade <= 10:
		return "8-10"
	default:
		return "11-12"
	}
}

func renderGroundedExplanation(doc SourceDocument, lang string, grade int) string {
	band := gradeBand(grade)
	if byBand, ok := doc.Explanations[lang]; ok {
		if txt, ok := byBand[band]; ok && strings.TrimSpace(txt) != "" {
			return txt
		}
		for _, fallbackBand := range []string{"8-10", "5-7", "11-12"} {
			if txt, ok := byBand[fallbackBand]; ok && strings.TrimSpace(txt) != "" {
				return txt
			}
		}
	}
	// Fallback strictly grounded in doc.Summary (for live Wikimedia extracts).
	switch lang {
	case "hi":
		return fmt.Sprintf("कक्षा %d सरल सारांश (%s): %s", grade, doc.Title, doc.Summary)
	case "kn":
		return fmt.Sprintf("ತರಗತಿ %d ಸರಳ ಸಾರಾಂಶ (%s): %s", grade, doc.Title, doc.Summary)
	case "ml":
		return fmt.Sprintf("ക്ലാസ് %d ലളിതമായ സംഗ്രഹം (%s): %s", grade, doc.Title, doc.Summary)
	default:
		return fmt.Sprintf("Class %d simple explanation (%s): %s", grade, doc.Title, doc.Summary)
	}
}

func formatMandatoryFooter(lang string, c Citation) string {
	switch lang {
	case "hi":
		return fmt.Sprintf("स्रोत: %s | %s | संस्करण दिनांक: %s", c.Title, c.Reference, c.RevisionDate)
	case "kn":
		return fmt.Sprintf("ಮೂಲ: %s | %s | ಆವೃತ್ತಿ ದಿನಾಂಕ: %s", c.Title, c.Reference, c.RevisionDate)
	case "ml":
		return fmt.Sprintf("ഉറവിടം: %s | %s | പതിപ്പ് തീയതി: %s", c.Title, c.Reference, c.RevisionDate)
	default:
		return fmt.Sprintf("Source: %s | %s | Revision: %s", c.Title, c.Reference, c.RevisionDate)
	}
}

func formatCheckQuestions(qs []CheckQuestion, lang string) []FormattedQuestion {
	out := make([]FormattedQuestion, 0, len(qs))
	for _, q := range qs {
		btns := make([]FormattedButton, 0, len(q.Options))
		for _, opt := range q.Options {
			btns = append(btns, FormattedButton{
				ID:    opt.ID,
				Label: pickLang(opt.Text, lang),
			})
		}
		out = append(out, FormattedQuestion{
			Index:   q.Index,
			Prompt:  pickLang(q.Prompt, lang),
			Buttons: btns,
		})
	}
	return out
}

func composeExplainerMessage(explanation string, terms []KeyTerm, lang string, questions []FormattedQuestion, footer string) string {
	var b strings.Builder
	b.WriteString(explanation)
	if len(terms) > 0 {
		b.WriteString("\n\nKey English terms:\n")
		for _, t := range terms {
			b.WriteString(fmt.Sprintf("- %s: %s\n", t.Term, pickLang(t.SimpleMeaning, lang)))
		}
	}
	if len(questions) > 0 {
		b.WriteString("\nQuick check (3 questions):\n")
		for _, q := range questions {
			b.WriteString(fmt.Sprintf("%d. %s\n", q.Index, q.Prompt))
			for _, btn := range q.Buttons {
				b.WriteString(fmt.Sprintf("   [%s] %s\n", btn.ID, btn.Label))
			}
		}
	}
	b.WriteString("\n")
	b.WriteString(footer)
	b.WriteString("\n(Study aid only — does not guarantee exam results. Reply STOP to end.)")
	return b.String()
}

func ungroundedRefusalMessage(lang, query string) string {
	q := strings.TrimSpace(query)
	switch lang {
	case "hi":
		return fmt.Sprintf("माफ़ कीजिए, \"%s\" के लिए कोई सत्यापित NCERT या Wikipedia स्रोत उपलब्ध नहीं है। यह सहायक बिना स्रोत के अनुमान नहीं लगाता। कृपया उपलब्ध अध्याय का नाम पूछें या रोकने के लिए STOP लिखें।", q)
	case "kn":
		return fmt.Sprintf("ಕ್ಷಮಿಸಿ, \"%s\" ವಿಷಯಕ್ಕೆ ಯಾವುದೇ ಪರಿಶೀಲಿಸಿದ NCERT ಅಥವಾ Wikipedia ಮೂಲ ಲಭ್ಯವಿಲ್ಲ. ಈ ಸಹಾಯಕವು ಮೂಲವಿಲ್ಲದೆ ಉತ್ತರ ಊಹಿಸುವುದಿಲ್ಲ. ದಯವಿಟ್ಟು ಲಭ್ಯವಿರುವ ಅಧ್ಯಾಯವನ್ನು ಕೇಳಿ ಅಥವಾ ನಿಲ್ಲಿಸಲು STOP ಕಳುಹಿಸಿ.", q)
	case "ml":
		return fmt.Sprintf("ക്ഷമിക്കണം, \"%s\" എന്ന വിഷയത്തിന് സ്ഥിരീകരിച്ച NCERT അല്ലെങ്കിൽ Wikipedia ഉറവിടം ലഭ്യമല്ല. ഉറവിടമില്ലാതെ ഈ സഹായി ഉത്തരം ഊഹിക്കില്ല. ലഭ്യമായ അധ്യായം ചോദിക്കുക അല്ലെങ്കിൽ നിർത്താൻ STOP അയയ്ക്കുക.", q)
	default:
		return fmt.Sprintf("Sorry, no approved NCERT or Wikipedia source matched %q. This study explainer only answers from verified sources and will not guess. Please ask for an available chapter or reply STOP to end.", q)
	}
}

func correctPrefix(lang string) string {
	switch lang {
	case "hi":
		return "सही उत्तर!"
	case "kn":
		return "ಸರಿಯಾದ ಉತ್ತರ!"
	case "ml":
		return "ശരിയായ ഉത്തരം!"
	default:
		return "Correct."
	}
}

func wrongPrefix(lang, correctOption string) string {
	switch lang {
	case "hi":
		return fmt.Sprintf("सही विकल्प %s है।", correctOption)
	case "kn":
		return fmt.Sprintf("ಸರಿಯಾದ ಆಯ್ಕೆ %s.", correctOption)
	case "ml":
		return fmt.Sprintf("ശരിയായ ഓപ്ഷൻ %s ആണ്.", correctOption)
	default:
		return fmt.Sprintf("Not quite — the right option is %s.", correctOption)
	}
}

func pickLang(m map[string]string, lang string) string {
	if v, ok := m[lang]; ok && strings.TrimSpace(v) != "" {
		return v
	}
	if v, ok := m["en"]; ok {
		return v
	}
	for _, v := range m {
		return v
	}
	return ""
}
