// proof-probe is a test-only, zero-dependency static binary mounted read-only into shop runtime containers by bundle/test/proof/run.ts (D103).
// The production Go shop runtime image (geo-go) is FROM scratch and carries no shell, curl, or node. Mounting this binary only from compose.test.yaml
// lets the Docker proof run its in-container network, HTTP, DNS, raw-TCP, load, and filesystem probes inside the exact runtime container namespace
// without adding any debug tool to the production image.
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
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	defaultTCPTimeoutMs  = 3000
	defaultDNSTimeoutMs  = 5000
	defaultHTTPTimeoutMs = 30000
	defaultRawTimeoutMs  = 8000
	maxStdinBytes        = 4 << 20  // 4 MiB cap on JSON request payloads read from stdin
	maxHTTPBodyBytes     = 1 << 20  // 1 MiB cap on HTTP response bodies
	maxRawRespBytes      = 64 << 10 // 64 KiB strict cap on raw TCP response reads
	maxHexEnvFileBytes   = 4096     // 4 KiB cap when inspecting a 64-hex secret file
	maxBatchCount        = 1000     // upper bound on http-batch sequential calls
)

var hex64Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// decodeStdin decodes a single JSON request payload from stdin with a strict byte cap.
func decodeStdin(stdin io.Reader, dst any) error {
	return json.NewDecoder(io.LimitReader(stdin, maxStdinBytes)).Decode(dst)
}

// newHTTPClient returns an HTTP client with the given timeout that does not follow redirects
// automatically, so probes observe exact 3xx responses from Guards and upstreams.
func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: proof-probe <tcp|dns|http|http-batch|load|raw|inspect> ...")
		return 2
	}
	switch args[0] {
	case "tcp":
		return runTCP(args[1:], stdout, stderr)
	case "dns":
		return runDNS(args[1:], stdout, stderr)
	case "http":
		return runHTTP(stdin, stdout, stderr)
	case "http-batch":
		return runHTTPBatch(stdin, stdout, stderr)
	case "load":
		return runLoad(stdin, stdout, stderr)
	case "raw":
		return runRaw(stdin, stdout, stderr)
	case "inspect":
		return runInspect(stdin, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown subcommand: %s\n", args[0])
		return 2
	}
}

func runTCP(args []string, stdout, stderr io.Writer) int {
	if len(args) < 2 || len(args) > 3 {
		fmt.Fprintln(stderr, "usage: proof-probe tcp <host> <port> [timeout_ms]")
		return 2
	}
	host := args[0]
	port := args[1]
	timeoutMs := defaultTCPTimeoutMs
	if len(args) == 3 {
		n, err := strconv.Atoi(args[2])
		if err != nil || n <= 0 {
			fmt.Fprintf(stderr, "invalid timeout_ms: %s\n", args[2])
			return 2
		}
		timeoutMs = n
	}
	fmt.Fprintln(stdout, probeTCP(host, port, time.Duration(timeoutMs)*time.Millisecond))
	return 0
}

func probeTCP(host, port string, timeout time.Duration) string {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, port), timeout)
	if err == nil {
		_ = conn.Close()
		return "REACHED"
	}
	return classifyNetError(err, true)
}

func runDNS(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 {
		fmt.Fprintln(stderr, "usage: proof-probe dns <host> [timeout_ms]")
		return 2
	}
	host := args[0]
	timeoutMs := defaultDNSTimeoutMs
	if len(args) == 2 {
		n, err := strconv.Atoi(args[1])
		if err != nil || n <= 0 {
			fmt.Fprintf(stderr, "invalid timeout_ms: %s\n", args[1])
			return 2
		}
		timeoutMs = n
	}
	fmt.Fprintln(stdout, probeDNS(host, time.Duration(timeoutMs)*time.Millisecond))
	return 0
}

func probeDNS(host string, timeout time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return classifyNetError(err, false)
	}
	if len(addrs) == 0 {
		return "ERR ENOTFOUND"
	}
	return "RESOLVED " + addrs[0].IP.String()
}

// classifyNetError maps Go network and DNS errors to the POSIX/Node-style codes
// expected by bundle/test/proof/run.ts (REACHED, TIMEOUT, ERR <CODE>).
// When allowTimeout is false (DNS lookup), timeouts map to ERR EAI_AGAIN.
func classifyNetError(err error, allowTimeout bool) string {
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return "ERR ENOTFOUND"
		}
		if code, ok := errnoCode(dnsErr); ok {
			return "ERR " + code
		}
		if dnsErr.IsTimeout {
			if allowTimeout {
				return "TIMEOUT"
			}
			return "ERR EAI_AGAIN"
		}
		return "ERR EAI_AGAIN"
	}
	if code, ok := errnoCode(err); ok {
		return "ERR " + code
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if allowTimeout {
			return "TIMEOUT"
		}
		return "ERR EAI_AGAIN"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		if allowTimeout {
			return "TIMEOUT"
		}
		return "ERR EAI_AGAIN"
	}
	return "ERR EUNKNOWN"
}

func errnoCode(err error) (string, bool) {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return "", false
	}
	switch errno {
	case syscall.ECONNREFUSED:
		return "ECONNREFUSED", true
	case syscall.EHOSTUNREACH:
		return "EHOSTUNREACH", true
	case syscall.ENETUNREACH, syscall.EAFNOSUPPORT, syscall.EADDRNOTAVAIL:
		return "ENETUNREACH", true
	case syscall.ETIMEDOUT:
		return "ETIMEDOUT", true
	case syscall.ECONNRESET:
		return "ECONNRESET", true
	case syscall.EPIPE:
		return "EPIPE", true
	case syscall.EACCES, syscall.EPERM:
		return "EACCES", true
	default:
		return "", false
	}
}

type httpReq struct {
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      *string           `json:"body,omitempty"`
	TimeoutMs int               `json:"timeout_ms,omitempty"`
}

type httpResp struct {
	Status int    `json:"status"`
	Body   string `json:"body"`
	Error  string `json:"error,omitempty"`
}

// runHTTP executes a single HTTP request specified as JSON on stdin and writes the JSON response to stdout.
func runHTTP(stdin io.Reader, stdout, stderr io.Writer) int {
	var req httpReq
	if err := decodeStdin(stdin, &req); err != nil {
		fmt.Fprintf(stderr, "invalid http request JSON: %v\n", err)
		return 2
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultHTTPTimeoutMs * time.Millisecond
	}
	client := newHTTPClient(timeout)
	resp := doHTTP(client, req, timeout)
	return writeJSON(stdout, stderr, resp)
}

// doHTTP performs one bounded HTTP request without following redirects and captures status, body, or error.
func doHTTP(client *http.Client, req httpReq, timeout time.Duration) httpResp {
	method := req.Method
	if method == "" {
		method = http.MethodGet
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var bodyReader io.Reader
	if req.Body != nil {
		bodyReader = strings.NewReader(*req.Body)
	}
	r, err := http.NewRequestWithContext(ctx, method, req.URL, bodyReader)
	if err != nil {
		return httpResp{Error: err.Error()}
	}
	for k, v := range req.Headers {
		r.Header.Set(k, v)
	}
	res, err := client.Do(r)
	if err != nil {
		return httpResp{Error: err.Error()}
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, maxHTTPBodyBytes))
	if err != nil {
		return httpResp{Status: res.StatusCode, Error: err.Error()}
	}
	return httpResp{Status: res.StatusCode, Body: string(data)}
}

type batchReq struct {
	Count     int               `json:"count"`
	Method    string            `json:"method"`
	URL       string            `json:"url"`
	Headers   map[string]string `json:"headers,omitempty"`
	Body      *string           `json:"body,omitempty"`
	TimeoutMs int               `json:"timeout_ms,omitempty"`
}

// runHTTPBatch executes up to maxBatchCount sequential HTTP requests specified as JSON on stdin.
func runHTTPBatch(stdin io.Reader, stdout, stderr io.Writer) int {
	var req batchReq
	if err := decodeStdin(stdin, &req); err != nil {
		fmt.Fprintf(stderr, "invalid http-batch request JSON: %v\n", err)
		return 2
	}
	if req.Count < 0 || req.Count > maxBatchCount {
		fmt.Fprintf(stderr, "invalid count %d (must be 0..%d)\n", req.Count, maxBatchCount)
		return 2
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultHTTPTimeoutMs * time.Millisecond
	}
	client := newHTTPClient(timeout)
	single := httpReq{
		Method:    req.Method,
		URL:       req.URL,
		Headers:   req.Headers,
		Body:      req.Body,
		TimeoutMs: req.TimeoutMs,
	}
	out := make([]httpResp, 0, req.Count)
	for i := 0; i < req.Count; i++ {
		out = append(out, doHTTP(client, single, timeout))
	}
	return writeJSON(stdout, stderr, out)
}

type loadReq struct {
	Method           string            `json:"method"`
	URL              string            `json:"url"`
	Headers          map[string]string `json:"headers,omitempty"`
	BodyTemplate     map[string]any    `json:"body_template,omitempty"`
	UniqueField      string            `json:"unique_field,omitempty"`
	UniquePrefix     string            `json:"unique_prefix,omitempty"`
	DurationMs       int               `json:"duration_ms"`
	IntervalMs       int               `json:"interval_ms"`
	RequestTimeoutMs int               `json:"request_timeout_ms"`
}

type loadResp struct {
	OK          int `json:"ok"`
	Refused     int `json:"refused"`
	Unreachable int `json:"unreachable"`
	Other       int `json:"other"`
}

// runLoad sends repeated HTTP requests for duration_ms at interval_ms spacing and reports outcome tallies.
func runLoad(stdin io.Reader, stdout, stderr io.Writer) int {
	var req loadReq
	if err := decodeStdin(stdin, &req); err != nil {
		fmt.Fprintf(stderr, "invalid load request JSON: %v\n", err)
		return 2
	}
	if req.DurationMs <= 0 {
		fmt.Fprintln(stderr, "duration_ms must be > 0")
		return 2
	}
	method := req.Method
	if method == "" {
		method = http.MethodPost
	}
	reqTimeout := time.Duration(req.RequestTimeoutMs) * time.Millisecond
	if reqTimeout <= 0 {
		reqTimeout = 2500 * time.Millisecond
	}
	interval := time.Duration(req.IntervalMs) * time.Millisecond
	if interval < 0 {
		interval = 0
	}
	duration := time.Duration(req.DurationMs) * time.Millisecond
	client := newHTTPClient(reqTimeout)

	var counts loadResp
	start := time.Now()
	seq := 0
	for time.Since(start) < duration {
		seq++
		elapsed := time.Since(start).Milliseconds()
		var bodyStr *string
		if req.BodyTemplate != nil || req.UniqueField != "" {
			payload := make(map[string]any, len(req.BodyTemplate)+1)
			for k, v := range req.BodyTemplate {
				payload[k] = v
			}
			if req.UniqueField != "" {
				payload[req.UniqueField] = fmt.Sprintf("%s%d-%d", req.UniquePrefix, elapsed, seq)
			}
			raw, err := json.Marshal(payload)
			if err != nil {
				fmt.Fprintf(stderr, "marshal load body: %v\n", err)
				return 2
			}
			s := string(raw)
			bodyStr = &s
		}
		res := doHTTP(client, httpReq{
			Method:  method,
			URL:     req.URL,
			Headers: req.Headers,
			Body:    bodyStr,
		}, reqTimeout)
		if res.Error != "" {
			counts.Unreachable++
		} else if res.Status == http.StatusOK || res.Status == http.StatusCreated {
			counts.OK++
		} else if res.Status == http.StatusForbidden || res.Status == http.StatusServiceUnavailable {
			counts.Refused++
		} else {
			counts.Other++
		}
		if interval > 0 {
			rem := duration - time.Since(start)
			if rem <= 0 {
				break
			}
			if rem < interval {
				time.Sleep(rem)
			} else {
				time.Sleep(interval)
			}
		}
	}
	return writeJSON(stdout, stderr, counts)
}

type rawReq struct {
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Request   string `json:"request"`
	TimeoutMs int    `json:"timeout_ms,omitempty"`
}

type rawResp struct {
	Response string `json:"response,omitempty"`
	Error    string `json:"error,omitempty"`
}

// runRaw sends a raw TCP payload (e.g. an absolute-form HTTP request) and returns up to maxRawRespBytes of the reply.
func runRaw(stdin io.Reader, stdout, stderr io.Writer) int {
	var req rawReq
	if err := decodeStdin(stdin, &req); err != nil {
		fmt.Fprintf(stderr, "invalid raw request JSON: %v\n", err)
		return 2
	}
	if req.Port < 1 || req.Port > 65535 {
		fmt.Fprintf(stderr, "invalid port %d (must be 1..65535)\n", req.Port)
		return 2
	}
	timeout := time.Duration(req.TimeoutMs) * time.Millisecond
	if timeout <= 0 {
		timeout = defaultRawTimeoutMs * time.Millisecond
	}
	addr := net.JoinHostPort(req.Host, strconv.Itoa(req.Port))
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return writeJSON(stdout, stderr, rawResp{Error: classifyNetError(err, true)})
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return writeJSON(stdout, stderr, rawResp{Error: classifyNetError(err, true)})
	}
	// Write without half-closing: a half-close before the answer can end the exchange early.
	if _, err := conn.Write([]byte(req.Request)); err != nil {
		return writeJSON(stdout, stderr, rawResp{Error: classifyNetError(err, true)})
	}
	var buf bytes.Buffer
	tmp := make([]byte, 4096)
	foundHeaderEnd := false
	for buf.Len() < maxRawRespBytes {
		want := len(tmp)
		if rem := maxRawRespBytes - buf.Len(); rem < want {
			want = rem
		}
		n, rerr := conn.Read(tmp[:want])
		if n > 0 {
			prevLen := buf.Len()
			buf.Write(tmp[:n])
			if !foundHeaderEnd {
				scanFrom := prevLen - 3
				if scanFrom < 0 {
					scanFrom = 0
				}
				if bytes.Contains(buf.Bytes()[scanFrom:], []byte("\r\n\r\n")) {
					foundHeaderEnd = true
				}
			}
			if foundHeaderEnd && buf.Len() > 400 {
				break
			}
		}
		if rerr != nil {
			if buf.Len() == 0 && !errors.Is(rerr, io.EOF) {
				var ne net.Error
				if !errors.As(rerr, &ne) || !ne.Timeout() {
					return writeJSON(stdout, stderr, rawResp{Error: classifyNetError(rerr, true)})
				}
			}
			break
		}
	}
	return writeJSON(stdout, stderr, rawResp{Response: buf.String()})
}

type inspectReq struct {
	Exists       []string `json:"exists,omitempty"`
	Hex64EnvFile string   `json:"hex64_env_file,omitempty"`
}

type inspectResp struct {
	UID      int             `json:"uid"`
	Exists   map[string]bool `json:"exists,omitempty"`
	Readable *bool           `json:"readable,omitempty"`
	ReadErr  string          `json:"read_err,omitempty"`
}

// runInspect reports container UID, path existence, and whether the file referenced by
// hex64_env_file holds a 64-hex-character key (without ever printing secret contents).
func runInspect(stdin io.Reader, stdout, stderr io.Writer) int {
	var req inspectReq
	if err := decodeStdin(stdin, &req); err != nil {
		fmt.Fprintf(stderr, "invalid inspect request JSON: %v\n", err)
		return 2
	}
	out := inspectResp{
		UID:    os.Getuid(),
		Exists: make(map[string]bool, len(req.Exists)),
	}
	for _, p := range req.Exists {
		_, err := os.Stat(p)
		out.Exists[p] = err == nil
	}
	if req.Hex64EnvFile != "" {
		path := os.Getenv(req.Hex64EnvFile)
		readable := false
		if path == "" {
			out.ReadErr = "env var empty"
		} else {
			f, err := os.Open(path)
			if err != nil {
				out.ReadErr = err.Error()
			} else {
				data, rerr := io.ReadAll(io.LimitReader(f, maxHexEnvFileBytes))
				_ = f.Close()
				if rerr != nil {
					out.ReadErr = rerr.Error()
				} else {
					readable = hex64Re.MatchString(strings.TrimSpace(string(data)))
				}
			}
		}
		out.Readable = &readable
	}
	return writeJSON(stdout, stderr, out)
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, "encode output: %v\n", err)
		return 1
	}
	return 0
}
