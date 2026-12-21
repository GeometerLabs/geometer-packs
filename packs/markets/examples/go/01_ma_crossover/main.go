// code example, not a recommendation
//
// White-box moving-average crossover example in Go on NSE:NIFTYBEES.
// Purpose: demonstrate a standalone Go process speaking the ADR 004
// `gm-strategy/1` JSON-lines protocol over stdin and stdout using exact
// integer-scaled arithmetic (paise / 1e-4 units) with zero external packages.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strings"
)

const (
	protocolVersion = "gm-strategy/1"
	symbol          = "NSE:NIFTYBEES"
	fastPeriod      = 20
	slowPeriod      = 50
	targetQty       = "100"
)

type inboundMsg struct {
	V    string `json:"v"`
	Type string `json:"type"`
	ID   uint64 `json:"id"`
	TS   string `json:"ts"`
	Bar  *struct {
		Instrument string `json:"instrument"`
		Close      string `json:"close"`
	} `json:"bar"`
}

func parseRat(s string) (*big.Rat, error) {
	r, ok := new(big.Rat).SetString(strings.TrimSpace(s))
	if !ok {
		return nil, fmt.Errorf("invalid decimal %q", s)
	}
	return r, nil
}

func sma(closes []*big.Rat, n int) *big.Rat {
	if len(closes) < n {
		return nil
	}
	sum := new(big.Rat)
	for _, c := range closes[len(closes)-n:] {
		sum.Add(sum, c)
	}
	return sum.Quo(sum, big.NewRat(int64(n), 1))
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
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	out := bufio.NewWriter(os.Stdout)

	var closes []*big.Rat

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
				"name":        "CrossOverGo",
				"universe":    []string{symbol},
				"cadence":     "5m",
				"warmup_bars": slowPeriod,
			})
		case "market":
			if msg.Bar != nil && msg.Bar.Instrument == symbol {
				if r, err := parseRat(msg.Bar.Close); err == nil {
					closes = append(closes, r)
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
			fast := sma(closes, fastPeriod)
			slow := sma(closes, slowPeriod)
			if fast == nil || slow == nil {
				_ = writeJSON(out, map[string]any{
					"v":      protocolVersion,
					"type":   "targets",
					"id":     msg.ID,
					"hold":   true,
					"reason": "waiting for moving-average warmup bars",
				})
				continue
			}
			qty := "0"
			if fast.Cmp(slow) > 0 {
				qty = targetQty
			}
			_ = writeJSON(out, map[string]any{
				"v":       protocolVersion,
				"type":    "targets",
				"id":      msg.ID,
				"hold":    false,
				"targets": map[string]string{symbol: qty},
				"product": "delivery",
				"reason":  fmt.Sprintf("sma20 %s vs sma50 %s", fast.FloatString(2), slow.FloatString(2)),
			})
		case "shutdown":
			return
		}
	}
}
