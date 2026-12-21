// code example, not a recommendation
//
// White-box index options structure example in Go illustrating the
// `option_worst_case` guard check on NFO index option contracts.
// Purpose: emit a defined-risk four-leg hedged structure over `gm-strategy/1`
// with a combined-premium stop threshold, and include a minimal Order Guard
// HTTP snippet showing how an unhedged short option leg is refused by the guard.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	protocolVersion = "gm-strategy/1"
	shortCE         = "NFO:NIFTY26DEC25000CE"
	shortPE         = "NFO:NIFTY26DEC25000PE"
	wingCE          = "NFO:NIFTY26DEC25500CE"
	wingPE          = "NFO:NIFTY26DEC24500PE"
)

type inboundMsg struct {
	V    string `json:"v"`
	Type string `json:"type"`
	ID   uint64 `json:"id"`
	Bar  *struct {
		Instrument string `json:"instrument"`
		Close      string `json:"close"`
	} `json:"bar"`
	View *struct {
		Marks map[string]string `json:"marks"`
	} `json:"view"`
}

func parseRat(s string) (*big.Rat, bool) {
	return new(big.Rat).SetString(strings.TrimSpace(s))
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

// checkNakedShortWithGuard sends an unhedged short CE order to the local
// Order Guard to illustrate the `option_worst_case` refusal envelope.
func checkNakedShortWithGuard(baseURL, apiKey, accountID, strategyID string) (string, error) {
	payload := map[string]any{
		"client_order_id": "demo_go_naked_ce_01",
		"account_id":      accountID,
		"strategy_id":     strategyID,
		"instrument":      shortCE,
		"side":            "sell",
		"order_type":      "limit",
		"product":         "intraday",
		"quantity":        "75",
		"price":           "120",
		"validity":        "DAY",
		"reduce_only":     false,
		"reason":          "unhedged short option check demo",
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequest(http.MethodPost, strings.TrimRight(baseURL, "/")+"/v1/orders", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Content-Type", "application/json")

	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var body struct {
		Refused *struct {
			Code       string `json:"code"`
			Message    string `json:"message"`
			Limit      string `json:"limit"`
			DecisionID string `json:"decision_id"`
		} `json:"refused"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", err
	}
	if body.Refused != nil {
		return fmt.Sprintf("refused: code=%s limit=%s decision_id=%s", body.Refused.Code, body.Refused.Limit, body.Refused.DecisionID), nil
	}
	return fmt.Sprintf("status=%d", resp.StatusCode), nil
}

func main() {
	if baseURL := os.Getenv("GM_GUARD_DEMO_URL"); baseURL != "" {
		msg, err := checkNakedShortWithGuard(
			baseURL,
			os.Getenv("GM_GUARD_KEY"),
			"paper-1",
			"option_structure_go",
		)
		if err != nil {
			fmt.Fprintf(os.Stderr, "guard demo error: %v\n", err)
			os.Exit(1)
		}
		fmt.Println(msg)
		return
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	out := bufio.NewWriter(os.Stdout)

	marks := map[string]*big.Rat{}
	var entryCombined *big.Rat
	stopped := false
	stopFactor := big.NewRat(9, 5) // 1.8x combined premium stop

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
				"name":        "IndexOptionStructureGo",
				"universe":    []string{shortCE, shortPE, wingCE, wingPE},
				"cadence":     "5m",
				"warmup_bars": 1,
			})
		case "market":
			if msg.Bar != nil {
				if c, ok := parseRat(msg.Bar.Close); ok {
					marks[msg.Bar.Instrument] = c
				}
			}
		case "due":
			_ = writeJSON(out, map[string]any{
				"v":    protocolVersion,
				"type": "due_ack",
				"id":   msg.ID,
				"due":  true,
			})
		case "decide":
			if msg.View != nil {
				for sym, raw := range msg.View.Marks {
					if r, ok := parseRat(raw); ok {
						marks[sym] = r
					}
				}
			}
			ce, okCE := marks[shortCE]
			pe, okPE := marks[shortPE]
			if !okCE || !okPE {
				_ = writeJSON(out, map[string]any{
					"v":      protocolVersion,
					"type":   "targets",
					"id":     msg.ID,
					"hold":   true,
					"reason": "waiting for index option quotes",
				})
				continue
			}
			if stopped {
				_ = writeJSON(out, map[string]any{
					"v":      protocolVersion,
					"type":   "targets",
					"id":     msg.ID,
					"hold":   true,
					"reason": "premium stop already triggered for session",
				})
				continue
			}

			combined := new(big.Rat).Add(ce, pe)
			if entryCombined == nil {
				entryCombined = new(big.Rat).Set(combined)
				_ = writeJSON(out, map[string]any{
					"v":    protocolVersion,
					"type": "targets",
					"id":   msg.ID,
					"hold": false,
					"targets": map[string]string{
						shortCE: "-75",
						shortPE: "-75",
						wingCE:  "75",
						wingPE:  "75",
					},
					"product": "intraday",
					"reason":  fmt.Sprintf("enter hedged iron condor at combined premium %s", combined.FloatString(2)),
				})
				continue
			}

			stopLevel := new(big.Rat).Mul(entryCombined, stopFactor)
			if combined.Cmp(stopLevel) >= 0 {
				stopped = true
				_ = writeJSON(out, map[string]any{
					"v":    protocolVersion,
					"type": "targets",
					"id":   msg.ID,
					"hold": false,
					"targets": map[string]string{
						shortCE: "0",
						shortPE: "0",
						wingCE:  "0",
						wingPE:  "0",
					},
					"product": "intraday",
					"reason":  fmt.Sprintf("combined premium %s breached stop %s", combined.FloatString(2), stopLevel.FloatString(2)),
				})
				continue
			}

			_ = writeJSON(out, map[string]any{
				"v":      protocolVersion,
				"type":   "targets",
				"id":     msg.ID,
				"hold":   true,
				"reason": fmt.Sprintf("holding structure; combined %s below stop %s", combined.FloatString(2), stopLevel.FloatString(2)),
			})
		case "shutdown":
			return
		}
	}
}
