package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"

	"github.com/GeometerLabs/agents/go/internal/jobs"
)

// stdioBridge lets hand-check.ts drive the exact compiled go/bin/jobs HTTP routes,
// SQLite store, Guard checks, WhatsApp stand-in, and real crash/restart over stdin/stdout pipes
// without requiring TCP loopback sockets.
type stdioBridge struct {
	reader *bufio.Reader
	writer *bufio.Writer
	mu     sync.Mutex
}

func newStdioBridge() *stdioBridge {
	return &stdioBridge{
		reader: bufio.NewReaderSize(os.Stdin, 1024*1024),
		writer: bufio.NewWriter(os.Stdout),
	}
}

func (b *stdioBridge) writeLine(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := b.writer.Write(raw); err != nil {
		return err
	}
	if err := b.writer.WriteByte('\n'); err != nil {
		return err
	}
	return b.writer.Flush()
}

func (b *stdioBridge) readLine() ([]byte, error) {
	line, err := b.reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, err
	}
	return bytes.TrimSpace(line), nil
}

// Send implements jobs.Transport over the stdio pipe to the parent stand-in WhatsApp.
func (b *stdioBridge) Send(_ context.Context, msg jobs.OutboundMessage) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.writeLine(map[string]any{"type": "whatsapp", "msg": msg}); err != nil {
		return err
	}
	line, err := b.readLine()
	if err != nil {
		return err
	}
	var ack struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(line, &ack); err != nil {
		return err
	}
	if !ack.OK {
		if ack.Error == "" {
			ack.Error = "stand-in whatsapp rejected message"
		}
		return fmt.Errorf("%s", ack.Error)
	}
	return nil
}

// CheckRefund implements jobs.GuardClient over the stdio pipe to the parent stand-in Guard.
func (b *stdioBridge) CheckRefund(_ context.Context, jobID, paymentID string, amountPaise int64, requestedBy string) (jobs.GuardDecision, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.writeLine(map[string]any{
		"type":        "guard",
		"jobId":       jobID,
		"paymentId":   paymentID,
		"amountPaise": amountPaise,
		"requestedBy": requestedBy,
	}); err != nil {
		return jobs.GuardDecision{}, err
	}
	line, err := b.readLine()
	if err != nil {
		return jobs.GuardDecision{}, err
	}
	var dec jobs.GuardDecision
	if err := json.Unmarshal(line, &dec); err != nil {
		return jobs.GuardDecision{}, err
	}
	return dec, nil
}

func (b *stdioBridge) serve(handler http.Handler) error {
	// Signal readiness to parent.
	if err := b.writeLine(map[string]any{"type": "ready", "version": jobsVersion}); err != nil {
		return err
	}
	for {
		line, err := b.readLine()
		if err != nil {
			return nil
		}
		if len(line) == 0 {
			continue
		}
		var req struct {
			Type   string          `json:"type"`
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Path   string          `json:"path"`
			Body   json.RawMessage `json:"body"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			_ = b.writeLine(map[string]any{"type": "http_reply", "id": 0, "status": 400, "body": map[string]any{"error": err.Error()}})
			continue
		}
		if req.Type == "quit" {
			return nil
		}
		var bodyReader *bytes.Reader
		if len(req.Body) > 0 {
			bodyReader = bytes.NewReader(req.Body)
		} else {
			bodyReader = bytes.NewReader(nil)
		}
		httpReq := httptest.NewRequest(req.Method, req.Path, bodyReader)
		httpReq.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httpReq)

		var respBody any
		if err := json.Unmarshal(rec.Body.Bytes(), &respBody); err != nil {
			respBody = rec.Body.String()
		}
		if err := b.writeLine(map[string]any{
			"type":   "http_reply",
			"id":     req.ID,
			"status": rec.Code,
			"body":   respBody,
		}); err != nil {
			return err
		}
	}
}
