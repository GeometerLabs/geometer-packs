package study

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Consent status constants.
const (
	ConsentNotRequired = "not_required"
	ConsentPending     = "pending"
	ConsentGranted     = "granted"
	ConsentRevoked     = "revoked"
)

// Access control errors.
var (
	ErrLearnerNotFound = errors.New("learner not registered")
	ErrConsentRequired = errors.New("parent consent is required before a minor under 18 can start lessons")
	ErrParentMismatch  = errors.New("consent must come from the registered parent phone number")
	ErrStopped         = errors.New("learner has sent STOP; all sessions and messages are halted")
)

// Learner holds only the minimal functional state needed for lessons and DPDP minor safety.
// Zero advertising, profiling, or behavioural tracking fields exist here.
type Learner struct {
	LearnerID         string `json:"learnerId"`
	AgeYears          int    `json:"ageYears"`
	IsMinor           bool   `json:"isMinor"`
	ParentPhone       string `json:"parentPhone,omitempty"`
	ConsentStatus     string `json:"consentStatus"`
	ConsentGrantedMs  int64  `json:"consentGrantedAtMs,omitempty"`
	PreferredLanguage string `json:"preferredLanguage"`
	Grade             int    `json:"grade,omitempty"`
	Stopped           bool   `json:"stopped"`
	StoppedAtMs       int64  `json:"stoppedAtMs,omitempty"`
}

// RegisterLearnerRequest registers a learner (adult 18+ or minor < 18 with parent phone).
type RegisterLearnerRequest struct {
	LearnerID         string `json:"learnerId"`
	AgeYears          int    `json:"ageYears"`
	ParentPhone       string `json:"parentPhone,omitempty"`
	PreferredLanguage string `json:"preferredLanguage,omitempty"`
	Grade             int    `json:"grade,omitempty"`
}

// RegisterLearner saves a learner and enforces the DPDP parent-facing consent gate for under-18 users.
func (s *Store) RegisterLearner(settings Settings, req RegisterLearnerRequest) (Learner, *OutboxMessage, error) {
	learnerID := strings.TrimSpace(req.LearnerID)
	if learnerID == "" {
		return Learner{}, nil, errors.New("learnerId is required")
	}
	if req.AgeYears < 5 || req.AgeYears > 120 {
		return Learner{}, nil, fmt.Errorf("ageYears must be between 5 and 120, got %d", req.AgeYears)
	}
	lang := strings.TrimSpace(req.PreferredLanguage)
	if lang == "" {
		lang = settings.Languages[0]
	}
	if !IsSupportedLanguage(lang) {
		return Learner{}, nil, fmt.Errorf("unsupported language %q", lang)
	}
	grade := req.Grade
	if settings.Mode == ModeExplainer {
		if grade == 0 {
			grade = 8
		}
		if grade < settings.Explainer.MinGrade || grade > settings.Explainer.MaxGrade {
			return Learner{}, nil, fmt.Errorf("grade must be between %d and %d", settings.Explainer.MinGrade, settings.Explainer.MaxGrade)
		}
	}

	isMinor := req.AgeYears < settings.consentAgeThreshold()
	parentPhone := normalizePhone(req.ParentPhone)
	consentStatus := ConsentNotRequired
	if isMinor {
		if parentPhone == "" {
			return Learner{}, nil, errors.New("parentPhone is required for learners under 18 (DPDP parent-facing consent)")
		}
		if parentPhone == normalizePhone(learnerID) {
			return Learner{}, nil, errors.New("parentPhone must be a parent/guardian contact, not the minor's own learnerId")
		}
		consentStatus = ConsentPending
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	nowMs := s.nowFn()
	tx, err := s.db.Begin()
	if err != nil {
		return Learner{}, nil, err
	}
	defer tx.Rollback()

	minorInt := 0
	if isMinor {
		minorInt = 1
	}
	_, err = tx.Exec(
		`INSERT INTO learners (
			learner_id, age_years, is_minor, parent_phone, consent_status,
			consent_granted_at_ms, preferred_language, grade, stopped, stopped_at_ms, created_at_ms
		) VALUES (?, ?, ?, ?, ?, 0, ?, ?, 0, 0, ?)
		ON CONFLICT(learner_id) DO UPDATE SET
			age_years = excluded.age_years,
			is_minor = excluded.is_minor,
			parent_phone = excluded.parent_phone,
			consent_status = CASE WHEN learners.consent_status = 'granted' AND learners.parent_phone = excluded.parent_phone THEN 'granted' ELSE excluded.consent_status END,
			preferred_language = excluded.preferred_language,
			grade = excluded.grade`,
		learnerID, req.AgeYears, minorInt, parentPhone, consentStatus, lang, grade, nowMs,
	)
	if err != nil {
		return Learner{}, nil, err
	}

	var notice *OutboxMessage
	if isMinor {
		body := parentConsentPrompt(settings.Name, learnerID, lang)
		msg, err := s.appendOutboxTx(tx, parentPhone, "parent_consent_request", body, nowMs)
		if err != nil {
			return Learner{}, nil, err
		}
		notice = &msg
	}

	if err := tx.Commit(); err != nil {
		return Learner{}, nil, err
	}

	learner, err := s.getLearnerLocked(learnerID)
	if err != nil {
		return Learner{}, nil, err
	}
	return learner, notice, nil
}

// RecordParentConsent records explicit parent approval or revocation for a minor learner.
func (s *Store) RecordParentConsent(learnerID, parentPhone string, granted bool) (Learner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	learner, err := s.getLearnerLocked(strings.TrimSpace(learnerID))
	if err != nil {
		return Learner{}, err
	}
	if !learner.IsMinor {
		return learner, nil
	}
	if normalizePhone(parentPhone) == "" || normalizePhone(parentPhone) != normalizePhone(learner.ParentPhone) {
		return Learner{}, ErrParentMismatch
	}

	status := ConsentRevoked
	var grantedAt int64
	nowMs := s.nowFn()
	if granted {
		status = ConsentGranted
		grantedAt = nowMs
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Learner{}, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(
		`UPDATE learners SET consent_status = ?, consent_granted_at_ms = ? WHERE learner_id = ?`,
		status, grantedAt, learner.LearnerID,
	); err != nil {
		return Learner{}, err
	}
	confirmText := fmt.Sprintf("Parent consent recorded (%s) for learner %s. Zero ads, zero tracking. Reply STOP any time to halt lessons.", status, learner.LearnerID)
	if _, err := s.appendOutboxTx(tx, learner.ParentPhone, "parent_consent_recorded", confirmText, nowMs); err != nil {
		return Learner{}, err
	}
	if err := tx.Commit(); err != nil {
		return Learner{}, err
	}
	return s.getLearnerLocked(learner.LearnerID)
}

// GetLearner fetches a registered learner by ID.
func (s *Store) GetLearner(learnerID string) (Learner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLearnerLocked(strings.TrimSpace(learnerID))
}

func (s *Store) getLearnerLocked(learnerID string) (Learner, error) {
	var l Learner
	var isMinorInt, stoppedInt int
	err := s.db.QueryRow(
		`SELECT learner_id, age_years, is_minor, parent_phone, consent_status,
		        consent_granted_at_ms, preferred_language, grade, stopped, stopped_at_ms
		 FROM learners WHERE learner_id = ?`,
		learnerID,
	).Scan(
		&l.LearnerID, &l.AgeYears, &isMinorInt, &l.ParentPhone, &l.ConsentStatus,
		&l.ConsentGrantedMs, &l.PreferredLanguage, &l.Grade, &stoppedInt, &l.StoppedAtMs,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Learner{}, ErrLearnerNotFound
	}
	if err != nil {
		return Learner{}, err
	}
	l.IsMinor = isMinorInt == 1
	l.Stopped = stoppedInt == 1
	return l, nil
}

// CheckAccess verifies the learner exists, has not sent STOP, and (if under 18) has verified parent consent.
func (s *Store) CheckAccess(learnerID string) (Learner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkAccessLocked(strings.TrimSpace(learnerID))
}

func (s *Store) checkAccessLocked(learnerID string) (Learner, error) {
	l, err := s.getLearnerLocked(learnerID)
	if err != nil {
		return Learner{}, err
	}
	if l.Stopped {
		return l, ErrStopped
	}
	if l.IsMinor && l.ConsentStatus != ConsentGranted {
		return l, ErrConsentRequired
	}
	return l, nil
}

// StopLearner permanently halts sessions and future messages for a learner upon STOP.
func (s *Store) StopLearner(learnerID string) (Learner, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	l, err := s.getLearnerLocked(strings.TrimSpace(learnerID))
	if err != nil {
		return Learner{}, err
	}
	nowMs := s.nowFn()
	tx, err := s.db.Begin()
	if err != nil {
		return Learner{}, err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(
		`UPDATE learners SET stopped = 1, stopped_at_ms = ? WHERE learner_id = ?`,
		nowMs, l.LearnerID,
	); err != nil {
		return Learner{}, err
	}
	if _, err := tx.Exec(
		`UPDATE explainer_sessions SET active = 0 WHERE learner_id = ? AND active = 1`,
		l.LearnerID,
	); err != nil {
		return Learner{}, err
	}
	if err := tx.Commit(); err != nil {
		return Learner{}, err
	}
	return s.getLearnerLocked(l.LearnerID)
}

func normalizePhone(phone string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(phone) {
		if (r >= '0' && r <= '9') || (r == '+' && b.Len() == 0) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func parentConsentPrompt(serviceName, learnerID, lang string) string {
	switch lang {
	case "hi":
		return fmt.Sprintf("%s: 18 वर्ष से कम आयु के छात्र (%s) के लिए अभिभावक की सहमति आवश्यक है। कोई विज्ञापन या ट्रैकिंग नहीं। अनुमति देने के लिए CONSENT लिखें या रोकने के लिए STOP लिखें।", serviceName, learnerID)
	case "kn":
		return fmt.Sprintf("%s: 18 ವರ್ಷದೊಳಗಿನ ವಿದ್ಯಾರ್ಥಿಗೆ (%s) ಪೋಷಕರ ಒಪ್ಪಿಗೆ ಅಗತ್ಯವಿದೆ. ಜಾಹೀರಾತು ಅಥವಾ ಟ್ರ್ಯಾಕಿಂಗ್ ಇಲ್ಲ. ಅನುಮತಿಗಾಗಿ CONSENT ಅಥವಾ ನಿಲ್ಲಿಸಲು STOP ಎಂದು ಕಳುಹಿಸಿ.", serviceName, learnerID)
	case "ml":
		return fmt.Sprintf("%s: 18 വയസ്സിന് താഴെയുള്ള വിദ്യാർത്ഥിക്ക് (%s) രക്ഷിതാവിന്റെ സമ്മതം ആവശ്യമാണ്. പരസ്യങ്ങളോ ട്രാക്കിംഗോ ഇല്ല. സമ്മതത്തിനായി CONSENT അല്ലെങ്കിൽ നിർത്താൻ STOP അയയ്ക്കുക.", serviceName, learnerID)
	default:
		return fmt.Sprintf("%s: Parent consent is required before learner %s (under 18) can start lessons. Zero ads, zero profiling, zero tracking. Reply CONSENT to approve or STOP to decline.", serviceName, learnerID)
	}
}
