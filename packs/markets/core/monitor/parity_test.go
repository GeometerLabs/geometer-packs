package monitor_test

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
)

const (
	idx instrument.ID = "nse:nfo:IDX-FUT"
	sec instrument.ID = "nse:nfo:SEC-FUT"
)

// dec builds a decision at time at with the given target quantities and
// order client IDs (written as the suffix after the decision ID).
func dec(id string, at time.Time, positions map[instrument.ID]string, legs ...string) runtime.Decision {
	pos := map[instrument.ID]decimal.Decimal{}
	for k, v := range positions {
		pos[k] = d(v)
	}
	orders := make([]order.ClientID, 0, len(legs))
	for _, l := range legs {
		orders = append(orders, order.ClientID(id+l))
	}
	return runtime.Decision{ID: id, At: at,
		Targets: runtime.Targets{At: at, Positions: pos, Execution: runtime.ExecutionStyle{Kind: runtime.Aggressive}, Reason: "entry"},
		Orders:  orders}
}

func parityCfg() monitor.ParityConfig { return monitor.DefaultThresholds().Parity }

func kinds(diffs []monitor.Difference) []monitor.DiffKind {
	out := make([]monitor.DiffKind, 0, len(diffs))
	for _, df := range diffs {
		out = append(out, df.Kind)
	}
	return out
}

func wantKinds(t *testing.T, got []monitor.Difference, want ...monitor.DiffKind) {
	t.Helper()
	if want == nil {
		want = []monitor.DiffKind{}
	}
	if g := kinds(got); !reflect.DeepEqual(g, want) {
		t.Fatalf("difference kinds\n got %v\nwant %v\n(%+v)", g, want, got)
	}
}

func TestParityIdenticalStreamsAreClean(t *testing.T) {
	ds := []runtime.Decision{
		dec("d1", t0, map[instrument.ID]string{idx: "0.5", sec: "-2"}, "-0-1", "-1-1"),
		dec("d2", t0.Add(time.Hour), map[instrument.ID]string{idx: "0"}, "-0-1"),
	}
	fs := []order.Fill{
		fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.5", "6", t0.Add(time.Second)),
		fill("d1-1-1", "t2", sec, order.Sell, "2500", "2", "2", t0.Add(time.Second)),
	}
	rep, err := monitor.Parity(monitor.ParityInput{ReplayDecisions: ds, RecordedDecisions: ds, ReplayFills: fs, RecordedFills: fs}, parityCfg())
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Clean() || rep.Unexplained != 0 || len(rep.Differences) != 0 || rep.Differences == nil {
		t.Fatalf("report = %+v, want clean with an empty, non-nil difference list", rep)
	}
	if rep.Decisions != 2 || rep.Fills != 2 {
		t.Fatalf("counts = %d decisions, %d fills", rep.Decisions, rep.Fills)
	}
}

func TestParityEmptyStreamsAreClean(t *testing.T) {
	rep, err := monitor.Parity(monitor.ParityInput{}, parityCfg())
	if err != nil || !rep.Clean() || rep.Decisions != 0 {
		t.Fatalf("Parity(empty) = %+v, %v", rep, err)
	}
}

// A recorded copy that is equal in value but written differently (a size of
// 1.50 against 1.5) is not a difference: values compare exactly as decimals.
func TestParityComparesValuesNotText(t *testing.T) {
	a := dec("d1", t0, map[instrument.ID]string{idx: "1.5"}, "-0-1")
	b := dec("d1", t0, map[instrument.ID]string{idx: "1.50"}, "-0-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()))
}

func TestCompareDecisionsMissingAndExtra(t *testing.T) {
	d1 := dec("d1", t0, map[instrument.ID]string{idx: "1"})
	d2 := dec("d2", t0.Add(time.Hour), map[instrument.ID]string{idx: "2"})
	d3 := dec("d3", t0.Add(2*time.Hour), map[instrument.ID]string{idx: "3"})

	// The replay made d2; the recording lacks it.
	got := monitor.CompareDecisions([]runtime.Decision{d1, d2}, []runtime.Decision{d1}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionMissing)
	if got[0].Key != "d2" || got[0].Replay != "2026-10-01T01:00:00Z" {
		t.Fatalf("missing difference = %+v", got[0])
	}
	// The recording holds d3 the replay did not make.
	got = monitor.CompareDecisions([]runtime.Decision{d1}, []runtime.Decision{d1, d3}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionExtra)
	if got[0].Key != "d3" || got[0].Recorded != "2026-10-01T02:00:00Z" {
		t.Fatalf("extra difference = %+v", got[0])
	}
	// Both at once, far apart in time: one missing and one extra, in the order
	// replay decisions first.
	got = monitor.CompareDecisions([]runtime.Decision{d1, d2}, []runtime.Decision{d1, d3}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionMissing, monitor.DiffDecisionExtra)
	// Order of the streams does not matter, matching is by ID.
	got = monitor.CompareDecisions([]runtime.Decision{d2, d1}, []runtime.Decision{d1, d2}, parityCfg())
	wantKinds(t, got)
}

func TestCompareDecisionsDuplicateIDs(t *testing.T) {
	d1 := dec("d1", t0, map[instrument.ID]string{idx: "1"})
	got := monitor.CompareDecisions([]runtime.Decision{d1, d1}, []runtime.Decision{d1, d1, d1}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionDuplicate, monitor.DiffDecisionDuplicate, monitor.DiffDecisionDuplicate)
	// The recording's repeats are reported first (two of them), then the replay's.
	if got[0].Recorded == "" || got[1].Recorded == "" || got[2].Replay == "" {
		t.Fatalf("duplicates = %+v", got)
	}
}

func TestCompareDecisionsTimeShiftPairsAcrossIDs(t *testing.T) {
	// A decision's ID hashes its time, so the same decision at a different
	// time has a different ID. Within the match window it is paired and
	// reported as a shift, with its content still compared.
	replay := dec("dA", t0, map[instrument.ID]string{idx: "1"}, "-0-1")
	recorded := dec("dB", t0.Add(30*time.Second), map[instrument.ID]string{idx: "1"}, "-0-1")
	got := monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift)
	if got[0].Key != "dA" || got[0].Replay != "2026-10-01T00:00:00Z (id dA)" || got[0].Recorded != "2026-10-01T00:00:30Z (id dB)" {
		t.Fatalf("time shift = %+v", got[0])
	}
	// Outside the window the two are not the same decision: one missing, one extra.
	recorded = dec("dB", t0.Add(2*time.Minute), map[instrument.ID]string{idx: "1"}, "-0-1")
	got = monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionMissing, monitor.DiffDecisionExtra)
	// Exactly at the window is still inside it.
	recorded = dec("dB", t0.Add(time.Minute), map[instrument.ID]string{idx: "1"}, "-0-1")
	got = monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift)
}

func TestCompareDecisionsSameIDShiftedInTime(t *testing.T) {
	replay := dec("d1", t0, map[instrument.ID]string{idx: "1"})
	recorded := dec("d1", t0.Add(time.Second), map[instrument.ID]string{idx: "1"})
	got := monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift)
	if got[0].Replay != "2026-10-01T00:00:00Z" {
		t.Fatalf("time shift = %+v", got[0])
	}
}

func TestCompareDecisionsTimeTolerance(t *testing.T) {
	cfg := parityCfg()
	cfg.DecisionTimeTolerance = monitor.Duration(5 * time.Second)
	replay := dec("dA", t0, map[instrument.ID]string{idx: "1"}, "-0-1")

	// Inside the tolerance: different IDs at different instants, paired and accepted.
	recorded := dec("dB", t0.Add(3*time.Second), map[instrument.ID]string{idx: "1"}, "-0-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, cfg))
	// Exactly at the tolerance is accepted, one nanosecond more is not.
	recorded = dec("dB", t0.Add(5*time.Second), map[instrument.ID]string{idx: "1"}, "-0-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, cfg))
	recorded = dec("dB", t0.Add(5*time.Second+1), map[instrument.ID]string{idx: "1"}, "-0-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, cfg),
		monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift)
	// The same ID shifted inside the tolerance is accepted too.
	same := dec("dA", t0.Add(4*time.Second), map[instrument.ID]string{idx: "1"}, "-0-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{same}, cfg))
}

func TestCompareDecisionsIDDiffersAtTheSameInstant(t *testing.T) {
	replay := dec("dA", t0, map[instrument.ID]string{idx: "1"}, "-0-1")
	recorded := dec("dB", t0, map[instrument.ID]string{idx: "1"}, "-0-1")
	got := monitor.CompareDecisions([]runtime.Decision{replay}, []runtime.Decision{recorded}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionIDDiffers)
	if got[0].Replay != "dA" || got[0].Recorded != "dB" {
		t.Fatalf("difference = %+v", got[0])
	}
}

func TestCompareDecisionsPairsTheNearestUnusedRecording(t *testing.T) {
	// Two replayed decisions and two recorded ones with different IDs: each
	// pairs with the nearest recording, not the first in the window.
	r1 := dec("r1", t0, map[instrument.ID]string{idx: "1"})
	r2 := dec("r2", t0.Add(20*time.Second), map[instrument.ID]string{idx: "2"})
	c1 := dec("c1", t0.Add(2*time.Second), map[instrument.ID]string{idx: "1"})
	c2 := dec("c2", t0.Add(21*time.Second), map[instrument.ID]string{idx: "2"})
	got := monitor.CompareDecisions([]runtime.Decision{r1, r2}, []runtime.Decision{c1, c2}, parityCfg())
	wantKinds(t, got, monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift, monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift)
	if got[0].Key != "r1" || got[2].Key != "r2" {
		t.Fatalf("pairs = %+v", got)
	}
	// Targets match for the right pairs: no target value differences.
}

func TestCompareDecisionsTargets(t *testing.T) {
	base := dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "2"})
	tests := []struct {
		name     string
		recorded runtime.Decision
		want     []monitor.DiffKind
		instr    instrument.ID
		replay   string
		rec      string
	}{
		{"missing target", dec("d1", t0, map[instrument.ID]string{idx: "1"}), []monitor.DiffKind{monitor.DiffTargetMissing}, sec, "2", "absent"},
		{"extra target", dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "2", "nse:nfo:MID-FUT": "5"}), []monitor.DiffKind{monitor.DiffTargetExtra}, "nse:nfo:MID-FUT", "absent", "5"},
		{"different target", dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "2.001"}), []monitor.DiffKind{monitor.DiffTargetDiffers}, sec, "2", "2.001"},
		{"zero is not absent", dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "0"}), []monitor.DiffKind{monitor.DiffTargetDiffers}, sec, "2", "0"},
		{"sign matters", dec("d1", t0, map[instrument.ID]string{idx: "-1", sec: "2"}), []monitor.DiffKind{monitor.DiffTargetDiffers}, idx, "1", "-1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := monitor.CompareDecisions([]runtime.Decision{base}, []runtime.Decision{tc.recorded}, parityCfg())
			wantKinds(t, got, tc.want...)
			if got[0].Instrument != tc.instr || got[0].Replay != tc.replay || got[0].Recorded != tc.rec || got[0].Key != "d1" {
				t.Fatalf("difference = %+v, want %s %q vs %q", got[0], tc.instr, tc.replay, tc.rec)
			}
		})
	}
}

func TestCompareDecisionsTargetsReportedInInstrumentOrder(t *testing.T) {
	a := dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "2"})
	b := dec("d1", t0, map[instrument.ID]string{idx: "9", sec: "8"})
	got := monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg())
	wantKinds(t, got, monitor.DiffTargetDiffers, monitor.DiffTargetDiffers)
	if got[0].Instrument != idx || got[1].Instrument != sec {
		t.Fatalf("instrument order = %s, %s", got[0].Instrument, got[1].Instrument)
	}
}

func TestCompareDecisionsTargetTimeExecutionAndNote(t *testing.T) {
	a := dec("d1", t0, map[instrument.ID]string{idx: "1"})
	b := a
	b.Targets.At = t0.Add(time.Second)
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()), monitor.DiffTargetTimeShift)

	b = a
	b.Targets.Execution = runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 30 * time.Second}
	got := monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg())
	wantKinds(t, got, monitor.DiffExecutionDiffers)
	if got[0].Replay != "aggressive" || got[0].Recorded != "passive_first/30s" {
		t.Fatalf("execution difference = %+v", got[0])
	}
	b = a
	b.Targets.Execution = runtime.ExecutionStyle{Kind: runtime.Aggressive, MaxWait: time.Second}
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()), monitor.DiffExecutionDiffers)

	b = a
	b.Targets.Reason = "exit: stop"
	got = monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg())
	wantKinds(t, got, monitor.DiffNoteDiffers)
	if got[0].Replay != "entry" || got[0].Recorded != "exit: stop" {
		t.Fatalf("note difference = %+v", got[0])
	}
}

func TestCompareDecisionsOrderSets(t *testing.T) {
	a := dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-0-1", "-1-1")
	// The same orders in another sequence are the same set.
	b := dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-1-1", "-0-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()))

	for name, rec := range map[string]runtime.Decision{
		"fewer orders":      dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-0-1"),
		"more orders":       dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-0-1", "-1-1", "-2-1"),
		"different attempt": dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-0-1", "-1-2"),
		"no orders":         dec("d1", t0, map[instrument.ID]string{idx: "1"}),
	} {
		got := monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{rec}, parityCfg())
		if len(got) != 1 || got[0].Kind != monitor.DiffOrderSetDiffers {
			t.Fatalf("%s: differences = %+v", name, got)
		}
	}
	got := monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-0-1")}, parityCfg())
	if got[0].Replay != "[d1-0-1 d1-1-1]" || got[0].Recorded != "[d1-0-1]" {
		t.Fatalf("order difference = %+v", got[0])
	}
}

// Orders of a paired decision with another ID are compared by what follows
// the decision ID, which is the leg and the attempt.
func TestCompareDecisionsOrderSetsOfPairedDecisionsIgnoreTheirIDPrefix(t *testing.T) {
	a := dec("dA", t0, map[instrument.ID]string{idx: "1"}, "-0-1", "-1-1")
	b := dec("dB", t0.Add(time.Second), map[instrument.ID]string{idx: "1"}, "-0-1", "-1-1")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()),
		monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift)
	b = dec("dB", t0.Add(time.Second), map[instrument.ID]string{idx: "1"}, "-0-1", "-1-2")
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()),
		monitor.DiffDecisionTimeShift, monitor.DiffTargetTimeShift, monitor.DiffOrderSetDiffers)
}

func TestCompareDecisionsRefusalsCompareByInstrumentAndCode(t *testing.T) {
	a := dec("d1", t0, map[instrument.ID]string{idx: "1"})
	a.Refusals = []runtime.Refused{{Instrument: idx, Code: risk.CodeOrderNotionalCap, Message: "notional 70000 above 50000"}}
	b := dec("d1", t0, map[instrument.ID]string{idx: "1"})
	// Different wording of the same refusal is not a difference.
	b.Refusals = []runtime.Refused{{Instrument: idx, Code: risk.CodeOrderNotionalCap, Message: "notional too large"}}
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()))
	// A different code, a different instrument, or no refusal is.
	b.Refusals = []runtime.Refused{{Instrument: idx, Code: risk.CodePriceCollar}}
	got := monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg())
	wantKinds(t, got, monitor.DiffRefusalsDiffer)
	if got[0].Replay != "["+string(idx)+"|order_notional_cap]" || got[0].Recorded != "["+string(idx)+"|price_collar]" {
		t.Fatalf("refusal difference = %+v", got[0])
	}
	b.Refusals = []runtime.Refused{{Instrument: sec, Code: risk.CodeOrderNotionalCap}}
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()), monitor.DiffRefusalsDiffer)
	b.Refusals = nil
	wantKinds(t, monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg()), monitor.DiffRefusalsDiffer)
}

func TestCompareDecisionsReportsEveryDifferenceOfOneDecision(t *testing.T) {
	a := dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "2"}, "-0-1")
	b := dec("d1", t0, map[instrument.ID]string{idx: "3"}, "-0-2")
	b.Targets.Reason = "other"
	b.Targets.Execution = runtime.ExecutionStyle{Kind: runtime.PassiveFirst}
	got := monitor.CompareDecisions([]runtime.Decision{a}, []runtime.Decision{b}, parityCfg())
	// Instruments first (sorted), then target time, execution, note, orders, refusals.
	wantKinds(t, got, monitor.DiffTargetDiffers, monitor.DiffTargetMissing, monitor.DiffExecutionDiffers, monitor.DiffNoteDiffers, monitor.DiffOrderSetDiffers)
}

// ---- fills ---------------------------------------------------------------------

func TestCompareFillsIdenticalAndIgnoredFields(t *testing.T) {
	a := fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.5", "6", t0)
	b := a
	// Venue trade IDs, venue order IDs and receive times belong to the venue
	// and the wall clock, not to the runtime's behaviour.
	b.TradeID, b.VenueOrderID, b.Received = "other", "v-other", t0.Add(time.Hour)
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg()))
}

func TestCompareFillsValues(t *testing.T) {
	a := fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.5", "6", t0)

	b := a
	b.Price = d("60000.01")
	got := monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg())
	wantKinds(t, got, monitor.DiffFillPriceDiffers)
	if got[0].Key != "d1-0-1#1" || got[0].Instrument != idx || got[0].Replay != "60000" || got[0].Recorded != "60000.01" {
		t.Fatalf("price difference = %+v", got[0])
	}

	b = a
	b.Size = d("0.499")
	got = monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg())
	wantKinds(t, got, monitor.DiffFillSizeDiffers)
	if got[0].Replay != "0.5" || got[0].Recorded != "0.499" {
		t.Fatalf("size difference = %+v", got[0])
	}

	b = a
	b.Fee = usd("6.0001")
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg()), monitor.DiffFillFeeDiffers)
	// A fee of the same value in another asset is a different fee.
	b = a
	b.Fee.Asset = "BNB"
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg()), monitor.DiffFillFeeDiffers)
	// A rebate is not a charge.
	b = a
	b.Fee = usd("-6")
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg()), monitor.DiffFillFeeDiffers)

	// All three at once, in the order price, size, fee.
	b = a
	b.Price, b.Size, b.Fee = d("1"), d("2"), usd("3")
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg()),
		monitor.DiffFillPriceDiffers, monitor.DiffFillSizeDiffers, monitor.DiffFillFeeDiffers)
}

func TestCompareFillsAttributes(t *testing.T) {
	a := fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.5", "6", t0)
	tests := map[string]func(*order.Fill){
		"side":      func(f *order.Fill) { f.Side = order.Sell },
		"liquidity": func(f *order.Fill) { f.Liquidity = order.Maker },
		"kind":      func(f *order.Fill) { f.Kind = order.LiquidationFill },
		"instrument": func(f *order.Fill) {
			f.Instrument = sec
		},
	}
	for name, mut := range tests {
		b := a
		mut(&b)
		got := monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg())
		if len(got) != 1 || got[0].Kind != monitor.DiffFillAttributeDiffers {
			t.Fatalf("%s: differences = %+v", name, got)
		}
	}
	b := a
	b.Side, b.Liquidity = order.Sell, order.Maker
	got := monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, parityCfg())
	if got[0].Replay != "replay/recorded: side buy/sell, liquidity taker/maker" {
		t.Fatalf("attribute difference = %q", got[0].Replay)
	}
}

func TestCompareFillsTimeTolerance(t *testing.T) {
	cfg := parityCfg()
	a := fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.5", "6", t0)
	b := a
	b.Exchange = t0.Add(time.Millisecond)
	got := monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, cfg)
	wantKinds(t, got, monitor.DiffFillTimeShift)
	if got[0].Replay != "2026-10-01T00:00:00Z" || got[0].Recorded != "2026-10-01T00:00:00.001Z" {
		t.Fatalf("time shift = %+v", got[0])
	}
	cfg.FillTimeTolerance = monitor.Duration(time.Millisecond)
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, cfg))
	b.Exchange = t0.Add(time.Millisecond + 1)
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, cfg), monitor.DiffFillTimeShift)
	// Earlier is a shift too.
	b.Exchange = t0.Add(-time.Second)
	wantKinds(t, monitor.CompareFills([]order.Fill{a}, []order.Fill{b}, cfg), monitor.DiffFillTimeShift)
}

func TestCompareFillsMissingAndExtra(t *testing.T) {
	f1 := fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.5", "6", t0)
	f2 := fill("d2-0-1", "t2", sec, order.Sell, "2500", "2", "2", t0.Add(time.Hour))
	got := monitor.CompareFills([]order.Fill{f1, f2}, []order.Fill{f1}, parityCfg())
	wantKinds(t, got, monitor.DiffFillMissing)
	if got[0].Key != "d2-0-1#1" || got[0].Instrument != sec || got[0].Replay != "sell 2 @ 2500" {
		t.Fatalf("missing fill = %+v", got[0])
	}
	got = monitor.CompareFills([]order.Fill{f1}, []order.Fill{f1, f2}, parityCfg())
	wantKinds(t, got, monitor.DiffFillExtra)
	if got[0].Key != "d2-0-1#1" || got[0].Recorded != "sell 2 @ 2500" {
		t.Fatalf("extra fill = %+v", got[0])
	}
}

// The n-th fill of an order is compared with the n-th fill of the same order,
// so a partial fill that went missing shows as one missing fill, not as
// differences in every later one.
func TestCompareFillsPartialFillsAreMatchedByOrdinal(t *testing.T) {
	p1 := fill("d1-0-1", "t1", idx, order.Buy, "60000", "0.2", "2", t0)
	p2 := fill("d1-0-1", "t2", idx, order.Buy, "60001", "0.3", "3", t0.Add(time.Second))
	wantKinds(t, monitor.CompareFills([]order.Fill{p1, p2}, []order.Fill{p1, p2}, parityCfg()))

	got := monitor.CompareFills([]order.Fill{p1, p2}, []order.Fill{p1}, parityCfg())
	wantKinds(t, got, monitor.DiffFillMissing)
	if got[0].Key != "d1-0-1#2" {
		t.Fatalf("missing partial fill = %+v", got[0])
	}
	q2 := p2
	q2.Price = d("60005")
	got = monitor.CompareFills([]order.Fill{p1, p2}, []order.Fill{p1, q2}, parityCfg())
	wantKinds(t, got, monitor.DiffFillPriceDiffers)
	if got[0].Key != "d1-0-1#2" {
		t.Fatalf("price difference on the second fill = %+v", got[0])
	}
}

func TestCompareFillsVenueInitiatedFillsAreKeyedByKindAndInstrument(t *testing.T) {
	liq := order.Fill{Kind: order.LiquidationFill, TradeID: "x1", Instrument: idx, Side: order.Sell, Price: d("50000"), Size: d("1"), Fee: usd("10"), Exchange: t0}
	liq2 := liq
	liq2.TradeID, liq2.Price = "x2", d("49000")
	// Same fills in the same order: clean, even though they carry no client ID.
	wantKinds(t, monitor.CompareFills([]order.Fill{liq, liq2}, []order.Fill{liq, liq2}, parityCfg()))
	// A recorded liquidation at another price is reported under its key.
	rec := liq
	rec.Price = d("50001")
	got := monitor.CompareFills([]order.Fill{liq}, []order.Fill{rec}, parityCfg())
	wantKinds(t, got, monitor.DiffFillPriceDiffers)
	if got[0].Key != "liquidation:"+string(idx)+"#1" {
		t.Fatalf("key = %q", got[0].Key)
	}
	// A venue trade with no client ID is keyed "trade:<instrument>".
	odd := fill("", "x3", idx, order.Buy, "1", "1", "0", t0)
	got = monitor.CompareFills([]order.Fill{odd}, nil, parityCfg())
	if got[0].Key != "trade:"+string(idx)+"#1" {
		t.Fatalf("key = %q", got[0].Key)
	}
}

// ---- Parity, with explanations ---------------------------------------------------

func TestParityReportsAndCountsEveryDifference(t *testing.T) {
	replay := []runtime.Decision{dec("d1", t0, map[instrument.ID]string{idx: "1"}, "-0-1"), dec("d2", t0.Add(time.Hour), map[instrument.ID]string{idx: "2"})}
	recorded := []runtime.Decision{dec("d1", t0, map[instrument.ID]string{idx: "1.5"}, "-0-1")}
	fa := fill("d1-0-1", "t1", idx, order.Buy, "60000", "1", "6", t0)
	fb := fa
	fb.Price = d("60010")
	rep, err := monitor.Parity(monitor.ParityInput{ReplayDecisions: replay, RecordedDecisions: recorded, ReplayFills: []order.Fill{fa}, RecordedFills: []order.Fill{fb}}, parityCfg())
	if err != nil {
		t.Fatal(err)
	}
	// Decision differences first, then fills.
	wantKinds(t, rep.Differences, monitor.DiffTargetDiffers, monitor.DiffDecisionMissing, monitor.DiffFillPriceDiffers)
	if rep.Unexplained != 3 || rep.Clean() {
		t.Fatalf("report = %+v", rep)
	}
}

func TestParityExplanations(t *testing.T) {
	replay := []runtime.Decision{dec("d1", t0, map[instrument.ID]string{idx: "1", sec: "2"})}
	recorded := []runtime.Decision{dec("d1", t0, map[instrument.ID]string{idx: "1.5", sec: "3"})}
	in := monitor.ParityInput{ReplayDecisions: replay, RecordedDecisions: recorded}

	// An explanation for one instrument excuses that instrument only.
	in.Explanations = []monitor.Explanation{{Kind: monitor.DiffTargetDiffers, Key: "d1", Instrument: idx, Why: "venue minimum size rounded the target"}}
	rep, err := monitor.Parity(in, parityCfg())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Differences) != 2 || rep.Unexplained != 1 || rep.Clean() {
		t.Fatalf("report = %+v", rep)
	}
	if !rep.Differences[0].Explained || rep.Differences[0].Why != "venue minimum size rounded the target" || rep.Differences[1].Explained {
		t.Fatalf("differences = %+v", rep.Differences)
	}

	// Without an instrument, an explanation covers every instrument of that kind and key.
	in.Explanations = []monitor.Explanation{{Kind: monitor.DiffTargetDiffers, Key: "d1", Why: "known rounding defect, tracked"}}
	rep, _ = monitor.Parity(in, parityCfg())
	if rep.Unexplained != 0 || !rep.Clean() || len(rep.Differences) != 2 {
		t.Fatalf("report = %+v", rep)
	}

	// An explanation of the wrong kind or key excuses nothing and is stale.
	in.Explanations = []monitor.Explanation{{Kind: monitor.DiffTargetMissing, Key: "d1", Why: "x"}, {Kind: monitor.DiffTargetDiffers, Key: "d9", Why: "y"}}
	rep, _ = monitor.Parity(in, parityCfg())
	if rep.Unexplained != 2 || len(rep.StaleExplanations) != 2 || rep.Clean() {
		t.Fatalf("report = %+v", rep)
	}
}

// A waiver cannot outlive the defect it excuses: an explanation that matches
// nothing keeps parity from being clean.
func TestParityStaleExplanationKeepsParityUnclean(t *testing.T) {
	ds := []runtime.Decision{dec("d1", t0, map[instrument.ID]string{idx: "1"})}
	rep, err := monitor.Parity(monitor.ParityInput{ReplayDecisions: ds, RecordedDecisions: ds,
		Explanations: []monitor.Explanation{{Kind: monitor.DiffFillPriceDiffers, Key: "d1-0-1#1", Why: "fixed since"}}}, parityCfg())
	if err != nil {
		t.Fatal(err)
	}
	if rep.Unexplained != 0 || len(rep.StaleExplanations) != 1 || rep.Clean() {
		t.Fatalf("report = %+v", rep)
	}
}

func TestParityRejectsBadInput(t *testing.T) {
	_, err := monitor.Parity(monitor.ParityInput{Explanations: []monitor.Explanation{{Kind: monitor.DiffTargetDiffers, Key: "d1", Why: "  "}}}, parityCfg())
	if !errors.Is(err, monitor.ErrInvalidInput) {
		t.Fatalf("blank reason: error %v, want ErrInvalidInput", err)
	}
	_, err = monitor.Parity(monitor.ParityInput{Explanations: []monitor.Explanation{{Key: "d1", Why: "x"}}}, parityCfg())
	if !errors.Is(err, monitor.ErrInvalidInput) {
		t.Fatalf("no kind: error %v, want ErrInvalidInput", err)
	}
	_, err = monitor.Parity(monitor.ParityInput{Explanations: []monitor.Explanation{{Kind: monitor.DiffTargetDiffers, Why: "x"}}}, parityCfg())
	if !errors.Is(err, monitor.ErrInvalidInput) {
		t.Fatalf("no key: error %v, want ErrInvalidInput", err)
	}
	cfg := parityCfg()
	cfg.DecisionTimeTolerance = -1
	_, err = monitor.Parity(monitor.ParityInput{}, cfg)
	if !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Fatalf("negative tolerance: error %v, want ErrInvalidConfig", err)
	}
}
