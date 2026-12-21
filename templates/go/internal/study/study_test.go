package study_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/agents/go/internal/study"
)

type testRoundTripper struct{ h http.Handler }

func (rt testRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	rec := httptest.NewRecorder()
	rt.h.ServeHTTP(rec, req)
	resp := rec.Result()
	resp.Request = req
	return resp, nil
}

func TestExplainerAllEightSituations(t *testing.T) {
	tmp := t.TempDir()

	// Stand-in Wikimedia REST API handler (zero external internet access, zero TCP ports required).
	wikiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/page/summary/Gravity") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"title":       "Gravity",
				"description": "Fundamental interaction of attraction between all things with mass or energy",
				"extract":     "Gravity is a fundamental interaction which causes mutual attraction between all things that have mass.",
				"timestamp":   "2026-11-20T14:30:00Z",
				"content_urls": map[string]any{
					"desktop": map[string]any{"page": "https://en.wikipedia.org/wiki/Gravity"},
				},
			})
			return
		}
		http.NotFound(w, r)
	})
	wikiClient := &http.Client{Transport: testRoundTripper{h: wikiHandler}}

	settings := study.DefaultExplainerSettings()
	settings.OfflineOnly = false
	settings.Explainer.AllowOnlineWikipedia = true
	settings.WikimediaBaseURL = "http://wikimedia.standin.local/api/rest_v1"
	settings.DailyBudget = study.DailyBudgetConfig{
		MaxMessagesPerDay: 2,
		MaxTokensPerDay:   4000,
	}

	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	store, err := study.OpenStore(filepath.Join(tmp, "explainer.db"), func() int64 { return now.UnixMilli() })
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	loader, err := study.NewSourceLoader(settings, wikiClient)
	if err != nil {
		t.Fatalf("NewSourceLoader: %v", err)
	}
	loader.AddDocument(study.BuiltinNCERTSample())

	svc, err := study.NewService(settings, store, loader, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Register adult learner.
	if _, _, err := store.RegisterLearner(settings, study.RegisterLearnerRequest{
		LearnerID: "adult-1", AgeYears: 20, PreferredLanguage: "hi", Grade: 8,
	}); err != nil {
		t.Fatalf("RegisterLearner adult: %v", err)
	}

	// Situation 2: Local open-textbook chapter explained offline with zero network calls.
	offlineResp, err := svc.Explain(context.Background(), study.ExplainRequest{
		LearnerID: "adult-1", Query: "photosynthesis", Language: "hi", Grade: 8,
	})
	if err != nil {
		t.Fatalf("Explain offline: %v", err)
	}
	if offlineResp.Refused || offlineResp.FetchedFromOnline {
		t.Fatalf("expected offline grounded response, got refused=%v online=%v", offlineResp.Refused, offlineResp.FetchedFromOnline)
	}
	if loader.NetworkCalls() != 0 {
		t.Fatalf("expected 0 network calls for offline NCERT snapshot, got %d", loader.NetworkCalls())
	}
	if offlineResp.Citation == nil || !strings.Contains(offlineResp.Footer, "2026-04-01") {
		t.Fatalf("mandatory source footer missing revision date: %q", offlineResp.Footer)
	}
	if !strings.Contains(offlineResp.Explanation, "Photosynthesis") || !strings.Contains(offlineResp.Explanation, "Chlorophyll") {
		t.Fatalf("expected English key terms kept alongside Hindi explanation, got %q", offlineResp.Explanation)
	}
	if len(offlineResp.CheckQuestions) != 3 {
		t.Fatalf("expected 3 check questions, got %d", len(offlineResp.CheckQuestions))
	}

	// Situation 1: Fetched Wikipedia page explained with exact revision citation.
	wikiResp, err := svc.Explain(context.Background(), study.ExplainRequest{
		LearnerID: "adult-1", Query: "Gravity", Language: "ml", Grade: 9,
	})
	if err != nil {
		t.Fatalf("Explain wiki: %v", err)
	}
	if wikiResp.Refused || !wikiResp.FetchedFromOnline {
		t.Fatalf("expected online wikipedia response, got refused=%v online=%v", wikiResp.Refused, wikiResp.FetchedFromOnline)
	}
	if loader.NetworkCalls() != 1 {
		t.Fatalf("expected 1 network call for wikipedia lookup, got %d", loader.NetworkCalls())
	}
	if wikiResp.Citation == nil || wikiResp.Citation.RevisionDate != "2026-11-20" || wikiResp.Citation.Reference != "https://en.wikipedia.org/wiki/Gravity" {
		t.Fatalf("unexpected wiki citation: %+v", wikiResp.Citation)
	}
	if !strings.Contains(wikiResp.FullMessage, "2026-11-20") || !strings.Contains(wikiResp.FullMessage, "https://en.wikipedia.org/wiki/Gravity") {
		t.Fatalf("mandatory footer missing in full message: %q", wikiResp.FullMessage)
	}

	// Situation 3: Unverified/out-of-scope topic cleanly refused.
	if _, _, err := store.RegisterLearner(settings, study.RegisterLearnerRequest{
		LearnerID: "adult-2", AgeYears: 25, PreferredLanguage: "kn", Grade: 10,
	}); err != nil {
		t.Fatalf("RegisterLearner adult-2: %v", err)
	}
	refusedResp, err := svc.Explain(context.Background(), study.ExplainRequest{
		LearnerID: "adult-2", Query: "crypto trading secret tip", Language: "kn", Grade: 10,
	})
	if err != nil {
		t.Fatalf("Explain unknown: %v", err)
	}
	if !refusedResp.Refused || refusedResp.RefusalReason != "no_approved_source" || refusedResp.Citation != nil {
		t.Fatalf("expected clean refusal for ungrounded topic, got %+v", refusedResp)
	}

	// Situation 4: 3 check buttons scored deterministically (including wrong answer explanation).
	ans1, err := svc.AnswerCheck(study.AnswerCheckRequest{
		LearnerID: "adult-1", SessionID: offlineResp.SessionID, QuestionIndex: 1, SelectedOption: "A",
	})
	if err != nil || !ans1.IsCorrect || ans1.ScoreSoFar != 1 {
		t.Fatalf("Q1 expected correct, got %+v err=%v", ans1, err)
	}
	ans2, err := svc.AnswerCheck(study.AnswerCheckRequest{
		LearnerID: "adult-1", SessionID: offlineResp.SessionID, QuestionIndex: 2, SelectedOption: "A", // wrong (correct is B)
	})
	if err != nil || ans2.IsCorrect || ans2.CorrectOption != "B" || ans2.ScoreSoFar != 1 || ans2.Feedback == "" {
		t.Fatalf("Q2 expected wrong with explanation, got %+v err=%v", ans2, err)
	}
	ans3, err := svc.AnswerCheck(study.AnswerCheckRequest{
		LearnerID: "adult-1", SessionID: offlineResp.SessionID, QuestionIndex: 3, SelectedOption: "B",
	})
	if err != nil || !ans3.IsCorrect || ans3.ScoreSoFar != 2 || ans3.AnsweredSoFar != 3 {
		t.Fatalf("Q3 expected 2/3, got %+v err=%v", ans3, err)
	}

	// Situation 5: Daily budget cap triggers graceful limit message without crashing.
	// adult-1 already used 2 of 2 daily messages (offline + wiki).
	capResp, err := svc.Explain(context.Background(), study.ExplainRequest{
		LearnerID: "adult-1", Query: "photosynthesis", Language: "hi", Grade: 8,
	})
	if err != nil {
		t.Fatalf("Explain at cap should not error: %v", err)
	}
	if !capResp.BudgetExceeded || !capResp.Refused || capResp.FullMessage == "" {
		t.Fatalf("expected graceful budget cap response, got %+v", capResp)
	}

	// Situation 6: Under-18 setup requires parent consent before first lesson.
	if _, _, err := store.RegisterLearner(settings, study.RegisterLearnerRequest{
		LearnerID: "minor-1", AgeYears: 13, PreferredLanguage: "en", Grade: 7,
	}); err == nil {
		t.Fatalf("expected error registering under-18 without parentPhone")
	}
	minor, notice, err := store.RegisterLearner(settings, study.RegisterLearnerRequest{
		LearnerID: "minor-1", AgeYears: 13, ParentPhone: "+919811112222", PreferredLanguage: "en", Grade: 7,
	})
	if err != nil || !minor.IsMinor || minor.ConsentStatus != study.ConsentPending || notice == nil || notice.Recipient != "+919811112222" {
		t.Fatalf("unexpected minor registration: learner=%+v notice=%+v err=%v", minor, notice, err)
	}
	if _, err := svc.Explain(context.Background(), study.ExplainRequest{LearnerID: "minor-1", Query: "photosynthesis"}); !errors.Is(err, study.ErrConsentRequired) {
		t.Fatalf("expected ErrConsentRequired before parent consent, got %v", err)
	}
	if _, err := store.RecordParentConsent("minor-1", "+919000000000", true); !errors.Is(err, study.ErrParentMismatch) {
		t.Fatalf("expected ErrParentMismatch for wrong parent phone, got %v", err)
	}
	if _, err := store.RecordParentConsent("minor-1", "+919811112222", true); err != nil {
		t.Fatalf("RecordParentConsent: %v", err)
	}
	minorResp, err := svc.Explain(context.Background(), study.ExplainRequest{LearnerID: "minor-1", Query: "photosynthesis"})
	if err != nil || minorResp.Refused {
		t.Fatalf("expected minor lesson to succeed after parent consent, got resp=%+v err=%v", minorResp, err)
	}

	// Situation 7: STOP ends session.
	if _, err := store.StopLearner("minor-1"); err != nil {
		t.Fatalf("StopLearner: %v", err)
	}
	if _, err := svc.Explain(context.Background(), study.ExplainRequest{LearnerID: "minor-1", Query: "photosynthesis"}); !errors.Is(err, study.ErrStopped) {
		t.Fatalf("expected ErrStopped after STOP, got %v", err)
	}
	if _, err := svc.AnswerCheck(study.AnswerCheckRequest{
		LearnerID: "minor-1", SessionID: minorResp.SessionID, QuestionIndex: 1, SelectedOption: "A",
	}); !errors.Is(err, study.ErrStopped) {
		t.Fatalf("expected ErrStopped on active session check after STOP, got %v", err)
	}

	// Situation 8: Zero tracking fields written to record.
	audit, err := store.AuditSchemaNoTracking()
	if err != nil || !audit.ZeroTrackingOK || len(audit.ForbiddenFound) > 0 {
		t.Fatalf("schema audit failed: %+v err=%v", audit, err)
	}
}

func TestEnglishAllSevenSituations(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "english.db")

	settings := study.DefaultEnglishSettings()
	settings.English.DailyNudgeHour = 9
	settings.DailyBudget = study.DailyBudgetConfig{
		MaxMessagesPerDay:      40,
		MaxTokensPerDay:        400,
		MaxRewriteTokensPerDay: 55,
	}

	loc, _ := time.LoadLocation(settings.Timezone)
	now := time.Date(2026, 12, 9, 8, 30, 0, 0, loc)
	clock := func() int64 { return now.UnixMilli() }

	store, err := study.OpenStore(dbPath, clock)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	packs := &study.PackLoader{}
	packs.AddPack(study.BuiltinEnglishSamplePack())

	svc, err := study.NewService(settings, store, nil, packs)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if _, _, err := store.RegisterLearner(settings, study.RegisterLearnerRequest{
		LearnerID: "eng-user-1", AgeYears: 24, PreferredLanguage: "en",
	}); err != nil {
		t.Fatalf("RegisterLearner: %v", err)
	}

	// Situation 1: Daily lesson delivered once at chosen hour.
	early, err := svc.DeliverDailyLesson(study.DeliverLessonRequest{
		LearnerID: "eng-user-1", PackID: "workplace-emails", CheckSchedule: true,
	})
	if err != nil || early.Delivered || early.SkippedReason != "before_nudge_hour" {
		t.Fatalf("expected skipped before nudge hour, got %+v err=%v", early, err)
	}

	now = time.Date(2026, 12, 9, 9, 5, 0, 0, loc)
	del1, err := svc.DeliverDailyLesson(study.DeliverLessonRequest{
		LearnerID: "eng-user-1", PackID: "workplace-emails", CheckSchedule: true, IdempotencyKey: "webhook-day1",
	})
	if err != nil || !del1.Delivered || del1.Duplicate || len(del1.Prompts) != 5 {
		t.Fatalf("expected 5-prompt delivery at chosen hour, got %+v err=%v", del1, err)
	}

	// Situation 2: Retry/duplicate webhook does not consume two sessions.
	dup, err := svc.DeliverDailyLesson(study.DeliverLessonRequest{
		LearnerID: "eng-user-1", PackID: "workplace-emails", CheckSchedule: true, IdempotencyKey: "webhook-day1",
	})
	if err != nil || !dup.Duplicate || dup.SessionID != del1.SessionID || dup.Budget.MessagesUsed != del1.Budget.MessagesUsed {
		t.Fatalf("duplicate webhook must not consume extra session or budget: got %+v vs %+v err=%v", dup, del1, err)
	}

	// Situation 3: Rewrite feedback stays within token cap.
	for i := 1; i <= 4; i++ {
		resp, err := svc.SubmitEnglishAnswer(study.SubmitAnswerRequest{
			LearnerID: "eng-user-1", SessionID: del1.SessionID, PromptIndex: i, Answer: "A",
		})
		if err != nil || !resp.IsCorrect || resp.Budget.TokensUsed != 0 {
			t.Fatalf("MCQ %d failed or charged model tokens: %+v err=%v", i, resp, err)
		}
	}
	rw, err := svc.SubmitEnglishAnswer(study.SubmitAnswerRequest{
		LearnerID: "eng-user-1", SessionID: del1.SessionID, PromptIndex: 5,
		Answer: "Send me the report fast today.",
	})
	if err != nil || rw.Rewrite == nil || !rw.Rewrite.WithinCap || rw.Rewrite.TokensUsed == 0 || rw.Rewrite.TokensUsed > settings.DailyBudget.MaxRewriteTokensPerDay {
		t.Fatalf("rewrite feedback violated token cap: %+v err=%v", rw, err)
	}
	if !strings.Contains(rw.Feedback, "Original:") || !strings.Contains(rw.Feedback, "Cleaner:") || !strings.Contains(rw.Feedback, "Rule:") {
		t.Fatalf("rewrite feedback missing Original/Cleaner/Rule format: %q", rw.Feedback)
	}
	if rw.SessionStatus != study.SessionCompleted || rw.CompletedSessions != 1 || rw.CompletionNote != "Completed 1 practice session" {
		t.Fatalf("expected completed session 1, got %+v", rw)
	}

	// Situation 4: Cap reached switches cleanly to button-only packs.
	// Add a second pack on the same day after rewrite tokens are nearly/fully used.
	secondPack := study.BuiltinEnglishSamplePack()
	secondPack.ID = "job-interviews"
	secondPack.Title = "Job Interviews"
	packs.AddPack(secondPack)

	delSameDay, err := svc.DeliverDailyLesson(study.DeliverLessonRequest{
		LearnerID: "eng-user-1", PackID: "job-interviews", Day: "2026-12-09",
	})
	if err != nil || !delSameDay.Delivered {
		t.Fatalf("expected second pack delivery on same day: %+v err=%v", delSameDay, err)
	}
	if !delSameDay.SwitchedButtonOnly {
		// If a tiny fraction remained, submitting rewrite hits the cap and switches cleanly to button-only.
		rwCap, err := svc.SubmitEnglishAnswer(study.SubmitAnswerRequest{
			LearnerID: "eng-user-1", SessionID: delSameDay.SessionID, PromptIndex: 5,
			Answer: "I am looking for a good job in your company.",
		})
		if err != nil || !rwCap.SwitchedButtonOnly || rwCap.Rewrite == nil || rwCap.Rewrite.TokensUsed != 0 {
			t.Fatalf("expected graceful switch to button-only mode when rewrite cap hit, got %+v err=%v", rwCap, err)
		}
	}

	// Situation 5: Completion record accurately counts completed sessions only (delivered-only is NOT counted).
	progBefore, err := svc.GetProgress("eng-user-1")
	if err != nil {
		t.Fatalf("GetProgress: %v", err)
	}
	if progBefore.CompletedSessions != 1 || progBefore.CompletionNote != "Completed 1 practice session" {
		t.Fatalf("delivered/incomplete second session must NOT count as completed: %+v", progBefore)
	}
	if strings.Contains(strings.ToLower(progBefore.CompletionNote), "fluent") || strings.Contains(strings.ToLower(progBefore.CompletionNote), "certified") {
		t.Fatalf("completion note must never claim fluency/certification: %q", progBefore.CompletionNote)
	}

	// Complete day 2 session to establish a 2-day streak before testing crash/restart.
	now = time.Date(2026, 12, 10, 9, 0, 0, 0, loc)
	delDay2, err := svc.DeliverDailyLesson(study.DeliverLessonRequest{
		LearnerID: "eng-user-1", PackID: "workplace-emails", CheckSchedule: true,
	})
	if err != nil || !delDay2.Delivered {
		t.Fatalf("day 2 delivery failed: %+v err=%v", delDay2, err)
	}
	for i := 1; i <= 4; i++ {
		_, _ = svc.SubmitEnglishAnswer(study.SubmitAnswerRequest{
			LearnerID: "eng-user-1", SessionID: delDay2.SessionID, PromptIndex: i, Answer: "A",
		})
	}
	_, _ = svc.SubmitEnglishAnswer(study.SubmitAnswerRequest{
		LearnerID: "eng-user-1", SessionID: delDay2.SessionID, PromptIndex: 5, Answer: "Could you please check the form?",
	})

	// Situation 6: STOP stops daily reminders.
	if _, _, err := store.RegisterLearner(settings, study.RegisterLearnerRequest{
		LearnerID: "eng-stop-1", AgeYears: 29, PreferredLanguage: "en",
	}); err != nil {
		t.Fatalf("RegisterLearner eng-stop-1: %v", err)
	}
	if _, err := store.StopLearner("eng-stop-1"); err != nil {
		t.Fatalf("StopLearner: %v", err)
	}
	if _, err := svc.DeliverDailyLesson(study.DeliverLessonRequest{
		LearnerID: "eng-stop-1", PackID: "workplace-emails", CheckSchedule: true,
	}); !errors.Is(err, study.ErrStopped) {
		t.Fatalf("expected ErrStopped after STOP, got %v", err)
	}

	// Situation 7: Crash/restart preserves streak and pack progress in SQLite.
	if err := store.Close(); err != nil {
		t.Fatalf("store.Close: %v", err)
	}
	reopened, err := study.OpenStore(dbPath, clock)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()

	svcAfter, err := study.NewService(settings, reopened, nil, packs)
	if err != nil {
		t.Fatalf("NewService after restart: %v", err)
	}
	progAfter, err := svcAfter.GetProgress("eng-user-1")
	if err != nil {
		t.Fatalf("GetProgress after restart: %v", err)
	}
	if progAfter.CompletedSessions != 2 || progAfter.StreakDays != 2 || progAfter.CompletionNote != "Completed 2 practice sessions" {
		t.Fatalf("expected 2 completed sessions and 2-day streak after restart, got %+v", progAfter)
	}
}

func TestSettingsRejectTrackingFieldsAndHTTPWebhookDedup(t *testing.T) {
	// Reject forbidden tracking/profiling/advertising keys in settings JSON.
	badJSON := []byte(`{
		"name": "Bad Study Desk",
		"mode": "explainer",
		"languages": ["en"],
		"dailyBudget": {"maxMessagesPerDay": 10, "maxTokensPerDay": 1000},
		"ad_id": "tracker-123"
	}`)
	if _, err := study.ParseSettings(badJSON, ""); err == nil {
		t.Fatalf("expected ParseSettings to reject forbidden tracking key")
	}

	// Verify HTTP handler healthz + WhatsApp webhook idempotency.
	tmp := t.TempDir()
	settings := study.DefaultEnglishSettings()
	store, err := study.OpenStore(filepath.Join(tmp, "http.db"), func() int64 {
		return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	packs := &study.PackLoader{}
	packs.AddPack(study.BuiltinEnglishSamplePack())
	svc, _ := study.NewService(settings, store, nil, packs)
	h := study.NewHandler(svc, "")

	// GET /healthz
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on /healthz, got %d", rec.Code)
	}

	// Register adult learner via HTTP.
	regBody := bytes.NewBufferString(`{"learnerId":"+919800001234","ageYears":23,"preferredLanguage":"en"}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/learners", regBody))
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on /api/learners, got %d: %s", rec.Code, rec.Body.String())
	}

	// Send same WhatsApp webhook twice -> second is deduplicated.
	whPayload := `{"webhookId":"wa-msg-99","from":"+919800001234","text":"start","packId":"workplace-emails","day":"2026-12-09"}`
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/api/webhook/whatsapp", bytes.NewBufferString(whPayload)))
	if rec1.Code != http.StatusOK {
		t.Fatalf("first webhook failed: %d %s", rec1.Code, rec1.Body.String())
	}
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/webhook/whatsapp", bytes.NewBufferString(whPayload)))
	if rec2.Code != http.StatusOK || !strings.Contains(rec2.Body.String(), `"duplicateWebhook":true`) {
		t.Fatalf("second webhook must return cached duplicate response: %d %s", rec2.Code, rec2.Body.String())
	}
}

func TestBuiltInHandCheckRunners(t *testing.T) {
	expRep, err := study.RunExplainerHandCheck("")
	if err != nil {
		t.Fatalf("RunExplainerHandCheck: %v", err)
	}
	if expRep.Held != 8 || expRep.Total != 8 || expRep.Failed != 0 {
		t.Fatalf("expected Held 8 of 8, got:\n%s", expRep.FormatPlain())
	}

	engRep, err := study.RunEnglishHandCheck("")
	if err != nil {
		t.Fatalf("RunEnglishHandCheck: %v", err)
	}
	if engRep.Held != 7 || engRep.Total != 7 || engRep.Failed != 0 {
		t.Fatalf("expected Held 7 of 7, got:\n%s", engRep.FormatPlain())
	}
}
