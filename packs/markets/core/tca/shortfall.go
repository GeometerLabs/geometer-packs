// From fairstake/trader/pkg/tca/shortfall.go, 6 Dec 2026; changes: moved into
// core/tca, adapted Side to interoperate cleanly with core/order and
// core/costs/india, added exact Decimal/Money helpers and arrival slippage bps.
package tca

import (
	"fmt"
	"strings"

	"github.com/GeometerLabs/markets/core/costs/india"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Side is an order direction. Both lowercase ("buy"/"sell", matching core/order
// and core/costs/india) and uppercase ("BUY"/"SELL") forms are accepted.
type Side string

const (
	SideBuy  Side = "buy"
	SideSell Side = "sell"
)

// SideFromOrder converts a core/order.Side into a tca.Side.
func SideFromOrder(s order.Side) Side {
	switch s {
	case order.Buy:
		return SideBuy
	case order.Sell:
		return SideSell
	default:
		return Side(s)
	}
}

// SideFromIndia converts a core/costs/india.Side into a tca.Side.
func SideFromIndia(s india.Side) Side {
	switch s {
	case india.SideBuy:
		return SideBuy
	case india.SideSell:
		return SideSell
	default:
		return Side(s)
	}
}

// ToIndiaSide converts s into a core/costs/india.Side.
func (s Side) ToIndiaSide() (india.Side, bool) {
	switch strings.ToLower(strings.TrimSpace(string(s))) {
	case "buy":
		return india.SideBuy, true
	case "sell":
		return india.SideSell, true
	default:
		return "", false
	}
}

// Sign is +1 for a buy and -1 for a sell, 0 for anything else.
func Sign(s Side) int {
	switch strings.ToLower(strings.TrimSpace(string(s))) {
	case "buy":
		return 1
	case "sell":
		return -1
	}
	return 0
}

// Amount is a signed monetary amount in integer minor units (paise/cents), or
// unknown. Positive is a cost. JSON always carries both keys so a real zero
// never looks like an unknown.
type Amount struct {
	Paise         *int64  `json:"paise"`
	UnknownReason *string `json:"unknown_reason"`
}

// KnownAmount builds a known amount in minor units.
func KnownAmount(minor int64) Amount { return Amount{Paise: &minor} }

// UnknownAmount builds an unknown amount with the reason it could not be computed.
func UnknownAmount(reason string) Amount { return Amount{UnknownReason: &reason} }

// Known reports whether the amount has a value.
func (a Amount) Known() bool { return a.Paise != nil }

// Value returns the minor-unit amount and whether it is known.
func (a Amount) Value() (int64, bool) {
	if a.Paise == nil {
		return 0, false
	}
	return *a.Paise, true
}

// Decimal returns the amount as an exact core/decimal value in major units for
// currency (or zero, false when unknown).
func (a Amount) Decimal(currency string) (decimal.Decimal, bool) {
	v, ok := a.Value()
	if !ok {
		return decimal.Zero, false
	}
	return MinorToDecimal(v, int32(CurrencyDecimals(currency))), true
}

// Money returns the amount as a Markets money.Amount for currency (or zero,
// false when unknown).
func (a Amount) Money(currency string) (money.Amount, bool) {
	v, ok := a.Value()
	if !ok {
		return money.Amount{}, false
	}
	return MinorToMoney(v, currency), true
}

func (a Amount) reason() string {
	if a.UnknownReason != nil {
		return *a.UnknownReason
	}
	return "unknown"
}

// Input is one child order's execution facts and benchmarks.
type Input struct {
	Side         Side
	OrderedUnits int
	FilledUnits  int
	AvgFillPrice float64 // major units per unit; read only when FilledUnits > 0

	// Decision is the verifiable decision-time quote (m0); Arrival the quote
	// at order receipt (ma); End the quote at the predeclared end time.
	Decision, Arrival, End Benchmark

	// ExplicitCharges is the child's charges in minor units, nil when not known.
	ExplicitCharges *int64
	ChargesReason   string
}

// Shortfall is the implementation-shortfall decomposition of one child order
// (or, aggregated, of a multi-leg structure). Every amount is unknown unless
// the benchmarks it needs are known.
//
//	implementation = sign * units * (p - m0) + explicit charges
//	delay          = sign * units * (ma - m0)
//	execution      = sign * units * (p - ma)
//	opportunity    = sign * unexecuted * (mEnd - m0)      (kept separate)
//
// QuotedHalfSpread is an attribution INSIDE execution (what crossing the
// touch from the arrival mid costs on the filled units), and ExecutionResidual
// is what is left of execution after it: depth walked, quote drift, and
// improvement. They are two views of the one execution number, never added to
// it and never added to a modelled spread estimate. Each amount is rounded to
// minor units once from an exact integer value, so delay + execution can differ
// from the price part of implementation by one minor unit.
type Shortfall struct {
	Sign             int    `json:"sign"`
	FilledUnits      int    `json:"filled_units"`
	UnexecutedUnits  int    `json:"unexecuted_units"`
	Implementation   Amount `json:"implementation_shortfall"`
	Delay            Amount `json:"delay"`
	Execution        Amount `json:"execution"`
	ExplicitCharges  Amount `json:"explicit_charges"`
	QuotedHalfSpread Amount `json:"quoted_half_spread"`
	// ExecutionResidual = Execution - QuotedHalfSpread.
	ExecutionResidual Amount `json:"execution_residual"`
	Opportunity       Amount `json:"opportunity_cost"`
	// ImplementationWithOpportunity = Implementation + Opportunity, the
	// standard total when part of the order did not fill.
	ImplementationWithOpportunity Amount `json:"implementation_with_opportunity"`
}

// Compute decomposes one child order. A component whose benchmark is not
// known is unknown with the reason; nothing is defaulted to 0. A child with no
// filled units has exact-zero price components (nothing was bought or sold at
// a price) whatever the benchmarks.
func Compute(in Input) Shortfall {
	sign := Sign(in.Side)
	out := Shortfall{Sign: sign, FilledUnits: in.FilledUnits, UnexecutedUnits: max(in.OrderedUnits-in.FilledUnits, 0)}
	if sign == 0 {
		bad := UnknownAmount(fmt.Sprintf("unknown side %q", in.Side))
		out.Implementation, out.Delay, out.Execution, out.ExplicitCharges = bad, bad, bad, bad
		out.QuotedHalfSpread, out.ExecutionResidual, out.Opportunity, out.ImplementationWithOpportunity = bad, bad, bad, bad
		return out
	}
	units := int64(in.FilledUnits)
	s := int64(sign)
	dec, decOK := in.Decision.KnownQuote()
	arr, arrOK := in.Arrival.KnownQuote()
	end, endOK := in.End.KnownQuote()

	switch {
	case in.ExplicitCharges != nil:
		out.ExplicitCharges = KnownAmount(*in.ExplicitCharges)
	case in.ChargesReason != "":
		out.ExplicitCharges = UnknownAmount(in.ChargesReason)
	default:
		out.ExplicitCharges = UnknownAmount("charges not priced")
	}

	p4 := px4(in.AvgFillPrice)
	filled := units > 0

	// Delay: decision to arrival, on the filled units.
	switch {
	case !filled:
		out.Delay = KnownAmount(0)
	case decOK && arrOK:
		out.Delay = KnownAmount(paiseFromTwiceE4(s * units * (arr.sum4() - dec.sum4())))
	default:
		out.Delay = UnknownAmount(joinReasons(!decOK, in.Decision.reasonOr("decision"), !arrOK, in.Arrival.reasonOr("arrival")))
	}

	// Execution: arrival to fill.
	switch {
	case !filled:
		out.Execution = KnownAmount(0)
		out.QuotedHalfSpread = KnownAmount(0)
		out.ExecutionResidual = KnownAmount(0)
	case arrOK:
		out.Execution = KnownAmount(paiseFromTwiceE4(s * units * (2*p4 - arr.sum4())))
		// Half the quoted spread on the filled units: units * (ask-bid) / 2.
		out.QuotedHalfSpread = KnownAmount(paiseFromTwiceE4(units * (px4(arr.Ask) - px4(arr.Bid))))
		exec, _ := out.Execution.Value()
		half, _ := out.QuotedHalfSpread.Value()
		out.ExecutionResidual = KnownAmount(exec - half)
	default:
		r := UnknownAmount(in.Arrival.reasonOr("arrival"))
		out.Execution, out.QuotedHalfSpread, out.ExecutionResidual = r, r, r
	}

	// Implementation shortfall: decision to fill, plus explicit charges.
	switch {
	case !filled:
		if c, ok := out.ExplicitCharges.Value(); ok {
			out.Implementation = KnownAmount(c)
		} else {
			out.Implementation = UnknownAmount(out.ExplicitCharges.reason())
		}
	case decOK && out.ExplicitCharges.Known():
		c, _ := out.ExplicitCharges.Value()
		out.Implementation = KnownAmount(paiseFromTwiceE4(s*units*(2*p4-dec.sum4())) + c)
	default:
		out.Implementation = UnknownAmount(joinReasons(!decOK, in.Decision.reasonOr("decision"), !out.ExplicitCharges.Known(), out.ExplicitCharges.reason()))
	}

	// Opportunity cost of the unexecuted quantity, at the predeclared end.
	un := int64(out.UnexecutedUnits)
	switch {
	case un == 0:
		out.Opportunity = KnownAmount(0)
	case decOK && endOK:
		out.Opportunity = KnownAmount(paiseFromTwiceE4(s * un * (end.sum4() - dec.sum4())))
	default:
		out.Opportunity = UnknownAmount(joinReasons(!decOK, in.Decision.reasonOr("decision"), !endOK, in.End.reasonOr("end-time")))
	}

	imp, impOK := out.Implementation.Value()
	opp, oppOK := out.Opportunity.Value()
	switch {
	case impOK && oppOK:
		out.ImplementationWithOpportunity = KnownAmount(imp + opp)
	default:
		out.ImplementationWithOpportunity = UnknownAmount(joinReasons(!impOK, out.Implementation.reason(), !oppOK, out.Opportunity.reason()))
	}
	return out
}

// ArrivalSlippageBps computes arrival-price execution slippage in basis points:
// sign * (avgFillPrice - arrivalMid) / arrivalMid * 10000.
// Positive bps indicates adverse slippage (cost); negative bps indicates price
// improvement. Returns (0, false) when side is invalid, fillPrice is not
// positive, or the arrival benchmark is unknown.
func ArrivalSlippageBps(side Side, arrival Benchmark, avgFillPrice float64) (float64, bool) {
	sign := Sign(side)
	if sign == 0 || avgFillPrice <= 0 {
		return 0, false
	}
	arr, ok := arrival.KnownQuote()
	if !ok {
		return 0, false
	}
	sum4 := arr.sum4()
	if sum4 <= 0 {
		return 0, false
	}
	p4 := px4(avgFillPrice)
	// Exact: sign * (p - mid) / mid * 10000 = sign * (2*p4 - sum4) / sum4 * 10000.
	bps := float64(int64(sign)*(2*p4-sum4)) * 10000.0 / float64(sum4)
	return bps, true
}

func joinReasons(aBad bool, a string, bBad bool, b string) string {
	var parts []string
	if aBad {
		parts = append(parts, a)
	}
	if bBad {
		parts = append(parts, b)
	}
	return strings.Join(parts, "; ")
}

// Aggregate sums the children of one structure. A component is known only if
// it is known on every child; one unknown child makes the structure's figure
// unknown, never a partial sum.
func Aggregate(children []Shortfall) Shortfall {
	out := Shortfall{}
	if len(children) == 0 {
		return out
	}
	sum := func(pick func(Shortfall) Amount) Amount {
		var total int64
		for _, c := range children {
			v, ok := pick(c).Value()
			if !ok {
				return UnknownAmount(pick(c).reason())
			}
			total += v
		}
		return KnownAmount(total)
	}
	for _, c := range children {
		out.FilledUnits += c.FilledUnits
		out.UnexecutedUnits += c.UnexecutedUnits
	}
	out.Implementation = sum(func(s Shortfall) Amount { return s.Implementation })
	out.Delay = sum(func(s Shortfall) Amount { return s.Delay })
	out.Execution = sum(func(s Shortfall) Amount { return s.Execution })
	out.ExplicitCharges = sum(func(s Shortfall) Amount { return s.ExplicitCharges })
	out.QuotedHalfSpread = sum(func(s Shortfall) Amount { return s.QuotedHalfSpread })
	out.ExecutionResidual = sum(func(s Shortfall) Amount { return s.ExecutionResidual })
	out.Opportunity = sum(func(s Shortfall) Amount { return s.Opportunity })
	out.ImplementationWithOpportunity = sum(func(s Shortfall) Amount { return s.ImplementationWithOpportunity })
	return out
}
