// From fairstake/trader/pkg/tca/contractnote.go, 6 Dec 2026; changes: moved
// into core/tca, added currency field, configurable price tolerance, and
// global minor/major rounding rule aliases.
package tca

import (
	"fmt"
	"math"
	"sort"
)

// NoteOrder is one broker order listed on a contract note.
type NoteOrder struct {
	BrokerOrderID string  `json:"broker_order_id"`
	Side          Side    `json:"side"`
	Qty           int     `json:"qty"`
	AvgPrice      float64 `json:"avg_price"`
}

// NoteCharge is one charge as printed on the note, after the broker's own
// rounding. Code is a standard charge line code (brokerage, stt, exchange_txn,
// sebi_fee, ipft, stamp_duty, gst, commission, sec_fee, etc.).
type NoteCharge struct {
	Code        string `json:"code"`
	AmountPaise int64  `json:"amount_paise"`
}

// ContractNote is a broker's contract note, as ingested. A note aggregates
// the charges of many orders of one trade date and segment; a corrected
// re-issue carries the same NoteID with a higher Version.
type ContractNote struct {
	Broker    string       `json:"broker"`
	NoteID    string       `json:"note_id"`
	Version   int          `json:"version"`
	TradeDate string       `json:"trade_date"` // YYYY-MM-DD
	Currency  string       `json:"currency,omitempty"`
	Segment   Segment      `json:"segment"`
	Orders    []NoteOrder  `json:"orders"`
	Charges   []NoteCharge `json:"charges"`
}

// Key identifies the note regardless of version.
func (n ContractNote) Key() string { return n.Broker + "/" + n.NoteID }

func (n ContractNote) amount(code string) (int64, bool) {
	var total int64
	found := false
	for _, c := range n.Charges {
		if c.Code == code {
			total += c.AmountPaise
			found = true
		}
	}
	return total, found
}

// RoundRule is how a broker rounds one charge line on a contract note.
type RoundRule string

const (
	// RoundPaise: to the nearest minor unit (paisa / cent).
	RoundPaise RoundRule = "paise"
	// RoundRupeeNearest: to the nearest major unit (rupee / dollar), half away from zero.
	RoundRupeeNearest RoundRule = "rupee_nearest"
	// RoundRupeeUp and RoundRupeeDown: to the next/previous whole major unit.
	RoundRupeeUp   RoundRule = "rupee_up"
	RoundRupeeDown RoundRule = "rupee_down"

	// Currency-neutral aliases for global markets.
	RoundMinor        RoundRule = RoundPaise
	RoundMajorNearest RoundRule = RoundRupeeNearest
	RoundMajorUp      RoundRule = RoundRupeeUp
	RoundMajorDown    RoundRule = RoundRupeeDown
)

// Apply rounds minor-unit amount p (non-negative charges) by the rule.
func (r RoundRule) Apply(p int64) int64 {
	switch r {
	case RoundRupeeNearest:
		return roundDiv(p, 100) * 100
	case RoundRupeeUp:
		return ((p + 99) / 100) * 100
	case RoundRupeeDown:
		return (p / 100) * 100
	}
	return p
}

// RoundingPolicy documents how a broker rounds the charges on its notes, per
// line code, with Default for a code not listed.
type RoundingPolicy struct {
	Broker  string               `json:"broker"`
	Default RoundRule            `json:"default"`
	Lines   map[string]RoundRule `json:"lines,omitempty"`
	Source  string               `json:"source,omitempty"`
}

func (p RoundingPolicy) rule(code string) RoundRule {
	if r, ok := p.Lines[code]; ok {
		return r
	}
	if p.Default != "" {
		return p.Default
	}
	return RoundPaise
}

// ExpectedChild is what the execution ledger expects a contract note to say
// about one executed child order: its fill and its charges per line in integer
// minor units, each already rounded per order by the calculator.
type ExpectedChild struct {
	ChildID       string           `json:"child_id"`
	Broker        string           `json:"broker"`
	BrokerOrderID string           `json:"broker_order_id"`
	TradeDate     string           `json:"trade_date"`
	Currency      string           `json:"currency,omitempty"`
	Segment       Segment          `json:"segment"`
	Side          Side             `json:"side"`
	Qty           int              `json:"qty"`
	AvgPrice      float64          `json:"avg_price"`
	Lines         map[string]int64 `json:"lines"`
}

// LineError is one charge line of one matched note.
type LineError struct {
	Code            string `json:"code"`
	ExpectedPaise   int64  `json:"expected_paise"` // after the broker's rounding rule
	ActualPaise     int64  `json:"actual_paise"`
	ErrorPaise      int64  `json:"error_paise"` // expected - actual: positive = over-estimated
	BeyondTolerance bool   `json:"beyond_tolerance"`
}

// NoteMatch is the comparison of one note against the children it lists.
type NoteMatch struct {
	NoteKey  string   `json:"note_key"`
	Version  int      `json:"version"`
	Currency string   `json:"currency,omitempty"`
	Children []string `json:"children"`
	// Comparable is false when the note lists orders not present in expected
	// children: their charges are in the note's totals, so comparing totals
	// would distort error statistics.
	Comparable bool        `json:"comparable"`
	Lines      []LineError `json:"lines,omitempty"`
	Total      *LineError  `json:"total,omitempty"`
	// FillMismatches describes children whose quantity, price, trade date, or
	// segment differ from the note's.
	FillMismatches []string `json:"fill_mismatches,omitempty"`
}

// HasDiscrepancy reports whether this note match has any fee breach, fill
// mismatch, or comparability failure.
func (m NoteMatch) HasDiscrepancy() bool {
	if !m.Comparable || len(m.FillMismatches) > 0 {
		return true
	}
	if m.Total != nil && m.Total.BeyondTolerance {
		return true
	}
	for _, l := range m.Lines {
		if l.BeyondTolerance {
			return true
		}
	}
	return false
}

// UnmatchedNoteOrder is a note order that no recorded child order matches.
type UnmatchedNoteOrder struct {
	NoteKey       string `json:"note_key"`
	BrokerOrderID string `json:"broker_order_id"`
}

// CodeStats summarises the signed errors of one charge code over comparable
// notes. Bias is the mean signed error (expected - actual); MAE is the mean
// absolute error; Worst is the signed error of largest magnitude (on equal
// magnitudes the over-estimate, so the result does not depend on note order).
type CodeStats struct {
	Code       string  `json:"code"`
	N          int     `json:"n"`
	BiasPaise  float64 `json:"bias_paise"`
	WorstPaise int64   `json:"worst_paise"`
	MAEPaise   float64 `json:"mae_paise"`
	Breaches   int     `json:"breaches"`
}

// Report is the reconciliation of expected charges against contract notes.
type Report struct {
	TolerancePaise      int64                `json:"tolerance_paise"`
	PriceTolerance      float64              `json:"price_tolerance,omitempty"`
	Matches             []NoteMatch          `json:"matches"`
	UnmatchedChildren   []string             `json:"unmatched_children"`
	UnmatchedNoteOrders []UnmatchedNoteOrder `json:"unmatched_note_orders"`
	ByCode              []CodeStats          `json:"by_code"`
	Total               CodeStats            `json:"total"`
}

// DefaultPriceTolerance is the default fill-price tolerance (half a 1/10000
// price unit) used when comparing recorded average fill prices against broker
// contract-note prices.
const DefaultPriceTolerance = 0.00005

// Reconcile matches expected child charges to contract notes by broker and
// broker order id, compares each comparable note's charge lines after applying
// the broker's rounding rule to the sum of its children's expected lines, and
// reports signed bias, worst error, and mean absolute error per line and in
// total. tolerance is the largest fee error, in minor units, treated as
// acceptable rounding.
//
// Where a note has several versions only the highest is used (a correction
// supersedes). Expected children are summed per note, not rounded per child.
func Reconcile(children []ExpectedChild, notes []ContractNote, policies map[string]RoundingPolicy, tolerance int64) Report {
	return ReconcileWithPriceTolerance(children, notes, policies, tolerance, DefaultPriceTolerance)
}

// ReconcileWithPriceTolerance behaves like Reconcile with an explicit fill
// average-price discrepancy threshold.
func ReconcileWithPriceTolerance(children []ExpectedChild, notes []ContractNote, policies map[string]RoundingPolicy, feeTolerance int64, priceTolerance float64) Report {
	if priceTolerance <= 0 {
		priceTolerance = DefaultPriceTolerance
	}
	rep := Report{
		TolerancePaise:      feeTolerance,
		PriceTolerance:      priceTolerance,
		Matches:             []NoteMatch{},
		UnmatchedChildren:   []string{},
		UnmatchedNoteOrders: []UnmatchedNoteOrder{},
	}

	latest := map[string]ContractNote{}
	for _, n := range notes {
		if cur, ok := latest[n.Key()]; !ok || n.Version > cur.Version {
			latest[n.Key()] = n
		}
	}
	keys := make([]string, 0, len(latest))
	for k := range latest {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	byOrder := map[string]int{} // broker/brokerOrderID -> child index
	for i, c := range children {
		byOrder[c.Broker+"/"+c.BrokerOrderID] = i
	}
	matched := make([]bool, len(children))
	perCode := map[string]*statAcc{}
	total := &statAcc{}

	for _, k := range keys {
		n := latest[k]
		m := NoteMatch{
			NoteKey:    n.Key(),
			Version:    n.Version,
			Currency:   normalizeCurrency(n.Currency),
			Children:   []string{},
			Comparable: true,
		}
		var kids []int
		seen := map[int]bool{}
		for _, o := range n.Orders {
			i, ok := byOrder[n.Broker+"/"+o.BrokerOrderID]
			if !ok {
				rep.UnmatchedNoteOrders = append(rep.UnmatchedNoteOrders, UnmatchedNoteOrder{NoteKey: n.Key(), BrokerOrderID: o.BrokerOrderID})
				m.Comparable = false
				continue
			}
			if seen[i] {
				continue
			}
			seen[i] = true
			kids = append(kids, i)
			matched[i] = true
			c := children[i]
			m.Children = append(m.Children, c.ChildID)
			if c.Qty != o.Qty || math.Abs(c.AvgPrice-o.AvgPrice) > priceTolerance {
				m.FillMismatches = append(m.FillMismatches, fmt.Sprintf("%s: recorded %d@%.4f, note %d@%.4f", c.ChildID, c.Qty, c.AvgPrice, o.Qty, o.AvgPrice))
			}
			if (c.TradeDate != "" && n.TradeDate != "" && c.TradeDate != n.TradeDate) || (c.Segment != "" && n.Segment != "" && c.Segment != n.Segment) {
				m.Comparable = false
				m.FillMismatches = append(m.FillMismatches, fmt.Sprintf("%s: trade date/segment %s/%s, note %s/%s", c.ChildID, c.TradeDate, c.Segment, n.TradeDate, n.Segment))
			}
		}
		if m.Comparable && len(kids) > 0 {
			pol := policies[n.Broker]
			codes := map[string]bool{}
			expected := map[string]int64{}
			for _, i := range kids {
				for code, v := range children[i].Lines {
					expected[code] += v
					codes[code] = true
				}
			}
			for _, c := range n.Charges {
				codes[c.Code] = true
			}
			names := make([]string, 0, len(codes))
			for c := range codes {
				names = append(names, c)
			}
			sort.Strings(names)
			var expTotal, actTotal int64
			for _, code := range names {
				exp := pol.rule(code).Apply(expected[code])
				act, _ := n.amount(code)
				e := LineError{Code: code, ExpectedPaise: exp, ActualPaise: act, ErrorPaise: exp - act}
				e.BeyondTolerance = abs64(e.ErrorPaise) > feeTolerance
				m.Lines = append(m.Lines, e)
				acc := perCode[code]
				if acc == nil {
					acc = &statAcc{}
					perCode[code] = acc
				}
				acc.add(e)
				expTotal += exp
				actTotal += act
			}
			t := LineError{Code: "total", ExpectedPaise: expTotal, ActualPaise: actTotal, ErrorPaise: expTotal - actTotal}
			t.BeyondTolerance = abs64(t.ErrorPaise) > feeTolerance
			m.Total = &t
			total.add(t)
		}
		rep.Matches = append(rep.Matches, m)
	}
	for i, ok := range matched {
		if !ok {
			rep.UnmatchedChildren = append(rep.UnmatchedChildren, children[i].ChildID)
		}
	}
	codes := make([]string, 0, len(perCode))
	for c := range perCode {
		codes = append(codes, c)
	}
	sort.Strings(codes)
	for _, c := range codes {
		rep.ByCode = append(rep.ByCode, perCode[c].stats(c))
	}
	rep.Total = total.stats("total")
	return rep
}

type statAcc struct {
	n        int
	sum      int64
	sumAbs   int64
	worst    int64
	breaches int
}

func (a *statAcc) add(e LineError) {
	a.n++
	a.sum += e.ErrorPaise
	a.sumAbs += abs64(e.ErrorPaise)
	if abs64(e.ErrorPaise) > abs64(a.worst) || (abs64(e.ErrorPaise) == abs64(a.worst) && e.ErrorPaise > a.worst) {
		a.worst = e.ErrorPaise
	}
	if e.BeyondTolerance {
		a.breaches++
	}
}

func (a *statAcc) stats(code string) CodeStats {
	s := CodeStats{Code: code, N: a.n, WorstPaise: a.worst, Breaches: a.breaches}
	if a.n > 0 {
		s.BiasPaise = float64(a.sum) / float64(a.n)
		s.MAEPaise = float64(a.sumAbs) / float64(a.n)
	}
	return s
}

func abs64(x int64) int64 {
	if x < 0 {
		return -x
	}
	return x
}

// ExpectedFromCharges builds the expected side for a child order from its
// priced charges (and, for a held-to-settlement child, its settlement lines).
func ExpectedFromCharges(c ChildOrder, broker, tradeDate string, cc *ChildCharges, settle *SettlementCharges) ExpectedChild {
	units, avg := c.Executed()
	lines := map[string]int64{}
	if cc != nil {
		for _, l := range cc.Lines {
			lines[l.Code] += l.AmountMinor
		}
	}
	if settle != nil {
		for _, l := range settle.Lines {
			lines[l.Code] += l.AmountMinor
		}
	}
	return ExpectedChild{
		ChildID:       c.ChildID,
		Broker:        broker,
		BrokerOrderID: c.BrokerOrderID,
		TradeDate:     tradeDate,
		Currency:      normalizeCurrency(c.Currency),
		Segment:       c.Segment,
		Side:          c.Side,
		Qty:           units,
		AvgPrice:      avg,
		Lines:         lines,
	}
}
