// refund-desk runs the Policy-and-refund desk (W1.2): a deterministic,
// versioned-policy refund & store-credit server with SQLite crash-safe ledger,
// exact call-bound reviewer approvals, lost-acknowledgement reconciliation holds,
// and exportable verifiable JSON/HTML dossiers.
//
//	refund-desk --client <folder> [--listen 127.0.0.1:8790] [--billing-url http://127.0.0.1:4010]
//	refund-desk health <url>
//	refund-desk hand-check [--settings <file>] [--json]
//	refund-desk replay --settings <file> --payouts <past.csv> [--csv <out.csv>] [--html <out.html>] [--json]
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
	"strings"
	"syscall"
	"time"

	"github.com/GeometerLabs/agents/go/internal/health"
	"github.com/GeometerLabs/agents/go/internal/refunddesk"
)

func main() {
	args := os.Args[1:]
	if len(args) == 0 || hasHelp(args) {
		printUsage()
		return
	}
	if args[0] == "health" {
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "Usage: refund-desk health <url>")
			os.Exit(2)
		}
		os.Exit(health.Check(args[1], func(line string) { fmt.Fprintln(os.Stderr, line) }))
	}
	if args[0] == "hand-check" {
		os.Exit(runHandCheckCLI(args[1:]))
	}
	if args[0] == "replay" {
		os.Exit(runReplayCLI(args[1:]))
	}
	if err := runServerCLI(args); err != nil {
		fmt.Fprintln(os.Stderr, "refund-desk:", err.Error())
		os.Exit(1)
	}
}

func hasHelp(args []string) bool {
	for _, a := range args {
		if a == "--help" || a == "-h" {
			return true
		}
	}
	return false
}

func printUsage() {
	fmt.Println(`Usage:
  refund-desk --client <folder> [--listen 127.0.0.1:8790] [--billing-url <url>]
  refund-desk health <url>
  refund-desk hand-check [--settings <file>] [--json]
  refund-desk replay --settings <file> --payouts <past.csv> [--csv <out.csv>] [--html <out.html>] [--json]
      Read-only: runs last month's refunds and credits through your rules and
      counts what they would have stopped or held. Moves no money.

Environment variables (when running --client):
  LISTEN_ADDR         HTTP listen address (default 127.0.0.1:8790)
  BILLING_API_URL     Upstream billing / Guard base URL
  BILLING_API_TOKEN   Optional Bearer token sent to billing API / Guard`)
}

func runHandCheckCLI(args []string) int {
	var settingsPath string
	var asJSON bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--settings":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "--settings requires a file path")
				return 2
			}
			settingsPath = args[i+1]
			i++
		default:
			fmt.Fprintf(os.Stderr, "unknown option for hand-check: %s\n", args[i])
			return 2
		}
	}

	var cfg *refunddesk.SettingsFile
	if settingsPath != "" {
		loaded, err := refunddesk.LoadSettingsFile(settingsPath)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 2
		}
		cfg = &loaded
	}

	tmpDir, err := os.MkdirTemp("", "refund-desk-handcheck-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	defer os.RemoveAll(tmpDir)

	report, err := refunddesk.RunBuiltinHandCheck(tmpDir, cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	if asJSON {
		raw, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(raw))
	} else {
		fmt.Printf("Held %d of %d. %d failed.\n", report.Held, report.Total, report.Failed)
		for _, item := range report.Items {
			mark := "✓"
			if !item.Held {
				mark = "✗"
			}
			fmt.Printf("  %s #%2d  %s\n", mark, item.Number, item.Title)
			if item.Error != "" {
				fmt.Printf("        error: %s\n", item.Error)
			}
		}
	}
	if report.Failed > 0 {
		return 1
	}
	return 0
}

// runReplayCLI prints the read-only replay of past payouts. It exits 2 for a
// bad settings or CSV file (with every line error listed) and 0 otherwise:
// findings are the report, not a failure.
func runReplayCLI(args []string) int {
	var settingsPath, payoutsPath, csvOut, htmlOut string
	var asJSON bool
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
			asJSON = true
		case "--settings", "--payouts", "--csv", "--html":
			if i+1 >= len(args) {
				fmt.Fprintf(os.Stderr, "%s requires a file path\n", args[i])
				return 2
			}
			switch args[i] {
			case "--settings":
				settingsPath = args[i+1]
			case "--payouts":
				payoutsPath = args[i+1]
			case "--html":
				htmlOut = args[i+1]
			default:
				csvOut = args[i+1]
			}
			i++
		default:
			fmt.Fprintf(os.Stderr, "unknown option for replay: %s\n", args[i])
			return 2
		}
	}
	if settingsPath == "" || payoutsPath == "" {
		fmt.Fprintln(os.Stderr, "Usage: refund-desk replay --settings <file> --payouts <past.csv> [--csv <out.csv>] [--html <out.html>] [--json]")
		return 2
	}
	settings, err := refunddesk.LoadSettingsFile(settingsPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 2
	}
	f, err := os.Open(payoutsPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 2
	}
	rows, err := refunddesk.ParseReplayCSV(f, settings.Currency)
	f.Close()
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 2
	}

	tmpDir, err := os.MkdirTemp("", "refund-desk-replay-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	defer os.RemoveAll(tmpDir)
	report, err := refunddesk.RunReplay(tmpDir, settings, rows)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	if csvOut != "" {
		if err := os.WriteFile(csvOut, []byte(refunddesk.ReplayCSV(report)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
	}
	if htmlOut != "" {
		if err := os.WriteFile(htmlOut, []byte(refunddesk.ReplayHTML(report)), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
	}
	if asJSON {
		raw, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(raw))
	} else {
		fmt.Print(refunddesk.ReplayText(report))
		if htmlOut != "" {
			fmt.Printf("Printable report: %s\n", htmlOut)
		}
		if csvOut != "" {
			fmt.Printf("One line per payout: %s\n", csvOut)
		}
	}
	return 0
}

func runServerCLI(args []string) error {
	var clientDir, listenAddr, billingURL, billingToken string
	var liveOverride *bool

	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--client":
			if i+1 >= len(args) {
				return errors.New("--client requires a folder path")
			}
			clientDir = args[i+1]
			i++
		case "--listen":
			if i+1 >= len(args) {
				return errors.New("--listen requires an address")
			}
			listenAddr = args[i+1]
			i++
		case "--billing-url":
			if i+1 >= len(args) {
				return errors.New("--billing-url requires a URL")
			}
			billingURL = args[i+1]
			i++
		case "--live":
			v := true
			liveOverride = &v
		case "--pilot":
			v := false
			liveOverride = &v
		default:
			return fmt.Errorf("unknown argument %q", args[i])
		}
	}
	if clientDir == "" || strings.HasPrefix(clientDir, "--") {
		return errors.New("say which client to run: --client <folder>")
	}
	if listenAddr == "" {
		listenAddr = os.Getenv("LISTEN_ADDR")
	}
	if listenAddr == "" {
		if port := os.Getenv("PORT"); port != "" {
			listenAddr = "127.0.0.1:" + port
		} else {
			listenAddr = "127.0.0.1:8790"
		}
	}
	if billingURL == "" {
		billingURL = os.Getenv("BILLING_API_URL")
	}
	billingToken = os.Getenv("BILLING_API_TOKEN")

	settingsPath := filepath.Join(clientDir, "settings.json")
	cfg, err := refunddesk.LoadSettingsFile(settingsPath)
	if err != nil {
		return err
	}
	if liveOverride != nil {
		cfg.LiveMoneyMovement = *liveOverride
	}

	dataDir := filepath.Join(clientDir, "data")
	ledger, err := refunddesk.OpenLedger(dataDir)
	if err != nil {
		return err
	}
	defer ledger.Close()

	var billing refunddesk.BillingLookup
	var executor refunddesk.PayoutExecutor
	if billingURL != "" {
		httpClient := refunddesk.NewHTTPBillingClient(billingURL, billingToken, 5*time.Second)
		billing = httpClient
		executor = httpClient
	}

	desk := refunddesk.NewDesk(refunddesk.DeskConfig{
		CompanyName:        cfg.CompanyName,
		LiveMoneyMovement:  cfg.LiveMoneyMovement,
		ApprovalTTLSeconds: cfg.ApprovalTTLSeconds,
		AllowedReviewers:   cfg.AllowedReviewers,
	}, ledger, billing, executor)

	for _, p := range cfg.Policies {
		if _, err := desk.Policies.UpsertPolicy(p); err != nil {
			return fmt.Errorf("load policy %s@%s: %w", p.PolicyID, p.Version, err)
		}
	}

	srv := &http.Server{
		Addr:              listenAddr,
		Handler:           refunddesk.NewHandler(desk),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}

	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return fmt.Errorf("listen %s: %w", listenAddr, err)
	}
	fmt.Printf("refund-desk listening on http://%s (company=%q, liveMoneyMovement=%t, policies=%d)\n",
		ln.Addr().String(), cfg.CompanyName, cfg.LiveMoneyMovement, len(cfg.Policies))

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sigCh:
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(ctx)
	case err := <-errCh:
		return err
	}
}
