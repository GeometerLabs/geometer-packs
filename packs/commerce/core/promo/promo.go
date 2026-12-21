// Package promo models merchant discount rules (percentage/flat coupons,
// exclusivity groups, B2B quantity slabs, free-shipping waivers) and includes
// a bounded exhaustive counterexample solver emitting the 7 typed verification
// states matching Geometer quantum.
//
// Architectural boundary: pure Go stdlib + core/catalog + core/cart + core/money.
package promo

import (
	"fmt"
	"sort"

	"github.com/GeometerLabs/commerce/core/cart"
	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/money"
)

// VerificationState is the 7-state typed outcome envelope (ported from quantum/internal/domain).
type VerificationState string

const (
	StateFinding           VerificationState = "finding"
	StateCounterexample    VerificationState = "counterexample"
	StateBoundedNonFinding VerificationState = "bounded_non_finding"
	StateProvedForModel    VerificationState = "proved_for_model"
	StateUnknown           VerificationState = "unknown"
	StateRefused           VerificationState = "refused"
	StateError             VerificationState = "error"
)

// RuleKind identifies how a promotion reduces price or shipping.
type RuleKind string

const (
	KindPercentOff   RuleKind = "percent_off"
	KindFlatOff      RuleKind = "flat_off"
	KindB2BSlab      RuleKind = "b2b_slab"
	KindFreeShipping RuleKind = "free_shipping"
)

// Rule is one active promotion, coupon, B2B tier slab, or shipping waiver.
type Rule struct {
	ID               string   `json:"id"`
	Code             string   `json:"code,omitempty"` // coupon code; empty means automatic rule
	Kind             RuleKind `json:"kind"`
	ExclusivityGroup string   `json:"exclusivity_group,omitempty"` // rules in the same group cannot stack
	Stackable        bool     `json:"stackable"`                   // if false, cannot combine with any other rule
	TargetSKUs       []string `json:"target_skus,omitempty"`       // empty means all SKUs
	MinSubtotalMinor int64    `json:"min_subtotal_minor,omitempty"`
	MinQuantity      int64    `json:"min_quantity,omitempty"` // for B2B slabs
	PercentBps       int64    `json:"percent_bps,omitempty"`  // e.g. 2000 = 20%
	FlatMinor        int64    `json:"flat_minor,omitempty"`
	MaxDiscountMinor int64    `json:"max_discount_minor,omitempty"` // 0 = uncapped
}

// EvalResult is the outcome of evaluating a set of requested promo rules on a cart.
type EvalResult struct {
	AppliedIDs         []string
	LineDiscounts      map[string]int64
	OrderDiscountMinor int64
	ShippingWaived     bool
	StackForbidden     bool
	ForbiddenReason    string
}

// Evaluate applies rules to items/products and enforces exclusivity & non-stacking rules.
func Evaluate(
	products map[string]catalog.Product,
	items []cart.LineRequest,
	rules []Rule,
	maxDiscountShareBps int64, // 0 = no cap
) EvalResult {
	res := EvalResult{
		LineDiscounts: make(map[string]int64),
	}
	if len(items) > 0 {
		canonical, err := cart.CanonicalizeItems(items)
		if err != nil {
			res.StackForbidden = true
			res.ForbiddenReason = err.Error()
			return res
		}
		items = canonical
	}
	if len(rules) == 0 {
		return res
	}

	// Check non-stacking and exclusivity groups.
	seenGroups := map[string]string{}
	if len(rules) > 1 {
		for _, r := range rules {
			if !r.Stackable {
				res.StackForbidden = true
				res.ForbiddenReason = fmt.Sprintf("promo %q is non-stackable with other promos", r.ID)
				return res
			}
			if r.ExclusivityGroup != "" {
				if prev, ok := seenGroups[r.ExclusivityGroup]; ok {
					res.StackForbidden = true
					res.ForbiddenReason = fmt.Sprintf("promos %q and %q share exclusivity group %q", prev, r.ID, r.ExclusivityGroup)
					return res
				}
				seenGroups[r.ExclusivityGroup] = r.ID
			}
		}
	}

	var grossTotal int64
	var totalQty int64
	for _, it := range items {
		p, ok := products[it.SKU]
		if !ok {
			continue
		}
		if p.UnitPriceMinor < 0 {
			res.StackForbidden = true
			res.ForbiddenReason = fmt.Sprintf("sku %q has negative unit price", it.SKU)
			return res
		}
		lineGross, ok := cart.SafeMulInt64(p.UnitPriceMinor, it.Quantity)
		if !ok {
			res.StackForbidden = true
			res.ForbiddenReason = fmt.Sprintf("gross subtotal overflow for sku %q", it.SKU)
			return res
		}
		if grossTotal, ok = cart.SafeAddInt64(grossTotal, lineGross); !ok {
			res.StackForbidden = true
			res.ForbiddenReason = "cart gross subtotal overflow"
			return res
		}
		if totalQty, ok = cart.SafeAddInt64(totalQty, it.Quantity); !ok {
			res.StackForbidden = true
			res.ForbiddenReason = "cart total quantity overflow"
			return res
		}
	}

	for _, r := range rules {
		if r.MinSubtotalMinor > 0 && grossTotal < r.MinSubtotalMinor {
			continue
		}
		if r.MinQuantity > 0 && totalQty < r.MinQuantity {
			continue
		}
		switch r.Kind {
		case KindFreeShipping:
			res.ShippingWaived = true
			res.AppliedIDs = append(res.AppliedIDs, r.ID)
		case KindPercentOff, KindB2BSlab:
			var applied bool
			var ruleDisc int64
			ruleLineDiscounts := make(map[string]int64)
			for _, it := range items {
				if !skuMatches(it.SKU, r.TargetSKUs) {
					continue
				}
				p, ok := products[it.SKU]
				if !ok {
					continue
				}
				if r.MinQuantity > 0 && it.Quantity < r.MinQuantity && len(r.TargetSKUs) > 0 {
					continue
				}
				lineGross, ok := cart.SafeMulInt64(p.UnitPriceMinor, it.Quantity)
				if !ok {
					res.StackForbidden = true
					res.ForbiddenReason = fmt.Sprintf("promo %q line gross overflow for sku %q", r.ID, it.SKU)
					return res
				}
				d, ok := cart.MulDivBpsHalfUp(lineGross, r.PercentBps)
				if !ok {
					res.StackForbidden = true
					res.ForbiddenReason = fmt.Sprintf("promo %q discount overflow for sku %q", r.ID, it.SKU)
					return res
				}
				if ruleLineDiscounts[it.SKU], ok = cart.SafeAddInt64(ruleLineDiscounts[it.SKU], d); !ok {
					res.StackForbidden = true
					res.ForbiddenReason = fmt.Sprintf("promo %q line discount overflow for sku %q", r.ID, it.SKU)
					return res
				}
				if ruleDisc, ok = cart.SafeAddInt64(ruleDisc, d); !ok {
					res.StackForbidden = true
					res.ForbiddenReason = fmt.Sprintf("promo %q total discount overflow", r.ID)
					return res
				}
				applied = true
			}
			if r.MaxDiscountMinor > 0 && ruleDisc > r.MaxDiscountMinor {
				excess := ruleDisc - r.MaxDiscountMinor
				// Trim excess deterministically from highest-SKU line first,
				// scoped strictly to this rule's own per-SKU discounts.
				skus := make([]string, 0, len(ruleLineDiscounts))
				for s := range ruleLineDiscounts {
					skus = append(skus, s)
				}
				sort.Slice(skus, func(i, j int) bool { return skus[i] > skus[j] })
				for _, s := range skus {
					if excess <= 0 {
						break
					}
					take := excess
					if ruleLineDiscounts[s] < take {
						take = ruleLineDiscounts[s]
					}
					ruleLineDiscounts[s] -= take
					excess -= take
				}
			}
			for sku, d := range ruleLineDiscounts {
				if d == 0 {
					continue
				}
				sum, ok := cart.SafeAddInt64(res.LineDiscounts[sku], d)
				if !ok {
					res.StackForbidden = true
					res.ForbiddenReason = fmt.Sprintf("accumulated discount overflow for sku %q", sku)
					return res
				}
				res.LineDiscounts[sku] = sum
			}
			if applied {
				res.AppliedIDs = append(res.AppliedIDs, r.ID)
			}
		case KindFlatOff:
			if r.FlatMinor < 0 {
				res.StackForbidden = true
				res.ForbiddenReason = fmt.Sprintf("promo %q has negative flat discount", r.ID)
				return res
			}
			d := r.FlatMinor
			if r.MaxDiscountMinor > 0 && d > r.MaxDiscountMinor {
				d = r.MaxDiscountMinor
			}
			sum, ok := cart.SafeAddInt64(res.OrderDiscountMinor, d)
			if !ok {
				res.StackForbidden = true
				res.ForbiddenReason = fmt.Sprintf("promo %q order discount overflow", r.ID)
				return res
			}
			res.OrderDiscountMinor = sum
			res.AppliedIDs = append(res.AppliedIDs, r.ID)
		}
	}

	if maxDiscountShareBps > 0 && grossTotal > 0 {
		totalDisc := res.OrderDiscountMinor
		for _, d := range res.LineDiscounts {
			var ok bool
			if totalDisc, ok = cart.SafeAddInt64(totalDisc, d); !ok {
				res.StackForbidden = true
				res.ForbiddenReason = "total discount overflow"
				return res
			}
		}
		maxAllowed, ok := cart.MulDivBpsFloor(grossTotal, maxDiscountShareBps)
		if !ok {
			res.StackForbidden = true
			res.ForbiddenReason = "max discount share calculation overflow"
			return res
		}
		if totalDisc > maxAllowed {
			res.StackForbidden = true
			res.ForbiddenReason = fmt.Sprintf("total discount %d exceeds max discount share cap %d", totalDisc, maxAllowed)
		}
	}

	sort.Strings(res.AppliedIDs)
	return res
}

func skuMatches(sku string, targets []string) bool {
	if len(targets) == 0 {
		return true
	}
	for _, t := range targets {
		if t == sku {
			return true
		}
	}
	return false
}

// Counterexample describes a concrete cart + promo combination that breaches a margin floor.
type Counterexample struct {
	Items               []cart.LineRequest `json:"items"`
	PromoIDs            []string           `json:"promo_ids"`
	GrossTotalMinor     int64              `json:"gross_total_minor"`
	DiscountTotalMinor  int64              `json:"discount_total_minor"`
	NetRealizationMinor int64              `json:"net_realization_minor"`
	CostFloorMinor      int64              `json:"cost_floor_minor"`
	MarginShortfall     int64              `json:"margin_shortfall_minor"` // positive number = loss below floor
}

// SolveReport is the typed output of a `geometer-commerce check` solver run.
type SolveReport struct {
	State                VerificationState `json:"state"`
	Engine               string            `json:"engine"` // "exhaustive", "z3", "both"
	CombinationsChecked  int               `json:"combinations_checked"`
	CounterexamplesFound int               `json:"counterexamples_found"`
	Counterexamples      []Counterexample  `json:"counterexamples,omitempty"`
	UntestedBoundaries   []string          `json:"untested_boundaries,omitempty"`
	Error                string            `json:"error,omitempty"`
}

// SolveExhaustive searches single-SKU carts across candidate quantities and all
// valid (stackable / non-conflicting) promo subsets to find any cart whose
// NetRealizationMinor < CostFloorTotalMinor.
func SolveExhaustive(
	currency money.Currency,
	products []catalog.Product,
	rules []Rule,
	shipping cart.ShippingSpec,
	feeModel cart.GatewayFeeModel,
	maxQty int64,
) SolveReport {
	if maxQty <= 0 {
		maxQty = 10
	}
	rep := SolveReport{
		Engine: "exhaustive",
		UntestedBoundaries: []string{
			fmt.Sprintf("Exhaustive search checked single-SKU carts up to quantity %d across all valid promo subsets (max %d rules).", maxQty, len(rules)),
		},
	}
	if len(products) == 0 {
		rep.State = StateRefused
		rep.Error = "no products configured"
		return rep
	}
	if len(rules) > 12 {
		rep.State = StateUnknown
		rep.Error = fmt.Sprintf("%d rules exceed exhaustive subset bound (12); use Z3 engine", len(rules))
		return rep
	}

	prodMap := make(map[string]catalog.Product, len(products))
	for _, p := range products {
		prodMap[p.SKU] = p
	}

	// Candidate quantities: 1, MOQ, rule MinQuantity thresholds, and maxQty.
	qtySet := map[int64]bool{1: true, maxQty: true}
	for _, p := range products {
		if p.MOQ > 1 && p.MOQ <= maxQty {
			qtySet[p.MOQ] = true
		}
	}
	for _, r := range rules {
		if r.MinQuantity > 1 && r.MinQuantity <= maxQty {
			qtySet[r.MinQuantity] = true
		}
	}
	qtys := make([]int64, 0, len(qtySet))
	for q := range qtySet {
		qtys = append(qtys, q)
	}
	sort.Slice(qtys, func(i, j int) bool { return qtys[i] < qtys[j] })

	subsets := 1 << len(rules)
	for _, p := range products {
		if !p.EnableCheckout || !p.CostConfigured {
			continue
		}
		for _, qty := range qtys {
			if p.MOQ > 0 && qty < p.MOQ {
				continue
			}
			if p.MaxUnitsPerOrder > 0 && qty > p.MaxUnitsPerOrder {
				continue
			}
			items := []cart.LineRequest{{SKU: p.SKU, Quantity: qty}}
			for mask := 0; mask < subsets; mask++ {
				var chosen []Rule
				for bit := 0; bit < len(rules); bit++ {
					if mask&(1<<bit) != 0 {
						chosen = append(chosen, rules[bit])
					}
				}
				ev := Evaluate(prodMap, items, chosen, 0)
				if ev.StackForbidden {
					continue
				}
				rep.CombinationsChecked++
				ship := shipping
				if ev.ShippingWaived {
					ship.ChargedMinor = 0
				}
				q, err := cart.ComputeQuote(currency, prodMap, items, ev.LineDiscounts, ev.OrderDiscountMinor, ev.AppliedIDs, ship, feeModel)
				if err != nil {
					continue
				}
				if q.NetMarginMinor < 0 {
					rep.Counterexamples = append(rep.Counterexamples, Counterexample{
						Items:               items,
						PromoIDs:            ev.AppliedIDs,
						GrossTotalMinor:     q.GrossItemTotalMinor,
						DiscountTotalMinor:  q.TotalDiscountMinor,
						NetRealizationMinor: q.NetRealizationMinor,
						CostFloorMinor:      q.CostFloorTotalMinor,
						MarginShortfall:     -q.NetMarginMinor,
					})
				}
			}
		}
	}

	rep.CounterexamplesFound = len(rep.Counterexamples)
	if rep.CounterexamplesFound > 0 {
		rep.State = StateCounterexample
	} else {
		rep.State = StateBoundedNonFinding
	}
	return rep
}
