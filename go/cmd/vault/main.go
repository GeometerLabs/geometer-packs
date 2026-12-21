// Command vault runs the W3.5 Bill, warranty & renewal vault (T32) HTTP service.
//
//	vault --data <dir> [--settings <file.json>] [--listen 127.0.0.1:8781]
//	vault health <url>
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/GeometerLabs/agents/go/internal/billvault"
	"github.com/GeometerLabs/agents/go/internal/health"
)

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func main() {
	if len(os.Args) == 3 && os.Args[1] == "health" {
		os.Exit(health.Check(os.Args[2], func(line string) { fmt.Fprintln(os.Stderr, line) }))
	}

	fs := flag.NewFlagSet("vault", flag.ExitOnError)
	dataDir := fs.String("data", env("VAULT_DATA_DIR", "./vault-data"), "directory for SQLite vault.db")
	settingsPath := fs.String("settings", env("VAULT_SETTINGS", ""), "optional JSON settings file")
	listen := fs.String("listen", env("VAULT_LISTEN", "127.0.0.1:8781"), "listen host:port")
	stdio := fs.Bool("stdio", false, "serve JSON-lines HTTP requests over stdin/stdout (no TCP socket required)")
	_ = fs.Parse(os.Args[1:])

	settings := billvault.DefaultSettings()
	if *settingsPath != "" {
		raw, err := os.ReadFile(*settingsPath)
		if err != nil {
			log.Fatalf("vault: read settings %s: %v", *settingsPath, err)
		}
		if err := json.Unmarshal(raw, &settings); err != nil {
			log.Fatalf("vault: parse settings %s: %v", *settingsPath, err)
		}
	}

	v, err := billvault.Open(*dataDir, settings)
	if err != nil {
		log.Fatalf("vault: open store: %v", err)
	}
	defer v.Close()

	handler := billvault.NewHandler(v, time.Now)
	if *stdio {
		runStdio(handler)
		return
	}

	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		log.Fatalf("vault: listen %s: %v", *listen, err)
	}

	srv := &http.Server{
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
	}

	fmt.Fprintf(os.Stderr, "vault listening on http://%s (db: %s)\n", ln.Addr().String(), v.File)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatalf("vault: serve: %v", err)
	}
}

func runStdio(h http.Handler) {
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
			Body   json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(map[string]any{"status": 400, "body": map[string]string{"error": "invalid request json"}})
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
		httpReq := httptest.NewRequest(req.Method, req.Path, bodyReader)
		httpReq.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httpReq)

		var parsed json.RawMessage
		if json.Valid(rec.Body.Bytes()) {
			parsed = json.RawMessage(bytes.TrimSpace(rec.Body.Bytes()))
		} else {
			b, _ := json.Marshal(rec.Body.String())
			parsed = json.RawMessage(b)
		}
		_ = enc.Encode(map[string]any{
			"status": rec.Code,
			"body":   parsed,
		})
	}
}
