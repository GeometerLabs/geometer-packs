package desk_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/agents/go/internal/desk"
)

func sampleRegistry(t *testing.T) *desk.Registry {
	t.Helper()
	reg, err := desk.NewRegistry([]*desk.Checklist{
		{
			ID:               "bank-kyc-unblock",
			Version:          "1.0.0",
			Title:            "Bank KYC Update & Account Unblock",
			Titles:           map[string]string{"hi": "बैंक केवाईसी अद्यतन और खाता अनब्लॉक", "kn": "ಬ್ಯಾಂಕ್ ಕೆವೈಸಿ ನವೀಕರಣ", "ml": "ബാങ്ക് കെവൈസി അപ്‌ഡേറ്റ്"},
			State:            "All India (RBI Regulated)",
			Office:           "Home Bank Branch — Branch Manager",
			Offices:          map[string]string{"hi": "होम बैंक शाखा — शाखा प्रबंधक"},
			SourceURL:        "https://www.rbi.org.in/commonman/English/Scripts/Notification.aspx?Id=2607",
			LastVerifiedDate: "2026-12-01",
			Keywords:         []string{"bank kyc", "kyc unblock", "account frozen", "केवाईसी"},
			RequiredDocs: []desk.RequiredDoc{
				{ID: "aadhaar", Name: "Aadhaar Card (self-attested copy + original)", Names: map[string]string{"hi": "आधार कार्ड"}, Mandatory: true},
				{ID: "pan", Name: "PAN Card or Form 60", Names: map[string]string{"hi": "पैन कार्ड या फॉर्म 60"}, Mandatory: true},
				{ID: "passbook", Name: "Bank Passbook front page copy", Names: map[string]string{"hi": "बैंक पासबुक की प्रति"}, Mandatory: true},
				{ID: "photo", Name: "2 Passport-size photographs", Mandatory: false},
			},
			RequiredFields: []string{"applicant_name", "account_number", "branch_name", "phone"},
			LetterTemplate: desk.LetterTemplate{
				Subject: map[string]string{
					"en": "Request for Re-KYC Update and Unblocking of Account {{account_number}}",
					"hi": "खाता संख्या {{account_number}} के पुनः केवाईसी और अनब्लॉक हेतु आवेदन",
				},
				Salutation: map[string]string{
					"en": "Respected Branch Manager,",
					"hi": "आदरणीय शाखा प्रबंधक महोदय/महोदया,",
				},
				Body: map[string]string{
					"en": "I, {{applicant_name}}, maintain account {{account_number}} at {{branch_name}}. Enclosed documents:\n{{enclosed_docs}}\nContact: {{phone}}.",
					"hi": "मैं, {{applicant_name}}, शाखा {{branch_name}} में खाता {{account_number}} का धारक हूँ। संलग्न दस्तावेज़:\n{{enclosed_docs}}\nसंपर्क: {{phone}}।",
				},
				Closing: map[string]string{
					"en": "Yours faithfully,",
					"hi": "भवदीय/भवदीया,",
				},
			},
		},
		{
			ID:               "electricity-meter-name-transfer",
			Version:          "1.0.0",
			Title:            "Electricity Meter Name Transfer",
			State:            "Karnataka (BESCOM / ESCOMs)",
			Office:           "Assistant Executive Engineer (Sub-Division Office)",
			SourceURL:        "https://bescom.karnataka.gov.in/english",
			LastVerifiedDate: "2026-12-02",
			Keywords:         []string{"electricity meter", "meter name transfer", "bescom"},
			RequiredDocs: []desk.RequiredDoc{
				{ID: "latest_bill", Name: "Latest Electricity Bill + Paid Receipt", Mandatory: true},
				{ID: "sale_deed", Name: "Registered Sale Deed / Khata Extract", Mandatory: true},
				{ID: "id_proof", Name: "Applicant Government Photo ID", Mandatory: true},
			},
			LetterTemplate: desk.LetterTemplate{
				Subject: map[string]string{"en": "Application for Transfer of Electricity Installation {{consumer_number}}"},
				Body:    map[string]string{"en": "I, {{applicant_name}}, request name transfer of RR/Consumer Number {{consumer_number}} from {{old_name}} to {{applicant_name}}.\n{{enclosed_docs}}"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	return reg
}

func openTestDesk(t *testing.T, dataDir string, nowMs *int64, dailyCap int) *desk.Desk {
	t.Helper()
	d, err := desk.Open(desk.Options{
		DataDir:  dataDir,
		Registry: sampleRegistry(t),
		Config: desk.Config{
			Name:                 "Test Jan Suvidha Desk",
			Timezone:             "Asia/Kolkata",
			DailyModelCapPerUser: dailyCap,
			Mode:                 "fakes",
		},
		Now: func() int64 { return *nowMs },
	})
	if err != nil {
		t.Fatalf("desk.Open: %v", err)
	}
	return d
}

func TestChecklistValidationRejectsInvalid(t *testing.T) {
	bad := &desk.Checklist{
		ID:               "bad-scheme",
		Version:          "1.0.0",
		Title:            "Bad Scheme",
		State:            "Test",
		Office:           "Test Office",
		SourceURL:        "not-a-url",
		LastVerifiedDate: "12-09-2026", // wrong format
	}
	if err := desk.ValidateChecklist(bad); err == nil {
		t.Fatal("expected ValidateChecklist to reject bad URL, date, docs, and template")
	}
}

func TestSituation1_UnknownSchemeRefusesCleanly(t *testing.T) {
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, t.TempDir(), &nowMs, 5)
	defer d.Close()

	_, err := d.StartSession(desk.StartSessionRequest{
		UserID: "citizen-1",
		Scheme: "PM Free Helicopter Subsidy 2026",
	})
	if !errors.Is(err, desk.ErrUnknownScheme) {
		t.Fatalf("expected ErrUnknownScheme, got %v", err)
	}

	resp, err := d.HandleMessage(desk.MessageRequest{
		UserID: "citizen-1",
		Text:   "Tell me eligibility for Free Gold Coin Yojana",
	})
	if err != nil {
		t.Fatalf("HandleMessage: %v", err)
	}
	if resp.Kind != "unknown_scheme" {
		t.Fatalf("expected kind=unknown_scheme, got %q", resp.Kind)
	}
	if !strings.Contains(resp.Reply, "will not guess") {
		t.Fatalf("expected explicit refusal wording, got %q", resp.Reply)
	}
	if len(resp.AvailableIDs) != 2 {
		t.Fatalf("expected 2 verified IDs listed, got %v", resp.AvailableIDs)
	}
}

func TestSituation2_ChecklistCitesLastVerifiedDate(t *testing.T) {
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, t.TempDir(), &nowMs, 5)
	defer d.Close()

	rep, err := d.StartSession(desk.StartSessionRequest{
		UserID:   "citizen-2",
		Scheme:   "bank kyc unblock",
		Language: "hi",
	})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if rep.LastVerifiedDate != "2026-12-01" {
		t.Fatalf("expected last_verified_date 2026-12-01, got %q", rep.LastVerifiedDate)
	}
	if !strings.HasPrefix(rep.SourceURL, "https://www.rbi.org.in/") {
		t.Fatalf("expected official RBI source URL, got %q", rep.SourceURL)
	}
	if rep.ChecklistSHA256 == "" {
		t.Fatal("expected non-empty checklist sha256")
	}
	if !strings.Contains(rep.Advice, "2026-12-01") {
		t.Fatalf("expected advice to cite last_verified_date, got %q", rep.Advice)
	}
	if rep.Disclaimer != desk.DisclaimerEN {
		t.Fatalf("expected mandatory disclaimer, got %q", rep.Disclaimer)
	}
}

func TestSituation3_MissingDocumentFlaggedBeforeDraft(t *testing.T) {
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, t.TempDir(), &nowMs, 5)
	defer d.Close()

	rep, err := d.StartSession(desk.StartSessionRequest{UserID: "citizen-3", Scheme: "bank-kyc-unblock"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	// Citizen only has aadhaar; missing pan & passbook.
	rep, err = d.UpdateDocs(rep.SessionID, []string{"aadhaar"}, nil)
	if err != nil {
		t.Fatalf("UpdateDocs: %v", err)
	}
	if rep.ReadyToVisit {
		t.Fatal("expected ReadyToVisit=false when mandatory docs are missing")
	}
	if len(rep.MissingMandatoryDocs) != 2 {
		t.Fatalf("expected 2 missing mandatory docs, got %d", len(rep.MissingMandatoryDocs))
	}
	if !strings.Contains(rep.Advice, "Do not travel yet") {
		t.Fatalf("expected pre-travel warning, got %q", rep.Advice)
	}

	draft, err := d.RenderLetter(desk.LetterRequest{
		SessionID: rep.SessionID,
		Fields:    map[string]string{"applicant_name": "Kiran Rao", "account_number": "123456"},
	})
	if !errors.Is(err, desk.ErrMissingMandatoryDocs) {
		t.Fatalf("expected ErrMissingMandatoryDocs, got %v", err)
	}
	if draft == nil || len(draft.MissingMandatoryDocs) != 2 {
		t.Fatalf("expected draft warning with 2 missing docs, got %+v", draft)
	}
}

func TestSituation4_FormalLetterPreservesExactNamesAndRefsWithDisclaimer(t *testing.T) {
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, t.TempDir(), &nowMs, 5)
	defer d.Close()

	rep, err := d.StartSession(desk.StartSessionRequest{UserID: "citizen-4", Scheme: "bank-kyc-unblock", Language: "hi"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	rep, err = d.UpdateDocs(rep.SessionID, []string{"aadhaar", "pan", "passbook"}, nil)
	if err != nil {
		t.Fatalf("UpdateDocs: %v", err)
	}
	if !rep.ReadyToVisit {
		t.Fatal("expected ReadyToVisit=true once all mandatory docs present")
	}

	exactName := "Smt. Lakshmi Narayan-Iyer (C/o V. K. Iyer)"
	exactAcc := "0049-SBIN-9981-0023/A"
	exactBranch := "Mandya Town Main Branch (IFSC: SBIN0000871)"

	draft, err := d.RenderLetter(desk.LetterRequest{
		SessionID: rep.SessionID,
		Language:  "hi",
		Fields: map[string]string{
			"applicant_name": exactName,
			"account_number": exactAcc,
			"branch_name":    exactBranch,
			"phone":          "+91-98450-11223",
		},
	})
	if err != nil {
		t.Fatalf("RenderLetter: %v", err)
	}
	if draft.AutoSubmitted {
		t.Fatal("AutoSubmitted must always be false")
	}
	for _, want := range []string{exactName, exactAcc, exactBranch, "+91-98450-11223", "2026-12-01", desk.DisclaimerEN} {
		if !strings.Contains(draft.TextEN, want) {
			t.Errorf("English letter missing verbatim string %q\nLetter:\n%s", want, draft.TextEN)
		}
		if !strings.Contains(draft.HTMLPrintable, want) {
			t.Errorf("HTML letter missing verbatim string %q", want)
		}
	}
	if !strings.Contains(draft.TextLocal, exactName) || !strings.Contains(draft.TextLocal, exactAcc) {
		t.Errorf("Hindi local letter missing exact name or account ref:\n%s", draft.TextLocal)
	}
	if !strings.Contains(draft.TextLocal, desk.DisclaimersByLang["hi"]) {
		t.Errorf("Hindi local letter missing Hindi disclaimer")
	}
}

func TestSituation5_TokenReminderFiresOnceAcrossCrashRestart(t *testing.T) {
	dataDir := t.TempDir()
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, dataDir, &nowMs, 5)

	tok, err := d.RegisterToken(desk.RegisterTokenRequest{
		UserID:        "citizen-5",
		ChecklistID:   "bank-kyc-unblock",
		ApplicantName: "Suresh Patil",
		TokenNumber:   "SBI/KYC/2026/08812",
		SubmittedDate: "2026-12-09",
		DueDate:       "2026-12-15",
	})
	if err != nil {
		t.Fatalf("RegisterToken: %v", err)
	}

	// Simulate crash & restart before due date.
	_ = d.Close()
	d = openTestDesk(t, dataDir, &nowMs, 5)

	// Before due date: 0 reminders.
	early, err := d.ProcessDueReminders(time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC).UnixMilli())
	if err != nil || len(early) != 0 {
		t.Fatalf("expected 0 early dispatches, got %d (err=%v)", len(early), err)
	}

	// On due date (past 09:00 IST): fires exactly once.
	dueMs := time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC).UnixMilli() // 11:30 IST
	first, err := d.ProcessDueReminders(dueMs)
	if err != nil {
		t.Fatalf("ProcessDueReminders: %v", err)
	}
	if len(first) != 1 {
		t.Fatalf("expected 1 due dispatch, got %d", len(first))
	}
	if first[0].Reminder.TokenNumber != tok.TokenNumber {
		t.Fatalf("token mismatch: got %q", first[0].Reminder.TokenNumber)
	}
	if !strings.Contains(first[0].EscalationTextEN, "SBI/KYC/2026/08812") ||
		!strings.Contains(first[0].EscalationTextEN, "Suresh Patil") ||
		!strings.Contains(first[0].EscalationTextEN, desk.DisclaimerEN) {
		t.Fatalf("escalation letter missing required verbatim fields or disclaimer:\n%s", first[0].EscalationTextEN)
	}
	if first[0].AutoSubmitted {
		t.Fatal("escalation draft must never auto-submit")
	}

	// Simulate crash & restart AFTER dispatch: must NOT fire a duplicate reminder!
	_ = d.Close()
	d = openTestDesk(t, dataDir, &nowMs, 5)
	defer d.Close()

	second, err := d.ProcessDueReminders(dueMs + 24*3600*1000)
	if err != nil {
		t.Fatalf("second ProcessDueReminders: %v", err)
	}
	if len(second) != 0 {
		t.Fatalf("expected 0 duplicate reminders after restart, got %d", len(second))
	}
}

func TestSituation6_UploadedPhotoWipedFromDiskAndSQLiteImmediately(t *testing.T) {
	tmp := t.TempDir()
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, filepath.Join(tmp, "data"), &nowMs, 5)
	defer d.Close()

	rep, err := d.StartSession(desk.StartSessionRequest{UserID: "citizen-6", Scheme: "bank-kyc-unblock"})
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}

	photoPath := filepath.Join(tmp, "aadhaar-front-pii.jpg")
	secretBytes := []byte("MOCK-AADHAAR-PHOTO-1234-5678-9012-RAW-BYTES")
	if err := os.WriteFile(photoPath, secretBytes, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	res, err := d.ProcessDocumentPhoto(desk.PhotoExtractionRequest{
		SessionID:     rep.SessionID,
		UserID:        "citizen-6",
		FilePath:      photoPath,
		PhotoBytes:    append([]byte(nil), secretBytes...),
		CaptionOrText: "Here is my Aadhaar card and PAN card photo",
	})
	if err != nil {
		t.Fatalf("ProcessDocumentPhoto: %v", err)
	}
	if !res.WipedFromDisk || !res.WipedFromSQLite {
		t.Fatalf("expected disk and sqlite wipe=true, got %+v", res)
	}
	if res.RemainingPhotoCount != 0 {
		t.Fatalf("expected 0 remaining photos in SQLite, got %d", res.RemainingPhotoCount)
	}
	if _, err := os.Stat(photoPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected photo file to be deleted from disk, stat err=%v", err)
	}
	count, err := d.StoredPhotoCount()
	if err != nil || count != 0 {
		t.Fatalf("expected StoredPhotoCount()=0, got %d (err=%v)", count, err)
	}
	// Verify checklist extracted aadhaar & pan and still flags passbook as missing.
	updated, err := d.GetPreVisitReport(rep.SessionID)
	if err != nil {
		t.Fatalf("GetPreVisitReport: %v", err)
	}
	if len(updated.PresentDocs) != 2 || len(updated.MissingMandatoryDocs) != 1 || updated.MissingMandatoryDocs[0].ID != "passbook" {
		t.Fatalf("expected aadhaar+pan present and passbook missing, got present=%v missing=%v", updated.PresentDocs, updated.MissingMandatoryDocs)
	}
}

func TestSituation7_BudgetCapFallsBackToButtonMenu(t *testing.T) {
	dataDir := t.TempDir()
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, dataDir, &nowMs, 2) // daily cap = 2 per user

	for i := 1; i <= 2; i++ {
		resp, err := d.HandleMessage(desk.MessageRequest{UserID: "citizen-7", Text: "bank kyc", Language: "en"})
		if err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
		if resp.Mode != "normal" {
			t.Fatalf("call %d expected mode=normal, got %q", i, resp.Mode)
		}
	}

	// Simulate restart: daily cap must still be enforced from SQLite!
	_ = d.Close()
	d = openTestDesk(t, dataDir, &nowMs, 2)
	defer d.Close()

	capped, err := d.HandleMessage(desk.MessageRequest{UserID: "citizen-7", Text: "bank kyc", Language: "en"})
	if err != nil {
		t.Fatalf("3rd call: %v", err)
	}
	if capped.Mode != "button_menu" || capped.Kind != "button_menu" {
		t.Fatalf("expected button_menu fallback on 3rd call, got kind=%q mode=%q", capped.Kind, capped.Mode)
	}
	if len(capped.Buttons) < 2 {
		t.Fatalf("expected deterministic checklist buttons, got %+v", capped.Buttons)
	}

	// Tapping a deterministic button still works at zero model cost even while capped!
	btnResp, err := d.HandleMessage(desk.MessageRequest{UserID: "citizen-7", Text: "checklist:bank-kyc-unblock", Language: "en"})
	if err != nil {
		t.Fatalf("button tap: %v", err)
	}
	if btnResp.Kind != "checklist_started" || btnResp.Report == nil {
		t.Fatalf("expected button tap to start checklist, got %+v", btnResp)
	}

	// Next day: cap resets cleanly.
	nowMs = time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC).UnixMilli()
	nextDay, err := d.HandleMessage(desk.MessageRequest{UserID: "citizen-7", Text: "bank kyc", Language: "en"})
	if err != nil || nextDay.Mode != "normal" {
		t.Fatalf("expected next day reset to normal mode, got %+v (err=%v)", nextDay, err)
	}
}

func TestSituation8_StopDeletesActiveRemindersAndBlocksFuture(t *testing.T) {
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, t.TempDir(), &nowMs, 5)
	defer d.Close()

	if _, err := d.RegisterToken(desk.RegisterTokenRequest{
		UserID:        "citizen-8",
		ChecklistID:   "bank-kyc-unblock",
		ApplicantName: "Farida Begum",
		TokenNumber:   "TOK-888",
		DueDate:       "2026-12-12",
	}); err != nil {
		t.Fatalf("RegisterToken: %v", err)
	}
	// Another user's reminder must remain untouched.
	if _, err := d.RegisterToken(desk.RegisterTokenRequest{
		UserID:        "citizen-other",
		ChecklistID:   "bank-kyc-unblock",
		ApplicantName: "Other User",
		TokenNumber:   "TOK-OTHER",
		DueDate:       "2026-12-12",
	}); err != nil {
		t.Fatalf("RegisterToken other: %v", err)
	}

	stopResp, err := d.HandleMessage(desk.MessageRequest{UserID: "citizen-8", Text: "STOP"})
	if err != nil {
		t.Fatalf("STOP: %v", err)
	}
	if stopResp.Kind != "stop" || stopResp.Stop == nil || stopResp.Stop.DeletedReminders != 1 {
		t.Fatalf("expected 1 deleted reminder, got %+v", stopResp)
	}

	active, err := d.ActiveReminders("citizen-8")
	if err != nil || len(active) != 0 {
		t.Fatalf("expected 0 active reminders for citizen-8, got %d (err=%v)", len(active), err)
	}

	// Registering a new token after STOP must be refused.
	if _, err := d.RegisterToken(desk.RegisterTokenRequest{
		UserID:        "citizen-8",
		ChecklistID:   "bank-kyc-unblock",
		ApplicantName: "Farida Begum",
		TokenNumber:   "TOK-999",
		DueDate:       "2026-12-20",
	}); !errors.Is(err, desk.ErrUserOptedOut) {
		t.Fatalf("expected ErrUserOptedOut after STOP, got %v", err)
	}

	// Due date passes: only citizen-other receives a reminder; citizen-8 receives zero.
	dispatches, err := d.ProcessDueReminders(time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC).UnixMilli())
	if err != nil {
		t.Fatalf("ProcessDueReminders: %v", err)
	}
	if len(dispatches) != 1 || dispatches[0].Reminder.UserID != "citizen-other" {
		t.Fatalf("expected only citizen-other dispatch, got %+v", dispatches)
	}
}

func TestHTTPAPI_EndToEnd(t *testing.T) {
	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d := openTestDesk(t, t.TempDir(), &nowMs, 2)
	defer d.Close()

	h := desk.NewHandler(d)

	doReq := func(method, path string, body []byte) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(body))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		return rec
	}

	// Health check
	rec := doReq(http.MethodGet, "/healthz", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /healthz failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Unknown scheme -> 404
	rec = doReq(http.MethodPost, "/api/sessions", []byte(`{"user_id":"h1","scheme":"invented-scheme"}`))
	if rec.Code != 404 {
		t.Fatalf("expected 404 for unknown scheme, got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Start verified session -> 200
	rec = doReq(http.MethodPost, "/api/sessions", []byte(`{"user_id":"h1","scheme":"bank-kyc-unblock","language":"en"}`))
	if rec.Code != 200 {
		t.Fatalf("expected 200 for verified scheme, got status=%d body=%s", rec.Code, rec.Body.String())
	}
	var rep desk.PreVisitReport
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		t.Fatalf("decode session: %v", err)
	}

	// Letter before docs present -> 409 Conflict flagging missing mandatory docs
	rec = doReq(http.MethodPost, "/api/sessions/"+rep.SessionID+"/letter", []byte(`{"fields":{"applicant_name":"Asha"}}`))
	if rec.Code != 409 {
		t.Fatalf("expected 409 when mandatory docs missing, got status=%d body=%s", rec.Code, rec.Body.String())
	}

	// Ephemeral photo via base64 -> wiped immediately
	b64 := base64.StdEncoding.EncodeToString([]byte("FAKE-IMAGE-BYTES"))
	photoPayload, _ := json.Marshal(map[string]any{
		"user_id":          "h1",
		"photo_base64":     b64,
		"detected_doc_ids": []string{"aadhaar", "pan", "passbook"},
	})
	rec = doReq(http.MethodPost, "/api/sessions/"+rep.SessionID+"/photo", photoPayload)
	if rec.Code != 200 {
		t.Fatalf("photo upload failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var photoRes desk.PhotoExtractionResult
	if err := json.Unmarshal(rec.Body.Bytes(), &photoRes); err != nil {
		t.Fatalf("decode photoRes: %v", err)
	}
	if !photoRes.WipedFromSQLite || photoRes.RemainingPhotoCount != 0 {
		t.Fatalf("expected wiped photo with 0 remaining, got %+v", photoRes)
	}

	// Letter after all mandatory docs present -> 200
	rec = doReq(http.MethodPost, "/api/sessions/"+rep.SessionID+"/letter", []byte(`{"fields":{"applicant_name":"Asha Devi","account_number":"SBIN-990011","branch_name":"Mysuru Main","phone":"9900112233"}}`))
	if rec.Code != 200 {
		t.Fatalf("expected 200 for complete letter, got status=%d body=%s", rec.Code, rec.Body.String())
	}
	var draft desk.LetterDraft
	if err := json.Unmarshal(rec.Body.Bytes(), &draft); err != nil {
		t.Fatalf("decode draft: %v", err)
	}
	if !strings.Contains(draft.TextEN, "Asha Devi") || !strings.Contains(draft.TextEN, "SBIN-990011") || !strings.Contains(draft.TextEN, desk.DisclaimerEN) {
		t.Fatalf("letter missing exact name, account, or disclaimer: %s", draft.TextEN)
	}

	// Privacy audit confirms 0 stored photos
	rec = doReq(http.MethodGet, "/api/privacy/audit", nil)
	if rec.Code != 200 {
		t.Fatalf("GET /api/privacy/audit failed: status=%d", rec.Code)
	}
	var audit desk.PrivacyAudit
	_ = json.Unmarshal(rec.Body.Bytes(), &audit)
	if audit.StoredPhotosCount != 0 {
		t.Fatalf("expected 0 stored photos in audit, got %d", audit.StoredPhotosCount)
	}
}
