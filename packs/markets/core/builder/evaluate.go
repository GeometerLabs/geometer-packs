package builder

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/GeometerLabs/markets/core/pricing"
	"github.com/GeometerLabs/markets/core/scenarios"
)

const (
	daysPerYear  = 365.0
	slopeEpsilon = 1e-9
)

// DefaultSpotMovesPct returns the deterministic payoff-curve spot grid in percent.
func DefaultSpotMovesPct() []float64 {
	return []float64{-20, -15, -10, -5, 0, 5, 10, 15, 20}
}

type normalizedLeg struct {
	spec       LegSpec
	kind       scenarios.PositionKind
	underlying string
	signedQty  float64 // +Qty*LotSize for buy, -Qty*LotSize for sell
	entryPrice float64
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func round2(v float64) float64 {
	r := math.Round(v*100.0) / 100.0
	if r == 0 {
		return 0
	}
	return r
}

// DemoDraft returns a synthetic defined-risk vertical option spread on
// SYNTH_IDX intended exclusively for offline demonstration and testing.
func DemoDraft() RuleDraft {
	return RuleDraft{
		ID:         "demo-synth-vertical-spread",
		Name:       "Synthetic Demo Vertical Spread (SYNTH_IDX)",
		Underlying: "SYNTH_IDX",
		Currency:   "INR",
		Legs: []LegSpec{
			{
				Symbol:     "SYNTH_IDX_22000CE",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindOptionCall,
				Side:       SideBuy,
				Qty:        1,
				Strike:     22000,
				ExpiryDays: 14,
				EntryPrice: 300,
				Spot:       22050,
				ImpliedVol: 0.16,
				LotSize:    50,
			},
			{
				Symbol:     "SYNTH_IDX_22200CE",
				Underlying: "SYNTH_IDX",
				Kind:       scenarios.KindOptionCall,
				Side:       SideSell,
				Qty:        1,
				Strike:     22200,
				ExpiryDays: 14,
				EntryPrice: 200,
				Spot:       22050,
				ImpliedVol: 0.16,
				LotSize:    50,
			},
		},
		MaxLossCap: 6000,
		UpperExit: &ExitTarget{
			Mode:    ModePctOfBound,
			Value:   50,
			Enabled: true,
		},
		StopLossExit: &ExitTarget{
			Mode:    ModePctOfBound,
			Value:   60,
			Enabled: true,
		},
		TimeExitLocal:    "15:15",
		ReduceOnlyOnExit: true,
	}
}

// Evaluate validates a user-authored multi-leg RuleDraft, classifies downside
// and upside boundedness, computes a deterministic Black-76 + linear payoff
// curve and boundary extrema, resolves upper/stop-loss exit targets under the
// unbounded-risk amount-only safety rule, and checks worst-case loss against
// both the draft cap and accountMaxWorstCase (pass 0 if no account cap is set).
func Evaluate(draft RuleDraft, accountMaxWorstCase float64) (Evaluation, error) {
	if len(draft.Legs) == 0 {
		return Evaluation{}, fmt.Errorf("builder: rule draft must contain at least one leg")
	}
	if !isFinite(draft.MaxLossCap) || draft.MaxLossCap < 0 {
		return Evaluation{}, fmt.Errorf("builder: max_loss_cap must be finite and non-negative")
	}
	if !isFinite(accountMaxWorstCase) || accountMaxWorstCase < 0 {
		return Evaluation{}, fmt.Errorf("builder: account max worst-case cap must be finite and non-negative")
	}
	if err := validateTimeExitLocal(draft.TimeExitLocal); err != nil {
		return Evaluation{}, err
	}

	model := pricing.NewBlack76Model(0)
	cleanDraft := cloneDraft(draft)
	if strings.TrimSpace(cleanDraft.Currency) == "" {
		cleanDraft.Currency = "INR"
	} else {
		cleanDraft.Currency = strings.ToUpper(strings.TrimSpace(cleanDraft.Currency))
	}

	normLegs := make([]normalizedLeg, 0, len(draft.Legs))
	for i, leg := range draft.Legs {
		nl, err := normalizeAndValidateLeg(i, leg, cleanDraft.Underlying, model)
		if err != nil {
			return Evaluation{}, err
		}
		cleanDraft.Legs[i] = nl.spec
		normLegs = append(normLegs, nl)
	}
	if strings.TrimSpace(cleanDraft.Underlying) == "" {
		cleanDraft.Underlying = normLegs[0].underlying
	} else {
		cleanDraft.Underlying = strings.ToUpper(strings.TrimSpace(cleanDraft.Underlying))
	}

	var warnings []string
	if !cleanDraft.ReduceOnlyOnExit {
		warnings = append(warnings, "reduce_only_on_exit is disabled; automated exits should set reduce_only_on_exit=true to avoid opening opposite exposure.")
	}
	if cleanDraft.MaxLossCap <= 0 {
		warnings = append(warnings, "max_loss_cap is unset; specify a positive draft max_loss_cap to bound rule exposure.")
	}

	// Classify downside and upside boundedness per underlying via exact
	// asymptotic payoff slopes (as spot -> +infinity and spot -> 0+).
	boundedDownside, boundedUpside, boundWarnings := analyzeBoundedness(normLegs)
	warnings = append(warnings, boundWarnings...)

	// Compute deterministic payoff curve across [-20%, ..., +20%].
	spotMoves := DefaultSpotMovesPct()
	primarySpot := normLegs[0].spec.Spot
	curve := make([]PayoffPoint, len(spotMoves))

	minPnL := math.Inf(1)
	maxPnL := math.Inf(-1)
	recordPnL := func(v float64) {
		if v < minPnL {
			minPnL = v
		}
		if v > maxPnL {
			maxPnL = v
		}
	}

	for i, movePct := range spotMoves {
		pnl := totalPnLAt(model, normLegs, movePct, false)
		recordPnL(pnl)
		curve[i] = PayoffPoint{
			SpotMovePct: movePct,
			SpotPrice:   round2(primarySpot * (1.0 + movePct/100.0)),
			PnL:         round2(pnl),
		}
	}

	// Boundary and expiry kink check: evaluate both current-time Black-76 and
	// expiry intrinsic payoffs at S = 0 (-100%), all option strike kinks,
	// S = 2x (+100%), and S = 3x (+200%) so defined-risk spreads resolve exact
	// max loss and max upside bounds regardless of expiry horizon.
	boundaryMoves := collectBoundaryMoves(normLegs)
	for _, movePct := range boundaryMoves {
		recordPnL(totalPnLAt(model, normLegs, movePct, false))
		recordPnL(totalPnLAt(model, normLegs, movePct, true))
	}

	worstCaseLoss := 0.0
	if minPnL < 0 {
		worstCaseLoss = round2(-minPnL)
	}
	bestCaseOutcome := round2(maxPnL)

	// Cap checks.
	fitsDraftCap := true
	if cleanDraft.MaxLossCap > 0 {
		fitsDraftCap = boundedDownside && worstCaseLoss <= cleanDraft.MaxLossCap+1e-6
		if !fitsDraftCap {
			if !boundedDownside {
				warnings = append(warnings, fmt.Sprintf("draft has unbounded downside and cannot satisfy max_loss_cap %.2f %s.", cleanDraft.MaxLossCap, cleanDraft.Currency))
			} else {
				warnings = append(warnings, fmt.Sprintf("worst_case_loss %.2f %s exceeds draft max_loss_cap %.2f %s.", worstCaseLoss, cleanDraft.Currency, cleanDraft.MaxLossCap, cleanDraft.Currency))
			}
		}
	}

	fitsAccountCap := true
	if accountMaxWorstCase > 0 {
		fitsAccountCap = boundedDownside && worstCaseLoss <= accountMaxWorstCase+1e-6
		if !fitsAccountCap {
			if !boundedDownside {
				warnings = append(warnings, fmt.Sprintf("draft has unbounded downside and exceeds account worst-case cap %.2f %s.", accountMaxWorstCase, cleanDraft.Currency))
			} else {
				warnings = append(warnings, fmt.Sprintf("worst_case_loss %.2f %s exceeds account worst-case cap %.2f %s.", worstCaseLoss, cleanDraft.Currency, accountMaxWorstCase, cleanDraft.Currency))
			}
		}
	}

	// Resolve optional exit targets under the unbounded-risk amount-only safety rule.
	var upperRes *ResolvedExit
	if cleanDraft.UpperExit != nil && cleanDraft.UpperExit.Enabled {
		r := resolveExitTarget(ExitSideUpper, *cleanDraft.UpperExit, boundedUpside, bestCaseOutcome, cleanDraft.Currency)
		upperRes = &r
		if !r.Valid {
			warnings = append(warnings, "upper_exit invalid: "+r.ProblemMessage)
		}
	}

	var stopRes *ResolvedExit
	if cleanDraft.StopLossExit != nil && cleanDraft.StopLossExit.Enabled {
		r := resolveExitTarget(ExitSideStopLoss, *cleanDraft.StopLossExit, boundedDownside, worstCaseLoss, cleanDraft.Currency)
		stopRes = &r
		if !r.Valid {
			warnings = append(warnings, "stop_loss_exit invalid: "+r.ProblemMessage)
		} else if cleanDraft.MaxLossCap > 0 && r.TriggerAmount > cleanDraft.MaxLossCap+1e-6 {
			warnings = append(warnings, fmt.Sprintf("stop_loss trigger %.2f %s is larger than draft max_loss_cap %.2f %s.", r.TriggerAmount, cleanDraft.Currency, cleanDraft.MaxLossCap, cleanDraft.Currency))
		}
	}

	return Evaluation{
		Draft:           cleanDraft,
		BoundedDownside: boundedDownside,
		BoundedUpside:   boundedUpside,
		WorstCaseLoss:   worstCaseLoss,
		BestCaseOutcome: bestCaseOutcome,
		FitsDraftCap:    fitsDraftCap,
		FitsAccountCap:  fitsAccountCap,
		PayoffCurve:     curve,
		UpperExitResult: upperRes,
		StopLossResult:  stopRes,
		Warnings:        warnings,
		Disclaimer:      RuleDraftDisclaimer,
	}, nil
}

func cloneDraft(d RuleDraft) RuleDraft {
	out := d
	if len(d.Legs) > 0 {
		out.Legs = make([]LegSpec, len(d.Legs))
		copy(out.Legs, d.Legs)
	}
	if d.UpperExit != nil {
		u := *d.UpperExit
		out.UpperExit = &u
	}
	if d.StopLossExit != nil {
		s := *d.StopLossExit
		out.StopLossExit = &s
	}
	return out
}

func validateTimeExitLocal(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ":")
	if len(parts) != 2 || len(parts[0]) != 2 || len(parts[1]) != 2 {
		return fmt.Errorf("builder: invalid time_exit_local %q (expected HH:MM)", raw)
	}
	hh, err1 := strconv.Atoi(parts[0])
	mm, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || hh < 0 || hh > 23 || mm < 0 || mm > 59 {
		return fmt.Errorf("builder: invalid time_exit_local %q (expected 00:00..23:59)", raw)
	}
	return nil
}

func normalizeAndValidateLeg(idx int, leg LegSpec, draftUnderlying string, model *pricing.Black76Model) (normalizedLeg, error) {
	if !isFinite(leg.Qty) || !isFinite(leg.Strike) || !isFinite(leg.ExpiryDays) ||
		!isFinite(leg.EntryPrice) || !isFinite(leg.Spot) || !isFinite(leg.ImpliedVol) || !isFinite(leg.LotSize) {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] contains non-finite numeric values", idx)
	}

	kind, ok := scenarios.NormalizeKind(leg.Kind)
	if !ok {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] unsupported kind %q (expected equity, future, option_call, or option_put)", idx, leg.Kind)
	}

	side := strings.ToLower(strings.TrimSpace(leg.Side))
	if side != SideBuy && side != SideSell {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] unsupported side %q (expected buy or sell)", idx, leg.Side)
	}

	if leg.Qty <= 0 {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] qty must be strictly positive, got %v", idx, leg.Qty)
	}
	if leg.Spot <= 0 {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] spot must be strictly positive, got %v", idx, leg.Spot)
	}
	if leg.EntryPrice < 0 {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] entry_price must be non-negative, got %v", idx, leg.EntryPrice)
	}
	if leg.LotSize < 0 {
		return normalizedLeg{}, fmt.Errorf("builder: leg[%d] lot_size must be non-negative, got %v", idx, leg.LotSize)
	}
	lotSize := leg.LotSize
	if lotSize == 0 {
		lotSize = 1
	}

	isOption := kind == scenarios.KindOptionCall || kind == scenarios.KindOptionPut
	if isOption {
		if leg.Strike <= 0 {
			return normalizedLeg{}, fmt.Errorf("builder: leg[%d] option leg requires positive strike", idx)
		}
		if leg.ExpiryDays < 0 {
			return normalizedLeg{}, fmt.Errorf("builder: leg[%d] expiry_days must be non-negative", idx)
		}
		if leg.ExpiryDays > 0 && leg.ImpliedVol <= 0 {
			return normalizedLeg{}, fmt.Errorf("builder: leg[%d] option leg requires positive implied_vol when expiry_days > 0", idx)
		}
	}

	sym := strings.TrimSpace(leg.Symbol)
	if sym == "" {
		sym = fmt.Sprintf("LEG_%d", idx+1)
	}
	under := strings.ToUpper(strings.TrimSpace(leg.Underlying))
	if under == "" {
		under = strings.ToUpper(strings.TrimSpace(draftUnderlying))
	}
	if under == "" {
		under = strings.ToUpper(sym)
	}

	signed := leg.Qty * lotSize
	if side == SideSell {
		signed = -signed
	}

	spec := leg
	spec.Symbol = sym
	spec.Underlying = under
	spec.Kind = kind
	spec.Side = side
	spec.LotSize = lotSize

	nl := normalizedLeg{
		spec:       spec,
		kind:       kind,
		underlying: under,
		signedQty:  signed,
	}

	entry := leg.EntryPrice
	if entry == 0 {
		entry = legValueAt(model, nl, 0, false)
		nl.spec.EntryPrice = round2(entry)
	}
	nl.entryPrice = entry

	return nl, nil
}

// analyzeBoundedness inspects each underlying's net asymptotic payoff slopes:
//   - upsideSlope (as spot -> +infinity): equity + future + option_call signed qty.
//     upsideSlope < 0 => unbounded downside; upsideSlope > 0 => unbounded upside.
//   - near-zero short-put exposure (as spot -> 0+): net short option_put exposure
//     without covering long puts or offsetting short underlying (zeroSlope > 0)
//     => unbounded downside approaching zero spot.
func analyzeBoundedness(legs []normalizedLeg) (boundedDownside bool, boundedUpside bool, warnings []string) {
	type slopeBucket struct {
		upsideSlope float64
		zeroSlope   float64
		netPutQty   float64
	}
	buckets := make(map[string]*slopeBucket)
	for _, leg := range legs {
		b, ok := buckets[leg.underlying]
		if !ok {
			b = &slopeBucket{}
			buckets[leg.underlying] = b
		}
		switch leg.kind {
		case scenarios.KindEquity, scenarios.KindFuture:
			b.upsideSlope += leg.signedQty
			b.zeroSlope += leg.signedQty
		case scenarios.KindOptionCall:
			b.upsideSlope += leg.signedQty
		case scenarios.KindOptionPut:
			b.zeroSlope -= leg.signedQty
			b.netPutQty += leg.signedQty
		}
	}

	keys := make([]string, 0, len(buckets))
	for k := range buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	boundedDownside = true
	boundedUpside = true

	for _, u := range keys {
		b := buckets[u]
		if b.upsideSlope < -slopeEpsilon {
			boundedDownside = false
			warnings = append(warnings, fmt.Sprintf("%s has unbounded upside-move downside exposure (net short upside slope %.2f); stop-loss requires an explicit currency amount.", u, b.upsideSlope))
		}
		if b.netPutQty < -slopeEpsilon && b.zeroSlope > slopeEpsilon {
			boundedDownside = false
			warnings = append(warnings, fmt.Sprintf("%s has uncovered short put exposure approaching zero spot (net put qty %.2f); stop-loss requires an explicit currency amount.", u, b.netPutQty))
		}
		if b.upsideSlope > slopeEpsilon {
			boundedUpside = false
			warnings = append(warnings, fmt.Sprintf("%s has unbounded upside exposure (net long upside slope %.2f); upper exit requires an explicit currency amount.", u, b.upsideSlope))
		}
	}

	return boundedDownside, boundedUpside, warnings
}

func collectBoundaryMoves(legs []normalizedLeg) []float64 {
	moveSet := map[float64]bool{
		-100: true, // spot -> 0
		-50:  true,
		0:    true,
		50:   true,
		100:  true, // spot -> 2x
		200:  true, // spot -> 3x
	}
	for _, leg := range legs {
		if leg.spec.Strike > 0 && leg.spec.Spot > 0 {
			pct := (leg.spec.Strike/leg.spec.Spot - 1.0) * 100.0
			if pct >= -100 && pct <= 500 {
				moveSet[pct] = true
			}
		}
	}
	moves := make([]float64, 0, len(moveSet))
	for m := range moveSet {
		moves = append(moves, m)
	}
	sort.Float64s(moves)
	return moves
}

func legValueAt(model *pricing.Black76Model, leg normalizedLeg, spotMovePct float64, atExpiry bool) float64 {
	shockedSpot := leg.spec.Spot * (1.0 + spotMovePct/100.0)
	if shockedSpot < 0 {
		shockedSpot = 0
	}

	switch leg.kind {
	case scenarios.KindEquity, scenarios.KindFuture:
		return shockedSpot
	case scenarios.KindOptionCall, scenarios.KindOptionPut:
		isCall := leg.kind == scenarios.KindOptionCall
		if atExpiry || leg.spec.ExpiryDays <= 0 || leg.spec.ImpliedVol <= 0 {
			if isCall {
				return math.Max(shockedSpot-leg.spec.Strike, 0)
			}
			return math.Max(leg.spec.Strike-shockedSpot, 0)
		}
		if shockedSpot <= 0 {
			if isCall {
				return 0
			}
			return leg.spec.Strike
		}
		return model.Price(pricing.Black76Params{
			FuturesPrice: shockedSpot,
			Strike:       leg.spec.Strike,
			TimeToExpiry: leg.spec.ExpiryDays / daysPerYear,
			Volatility:   leg.spec.ImpliedVol,
			RiskFreeRate: 0,
			IsCall:       isCall,
		})
	default:
		return 0
	}
}

func totalPnLAt(model *pricing.Black76Model, legs []normalizedLeg, spotMovePct float64, atExpiry bool) float64 {
	var total float64
	for _, leg := range legs {
		val := legValueAt(model, leg, spotMovePct, atExpiry)
		total += leg.signedQty * (val - leg.entryPrice)
	}
	return total
}

func resolveExitTarget(side string, target ExitTarget, bounded bool, boundRef float64, currency string) ResolvedExit {
	res := ResolvedExit{
		Side:       side,
		Mode:       target.Mode,
		InputValue: target.Value,
	}

	if target.Mode != ModeAmount && target.Mode != ModePctOfBound {
		res.ProblemCode = ProblemInvalidExitMode
		res.ProblemMessage = fmt.Sprintf("unsupported exit mode %q (expected %q or %q)", target.Mode, ModeAmount, ModePctOfBound)
		return res
	}
	if !isFinite(target.Value) || target.Value <= 0 {
		res.ProblemCode = ProblemNonPositiveValue
		res.ProblemMessage = "exit target value must be finite and greater than zero"
		return res
	}

	if target.Mode == ModeAmount {
		res.Valid = true
		res.TriggerAmount = round2(target.Value)
		return res
	}

	// ModePctOfBound safety checks.
	if !bounded {
		if side == ExitSideStopLoss {
			res.ProblemCode = ProblemAmountOnlyUnboundedDownside
			res.ProblemMessage = fmt.Sprintf("Downside is unbounded for this multi-leg structure; enter an explicit %s currency amount for the stop-loss exit instead of percentage of bound.", currency)
		} else {
			res.ProblemCode = ProblemAmountOnlyUnboundedUpside
			res.ProblemMessage = fmt.Sprintf("Upside is unbounded for this multi-leg structure; enter an explicit %s currency amount for the upper exit instead of percentage of bound.", currency)
		}
		return res
	}
	if target.Value > 100 {
		res.ProblemCode = ProblemPctOutOfRange
		res.ProblemMessage = "percentage of bound must be greater than 0 and at most 100"
		return res
	}
	if boundRef <= 0 {
		res.ProblemCode = ProblemZeroBoundReference
		res.ProblemMessage = fmt.Sprintf("bounded reference is zero; enter an explicit %s currency amount instead.", currency)
		return res
	}

	res.Valid = true
	res.TriggerAmount = round2(boundRef * (target.Value / 100.0))
	return res
}
