// From dedun/core/instrument/instrument.go, 5 Dec 2026; changes: module path renamed; added Segment type and NSE/BSE constants.

// Package instrument describes what can be traded on a venue and the contract
// arithmetic that turns quantities and prices into money.
//
// Invariants:
//   - A Spec's ID is derived from its economic terms (see CanonicalID), never
//     from the venue symbol, so a venue renaming a symbol does not change the
//     instrument's identity. Validate rejects a Spec whose ID disagrees.
//   - Every quantity is in the Spec's QuantityUnit. Base units, quote face
//     value and contract counts are never mixed; Multiplier converts.
//   - Linear contracts and spot settle in the quote asset; inverse contracts
//     settle in the base asset. Monetary results carry their asset (see
//     core/money), so a BTC profit can't be added to a USDT one.
//   - Arithmetic is exact until a result is rounded by the caller's
//     decimal.Rounding, typically the settle asset's ledger precision.
//   - Specs are plain data; venue rules such as tick and lot sizes come from
//     reference data, never from conditionals in code.
package instrument

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
)

// ErrInvalidSpec is wrapped by every Spec, Series and TickRule validation
// failure.
var ErrInvalidSpec = errors.New("instrument: invalid spec")

// Kind is the instrument family.
type Kind string

// Instrument kinds.
const (
	Spot      Kind = "spot"
	Perpetual Kind = "perpetual"
	Future    Kind = "future"
	Option    Kind = "option"
)

// Valid reports whether k is a defined kind.
func (k Kind) Valid() bool {
	switch k {
	case Spot, Perpetual, Future, Option:
		return true
	}
	return false
}

// Expires reports whether instruments of kind k have an expiry.
func (k Kind) Expires() bool { return k == Future || k == Option }

// ContractType says how a contract's value moves with price.
type ContractType string

// Contract types.
const (
	// Linear contracts are worth quantity × price in the quote asset and
	// settle in it. Spot is always linear.
	Linear ContractType = "linear"
	// Inverse contracts have a fixed face value in the quote asset, are worth
	// face value ÷ price in the base asset, and settle in the base asset.
	Inverse ContractType = "inverse"
)

// QuantityUnit is what an order quantity counts.
type QuantityUnit string

// Quantity units.
const (
	// UnitBase counts base-asset units, such as BTC.
	UnitBase QuantityUnit = "base"
	// UnitQuote counts quote-asset face value, such as USD on an inverse
	// perpetual.
	UnitQuote QuantityUnit = "quote"
	// UnitContracts counts contracts, each worth ContractSize of
	// ContractSizeAsset.
	UnitContracts QuantityUnit = "contracts"
)

// Right is an option's right.
type Right string

// Option rights.
const (
	Call Right = "call"
	Put  Right = "put"
)

// ExerciseStyle is when an option can be exercised.
type ExerciseStyle string

// Exercise styles.
const (
	European ExerciseStyle = "european"
	American ExerciseStyle = "american"
)

// SettlementMethod is how a dated contract settles at expiry.
type SettlementMethod string

// Settlement methods.
const (
	Cash     SettlementMethod = "cash"
	Physical SettlementMethod = "physical"
)

// Segment identifies the exchange trading segment an instrument belongs to.
// Indian exchange segments use the NSE/BSE codes below; legacy lower-case
// venue segment names are also accepted by Terms.Validate.
type Segment string

// Indian exchange segments.
const (
	SegmentNSEEQ Segment = "NSE_EQ"
	SegmentNSEFO Segment = "NSE_FO"
	SegmentBSEEQ Segment = "BSE_EQ"
	SegmentBSEFO Segment = "BSE_FO"
)

// Valid reports whether s is a defined Indian exchange segment.
func (s Segment) Valid() bool {
	switch s {
	case SegmentNSEEQ, SegmentNSEFO, SegmentBSEEQ, SegmentBSEFO:
		return true
	}
	return false
}

// ID is a canonical instrument identifier; see Spec.CanonicalID.
type ID string

// Venue returns the venue an ID belongs to: the part before the first ':'.
func (id ID) Venue() string {
	venue, _, _ := strings.Cut(string(id), ":")
	return venue
}

// Terms are the economic and trading terms shared by every instrument of a
// series. A Spec adds the terms that pin one instrument (expiry, strike,
// right).
type Terms struct {
	// Venue is the counterparty, lower-case: "binance", "deribit".
	Venue string `json:"venue"`
	// Segment is the exchange or venue segment the instrument trades in, such
	// as SegmentNSEEQ, SegmentNSEFO, or a lower-case venue segment; empty when
	// unset.
	Segment      Segment      `json:"segment,omitempty"`
	Kind         Kind         `json:"kind"`
	ContractType ContractType `json:"contract_type"`
	// Base is the asset being priced: the underlying for derivatives.
	Base money.Asset `json:"base"`
	// Quote is the asset prices are quoted in. For an option it is the
	// premium asset, which may equal Base (premium in BTC per 1 BTC).
	Quote money.Asset `json:"quote"`
	// Settle is the asset profit, loss, fees on notional and margin settle in.
	Settle       money.Asset  `json:"settle"`
	QuantityUnit QuantityUnit `json:"quantity_unit"`
	// ContractSize is the value of one contract in ContractSizeAsset. It is
	// set only when QuantityUnit is UnitContracts.
	ContractSize      decimal.Decimal `json:"contract_size,omitzero"`
	ContractSizeAsset money.Asset     `json:"contract_size_asset,omitempty"`
	PriceTicks        TickRule        `json:"price_ticks"`
	// QuantityStep is the lot step; every order quantity is a multiple of it.
	QuantityStep decimal.Decimal  `json:"quantity_step"`
	MinQuantity  decimal.Decimal  `json:"min_quantity"`
	MaxQuantity  *decimal.Decimal `json:"max_quantity,omitempty"`
	// MinNotional is the smallest order value in the quote asset: quantity ×
	// multiplier × price for linear instruments, face value for inverse ones.
	MinNotional *decimal.Decimal `json:"min_notional,omitempty"`
	// Underlying names the index a derivative tracks, such as "btc_usd".
	Underlying string `json:"underlying,omitempty"`
	// StrikeAsset is the asset an option's strike is quoted in.
	StrikeAsset money.Asset      `json:"strike_asset,omitempty"`
	Exercise    ExerciseStyle    `json:"exercise,omitempty"`
	Settlement  SettlementMethod `json:"settlement,omitempty"`
}

// Spec fully describes one tradable instrument.
type Spec struct {
	ID ID `json:"id"`
	// Symbol is the venue's own name for the instrument. It is metadata: it
	// routes orders but does not identify the instrument.
	Symbol string `json:"symbol"`
	Terms
	Expiry time.Time       `json:"expiry,omitzero"`
	Strike decimal.Decimal `json:"strike,omitzero"`
	Right  Right           `json:"right,omitempty"`
	// Extensions carries venue-specific attributes that core logic must not
	// depend on, such as a venue's own filter flags.
	Extensions map[string]string `json:"extensions,omitempty"`
}

// expiryLayout formats expiries in IDs: UTC to the minute.
const expiryLayout = "20060102T1504Z"

// pair returns "BASE-QUOTE" for IDs; options use the strike asset as the
// quote side, since their premium asset may equal the base.
func (t Terms) pair() string {
	if t.Kind == Option {
		return string(t.Base) + "-" + string(t.StrikeAsset)
	}
	return string(t.Base) + "-" + string(t.Quote)
}

// seriesID returns the ID prefix shared by every instrument with these terms.
func (t Terms) seriesID() ID {
	id := t.Venue + ":" + string(t.Kind) + ":" + t.pair()
	if t.Kind != Spot {
		id += ":" + string(t.Settle)
	}
	return ID(id)
}

// CanonicalID derives the instrument's ID from its terms:
//
//	spot       venue:spot:BASE-QUOTE                          binance:spot:BTC-USDT
//	perpetual  venue:perpetual:BASE-QUOTE:SETTLE              deribit:perpetual:BTC-USD:BTC
//	future     venue:future:BASE-QUOTE:SETTLE:EXPIRY          binance:future:BTC-USDT:USDT:20261225T0800Z
//	option     venue:option:BASE-STRIKE:SETTLE:EXPIRY:K:C|P   deribit:option:BTC-USD:BTC:20261014T0800Z:73000:C
//
// The settle asset distinguishes linear from inverse contracts on the same
// pair; the segment is routing, not identity, and is left out.
func (s Spec) CanonicalID() ID {
	id := string(s.seriesID())
	if s.Kind.Expires() {
		id += ":" + s.Expiry.UTC().Format(expiryLayout)
	}
	if s.Kind == Option {
		right := "C"
		if s.Right == Put {
			right = "P"
		}
		id += ":" + s.Strike.String() + ":" + right
	}
	return ID(id)
}

// Multiplier returns what one quantity unit is worth, and in which asset: one
// base unit, one quote unit of face value, or ContractSize of
// ContractSizeAsset.
func (t Terms) Multiplier() (decimal.Decimal, money.Asset) {
	switch t.QuantityUnit {
	case UnitBase:
		return decimal.FromInt(1), t.Base
	case UnitQuote:
		return decimal.FromInt(1), t.Quote
	default:
		return t.ContractSize, t.ContractSizeAsset
	}
}

// Validate checks that the terms are complete and internally consistent.
func (t Terms) Validate() error {
	if err := validateName("venue", t.Venue, true); err != nil {
		return err
	}
	if t.Segment != "" && !t.Segment.Valid() {
		if err := validateName("segment", string(t.Segment), false); err != nil {
			return err
		}
	}
	if !t.Kind.Valid() {
		return invalid("unknown kind %q", t.Kind)
	}
	if t.ContractType != Linear && t.ContractType != Inverse {
		return invalid("unknown contract type %q", t.ContractType)
	}
	for name, asset := range map[string]money.Asset{"base": t.Base, "quote": t.Quote, "settle": t.Settle} {
		if err := asset.Validate(); err != nil {
			return invalid("%s asset: %v", name, err)
		}
	}
	if err := t.validateAssets(); err != nil {
		return err
	}
	if err := t.validateQuantityUnit(); err != nil {
		return err
	}
	if err := t.PriceTicks.Validate(); err != nil {
		return err
	}
	if !t.QuantityStep.IsPositive() {
		return invalid("quantity step %s must be positive", t.QuantityStep)
	}
	if !t.MinQuantity.IsPositive() || !t.MinQuantity.IsMultipleOf(t.QuantityStep) {
		return invalid("minimum quantity %s must be a positive multiple of the step %s", t.MinQuantity, t.QuantityStep)
	}
	if t.MaxQuantity != nil && t.MaxQuantity.LessThan(t.MinQuantity) {
		return invalid("maximum quantity %s is below the minimum %s", *t.MaxQuantity, t.MinQuantity)
	}
	if t.MinNotional != nil && !t.MinNotional.IsPositive() {
		return invalid("minimum notional %s must be positive when set", *t.MinNotional)
	}
	return t.validateDated()
}

func (t Terms) validateAssets() error {
	switch t.Kind {
	case Spot:
		if t.ContractType != Linear {
			return invalid("spot is always linear")
		}
		if t.Settle != t.Quote {
			return invalid("spot settles in its quote asset %s, not %s", t.Quote, t.Settle)
		}
	case Perpetual, Future:
		if t.ContractType == Linear && t.Settle != t.Quote {
			return invalid("a linear %s settles in its quote asset %s, not %s", t.Kind, t.Quote, t.Settle)
		}
		if t.ContractType == Inverse && t.Settle != t.Base {
			return invalid("an inverse %s settles in its base asset %s, not %s", t.Kind, t.Base, t.Settle)
		}
	case Option:
		if err := t.StrikeAsset.Validate(); err != nil {
			return invalid("strike asset: %v", err)
		}
		if t.ContractType == Linear && (t.Settle != t.StrikeAsset || t.Quote != t.Settle) {
			return invalid("a linear option quotes and settles in its strike asset %s", t.StrikeAsset)
		}
		if t.ContractType == Inverse && (t.Settle != t.Base || t.Quote != t.Base) {
			return invalid("an inverse option quotes and settles in its base asset %s", t.Base)
		}
		return nil
	}
	if t.Base == t.Quote {
		return invalid("base and quote are both %s", t.Base)
	}
	if t.StrikeAsset != "" {
		return invalid("only options have a strike asset")
	}
	return nil
}

func (t Terms) validateQuantityUnit() error {
	// The asset a contract's size is counted in follows how its value moves:
	// base units for linear contracts and options, face value for inverse
	// perpetuals and futures.
	sizeAsset := t.Base
	allowed := UnitBase
	if t.ContractType == Inverse && t.Kind != Option {
		sizeAsset, allowed = t.Quote, UnitQuote
	}
	switch t.QuantityUnit {
	case allowed:
		if !t.ContractSize.IsZero() || t.ContractSizeAsset != "" {
			return invalid("a contract size is only set when quantities count contracts")
		}
	case UnitContracts:
		if !t.ContractSize.IsPositive() {
			return invalid("contract size %s must be positive", t.ContractSize)
		}
		if t.ContractSizeAsset != sizeAsset {
			return invalid("a %s %s counts contract size in %s, not %q", t.ContractType, t.Kind, sizeAsset, t.ContractSizeAsset)
		}
	default:
		return invalid("a %s %s cannot use quantity unit %q", t.ContractType, t.Kind, t.QuantityUnit)
	}
	return nil
}

func (t Terms) validateDated() error {
	if t.Kind == Spot && t.Underlying != "" {
		return invalid("spot has no underlying index")
	}
	if t.Kind.Expires() {
		if t.Settlement != Cash && t.Settlement != Physical {
			return invalid("a %s needs a settlement method, got %q", t.Kind, t.Settlement)
		}
	} else if t.Settlement != "" {
		return invalid("a %s has no settlement method", t.Kind)
	}
	if t.Kind == Option {
		if t.Exercise != European && t.Exercise != American {
			return invalid("an option needs an exercise style, got %q", t.Exercise)
		}
	} else if t.Exercise != "" {
		return invalid("only options have an exercise style")
	}
	return nil
}

// Validate checks the terms, the instrument-specific fields and that ID is
// the canonical ID.
func (s Spec) Validate() error {
	if err := s.Terms.Validate(); err != nil {
		return fmt.Errorf("%s: %w", s.ID, err)
	}
	if strings.TrimSpace(s.Symbol) == "" || strings.TrimSpace(s.Symbol) != s.Symbol {
		return fmt.Errorf("%s: %w: venue symbol %q is empty or padded", s.ID, ErrInvalidSpec, s.Symbol)
	}
	if err := s.validateInstrumentFields(); err != nil {
		return fmt.Errorf("%s: %w", s.ID, err)
	}
	if want := s.CanonicalID(); s.ID != want {
		return fmt.Errorf("%w: ID %q does not match its terms; want %q", ErrInvalidSpec, s.ID, want)
	}
	return nil
}

func (s Spec) validateInstrumentFields() error {
	if s.Kind.Expires() {
		if s.Expiry.IsZero() {
			return invalid("a %s needs an expiry", s.Kind)
		}
		if s.Expiry.Location() != time.UTC || s.Expiry.Second() != 0 || s.Expiry.Nanosecond() != 0 {
			return invalid("expiry %s must be UTC and whole minutes", s.Expiry.Format(time.RFC3339Nano))
		}
	} else if !s.Expiry.IsZero() {
		return invalid("a %s has no expiry", s.Kind)
	}
	if s.Kind == Option {
		if !s.Strike.IsPositive() {
			return invalid("strike %s must be positive", s.Strike)
		}
		if s.Right != Call && s.Right != Put {
			return invalid("unknown option right %q", s.Right)
		}
	} else if !s.Strike.IsZero() || s.Right != "" {
		return invalid("only options have a strike and right")
	}
	return nil
}

// validateName checks a lower-case identifier such as a venue or segment.
func validateName(field, value string, required bool) error {
	if value == "" {
		if required {
			return invalid("%s is required", field)
		}
		return nil
	}
	previousDash := true
	for i := 0; i < len(value); i++ {
		c := value[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
			previousDash = false
		case c == '-' && !previousDash:
			previousDash = true
		default:
			return invalid("%s %q must be lower-case letters and digits joined by single dashes", field, value)
		}
	}
	if previousDash {
		return invalid("%s %q ends with a dash", field, value)
	}
	return nil
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalidSpec, fmt.Sprintf(format, args...))
}
