// From fairstake/trader/pkg/charges/ratecard.go, 5 Dec 2026; changes: rebuilt
// as a pure, dated, ordered charge-line rate card decoder using core/decimal
// with strict effective-date enforcement and cited sources (no embed, no file I/O).
//
// Purpose: Decode, validate, and look up effective-dated venue statutory and
// exchange charge schedules from JSON bytes.

package india

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// ChargeLine defines one statutory or exchange charge rule within a Schedule.
type ChargeLine struct {
	Code           string           `json:"code"`
	Name           string           `json:"name"`
	Basis          Basis            `json:"basis"`
	Side           Side             `json:"side"`
	Segment        Segment          `json:"segment"`
	InstrumentKind InstrumentKind   `json:"instrument_kind,omitempty"`
	Product        Product          `json:"product,omitempty"`
	Rate           decimal.Decimal  `json:"rate"`
	Cap            *decimal.Decimal `json:"cap,omitempty"`
	Floor          *decimal.Decimal `json:"floor,omitempty"`
	// Taxable controls whether this line's amount enters the GST tax base
	// (BasisBrokeragePlusTxn). When nil, exchange_txn, sebi_fee, and ipft
	// default to taxable and other statutory levies (stt, stamp_duty) default
	// to non-taxable.
	Taxable *bool `json:"taxable,omitempty"`
	// BaseLines optionally restricts a BasisBrokeragePlusTxn line to sum only
	// the named charge codes instead of brokerage + all taxable lines.
	BaseLines []string `json:"base_lines,omitempty"`
	Source    string   `json:"source,omitempty"`
}

// isTaxable reports whether this line's charge enters the default GST base.
func (l ChargeLine) isTaxable() bool {
	if l.Taxable != nil {
		return *l.Taxable
	}
	switch l.Code {
	case CodeExchangeTxn, CodeSEBIFee, CodeIPFT:
		return true
	}
	return false
}

// matchesInstrument reports whether this charge line applies to leg's segment,
// instrument kind, and product (ignoring side).
func (l ChargeLine) matchesInstrument(leg Leg) bool {
	if l.Segment != "" && l.Segment != leg.Segment {
		return false
	}
	if l.InstrumentKind != "" && l.InstrumentKind != leg.InstrumentKind {
		return false
	}
	if l.Product != "" && l.Product != leg.Product {
		return false
	}
	return true
}

// matchesSide reports whether this charge line applies to a leg executed on side.
func (l ChargeLine) matchesSide(side Side) bool {
	return l.Side == SideBoth || l.Side == side
}

// clamp applies optional Floor and Cap bounds to an unrounded charge amount.
func (l ChargeLine) clamp(amount decimal.Decimal) decimal.Decimal {
	if l.Floor != nil && amount.LessThan(*l.Floor) {
		amount = *l.Floor
	}
	if l.Cap != nil && amount.GreaterThan(*l.Cap) {
		amount = *l.Cap
	}
	return amount
}

// Validate checks that a ChargeLine is well-formed.
func (l ChargeLine) Validate(sources map[string]bool) error {
	if strings.TrimSpace(l.Code) == "" {
		return fmt.Errorf("%w: charge line missing code", ErrInvalidSchedule)
	}
	if l.Code == CodeBrokerage {
		return fmt.Errorf("%w: charge line code %q belongs in broker schedule, not venue rate card", ErrInvalidSchedule, l.Code)
	}
	if strings.TrimSpace(l.Name) == "" {
		return fmt.Errorf("%w: charge line %q missing name", ErrInvalidSchedule, l.Code)
	}
	if !l.Basis.Valid() {
		return fmt.Errorf("%w: charge line %q has unknown basis %q", ErrInvalidSchedule, l.Code, l.Basis)
	}
	if !l.Side.ValidRuleSide() {
		return fmt.Errorf("%w: charge line %q has unknown side %q", ErrInvalidSchedule, l.Code, l.Side)
	}
	if !l.Segment.Valid() {
		return fmt.Errorf("%w: charge line %q has unknown segment %q", ErrInvalidSchedule, l.Code, l.Segment)
	}
	if l.InstrumentKind != "" && !l.InstrumentKind.Valid() {
		return fmt.Errorf("%w: charge line %q has unknown instrument_kind %q", ErrInvalidSchedule, l.Code, l.InstrumentKind)
	}
	if l.Product != "" && !l.Product.Valid() {
		return fmt.Errorf("%w: charge line %q has unknown product %q", ErrInvalidSchedule, l.Code, l.Product)
	}
	if l.Rate.IsNegative() {
		return fmt.Errorf("%w: charge line %q has negative rate %s", ErrInvalidSchedule, l.Code, l.Rate)
	}
	if l.Cap != nil && l.Cap.IsNegative() {
		return fmt.Errorf("%w: charge line %q has negative cap %s", ErrInvalidSchedule, l.Code, *l.Cap)
	}
	if l.Floor != nil && l.Floor.IsNegative() {
		return fmt.Errorf("%w: charge line %q has negative floor %s", ErrInvalidSchedule, l.Code, *l.Floor)
	}
	if l.Cap != nil && l.Floor != nil && l.Floor.GreaterThan(*l.Cap) {
		return fmt.Errorf("%w: charge line %q floor %s exceeds cap %s", ErrInvalidSchedule, l.Code, *l.Floor, *l.Cap)
	}
	if l.Source != "" && len(sources) > 0 && !sources[l.Source] {
		return fmt.Errorf("%w: charge line %q cites unknown source %q", ErrInvalidSchedule, l.Code, l.Source)
	}
	return nil
}

// Schedule is one effective-dated snapshot of statutory and exchange charges
// for a venue. EffectiveFrom is inclusive and EffectiveTo (when set) is
// exclusive, both evaluated as IST calendar dates (YYYY-MM-DD).
type Schedule struct {
	Version         string          `json:"version"`
	Currency        string          `json:"currency"`
	EffectiveFrom   string          `json:"effective_from"`
	EffectiveTo     string          `json:"effective_to,omitempty"`
	Sources         []Source        `json:"sources"`
	ExerciseSTTRate decimal.Decimal `json:"exercise_stt_rate,omitzero"`
	Lines           []ChargeLine    `json:"lines"`
}

// ContainsDate reports whether the YYYY-MM-DD calendar date falls inside
// [EffectiveFrom, EffectiveTo).
func (s Schedule) ContainsDate(date string) bool {
	if date < s.EffectiveFrom {
		return false
	}
	if s.EffectiveTo != "" && date >= s.EffectiveTo {
		return false
	}
	return true
}

// Contains reports whether at (converted to IST calendar date) lies within the
// schedule's effective date window. Zero time always returns false.
func (s Schedule) Contains(at time.Time) bool {
	if at.IsZero() {
		return false
	}
	return s.ContainsDate(istDateString(at))
}

// Validate checks schedule metadata, effective dates, sources, and all lines.
func (s Schedule) Validate() error {
	if strings.TrimSpace(s.Version) == "" {
		return fmt.Errorf("%w: schedule missing version", ErrInvalidSchedule)
	}
	if strings.TrimSpace(s.Currency) == "" {
		return fmt.Errorf("%w: schedule %q missing currency", ErrInvalidSchedule, s.Version)
	}
	if err := validateDateString(s.EffectiveFrom); err != nil {
		return fmt.Errorf("%w: schedule %q effective_from: %v", ErrInvalidSchedule, s.Version, err)
	}
	if s.EffectiveTo != "" {
		if err := validateDateString(s.EffectiveTo); err != nil {
			return fmt.Errorf("%w: schedule %q effective_to: %v", ErrInvalidSchedule, s.Version, err)
		}
		if s.EffectiveTo <= s.EffectiveFrom {
			return fmt.Errorf("%w: schedule %q effective_to %s must be after effective_from %s", ErrInvalidSchedule, s.Version, s.EffectiveTo, s.EffectiveFrom)
		}
	}
	if len(s.Sources) == 0 {
		return fmt.Errorf("%w: schedule %q must cite at least one source", ErrInvalidSchedule, s.Version)
	}
	srcIDs := make(map[string]bool, len(s.Sources))
	for _, src := range s.Sources {
		if err := src.Validate(); err != nil {
			return fmt.Errorf("schedule %q: %w", s.Version, err)
		}
		if srcIDs[src.ID] {
			return fmt.Errorf("%w: schedule %q duplicate source id %q", ErrInvalidSchedule, s.Version, src.ID)
		}
		srcIDs[src.ID] = true
	}
	if s.ExerciseSTTRate.IsNegative() {
		return fmt.Errorf("%w: schedule %q negative exercise_stt_rate %s", ErrInvalidSchedule, s.Version, s.ExerciseSTTRate)
	}
	if len(s.Lines) == 0 {
		return fmt.Errorf("%w: schedule %q has no charge lines", ErrInvalidSchedule, s.Version)
	}
	for i, line := range s.Lines {
		if err := line.Validate(srcIDs); err != nil {
			return fmt.Errorf("schedule %q line %d: %w", s.Version, i, err)
		}
	}
	return nil
}

// RateCard holds a venue's non-overlapping timeline of dated statutory and
// exchange charge schedules.
type RateCard struct {
	Venue     string     `json:"venue"`
	Currency  string     `json:"currency"`
	Schedules []Schedule `json:"schedules"`
}

// DecodeRateCard strictly decodes and validates a venue RateCard from JSON
// bytes. Unknown fields and trailing data are rejected.
func DecodeRateCard(data []byte) (*RateCard, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var card RateCard
	if err := dec.Decode(&card); err != nil {
		return nil, fmt.Errorf("%w: decode rate card: %v", ErrInvalidSchedule, err)
	}
	if err := ensureEOF(dec); err != nil {
		return nil, fmt.Errorf("%w: rate card: %v", ErrInvalidSchedule, err)
	}
	if err := card.Validate(); err != nil {
		return nil, err
	}
	return &card, nil
}

// Validate checks the rate card metadata, every schedule, and that schedule
// windows are ordered and never overlap.
func (c *RateCard) Validate() error {
	if c == nil {
		return fmt.Errorf("%w: nil rate card", ErrInvalidSchedule)
	}
	if strings.TrimSpace(c.Venue) == "" {
		return fmt.Errorf("%w: rate card missing venue", ErrInvalidSchedule)
	}
	if strings.TrimSpace(c.Currency) == "" {
		return fmt.Errorf("%w: rate card %q missing currency", ErrInvalidSchedule, c.Venue)
	}
	if len(c.Schedules) == 0 {
		return fmt.Errorf("%w: rate card %q has no schedules", ErrInvalidSchedule, c.Venue)
	}
	versions := make(map[string]bool, len(c.Schedules))
	for i := range c.Schedules {
		s := c.Schedules[i]
		if s.Currency == "" {
			s.Currency = c.Currency
			c.Schedules[i].Currency = c.Currency
		}
		if err := s.Validate(); err != nil {
			return err
		}
		if versions[s.Version] {
			return fmt.Errorf("%w: rate card %q duplicate schedule version %q", ErrInvalidSchedule, c.Venue, s.Version)
		}
		versions[s.Version] = true
		if i > 0 {
			prev := c.Schedules[i-1]
			if prev.EffectiveTo == "" {
				return fmt.Errorf("%w: schedule %q is open-ended and cannot be followed by %q", ErrInvalidSchedule, prev.Version, s.Version)
			}
			if s.EffectiveFrom < prev.EffectiveTo {
				return fmt.Errorf("%w: schedule %q (%s) overlaps previous schedule %q (ends %s)", ErrInvalidSchedule, s.Version, s.EffectiveFrom, prev.Version, prev.EffectiveTo)
			}
		}
	}
	return nil
}

// ScheduleAt returns the schedule in force at timestamp at (evaluated in IST).
// Looking up a zero timestamp or a date outside every schedule's
// [effective_from, effective_to) window returns ErrEffectiveDate.
func (c *RateCard) ScheduleAt(at time.Time) (*Schedule, error) {
	if c == nil {
		return nil, fmt.Errorf("%w: nil rate card", ErrInvalidSchedule)
	}
	if at.IsZero() {
		return nil, fmt.Errorf("%w: lookup timestamp is zero", ErrEffectiveDate)
	}
	date := istDateString(at)
	for i := range c.Schedules {
		if c.Schedules[i].ContainsDate(date) {
			return &c.Schedules[i], nil
		}
	}
	return nil, fmt.Errorf("%w: venue %q has no schedule covering IST date %s", ErrEffectiveDate, c.Venue, date)
}

// ExerciseSTT computes the buyer's STT on an in-the-money option held to expiry
// and exercised or cash-settled: intrinsic × quantity × exercise_stt_rate,
// rounded to the paisa. Returns zero when intrinsic or quantity is not positive.
func (c *RateCard) ExerciseSTT(intrinsic, quantity decimal.Decimal, at time.Time) (decimal.Decimal, error) {
	sched, err := c.ScheduleAt(at)
	if err != nil {
		return decimal.Zero, err
	}
	if !intrinsic.IsPositive() || !quantity.IsPositive() || sched.ExerciseSTTRate.IsZero() {
		return decimal.Zero, nil
	}
	return RoundPaisa(intrinsic.Mul(quantity).Mul(sched.ExerciseSTTRate)), nil
}

func ensureEOF(dec *json.Decoder) error {
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON data")
		}
		return err
	}
	return nil
}
