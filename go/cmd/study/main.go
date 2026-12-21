// study runs ONE Study Explainer (W3.3) or Everyday English Practice (W3.4) service.
//
//	study --client <folder>                          run HTTP server for <folder>/settings.json + <folder>/data/agent.db
//	study health <url>                               one GET of <url> (exit 0 on 200, else 1)
//	study hand-check --mode <explainer|english>      run built-in hand-check situations against SQLite
//
// Environment variables for --client <folder>:
//   - LISTEN_ADDR (default 127.0.0.1:8780) or PORT
//   - INTERNAL_TOKEN_FILE (optional bearer token file for /api/* routes; /healthz and /readyz stay open)
//   - TEST_CLOCK_MS (optional fixed epoch milliseconds for deterministic testing)
//   - WIKIMEDIA_BASE_URL (optional override for stand-in Wikimedia REST server)
package main

import (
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

	"github.com/GeometerLabs/agents/go/internal/health"
	"github.com/GeometerLabs/agents/go/internal/study"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		usage()
		os.Exit(2)
	}
	for _, a := range args {
		if a == "--help" || a == "-h" {
			usage()
			return
		}
	}

	if len(args) == 2 && args[0] == "health" {
		os.Exit(health.Check(args[1], func(line string) { fmt.Fprintln(os.Stderr, line) }))
	}

	if args[0] == "hand-check" {
		os.Exit(runHandCheckCLI(args[1:]))
	}

	if len(args) == 2 && args[0] == "--client" && !strings.HasPrefix(args[1], "--") {
		if err := serveClient(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "study server error: "+err.Error())
			os.Exit(1)
		}
		return
	}

	fmt.Fprintln(os.Stderr, "Say which command to run: --client <folder>, health <url>, or hand-check --mode <explainer|english>")
	os.Exit(2)
}

func usage() {
	fmt.Println(`Usage:
  study --client <folder>
  study health <url>
  study hand-check --mode <explainer|english> [--sources <dir>] [--packs <dir>]`)
}

func runHandCheckCLI(args []string) int {
	mode := study.ModeExplainer
	sourcesDir := ""
	packsDir := ""
	asJSON := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--mode":
			if i+1 < len(args) {
				mode = args[i+1]
				i++
			}
		case "--sources":
			if i+1 < len(args) {
				sourcesDir = args[i+1]
				i++
			}
		case "--packs":
			if i+1 < len(args) {
				packsDir = args[i+1]
				i++
			}
		case "--json":
			asJSON = true
		}
	}
	var (
		report study.HandCheckReport
		err    error
	)
	switch mode {
	case study.ModeExplainer:
		report, err = study.RunExplainerHandCheck(sourcesDir)
	case study.ModeEnglish:
		report, err = study.RunEnglishHandCheck(packsDir)
	default:
		fmt.Fprintf(os.Stderr, "unknown hand-check mode %q (use explainer or english)\n", mode)
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "hand-check error: "+err.Error())
		return 1
	}
	if asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else {
		fmt.Print(report.FormatPlain())
	}
	if report.Failed > 0 {
		return 1
	}
	return 0
}

func serveClient(folder string) error {
	settingsPath := filepath.Join(folder, "settings.json")
	settings, err := study.LoadSettings(settingsPath)
	if err != nil {
		return err
	}
	if override := strings.TrimSpace(os.Getenv("WIKIMEDIA_BASE_URL")); override != "" {
		settings.WikimediaBaseURL = override
	}

	var nowFn func() int64
	if clockEnv := strings.TrimSpace(os.Getenv("TEST_CLOCK_MS")); clockEnv != "" {
		ms, err := strconv.ParseInt(clockEnv, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid TEST_CLOCK_MS %q: %w", clockEnv, err)
		}
		nowFn = func() int64 { return ms }
	}

	dbPath := filepath.Join(folder, "data", "agent.db")
	store, err := study.OpenStore(dbPath, nowFn)
	if err != nil {
		return err
	}
	defer store.Close()

	var sources *study.SourceLoader
	var packs *study.PackLoader
	if settings.Mode == study.ModeExplainer {
		sources, err = study.NewSourceLoader(settings, nil)
		if err != nil {
			return err
		}
	} else {
		packs, err = study.NewPackLoader(settings.PacksDir)
		if err != nil {
			return err
		}
	}

	svc, err := study.NewService(settings, store, sources, packs)
	if err != nil {
		return err
	}

	token := ""
	if tokenFile := strings.TrimSpace(os.Getenv("INTERNAL_TOKEN_FILE")); tokenFile != "" {
		raw, err := os.ReadFile(tokenFile)
		if err != nil {
			return fmt.Errorf("read INTERNAL_TOKEN_FILE: %w", err)
		}
		token = strings.TrimSpace(string(raw))
	}

	addr := strings.TrimSpace(os.Getenv("LISTEN_ADDR"))
	if addr == "" {
		port := strings.TrimSpace(os.Getenv("PORT"))
		if port == "" {
			port = "8780"
		}
		addr = "127.0.0.1:" + port
	}

	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", addr, err)
	}

	srv := &http.Server{
		Handler:           study.NewHandler(svc, token),
		ReadHeaderTimeout: 5 * time.Second,
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	errCh := make(chan error, 1)

	go func() {
		fmt.Fprintf(os.Stdout, "study (%s) listening on http://%s\n", settings.Mode, ln.Addr().String())
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		return err
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	}
}
