// Package risk — Geometer Markets retail and Fair-derived risk checks.
//
// Why this file exists: rebuilds Fair's pure pre-trade trading-guard rules
// (allowlists, price bands, charges share, core/optrisk option worst-case
// policy and budget, daily trade cap, account losing-streak cool-off,
// post-loss pause, and unknown-outcome gate with ADR 002 two-branch
// reduce-only evaluation) cleanly on Dedun's pure deterministic Gate with zero
// I/O, zero clocks, and zero database dependencies.

package risk

import (
	"slices"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/optrisk"
	"github.com/GeometerLabs/markets/core/order"
)

// ---- Unknown outcome gate (Fair exposure_gate.go & ADR 002 §5.4) ---------------

// hasUnknownOutcome reports whether the account has any unresolved order whose
// broker outcome is unknown.
func (c *evalCtx) hasUnknownOutcome() bool {
	return c.s.Orders.UnknownOutcomeCount > 0 || len(c.s.Orders.UnknownInstrumentOrders) > 0
}

// reducesUnknownBranches evaluates risk reduction conservatively across all
// filled/unfilled branches of UnknownInstrumentOrders on the request's own
// instrument (ADR 002 §5.4). It assumes the unfilled branch (c.pos, c.apos)
// already reduces, and verifies that:
//   - all unknown orders filled,
//   - only unknown buy orders filled, and
//   - only unknown sell orders filled
//
// each still leave the incoming order strictly reducing both strategy and
// account absolute position size without flipping, and that every unknown
// order's filled option-structure branch satisfies NoMoreExposure.
func (c *evalCtx) reducesUnknownBranches() bool {
	unknowns := c.s.Orders.UnknownInstrumentOrders
	if len(unknowns) == 0 {
		return true
	}
	var sumAll, sumPos, sumNeg decimal.Decimal
	for _, u := range unknowns {
		sumAll = sumAll.Add(u.SignedQty)
		if u.SignedQty.IsPositive() {
			sumPos = sumPos.Add(u.SignedQty)
		} else if u.SignedQty.IsNegative() {
			sumNeg = sumNeg.Add(u.SignedQty)
		}
		if u.OptionStructureFilled != nil && !NoMoreExposure(u.OptionStructureFilled.Before, u.OptionStructureFilled.After) {
			return false
		}
	}
	for _, delta := range []decimal.Decimal{sumAll, sumPos, sumNeg} {
		if delta.IsZero() {
			continue
		}
		pos := c.pos.Add(delta)
		apos := c.apos.Add(delta)
		if !branchReduces(pos, apos, c.signed, c.req.Size, c.s.Orders.RestingReduceQty) {
			return false
		}
	}
	return true
}

// branchReduces reports whether an order of signed quantity signed (magnitude
// size) reduces position pos (less restingReduce) without growing account
// position apos.
func branchReduces(pos, apos, signed, size, restingReduce decimal.Decimal) bool {
	if pos.IsZero() || signed.Sign() == pos.Sign() {
		return false
	}
	if size.GreaterThan(pos.Abs().Sub(restingReduce)) {
		return false
	}
	return abs(apos.Add(signed)).LessThanOrEqual(abs(apos))
}

// checkUnknownOutcome refuses new opening orders while any order on the
// account has an unknown broker outcome (Fair exposure_gate.go), and refuses
// reduce-only orders that fail conservative two-branch evaluation across
// filled and unfilled unknown orders on the same instrument (ADR 002 §5.4).
// Reducing orders that safely reduce under all branches are allowed.
func checkUnknownOutcome(c *evalCtx) *Refusal {
	if !c.hasUnknownOutcome() {
		return nil
	}
	if c.reducing {
		return nil
	}
	if c.unknownBranchFailed {
		return refuseDetail(CodeUnknownOutcome, LayerState, "orders.unknown_outcome", "ambiguous_reduce_only",
			"order %s does not reduce exposure across both filled and unfilled branches of unresolved unknown-outcome orders on %s",
			c.req.ClientID, c.s.Spec.ID)
	}
	count := c.s.Orders.UnknownOutcomeCount
	if len(c.s.Orders.UnknownInstrumentOrders) > count {
		count = len(c.s.Orders.UnknownInstrumentOrders)
	}
	return refuseDetail(CodeUnknownOutcome, LayerState, "orders.unknown_outcome", "unresolved_orders",
		"%d unresolved order(s) have unknown broker outcome; new opening orders are refused until reconciled", count)
}

// ---- Order-layer retail checks -------------------------------------------------

// checkProductAllowed refuses opening orders whose Product is not in
// order.allowed_products. Risk-reducing orders are exempt (always allowed
// unless Halted). Off when AllowedProducts is nil; an empty non-nil slice
// refuses every opening order (fail flat).
func checkProductAllowed(c *evalCtx) *Refusal {
	allowed := c.l.Order.AllowedProducts
	if allowed == nil {
		return nil
	}
	if c.req.Product != "" && slices.Contains(allowed, c.req.Product) {
		return nil
	}
	detail := string(c.req.Product)
	if detail == "" {
		detail = "unset"
	}
	return refuseDetail(CodeProductNotAllowed, LayerOrder, "order.allowed_products", detail,
		"product %q is not in allowed_products", detail)
}

// checkOrderQuantity caps one order's size at order.max_quantity. Off when
// unset.
func checkOrderQuantity(c *evalCtx) *Refusal {
	limit := c.l.Order.MaxQuantity
	if limit == nil {
		return nil
	}
	if c.req.Size.GreaterThan(*limit) {
		return refuse(CodeOrderQuantityCap, LayerOrder, "order.max_quantity", OpAtMost, *limit, c.req.Size, UnitQuantity,
			"order quantity %s is above the cap %s", c.req.Size, *limit)
	}
	return nil
}

// checkPriceBand enforces Fair's validatePriceBands rule:
//   - When RejectUnprotectedMarket is true, refuses Market and market-trigger
//     orders (StopMarket, TakeProfitMarket) that carry no limit price.
//   - For Limit orders, requires |price − mark| <= max(pct × mark, min_abs).
//
// Applies to both opening and risk-reducing orders (like price_collar) so a
// mispriced exit cannot sweep an illiquid book. Off when order.price_band is
// unset.
func checkPriceBand(c *evalCtx) *Refusal {
	pb := c.l.Order.PriceBand
	if pb == nil {
		return nil
	}
	if c.req.Type != order.Limit {
		if pb.RejectUnprotectedMarket {
			return refuseDetail(CodePriceBand, LayerOrder, "order.price_band.reject_unprotected_market", string(c.req.Type),
				"unprotected %s order is refused; submit a limit order within the price band", c.req.Type)
		}
		return nil
	}
	band := decimal.Max(c.s.Mark.Mul(pb.Pct), pb.MinAbs)
	diff := abs(c.req.Price.Sub(c.s.Mark))
	if diff.GreaterThan(band) {
		return refuse(CodePriceBand, LayerOrder, "order.price_band", OpAtMost, band, diff, UnitPrice,
			"limit price %s is %s from reference price %s, outside the band of %s", c.req.Price, diff, c.s.Mark, band)
	}
	return nil
}

// checkChargesShare refuses an opening order when estimated transaction charges
// exceed order.max_charges_share of State.ExpectedMove (when positive) or the
// order's notional value. Comparisons are exact (cross-multiplied, inclusive).
// Off when order.max_charges_share is unset.
func checkChargesShare(c *evalCtx) *Refusal {
	maxShare := c.l.Order.MaxChargesShare
	if maxShare == nil {
		return nil
	}
	base := c.notional
	baseName := "order notional"
	if c.s.ExpectedMove.IsPositive() {
		base = c.s.ExpectedMove
		baseName = "expected move"
	}
	if !base.IsPositive() {
		return nil
	}
	limitAmt := maxShare.Mul(base)
	if c.s.EstimatedCharges.GreaterThan(limitAmt) {
		obs := ratioUp(c.s.EstimatedCharges, base)
		return refuse(CodeChargesShare, LayerOrder, "order.max_charges_share", OpAtMost, *maxShare, obs, UnitRatio,
			"estimated charges %s %s are %s of %s %s %s, above the limit %s",
			c.s.EstimatedCharges, c.s.Reporting, obs, baseName, base, c.s.Reporting, *maxShare)
	}
	return nil
}

// ---- Instrument-layer retail checks --------------------------------------------

// checkSegmentAllowed refuses opening orders whose Spec.Segment is not in
// instrument.allowed_segments. Risk-reducing orders are exempt (always allowed
// unless Halted). Off when AllowedSegments is nil; an empty non-nil slice
// refuses every opening order (fail flat).
func checkSegmentAllowed(c *evalCtx) *Refusal {
	allowed := c.l.Instrument.AllowedSegments
	if allowed == nil {
		return nil
	}
	if c.s.Spec.Segment != "" && slices.Contains(allowed, c.s.Spec.Segment) {
		return nil
	}
	detail := string(c.s.Spec.Segment)
	if detail == "" {
		detail = "unset"
	}
	return refuseDetail(CodeSegmentNotAllowed, LayerInstrument, "instrument.allowed_segments", detail,
		"segment %q is not in allowed_segments", detail)
}

// checkSymbolAllowed refuses opening orders whose instrument is not in
// instrument.allowed_symbols. Wildcard "*" permits any symbol. Matching accepts
// exact Symbol, canonical Spec.ID, "<venue>:<symbol>", or "<segment>:<symbol>"
// (case-insensitive). Risk-reducing orders are exempt (always allowed unless
// Halted). Off when AllowedSymbols is nil; an empty non-nil slice refuses every
// opening order (fail flat).
func checkSymbolAllowed(c *evalCtx) *Refusal {
	allowed := c.l.Instrument.AllowedSymbols
	if allowed == nil {
		return nil
	}
	spec := c.s.Spec
	for _, entry := range allowed {
		if entry == "*" || symbolMatches(entry, spec) {
			return nil
		}
	}
	return refuseDetail(CodeSymbolNotAllowed, LayerInstrument, "instrument.allowed_symbols", spec.Symbol,
		"symbol %s (%s) is not in allowed_symbols", spec.Symbol, spec.ID)
}

func symbolMatches(entry string, spec instrument.Spec) bool {
	if strings.EqualFold(entry, spec.Symbol) || strings.EqualFold(entry, string(spec.ID)) {
		return true
	}
	if spec.Venue != "" && strings.EqualFold(entry, spec.Venue+":"+spec.Symbol) {
		return true
	}
	if spec.Segment != "" && strings.EqualFold(entry, string(spec.Segment)+":"+spec.Symbol) {
		return true
	}
	return false
}

// ---- Option worst-case check (core/optrisk integration) ------------------------

// checkOptionWorstCase evaluates Fair's defined-risk option policy and
// worst-case loss budget via core/optrisk (EvaluatePolicy and Bounds).
//   - Refuses unbounded / naked short option positions unless
//     AllowNakedShortOptions is explicitly true.
//   - Refuses unpriceable or mixed-underlying option structures.
//   - When MaxWorstCaseLoss is set, checks UsedWorstCaseLoss + structure
//     worst-case loss (rounded up to 2 decimal places / paise, converted via
//     QuoteRate) against the account worst-case loss budget.
//
// Off when account.option_worst_case is unset.
func checkOptionWorstCase(c *evalCtx) *Refusal {
	cfg := c.l.Account.OptionWorstCase
	if cfg == nil {
		return nil
	}
	var legs []optrisk.Leg
	var underlyings []string
	var holding *optrisk.PolicyHolding
	var used decimal.Decimal
	if c.s.OptionRisk != nil {
		legs = c.s.OptionRisk.Legs
		underlyings = c.s.OptionRisk.Underlyings
		holding = c.s.OptionRisk.Holding
		used = c.s.OptionRisk.UsedWorstCaseLoss
	}
	if len(legs) == 0 {
		if !c.isOption() {
			return nil
		}
		leg, ok := singleOptionLeg(c.req, c.s.Spec, c.s.Mark)
		if !ok {
			return refuseDetail(CodeOptionWorstCase, LayerAccount, "account.option_worst_case", "unpriceable",
				"option order %s cannot be represented as integer exchange units for worst-case risk calculation", c.req.ClientID)
		}
		legs = []optrisk.Leg{leg}
	}

	decision := optrisk.EvaluatePolicy(optrisk.PolicyRequest{
		Action:      optrisk.PolicyOpen,
		Legs:        legs,
		Underlyings: underlyings,
		Holding:     holding,
	})
	if !decision.Executable() {
		if !cfg.AllowNakedShortOptions || !onlyUnboundedReasons(decision.Reasons) {
			reasons := joinPolicyReasons(decision.Reasons)
			return refuseDetail(CodeOptionWorstCase, LayerAccount, "account.option_worst_case", reasons,
				"option position refused by %s policy (%s)", decision.Version, reasons)
		}
	}

	boundedLegs := legs
	if holding != nil && holding.Verified && holding.Units > 0 {
		boundedLegs = append(append([]optrisk.Leg(nil), legs...), optrisk.Leg{
			Instrument: optrisk.Equity,
			Long:       true,
			Units:      holding.Units,
			Priced:     true,
		})
	}
	res := optrisk.Bounds(boundedLegs)
	if len(res.Unpriceable) > 0 {
		return refuseDetail(CodeOptionWorstCase, LayerAccount, "account.option_worst_case", "unpriceable",
			"option structure has unpriceable leg(s) %v", res.Unpriceable)
	}
	if res.LossUnbounded {
		if cfg.AllowNakedShortOptions {
			// Explicitly opted into naked short options; expiry worst-case loss
			// is infinite so the finite bounded-loss budget cannot apply.
			return nil
		}
		return refuseDetail(CodeOptionWorstCase, LayerAccount, "account.option_worst_case", string(optrisk.ReasonUnboundedLoss),
			"option structure has unbounded loss")
	}

	if cfg.MaxWorstCaseLoss == nil {
		return nil
	}
	rawMaxLoss, err := decimal.FromFloat64(res.MaxLoss)
	if err != nil {
		return refuseDetail(CodeOptionWorstCase, LayerAccount, "account.option_worst_case", "unpriceable",
			"option worst-case loss is not a valid finite amount")
	}
	// Round up to 2 decimal places (paise) conservatively, matching Fair's reservePaise.
	orderLoss := rawMaxLoss.Mul(c.s.QuoteRate).Round(2, decimal.ToPositiveInf)
	total := used.Add(orderLoss)
	if total.GreaterThan(*cfg.MaxWorstCaseLoss) {
		return refuse(CodeOptionWorstCase, LayerAccount, "account.option_worst_case.max_worst_case_loss",
			OpAtMost, *cfg.MaxWorstCaseLoss, total, UnitReporting,
			"option worst-case loss of %s %s (used %s + order %s) exceeds budget %s",
			total, c.s.Reporting, used, orderLoss, *cfg.MaxWorstCaseLoss)
	}
	return nil
}

// singleOptionLeg converts a single-leg option order request into an
// optrisk.Leg using exchange units (size × multiplier) and limit or mark price.
func singleOptionLeg(req order.Request, spec instrument.Spec, mark decimal.Decimal) (optrisk.Leg, bool) {
	mult, _ := spec.Multiplier()
	units64, ok := req.Size.Mul(mult).Int64()
	if !ok || units64 <= 0 || units64 > int64(int(^uint(0)>>1)) {
		return optrisk.Leg{}, false
	}
	px := mark
	if req.Type == order.Limit {
		px = req.Price
	}
	expiry := ""
	if !spec.Expiry.IsZero() {
		expiry = spec.Expiry.UTC().Format(time.DateOnly)
	}
	return optrisk.Leg{
		Instrument: optrisk.Option,
		Call:       spec.Right == instrument.Call,
		Strike:     spec.Strike.Float64(),
		Expiry:     expiry,
		Long:       req.Side == order.Buy,
		Units:      int(units64),
		Price:      px.Float64(),
		Priced:     px.IsPositive(),
	}, true
}

func onlyUnboundedReasons(reasons []optrisk.PolicyReason) bool {
	if len(reasons) == 0 {
		return false
	}
	for _, r := range reasons {
		if r != optrisk.ReasonNakedShortPut && r != optrisk.ReasonUnboundedLoss {
			return false
		}
	}
	return true
}

func joinPolicyReasons(reasons []optrisk.PolicyReason) string {
	parts := make([]string, len(reasons))
	for i, r := range reasons {
		parts[i] = string(r)
	}
	return strings.Join(parts, ",")
}

// ---- Account-layer behavioral brakes (Fair guard_brakes.go) --------------------

// checkDailyTradeCount refuses new opening orders once today's opening trade
// count has reached account.max_daily_trades (Fair guard_brakes.go
// daily_trade_cap). Off when unset.
func checkDailyTradeCount(c *evalCtx) *Refusal {
	limit := c.l.Account.MaxDailyTrades
	if limit == nil {
		return nil
	}
	if c.s.Account.DailyTrades >= *limit {
		return refuse(CodeDailyTradeCount, LayerAccount, "account.max_daily_trades", OpAtMost,
			decimal.FromInt(int64(*limit)), decimal.FromInt(int64(c.s.Account.DailyTrades+1)), UnitCount,
			"%d trades already taken today, the limit is %d", c.s.Account.DailyTrades, *limit)
	}
	return nil
}

// checkLosingStreakCooloff pauses new opening orders after Losses consecutive
// losing trades on the account until Cooloff has elapsed since Account.LastLossAt
// using injected State.Now (Fair guard_brakes.go streak_cooloff). Passes at
// exactly the end of the cool-off. Off when unset.
func checkLosingStreakCooloff(c *evalCtx) *Refusal {
	cfg := c.l.Account.LosingStreakCooloff
	if cfg == nil {
		return nil
	}
	a := c.s.Account
	if a.LosingStreak < cfg.Losses {
		return nil
	}
	if !a.LastLossAt.IsZero() && !c.s.Now.Before(a.LastLossAt.Add(cfg.Cooloff.Std())) {
		return nil
	}
	return refuse(CodeLosingStreakCooloff, LayerAccount, "account.losing_streak_cooloff", OpAtMost,
		decimal.FromInt(int64(cfg.Losses-1)), decimal.FromInt(int64(a.LosingStreak)), UnitCount,
		"account has %d consecutive losing trades; new risk pauses for %s after the latest loss",
		a.LosingStreak, cfg.Cooloff.Std())
}

// checkPostLossPause pauses new opening orders for Pause after a single losing
// trade whose loss exceeds MinLoss (or after any loss when MinLoss is zero),
// using injected State.Now (Fair guard_brakes.go post_loss_pause). Passes at
// exactly the end of the pause. Off when unset.
func checkPostLossPause(c *evalCtx) *Refusal {
	cfg := c.l.Account.PostLossPause
	if cfg == nil {
		return nil
	}
	a := c.s.Account
	if a.LastLossAt.IsZero() {
		return nil
	}
	if cfg.MinLoss.IsPositive() && !a.LastLossAmount.GreaterThan(cfg.MinLoss) {
		return nil
	}
	pause := cfg.Pause.Std()
	until := a.LastLossAt.Add(pause)
	if !c.s.Now.Before(until) {
		return nil
	}
	elapsed := c.s.Now.Sub(a.LastLossAt)
	if elapsed < 0 {
		elapsed = 0
	}
	return refuse(CodePostLossPause, LayerAccount, "account.post_loss_pause", OpAtLeast,
		millis(pause), millis(elapsed), UnitMillis,
		"post-loss pause active: %s elapsed since latest loss, pause duration is %s", elapsed, pause)
}
