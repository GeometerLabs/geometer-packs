package monitor

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/runtime"
)

// ParityConfig sets how streams are matched and how much timing slack is
// accepted. Values, sizes, fees and sets are never given slack: the shadow
// engine runs the same runtime as the backtest on the same events, so any
// difference in them is a defect to explain, not noise to tolerate.
type ParityConfig struct {
	// DecisionTimeTolerance is the largest difference between the times of a
	// replayed decision and its recorded counterpart that is not reported.
	DecisionTimeTolerance Duration `json:"decision_time_tolerance"`
	// DecisionMatchWindow is how far apart in time two decisions with
	// different IDs may be and still be paired as "the same decision, shifted"
	// rather than reported as one missing and one extra. It diagnoses; it
	// never excuses.
	DecisionMatchWindow Duration `json:"decision_match_window"`
	// FillTimeTolerance is the largest difference between the exchange times of
	// the replayed and recorded fill that is not reported.
	FillTimeTolerance Duration `json:"fill_time_tolerance"`
}

// Validate implements part of Thresholds.Validate.
func (c ParityConfig) Validate() error {
	return check("parity",
		rule{"decision_time_tolerance", c.DecisionTimeTolerance >= 0, "not negative"},
		rule{"decision_match_window", c.DecisionMatchWindow >= c.DecisionTimeTolerance, "at least decision_time_tolerance"},
		rule{"fill_time_tolerance", c.FillTimeTolerance >= 0, "not negative"},
	)
}

// DiffKind is the type of one parity difference. The strings are stable.
type DiffKind string

// Difference kinds.
const (
	// DiffDecisionMissing: the replay made a decision the recording lacks.
	DiffDecisionMissing DiffKind = "decision_missing"
	// DiffDecisionExtra: the recording holds a decision the replay did not make.
	DiffDecisionExtra DiffKind = "decision_extra"
	// DiffDecisionDuplicate: an ID appears twice in one stream.
	DiffDecisionDuplicate DiffKind = "decision_duplicate"
	// DiffDecisionIDDiffers: two decisions at the same instant carry
	// different IDs (the strategy name or the sequence differs).
	DiffDecisionIDDiffers DiffKind = "decision_id_differs"
	// DiffDecisionTimeShift: a decision exists in both streams but its time
	// differs by more than the tolerance. A decision ID hashes the decision
	// time, so a shifted decision usually has a different ID; it is found by
	// pairing the unmatched decisions inside DecisionMatchWindow.
	DiffDecisionTimeShift DiffKind = "decision_time_shift"
	// DiffTargetMissing: the replay's targets name an instrument the
	// recording's do not. (An absent instrument means "unchanged", which is
	// not the same as a zero target.)
	DiffTargetMissing DiffKind = "target_missing"
	// DiffTargetExtra: the recording's targets name an instrument the replay's
	// do not.
	DiffTargetExtra DiffKind = "target_extra"
	// DiffTargetDiffers: both name the instrument with different quantities.
	DiffTargetDiffers DiffKind = "target_differs"
	// DiffTargetTimeShift: Targets.At differs by more than the tolerance.
	DiffTargetTimeShift DiffKind = "target_time_shift"
	// DiffExecutionDiffers: the execution style differs.
	DiffExecutionDiffers DiffKind = "execution_style_differs"
	// DiffNoteDiffers: the targets' machine-readable reason differs.
	DiffNoteDiffers DiffKind = "target_note_differs"
	// DiffOrderSetDiffers: the decision produced different orders.
	DiffOrderSetDiffers DiffKind = "order_set_differs"
	// DiffRefusalsDiffer: the risk gate refused different orders (compared by
	// instrument and code, not message text).
	DiffRefusalsDiffer DiffKind = "refusals_differ"

	// DiffFillMissing: the replay produced a fill the recording lacks.
	DiffFillMissing DiffKind = "fill_missing"
	// DiffFillExtra: the recording holds a fill the replay did not produce.
	DiffFillExtra DiffKind = "fill_extra"
	// DiffFillPriceDiffers, DiffFillSizeDiffers and DiffFillFeeDiffers: the
	// values differ exactly (fees by asset as well as value).
	DiffFillPriceDiffers DiffKind = "fill_price_differs"
	DiffFillSizeDiffers  DiffKind = "fill_size_differs"
	DiffFillFeeDiffers   DiffKind = "fill_fee_differs"
	// DiffFillAttributeDiffers: instrument, side, liquidity or kind differs.
	DiffFillAttributeDiffers DiffKind = "fill_attribute_differs"
	// DiffFillTimeShift: the exchange time differs by more than the tolerance.
	DiffFillTimeShift DiffKind = "fill_time_shift"
)

// Difference is one way the recording departs from the replay. Replay and
// Recorded show the two values as text.
type Difference struct {
	Kind DiffKind `json:"kind"`
	// Key is the replayed decision's ID (the recorded one for an extra
	// decision), or the fill's key: its client ID and ordinal ("c1#2"), or for
	// venue-initiated fills their kind and instrument ("liquidation:X#1").
	Key        string        `json:"key"`
	Instrument instrument.ID `json:"instrument,omitempty"`
	Replay     string        `json:"replay,omitempty"`
	Recorded   string        `json:"recorded,omitempty"`
	// Explained and Why are set when a matching Explanation was supplied.
	Explained bool   `json:"explained,omitempty"`
	Why       string `json:"why,omitempty"`
}

// Explanation accounts for a known difference. It names the difference by
// kind and key (and instrument, when the difference has one and the
// explanation is meant for one instrument only) and must say why. An
// explanation that matches no difference is reported as stale and keeps
// parity from being clean, so waivers cannot outlive the defect they excuse.
type Explanation struct {
	Kind       DiffKind      `json:"kind"`
	Key        string        `json:"key"`
	Instrument instrument.ID `json:"instrument,omitempty"`
	Why        string        `json:"why"`
}

func (e Explanation) matches(d Difference) bool {
	return e.Kind == d.Kind && e.Key == d.Key && (e.Instrument == "" || e.Instrument == d.Instrument)
}

// ParityInput holds the streams to compare. Replay is the backtest run over
// the recorded events; Recorded is what the shadow (or live) engine
// produced. Fills are compared only when either stream has any, so decision
// parity can be checked alone where fills legitimately differ (paper, live).
type ParityInput struct {
	ReplayDecisions   []runtime.Decision
	RecordedDecisions []runtime.Decision
	ReplayFills       []order.Fill
	RecordedFills     []order.Fill
	Explanations      []Explanation
}

// ParityReport is the result of a comparison.
type ParityReport struct {
	// Decisions and Fills count the replay's entries.
	Decisions int `json:"decisions"`
	Fills     int `json:"fills"`
	// Differences lists every difference in a fixed order: repeated decision
	// IDs (the recording's, then the replay's), the replayed decisions in
	// replay order with the differences of each in a fixed order, the
	// recording's extra decisions, then fills the same way.
	Differences []Difference `json:"differences"`
	// Unexplained counts the differences no Explanation accounts for.
	Unexplained int `json:"unexplained"`
	// StaleExplanations lists explanations that matched nothing.
	StaleExplanations []Explanation `json:"stale_explanations,omitempty"`
}

// Clean reports whether parity holds: no unexplained difference and no stale
// explanation.
func (r ParityReport) Clean() bool { return r.Unexplained == 0 && len(r.StaleExplanations) == 0 }

// Parity compares the streams and reports every difference.
func Parity(in ParityInput, cfg ParityConfig) (ParityReport, error) {
	if err := cfg.Validate(); err != nil {
		return ParityReport{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	for i, e := range in.Explanations {
		if e.Kind == "" || e.Key == "" || strings.TrimSpace(e.Why) == "" {
			return ParityReport{}, invalid("explanation %d needs a kind, a key and a reason", i)
		}
	}
	diffs := CompareDecisions(in.ReplayDecisions, in.RecordedDecisions, cfg)
	diffs = append(diffs, CompareFills(in.ReplayFills, in.RecordedFills, cfg)...)

	used := make([]bool, len(in.Explanations))
	rep := ParityReport{Decisions: len(in.ReplayDecisions), Fills: len(in.ReplayFills), Differences: diffs}
	if rep.Differences == nil {
		rep.Differences = []Difference{}
	}
	for i := range rep.Differences {
		d := &rep.Differences[i]
		for j, e := range in.Explanations {
			if e.matches(*d) {
				d.Explained, d.Why = true, e.Why
				used[j] = true
				break
			}
		}
		if !d.Explained {
			rep.Unexplained++
		}
	}
	for j, e := range in.Explanations {
		if !used[j] {
			rep.StaleExplanations = append(rep.StaleExplanations, e)
		}
	}
	return rep, nil
}

func absDur(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// CompareDecisions reports every difference between the replayed and the
// recorded decisions.
//
// Matching: decisions are matched by ID first. The decisions left over are
// then paired in replay order with the nearest unused recorded one within
// cfg.DecisionMatchWindow, because an ID hashes the decision time and so a
// decision at a different time has a different ID. A pair with a time
// difference above the tolerance is a DiffDecisionTimeShift; a pair at the
// same instant with different IDs is a DiffDecisionIDDiffers; a pair within
// the tolerance but not at the same instant is accepted. Whatever is left is
// missing or extra. Every matched or paired decision then has its targets,
// execution style, note, order set and refusals compared. A repeated ID is
// reported first, and only its first occurrence takes part in the matching.
func CompareDecisions(replay, recorded []runtime.Decision, cfg ParityConfig) []Difference {
	var out []Difference
	tol := cfg.DecisionTimeTolerance.Std()

	// First occurrences by ID; later ones are duplicates.
	firstRecorded := map[string]int{}
	for j, d := range recorded {
		if _, dup := firstRecorded[d.ID]; dup {
			out = append(out, Difference{Kind: DiffDecisionDuplicate, Key: d.ID, Recorded: "repeated in the recording"})
			continue
		}
		firstRecorded[d.ID] = j
	}
	seen := map[string]bool{}
	var replayIdx []int // indexes of first occurrences
	for i, d := range replay {
		if seen[d.ID] {
			out = append(out, Difference{Kind: DiffDecisionDuplicate, Key: d.ID, Replay: "repeated in the replay"})
			continue
		}
		seen[d.ID] = true
		replayIdx = append(replayIdx, i)
	}

	partner := map[int]int{} // replay index -> recorded index
	usedRecorded := map[int]bool{}
	var leftReplay []int
	for _, i := range replayIdx {
		if j, ok := firstRecorded[replay[i].ID]; ok {
			partner[i] = j
			usedRecorded[j] = true
		} else {
			leftReplay = append(leftReplay, i)
		}
	}
	var leftRecorded []int
	recIdx := make([]int, 0, len(firstRecorded))
	for _, j := range firstRecorded {
		recIdx = append(recIdx, j)
	}
	sort.Ints(recIdx)
	for _, j := range recIdx {
		if !usedRecorded[j] {
			leftRecorded = append(leftRecorded, j)
		}
	}
	window := cfg.DecisionMatchWindow.Std()
	paired := map[int]bool{}
	for _, i := range leftReplay {
		best, bestGap := -1, time.Duration(0)
		for _, j := range leftRecorded {
			if paired[j] {
				continue
			}
			gap := absDur(recorded[j].At.Sub(replay[i].At))
			if gap > window {
				continue
			}
			if best < 0 || gap < bestGap {
				best, bestGap = j, gap
			}
		}
		if best >= 0 {
			partner[i] = best
			paired[best] = true
		}
	}

	for _, i := range replayIdx {
		e := replay[i]
		j, ok := partner[i]
		if !ok {
			out = append(out, Difference{Kind: DiffDecisionMissing, Key: e.ID, Replay: stamp(e.At)})
			continue
		}
		r := recorded[j]
		sameID := e.ID == r.ID
		if !sameID {
			gap := absDur(r.At.Sub(e.At))
			switch {
			case gap > tol:
				out = append(out, Difference{Kind: DiffDecisionTimeShift, Key: e.ID,
					Replay: stamp(e.At) + " (id " + e.ID + ")", Recorded: stamp(r.At) + " (id " + r.ID + ")"})
			case gap == 0:
				out = append(out, Difference{Kind: DiffDecisionIDDiffers, Key: e.ID, Replay: e.ID, Recorded: r.ID})
			}
		} else if gap := absDur(r.At.Sub(e.At)); gap > tol {
			out = append(out, Difference{Kind: DiffDecisionTimeShift, Key: e.ID, Replay: stamp(e.At), Recorded: stamp(r.At)})
		}
		out = append(out, compareDecision(e, r, sameID, tol)...)
	}
	for _, j := range leftRecorded {
		if !paired[j] {
			out = append(out, Difference{Kind: DiffDecisionExtra, Key: recorded[j].ID, Recorded: stamp(recorded[j].At)})
		}
	}
	return out
}

// compareDecision compares the content of two decisions already matched.
// When their IDs differ, client IDs are compared by what follows the
// decision ID, which is the leg and attempt the engine appends.
func compareDecision(e, r runtime.Decision, sameID bool, tol time.Duration) []Difference {
	var out []Difference
	key := e.ID
	add := func(k DiffKind, inst instrument.ID, replay, recorded string) {
		out = append(out, Difference{Kind: k, Key: key, Instrument: inst, Replay: replay, Recorded: recorded})
	}

	ids := map[instrument.ID]bool{}
	for id := range e.Targets.Positions {
		ids[id] = true
	}
	for id := range r.Targets.Positions {
		ids[id] = true
	}
	sorted := make([]instrument.ID, 0, len(ids))
	for id := range ids {
		sorted = append(sorted, id)
	}
	slices.Sort(sorted)
	for _, id := range sorted {
		q1, in1 := e.Targets.Positions[id]
		q2, in2 := r.Targets.Positions[id]
		switch {
		case in1 && !in2:
			add(DiffTargetMissing, id, q1.String(), "absent")
		case !in1 && in2:
			add(DiffTargetExtra, id, "absent", q2.String())
		case !q1.Equal(q2):
			add(DiffTargetDiffers, id, q1.String(), q2.String())
		}
	}
	if absDur(r.Targets.At.Sub(e.Targets.At)) > tol {
		add(DiffTargetTimeShift, "", stamp(e.Targets.At), stamp(r.Targets.At))
	}
	if e.Targets.Execution != r.Targets.Execution {
		add(DiffExecutionDiffers, "", styleText(e.Targets.Execution), styleText(r.Targets.Execution))
	}
	if e.Targets.Reason != r.Targets.Reason {
		add(DiffNoteDiffers, "", e.Targets.Reason, r.Targets.Reason)
	}

	orderKeys := func(d runtime.Decision) []string {
		keys := make([]string, 0, len(d.Orders))
		for _, c := range d.Orders {
			s := string(c)
			if !sameID {
				s = strings.TrimPrefix(s, d.ID)
			}
			keys = append(keys, s)
		}
		slices.Sort(keys)
		return keys
	}
	if a, b := orderKeys(e), orderKeys(r); !slices.Equal(a, b) {
		add(DiffOrderSetDiffers, "", "["+strings.Join(a, " ")+"]", "["+strings.Join(b, " ")+"]")
	}

	refusalKeys := func(d runtime.Decision) []string {
		keys := make([]string, 0, len(d.Refusals))
		for _, f := range d.Refusals {
			keys = append(keys, string(f.Instrument)+"|"+string(f.Code))
		}
		slices.Sort(keys)
		return keys
	}
	if a, b := refusalKeys(e), refusalKeys(r); !slices.Equal(a, b) {
		add(DiffRefusalsDiffer, "", "["+strings.Join(a, " ")+"]", "["+strings.Join(b, " ")+"]")
	}
	return out
}

func styleText(s runtime.ExecutionStyle) string {
	if s.MaxWait == 0 {
		return string(s.Kind)
	}
	return string(s.Kind) + "/" + s.MaxWait.String()
}

// fillKeys returns the key of each fill: its client ID, or for a
// venue-initiated fill (which has none) its kind and instrument, followed by
// the ordinal of the fill among those with the same key, in stream order.
func fillKeys(fills []order.Fill) []string {
	count := map[string]int{}
	keys := make([]string, len(fills))
	for i, f := range fills {
		base := string(f.ClientID)
		if base == "" {
			kind := string(f.Kind)
			if kind == "" {
				kind = "trade"
			}
			base = kind + ":" + string(f.Instrument)
		}
		count[base]++
		keys[i] = fmt.Sprintf("%s#%d", base, count[base])
	}
	return keys
}

// CompareFills reports every difference between the replayed and the
// recorded fills. Fills are matched by key (see Difference.Key), so the
// n-th fill of an order is compared with the n-th fill of the same order.
// Venue trade IDs, venue order IDs and receive times are not compared: they
// belong to the venue and the wall clock, not to the runtime's behaviour.
func CompareFills(replay, recorded []order.Fill, cfg ParityConfig) []Difference {
	var out []Difference
	tol := cfg.FillTimeTolerance.Std()
	rk, ck := fillKeys(replay), fillKeys(recorded)
	byKey := make(map[string]int, len(recorded))
	for j, k := range ck {
		byKey[k] = j
	}
	matched := make(map[int]bool, len(recorded))
	for i, e := range replay {
		j, ok := byKey[rk[i]]
		if !ok {
			out = append(out, Difference{Kind: DiffFillMissing, Key: rk[i], Instrument: e.Instrument,
				Replay: fmt.Sprintf("%s %s @ %s", e.Side, e.Size, e.Price)})
			continue
		}
		matched[j] = true
		r := recorded[j]
		add := func(k DiffKind, replayText, recordedText string) {
			out = append(out, Difference{Kind: k, Key: rk[i], Instrument: e.Instrument, Replay: replayText, Recorded: recordedText})
		}
		var attrs []string
		if e.Instrument != r.Instrument {
			attrs = append(attrs, fmt.Sprintf("instrument %s/%s", e.Instrument, r.Instrument))
		}
		if e.Side != r.Side {
			attrs = append(attrs, fmt.Sprintf("side %s/%s", e.Side, r.Side))
		}
		if e.Liquidity != r.Liquidity {
			attrs = append(attrs, fmt.Sprintf("liquidity %s/%s", e.Liquidity, r.Liquidity))
		}
		if e.Kind != r.Kind {
			attrs = append(attrs, fmt.Sprintf("kind %q/%q", e.Kind, r.Kind))
		}
		if len(attrs) > 0 {
			add(DiffFillAttributeDiffers, "replay/recorded: "+strings.Join(attrs, ", "), "")
		}
		if !e.Price.Equal(r.Price) {
			add(DiffFillPriceDiffers, e.Price.String(), r.Price.String())
		}
		if !e.Size.Equal(r.Size) {
			add(DiffFillSizeDiffers, e.Size.String(), r.Size.String())
		}
		if !e.Fee.Equal(r.Fee) {
			add(DiffFillFeeDiffers, e.Fee.String(), r.Fee.String())
		}
		if absDur(r.Exchange.Sub(e.Exchange)) > tol {
			add(DiffFillTimeShift, stamp(e.Exchange), stamp(r.Exchange))
		}
	}
	for j, r := range recorded {
		if !matched[j] {
			out = append(out, Difference{Kind: DiffFillExtra, Key: ck[j], Instrument: r.Instrument,
				Recorded: fmt.Sprintf("%s %s @ %s", r.Side, r.Size, r.Price)})
		}
	}
	return out
}
