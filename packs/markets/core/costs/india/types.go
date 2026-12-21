// Package india implements the Indian securities transaction charges calculator
// for NSE and BSE equity and F&O orders: brokerage, STT, exchange transaction
// charges, SEBI turnover fee, IPFT, stamp duty, GST, and break-even metrics.
//
// Invariants:
//   - Pure and deterministic: no files, no network, no system clock. Callers
//     pass decoded data or JSON bytes and an explicit timestamp.
//   - All monetary arithmetic uses exact base-10 core/decimal values, rounded
//     half away from zero to the paisa (₹0.01) per charge line.
//   - Every statutory rate schedule is effective-dated with cited sources; a
//     lookup outside its effective dates returns ErrEffectiveDate.
//   - Fail closed: missing brokerage rules or unmatched segments return an
//     error rather than silently charging zero.

package india

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Sentinel errors returned by decoders and calculators.
var (
	// ErrInvalidSchedule wraps every rate card or broker schedule validation error.
	ErrInvalidSchedule = errors.New("costs/india: invalid schedule")
	// ErrEffectiveDate is returned when a lookup timestamp falls outside every
	// schedule's effective date window or is zero.
	ErrEffectiveDate = errors.New("costs/india: no rate schedule in force for date")
	// ErrNoBrokerageRule is returned when no brokerage rule in the broker
	// schedule covers a leg's segment, instrument kind, and product.
	ErrNoBrokerageRule = errors.New("costs/india: no matching brokerage rule")
)

// istZone is India Standard Time (UTC+05:30). IST has no daylight saving time,
// so a fixed zone keeps this package pure without calling time.LoadLocation.
var istZone = time.FixedZone("IST", 5*3600+30*60)

// Segment identifies an Indian exchange trading segment. Values match
// core/instrument.Segment constants.
type Segment string

const (
	SegmentNSEFO Segment = "NSE_FO"
	SegmentNSEEQ Segment = "NSE_EQ"
	SegmentBSEFO Segment = "BSE_FO"
	SegmentBSEEQ Segment = "BSE_EQ"
)

// Valid reports whether s is a supported Indian exchange segment.
func (s Segment) Valid() bool {
	switch s {
	case SegmentNSEFO, SegmentNSEEQ, SegmentBSEFO, SegmentBSEEQ:
		return true
	}
	return false
}

// InstrumentKind identifies the asset/contract class within a segment.
type InstrumentKind string

const (
	KindOption InstrumentKind = "option"
	KindFuture InstrumentKind = "future"
	KindEquity InstrumentKind = "equity"
)

// Valid reports whether k is a supported instrument kind.
func (k InstrumentKind) Valid() bool {
	switch k {
	case KindOption, KindFuture, KindEquity:
		return true
	}
	return false
}

// Product identifies how the broker holds and margins the position, matching
// core/order.Product.
type Product string

const (
	ProductIntraday Product = "intraday"
	ProductDelivery Product = "delivery"
	ProductCarry    Product = "carry"
)

// Valid reports whether p is a supported product type.
func (p Product) Valid() bool {
	switch p {
	case ProductIntraday, ProductDelivery, ProductCarry:
		return true
	}
	return false
}

// Side identifies an order direction or the side(s) a charge line applies to.
type Side string

const (
	SideBuy  Side = "buy"
	SideSell Side = "sell"
	SideBoth Side = "both"
)

// ParseSide parses a trade side ("buy"/"BUY", "sell"/"SELL").
func ParseSide(s string) (Side, bool) {
	switch Side(strings.ToLower(strings.TrimSpace(s))) {
	case SideBuy:
		return SideBuy, true
	case SideSell:
		return SideSell, true
	}
	return "", false
}

// ValidTradeSide reports whether s is buy or sell.
func (s Side) ValidTradeSide() bool {
	return s == SideBuy || s == SideSell
}

// ValidRuleSide reports whether s is buy, sell, or both.
func (s Side) ValidRuleSide() bool {
	return s == SideBuy || s == SideSell || s == SideBoth
}

// Opposite returns the reverse trade side (buy <-> sell).
func (s Side) Opposite() Side {
	if s == SideBuy {
		return SideSell
	}
	return SideBuy
}

// Basis defines what a charge line's rate is applied to.
type Basis string

const (
	// BasisTurnover charges rate × (price × quantity).
	BasisTurnover Basis = "turnover"
	// BasisPremium charges rate × (option premium × quantity).
	BasisPremium Basis = "premium"
	// BasisBrokeragePlusTxn charges rate × (brokerage + taxable exchange/SEBI/IPFT lines),
	// used for GST.
	BasisBrokeragePlusTxn Basis = "brokerage_plus_txn"
	// BasisFlatPerOrder charges a fixed INR amount per executed order leg.
	BasisFlatPerOrder Basis = "flat_per_order"
	// BasisFlatPerLot charges a fixed INR amount per traded lot.
	BasisFlatPerLot Basis = "flat_per_lot"
)

// Valid reports whether b is a supported charge basis.
func (b Basis) Valid() bool {
	switch b {
	case BasisTurnover, BasisPremium, BasisBrokeragePlusTxn, BasisFlatPerOrder, BasisFlatPerLot:
		return true
	}
	return false
}

// Standard charge line codes, matching Fair's contract codes plus IPFT.
const (
	CodeBrokerage   = "brokerage"
	CodeSTT         = "stt"
	CodeExchangeTxn = "exchange_txn"
	CodeSEBIFee     = "sebi_fee"
	CodeIPFT        = "ipft"
	CodeStampDuty   = "stamp_duty"
	CodeGST         = "gst"
)

// Source records the authoritative circular or pricing page backing a rate
// card or broker schedule.
type Source struct {
	ID          string `json:"id"`
	Title       string `json:"title,omitempty"`
	URL         string `json:"url"`
	RetrievedAt string `json:"retrieved_at"` // YYYY-MM-DD
	Note        string `json:"note,omitempty"`
}

// Validate checks that s carries an ID, URL, and valid YYYY-MM-DD retrieval date.
func (s Source) Validate() error {
	if strings.TrimSpace(s.ID) == "" {
		return fmt.Errorf("%w: source missing id", ErrInvalidSchedule)
	}
	if strings.TrimSpace(s.URL) == "" {
		return fmt.Errorf("%w: source %q missing url", ErrInvalidSchedule, s.ID)
	}
	if err := validateDateString(s.RetrievedAt); err != nil {
		return fmt.Errorf("%w: source %q retrieved_at: %v", ErrInvalidSchedule, s.ID, err)
	}
	return nil
}

// ValidationError reports bad calculator input. LegIndex is the 0-based index
// into Request.Legs, or -1 when the error is not about a specific leg.
type ValidationError struct {
	Field    string
	LegIndex int
	Message  string
}

func (e *ValidationError) Error() string {
	if e.LegIndex >= 0 {
		return fmt.Sprintf("leg %d: %s: %s", e.LegIndex, e.Field, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// validateDateString checks that s is a strict YYYY-MM-DD calendar date.
func validateDateString(s string) error {
	if len(s) != 10 {
		return fmt.Errorf("date %q must be YYYY-MM-DD", s)
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil || t.Format("2006-01-02") != s {
		return fmt.Errorf("date %q is not a valid YYYY-MM-DD calendar date", s)
	}
	return nil
}

// istDateString formats t as its YYYY-MM-DD date in India Standard Time.
func istDateString(t time.Time) string {
	return t.In(istZone).Format("2006-01-02")
}
