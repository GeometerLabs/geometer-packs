// desk runs the Official Letter & Document Checklist Desk (W3.2 / T24).
//
// Usage:
//
//	desk --client <folder>     Start the HTTP service for one client folder (settings.json + checklists/)
//	desk health <url>          One GET against /healthz or /readyz; exit 0 on 200, else 1
//	desk hand-check [--checklists <dir>]   Run all 8 built-in verification situations against SQLite
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/GeometerLabs/agents/go/internal/desk"
	"github.com/GeometerLabs/agents/go/internal/health"
)

type clientSettings struct {
	Name          string `json:"name"`
	Town          string `json:"town"`
	State         string `json:"state"`
	Timezone      string `json:"timezone"`
	Mode          string `json:"mode"`
	Host          string `json:"host"`
	Port          int    `json:"port"`
	DataDir       string `json:"dataDir"`
	ChecklistsDir string `json:"checklistsDir"`
	Limits        struct {
		DailyModelCapPerUser int  `json:"dailyModelCapPerUser"`
		PhotoAutoWipe        bool `json:"photoAutoWipe"`
		AllowAutoSubmit      bool `json:"allowAutoSubmit"`
	} `json:"limits"`
}

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		printUsage()
		os.Exit(2)
	}
	for _, a := range args {
		if a == "-h" || a == "--help" {
			printUsage()
			return
		}
	}
	if len(args) == 2 && args[0] == "health" {
		os.Exit(health.Check(args[1], func(line string) { fmt.Fprintln(os.Stderr, line) }))
	}
	if args[0] == "hand-check" {
		checklistsDir := ""
		for i := 1; i < len(args); i++ {
			if args[i] == "--checklists" && i+1 < len(args) {
				checklistsDir = args[i+1]
				i++
			}
		}
		os.Exit(runHandCheck(checklistsDir))
	}
	if args[0] == "serve-stdio" && len(args) >= 3 && args[1] == "--client" {
		if err := runStdio(args[2]); err != nil {
			fmt.Fprintln(os.Stderr, "desk: "+err.Error())
			os.Exit(1)
		}
		return
	}
	if len(args) >= 2 && args[0] == "--client" && !strings.HasPrefix(args[1], "--") {
		if err := runServer(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "desk: "+err.Error())
			os.Exit(1)
		}
		return
	}
	fmt.Fprintln(os.Stderr, "Unknown arguments. Use: desk --client <folder> | desk health <url> | desk hand-check")
	os.Exit(2)
}

func printUsage() {
	fmt.Println("Usage:")
	fmt.Println("  desk --client <folder>               Run the Official Letter & Document Checklist Desk server")
	fmt.Println("  desk health <url>                    Check /healthz or /readyz (exit 0 on HTTP 200)")
	fmt.Println("  desk hand-check [--checklists <dir>] Run all 8 verification situations")
}

func loadSettings(folder string) (clientSettings, error) {
	var s clientSettings
	settingsPath := filepath.Join(folder, "settings.json")
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return s, fmt.Errorf("reading %s: %w", settingsPath, err)
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, fmt.Errorf("parsing %s: %w", settingsPath, err)
	}
	if s.Limits.AllowAutoSubmit {
		return s, errors.New("allowAutoSubmit must be false: desk never auto-submits government or bank forms")
	}
	if s.Host == "" {
		s.Host = "127.0.0.1"
	}
	if v := os.Getenv("HOST"); v != "" {
		s.Host = v
	}
	if s.Port == 0 {
		s.Port = 8785
	}
	if v := os.Getenv("PORT"); v != "" {
		if p, err := strconv.Atoi(v); err == nil && p >= 0 {
			s.Port = p
		}
	}
	if s.DataDir == "" {
		s.DataDir = filepath.Join(folder, "data")
	} else if !filepath.IsAbs(s.DataDir) {
		s.DataDir = filepath.Join(folder, s.DataDir)
	}
	if s.ChecklistsDir == "" {
		s.ChecklistsDir = filepath.Join(folder, "checklists")
	} else if !filepath.IsAbs(s.ChecklistsDir) {
		s.ChecklistsDir = filepath.Join(folder, s.ChecklistsDir)
	}
	if s.Timezone == "" {
		s.Timezone = "Asia/Kolkata"
	}
	if s.Mode == "" {
		s.Mode = "fakes"
	}
	return s, nil
}

func runServer(folder string) error {
	s, err := loadSettings(folder)
	if err != nil {
		return err
	}
	reg, err := desk.LoadRegistryDir(s.ChecklistsDir)
	if err != nil {
		return err
	}

	nowFn := func() int64 { return time.Now().UnixMilli() }
	if envNow := strings.TrimSpace(os.Getenv("DESK_NOW_MS")); envNow != "" {
		if s.Mode == "live" {
			return errors.New("DESK_NOW_MS cannot be used in live mode")
		}
		if ms, err := strconv.ParseInt(envNow, 10, 64); err == nil && ms > 0 {
			nowFn = func() int64 { return ms }
		}
	}

	d, err := desk.Open(desk.Options{
		DataDir:  s.DataDir,
		Registry: reg,
		Config: desk.Config{
			Name:                 s.Name,
			Town:                 s.Town,
			State:                s.State,
			Timezone:             s.Timezone,
			DailyModelCapPerUser: s.Limits.DailyModelCapPerUser,
			Mode:                 s.Mode,
		},
		Now: nowFn,
	})
	if err != nil {
		return err
	}
	defer d.Close()

	ln, err := net.Listen("tcp", fmt.Sprintf("%s:%d", s.Host, s.Port))
	if err != nil {
		return fmt.Errorf("listening on %s:%d: %w", s.Host, s.Port, err)
	}
	srv := &http.Server{
		Handler:           desk.NewHandler(d),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
	}

	fmt.Printf("Geometer · Letter & Checklist Desk (Go) · %s · %d verified checklists\n", s.Name, len(reg.List()))
	fmt.Printf("Listening on http://%s · data in %s\n", ln.Addr().String(), s.DataDir)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-sig:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		return nil
	case err := <-errCh:
		return err
	}
}

type memResponseWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func (m *memResponseWriter) Header() http.Header         { return m.header }
func (m *memResponseWriter) WriteHeader(code int)        { m.status = code }
func (m *memResponseWriter) Write(p []byte) (int, error) { return m.buf.Write(p) }

// runStdio serves the exact same HTTP handler over newline-delimited JSON on stdin/stdout
// so contract tests and hand-checks can drive the compiled Go binary without binding a TCP port.
func runStdio(folder string) error {
	s, err := loadSettings(folder)
	if err != nil {
		return err
	}
	reg, err := desk.LoadRegistryDir(s.ChecklistsDir)
	if err != nil {
		return err
	}
	nowFn := func() int64 { return time.Now().UnixMilli() }
	if envNow := strings.TrimSpace(os.Getenv("DESK_NOW_MS")); envNow != "" {
		if s.Mode == "live" {
			return errors.New("DESK_NOW_MS cannot be used in live mode")
		}
		if ms, err := strconv.ParseInt(envNow, 10, 64); err == nil && ms > 0 {
			nowFn = func() int64 { return ms }
		}
	}
	d, err := desk.Open(desk.Options{
		DataDir:  s.DataDir,
		Registry: reg,
		Config: desk.Config{
			Name:                 s.Name,
			Town:                 s.Town,
			State:                s.State,
			Timezone:             s.Timezone,
			DailyModelCapPerUser: s.Limits.DailyModelCapPerUser,
			Mode:                 s.Mode,
		},
		Now: nowFn,
	})
	if err != nil {
		return err
	}
	defer d.Close()

	handler := desk.NewHandler(d)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body,omitempty"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(map[string]any{"status": 400, "body": map[string]any{"error": err.Error()}})
			continue
		}
		if req.Method == "" {
			req.Method = http.MethodGet
		}
		var bodyReader *bytes.Reader
		if len(req.Body) > 0 && string(req.Body) != "null" {
			bodyReader = bytes.NewReader(req.Body)
		} else {
			bodyReader = bytes.NewReader(nil)
		}
		httpReq, err := http.NewRequest(req.Method, "http://desk.local"+req.Path, bodyReader)
		if err != nil {
			_ = enc.Encode(map[string]any{"status": 400, "body": map[string]any{"error": err.Error()}})
			continue
		}
		httpReq.Header.Set("Content-Type", "application/json")
		w := &memResponseWriter{header: make(http.Header), status: http.StatusOK}
		handler.ServeHTTP(w, httpReq)
		var decoded any
		if err := json.Unmarshal(w.buf.Bytes(), &decoded); err != nil {
			decoded = w.buf.String()
		}
		_ = enc.Encode(map[string]any{"status": w.status, "body": decoded})
	}
	return scanner.Err()
}

func runHandCheck(checklistsDir string) int {
	var reg *desk.Registry
	var err error
	if checklistsDir != "" {
		reg, err = desk.LoadRegistryDir(checklistsDir)
	} else {
		reg, err = defaultSampleRegistry()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hand-check setup failed: "+err.Error())
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "desk-hand-check-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "temp dir failed: "+err.Error())
		return 2
	}
	defer os.RemoveAll(tmpDir)

	nowMs := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC).UnixMilli()
	d, err := desk.Open(desk.Options{
		DataDir:  filepath.Join(tmpDir, "data"),
		Registry: reg,
		Config: desk.Config{
			Name:                 "Jan Suvidha Desk (hand-check)",
			Timezone:             "Asia/Kolkata",
			DailyModelCapPerUser: 2,
			Mode:                 "fakes",
		},
		Now: func() int64 { return nowMs },
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "desk open failed: "+err.Error())
		return 2
	}
	defer d.Close()

	type check struct {
		num   int
		title string
		fn    func() error
	}

	firstID := reg.IDs()[0]
	var sessionForLetter string

	checks := []check{
		{
			num:   1,
			title: "Unknown scheme refuses cleanly instead of hallucinating rules",
			fn: func() error {
				_, err := d.StartSession(desk.StartSessionRequest{UserID: "u1", Scheme: "free-tractor-cash-2099"})
				if !errors.Is(err, desk.ErrUnknownScheme) {
					return fmt.Errorf("expected ErrUnknownScheme, got %v", err)
				}
				return nil
			},
		},
		{
			num:   2,
			title: "Checklist cites last_verified_date and official source_url",
			fn: func() error {
				rep, err := d.StartSession(desk.StartSessionRequest{UserID: "u2", Scheme: firstID, Language: "hi"})
				if err != nil {
					return err
				}
				if rep.LastVerifiedDate == "" || rep.SourceURL == "" {
					return errors.New("missing last_verified_date or source_url")
				}
				sessionForLetter = rep.SessionID
				return nil
			},
		},
		{
			num:   3,
			title: "Missing document clearly flagged before draft and before travel",
			fn: func() error {
				draft, err := d.RenderLetter(desk.LetterRequest{
					SessionID: sessionForLetter,
					Fields:    map[string]string{"applicant_name": "Smt. Meera Devi", "account_number": "SBIN-00048291-009"},
				})
				if !errors.Is(err, desk.ErrMissingMandatoryDocs) {
					return fmt.Errorf("expected ErrMissingMandatoryDocs, got %v", err)
				}
				if draft == nil || len(draft.MissingMandatoryDocs) == 0 {
					return errors.New("missing mandatory docs not reported")
				}
				return nil
			},
		},
		{
			num:   4,
			title: "Formal letter preserves exact names/account refs verbatim with disclaimer",
			fn: func() error {
				cl, _ := reg.Get(firstID)
				var allDocs []string
				for _, doc := range cl.RequiredDocs {
					allDocs = append(allDocs, doc.ID)
				}
				if _, err := d.UpdateDocs(sessionForLetter, allDocs, nil); err != nil {
					return err
				}
				exactName := "Smt. Meera Devi (W/o Late R. K. Verma)"
				exactAcc := "SBIN-00048291-009/KYC"
				draft, err := d.RenderLetter(desk.LetterRequest{
					SessionID: sessionForLetter,
					Language:  "hi",
					Fields: map[string]string{
						"applicant_name": exactName,
						"account_number": exactAcc,
						"branch_name":    "Sitapur Main Branch",
						"phone":          "+91-9811100022",
					},
				})
				if err != nil {
					return err
				}
				if !strings.Contains(draft.TextEN, exactName) || !strings.Contains(draft.TextEN, exactAcc) {
					return errors.New("exact name or account reference altered in English letter")
				}
				if !strings.Contains(draft.TextEN, desk.DisclaimerEN) || !strings.Contains(draft.HTMLPrintable, desk.DisclaimerEN) {
					return errors.New("missing mandatory disclaimer")
				}
				if draft.AutoSubmitted {
					return errors.New("auto_submitted must always be false")
				}
				return nil
			},
		},
		{
			num:   5,
			title: "Token reminder fires once on due date and drafts polite escalation",
			fn: func() error {
				tok, err := d.RegisterToken(desk.RegisterTokenRequest{
					UserID:        "u5",
					ChecklistID:   firstID,
					ApplicantName: "Ramesh Kumar",
					TokenNumber:   "ACK/2026/00419",
					SubmittedDate: "2026-12-09",
					DueDate:       "2026-12-16",
				})
				if err != nil {
					return err
				}
				// Before due date: 0 dispatches
				early, err := d.ProcessDueReminders(time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC).UnixMilli())
				if err != nil || len(early) != 0 {
					return fmt.Errorf("expected 0 early dispatches, got %d (err=%v)", len(early), err)
				}
				// On due date: 1 dispatch
				dueMs := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC).UnixMilli()
				first, err := d.ProcessDueReminders(dueMs)
				if err != nil || len(first) != 1 || first[0].Reminder.TokenNumber != tok.TokenNumber {
					return fmt.Errorf("expected 1 due dispatch, got %d (err=%v)", len(first), err)
				}
				if !strings.Contains(first[0].EscalationTextEN, tok.TokenNumber) {
					return errors.New("escalation draft missing verbatim token number")
				}
				// Second tick: 0 dispatches (at-most-once)
				second, err := d.ProcessDueReminders(dueMs + 3600_000)
				if err != nil || len(second) != 0 {
					return fmt.Errorf("expected 0 duplicate dispatches, got %d (err=%v)", len(second), err)
				}
				return nil
			},
		},
		{
			num:   6,
			title: "Uploaded photo deleted from disk and SQLite immediately after extraction",
			fn: func() error {
				photoFile := filepath.Join(tmpDir, "temp-aadhaar-scan.jpg")
				if err := os.WriteFile(photoFile, []byte("SENSITIVE-PII-IMAGE-BYTES"), 0o600); err != nil {
					return err
				}
				cl, _ := reg.Get(firstID)
				res, err := d.ProcessDocumentPhoto(desk.PhotoExtractionRequest{
					SessionID:      sessionForLetter,
					UserID:         "u2",
					FilePath:       photoFile,
					PhotoBytes:     []byte("SENSITIVE-PII-IMAGE-BYTES"),
					DetectedDocIDs: []string{cl.RequiredDocs[0].ID},
				})
				if err != nil {
					return err
				}
				if !res.WipedFromDisk || !res.WipedFromSQLite || res.RemainingPhotoCount != 0 {
					return fmt.Errorf("photo wipe incomplete: %+v", res)
				}
				if _, statErr := os.Stat(photoFile); !errors.Is(statErr, os.ErrNotExist) {
					return errors.New("uploaded photo file still exists on disk")
				}
				return nil
			},
		},
		{
			num:   7,
			title: "Budget cap falls back cleanly to deterministic button menu",
			fn: func() error {
				// Daily cap is 2: 1st and 2nd use normal mode, 3rd falls back to button_menu
				for i := 0; i < 2; i++ {
					resp, err := d.HandleMessage(desk.MessageRequest{UserID: "u7", Text: firstID, Language: "en"})
					if err != nil || resp.Mode != "normal" {
						return fmt.Errorf("call %d expected normal mode, got %+v (err=%v)", i+1, resp, err)
					}
				}
				capped, err := d.HandleMessage(desk.MessageRequest{UserID: "u7", Text: firstID, Language: "en"})
				if err != nil || capped.Mode != "button_menu" || len(capped.Buttons) == 0 {
					return fmt.Errorf("3rd call expected button_menu with buttons, got %+v (err=%v)", capped, err)
				}
				return nil
			},
		},
		{
			num:   8,
			title: "STOP deletes active reminders and halts future dispatches",
			fn: func() error {
				if _, err := d.RegisterToken(desk.RegisterTokenRequest{
					UserID:        "u8",
					ChecklistID:   firstID,
					ApplicantName: "Anita Sharma",
					TokenNumber:   "TOK-STOP-99",
					DueDate:       "2026-12-20",
				}); err != nil {
					return err
				}
				stopResp, err := d.HandleMessage(desk.MessageRequest{UserID: "u8", Text: "STOP"})
				if err != nil || stopResp.Kind != "stop" || stopResp.Stop == nil || stopResp.Stop.DeletedReminders != 1 {
					return fmt.Errorf("expected STOP to delete 1 reminder, got %+v (err=%v)", stopResp, err)
				}
				dueMs := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC).UnixMilli()
				afterStop, err := d.ProcessDueReminders(dueMs)
				if err != nil || len(afterStop) != 0 {
					return fmt.Errorf("expected 0 dispatches after STOP, got %d (err=%v)", len(afterStop), err)
				}
				return nil
			},
		},
	}

	held := 0
	failed := 0
	fmt.Println("Official Letter & Document Checklist Desk (Go) — hand-check")
	fmt.Println("")
	for _, c := range checks {
		if err := c.fn(); err != nil {
			failed++
			fmt.Printf("  ✗ #%d  %s\n        %v\n", c.num, c.title, err)
		} else {
			held++
			fmt.Printf("  ✓ #%d  %s\n", c.num, c.title)
		}
	}
	fmt.Println("")
	fmt.Printf("Held %d of %d. %d failed.\n", held, len(checks), failed)
	if failed > 0 {
		return 1
	}
	return 0
}

func defaultSampleRegistry() (*desk.Registry, error) {
	return desk.NewRegistry([]*desk.Checklist{
		{
			ID:               "bank-kyc-unblock",
			Version:          "1.0.0",
			Title:            "Bank KYC Update & Account Unblock",
			State:            "All India (RBI Regulated)",
			Office:           "Home Bank Branch — Branch Manager",
			SourceURL:        "https://www.rbi.org.in/commonman/English/Scripts/Notification.aspx?Id=2607",
			LastVerifiedDate: "2026-12-01",
			Keywords:         []string{"bank kyc", "kyc unblock", "account freeze", "account unblock"},
			RequiredDocs: []desk.RequiredDoc{
				{ID: "aadhaar", Name: "Aadhaar Card (self-attested copy + original)", Mandatory: true},
				{ID: "pan", Name: "PAN Card or Form 60", Mandatory: true},
				{ID: "passbook", Name: "Bank Passbook front page copy", Mandatory: true},
			},
			LetterTemplate: desk.LetterTemplate{
				Subject: map[string]string{
					"en": "Request for Re-KYC Update and Unblocking of Account {{account_number}}",
					"hi": "खाता संख्या {{account_number}} के पुनः केवाईसी (Re-KYC) और खाता अनब्लॉक करने हेतु आवेदन",
				},
				Salutation: map[string]string{
					"en": "Respected Branch Manager,",
					"hi": "आदरणीय शाखा प्रबंधक महोदय/महोदया,",
				},
				Body: map[string]string{
					"en": "I, {{applicant_name}}, hold savings account number {{account_number}} at {{branch_name}}. My account has been restricted pending periodic KYC update. I am enclosing the following self-attested documents for Re-KYC verification:\n{{enclosed_docs}}\n\nKindly update my KYC details and restore normal transactions on my account. Contact phone: {{phone}}.",
					"hi": "मैं, {{applicant_name}}, आपकी शाखा {{branch_name}} में बचत खाता संख्या {{account_number}} का/की धारक हूँ। केवाईसी अद्यतन लंबित होने के कारण मेरा खाता प्रतिबंधित है। मैं पुनः केवाईसी सत्यापन हेतु निम्नलिखित स्व-सत्यापित दस्तावेज़ संलग्न कर रहा/रही हूँ:\n{{enclosed_docs}}\n\nकृपया मेरा केवाईसी अद्यतन कर खाते का संचालन पुनः प्रारंभ करने की कृपा करें। संपर्क नंबर: {{phone}}।",
				},
				Closing: map[string]string{
					"en": "Yours faithfully,",
					"hi": "भवदीय/भवदीया,",
				},
			},
		},
	})
}
