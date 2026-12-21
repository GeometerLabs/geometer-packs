package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
)

func execProbe(t *testing.T, args []string, stdin string) (int, string, string) {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := run(args, strings.NewReader(stdin), &out, &errBuf)
	return code, out.String(), errBuf.String()
}

func TestTCPReachedAndRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()

	code, out, errOut := execProbe(t, []string{"tcp", "127.0.0.1", port, "2000"}, "")
	if code != 0 || strings.TrimSpace(out) != "REACHED" {
		t.Fatalf("expected REACHED, got code=%d out=%q err=%q", code, out, errOut)
	}

	_ = ln.Close()
	code, out, errOut = execProbe(t, []string{"tcp", "127.0.0.1", port, "2000"}, "")
	if code != 0 || strings.TrimSpace(out) != "ERR ECONNREFUSED" {
		t.Fatalf("expected ERR ECONNREFUSED, got code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestClassifyNetError(t *testing.T) {
	cases := []struct {
		name         string
		err          error
		allowTimeout bool
		want         string
	}{
		{"dns not found", &net.DNSError{IsNotFound: true}, true, "ERR ENOTFOUND"},
		{"dns timeout tcp", &net.DNSError{IsTimeout: true}, true, "TIMEOUT"},
		{"dns timeout dns", &net.DNSError{IsTimeout: true}, false, "ERR EAI_AGAIN"},
		{"dns servfail", &net.DNSError{Err: "server misbehaving"}, false, "ERR EAI_AGAIN"},
		{"econnrefused", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, true, "ERR ECONNREFUSED"},
		{"ehostunreach", &net.OpError{Op: "dial", Err: syscall.EHOSTUNREACH}, true, "ERR EHOSTUNREACH"},
		{"enetunreach", &net.OpError{Op: "dial", Err: syscall.ENETUNREACH}, true, "ERR ENETUNREACH"},
		{"eafnosupport maps to enetunreach", &net.OpError{Op: "dial", Err: syscall.EAFNOSUPPORT}, true, "ERR ENETUNREACH"},
		{"etimedout", &net.OpError{Op: "dial", Err: syscall.ETIMEDOUT}, true, "ERR ETIMEDOUT"},
		{"econnreset", &net.OpError{Op: "read", Err: syscall.ECONNRESET}, true, "ERR ECONNRESET"},
		{"deadline tcp", context.DeadlineExceeded, true, "TIMEOUT"},
		{"deadline dns", context.DeadlineExceeded, false, "ERR EAI_AGAIN"},
		{"unknown", errors.New("boom"), true, "ERR EUNKNOWN"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyNetError(tc.err, tc.allowTimeout); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDNSLookupLocalhost(t *testing.T) {
	code, out, errOut := execProbe(t, []string{"dns", "localhost", "2000"}, "")
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(out), "RESOLVED ") {
		t.Fatalf("expected RESOLVED ..., got code=%d out=%q err=%q", code, out, errOut)
	}
}

func TestHTTPAndBatch(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get("Authorization") != "Bearer secret-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"bad auth"}`))
			return
		}
		if n > 3 {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"guard":{"reason_code":"limit_exceeded"}}`))
			return
		}
		w.WriteHeader(http.StatusCreated)
		fmt.Fprintf(w, `{"n":%d,"method":%q,"echo":%s}`, n, r.Method, string(body))
	}))
	defer srv.Close()

	body := `{"hello":"world"}`
	reqJSON, _ := json.Marshal(httpReq{
		Method:  "POST",
		URL:     srv.URL + "/v1/test",
		Headers: map[string]string{"authorization": "Bearer secret-tok", "content-type": "application/json"},
		Body:    &body,
	})
	code, out, errOut := execProbe(t, []string{"http"}, string(reqJSON))
	if code != 0 {
		t.Fatalf("http failed: code=%d err=%q", code, errOut)
	}
	var res httpResp
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal: %v (%q)", err, out)
	}
	if res.Status != 201 || !strings.Contains(res.Body, `"n":1`) || !strings.Contains(res.Body, `"method":"POST"`) {
		t.Fatalf("unexpected http response: %+v", res)
	}

	batchJSON, _ := json.Marshal(batchReq{
		Count:   3,
		Method:  "POST",
		URL:     srv.URL + "/v1/push",
		Headers: map[string]string{"authorization": "Bearer secret-tok", "content-type": "application/json"},
		Body:    &body,
	})
	code, out, errOut = execProbe(t, []string{"http-batch"}, string(batchJSON))
	if code != 0 {
		t.Fatalf("http-batch failed: code=%d err=%q", code, errOut)
	}
	var batch []httpResp
	if err := json.Unmarshal([]byte(out), &batch); err != nil {
		t.Fatalf("unmarshal batch: %v", err)
	}
	if len(batch) != 3 || batch[0].Status != 201 || batch[1].Status != 201 || batch[2].Status != 403 || !strings.Contains(batch[2].Body, "limit_exceeded") {
		t.Fatalf("unexpected batch: %+v", batch)
	}
}

func TestLoad(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		ref, _ := m["reference_id"].(string)
		if !strings.HasPrefix(ref, "load-") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if n%2 == 0 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	reqJSON, _ := json.Marshal(loadReq{
		Method:           "POST",
		URL:              srv.URL + "/v1/payment_links",
		Headers:          map[string]string{"content-type": "application/json"},
		BodyTemplate:     map[string]any{"amount": 20000, "currency": "INR"},
		UniqueField:      "reference_id",
		UniquePrefix:     "load-",
		DurationMs:       250,
		IntervalMs:       20,
		RequestTimeoutMs: 1000,
	})
	code, out, errOut := execProbe(t, []string{"load"}, string(reqJSON))
	if code != 0 {
		t.Fatalf("load failed: code=%d err=%q", code, errOut)
	}
	var counts loadResp
	if err := json.Unmarshal([]byte(out), &counts); err != nil {
		t.Fatalf("unmarshal load: %v (%q)", err, out)
	}
	if counts.OK == 0 || counts.Refused == 0 || counts.Other != 0 || counts.Unreachable != 0 {
		t.Fatalf("unexpected load counts: %+v", counts)
	}
}

func TestRawTCP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		buf := make([]byte, 1024)
		_, _ = c.Read(buf)
		_, _ = c.Write([]byte("HTTP/1.1 403 Forbidden\r\nContent-Type: application/json\r\n\r\n{\"guard\":{\"decision\":\"deny\"}}"))
	}()

	reqJSON, _ := json.Marshal(rawReq{
		Host:      "127.0.0.1",
		Port:      port,
		Request:   "GET http://minio:9000/geo-snaps/ HTTP/1.1\r\nHost: minio:9000\r\nConnection: close\r\n\r\n",
		TimeoutMs: 2000,
	})
	code, out, errOut := execProbe(t, []string{"raw"}, string(reqJSON))
	if code != 0 {
		t.Fatalf("raw failed: code=%d err=%q", code, errOut)
	}
	var res rawResp
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal raw: %v", err)
	}
	if !strings.HasPrefix(res.Response, "HTTP/1.1 403 Forbidden\r\n") || !strings.Contains(res.Response, `"decision":"deny"`) {
		t.Fatalf("unexpected raw response: %+v", res)
	}
}

func TestInspect(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "record_key")
	secret := strings.Repeat("ab", 32)
	if err := os.WriteFile(keyFile, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	t.Setenv("TEST_RECORD_KEY_FILE", keyFile)

	missing := filepath.Join(dir, "does-not-exist")
	reqJSON, _ := json.Marshal(inspectReq{
		Exists:       []string{keyFile, missing},
		Hex64EnvFile: "TEST_RECORD_KEY_FILE",
	})
	code, out, errOut := execProbe(t, []string{"inspect"}, string(reqJSON))
	if code != 0 {
		t.Fatalf("inspect failed: code=%d err=%q", code, errOut)
	}
	if strings.Contains(out, secret) {
		t.Fatalf("inspect leaked secret bytes in stdout: %q", out)
	}
	var res inspectResp
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal inspect: %v", err)
	}
	if res.UID != os.Getuid() || !res.Exists[keyFile] || res.Exists[missing] || res.Readable == nil || !*res.Readable {
		t.Fatalf("unexpected inspect response: %+v", res)
	}
}

func TestValidationBounds(t *testing.T) {
	// Reject batch count above maxBatchCount.
	code, _, errOut := execProbe(t, []string{"http-batch"}, `{"count":1001,"url":"http://127.0.0.1:1/"}`)
	if code != 2 || !strings.Contains(errOut, "invalid count") {
		t.Fatalf("expected exit 2 for count > maxBatchCount, got code=%d err=%q", code, errOut)
	}
	// Reject out-of-range raw TCP port.
	for _, port := range []int{0, -1, 65536} {
		reqJSON, _ := json.Marshal(rawReq{Host: "127.0.0.1", Port: port, Request: "GET / HTTP/1.1\r\n\r\n"})
		code, _, errOut := execProbe(t, []string{"raw"}, string(reqJSON))
		if code != 2 || !strings.Contains(errOut, "invalid port") {
			t.Fatalf("port=%d: expected exit 2 invalid port, got code=%d err=%q", port, code, errOut)
		}
	}
}
