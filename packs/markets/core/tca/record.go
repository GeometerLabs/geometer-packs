// From fairstake/trader/pkg/tca/record.go, 6 Dec 2026; changes: moved into
// core/tca, replaced external eventoutbox/models imports with pure stdlib
// SHA-256 deterministic RecordID, added Currency, TradeDate, FillCount, and
// ExpectedChild extraction for contract-note reconciliation.
package tca

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"
)

// RecordSchemaVersion is the version of Record's JSON representation.
const RecordSchemaVersion = 1

// Fidelity says how realistic the fill behind a record is.
type Fidelity string

const (
	FidelityLive       Fidelity = "live"        // a real broker fill
	FidelityPaperQuote Fidelity = "paper_quote" // paper, opposite-side quote
	FidelityPaperDepth Fidelity = "paper_depth" // paper, walked recorded depth
	FidelityIndicative Fidelity = "indicative"  // paper at LTP/mid: no cost evidence
)

// Valid reports whether f is a known fidelity.
func (f Fidelity) Valid() bool {
	switch f {
	case FidelityLive, FidelityPaperQuote, FidelityPaperDepth, FidelityIndicative:
		return true
	}
	return false
}

// ChargesBasis says what the record's explicit charges rest on.
type ChargesBasis string

const (
	// BasisRateCard: the calculator's figure for the actual child order, not
	// yet checked against a contract note.
	BasisRateCard ChargesBasis = "rate_card"
	// BasisContractNote: reconciled against the broker's contract note.
	BasisContractNote ChargesBasis = "contract_note"
)

// Reconciliation states of a record.
const (
	ReconNoNote        = "no_note"        // no contract note has arrived; charges are from the rate card
	ReconMatched       = "matched"        // a note matched and every line is within tolerance
	ReconBreached      = "breached"       // a note matched and a line exceeds tolerance
	ReconNotComparable = "not_comparable" // a note lists orders absent from the recorded ledger
)

// Lineage ties the record to the decision and orders it measures.
type Lineage struct {
	EvidenceID           string `json:"evidence_id,omitempty"`
	DecisionID           string `json:"decision_id,omitempty"`
	ExecutionPlanID      string `json:"execution_plan_id,omitempty"`
	OrderID              string `json:"order_id"`
	StructureExecutionID string `json:"structure_execution_id,omitempty"`
	ChildOrderID         string `json:"child_order_id"`
	BrokerOrderID        string `json:"broker_order_id,omitempty"`
}

// Times are the moments of a child order's life. A nil time is unknown and
// the reason is in Missing.
type Times struct {
	Decision  *time.Time        `json:"decision"`
	Approval  *time.Time        `json:"approval"`
	Received  *time.Time        `json:"received"`
	Sent      *time.Time        `json:"sent"`
	Ack       *time.Time        `json:"ack"`
	FirstFill *time.Time        `json:"first_fill"`
	LastFill  *time.Time        `json:"last_fill"`
	Cancel    *time.Time        `json:"cancel"`
	Missing   map[string]string `json:"missing,omitempty"`
}

// ChargesPart is the charges section of a record.
type ChargesPart struct {
	Basis        ChargesBasis       `json:"basis"`
	Child        *ChildCharges      `json:"child,omitempty"`
	Settlement   *SettlementCharges `json:"settlement,omitempty"`
	TotalPaise   *int64             `json:"total_paise"`
	UnknownWhy   string             `json:"unknown_reason,omitempty"`
	RateCardNote string             `json:"rate_card_version,omitempty"`
}

// ReconciliationPart is the contract-note section of a record.
type ReconciliationPart struct {
	State           string      `json:"state"`
	NoteKey         string      `json:"note_key,omitempty"`
	NoteVersion     int         `json:"note_version,omitempty"`
	TotalErrorPaise *int64      `json:"total_error_paise"`
	Lines           []LineError `json:"lines,omitempty"`
	TolerancePaise  int64       `json:"tolerance_paise"`
}

// Record is one version of the execution-quality observation of one executed
// (or cancelled, or partly filled) child order. A record is never edited: a
// correction is a new Version with Supersedes set and a reason.
type Record struct {
	SchemaVersion    int      `json:"schema_version"`
	RecordID         string   `json:"record_id"`
	Version          int      `json:"version"`
	Supersedes       *string  `json:"supersedes"`
	CorrectionReason string   `json:"correction_reason,omitempty"`
	UserID           string   `json:"user_id"`
	Lineage          Lineage  `json:"lineage"`
	Fidelity         Fidelity `json:"fidelity"`

	Route        Route    `json:"route"`
	Broker       string   `json:"broker"`
	PlanID       string   `json:"plan_id,omitempty"`
	Currency     string   `json:"currency,omitempty"`
	TradeDate    string   `json:"trade_date,omitempty"`
	Symbol       string   `json:"symbol"`
	Segment      Segment  `json:"segment"`
	Side         Side     `json:"side"`
	Status       string   `json:"status"`
	OrderedUnits int      `json:"ordered_units"`
	FilledUnits  int      `json:"filled_units"`
	FillCount    int      `json:"fill_count,omitempty"`
	AvgFillPrice *float64 `json:"avg_fill_price"`

	Arrival  Benchmark `json:"arrival_quote"`
	Decision Benchmark `json:"decision_quote"`
	End      Benchmark `json:"end_quote"`
	// OpportunityEndAt is the end time declared when the order was received.
	OpportunityEndAt *time.Time `json:"opportunity_end_at"`
	Times            Times      `json:"timestamps"`

	Shortfall      Shortfall          `json:"shortfall"`
	Charges        ChargesPart        `json:"charges"`
	Reconciliation ReconciliationPart `json:"reconciliation"`

	GeneratedAt time.Time `json:"generated_at"`
}

// ExpectedChild extracts an ExpectedChild suitable for Reconcile from r.
func (r Record) ExpectedChild() ExpectedChild {
	lines := map[string]int64{}
	if r.Charges.Child != nil {
		for _, l := range r.Charges.Child.Lines {
			lines[l.Code] += l.AmountMinor
		}
	}
	if r.Charges.Settlement != nil {
		for _, l := range r.Charges.Settlement.Lines {
			lines[l.Code] += l.AmountMinor
		}
	}
	if len(lines) == 0 && r.Charges.TotalPaise != nil {
		lines["charges"] = *r.Charges.TotalPaise
	}
	avg := 0.0
	if r.AvgFillPrice != nil {
		avg = *r.AvgFillPrice
	}
	return ExpectedChild{
		ChildID:       r.Lineage.ChildOrderID,
		Broker:        r.Broker,
		BrokerOrderID: r.Lineage.BrokerOrderID,
		TradeDate:     r.TradeDate,
		Currency:      normalizeCurrency(r.Currency),
		Segment:       r.Segment,
		Side:          r.Side,
		Qty:           r.FilledUnits,
		AvgPrice:      avg,
		Lines:         lines,
	}
}

// Facts is everything Assemble needs about one child order.
type Facts struct {
	UserID, OrderID, StructureExecutionID, ChildID, BrokerOrderID string
	DecisionID, ExecutionPlanID, EvidenceID                       string
	Broker                                                        string
	Route                                                         Route
	RouteKnown                                                    bool
	PlanID                                                        string
	PlanKnown                                                     bool
	Currency                                                      string
	TradeDate                                                     string
	Symbol                                                        string
	Segment                                                       Segment
	Side                                                          Side
	Status                                                        string
	OrderedUnits                                                  int
	Fills                                                         []Fill
	Arrival, Decision, End                                        Benchmark
	EndAt                                                         *time.Time
	Times                                                         Times
	Settlement                                                    *Settlement
	Fidelity                                                      Fidelity
	Pricer                                                        ChargePricer
	// Note is the matched contract note comparison, nil when none arrived.
	Note *NoteMatch
	// NoteSingleChildActualPaise is the note's printed total when the note
	// lists this child alone, so the note's figure is the child's.
	NoteSingleChildActualPaise *int64
	TolerancePaise             int64
	Now                        time.Time
}

// Assemble builds version 1 of the record from facts (use Revise for later
// versions).
func Assemble(f Facts) (*Record, error) {
	if !f.Fidelity.Valid() {
		return nil, fmt.Errorf("tca: unknown fidelity %q", f.Fidelity)
	}
	currency := normalizeCurrency(f.Currency)
	r := &Record{
		SchemaVersion: RecordSchemaVersion,
		Version:       1,
		UserID:        f.UserID,
		Lineage: Lineage{
			EvidenceID:           f.EvidenceID,
			DecisionID:           f.DecisionID,
			ExecutionPlanID:      f.ExecutionPlanID,
			OrderID:              f.OrderID,
			StructureExecutionID: f.StructureExecutionID,
			ChildOrderID:         f.ChildID,
			BrokerOrderID:        f.BrokerOrderID,
		},
		Fidelity:         f.Fidelity,
		Route:            f.Route,
		Broker:           f.Broker,
		PlanID:           f.PlanID,
		Currency:         currency,
		TradeDate:        f.TradeDate,
		Symbol:           f.Symbol,
		Segment:          f.Segment,
		Side:             f.Side,
		Status:           f.Status,
		OrderedUnits:     f.OrderedUnits,
		Arrival:          f.Arrival,
		Decision:         f.Decision,
		End:              f.End,
		OpportunityEndAt: f.EndAt,
		Times:            f.Times,
		GeneratedAt:      f.Now.UTC(),
	}
	if r.Times.Missing == nil {
		r.Times.Missing = map[string]string{}
	}
	child := ChildOrder{
		ChildID:       f.ChildID,
		BrokerOrderID: f.BrokerOrderID,
		Route:         f.Route,
		PlanID:        f.PlanID,
		Currency:      currency,
		Segment:       f.Segment,
		Side:          f.Side,
		Fills:         f.Fills,
	}
	units, avg := child.Executed()
	r.FilledUnits = units
	for _, fl := range f.Fills {
		if fl.Qty > 0 {
			r.FillCount++
		}
	}
	if units > 0 {
		r.AvgFillPrice = &avg
	}

	// Charges: once per executed child order, on the actual route.
	r.Charges.Basis = BasisRateCard
	var explicit *int64
	switch {
	case units == 0:
		z := int64(0)
		explicit, r.Charges.TotalPaise = &z, &z
	case !f.RouteKnown:
		r.Charges.UnknownWhy = "broker has no route in the rate card"
	case f.Pricer == nil:
		r.Charges.UnknownWhy = "no charge pricer configured"
	case f.Pricer.IsPlanPriced(f.Route) && !f.PlanKnown:
		r.Charges.UnknownWhy = "plan not known on a plan-priced route"
	default:
		cc, err := ChildOrderCharges(f.Pricer, child)
		if err != nil {
			r.Charges.UnknownWhy = err.Error()
			break
		}
		r.Charges.Child, r.Charges.RateCardNote = cc, cc.RateCardVersion
		total := cc.TotalPaise
		if f.Settlement != nil {
			sc := SettleCharges(f.Pricer, *f.Settlement)
			r.Charges.Settlement = &sc
			total += sc.TotalPaise
		}
		explicit, r.Charges.TotalPaise = &total, &total
	}

	r.Reconciliation = ReconciliationPart{State: ReconNoNote, TolerancePaise: f.TolerancePaise}
	if f.Note != nil {
		r.Reconciliation.NoteKey, r.Reconciliation.NoteVersion = f.Note.NoteKey, f.Note.Version
		switch {
		case !f.Note.Comparable:
			r.Reconciliation.State = ReconNotComparable
		default:
			r.Reconciliation.State = ReconMatched
			r.Reconciliation.Lines = f.Note.Lines
			if f.Note.Total != nil {
				e := f.Note.Total.ErrorPaise
				r.Reconciliation.TotalErrorPaise = &e
				if f.Note.Total.BeyondTolerance {
					r.Reconciliation.State = ReconBreached
				}
			}
			for _, l := range f.Note.Lines {
				if l.BeyondTolerance {
					r.Reconciliation.State = ReconBreached
				}
			}
			r.Charges.Basis = BasisContractNote
			if f.NoteSingleChildActualPaise != nil {
				explicit, r.Charges.TotalPaise = f.NoteSingleChildActualPaise, f.NoteSingleChildActualPaise
			}
		}
	}

	in := Input{
		Side:            f.Side,
		OrderedUnits:    f.OrderedUnits,
		FilledUnits:     units,
		AvgFillPrice:    avg,
		Decision:        f.Decision,
		Arrival:         f.Arrival,
		End:             f.End,
		ExplicitCharges: explicit,
		ChargesReason:   r.Charges.UnknownWhy,
	}
	r.Shortfall = Compute(in)
	r.RecordID = RecordID(f.ChildID, 1)
	return r, nil
}

// RecordID is the permanent deterministic id of version v of a child's record.
func RecordID(childID string, version int) string {
	h := sha256.Sum256([]byte("execution.quality\x00" + childID + "\x00" + fmt.Sprint(version)))
	return "eq_" + hex.EncodeToString(h[:16])
}

// ContentHash identifies a record's content, ignoring what a regeneration
// changes without the facts changing: its id, version, supersession, and
// generation time.
func (r *Record) ContentHash() string {
	c := *r
	c.RecordID, c.Version, c.Supersedes, c.CorrectionReason, c.GeneratedAt = "", 0, nil, "", time.Time{}
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Revise turns next (assembled from newer facts) into the correction of prev:
// the next version, superseding prev, with reason.
func Revise(prev *Record, next *Record, reason string) *Record {
	next.Version = prev.Version + 1
	id := prev.RecordID
	next.Supersedes = &id
	next.CorrectionReason = reason
	next.RecordID = RecordID(next.Lineage.ChildOrderID, next.Version)
	return next
}
