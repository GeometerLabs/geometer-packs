// From fairstake/trader/pkg/paperfill/fixture_test.go, 6 Dec 2026; changes:
// adapted to core/paperfill standalone replay verifying every expected fill,
// rest, cancel, reject, level, fidelity, basis, and remaining quantity across
// all 10 cases in testdata/paper_fill_fixtures.json.
package paperfill_test

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/paperfill"
)

type fixtureDoc struct {
	ModelVersion string `json:"model_version"`
	Policy       struct {
		MaxQuoteAgeMs     int64 `json:"max_quote_age_ms"`
		MaxClockSkewMs    int64 `json:"max_clock_skew_ms"`
		ReplenishWindowMs int64 `json:"replenish_window_ms"`
	} `json:"policy"`
	Cases []fixtureCase `json:"cases"`
}

type fixtureBook struct {
	Symbol     string     `json:"symbol"`
	Bids       [][2]int64 `json:"bids"`
	Asks       [][2]int64 `json:"asks"`
	LTPPaise   int64      `json:"ltp_paise"`
	Depth      bool       `json:"depth"`
	SourceTime time.Time  `json:"source_time"`
}

type fixtureOrder struct {
	ID              string `json:"id"`
	Symbol          string `json:"symbol"`
	Side            string `json:"side"`
	Kind            string `json:"kind"`
	LimitPaise      int64  `json:"limit_paise"`
	Units           int64  `json:"units"`
	Instrument      string `json:"instrument"`
	AllowIndicative bool   `json:"allow_indicative"`
	ReferencePaise  int64  `json:"reference_paise"`
	LotUnits        int64  `json:"lot_units"`
	Sweep           bool   `json:"sweep"`
	SweepPenalty    int64  `json:"sweep_penalty_paise"`
}

type fixtureStep struct {
	AtS    int64           `json:"at_s"`
	Book   string          `json:"book"`
	Action string          `json:"action"`
	Order  json.RawMessage `json:"order"`
}

type fixtureEvent struct {
	Step       int    `json:"step"`
	Order      string `json:"order"`
	Kind       string `json:"kind"`
	Units      int64  `json:"units"`
	PricePaise int64  `json:"price_paise"`
	Level      int    `json:"level"`
	Fidelity   string `json:"fidelity"`
	Basis      string `json:"basis"`
	Remaining  int64  `json:"remaining"`
}

type fixtureFill struct {
	Order      string `json:"order"`
	Seq        int    `json:"seq"`
	Units      int64  `json:"units"`
	PricePaise int64  `json:"price_paise"`
}

type fixtureCase struct {
	Name     string                 `json:"name"`
	Books    map[string]fixtureBook `json:"books"`
	Steps    []fixtureStep          `json:"steps"`
	Expected struct {
		Events []fixtureEvent `json:"events"`
		Fills  []fixtureFill  `json:"fills"`
	} `json:"expected"`
}

var fixtureT0 = time.Date(2026, 10, 9, 4, 0, 0, 0, time.UTC)

func toLevels(in [][2]int64) []paperfill.Level {
	out := make([]paperfill.Level, len(in))
	for i, l := range in {
		out[i] = paperfill.Level{Price: paperfill.Paise(l[0]), Units: l[1]}
	}
	return out
}

type fixtureOrderState struct {
	def          fixtureOrder
	filled       int64
	seq          int
	restingSince *time.Time
}

func TestSharedPaperFillFixture(t *testing.T) {
	raw, err := os.ReadFile("testdata/paper_fill_fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc fixtureDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.ModelVersion != paperfill.ModelVersion {
		t.Fatalf("fixture is for %s, this model is %s", doc.ModelVersion, paperfill.ModelVersion)
	}
	policy := paperfill.Policy{
		Version:         doc.ModelVersion,
		MaxQuoteAge:     time.Duration(doc.Policy.MaxQuoteAgeMs) * time.Millisecond,
		MaxClockSkew:    time.Duration(doc.Policy.MaxClockSkewMs) * time.Millisecond,
		ReplenishWindow: time.Duration(doc.Policy.ReplenishWindowMs) * time.Millisecond,
	}
	if policy != paperfill.DefaultPolicy() {
		t.Errorf("fixture policy %+v differs from the default %+v", policy, paperfill.DefaultPolicy())
	}
	if len(doc.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range doc.Cases {
		t.Run(c.Name, func(t *testing.T) {
			orders := map[string]*fixtureOrderState{}
			var takes []paperfill.Take
			var events []fixtureEvent
			var fills []fixtureFill

			for i, step := range c.Steps {
				clock := fixtureT0.Add(time.Duration(step.AtS) * time.Second)
				var o *fixtureOrderState
				if step.Action == "arrive" {
					var def fixtureOrder
					if err := json.Unmarshal(step.Order, &def); err != nil {
						t.Fatal(err)
					}
					o = &fixtureOrderState{def: def}
					orders[def.ID] = o
				} else {
					var id string
					if err := json.Unmarshal(step.Order, &id); err != nil {
						t.Fatal(err)
					}
					o = orders[id]
				}
				remaining := o.def.Units - o.filled
				if step.Action == "expire" {
					ev := paperfill.Cancel(remaining, clock, "day validity")
					events = append(events, fixtureEvent{Step: i, Order: o.def.ID, Kind: string(ev.Kind), Remaining: ev.Remaining})
					continue
				}
				var book *paperfill.Book
				if b, ok := c.Books[step.Book]; ok {
					book = &paperfill.Book{
						Symbol: b.Symbol, Bids: toLevels(b.Bids), Asks: toLevels(b.Asks),
						LTP: paperfill.Paise(b.LTPPaise), Depth: b.Depth, SourceTime: b.SourceTime, SourceClock: "exchange",
					}
				}
				consumed := paperfill.Consumed{}
				for _, tk := range takes {
					if tk.Symbol == o.def.Symbol && tk.At.After(clock.Add(-policy.ReplenishWindow)) {
						consumed.Add(tk)
					}
				}
				in := paperfill.Intent{
					OrderID: o.def.ID, LegID: o.def.ID, Symbol: o.def.Symbol,
					Side: paperfill.Side(o.def.Side), Kind: paperfill.Kind(o.def.Kind),
					Limit: paperfill.Paise(o.def.LimitPaise), Units: remaining,
					RestingSince: o.restingSince, AllowIndicative: o.def.AllowIndicative,
					Reference: paperfill.Paise(o.def.ReferencePaise), LotUnits: o.def.LotUnits,
					Sweep: o.def.Sweep, SweepPenalty: paperfill.Paise(o.def.SweepPenalty),
				}
				res, err := paperfill.Match(in, book, consumed, clock, policy)
				if err != nil {
					t.Fatalf("step %d: %v", i, err)
				}
				take := 0
				for _, ev := range res.Events {
					if ev.Kind != paperfill.EventFill {
						events = append(events, fixtureEvent{Step: i, Order: o.def.ID, Kind: string(ev.Kind), Remaining: ev.Remaining})
						continue
					}
					events = append(events, fixtureEvent{
						Step: i, Order: o.def.ID, Kind: string(ev.Kind), Units: ev.Units,
						PricePaise: int64(ev.Price), Level: ev.Level, Fidelity: string(ev.Fidelity),
						Basis: ev.Basis, Remaining: ev.Remaining,
					})
					if ev.Level >= 0 {
						takes = append(takes, res.Takes[take])
						take++
					}
					o.seq++
					o.filled += ev.Units
					fills = append(fills, fixtureFill{Order: o.def.ID, Seq: o.seq, Units: ev.Units, PricePaise: int64(ev.Price)})
				}
				if res.State == paperfill.StateResting && o.restingSince == nil {
					o.restingSince = res.RestingSince
				}
			}

			if got, want := fmt.Sprint(events), fmt.Sprint(c.Expected.Events); got != want {
				t.Errorf("events\n got %v\nwant %v", got, want)
			}
			if len(fills) != len(c.Expected.Fills) {
				t.Fatalf("fills = %d, want %d", len(fills), len(c.Expected.Fills))
			}
			for i, f := range fills {
				w := c.Expected.Fills[i]
				if f != w {
					t.Errorf("fill %d = %+v, want %+v", i, f, w)
				}
			}
		})
	}
}
