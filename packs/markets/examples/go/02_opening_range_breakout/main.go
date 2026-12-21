// code example, not a recommendation
//
// White-box opening-range breakout example in Go on NSE:NIFTYBEES.
// Purpose: demonstrate deterministic IST timestamp conversion using a fixed
// UTC+05:30 zone and intraday flattening prior to broker square-off cut-off.
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
)

const (
	protocolVersion = "gm-strategy/1"
	symbol          = "NSE:NIFTYBEES"
	unitQty         = "50"
	shortQty        = "-50"
)

var istZone = time.FixedZone("IST", 5*3600+30*60)

type inboundMsg struct {
	V    string `json:"v"`
	Type string `json:"type"`
	ID   uint64 `json:"id"`
	TS   string `json:"ts"`
	Bar  *struct {
		Instrument string `json:"instrument"`
		High       string `json:"high"`
		Low        string `json:"low"`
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

func minutesIST(ts string) (string, int, error) {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return "", 0, err
	}
	ist := t.In(istZone)
	return ist.Format("2006-01-02"), ist.Hour()*60 + ist.Minute(), nil
}

func main() {
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	out := bufio.NewWriter(os.Stdout)

	var sessionDay string
	var orHigh, orLow, lastClose *big.Rat

	resetIfNewDay := func(day string) {
		if sessionDay != day {
			sessionDay = day
			orHigh = nil
			orLow = nil
		}
	}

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
				"name":        "OpeningRangeBreakoutGo",
				"universe":    []string{symbol},
				"cadence":     "5m",
				"warmup_bars": 3,
			})
		case "market":
			if msg.Bar != nil && msg.Bar.Instrument == symbol {
				day, mins, err := minutesIST(msg.TS)
				if err != nil {
					continue
				}
				resetIfNewDay(day)
				if c, ok := parseRat(msg.Bar.Close); ok {
					lastClose = c
				}
				// Opening range spans 09:15 to 09:30 IST (555 to 570 minutes).
				if mins < 9*60+30 {
					if hi, ok := parseRat(msg.Bar.High); ok && (orHigh == nil || hi.Cmp(orHigh) > 0) {
						orHigh = hi
					}
					if lo, ok := parseRat(msg.Bar.Low); ok && (orLow == nil || lo.Cmp(orLow) < 0) {
						orLow = lo
					}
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
			day, mins, err := minutesIST(msg.TS)
			if err != nil {
				_ = writeJSON(out, map[string]any{
					"v":       protocolVersion,
					"type":    "error",
					"id":      msg.ID,
					"code":    "invalid_timestamp",
					"message": err.Error(),
				})
				continue
			}
			resetIfNewDay(day)

			// Flatten at or after 15:10 IST ahead of intraday cut-off.
			if mins >= 15*60+10 {
				_ = writeJSON(out, map[string]any{
					"v":       protocolVersion,
					"type":    "targets",
					"id":      msg.ID,
					"hold":    false,
					"targets": map[string]string{symbol: "0"},
					"product": "intraday",
					"reason":  "intraday flatten before cut-off",
				})
				continue
			}

			if mins < 9*60+30 || orHigh == nil || orLow == nil {
				_ = writeJSON(out, map[string]any{
					"v":      protocolVersion,
					"type":   "targets",
					"id":     msg.ID,
					"hold":   true,
					"reason": "forming opening range",
				})
				continue
			}

			mark := lastClose
			if msg.View != nil {
				if raw, ok := msg.View.Marks[symbol]; ok {
					if parsed, valid := parseRat(raw); valid {
						mark = parsed
					}
				}
			}
			if mark == nil {
				_ = writeJSON(out, map[string]any{
					"v":      protocolVersion,
					"type":   "targets",
					"id":     msg.ID,
					"hold":   true,
					"reason": "no price available",
				})
				continue
			}

			if mark.Cmp(orHigh) > 0 {
				_ = writeJSON(out, map[string]any{
					"v":       protocolVersion,
					"type":    "targets",
					"id":      msg.ID,
					"hold":    false,
					"targets": map[string]string{symbol: unitQty},
					"product": "intraday",
					"reason":  fmt.Sprintf("last %s above opening high %s", mark.FloatString(2), orHigh.FloatString(2)),
				})
			} else if mark.Cmp(orLow) < 0 {
				_ = writeJSON(out, map[string]any{
					"v":       protocolVersion,
					"type":    "targets",
					"id":      msg.ID,
					"hold":    false,
					"targets": map[string]string{symbol: shortQty},
					"product": "intraday",
					"reason":  fmt.Sprintf("last %s below opening low %s", mark.FloatString(2), orLow.FloatString(2)),
				})
			} else {
				_ = writeJSON(out, map[string]any{
					"v":      protocolVersion,
					"type":   "targets",
					"id":     msg.ID,
					"hold":   true,
					"reason": fmt.Sprintf("inside opening range [%s, %s]", orLow.FloatString(2), orHigh.FloatString(2)),
				})
			}
		case "shutdown":
			return
		}
	}
}
