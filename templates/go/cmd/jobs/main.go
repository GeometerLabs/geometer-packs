// jobs runs ONE Repair & alteration job card shop (W2.1: T09 + boutique preset).
//
//	jobs --client <folder>
//	jobs health <url>
//	jobs hand-check [--settings <repair.json>] [--alteration <alteration.json>] [--details]
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/GeometerLabs/agents/go/internal/health"
	"github.com/GeometerLabs/agents/go/internal/jobs"
)

const jobsVersion = "0.1.0"

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		printUsage()
		os.Exit(2)
	}
	switch args[0] {
	case "--help", "-h", "help":
		printUsage()
		return
	case "health":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "Usage: jobs health <url>")
			os.Exit(2)
		}
		os.Exit(health.Check(args[1], func(line string) { fmt.Fprintln(os.Stderr, line) }))
	case "get":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "Usage: jobs get <url>")
			os.Exit(2)
		}
		os.Exit(health.Get(args[1], os.Stdout, func(line string) { fmt.Fprintln(os.Stderr, line) }))
	case "hand-check":
		os.Exit(runCLIHandCheck(args[1:]))
	case "--client":
		if len(args) < 2 || len(args) > 3 || strings.HasPrefix(args[1], "--") {
			fmt.Fprintln(os.Stderr, "Say which client folder to run: jobs --client <folder> [--stdio]")
			os.Exit(2)
		}
		stdioMode := len(args) == 3 && args[2] == "--stdio"
		if len(args) == 3 && !stdioMode {
			fmt.Fprintln(os.Stderr, "Unknown flag: "+args[2])
			os.Exit(2)
		}
		if err := runServer(args[1], stdioMode); err != nil {
			fmt.Fprintln(os.Stderr, "The jobs agent could not start: "+err.Error())
			os.Exit(1)
		}
	default:
		fmt.Fprintln(os.Stderr, "Unknown command: "+args[0])
		printUsage()
		os.Exit(2)
	}
}

func printUsage() {
	fmt.Println(`Usage:
  jobs --client <folder>                                   Run one Repair or Alteration shop HTTP server
  jobs health <url>                                        Check /readyz or /healthz (exit 0 on 200)
  jobs hand-check [--settings <file>] [--alteration <file>] [--details]   Run all 12 hand-check situations`)
}

type runtimeConfig struct {
	Mode        string  `json:"mode"`
	Host        string  `json:"host"`
	Port        int     `json:"port"`
	DataDir     string  `json:"dataDir"`
	TickSeconds float64 `json:"tickSeconds"`
}

func loadRuntimeConfig(folder string) runtimeConfig {
	cfg := runtimeConfig{
		Mode:        "fakes",
		Host:        "127.0.0.1",
		Port:        8785,
		DataDir:     filepath.Join(folder, "data"),
		TickSeconds: 30,
	}
	if raw, err := os.ReadFile(filepath.Join(folder, "runtime.json")); err == nil {
		var parsed runtimeConfig
		if json.Unmarshal(raw, &parsed) == nil {
			if parsed.Mode != "" {
				cfg.Mode = parsed.Mode
			}
			if parsed.Host != "" {
				cfg.Host = parsed.Host
			}
			if parsed.Port > 0 {
				cfg.Port = parsed.Port
			}
			if parsed.DataDir != "" {
				if filepath.IsAbs(parsed.DataDir) {
					cfg.DataDir = parsed.DataDir
				} else {
					cfg.DataDir = filepath.Join(folder, parsed.DataDir)
				}
			}
			if parsed.TickSeconds > 0 {
				cfg.TickSeconds = parsed.TickSeconds
			}
		}
	}
	if h := os.Getenv("JOBS_HOST"); h != "" {
		cfg.Host = h
	}
	if p := os.Getenv("JOBS_PORT"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n >= 0 {
			cfg.Port = n
		}
	} else if p := os.Getenv("PORT"); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n >= 0 {
			cfg.Port = n
		}
	}
	return cfg
}

func runServer(folder string, stdioMode bool) error {
	rawSettings, err := os.ReadFile(filepath.Join(folder, "settings.json"))
	if err != nil {
		return fmt.Errorf("could not read %s: %w", filepath.Join(folder, "settings.json"), err)
	}
	settings, problems := jobs.ParseSettings(rawSettings)
	if len(problems) > 0 {
		return fmt.Errorf("settings.json needs fixing:\n- %s", strings.Join(problems, "\n- "))
	}

	rc := loadRuntimeConfig(folder)

	var internalToken string
	if tf := os.Getenv("INTERNAL_TOKEN_FILE"); tf != "" {
		b, err := os.ReadFile(tf)
		if err != nil {
			return fmt.Errorf("could not read INTERNAL_TOKEN_FILE %s: %w", tf, err)
		}
		internalToken = strings.TrimSpace(string(b))
	}

	st, err := jobs.OpenStore(rc.DataDir)
	if err != nil {
		return err
	}
	defer st.Close()

	// Test clock is ONLY allowed outside live mode.
	var clockMs atomic.Int64
	testClock := os.Getenv("TEST_CLOCK") == "1" || os.Getenv("TEST_NOW_MS") != ""
	if testClock && rc.Mode == "live" {
		return fmt.Errorf("refusing to start a live shop with a test clock")
	}
	if v := os.Getenv("TEST_NOW_MS"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid TEST_NOW_MS %q", v)
		}
		clockMs.Store(n)
	}
	nowFn := func() int64 {
		if testClock {
			if cur := clockMs.Load(); cur > 0 {
				return cur
			}
		}
		return time.Now().UnixMilli()
	}

	var transport jobs.Transport = &jobs.MemoryTransport{}
	var guardClient jobs.GuardClient = jobs.LocalGuard{LimitInr: settings.Refund.LimitInr}
	var bridge *stdioBridge
	if stdioMode {
		bridge = newStdioBridge()
		transport = bridge
		guardClient = bridge
	} else {
		if url := os.Getenv("WHATSAPP_WEBHOOK_URL"); url != "" {
			transport = &jobs.WebhookTransport{URL: url}
		}
		if url := os.Getenv("GUARD_URL"); url != "" {
			guardClient = &jobs.HTTPGuard{BaseURL: url}
		}
	}

	agent := jobs.NewAgent(settings, st, transport, guardClient, nowFn)

	// Fakes-only crash-simulation hook: exits right after SQLite commit and BEFORE WhatsApp send.
	if rc.Mode != "live" && os.Getenv("CRASH_AFTER_READY_COMMIT") == "1" {
		agent.OnBeforeOutboundFlush = func(jobID string, target jobs.JobStatus) {
			if target == jobs.StatusReadyForPickup {
				fmt.Fprintf(os.Stderr, "SIMULATED CRASH after committing %s for %s (before WhatsApp send)\n", target, jobID)
				os.Exit(99)
			}
		}
	}

	// On startup, recover any queued outbound messages from a prior crash before serving traffic.
	if err := agent.FlushPendingOutbound(context.Background()); err != nil {
		fmt.Fprintf(os.Stderr, "Startup recovery flush deferred: %v\n", err)
	}

	srv := newHTTPServer(agent, internalToken, testClock, &clockMs)

	if stdioMode {
		return bridge.serve(srv.routes())
	}

	addr := fmt.Sprintf("%s:%d", rc.Host, rc.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	httpSrv := &http.Server{
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Background ticker
	stopTick := make(chan struct{})
	if rc.TickSeconds > 0 && !testClock {
		go func() {
			t := time.NewTicker(time.Duration(rc.TickSeconds * float64(time.Second)))
			defer t.Stop()
			for {
				select {
				case <-t.C:
					_, _ = agent.Tick(context.Background())
				case <-stopTick:
					return
				}
			}
		}()
	}

	go func() {
		if err := httpSrv.Serve(ln); err != nil && err != http.ErrServerClosed {
			fmt.Fprintln(os.Stderr, "HTTP server error: "+err.Error())
		}
	}()

	fmt.Printf("Geometer · Jobs agent (Go %s) · %s (%s mode) · %s\n", jobsVersion, settings.Name, settings.Mode, filepath.Base(folder))
	fmt.Printf("Listening on http://%s · data in %s\n", ln.Addr().String(), rc.DataDir)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig

	close(stopTick)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	return nil
}
