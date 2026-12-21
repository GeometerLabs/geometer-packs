// Purpose: Decode, validate, and evaluate dated Indian broker capability and
// brokerage schedules (refdata/brokers/*.json), supporting flat per-order,
// percentage with cap/floor, flat per-lot, and zero-brokerage rules.

package india

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// BrokerageType specifies how a broker computes brokerage on a matching leg.
type BrokerageType string

const (
	// BrokerageFlat charges a fixed INR amount per executed order leg.
	BrokerageFlat BrokerageType = "flat"
	// BrokeragePercent charges Rate × turnover, optionally bounded by Floor and Cap.
	BrokeragePercent BrokerageType = "percent"
	// BrokerageZero charges ₹0 brokerage (for example Zerodha equity delivery).
	BrokerageZero BrokerageType = "zero"
	// BrokerageFlatPerLot charges Flat × leg.Lots.
	BrokerageFlatPerLot BrokerageType = "flat_per_lot"
)

// Valid reports whether t is a supported brokerage calculation type.
func (t BrokerageType) Valid() bool {
	switch t {
	case BrokerageFlat, BrokeragePercent, BrokerageZero, BrokerageFlatPerLot:
		return true
	}
	return false
}

// BrokerageRule defines a broker's brokerage formula for one matching slice of
// (segment, instrument_kind, product). Empty match fields act as wildcards;
// when multiple rules match, the most specific rule wins.
type BrokerageRule struct {
	Segment        Segment          `json:"segment,omitempty"`
	InstrumentKind InstrumentKind   `json:"instrument_kind,omitempty"`
	Product        Product          `json:"product,omitempty"`
	Type           BrokerageType    `json:"type"`
	Flat           decimal.Decimal  `json:"flat,omitzero"`
	Rate           decimal.Decimal  `json:"rate,omitzero"`
	Cap            *decimal.Decimal `json:"cap,omitempty"`
	Floor          *decimal.Decimal `json:"floor,omitempty"`
	Note           string           `json:"note,omitempty"`
}

// specificity returns how many selector dimensions (0..3) the rule constrains,
// or -1 if it does not match leg.
func (r BrokerageRule) specificity(leg Leg) int {
	score := 0
	if r.Segment != "" {
		if r.Segment != leg.Segment {
			return -1
		}
		score++
	}
	if r.InstrumentKind != "" {
		if r.InstrumentKind != leg.InstrumentKind {
			return -1
		}
		score++
	}
	if r.Product != "" {
		if r.Product != leg.Product {
			return -1
		}
		score++
	}
	return score
}

// compute returns the unrounded brokerage amount for one executed order leg.
func (r BrokerageRule) compute(leg Leg, turnover decimal.Decimal) (decimal.Decimal, error) {
	switch r.Type {
	case BrokerageZero:
		return decimal.Zero, nil
	case BrokerageFlat:
		return r.Flat, nil
	case BrokerageFlatPerLot:
		if leg.Lots <= 0 {
			return decimal.Zero, &ValidationError{
				Field:   "lots",
				Message: "must be positive for flat_per_lot brokerage",
			}
		}
		return r.Flat.Mul(decimal.FromInt(int64(leg.Lots))), nil
	case BrokeragePercent:
		amt := turnover.Mul(r.Rate)
		if r.Floor != nil && amt.LessThan(*r.Floor) {
			amt = *r.Floor
		}
		if r.Cap != nil && amt.GreaterThan(*r.Cap) {
			amt = *r.Cap
		}
		return amt, nil
	default:
		return decimal.Zero, fmt.Errorf("%w: unknown brokerage type %q", ErrInvalidSchedule, r.Type)
	}
}

// Validate checks a single brokerage rule.
func (r BrokerageRule) Validate() error {
	if r.Segment != "" && !r.Segment.Valid() {
		return fmt.Errorf("%w: brokerage rule unknown segment %q", ErrInvalidSchedule, r.Segment)
	}
	if r.InstrumentKind != "" && !r.InstrumentKind.Valid() {
		return fmt.Errorf("%w: brokerage rule unknown instrument_kind %q", ErrInvalidSchedule, r.InstrumentKind)
	}
	if r.Product != "" && !r.Product.Valid() {
		return fmt.Errorf("%w: brokerage rule unknown product %q", ErrInvalidSchedule, r.Product)
	}
	if !r.Type.Valid() {
		return fmt.Errorf("%w: brokerage rule unknown type %q", ErrInvalidSchedule, r.Type)
	}
	if r.Flat.IsNegative() {
		return fmt.Errorf("%w: brokerage rule negative flat %s", ErrInvalidSchedule, r.Flat)
	}
	if r.Rate.IsNegative() {
		return fmt.Errorf("%w: brokerage rule negative rate %s", ErrInvalidSchedule, r.Rate)
	}
	if r.Cap != nil && r.Cap.IsNegative() {
		return fmt.Errorf("%w: brokerage rule negative cap %s", ErrInvalidSchedule, *r.Cap)
	}
	if r.Floor != nil && r.Floor.IsNegative() {
		return fmt.Errorf("%w: brokerage rule negative floor %s", ErrInvalidSchedule, *r.Floor)
	}
	if r.Cap != nil && r.Floor != nil && r.Floor.GreaterThan(*r.Cap) {
		return fmt.Errorf("%w: brokerage rule floor %s exceeds cap %s", ErrInvalidSchedule, *r.Floor, *r.Cap)
	}
	switch r.Type {
	case BrokerageZero:
		if !r.Flat.IsZero() || !r.Rate.IsZero() || r.Cap != nil || r.Floor != nil {
			return fmt.Errorf("%w: zero brokerage rule cannot set flat, rate, cap, or floor", ErrInvalidSchedule)
		}
	case BrokerageFlat, BrokerageFlatPerLot:
		if !r.Rate.IsZero() || r.Cap != nil || r.Floor != nil {
			return fmt.Errorf("%w: %s brokerage rule cannot set rate, cap, or floor", ErrInvalidSchedule, r.Type)
		}
	case BrokeragePercent:
		if !r.Flat.IsZero() {
			return fmt.Errorf("%w: percent brokerage rule cannot set flat (use cap/floor instead)", ErrInvalidSchedule)
		}
	}
	return nil
}

// BrokerageSchedule holds a broker's brokerage rules.
type BrokerageSchedule struct {
	BrokerID string          `json:"broker_id,omitempty"`
	Currency string          `json:"currency"`
	Rules    []BrokerageRule `json:"rules"`
}

// Validate checks every rule and rejects duplicate selector keys so matching is
// unambiguous.
func (s BrokerageSchedule) Validate() error {
	if strings.TrimSpace(s.Currency) == "" {
		return fmt.Errorf("%w: brokerage schedule missing currency", ErrInvalidSchedule)
	}
	if len(s.Rules) == 0 {
		return fmt.Errorf("%w: brokerage schedule has no rules", ErrInvalidSchedule)
	}
	type ruleKey struct {
		seg  Segment
		kind InstrumentKind
		prod Product
	}
	seen := make(map[ruleKey]bool, len(s.Rules))
	for i, r := range s.Rules {
		if err := r.Validate(); err != nil {
			return fmt.Errorf("rule %d: %w", i, err)
		}
		k := ruleKey{r.Segment, r.InstrumentKind, r.Product}
		if seen[k] {
			return fmt.Errorf("%w: duplicate brokerage rule for (%q, %q, %q)", ErrInvalidSchedule, r.Segment, r.InstrumentKind, r.Product)
		}
		seen[k] = true
	}
	return nil
}

// BrokerageFor computes the unrounded brokerage for one executed order leg.
// Returns ErrNoBrokerageRule if no rule covers the leg.
func (s BrokerageSchedule) BrokerageFor(leg Leg, turnover decimal.Decimal) (decimal.Decimal, error) {
	bestIdx := -1
	bestScore := -1
	tied := false
	for i, r := range s.Rules {
		score := r.specificity(leg)
		if score < 0 {
			continue
		}
		if score > bestScore {
			bestScore = score
			bestIdx = i
			tied = false
		} else if score == bestScore {
			tied = true
		}
	}
	if bestIdx < 0 {
		return decimal.Zero, fmt.Errorf("%w: broker %q segment %q kind %q product %q", ErrNoBrokerageRule, s.BrokerID, leg.Segment, leg.InstrumentKind, leg.Product)
	}
	if tied {
		return decimal.Zero, fmt.Errorf("%w: ambiguous brokerage rules for broker %q segment %q kind %q product %q", ErrInvalidSchedule, s.BrokerID, leg.Segment, leg.InstrumentKind, leg.Product)
	}
	return s.Rules[bestIdx].compute(leg, turnover)
}

// ProbePatterns holds the ADR 007 static-IP broker probe pattern table.
type ProbePatterns struct {
	PatternVersion             string   `json:"pattern_version"`
	Verified                   bool     `json:"verified"`
	ProbeInstruments           []string `json:"probe_instruments"`
	IPRejectionPatterns        []string `json:"ip_rejection_patterns"`
	InconclusivePatterns       []string `json:"inconclusive_patterns"`
	PriceBandRejectionPatterns []string `json:"price_band_rejection_patterns"`
	Note                       string   `json:"note,omitempty"`
}

// BrokerProfile is the dated, sourced broker capability and brokerage file
// stored in refdata/brokers/<broker>.json.
type BrokerProfile struct {
	ID                       string            `json:"id"`
	Name                     string            `json:"name"`
	Version                  string            `json:"version"`
	EffectiveFrom            string            `json:"effective_from"`
	EffectiveTo              string            `json:"effective_to,omitempty"`
	IPv6                     bool              `json:"ipv6"`
	IPv6Status               string            `json:"ipv6_status"` // "verified", "unverified", "unsupported"
	IPv6Note                 string            `json:"ipv6_note,omitempty"`
	AsyncOMS                 bool              `json:"async_oms"`
	EchoesOrderTag           bool              `json:"echoes_order_tag"`
	IPCheckedBeforePriceBand bool              `json:"ip_checked_before_price_band"`
	Domains                  []string          `json:"domains"`
	IntradaySquareOffIST     string            `json:"intraday_squareoff_ist"` // HH:MM in IST
	Brokerage                BrokerageSchedule `json:"brokerage"`
	ProbePatterns            ProbePatterns     `json:"probe_patterns"`
	Sources                  []Source          `json:"sources"`
}

// Contains reports whether at (in IST) falls within the broker profile's
// effective date range.
func (b *BrokerProfile) Contains(at time.Time) bool {
	if b == nil || at.IsZero() {
		return false
	}
	date := istDateString(at)
	if date < b.EffectiveFrom {
		return false
	}
	if b.EffectiveTo != "" && date >= b.EffectiveTo {
		return false
	}
	return true
}

// DecodeBroker strictly decodes and validates a BrokerProfile from JSON bytes.
func DecodeBroker(data []byte) (*BrokerProfile, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var profile BrokerProfile
	if err := dec.Decode(&profile); err != nil {
		return nil, fmt.Errorf("%w: decode broker profile: %v", ErrInvalidSchedule, err)
	}
	if err := ensureEOF(dec); err != nil {
		return nil, fmt.Errorf("%w: broker profile: %v", ErrInvalidSchedule, err)
	}
	if profile.Brokerage.BrokerID == "" {
		profile.Brokerage.BrokerID = profile.ID
	}
	if err := profile.Validate(); err != nil {
		return nil, err
	}
	return &profile, nil
}

// Validate checks every metadata, capability, brokerage, and source field of
// the BrokerProfile.
func (b *BrokerProfile) Validate() error {
	if b == nil {
		return fmt.Errorf("%w: nil broker profile", ErrInvalidSchedule)
	}
	if strings.TrimSpace(b.ID) == "" {
		return fmt.Errorf("%w: broker missing id", ErrInvalidSchedule)
	}
	if strings.TrimSpace(b.Name) == "" {
		return fmt.Errorf("%w: broker %q missing name", ErrInvalidSchedule, b.ID)
	}
	if strings.TrimSpace(b.Version) == "" {
		return fmt.Errorf("%w: broker %q missing version", ErrInvalidSchedule, b.ID)
	}
	if err := validateDateString(b.EffectiveFrom); err != nil {
		return fmt.Errorf("%w: broker %q effective_from: %v", ErrInvalidSchedule, b.ID, err)
	}
	if b.EffectiveTo != "" {
		if err := validateDateString(b.EffectiveTo); err != nil {
			return fmt.Errorf("%w: broker %q effective_to: %v", ErrInvalidSchedule, b.ID, err)
		}
		if b.EffectiveTo <= b.EffectiveFrom {
			return fmt.Errorf("%w: broker %q effective_to must be after effective_from", ErrInvalidSchedule, b.ID)
		}
	}
	switch b.IPv6Status {
	case "verified", "unverified", "unsupported":
	default:
		return fmt.Errorf("%w: broker %q invalid ipv6_status %q", ErrInvalidSchedule, b.ID, b.IPv6Status)
	}
	if b.IPv6Status == "unsupported" && b.IPv6 {
		return fmt.Errorf("%w: broker %q cannot set ipv6=true when ipv6_status=unsupported", ErrInvalidSchedule, b.ID)
	}
	if len(b.Domains) == 0 {
		return fmt.Errorf("%w: broker %q must list at least one allowlisted domain", ErrInvalidSchedule, b.ID)
	}
	for _, d := range b.Domains {
		if strings.TrimSpace(d) == "" || strings.Contains(d, "://") || strings.Contains(d, "/") {
			return fmt.Errorf("%w: broker %q domain %q must be a bare hostname", ErrInvalidSchedule, b.ID, d)
		}
	}
	if err := validateHHMM(b.IntradaySquareOffIST); err != nil {
		return fmt.Errorf("%w: broker %q intraday_squareoff_ist: %v", ErrInvalidSchedule, b.ID, err)
	}
	if err := b.Brokerage.Validate(); err != nil {
		return fmt.Errorf("broker %q: %w", b.ID, err)
	}
	if strings.TrimSpace(b.ProbePatterns.PatternVersion) == "" {
		return fmt.Errorf("%w: broker %q missing probe_patterns.pattern_version", ErrInvalidSchedule, b.ID)
	}
	if len(b.ProbePatterns.ProbeInstruments) == 0 {
		return fmt.Errorf("%w: broker %q probe_patterns.probe_instruments cannot be empty", ErrInvalidSchedule, b.ID)
	}
	if len(b.Sources) == 0 {
		return fmt.Errorf("%w: broker %q must cite at least one source", ErrInvalidSchedule, b.ID)
	}
	for _, src := range b.Sources {
		if err := src.Validate(); err != nil {
			return fmt.Errorf("broker %q: %w", b.ID, err)
		}
	}
	return nil
}

func validateHHMM(s string) error {
	if len(s) != 5 || s[2] != ':' {
		return fmt.Errorf("time %q must be HH:MM", s)
	}
	t, err := time.Parse("15:04", s)
	if err != nil || t.Format("15:04") != s {
		return fmt.Errorf("time %q is not a valid HH:MM clock time", s)
	}
	return nil
}
