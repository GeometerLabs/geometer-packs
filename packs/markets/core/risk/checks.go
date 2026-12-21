// From dedun/core/risk/checks.go, 5 Dec 2026; changes: module path renamed; removed peg, liquidation-distance, margin-mode, and collateral checks; wired Geometer Markets retail and Fair-derived checks, two-branch unknown-outcome evaluation, core/optrisk exposure check, and absolute daily loss cap.

package risk

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/optrisk"
	"github.com/GeometerLabs/markets/core/order"
)

// evalCtx is one order's view of the world: the request, the state, and the
// quantities every check reads, computed once.
type evalCtx struct {
	l   Limits
	req order.Request
	s   State

	// signed is the order's size with the side's sign; pos and after are the
	// strategy's position before and after it, apos and aafter the account's.
	signed       decimal.Decimal
	pos, after   decimal.Decimal
	apos, aafter decimal.Decimal

	// reducing is true when the order only reduces the strategy's position;
	// notReducing says why it does not. unknownBranchFailed records that the
	// order reduced under the unfilled branch but failed under a filled branch
	// of an unresolved unknown-outcome order on the same instrument (ADR 002 §5.4).
	reducing            bool
	notReducing         string
	unknownBranchFailed bool

	// unit is the reporting-asset value of one quantity unit at the mark (at the
	// index for options); orderUnit the same at the order's own price.
	unit      decimal.Decimal
	orderUnit decimal.Decimal
	// notional is the order's value in the reporting asset at its own price.
	notional decimal.Decimal
	// alloc is the allocation the allocation-based caps measure against: the
	// strategy's allocation scaled by its drawdown tier (AllocationScale).
	alloc decimal.Decimal
}

func newEvalCtx(l Limits, req order.Request, s State) *evalCtx {
	c := &evalCtx{l: l, req: req, s: s}
	c.signed = req.Size
	if req.Side == order.Sell {
		c.signed = req.Size.Neg()
	}
	c.pos = s.Strategy.Position
	c.after = c.pos.Add(c.signed)
	c.apos = s.Account.Position
	c.aafter = c.apos.Add(c.signed)

	exposurePrice := s.Mark
	if s.Spec.Kind == instrument.Option {
		exposurePrice = s.Index
	}
	c.unit = quoteValue(s.Spec, decimal.FromInt(1), exposurePrice).Mul(s.QuoteRate)
	orderPrice := exposurePrice
	if req.Type == order.Limit && s.Spec.Kind != instrument.Option {
		orderPrice = req.Price
	}
	c.orderUnit = quoteValue(s.Spec, decimal.FromInt(1), orderPrice).Mul(s.QuoteRate)
	c.notional = req.Size.Mul(c.orderUnit)
	c.alloc = s.Strategy.Allocation.Mul(AllocationScale(l, s.Strategy))

	c.classify()
	return c
}

// quoteValue is the value of qty in the instrument's quote asset at price:
// quantity × multiplier × price for linear instruments, and the face value
// quantity × multiplier for inverse ones, whose price converts the base
// asset, not the quote. For options price is the underlying's index price.
func quoteValue(spec instrument.Spec, qty, price decimal.Decimal) decimal.Decimal {
	multiplier, _ := spec.Multiplier()
	v := qty.Mul(multiplier)
	if spec.ContractType == instrument.Linear {
		return v.Mul(price)
	}
	return v
}

// classify decides whether the order only reduces the strategy's position.
// An order reduces when its side opposes the position and its size does not
// exceed what the position still has to give, which is |position| less the
// quantity already claimed by resting reducing orders, and it does not grow the
// account's absolute position either: the account checks are skipped for
// reducing orders, so an order that makes the account less flat must not pass as
// one. A strategy long 1 in an account short 2 cannot get "flatter" by selling. For an option with a
// known structure it must also leave the structure no riskier than it was
// (see NoMoreExposure): closing the long leg of a spread shrinks the position
// in that instrument and grows the risk of the short leg that stays.
func (c *evalCtx) classify() {
	switch {
	case c.pos.IsZero():
		c.notReducing = "the strategy is flat in this instrument"
	case c.signed.Sign() == c.pos.Sign():
		c.notReducing = "the order is on the side of the position"
	case c.req.Size.GreaterThan(c.pos.Abs().Sub(c.s.Orders.RestingReduceQty)):
		c.notReducing = "the order is larger than the position not already claimed by resting reducing orders"
	case abs(c.aafter).GreaterThan(abs(c.apos)):
		c.notReducing = "the order would grow the account's position in this instrument, which other strategies hold the other way"
	case c.s.Structure != nil && !NoMoreExposure(c.s.Structure.Before, c.s.Structure.After):
		c.notReducing = "the order leaves the option structure riskier than before"
	case c.s.OptionRisk != nil && len(c.s.OptionRisk.BeforeLegs) > 0 && len(c.s.OptionRisk.Legs) > 0 &&
		!optrisk.NoMoreExposure(c.s.OptionRisk.BeforeLegs, c.s.OptionRisk.Legs):
		c.notReducing = "the order leaves the option book with more exposure than before"
	case !c.reducesUnknownBranches():
		c.notReducing = "the order does not reduce exposure across both filled and unfilled branches of unresolved unknown-outcome orders"
		c.unknownBranchFailed = true
	default:
		c.reducing = true
	}
}

// check is one step of the gate. Steps run in the order checkList lists them;
// the first refusal is Check's answer and all of them are CheckAll's.
type check struct {
	// reducing marks the checks that also judge risk-reducing orders.
	reducing bool
	run      func(*evalCtx) *Refusal
}

// checkList is the fixed check order, after the preconditions (state_invalid,
// request_invalid). It is a function so no package-level state exists.
func checkList() []check {
	return []check{
		// Kill switch and honesty about reducing.
		{true, checkKill},
		{true, checkReduceOnly},
		// State layer: no new risk while the world cannot be trusted.
		{false, checkDisconnected},
		{false, checkReconciliation},
		{false, checkUnknownOutcome},
		{false, checkDataStale},
		{false, checkClockSkew},
		{false, checkRegime},
		{false, checkMarkDivergence},
		// Order layer: sanity that every order, even an exit, must pass.
		{false, checkProductAllowed},
		{true, checkOrderQuantity},
		{true, checkOrderNotional},
		{true, checkPriceBand},
		{true, checkPriceCollar},
		{true, checkOrderRate},
		{true, checkOrdersPerIntent},
		{false, checkOpenOrders},
		{false, checkChargesShare},
		// Instrument layer.
		{false, checkSegmentAllowed},
		{false, checkSymbolAllowed},
		{false, checkPositionSize},
		{false, checkLiquidityShare},
		{false, checkBookDepth},
		{false, checkDepthFloor},
		// Option structures.
		{false, checkOptionWorstCase},
		{false, checkOptionRisk},
		{false, checkOptionBudget},
		// Strategy layer.
		{false, checkStrategyDailyLoss},
		{false, checkStrategyDrawdown},
		{false, checkLosingStreak},
		{false, checkStrategyGross},
		// Account layer.
		{false, checkAccountDailyLoss},
		{false, checkDailyTradeCount},
		{false, checkLosingStreakCooloff},
		{false, checkPostLossPause},
		{false, checkAccountMargin},
		{false, checkAccountGross},
		{false, checkAccountCushion},
		{false, checkAccountNet},
		// Venue layer.
		{false, checkVenueCapital},
	}
}

// preconditions returns the refusals that make the other checks meaningless:
// an invalid State or an invalid request. When there are any, they are the
// whole answer.
func preconditions(reporting string, req order.Request, s State) []Refusal {
	if out := validateState(reporting, s, true); len(out) > 0 {
		return out
	}
	if err := req.Validate(s.Spec); err != nil {
		return []Refusal{{
			Code: CodeRequestInvalid, Layer: LayerInput, Limit: "order.request", Detail: err.Error(),
			Message: fmt.Sprintf("request %s is not a valid order for %s: %v", req.ClientID, s.Spec.ID, err),
		}}
	}
	return nil
}

// ---- State validation ----------------------------------------------------------

// validateState checks that the caller supplied everything the checks read.
// The kill mode is checked only when checkKill is set: the switch's own
// evaluation has not been given one yet.
func validateState(reporting string, s State, checkKill bool) []Refusal {
	var out []Refusal
	bad := func(field, format string, args ...any) {
		msg := fmt.Sprintf(format, args...)
		out = append(out, Refusal{
			Code: CodeStateInvalid, Layer: LayerInput, Limit: field, Detail: msg,
			Message: fmt.Sprintf("state.%s: %s", field, msg),
		})
	}
	positive := func(field string, d decimal.Decimal) {
		if !d.IsPositive() {
			bad(field, "must be positive, got %s", d)
		}
	}
	nonNegative := func(field string, d decimal.Decimal) {
		if d.IsNegative() {
			bad(field, "must not be negative, got %s", d)
		}
	}

	if s.Now.IsZero() {
		bad("now", "the check time is required")
	}
	if err := s.Spec.Validate(); err != nil {
		bad("spec", "%v", err)
	}
	if string(s.Reporting) != reporting {
		bad("reporting", "is %q, the limits are in %q", s.Reporting, reporting)
	}
	positive("quote_rate", s.QuoteRate)
	positive("mark", s.Mark)
	if s.Spec.Kind == instrument.Option {
		positive("index", s.Index)
	}
	nonNegative("volume_24h", s.Volume24h)
	if checkKill && !s.Kill.Valid() {
		bad("kill", "unknown mode %q", s.Kill)
	}
	if !s.Health.Connection.Valid() {
		bad("health.connection", "unknown status %q", s.Health.Connection)
	}
	if !s.Health.Regime.Valid() {
		bad("health.regime", "unknown regime %q", s.Health.Regime)
	}
	if !s.Health.Reconciliation.Valid() {
		bad("health.reconciliation", "unknown status %q", s.Health.Reconciliation)
	}

	st := s.Strategy
	if !plainName(st.Name) {
		bad("strategy.name", "is required, without whitespace")
	}
	positive("strategy.allocation", st.Allocation)
	positive("strategy.equity", st.Equity)
	positive("strategy.high_water", st.HighWater)
	if st.HighWater.IsPositive() && st.HighWater.LessThan(st.Equity) {
		bad("strategy.high_water", "%s is below the equity %s", st.HighWater, st.Equity)
	}
	nonNegative("strategy.gross_exposure", st.GrossExposure)
	nonNegative("strategy.option_max_loss", st.OptionMaxLoss)
	if st.LosingStreak < 0 {
		bad("strategy.losing_streak", "must not be negative, got %d", st.LosingStreak)
	}

	ac := s.Account
	positive("account.equity", ac.Equity)
	positive("account.day_start_equity", ac.DayStartEquity)
	nonNegative("account.gross_exposure", ac.GrossExposure)
	nonNegative("account.margin_used", ac.MarginUsed)
	nonNegative("account.margin_rate", ac.MarginRate)
	nonNegative("account.high_water", ac.HighWater)
	if ac.DailyTrades < 0 {
		bad("account.daily_trades", "must not be negative, got %d", ac.DailyTrades)
	}
	if ac.LosingStreak < 0 {
		bad("account.losing_streak", "must not be negative, got %d", ac.LosingStreak)
	}
	nonNegative("account.last_loss_amount", ac.LastLossAmount)

	nonNegative("venue.equity", s.Venue.Equity)
	nonNegative("venue.fund_equity", s.Venue.FundEquity)
	if s.Venue.FundEquity.LessThan(s.Venue.Equity) {
		bad("venue.fund_equity", "%s is below the venue's equity %s", s.Venue.FundEquity, s.Venue.Equity)
	}
	if s.Orders.Open < 0 {
		bad("orders.open", "must not be negative, got %d", s.Orders.Open)
	}
	nonNegative("orders.resting_reduce_qty", s.Orders.RestingReduceQty)
	if s.Orders.UnknownOutcomeCount < 0 {
		bad("orders.unknown_outcome_count", "must not be negative, got %d", s.Orders.UnknownOutcomeCount)
	}
	for i, u := range s.Orders.UnknownInstrumentOrders {
		if u.SignedQty.IsZero() {
			bad(fmt.Sprintf("orders.unknown_instrument_orders[%d].signed_qty", i), "must be non-zero")
		}
		if u.OptionStructureFilled != nil {
			nonNegative(fmt.Sprintf("orders.unknown_instrument_orders[%d].option_structure_filled.before.max_loss", i), u.OptionStructureFilled.Before.MaxLoss)
			nonNegative(fmt.Sprintf("orders.unknown_instrument_orders[%d].option_structure_filled.after.max_loss", i), u.OptionStructureFilled.After.MaxLoss)
		}
	}
	nonNegative("health.mark_divergence", s.Health.MarkDivergence)
	nonNegative("estimated_charges", s.EstimatedCharges)
	nonNegative("expected_move", s.ExpectedMove)
	if s.OptionRisk != nil {
		nonNegative("option_risk.used_worst_case_loss", s.OptionRisk.UsedWorstCaseLoss)
	}

	if s.Structure != nil {
		nonNegative("structure.before.max_loss", s.Structure.Before.MaxLoss)
		nonNegative("structure.after.max_loss", s.Structure.After.MaxLoss)
	}
	if d := s.Depth; d != nil {
		if d.At.IsZero() {
			bad("depth.at", "the book's time is required")
		}
		positive("depth.mid", d.Mid)
		if !d.NearBPS.IsPositive() || !d.NearBPS.LessThan(d.FarBPS) {
			bad("depth.near_bps", "must be positive and below far_bps %s, got %s", d.FarBPS, d.NearBPS)
		}
		for _, f := range []struct {
			name string
			v    decimal.Decimal
		}{{"depth.bid_near", d.BidNear}, {"depth.ask_near", d.AskNear}, {"depth.bid_far", d.BidFar}, {"depth.ask_far", d.AskFar}} {
			nonNegative(f.name, f.v)
		}
		if d.BidNear.GreaterThan(d.BidFar) || d.AskNear.GreaterThan(d.AskFar) {
			bad("depth", "the near band holds more than the far band, which contains it")
		}
	}
	return out
}

// ---- Comparison helpers --------------------------------------------------------

func abs(d decimal.Decimal) decimal.Decimal { return d.Abs() }

// ratioUp returns n ÷ d rounded up to six places, for reporting an observed
// ratio: a failing value is never shown as equal to its limit. d must be
// positive; it returns zero otherwise.
func ratioUp(n, d decimal.Decimal) decimal.Decimal {
	if !d.IsPositive() {
		return decimal.Zero
	}
	q, err := n.Quo(d, 6, decimal.ToPositiveInf)
	if err != nil {
		return decimal.Zero
	}
	return q
}

// millis returns d in milliseconds, exactly.
func millis(d time.Duration) decimal.Decimal { return decimal.New(int64(d), 6) }

// ---- Kill switch and reduce-only -----------------------------------------------

func checkKill(c *evalCtx) *Refusal {
	m := c.s.Kill
	switch {
	case m == Armed:
		return nil
	case m.RefusesReducing(), !c.reducing:
		return refuseDetail(m.refusalCode(), LayerKill, "kill_switch.mode", string(m),
			"the kill switch is %s: %s", m, killAllows(m))
	}
	return nil
}

func killAllows(m Mode) string {
	if m == Halted {
		return "no orders are approved"
	}
	return "only risk-reducing orders are approved"
}

func checkReduceOnly(c *evalCtx) *Refusal {
	if c.req.ReduceOnly && !c.reducing {
		// When reduction failed solely because of an unresolved unknown-outcome
		// order on this instrument, let checkUnknownOutcome return
		// CodeUnknownOutcome (ADR 002 §5.4).
		if c.unknownBranchFailed {
			return nil
		}
		return refuseDetail(CodeReduceOnlyViolation, LayerOrder, "order.reduce_only", c.notReducing,
			"order %s is reduce-only but %s", c.req.ClientID, c.notReducing)
	}
	return nil
}

// ---- State layer ---------------------------------------------------------------

func checkDisconnected(c *evalCtx) *Refusal   { return disconnected(c.s.Health) }
func checkReconciliation(c *evalCtx) *Refusal { return reconciliationBreak(c.s.Health) }
func checkDataStale(c *evalCtx) *Refusal      { return dataStale(c.l, c.s.Now, c.s.Health) }
func checkClockSkew(c *evalCtx) *Refusal      { return clockSkew(c.l, c.s.Now, c.s.Health) }
func checkRegime(c *evalCtx) *Refusal         { return regimeCrisis(c.s.Health) }

// The state evaluators below are shared with the kill switch's automatic
// triggers (Switch.Evaluate), so the gate and the switch apply one definition
// of each condition.

func disconnected(h Health) *Refusal {
	if h.Connection == ConnConnected {
		return nil
	}
	return refuseDetail(CodeDisconnected, LayerState, "state.connection", string(h.Connection),
		"the venue connection is %s; new risk stops until it is back", h.Connection)
}

func reconciliationBreak(h Health) *Refusal {
	if h.Reconciliation == ReconClean {
		return nil
	}
	return refuseDetail(CodeReconciliationBreak, LayerState, "state.reconciliation", string(h.Reconciliation),
		"the book does not reconcile with the venue (%s); new risk stops until the break is resolved", h.Reconciliation)
}

// dataStale passes at an age of exactly MaxDataAge.
func dataStale(l Limits, now time.Time, h Health) *Refusal {
	limit := l.State.MaxDataAge.Std()
	if h.LastMarketData.IsZero() {
		return refuseDetail(CodeDataStale, LayerState, "state.max_data_age", "no market data",
			"no market data has been received")
	}
	age := now.Sub(h.LastMarketData)
	if age > limit {
		return refuse(CodeDataStale, LayerState, "state.max_data_age", OpAtMost, millis(limit), millis(age), UnitMillis,
			"market data is %s old, the limit is %s", age, limit)
	}
	return nil
}

// clockSkew passes at an offset of exactly MaxClockSkew either way. Market data
// stamped later than now by more than the tolerance is the same fault seen from
// the other side.
func clockSkew(l Limits, now time.Time, h Health) *Refusal {
	limit := l.State.MaxClockSkew.Std()
	skew := h.ClockSkew
	if skew < 0 {
		skew = -skew
	}
	if skew > limit {
		return refuse(CodeClockSkew, LayerState, "state.max_clock_skew", OpAtMost, millis(limit), millis(skew), UnitMillis,
			"the clock is off by %s, the limit is %s", skew, limit)
	}
	if !h.LastMarketData.IsZero() {
		if ahead := h.LastMarketData.Sub(now); ahead > limit {
			return refuse(CodeClockSkew, LayerState, "state.max_clock_skew", OpAtMost, millis(limit), millis(ahead), UnitMillis,
				"market data is stamped %s in the future, the tolerance is %s", ahead, limit)
		}
	}
	return nil
}

func regimeCrisis(h Health) *Refusal {
	if h.Regime != RegimeCrisis {
		return nil
	}
	return refuseDetail(CodeRegimeCrisis, LayerState, "state.regime", string(h.Regime),
		"the regime is %s; new risk stops", h.Regime)
}

// ---- Order layer ---------------------------------------------------------------

// skipsUnset reports whether an unset limit is skipped rather than refused:
// an exit is never blocked by a sanity limit nobody configured.
func (c *evalCtx) skipsUnset() bool { return c.reducing }

func checkOrderNotional(c *evalCtx) *Refusal {
	limit := c.l.Order.MaxNotional
	if limit == nil {
		if c.skipsUnset() {
			return nil
		}
		return notConfigured(LayerOrder, "order.max_notional")
	}
	if c.notional.GreaterThan(*limit) {
		return refuse(CodeOrderNotionalCap, LayerOrder, "order.max_notional", OpAtMost, *limit, c.notional, UnitReporting,
			"order notional %s %s is above the cap %s", c.notional, c.s.Reporting, *limit)
	}
	return nil
}

// checkPriceCollar compares exactly: |price − mark| × 10000 <= bps × mark. A
// price exactly on the collar passes. Market orders have no price to check.
// When order.price_band is configured, checkPriceBand supersedes the bps-only
// collar so low-priced instruments can use the minimum absolute band floor.
func checkPriceCollar(c *evalCtx) *Refusal {
	if c.req.Type != order.Limit || c.l.Order.PriceBand != nil {
		return nil
	}
	return collar(c, c.l.Order.PriceCollarBPS, "order.price_collar_bps")
}

// collar refuses a limit price more than bps from the mark, named limit.
func collar(c *evalCtx, bps decimal.Decimal, limit string) *Refusal {
	distance := abs(c.req.Price.Sub(c.s.Mark)).Mul(decimal.FromInt(10000))
	if distance.GreaterThan(bps.Mul(c.s.Mark)) {
		return refuse(CodePriceCollar, LayerOrder, limit, OpAtMost, bps, ratioUp(distance, c.s.Mark), UnitBPS,
			"limit price %s is %s bps from the mark %s, the collar is %s bps", c.req.Price, ratioUp(distance, c.s.Mark), c.s.Mark, bps)
	}
	return nil
}

// checkOrderRate counts the orders sent in the window (now − window, now]; the
// order being checked would be one more.
func checkOrderRate(c *evalCtx) *Refusal {
	r := c.l.Order.Rate
	if r == nil {
		if c.skipsUnset() {
			return nil
		}
		return notConfigured(LayerOrder, "order.rate")
	}
	return rateExceeded(c.s.Now, *r, c.s.Orders.Recent, CodeOrderRate, "order.rate", "orders")
}

// rateExceeded counts the times in the window (now − window, now] and
// refuses when one more would exceed the limit.
func rateExceeded(now time.Time, r RateLimit, times []time.Time, code Code, limit, what string) *Refusal {
	n := countAfter(times, now.Add(-r.Window.Std()))
	if n >= r.MaxOrders {
		return refuse(code, LayerOrder, limit, OpAtMost, decimal.FromInt(int64(r.MaxOrders)), decimal.FromInt(int64(n+1)), UnitCount,
			"%d %s in the last %s, the limit is %d", n, what, r.Window.Std(), r.MaxOrders)
	}
	return nil
}

// countAfter counts the times strictly after from.
func countAfter(times []time.Time, from time.Time) int {
	n := 0
	for _, t := range times {
		if t.After(from) {
			n++
		}
	}
	return n
}

func checkOrdersPerIntent(c *evalCtx) *Refusal { return ordersPerIntent(c.l, c.s.Now, c.s.Orders, 1) }

// ordersPerIntent compares the orders sent in the ratio's window, plus
// adding (the order being checked, or none for the kill switch's trigger),
// with the intents received in it: n <= ratio × intents, judged only once n
// reaches the minimum. Exact: nothing is divided.
func ordersPerIntent(l Limits, now time.Time, f OrderFlow, adding int) *Refusal {
	r := l.Order.IntentRatio
	if r == nil {
		return nil
	}
	from := now.Add(-r.Window.Std())
	n := countAfter(f.Recent, from) + adding
	k := countAfter(f.Intents, from)
	limit := r.MaxOrdersPerIntent.Mul(decimal.FromInt(int64(k)))
	if n < r.MinOrders || !decimal.FromInt(int64(n)).GreaterThan(limit) {
		return nil
	}
	return refuse(CodeOrdersPerIntent, LayerOrder, "order.intent_ratio", OpAtMost, limit, decimal.FromInt(int64(n)), UnitCount,
		"%d orders for %d intents in the last %s, the limit is %s orders per intent", n, k, r.Window.Std(), r.MaxOrdersPerIntent)
}

func checkOpenOrders(c *evalCtx) *Refusal {
	limit := c.l.Order.MaxOpenOrders
	if limit == nil {
		return notConfigured(LayerOrder, "order.max_open_orders")
	}
	if c.s.Orders.Open >= *limit {
		return refuse(CodeOpenOrders, LayerOrder, "order.max_open_orders", OpAtMost, decimal.FromInt(int64(*limit)), decimal.FromInt(int64(c.s.Orders.Open+1)), UnitCount,
			"%d orders are resting, the limit is %d", c.s.Orders.Open, *limit)
	}
	return nil
}

// ---- Instrument layer ----------------------------------------------------------

// increases reports whether the order grows the strategy's absolute position.
func (c *evalCtx) increases() bool { return abs(c.after).GreaterThan(abs(c.pos)) }

func checkPositionSize(c *evalCtx) *Refusal {
	share := c.l.Instrument.MaxPositionShare
	if share == nil {
		return notConfigured(LayerInstrument, "instrument.max_position_share")
	}
	limit := share.Mul(c.alloc)
	value := abs(c.after).Mul(c.unit)
	if c.increases() && value.GreaterThan(limit) {
		return refuse(CodePositionSize, LayerInstrument, "instrument.max_position_share", OpAtMost, limit, value, UnitReporting,
			"position of %s would be worth %s %s, above %s (%s of the allocation%s)", c.after, value, c.s.Reporting, limit, *share, c.scaledNote())
	}
	return nil
}

// checkLiquidityShare keeps the position within a share of the instrument's 24h
// volume, so it can be sold without being the market.
func checkLiquidityShare(c *evalCtx) *Refusal {
	limit := c.l.Instrument.MaxLiquidityShare.Mul(c.s.Volume24h)
	size := abs(c.after)
	if c.increases() && size.GreaterThan(limit) {
		return refuse(CodeLiquidityShare, LayerInstrument, "instrument.max_liquidity_share", OpAtMost, limit, size, UnitQuantity,
			"position of %s is above %s of the 24h volume %s", size, c.l.Instrument.MaxLiquidityShare, c.s.Volume24h)
	}
	return nil
}

// ---- Option structures ---------------------------------------------------------

func (c *evalCtx) isOption() bool { return c.s.Spec.Kind == instrument.Option }

// checkOptionRisk refuses undefined risk: a short option position needs a
// structure whose loss is bounded, and any structure supplied must be bounded
// after the order. The gate never infers cover; the caller supplies it.
// When account.option_worst_case is configured and no legacy State.Structure
// is supplied, checkOptionWorstCase enforces the defined-risk policy via
// core/optrisk instead.
func checkOptionRisk(c *evalCtx) *Refusal {
	if !c.isOption() {
		return nil
	}
	if ow := c.l.Account.OptionWorstCase; ow != nil && (c.s.Structure == nil || ow.AllowNakedShortOptions) {
		return nil
	}
	st := c.s.Structure
	switch {
	case c.after.IsNegative() && st == nil:
		return refuseDetail(CodeOptionUndefinedRisk, LayerInstrument, "option.structure", "no structure",
			"selling %s would leave a short option with no defined-risk structure supplied", c.s.Spec.ID)
	case st != nil && !st.After.Defined:
		return refuseDetail(CodeOptionUndefinedRisk, LayerInstrument, "option.structure", "unbounded",
			"the structure's loss is not bounded after this order")
	}
	return nil
}

// checkOptionBudget keeps the sum of the strategy's option structures'
// maximum losses within its budget. A long option's maximum loss is the
// premium: the limit price, or the mark for a market order. A structure the
// caller supplies carries its own maximum loss, which is what a short option
// needs. When strategy.option_max_loss is unset but account.option_worst_case
// carries MaxWorstCaseLoss, checkOptionWorstCase already enforced the option
// budget.
func checkOptionBudget(c *evalCtx) *Refusal {
	if !c.isOption() {
		return nil
	}
	share := c.l.Strategy.OptionMaxLoss
	if share == nil {
		if ow := c.l.Account.OptionWorstCase; ow != nil && ow.MaxWorstCaseLoss != nil {
			return nil
		}
		return notConfigured(LayerStrategy, "strategy.option_max_loss")
	}
	limit := share.Mul(c.alloc)
	var added, total decimal.Decimal
	if st := c.s.Structure; st != nil {
		added = st.After.MaxLoss.Sub(st.Before.MaxLoss)
		total = c.s.Strategy.OptionMaxLoss.Add(st.After.MaxLoss)
	} else {
		// A standalone order: the long quantity it adds, at its premium.
		longAdded := c.after
		if c.pos.IsPositive() {
			longAdded = c.after.Sub(c.pos)
		}
		price := c.s.Mark
		if c.req.Type == order.Limit {
			price = c.req.Price
		}
		multiplier, _ := c.s.Spec.Multiplier()
		if longAdded.IsPositive() {
			added = longAdded.Mul(multiplier).Mul(price).Mul(c.s.QuoteRate)
		}
		total = c.s.Strategy.OptionMaxLoss.Add(added)
	}
	if added.IsPositive() && total.GreaterThan(limit) {
		return refuse(CodeOptionMaxLoss, LayerStrategy, "strategy.option_max_loss", OpAtMost, limit, total, UnitReporting,
			"option maximum loss of %s %s would be above the budget %s (%s of the allocation%s)", total, c.s.Reporting, limit, *share, c.scaledNote())
	}
	return nil
}

// ---- Strategy layer ------------------------------------------------------------

func checkStrategyDailyLoss(c *evalCtx) *Refusal { return strategyDailyLoss(c.l, c.s.Strategy) }
func checkStrategyDrawdown(c *evalCtx) *Refusal  { return strategyDrawdown(c.l, c.s.Strategy) }

// strategyDailyLoss passes at a loss of exactly MaxDailyLoss × allocation.
func strategyDailyLoss(l Limits, st StrategyState) *Refusal {
	limit := l.Strategy.MaxDailyLoss.Mul(st.Allocation)
	loss := st.DailyPnL.Neg()
	if loss.GreaterThan(limit) {
		return refuse(CodeStrategyDailyLoss, LayerStrategy, "strategy.max_daily_loss", OpAtMost, limit, loss, UnitReporting,
			"strategy %q lost %s today, the limit is %s (%s of the allocation)", st.Name, loss, limit, l.Strategy.MaxDailyLoss)
	}
	return nil
}

// strategyDrawdown passes at a fall of exactly MaxDrawdown × the high-water mark.
func strategyDrawdown(l Limits, st StrategyState) *Refusal {
	limit := l.Strategy.MaxDrawdown.Mul(st.HighWater)
	fall := st.HighWater.Sub(st.Equity)
	if fall.GreaterThan(limit) {
		return refuse(CodeStrategyDrawdown, LayerStrategy, "strategy.max_drawdown", OpAtMost, limit, fall, UnitReporting,
			"strategy %q is %s below its high-water mark, the limit is %s (%s of it)", st.Name, fall, limit, l.Strategy.MaxDrawdown)
	}
	return nil
}

// checkLosingStreak pauses new risk after Losses losses in a row until Cooloff
// has passed since the latest one. It passes at exactly the end of the cool-off.
func checkLosingStreak(c *evalCtx) *Refusal {
	cfg := c.l.Strategy.LosingStreak
	st := c.s.Strategy
	if st.LosingStreak < cfg.Losses {
		return nil
	}
	if !st.LastLossAt.IsZero() && !c.s.Now.Before(st.LastLossAt.Add(cfg.Cooloff.Std())) {
		return nil
	}
	return refuse(CodeStrategyLosingStreak, LayerStrategy, "strategy.losing_streak", OpAtMost,
		decimal.FromInt(int64(cfg.Losses-1)), decimal.FromInt(int64(st.LosingStreak)), UnitCount,
		"strategy %q has lost %d trades in a row; new risk pauses for %s after the latest loss", st.Name, st.LosingStreak, cfg.Cooloff.Std())
}

func checkStrategyGross(c *evalCtx) *Refusal {
	mult := c.l.Strategy.MaxGrossExposure
	if mult == nil {
		return notConfigured(LayerStrategy, "strategy.max_gross_exposure")
	}
	limit := mult.Mul(c.alloc)
	before := c.s.Strategy.GrossExposure
	after := before.Add(abs(c.after).Sub(abs(c.pos)).Mul(c.unit))
	if after.GreaterThan(limit) && after.GreaterThan(before) {
		return refuse(CodeStrategyGrossExposure, LayerStrategy, "strategy.max_gross_exposure", OpAtMost, limit, after, UnitReporting,
			"strategy gross exposure would be %s %s, the limit is %s (%sx the allocation%s)", after, c.s.Reporting, limit, *mult, c.scaledNote())
	}
	return nil
}

// ---- Account layer -------------------------------------------------------------

func checkAccountDailyLoss(c *evalCtx) *Refusal { return accountDailyLoss(c.l, c.s.Account) }

// accountDailyLoss passes at a loss of exactly MaxDailyLoss × the day's
// starting equity, and (when configured) at exactly MaxDailyLossAmount.
func accountDailyLoss(l Limits, a AccountState) *Refusal {
	loss := a.DailyPnL.Neg()
	if absLimit := l.Account.MaxDailyLossAmount; absLimit != nil && loss.GreaterThan(*absLimit) {
		return refuse(CodeAccountDailyLoss, LayerAccount, "account.max_daily_loss_amount", OpAtMost, *absLimit, loss, UnitReporting,
			"the account lost %s today, the limit is %s", loss, *absLimit)
	}
	limit := l.Account.MaxDailyLoss.Mul(a.DayStartEquity)
	if loss.GreaterThan(limit) {
		return refuse(CodeAccountDailyLoss, LayerAccount, "account.max_daily_loss", OpAtMost, limit, loss, UnitReporting,
			"the account lost %s today, the limit is %s (%s of the day's starting equity)", loss, limit, l.Account.MaxDailyLoss)
	}
	return nil
}

// accountMarginExtra is the margin the order would add on the account: the
// growth of the account's absolute position at the instrument's margin rate.
// improves is true when the order shrinks that position.
func (c *evalCtx) accountMarginExtra() (extra decimal.Decimal, improves bool) {
	grow := abs(c.aafter).Sub(abs(c.apos))
	if grow.IsNegative() {
		return decimal.Zero, true
	}
	return grow.Mul(c.unit).Mul(c.s.Account.MarginRate), false
}

func checkAccountMargin(c *evalCtx) *Refusal {
	extra, improves := c.accountMarginExtra()
	return accountMargin(c.l, c.s.Account, extra, improves)
}

// accountMargin passes at margin use of exactly MaxMarginUse × equity. extra is
// the margin an order would add (zero for the kill switch's triggers); an order
// that improves the position is let through even when margin is over the limit,
// so the desk can always get flatter.
func accountMargin(l Limits, a AccountState, extra decimal.Decimal, improves bool) *Refusal {
	limit := l.Account.MaxMarginUse.Mul(a.Equity)
	used := a.MarginUsed.Add(extra)
	if used.GreaterThan(limit) && !improves {
		return refuse(CodeAccountMarginUse, LayerAccount, "account.max_margin_use", OpAtMost, limit, used, UnitReporting,
			"margin use would be %s, the limit is %s (%s of equity %s)", used, limit, l.Account.MaxMarginUse, a.Equity)
	}
	return nil
}

func checkAccountGross(c *evalCtx) *Refusal {
	mult := c.l.Account.MaxGrossLeverage
	if mult == nil {
		return notConfigured(LayerAccount, "account.max_gross_leverage")
	}
	limit := mult.Mul(c.s.Account.Equity)
	before := c.s.Account.GrossExposure
	after := before.Add(abs(c.aafter).Sub(abs(c.apos)).Mul(c.unit))
	if after.GreaterThan(limit) && after.GreaterThan(before) {
		return refuse(CodeAccountGrossLeverage, LayerAccount, "account.max_gross_leverage", OpAtMost, limit, after, UnitReporting,
			"account gross exposure would be %s %s, the limit is %s (%sx equity)", after, c.s.Reporting, limit, *mult)
	}
	return nil
}

func checkAccountNet(c *evalCtx) *Refusal {
	mult := c.l.Account.MaxNetLeverage
	if mult == nil {
		return notConfigured(LayerAccount, "account.max_net_leverage")
	}
	limit := mult.Mul(c.s.Account.Equity)
	before := c.s.Account.NetExposure
	after := before.Add(c.signed.Mul(c.unit))
	if abs(after).GreaterThan(limit) && abs(after).GreaterThan(abs(before)) {
		return refuse(CodeAccountNetLeverage, LayerAccount, "account.max_net_leverage", OpAtMost, limit, abs(after), UnitReporting,
			"account net exposure would be %s %s, the limit is %s (%sx equity)", after, c.s.Reporting, limit, *mult)
	}
	return nil
}

// ---- Venue layer ---------------------------------------------------------------

// checkVenueCapital keeps the capital held at the venue within a share of
// the fund's equity (T3): an order adds no capital to a venue, but no new
// risk is taken at a venue that already holds more of the fund than it
// should, until a sweep moves the excess off it. Exactly the share passes.
func checkVenueCapital(c *evalCtx) *Refusal {
	share := c.l.Venue.MaxCapitalShare
	if share == nil {
		return notConfigured(LayerVenue, "venue.max_capital_share")
	}
	v := c.s.Venue
	if !v.FundEquity.IsPositive() {
		return refuseDetail(CodeVenueCapital, LayerVenue, "venue.max_capital_share", "no fund equity",
			"the fund's equity is not known, so the share held at %s cannot be measured", c.s.Spec.Venue)
	}
	limit := share.Mul(v.FundEquity)
	if v.Equity.GreaterThan(limit) {
		return refuse(CodeVenueCapital, LayerVenue, "venue.max_capital_share", OpAtMost, limit, v.Equity, UnitReporting,
			"%s holds %s %s of the fund's %s, above %s (%s of it); sweep the excess before adding risk there",
			c.s.Spec.Venue, v.Equity, c.s.Reporting, v.FundEquity, limit, *share)
	}
	return nil
}
