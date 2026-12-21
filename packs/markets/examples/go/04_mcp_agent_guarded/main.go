// code example, not a recommendation
//
// White-box AI-agent boundary example in Go operating strictly through the
// local Geometer Order Guard (`/v1/*`).
// Purpose: refuse trade-idea prompts locally, inspect active guard limits and
// charge previews, and speak `gm-strategy/1` cleanly when piped by the engine.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	protocolVersion = "gm-strategy/1"
	symbol          = "NSE:NIFTYBEES"
)

var disallowedPromptRe = regexp.MustCompile(`(?i)\b(which\s+stock|what\s+to\s+buy|stock\s+pick|trade\s+idea|how\s+many\s+lots|entry\s+idea)\b`)

type inboundMsg struct {
	V    string `json:"v"`
	Type string `json:"type"`
	ID   uint64 `json:"id"`
}

func checkToolsOnlyPrompt(prompt string) (string, bool) {
	if disallowedPromptRe.MatchString(prompt) {
		return "Refused: Geometer Markets is a self-hosted execution and risk-limit tool only. It does not select securities, strategies, or position sizes.", true
	}
	return "", false
}

func fetchLimits(baseURL, apiKey, accountID string) (string, error) {
	url := strings.TrimRight(baseURL, "/") + "/v1/limits?account_id=" + accountID
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var decoded map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return "", err
	}
	raw, err := json.Marshal(decoded)
	return string(raw), err
}

func writeJSON(w *bufio.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if _, err := w.Write(append(b, '\n')); err != nil {
		return err
	}
	return w.Flush()
}

func main() {
	if prompt := os.Getenv("GM_AGENT_PROMPT"); prompt != "" {
		if refusal, blocked := checkToolsOnlyPrompt(prompt); blocked {
			fmt.Println(refusal)
			return
		}
		if baseURL := os.Getenv("GM_GUARD_DEMO_URL"); baseURL != "" {
			out, err := fetchLimits(baseURL, os.Getenv("GM_GUARD_KEY"), "paper-1")
			if err != nil {
				fmt.Fprintf(os.Stderr, "guard limits error: %v\n", err)
				os.Exit(1)
			}
			fmt.Println(out)
			return
		}
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	out := bufio.NewWriter(os.Stdout)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var msg inboundMsg
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			fmt.Fprintf(os.Stderr, "gm-strategy/1 decode error: %v\n", err)
			os.Exit(1)
		}
		if msg.V != protocolVersion {
			fmt.Fprintf(os.Stderr, "unsupported protocol version %q\n", msg.V)
			os.Exit(1)
		}

		switch msg.Type {
		case "hello":
			_ = writeJSON(out, map[string]any{
				"v":           protocolVersion,
				"type":        "hello_ack",
				"id":          msg.ID,
				"name":        "GuardedAgentBridgeGo",
				"universe":    []string{symbol},
				"cadence":     "5m",
				"warmup_bars": 1,
			})
		case "due":
			_ = writeJSON(out, map[string]any{
				"v":    protocolVersion,
				"type": "due_ack",
				"id":   msg.ID,
				"due":  true,
			})
		case "decide":
			_ = writeJSON(out, map[string]any{
				"v":      protocolVersion,
				"type":   "targets",
				"id":     msg.ID,
				"hold":   true,
				"reason": "no explicit user-authorized target quantity",
			})
		case "shutdown":
			return
		}
	}
}
