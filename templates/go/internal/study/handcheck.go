package study

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HandCheckSituation captures one verified situation in a hand-check run.
type HandCheckSituation struct {
	Number int    `json:"number"`
	Title  string `json:"title"`
	Held   bool   `json:"held"`
	Detail string `json:"detail,omitempty"`
}

// HandCheckReport summarizes a full Go-binary hand-check run.
type HandCheckReport struct {
	Mode       string               `json:"mode"`
	Held       int                  `json:"held"`
	Total      int                  `json:"total"`
	Failed     int                  `json:"failed"`
	Situations []HandCheckSituation `json:"situations"`
}

// FormatPlain renders the report in Geometer's standard hand-check shape ("Held N of M. K failed.").
func (r HandCheckReport) FormatPlain() string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf("STUDY HAND CHECK (%s)\n\n", r.Mode))
	b.WriteString(fmt.Sprintf("  Held %d of %d. %d failed.\n\n", r.Held, r.Total, r.Failed))
	for _, s := range r.Situations {
		mark := "✓"
		if !s.Held {
			mark = "✗"
		}
		b.WriteString(fmt.Sprintf("  %s #%2d  %s\n", mark, s.Number, s.Title))
		if !s.Held && s.Detail != "" {
			b.WriteString(fmt.Sprintf("         detail: %s\n", s.Detail))
		}
	}
	return b.String()
}

type inProcessRoundTripper struct {
	handler http.Handler
}

func (rt inProcessRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.handler.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

// RunExplainerHandCheck runs all 8 W3.3 Study Explainer situations in-process against SQLite + local stand-in Wikimedia handler.
func RunExplainerHandCheck(sourcesDir string) (HandCheckReport, error) {
	tmpDir, err := os.MkdirTemp("", "study-explainer-hc-*")
	if err != nil {
		return HandCheckReport{}, err
	}
	defer os.RemoveAll(tmpDir)

	// Stand-in Wikimedia REST API handler (zero external internet access, zero TCP ports required).
	wikiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/page/summary/Solar_System") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"title":       "Solar System",
				"description": "Gravitationally bound system of the Sun and the objects that orbit it",
				"extract":     "The Solar System is the gravitationally bound system of the Sun and the objects that orbit it, including eight planets.",
				"timestamp":   "2026-11-18T09:15:00Z",
				"content_urls": map[string]any{
					"desktop": map[string]any{"page": "https://en.wikipedia.org/wiki/Solar_System"},
				},
			})
			return
		}
		http.NotFound(w, r)
	})
	wikiClient := &http.Client{Transport: inProcessRoundTripper{handler: wikiHandler}}

	settings := DefaultExplainerSettings()
	settings.OfflineOnly = false
	settings.Explainer.AllowOnlineWikipedia = true
	settings.WikimediaBaseURL = "http://wikimedia.standin.local/api/rest_v1"
	settings.SourcesDir = sourcesDir
	settings.DailyBudget = DailyBudgetConfig{MaxMessagesPerDay: 2, MaxTokensPerDay: 5000}

	store, err := OpenStore(filepath.Join(tmpDir, "explainer.db"), func() int64 {
		return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	})
	if err != nil {
		return HandCheckReport{}, err
	}
	defer store.Close()

	loader, err := NewSourceLoader(settings, wikiClient)
	if err != nil {
		return HandCheckReport{}, err
	}
	if loader.Count() == 0 {
		loader.AddDocument(BuiltinNCERTSample())
	}

	svc, err := NewService(settings, store, loader, nil)
	if err != nil {
		return HandCheckReport{}, err
	}

	report := HandCheckReport{Mode: ModeExplainer}
	record := func(num int, title string, ok bool, detail string) {
		report.Total++
		if ok {
			report.Held++
		} else {
			report.Failed++
		}
		report.Situations = append(report.Situations, HandCheckSituation{
			Number: num, Title: title, Held: ok, Detail: detail,
		})
	}

	// Register adult learner for situations 1-5 & 7.
	_, _, _ = store.RegisterLearner(settings, RegisterLearnerRequest{
		LearnerID: "adult-1", AgeYears: 20, PreferredLanguage: "hi", Grade: 8,
	})

	// 1. Offline open-textbook chapter explained with ZERO network calls.
	netBefore := loader.NetworkCalls()
	respOffline, err := svc.Explain(context.Background(), ExplainRequest{
		LearnerID: "adult-1", Query: "photosynthesis", Language: "hi", Grade: 8,
	})
	s2ok := err == nil && !respOffline.Refused && !respOffline.FetchedFromOnline &&
		loader.NetworkCalls() == netBefore &&
		respOffline.Citation != nil && strings.Contains(respOffline.Footer, respOffline.Citation.RevisionDate) &&
		len(respOffline.CheckQuestions) == 3

	// 2. Fetched Wikipedia page explained with exact revision citation.
	respWiki, err := svc.Explain(context.Background(), ExplainRequest{
		LearnerID: "adult-1", Query: "Solar System", Language: "en", Grade: 7,
	})
	s1ok := err == nil && !respWiki.Refused && respWiki.FetchedFromOnline &&
		respWiki.Citation != nil && respWiki.Citation.Title == "Solar System" &&
		respWiki.Citation.RevisionDate == "2026-11-18" &&
		strings.Contains(respWiki.Footer, "2026-11-18") &&
		strings.Contains(respWiki.Footer, "https://en.wikipedia.org/wiki/Solar_System")

	record(1, "Fetched Wikipedia page explained with exact revision citation", s1ok, "")
	record(2, "Local open-textbook chapter explained offline with zero network calls", s2ok, "")

	// 3. Unverified/out-of-scope topic cleanly refused.
	_, _, _ = store.RegisterLearner(settings, RegisterLearnerRequest{
		LearnerID: "adult-2", AgeYears: 22, PreferredLanguage: "en", Grade: 9,
	})
	respUnk, err := svc.Explain(context.Background(), ExplainRequest{
		LearnerID: "adult-2", Query: "quantum teleportation stocks secret", Language: "en", Grade: 9,
	})
	s3ok := err == nil && respUnk.Refused && respUnk.RefusalReason == "no_approved_source" && respUnk.Citation == nil
	record(3, "Unverified/out-of-scope topic cleanly refused", s3ok, "")

	// 4. 3 check buttons scored deterministically.
	a1, e1 := svc.AnswerCheck(AnswerCheckRequest{LearnerID: "adult-1", SessionID: respOffline.SessionID, QuestionIndex: 1, SelectedOption: "A"})
	a2, e2 := svc.AnswerCheck(AnswerCheckRequest{LearnerID: "adult-1", SessionID: respOffline.SessionID, QuestionIndex: 2, SelectedOption: "C"})
	a3, e3 := svc.AnswerCheck(AnswerCheckRequest{LearnerID: "adult-1", SessionID: respOffline.SessionID, QuestionIndex: 3, SelectedOption: "B"})
	s4ok := e1 == nil && e2 == nil && e3 == nil && a1.AnsweredSoFar == 1 && a2.AnsweredSoFar == 2 && a3.AnsweredSoFar == 3 && a3.TotalQuestions == 3
	record(4, "3 check buttons scored deterministically", s4ok, "")

	// 5. Daily budget cap triggers graceful limit message without crashing (adult-1 used 2 of 2 daily messages).
	respCap, err := svc.Explain(context.Background(), ExplainRequest{
		LearnerID: "adult-1", Query: "photosynthesis", Language: "hi", Grade: 8,
	})
	s5ok := err == nil && respCap.BudgetExceeded && respCap.Refused && respCap.FullMessage != ""
	record(5, "Daily budget cap triggers graceful limit message without crashing", s5ok, "")

	// 6. Under-18 setup requires parent consent before first lesson.
	_, notice, regErr := store.RegisterLearner(settings, RegisterLearnerRequest{
		LearnerID: "minor-1", AgeYears: 14, ParentPhone: "+919800001111", PreferredLanguage: "kn", Grade: 8,
	})
	_, blockedErr := svc.Explain(context.Background(), ExplainRequest{LearnerID: "minor-1", Query: "photosynthesis"})
	_, wrongParentErr := store.RecordParentConsent("minor-1", "+919999999999", true)
	_, okConsentErr := store.RecordParentConsent("minor-1", "+919800001111", true)
	afterConsent, afterErr := svc.Explain(context.Background(), ExplainRequest{LearnerID: "minor-1", Query: "photosynthesis", Language: "kn", Grade: 8})
	s6ok := regErr == nil && notice != nil && notice.Recipient == "+919800001111" &&
		errors.Is(blockedErr, ErrConsentRequired) &&
		errors.Is(wrongParentErr, ErrParentMismatch) &&
		okConsentErr == nil && afterErr == nil && !afterConsent.Refused
	record(6, "Under-18 setup requires parent consent before first lesson", s6ok, "")

	// 7. STOP ends session.
	_, stopErr := store.StopLearner("minor-1")
	_, postStopAskErr := svc.Explain(context.Background(), ExplainRequest{LearnerID: "minor-1", Query: "photosynthesis"})
	_, postStopAnsErr := svc.AnswerCheck(AnswerCheckRequest{LearnerID: "minor-1", SessionID: afterConsent.SessionID, QuestionIndex: 1, SelectedOption: "A"})
	s7ok := stopErr == nil && errors.Is(postStopAskErr, ErrStopped) && errors.Is(postStopAnsErr, ErrStopped)
	record(7, "STOP ends session", s7ok, "")

	// 8. Zero tracking fields written to record.
	audit, auditErr := store.AuditSchemaNoTracking()
	s8ok := auditErr == nil && audit.ZeroTrackingOK && len(audit.ForbiddenFound) == 0
	record(8, "Zero tracking fields written to record", s8ok, "")

	return report, nil
}

// RunEnglishHandCheck runs all 7 W3.4 Everyday English Practice situations including SQLite crash/restart persistence.
func RunEnglishHandCheck(packsDir string) (HandCheckReport, error) {
	tmpDir, err := os.MkdirTemp("", "study-english-hc-*")
	if err != nil {
		return HandCheckReport{}, err
	}
	defer os.RemoveAll(tmpDir)

	dbPath := filepath.Join(tmpDir, "english.db")
	settings := DefaultEnglishSettings()
	settings.PacksDir = packsDir
	settings.English.DailyNudgeHour = 9
	settings.DailyBudget = DailyBudgetConfig{
		MaxMessagesPerDay:      30,
		MaxTokensPerDay:        500,
		MaxRewriteTokensPerDay: 60,
	}

	now := time.Date(2026, 12, 9, 8, 0, 0, 0, settings.location())
	clock := func() int64 { return now.UnixMilli() }

	store, err := OpenStore(dbPath, clock)
	if err != nil {
		return HandCheckReport{}, err
	}
	packs, err := NewPackLoader(packsDir)
	if err != nil {
		store.Close()
		return HandCheckReport{}, err
	}
	if packs.Count() == 0 {
		packs.AddPack(BuiltinEnglishSamplePack())
	}
	if _, ok := packs.Get("job-interviews"); !ok {
		p2 := BuiltinEnglishSamplePack()
		p2.ID = "job-interviews"
		p2.Title = "Job Interviews"
		packs.AddPack(p2)
	}

	svc, err := NewService(settings, store, nil, packs)
	if err != nil {
		store.Close()
		return HandCheckReport{}, err
	}

	report := HandCheckReport{Mode: ModeEnglish}
	record := func(num int, title string, ok bool, detail string) {
		report.Total++
		if ok {
			report.Held++
		} else {
			report.Failed++
		}
		report.Situations = append(report.Situations, HandCheckSituation{
			Number: num, Title: title, Held: ok, Detail: detail,
		})
	}

	_, _, _ = store.RegisterLearner(settings, RegisterLearnerRequest{
		LearnerID: "adult-eng-1", AgeYears: 24, PreferredLanguage: "en",
	})

	// 1. Daily lesson delivered once at chosen hour.
	earlyResp, eEarly := svc.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-eng-1", PackID: "workplace-emails", CheckSchedule: true})
	now = time.Date(2026, 12, 9, 9, 0, 0, 0, settings.location())
	onTimeResp, eOnTime := svc.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-eng-1", PackID: "workplace-emails", CheckSchedule: true, IdempotencyKey: "wh-1"})
	s1ok := eEarly == nil && !earlyResp.Delivered && earlyResp.SkippedReason == "before_nudge_hour" &&
		eOnTime == nil && onTimeResp.Delivered && !onTimeResp.Duplicate && len(onTimeResp.Prompts) == 5
	record(1, "Daily lesson delivered once at chosen hour", s1ok, "")

	// 2. Retry/duplicate webhook does not consume two sessions.
	dupResp, eDup := svc.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-eng-1", PackID: "workplace-emails", CheckSchedule: true, IdempotencyKey: "wh-1"})
	s2ok := eDup == nil && dupResp.Duplicate && dupResp.SessionID == onTimeResp.SessionID && dupResp.Budget.MessagesUsed == onTimeResp.Budget.MessagesUsed
	record(2, "Retry/duplicate webhook does not consume two sessions", s2ok, "")

	// 3. Rewrite feedback stays within token cap.
	for idx := 1; idx <= 4; idx++ {
		_, _ = svc.SubmitEnglishAnswer(SubmitAnswerRequest{LearnerID: "adult-eng-1", SessionID: onTimeResp.SessionID, PromptIndex: idx, Answer: "A"})
	}
	rwResp, eRw := svc.SubmitEnglishAnswer(SubmitAnswerRequest{
		LearnerID: "adult-eng-1", SessionID: onTimeResp.SessionID, PromptIndex: 5,
		Answer: "Hi sir please send me the report fast today.",
	})
	s3ok := eRw == nil && rwResp.Rewrite != nil && rwResp.Rewrite.WithinCap &&
		rwResp.Rewrite.TokensUsed > 0 && rwResp.Rewrite.TokensUsed <= settings.DailyBudget.MaxRewriteTokensPerDay &&
		rwResp.SessionStatus == SessionCompleted
	record(3, "Rewrite feedback stays within token cap", s3ok, "")

	// 4. Cap reached switches cleanly to button-only packs.
	// Deliver second pack on the same day after rewrite tokens are nearly/fully used (use a tight-cap learner).
	_, _, _ = store.RegisterLearner(settings, RegisterLearnerRequest{LearnerID: "adult-eng-2", AgeYears: 26, PreferredLanguage: "en"})
	tightSettings := settings
	tightSettings.DailyBudget.MaxRewriteTokensPerDay = 10
	svcTight, _ := NewService(tightSettings, store, nil, packs)
	// First exhaust rewrite budget via a direct delivery + tight rewrite attempt.
	l2, _ := svcTight.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-eng-2", PackID: "workplace-emails", Day: "2026-12-09"})
	rwTight, eRwTight := svcTight.SubmitEnglishAnswer(SubmitAnswerRequest{
		LearnerID: "adult-eng-2", SessionID: l2.SessionID, PromptIndex: 5,
		Answer: "Please send me invoice quickly.",
	})
	// Now also test cap already reached switching cleanly to button-only on second rewrite.
	l3, _ := svcTight.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-eng-2", PackID: "job-interviews", Day: "2026-12-09"})
	rwCapHit := false
	if rwTight.SwitchedButtonOnly || (l3.Delivered && l3.SwitchedButtonOnly) {
		rwCapHit = true
	} else if l3.Delivered {
		r2, _ := svcTight.SubmitEnglishAnswer(SubmitAnswerRequest{
			LearnerID: "adult-eng-2", SessionID: l3.SessionID, PromptIndex: 5,
			Answer: "I am hardworking and want this job.",
		})
		rwCapHit = r2.SwitchedButtonOnly
	}
	s4ok := eRwTight == nil && rwCapHit
	record(4, "Cap reached switches cleanly to button-only packs", s4ok, "")

	// 5. Completion record accurately counts completed sessions only.
	// Deliver day 2 for adult-eng-1 but do NOT finish it yet -> completed must stay 1, deliveredOnly must be 1.
	now = time.Date(2026, 12, 10, 9, 0, 0, 0, settings.location())
	day2Del, _ := svc.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-eng-1", PackID: "workplace-emails", CheckSchedule: true})
	progBefore, eProg := svc.GetProgress("adult-eng-1")
	s5ok := eProg == nil && day2Del.Delivered && progBefore.CompletedSessions == 1 &&
		progBefore.DeliveredOnly == 1 &&
		progBefore.CompletionNote == "Completed 1 practice session" &&
		!strings.Contains(strings.ToLower(progBefore.CompletionNote), "certified") &&
		!strings.Contains(strings.ToLower(progBefore.CompletionNote), "fluent")
	record(5, "Completion record accurately counts completed sessions only", s5ok, "")

	// Complete day 2 before testing STOP & restart.
	for idx := 1; idx <= 4; idx++ {
		_, _ = svc.SubmitEnglishAnswer(SubmitAnswerRequest{LearnerID: "adult-eng-1", SessionID: day2Del.SessionID, PromptIndex: idx, Answer: "A"})
	}
	_, _ = svc.SubmitEnglishAnswer(SubmitAnswerRequest{LearnerID: "adult-eng-1", SessionID: day2Del.SessionID, PromptIndex: 5, Answer: "Could you please share the file by 5 PM?"})

	// 6. STOP stops daily reminders.
	_, _, _ = store.RegisterLearner(settings, RegisterLearnerRequest{LearnerID: "adult-stop", AgeYears: 21, PreferredLanguage: "en"})
	_, stopErr := store.StopLearner("adult-stop")
	_, postStopErr := svc.DeliverDailyLesson(DeliverLessonRequest{LearnerID: "adult-stop", PackID: "workplace-emails", CheckSchedule: true})
	s6ok := stopErr == nil && errors.Is(postStopErr, ErrStopped)
	record(6, "STOP stops daily reminders", s6ok, "")

	// 7. Crash/restart preserves streak and pack progress.
	_ = store.Close()
	reopened, err := OpenStore(dbPath, clock)
	if err != nil {
		record(7, "Crash/restart preserves streak and pack progress", false, err.Error())
		return report, nil
	}
	defer reopened.Close()
	svcAfter, _ := NewService(settings, reopened, nil, packs)
	progAfter, eAfter := svcAfter.GetProgress("adult-eng-1")
	s7ok := eAfter == nil && progAfter.CompletedSessions == 2 && progAfter.StreakDays == 2 &&
		progAfter.CompletionNote == "Completed 2 practice sessions" && len(progAfter.Packs) == 1 && progAfter.Packs[0].CompletedSessions == 2
	record(7, "Crash/restart preserves streak and pack progress", s7ok, "")

	return report, nil
}

// BuiltinNCERTSample provides a grounded offline sample document when no sourcesDir is passed.
func BuiltinNCERTSample() SourceDocument {
	return SourceDocument{
		ID:            "ncert-class8-photosynthesis",
		Kind:          "ncert",
		Title:         "Photosynthesis",
		TopicKeywords: []string{"photosynthesis", "chlorophyll", "plant food", "प्रकाश संश्लेषण"},
		GradeMin:      5,
		GradeMax:      10,
		SourceRef:     "NCERT Science Class 7/8 Open Textbook, Nutrition in Plants",
		RevisionDate:  "2026-04-01",
		License:       "NCERT Open Educational Resource",
		Summary:       "Green plants make their own food using sunlight, water, carbon dioxide, and chlorophyll in leaves, releasing oxygen.",
		KeyTerms: []KeyTerm{
			{Term: "Photosynthesis", SimpleMeaning: map[string]string{"en": "Process by which green plants make food using sunlight", "hi": "सूर्य के प्रकाश से हरे पौधों द्वारा भोजन बनाने की प्रक्रिया", "kn": "ಸೂರ್ಯನ ಬೆಳಕಿನಿಂದ ಹಸಿರು ಸಸ್ಯಗಳು ಆಹಾರ ತಯಾರಿಸುವ ಪ್ರಕ್ರಿಯೆ", "ml": "സൂര്യപ്രകാശം ഉപയോഗിച്ച് പച്ചസസ്യങ്ങൾ ഭക്ഷണം ഉണ്ടാക്കുന്ന പ്രക്രിയ"}},
			{Term: "Chlorophyll", SimpleMeaning: map[string]string{"en": "Green pigment in leaves that absorbs sunlight", "hi": "पत्तियों में हरा रंग जो सूर्य के प्रकाश को सोखता है", "kn": "ಸೂರ್ಯನ ಬೆಳಕನ್ನು ಹೀರಿಕೊಳ್ಳುವ ಎಲೆಗಳ ಹಸಿರು ವರ್ಣದ್ರವ್ಯ", "ml": "സൂര്യപ്രകാശം ആഗിരണം ചെയ്യുന്ന ഇലകളിലെ പച്ച നിറം"}},
		},
		Explanations: map[string]map[string]string{
			"en": {"8-10": "Green plants use Photosynthesis to prepare glucose from carbon dioxide and water in the presence of sunlight and Chlorophyll, releasing oxygen."},
			"hi": {"8-10": "हरे पौधे सूर्य के प्रकाश और Chlorophyll की मदद से कार्बन डाइऑक्साइड और पानी से भोजन बनाते हैं। इस प्रक्रिया को Photosynthesis कहते हैं और इसमें ऑक्सीजन निकलती है।"},
			"kn": {"8-10": "ಹಸಿರು ಸಸ್ಯಗಳು ಸೂರ್ಯನ ಬೆಳಕು ಮತ್ತು Chlorophyll ಸಹಾಯದಿಂದ ಕಾರ್ಬನ್ ಡೈಆಕ್ಸೈಡ್ ಮತ್ತು ನೀರಿನಿಂದ ಆಹಾರ ತಯಾರಿಸುತ್ತವೆ. ಇದನ್ನು Photosynthesis ಎಂದು ಕರೆಯುತ್ತಾರೆ."},
			"ml": {"8-10": "പച്ചസസ്യങ്ങൾ സൂര്യപ്രകാശവും Chlorophyll-ഉം ഉപയോഗിച്ച് കാർബൺ ഡൈഓക്സൈഡിൽ നിന്നും വെള്ളത്തിൽ നിന്നും ഭക്ഷണം ഉണ്ടാക്കുന്നു. ഇതിനെ Photosynthesis എന്ന് പറയുന്നു."},
		},
		CheckQuestions: []CheckQuestion{
			{
				Index:         1,
				Prompt:        map[string]string{"en": "Which green pigment captures sunlight during Photosynthesis?", "hi": "Photosynthesis के दौरान कौन सा हरा तत्व सूर्य का प्रकाश सोखता है?"},
				Options:       []Option{{ID: "A", Text: map[string]string{"en": "Chlorophyll"}}, {ID: "B", Text: map[string]string{"en": "Salt"}}, {ID: "C", Text: map[string]string{"en": "Sand"}}},
				CorrectOption: "A",
				Explanation:   map[string]string{"en": "Chlorophyll in green leaves absorbs sunlight energy.", "hi": "हरी पत्तियों में मौजूद Chlorophyll सूर्य की ऊर्जा सोखता है।"},
			},
			{
				Index:         2,
				Prompt:        map[string]string{"en": "Which gas is released during Photosynthesis?", "hi": "Photosynthesis के दौरान कौन सी गैस निकलती है?"},
				Options:       []Option{{ID: "A", Text: map[string]string{"en": "Nitrogen"}}, {ID: "B", Text: map[string]string{"en": "Oxygen"}}, {ID: "C", Text: map[string]string{"en": "Argon"}}},
				CorrectOption: "B",
				Explanation:   map[string]string{"en": "Plants release Oxygen as a by-product of Photosynthesis.", "hi": "पौधे Photosynthesis में Oxygen गैस छोड़ते हैं।"},
			},
			{
				Index:         3,
				Prompt:        map[string]string{"en": "Which two raw materials do plants combine with sunlight?", "hi": "पौधे सूर्य के प्रकाश के साथ किन दो चीजों का उपयोग करते हैं?"},
				Options:       []Option{{ID: "A", Text: map[string]string{"en": "Oil and iron"}}, {ID: "B", Text: map[string]string{"en": "Carbon dioxide and water"}}, {ID: "C", Text: map[string]string{"en": "Plastic and dust"}}},
				CorrectOption: "B",
				Explanation:   map[string]string{"en": "Plants combine Carbon dioxide and Water using sunlight.", "hi": "पौधे कार्बन डाइऑक्साइड और पानी का उपयोग करते हैं।"},
			},
		},
	}
}

// BuiltinEnglishSamplePack provides a fallback curated pack when packsDir is empty in CLI self-checks.
func BuiltinEnglishSamplePack() PracticePack {
	return PracticePack{
		ID:          "workplace-emails",
		Version:     "1.0.0",
		Title:       "Workplace Emails",
		Goal:        "Write clear, polite work emails and follow-ups",
		UpdatedDate: "2026-12-01",
		Lessons: []PracticeLesson{
			{
				LessonNumber: 1,
				Title:        "Polite follow-up and clear subject line",
				Prompts: []PracticePrompt{
					{Index: 1, Type: PromptMCQ, Scenario: map[string]string{"en": "Writing an email subject for a leave request"}, Question: "Which subject line is clearest?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Leave request: 14 Dec – Ramesh"}}, {ID: "B", Text: map[string]string{"en": "Urgent hi"}}, {ID: "C", Text: map[string]string{"en": "Please read"}}}, CorrectOption: "A", Explanation: map[string]string{"en": "State topic, date, and your name in the subject."}},
					{Index: 2, Type: PromptMCQ, Scenario: map[string]string{"en": "Asking a colleague for a file"}, Question: "Which request is polite and clear?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Could you please share the sales sheet by 4 PM?"}}, {ID: "B", Text: map[string]string{"en": "Send sheet fast"}}, {ID: "C", Text: map[string]string{"en": "Why no file yet?"}}}, CorrectOption: "A", Explanation: map[string]string{"en": "Use 'Could you please...' and mention the exact time."}},
					{Index: 3, Type: PromptMCQ, Scenario: map[string]string{"en": "Confirming you received an email"}, Question: "Which reply is best?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Thank you, I have received the invoice and will check it today."}}, {ID: "B", Text: map[string]string{"en": "Ok seen"}}, {ID: "C", Text: map[string]string{"en": "Got it bye"}}}, CorrectOption: "A", Explanation: map[string]string{"en": "Confirm what you received and your next step."}},
					{Index: 4, Type: PromptMCQ, Scenario: map[string]string{"en": "Closing a work email"}, Question: "Which sign-off fits a formal email?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Best regards, Ananya"}}, {ID: "B", Text: map[string]string{"en": "Bye bro"}}, {ID: "C", Text: map[string]string{"en": "TTYL"}}}, CorrectOption: "A", Explanation: map[string]string{"en": "'Best regards,' followed by your name works in most work emails."}},
					{Index: 5, Type: PromptRewrite, Scenario: map[string]string{"en": "Polite reminder to a manager"}, Question: "Rewrite this in a polite workplace sentence:", RewritePrompt: "Make 'Send me the report fast today' polite and clear.", SampleDraft: "Send me the report fast today", CleanVersion: "Could you please share the report by 5 PM today?", Rule: "Replace 'fast' with 'Could you please...' and a specific time."},
				},
			},
			{
				LessonNumber: 2,
				Title:        "Attaching files and thanking colleagues",
				Prompts: []PracticePrompt{
					{Index: 1, Type: PromptMCQ, Scenario: map[string]string{"en": "Sending an attached PDF"}, Question: "Which sentence sounds natural?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Please find the updated quotation attached."}}, {ID: "B", Text: map[string]string{"en": "I attach down here look."}}, {ID: "C", Text: map[string]string{"en": "File is inside open."}}}, CorrectOption: "A", Explanation: map[string]string{"en": "'Please find ... attached' is clear and standard."}},
					{Index: 2, Type: PromptMCQ, Scenario: map[string]string{"en": "Apologizing for a short delay"}, Question: "Which reply is professional?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Thank you for your patience. Here is the revised schedule."}}, {ID: "B", Text: map[string]string{"en": "Sorry I was too busy."}}, {ID: "C", Text: map[string]string{"en": "Late because traffic."}}}, CorrectOption: "A", Explanation: map[string]string{"en": "Thank the reader for waiting and provide the deliverable right away."}},
					{Index: 3, Type: PromptMCQ, Scenario: map[string]string{"en": "Asking to reschedule a call"}, Question: "Which sentence is clearest?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Could we move our 3 PM call to 4:30 PM today?"}}, {ID: "B", Text: map[string]string{"en": "Not possible 3 PM change."}}, {ID: "C", Text: map[string]string{"en": "Call later."}}}, CorrectOption: "A", Explanation: map[string]string{"en": "Always propose a clear replacement time."}},
					{Index: 4, Type: PromptMCQ, Scenario: map[string]string{"en": "Following up after two days"}, Question: "Which reminder is courteous?", Options: []Option{{ID: "A", Text: map[string]string{"en": "Just following up on my email below—please let me know if you need any details."}}, {ID: "B", Text: map[string]string{"en": "Why are you ignoring my email?"}}, {ID: "C", Text: map[string]string{"en": "Reply immediately."}}}, CorrectOption: "A", Explanation: map[string]string{"en": "Keep follow-ups calm and helpful."}},
					{Index: 5, Type: PromptRewrite, Scenario: map[string]string{"en": "Requesting missing details"}, Question: "Rewrite politely:", RewritePrompt: "Make 'Your form has mistake fix it' polite and specific.", SampleDraft: "Your form has mistake fix it", CleanVersion: "Could you please check the phone number on your form and send the updated copy?", Rule: "Point to the exact field politely instead of saying 'has mistake'."},
				},
			},
		},
	}
}
