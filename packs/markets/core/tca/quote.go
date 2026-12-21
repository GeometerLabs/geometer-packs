// From fairstake/trader/pkg/tca/quote.go, 6 Dec 2026; changes: moved into
// core/tca, added exact decimal quote constructor and MidDecimal helper.
package tca

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Quote is a server-side bid/ask snapshot with the clock it is stamped with
// at its source. A price the client sent is never a Quote.
type Quote struct {
	Bid     float64 `json:"bid"`
	Ask     float64 `json:"ask"`
	BidSize uint32  `json:"bid_size"`
	AskSize uint32  `json:"ask_size"`
	// SourceTime is the quote's own time: the exchange timestamp when the
	// feed carries one, else the producer's. Never the local wall clock.
	SourceTime time.Time `json:"source_time"`
	// SourceClock says which clock SourceTime is: "exchange" or "producer".
	SourceClock string `json:"source_clock"`
	// ReceivedAt is when the market data feed received the quote (zero when
	// not reported).
	ReceivedAt time.Time `json:"received_at,omitzero"`
	// CapturedAt is when the execution engine took the snapshot.
	CapturedAt time.Time `json:"captured_at"`
}

// QuoteFromDecimal constructs a Quote from exact core/decimal bid and ask prices.
func QuoteFromDecimal(bid, ask decimal.Decimal, bidSize, askSize uint32, sourceTime time.Time, sourceClock string, capturedAt time.Time) Quote {
	return Quote{
		Bid:         bid.Float64(),
		Ask:         ask.Float64(),
		BidSize:     bidSize,
		AskSize:     askSize,
		SourceTime:  sourceTime,
		SourceClock: sourceClock,
		CapturedAt:  capturedAt,
	}
}

// Problem is why q cannot be a benchmark, or "" when it can: a two-sided,
// uncrossed book with a source timestamp.
func (q Quote) Problem() string {
	switch {
	case q.Bid <= 0 || q.Ask <= 0:
		return "quote has no two-sided bid/ask"
	case q.Ask < q.Bid:
		return "quote is crossed"
	case q.SourceTime.IsZero():
		return "quote carries no source timestamp"
	}
	return ""
}

// Age is how old the quote already was when it was captured.
func (q Quote) Age() time.Duration { return q.CapturedAt.Sub(q.SourceTime) }

// sum4 is bid+ask at 1/10000 major unit: twice the mid, exact.
func (q Quote) sum4() int64 { return px4(q.Bid) + px4(q.Ask) }

// Mid is the midpoint in major units (for display; the math uses sum4).
func (q Quote) Mid() float64 { return (q.Bid + q.Ask) / 2 }

// MidDecimal returns the exact midpoint as a core/decimal value.
func (q Quote) MidDecimal() decimal.Decimal {
	s := decimal.New(q.sum4(), 4)
	mid, _ := s.Quo(decimal.FromInt(2), 5, decimal.ToNearestAway)
	return mid
}

// Benchmark is one benchmark price: a quote, or why there is none. Unknown
// is never 0.
type Benchmark struct {
	Quote  *Quote `json:"quote"`
	Status string `json:"status"` // "known" | "unknown"
	Reason string `json:"reason,omitempty"`
	// EvidenceRef names the durable evidence a decision quote came from;
	// empty for an arrival quote.
	EvidenceRef string `json:"evidence_ref,omitempty"`
}

// Known builds a known benchmark. Known with a quote that has a Problem
// becomes Unknown with that problem as its reason.
func Known(q Quote) Benchmark {
	if p := q.Problem(); p != "" {
		return Unknown(p)
	}
	return Benchmark{Quote: &q, Status: "known"}
}

// Unknown is a benchmark with no usable price.
func Unknown(reason string) Benchmark { return Benchmark{Status: "unknown", Reason: reason} }

// KnownQuote returns the quote and true for a known benchmark.
func (b Benchmark) KnownQuote() (Quote, bool) {
	if b.Status == "known" && b.Quote != nil {
		return *b.Quote, true
	}
	return Quote{}, false
}

// reasonOr is the benchmark's unknown reason, with a default.
func (b Benchmark) reasonOr(name string) string {
	if b.Reason != "" {
		return b.Reason
	}
	return fmt.Sprintf("%s benchmark not recorded", name)
}
