// From fairstake/trader/pkg/risk/policy.go, 5 Dec 2026; changes: package renamed to optrisk.

// Structure-eligibility policy applied by pre-trade option risk checks.
//
// A structure may be opened only when its loss has a contractual bound under
// Bounds: no uncovered short call or future, no naked short put (one not
// covered by a put bought or a future of known expiry sold), and no short
// option outliving the cover that bounds it. Shares count as cover only when
// the account's holding is verified; a client-supplied holding makes the
// structure indicative, never executable. Reducing or closing exposure is
// always eligible, so a user is never stopped from taking risk off.
package optrisk

// PolicyVersion names the rule set. Responses and decision records carry it, so
// a verdict can be traced to the rules that admitted it.
//
// v2 lets a future sold cover a put sold when the future's expiry is known, as
// Bounds does: a reversal (long call, short put, short future) is eligible,
// while a short put and a short future alone, a synthetic short call, stay
// unbounded. v1 covered a short put only with a long put.
const PolicyVersion = "defined-risk-v2"

// PolicyAction is what an order does to the account's exposure.
type PolicyAction string

const (
	// PolicyOpen opens a structure or adds to one.
	PolicyOpen PolicyAction = "open"
	// PolicyReduce closes or shrinks existing exposure; the caller has checked that
	// it does.
	PolicyReduce PolicyAction = "reduce"
)

// PolicyStatus is the policy's verdict.
type PolicyStatus string

const (
	// PolicyEligible structures may be executed.
	PolicyEligible PolicyStatus = "eligible"
	// PolicyIndicative structures are bounded only by a holding that is not
	// verified. They may be shown as an illustration but never executed until
	// the owning service verifies the holding.
	PolicyIndicative PolicyStatus = "indicative"
	// PolicyIneligible structures are excluded from every path.
	PolicyIneligible PolicyStatus = "ineligible"
)

// PolicyReason is a machine-readable cause for a non-eligible verdict.
type PolicyReason string

const (
	ReasonNoLegs          PolicyReason = "no_legs"
	ReasonMixedUnderlying PolicyReason = "mixed_underlying"
	ReasonUnpricedLeg     PolicyReason = "unpriced_leg"
	// ReasonNakedShortPut: more put units sold than put units bought plus
	// units sold of futures whose expiry is known. The loss is finite at a
	// zero price but the structure is not defined-risk.
	ReasonNakedShortPut PolicyReason = "naked_short_put"
	// ReasonUnboundedLoss: more calls and futures sold than bought and held, or
	// a short option that expires after the structure's first expiry.
	ReasonUnboundedLoss PolicyReason = "unbounded_loss"
	// ReasonUnverifiedCover: bounded only by shares whose holding is not
	// verified.
	ReasonUnverifiedCover PolicyReason = "unverified_holding_cover"
)

// PolicyHolding is the account's shares of the structure's underlying that are free
// to cover new short calls: already net of shares covering other open short
// calls.
type PolicyHolding struct {
	Units    int
	Verified bool
}

// PolicyRequest is one structure on one underlying.
type PolicyRequest struct {
	Action PolicyAction
	Legs   []Leg
	// Underlyings optionally names each leg's underlying; more than one
	// distinct non-empty name makes the structure ineligible, because Bounds
	// assumes a single price.
	Underlyings []string
	Holding     *PolicyHolding
}

// PolicyDecision is the verdict, with every reason that applies in a fixed order.
type PolicyDecision struct {
	Status  PolicyStatus
	Reasons []PolicyReason
	Version string
}

// Executable reports whether the structure may be sent to a broker.
func (d PolicyDecision) Executable() bool { return d.Status == PolicyEligible }

// EvaluatePolicy applies the policy to one request.
func EvaluatePolicy(req PolicyRequest) PolicyDecision {
	d := PolicyDecision{Status: PolicyEligible, Version: PolicyVersion}
	if req.Action == PolicyReduce {
		return d
	}
	if len(req.Legs) == 0 {
		return ineligible(d, ReasonNoLegs)
	}
	if mixedUnderlyings(req.Underlyings) {
		return ineligible(d, ReasonMixedUnderlying)
	}

	bare := Bounds(req.Legs)
	if len(bare.Unpriceable) > 0 {
		return ineligible(d, ReasonUnpricedLeg)
	}
	if !bare.LossUnbounded {
		return d
	}

	// Unbounded on the legs alone. Shares can cover short calls, never short
	// puts or a short that outlives its cover, so try the holding as an
	// equity leg before naming the reasons.
	if h := req.Holding; h != nil && h.Units > 0 {
		covered := append(append([]Leg(nil), req.Legs...), Leg{
			Instrument: Equity, Long: true, Units: h.Units, Priced: true,
		})
		if !Bounds(covered).LossUnbounded {
			if h.Verified {
				return d
			}
			d.Status = PolicyIndicative
			d.Reasons = []PolicyReason{ReasonUnverifiedCover}
			return d
		}
	}

	var reasons []PolicyReason
	if nakedShortPut(req.Legs) {
		reasons = append(reasons, ReasonNakedShortPut)
	}
	if uncoveredUpside(req.Legs, req.Holding) || shortOutlivesCover(req.Legs) || len(reasons) == 0 {
		reasons = append(reasons, ReasonUnboundedLoss)
	}
	return ineligible(d, reasons...)
}

func ineligible(d PolicyDecision, reasons ...PolicyReason) PolicyDecision {
	d.Status = PolicyIneligible
	d.Reasons = reasons
	return d
}

func mixedUnderlyings(names []string) bool {
	first := ""
	for _, n := range names {
		switch {
		case n == "":
		case first == "":
			first = n
		case n != first:
			return true
		}
	}
	return false
}

// nakedShortPut: more put units sold than cover for them, the put units
// bought plus the units sold of futures whose expiry is known (Bounds's put
// rule).
func nakedShortPut(legs []Leg) bool {
	return putDeficit(legs) > 0
}

// uncoveredUpside: the payoff falls without limit as the price rises.
func uncoveredUpside(legs []Leg, h *PolicyHolding) bool {
	cover := 0
	if h != nil && h.Units > 0 {
		cover = h.Units
	}
	return upsideDeficit(legs) > cover
}

// shortOutlivesCover: a short option expires after the structure's earliest
// expiry, when nothing bounds what buying it back costs.
func shortOutlivesCover(legs []Leg) bool {
	earliest := ""
	for _, l := range legs {
		if (l.Instrument == Option || l.Instrument == Future) && l.Expiry != "" && (earliest == "" || l.Expiry < earliest) {
			earliest = l.Expiry
		}
	}
	if earliest == "" {
		return false
	}
	for _, l := range legs {
		if l.Instrument == Option && !l.Long && l.Expiry != earliest {
			return true
		}
	}
	return false
}
