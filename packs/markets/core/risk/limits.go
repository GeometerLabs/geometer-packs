// From dedun/core/risk/limits.go, 5 Dec 2026; changes: module path renamed; removed peg, liquidation-distance, margin-mode, and collateral limits; added retail and Fair-derived limit controls (allowlists, price band, charges share, option worst case, daily trade count, losing-streak cool-off, post-loss pause, order quantity cap, absolute daily loss).

package risk

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

// ErrInvalidConfig is wrapped by every limits or configuration validation
// failure.
var ErrInvalidConfig = errors.New("risk: invalid configuration")

// Duration is a time.Duration written as text, such as "5s" or "250ms".
type Duration time.Duration

// Std returns d as a time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// MarshalText writes d as Go duration text.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// UnmarshalText reads Go duration text such as "5s", "250ms" or "3h".
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("%w: duration %q: %v", ErrInvalidConfig, string(text), err)
	}
	*d = Duration(v)
	return nil
}

// Limits are the numbers the gate enforces for one venue, strategy and
// account. They are plain data: nothing in the gate's logic is a constant.
//
// Fields the plan gives a starting value for are plain values and always
// present (see DefaultLimits). Fields it leaves to the deployment are
// pointers and have no default: an unset one refuses new risk with
// CodeLimitNotConfigured, and never silently becomes zero or unlimited. Those
// are the order notional cap, the open-order and rate limits, the position
// size cap, the strategy gross exposure cap, the option max-loss budget, the
// account leverage caps and the venue capital share.
//
// The controls added by the research upgrades (ADR 0019) are optional
// pointers, slices or structs too, but an unset one is off rather than
// refusing: the emergency lane's own collar and rate budget, the cancel
// rate, the orders-per-intent ratio, the depth caps, the drawdown tiers, the
// account's drawdown cushion, the collateral rules, the margin modes, the
// mark and peg divergence limits and the instrument lock. Each was added
// after deployments existed, and an absent one leaves the gate exactly as it
// was. The engine configurations in config/engine set them.
//
// Ratios are fractions (0.02 is 2%), unless a name says otherwise. Absolute
// amounts are in the configuration's reporting asset.
type Limits struct {
	// ApprovalTTL is how long an Approved stays valid after the check. It is a
	// choice, not a plan number: short enough that a stale approval cannot be
	// submitted after the world has changed.
	ApprovalTTL Duration         `json:"approval_ttl"`
	Order       OrderLimits      `json:"order"`
	Instrument  InstrumentLimits `json:"instrument"`
	Strategy    StrategyLimits   `json:"strategy"`
	Account     AccountLimits    `json:"account"`
	Venue       VenueLimits      `json:"venue"`
	State       StateLimits      `json:"state"`
}

// OrderLimits are the order-layer sanity limits. They also apply to
// risk-reducing orders, except the open-order count (see the package documentation).
type OrderLimits struct {
	// MaxNotional caps one order's notional, in the reporting asset. Per venue.
	MaxNotional *decimal.Decimal `json:"max_notional,omitempty"`
	// PriceCollarBPS is how far a limit price may sit from the mark, in basis
	// points of the mark. Plan: 50.
	PriceCollarBPS decimal.Decimal `json:"price_collar_bps"`
	// MaxOpenOrders caps the strategy's resting orders on the venue.
	MaxOpenOrders *int `json:"max_open_orders,omitempty"`
	// Rate caps how many orders may be sent in a sliding window.
	Rate *RateLimit `json:"rate,omitempty"`
	// Emergency is the emergency reduce-only lane's own collar and rate
	// budget (Gate.CheckEmergency). Unset, the lane judges with the ordinary
	// collar and rate limit.
	Emergency *EmergencyLimits `json:"emergency,omitempty"`
	// CancelRate caps how many cancels may be sent in a sliding window
	// (Gate.CheckCancel). Off when unset.
	CancelRate *RateLimit `json:"cancel_rate,omitempty"`
	// IntentRatio caps orders sent per intent received, the runaway-loop
	// guard of T8. Off when unset.
	IntentRatio *IntentRatio `json:"intent_ratio,omitempty"`
	// MaxQuantity caps one order's size in the instrument's quantity unit. Off
	// when unset.
	MaxQuantity *decimal.Decimal `json:"max_quantity,omitempty"`
	// AllowedProducts restricts opening orders to the listed order.Product
	// values (intraday, delivery, carry). Off when nil; an empty non-nil slice
	// refuses all opening orders (fail flat).
	AllowedProducts []order.Product `json:"allowed_products,omitempty"`
	// PriceBand enforces Fair's validatePriceBands rule (percentage band with
	// minimum absolute width, and optional refusal of unprotected market
	// orders). Off when unset.
	PriceBand *PriceBandLimits `json:"price_band,omitempty"`
	// MaxChargesShare caps estimated order charges as a fraction of expected
	// move (when State.ExpectedMove is positive) or order notional. Off when
	// unset.
	MaxChargesShare *decimal.Decimal `json:"max_charges_share,omitempty"`
}

// PriceBandLimits configures Fair's validatePriceBands rule as plain data:
// a limit price must lie within max(Pct × refPrice, MinAbs) of the reference
// price, and unprotected market orders may be refused.
type PriceBandLimits struct {
	// Pct is the percentage half-band as a fraction (e.g. 0.005 for 0.5%).
	Pct decimal.Decimal `json:"pct"`
	// MinAbs is the minimum absolute half-band in the instrument's quote
	// currency (e.g. 2 for ₹2 on low-priced options).
	MinAbs decimal.Decimal `json:"min_abs"`
	// RejectUnprotectedMarket refuses bare market and market-trigger orders
	// that carry no limit price protection.
	RejectUnprotectedMarket bool `json:"reject_unprotected_market"`
}

// EmergencyLimits shape the emergency reduce-only lane (Gate.CheckEmergency):
// the exit that must not be blocked when the ordinary collar or rate budget
// would block it.
type EmergencyLimits struct {
	// CollarBPS is how far an emergency limit price may sit from the mark,
	// in basis points of the mark. It is at least the ordinary collar: the
	// lane sweeps the book down to this price (Plan prices its orders at the
	// collar's edge), so it bounds the worst fill the desk accepts to get
	// out.
	CollarBPS decimal.Decimal `json:"collar_bps"`
	// Rate is the lane's own budget, counted over emergency orders only
	// (OrderFlow.EmergencyRecent), so a busy strategy cannot use up the
	// exit's budget.
	Rate RateLimit `json:"rate"`
}

// IntentRatio caps the orders sent per intent received in a sliding window,
// once at least MinOrders were sent in it. An intent is one instruction to
// change a position: a leg of a decision, or a placement the kill switch's
// plan asks for. A loop that sends orders nobody asked for (Knight Capital,
// 2012) shows as a ratio far above what passive-then-cross execution and
// replans need.
type IntentRatio struct {
	MaxOrdersPerIntent decimal.Decimal `json:"max_orders_per_intent"`
	MinOrders          int             `json:"min_orders"`
	Window             Duration        `json:"window"`
}

// RateLimit allows at most MaxOrders orders in any Window.
type RateLimit struct {
	MaxOrders int      `json:"max_orders"`
	Window    Duration `json:"window"`
}

// InstrumentLimits are the per-instrument limits.
type InstrumentLimits struct {
	// MaxPositionShare caps the notional of the strategy's position in one
	// instrument, as a multiple of the strategy's allocation.
	MaxPositionShare *decimal.Decimal `json:"max_position_share,omitempty"`
	// MaxLiquidityShare caps the strategy's position as a fraction of the
	// instrument's 24h volume. Plan: 0.01. With Depth set it is the secondary
	// cap: volume says what can trade over a day, depth what can trade now,
	// and each catches what the other misses (volume spikes while depth
	// collapses; a quiet book can look deep).
	MaxLiquidityShare decimal.Decimal `json:"max_liquidity_share"`
	// Depth caps size by the displayed order book (T4). Off when unset.
	Depth *DepthLimits `json:"depth,omitempty"`
	// AllowedSymbols restricts opening orders to the listed instruments or
	// symbols ("*" permits any symbol). Off when nil; an empty non-nil slice
	// refuses all opening orders (fail flat).
	AllowedSymbols []string `json:"allowed_symbols,omitempty"`
	// AllowedSegments restricts opening orders to the listed exchange segments
	// (NSE_EQ, NSE_FO, BSE_EQ, BSE_FO). Off when nil; an empty non-nil slice
	// refuses all opening orders (fail flat).
	AllowedSegments []instrument.Segment `json:"allowed_segments,omitempty"`
}

// DepthLimits size orders and positions by the book near the touch, which is
// what an exit can actually trade into, and stop new risk when the book
// thins against the day's volume. On 10 October 2025 BTC depth within 10 bps
// fell 46% while volume spiked, so a cap on volume alone loosened exactly
// when it should have tightened.
type DepthLimits struct {
	// NearBPS and FarBPS are the bands around the mid, in basis points: the
	// plan's 10 and 50. The State's depth must be measured at these bands.
	NearBPS decimal.Decimal `json:"near_bps"`
	FarBPS  decimal.Decimal `json:"far_bps"`
	// MaxOrderShare caps an opening order at this share of the displayed
	// size within NearBPS on the side it takes (the asks for a buy).
	MaxOrderShare decimal.Decimal `json:"max_order_share"`
	// MaxPositionShare caps the position the order leaves at this share of
	// the displayed size within FarBPS on the side it would exit into (the
	// bids for a long).
	MaxPositionShare decimal.Decimal `json:"max_position_share"`
	// MinDepthToVolume is the floor on the thinner side's depth within
	// FarBPS over the 24h volume; below it new risk stops and the switch
	// holds the venue (cause depth_floor).
	MinDepthToVolume decimal.Decimal `json:"min_depth_to_volume"`
	// MaxAge is how old the book may be.
	MaxAge Duration `json:"max_age"`
}

// StrategyLimits are the per-strategy limits. A breach of the loss limits
// halts the strategy and requests its demotion to shadow.
type StrategyLimits struct {
	// MaxGrossExposure caps gross exposure as a multiple of the allocation.
	MaxGrossExposure *decimal.Decimal `json:"max_gross_exposure,omitempty"`
	// MaxDailyLoss is the day's loss as a fraction of the allocation. Plan: 0.02.
	MaxDailyLoss decimal.Decimal `json:"max_daily_loss"`
	// MaxDrawdown is the fall from the high-water mark as a fraction of it.
	// Plan: 0.10.
	MaxDrawdown decimal.Decimal `json:"max_drawdown"`
	// LosingStreak pauses new risk after consecutive losing trades. The plan
	// names the cool-off without a value; the default is the legacy one.
	LosingStreak LosingStreak `json:"losing_streak"`
	// OptionMaxLoss caps the sum of the maximum losses of the strategy's open
	// option structures, as a fraction of the allocation.
	OptionMaxLoss *decimal.Decimal `json:"option_max_loss,omitempty"`
	// DrawdownScale is the first drawdown tier (T9): past it the strategy
	// trades a smaller allocation. MaxDrawdown stays the stop. Off when
	// unset.
	DrawdownScale *DrawdownScale `json:"drawdown_scale,omitempty"`
	// InstrumentLock locks one instrument after repeated losing exits in it
	// (T9). Off when unset.
	InstrumentLock *InstrumentLock `json:"instrument_lock,omitempty"`
}

// DrawdownScale scales the strategy's allocation by Factor once its equity
// is more than At below its high-water mark: the multi-manager pods' "halve
// at about 5%" before the stop at MaxDrawdown. The scaled allocation is what
// the strategy sizes from and what the allocation-based caps (position size,
// gross exposure, option budget) are measured against; the daily loss limit
// keeps the full allocation, so the tier cannot make the stop come sooner.
type DrawdownScale struct {
	At     decimal.Decimal `json:"at"`
	Factor decimal.Decimal `json:"factor"`
}

// InstrumentLock holds new risk in one instrument (NoNewRisk on its
// instrument scope, rearm-only) once Losses closing trades in a row in it
// lost money: a stop-out guard per symbol, as Freqtrade's StoplossGuard
// keeps a pair out after repeated stops.
type InstrumentLock struct {
	Losses int `json:"losses"`
}

// LosingStreak pauses new risk for Cooloff after Losses losing trades in a row.
type LosingStreak struct {
	Losses  int      `json:"losses"`
	Cooloff Duration `json:"cooloff"`
}

// AccountLimits are the account-wide limits. A breach of the daily loss or
// margin limit flattens everything and requires a human re-arm.
type AccountLimits struct {
	// MaxGrossLeverage and MaxNetLeverage cap exposure as multiples of equity.
	MaxGrossLeverage *decimal.Decimal `json:"max_gross_leverage,omitempty"`
	MaxNetLeverage   *decimal.Decimal `json:"max_net_leverage,omitempty"`
	// MaxMarginUse is margin used as a fraction of equity. Plan: 0.35.
	MaxMarginUse decimal.Decimal `json:"max_margin_use"`
	// MaxDailyLoss is the day's loss as a fraction of the day's starting
	// equity. Plan: 0.03.
	MaxDailyLoss decimal.Decimal `json:"max_daily_loss"`
	// DrawdownCushion scales the gross leverage cap with the account's
	// drawdown cushion (Grossman and Zhou 1993) instead of a cliff: the cap
	// is MaxGrossLeverage × (equity − (1 − D) × high-water mark) ÷ D, the
	// full cap at the high-water mark and zero at a fall of D. It needs
	// MaxGrossLeverage. Off when unset.
	DrawdownCushion *decimal.Decimal `json:"drawdown_cushion,omitempty"`
	// MaxDailyLossAmount caps the account's daily loss as an absolute amount in
	// the reporting asset (e.g. INR), complementing the fractional MaxDailyLoss.
	// Off when unset.
	MaxDailyLossAmount *decimal.Decimal `json:"max_daily_loss_amount,omitempty"`
	// MaxDailyTrades caps opening trades per day (Fair guard_brakes.go
	// daily_trade_cap). Off when unset.
	MaxDailyTrades *int `json:"max_daily_trades,omitempty"`
	// LosingStreakCooloff pauses new opening orders for Cooloff after Losses
	// consecutive losing trades on the account (Fair guard_brakes.go
	// streak_cooloff). Off when unset.
	LosingStreakCooloff *LosingStreakCooloff `json:"losing_streak_cooloff,omitempty"`
	// PostLossPause pauses new opening orders for Pause after a single losing
	// trade whose loss exceeds MinLoss (Fair guard_brakes.go post_loss_pause).
	// Off when unset.
	PostLossPause *PostLossPause `json:"post_loss_pause,omitempty"`
	// OptionWorstCase enforces Fair's defined-risk option policy and worst-case
	// loss budget via core/optrisk. Off when unset.
	OptionWorstCase *OptionWorstCaseLimits `json:"option_worst_case,omitempty"`
}

// LosingStreakCooloff configures Fair's account-level losing-streak cool-off
// brake: after Losses consecutive losing trades, new opening orders are refused
// until Cooloff has elapsed since the latest loss.
type LosingStreakCooloff struct {
	Losses  int      `json:"losses"`
	Cooloff Duration `json:"cooloff"`
}

// PostLossPause configures Fair's post-loss pause brake: after a losing trade
// whose loss exceeds MinLoss (zero means any loss), new opening orders are
// refused until Pause has elapsed since that loss.
type PostLossPause struct {
	Pause   Duration        `json:"pause"`
	MinLoss decimal.Decimal `json:"min_loss,omitzero"`
}

// OptionWorstCaseLimits configures Fair's defined-risk option policy and
// worst-case loss budget, evaluated via core/optrisk.
type OptionWorstCaseLimits struct {
	// AllowNakedShortOptions, when explicitly true, permits unbounded short
	// option positions that optrisk.EvaluatePolicy would otherwise refuse.
	AllowNakedShortOptions bool `json:"allow_naked_short_options,omitempty"`
	// MaxWorstCaseLoss caps total open, working, and incoming option worst-case
	// loss in the reporting asset. When unset, only the defined-risk policy
	// applies.
	MaxWorstCaseLoss *decimal.Decimal `json:"max_worst_case_loss,omitempty"`
}

// VenueLimits are the per-venue limits.
type VenueLimits struct {
	// MaxCapitalShare caps the capital held at the venue as a fraction of
	// the fund's equity across every venue and off-venue holding: the plan's
	// "at most 30 to 40% of equity per venue". It used to compare the
	// account's margin in use with the account's own equity, which
	// duplicated account.max_margin_use; the key is unchanged, so a
	// configuration's value now means the fund-wide share (1 allows a
	// single-venue fund).
	MaxCapitalShare *decimal.Decimal `json:"max_capital_share,omitempty"`
}

// StateLimits are the thresholds of the state checks. Any reconciliation
// break and the crisis regime always stop new risk; they have no threshold.
type StateLimits struct {
	// MaxDataAge is how old the latest market data may be. Plan: 5s.
	MaxDataAge Duration `json:"max_data_age"`
	// MaxClockSkew is the largest tolerated clock offset, either way. Plan: 250ms.
	MaxClockSkew Duration `json:"max_clock_skew"`
	// MaxMarkDivergenceBPS is how far the venue's mark may sit from its
	// independent references (index, cross-venue median) before new risk
	// stops (T5). Off when unset.
	MaxMarkDivergenceBPS *decimal.Decimal `json:"max_mark_divergence_bps,omitempty"`
}

// DefaultLimits returns the plan's starting values. Everything the plan does
// not number is left unset (see Limits). The two non-plan values are the
// losing-streak cool-off, taken from the legacy system (3 losses, 3 hours),
// and the approval TTL.
func DefaultLimits() Limits {
	return Limits{
		ApprovalTTL: Duration(2 * time.Second),
		Order:       OrderLimits{PriceCollarBPS: decimal.FromInt(50)},
		Instrument:  InstrumentLimits{MaxLiquidityShare: decimal.MustParse("0.01")},
		Strategy: StrategyLimits{
			MaxDailyLoss: decimal.MustParse("0.02"),
			MaxDrawdown:  decimal.MustParse("0.10"),
			LosingStreak: LosingStreak{Losses: 3, Cooloff: Duration(3 * time.Hour)},
		},
		Account: AccountLimits{
			MaxMarginUse: decimal.MustParse("0.35"),
			MaxDailyLoss: decimal.MustParse("0.03"),
		},
		State: StateLimits{
			MaxDataAge:   Duration(5 * time.Second),
			MaxClockSkew: Duration(250 * time.Millisecond),
		},
	}
}

// clone returns a deep copy, so an override applied to it never reaches the
// configuration it came from.
func (l Limits) clone() Limits {
	c := l
	c.Order.MaxNotional = cloneDec(l.Order.MaxNotional)
	if l.Order.MaxOpenOrders != nil {
		v := *l.Order.MaxOpenOrders
		c.Order.MaxOpenOrders = &v
	}
	if l.Order.Rate != nil {
		v := *l.Order.Rate
		c.Order.Rate = &v
	}
	if l.Order.Emergency != nil {
		v := *l.Order.Emergency
		c.Order.Emergency = &v
	}
	if l.Order.CancelRate != nil {
		v := *l.Order.CancelRate
		c.Order.CancelRate = &v
	}
	if l.Order.IntentRatio != nil {
		v := *l.Order.IntentRatio
		c.Order.IntentRatio = &v
	}
	c.Order.MaxQuantity = cloneDec(l.Order.MaxQuantity)
	c.Order.AllowedProducts = slices.Clone(l.Order.AllowedProducts)
	if l.Order.PriceBand != nil {
		v := *l.Order.PriceBand
		c.Order.PriceBand = &v
	}
	c.Order.MaxChargesShare = cloneDec(l.Order.MaxChargesShare)
	if l.Instrument.Depth != nil {
		v := *l.Instrument.Depth
		c.Instrument.Depth = &v
	}
	c.Instrument.AllowedSymbols = slices.Clone(l.Instrument.AllowedSymbols)
	c.Instrument.AllowedSegments = slices.Clone(l.Instrument.AllowedSegments)
	if l.Strategy.DrawdownScale != nil {
		v := *l.Strategy.DrawdownScale
		c.Strategy.DrawdownScale = &v
	}
	if l.Strategy.InstrumentLock != nil {
		v := *l.Strategy.InstrumentLock
		c.Strategy.InstrumentLock = &v
	}
	c.Account.DrawdownCushion = cloneDec(l.Account.DrawdownCushion)
	c.Account.MaxDailyLossAmount = cloneDec(l.Account.MaxDailyLossAmount)
	if l.Account.MaxDailyTrades != nil {
		v := *l.Account.MaxDailyTrades
		c.Account.MaxDailyTrades = &v
	}
	if l.Account.LosingStreakCooloff != nil {
		v := *l.Account.LosingStreakCooloff
		c.Account.LosingStreakCooloff = &v
	}
	if l.Account.PostLossPause != nil {
		v := *l.Account.PostLossPause
		c.Account.PostLossPause = &v
	}
	if l.Account.OptionWorstCase != nil {
		v := *l.Account.OptionWorstCase
		v.MaxWorstCaseLoss = cloneDec(l.Account.OptionWorstCase.MaxWorstCaseLoss)
		c.Account.OptionWorstCase = &v
	}
	c.State.MaxMarkDivergenceBPS = cloneDec(l.State.MaxMarkDivergenceBPS)
	c.Instrument.MaxPositionShare = cloneDec(l.Instrument.MaxPositionShare)
	c.Strategy.MaxGrossExposure = cloneDec(l.Strategy.MaxGrossExposure)
	c.Strategy.OptionMaxLoss = cloneDec(l.Strategy.OptionMaxLoss)
	c.Account.MaxGrossLeverage = cloneDec(l.Account.MaxGrossLeverage)
	c.Account.MaxNetLeverage = cloneDec(l.Account.MaxNetLeverage)
	c.Venue.MaxCapitalShare = cloneDec(l.Venue.MaxCapitalShare)
	return c
}

func cloneDec(d *decimal.Decimal) *decimal.Decimal {
	if d == nil {
		return nil
	}
	v := *d
	return &v
}

// Validate checks every limit that is set; all problems are reported
// together.
func (l Limits) Validate() error {
	var errs []error
	bad := func(name, want string) { errs = append(errs, fmt.Errorf("%s: must be %s", name, want)) }

	one := decimal.FromInt(1)
	positive := func(d decimal.Decimal) bool { return d.IsPositive() }
	inUnit := func(d decimal.Decimal) bool { return d.IsPositive() && d.LessThanOrEqual(one) }
	optional := func(name string, d *decimal.Decimal, ok func(decimal.Decimal) bool, want string) {
		if d != nil && !ok(*d) {
			bad(name, want)
		}
	}

	if l.ApprovalTTL <= 0 {
		bad("approval_ttl", "positive")
	}
	optional("order.max_notional", l.Order.MaxNotional, positive, "positive")
	if !l.Order.PriceCollarBPS.IsPositive() || l.Order.PriceCollarBPS.GreaterThanOrEqual(decimal.FromInt(10000)) {
		bad("order.price_collar_bps", "in (0, 10000)")
	}
	if l.Order.MaxOpenOrders != nil && *l.Order.MaxOpenOrders < 1 {
		bad("order.max_open_orders", "at least 1")
	}
	if r := l.Order.Rate; r != nil {
		if r.MaxOrders < 1 {
			bad("order.rate.max_orders", "at least 1")
		}
		if r.Window <= 0 {
			bad("order.rate.window", "positive")
		}
	}
	optional("instrument.max_position_share", l.Instrument.MaxPositionShare, positive, "positive")
	if !inUnit(l.Instrument.MaxLiquidityShare) {
		bad("instrument.max_liquidity_share", "in (0, 1]")
	}
	optional("strategy.max_gross_exposure", l.Strategy.MaxGrossExposure, positive, "positive")
	if !inUnit(l.Strategy.MaxDailyLoss) {
		bad("strategy.max_daily_loss", "in (0, 1]")
	}
	if !inUnit(l.Strategy.MaxDrawdown) {
		bad("strategy.max_drawdown", "in (0, 1]")
	}
	if l.Strategy.LosingStreak.Losses < 1 {
		bad("strategy.losing_streak.losses", "at least 1")
	}
	if l.Strategy.LosingStreak.Cooloff <= 0 {
		bad("strategy.losing_streak.cooloff", "positive")
	}
	optional("strategy.option_max_loss", l.Strategy.OptionMaxLoss, inUnit, "in (0, 1]")
	optional("account.max_gross_leverage", l.Account.MaxGrossLeverage, positive, "positive")
	optional("account.max_net_leverage", l.Account.MaxNetLeverage, positive, "positive")
	if !inUnit(l.Account.MaxMarginUse) {
		bad("account.max_margin_use", "in (0, 1]")
	}
	if !inUnit(l.Account.MaxDailyLoss) {
		bad("account.max_daily_loss", "in (0, 1]")
	}
	optional("venue.max_capital_share", l.Venue.MaxCapitalShare, inUnit, "in (0, 1]")
	if l.State.MaxDataAge <= 0 {
		bad("state.max_data_age", "positive")
	}
	if l.State.MaxClockSkew <= 0 {
		bad("state.max_clock_skew", "positive")
	}
	l.validateUpgrades(bad)
	l.validateRetailControls(bad)
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalidConfig, errors.Join(errs...))
}

// validateRetailControls checks the optional Geometer Markets / Fair-derived
// controls that are set.
func (l Limits) validateRetailControls(bad func(name, want string)) {
	one := decimal.FromInt(1)
	inUnit := func(d decimal.Decimal) bool { return d.IsPositive() && d.LessThanOrEqual(one) }
	if l.Order.MaxQuantity != nil && !l.Order.MaxQuantity.IsPositive() {
		bad("order.max_quantity", "positive")
	}
	for _, p := range l.Order.AllowedProducts {
		if p == "" || !p.Valid() {
			bad("order.allowed_products", fmt.Sprintf("valid product (intraday, delivery, carry), got %q", p))
		}
	}
	if pb := l.Order.PriceBand; pb != nil {
		if !pb.Pct.IsPositive() || !pb.Pct.LessThan(one) {
			bad("order.price_band.pct", "in (0, 1)")
		}
		if pb.MinAbs.IsNegative() {
			bad("order.price_band.min_abs", "non-negative")
		}
	}
	if l.Order.MaxChargesShare != nil && !inUnit(*l.Order.MaxChargesShare) {
		bad("order.max_charges_share", "in (0, 1]")
	}
	for _, sym := range l.Instrument.AllowedSymbols {
		if !plainName(sym) {
			bad("instrument.allowed_symbols", fmt.Sprintf("non-empty without whitespace, got %q", sym))
		}
	}
	for _, seg := range l.Instrument.AllowedSegments {
		if !seg.Valid() {
			bad("instrument.allowed_segments", fmt.Sprintf("valid exchange segment (NSE_EQ, NSE_FO, BSE_EQ, BSE_FO), got %q", seg))
		}
	}
	if l.Account.MaxDailyLossAmount != nil && !l.Account.MaxDailyLossAmount.IsPositive() {
		bad("account.max_daily_loss_amount", "positive")
	}
	if l.Account.MaxDailyTrades != nil && *l.Account.MaxDailyTrades < 1 {
		bad("account.max_daily_trades", "at least 1")
	}
	if ls := l.Account.LosingStreakCooloff; ls != nil {
		if ls.Losses < 1 {
			bad("account.losing_streak_cooloff.losses", "at least 1")
		}
		if ls.Cooloff <= 0 {
			bad("account.losing_streak_cooloff.cooloff", "positive")
		}
	}
	if pl := l.Account.PostLossPause; pl != nil {
		if pl.Pause <= 0 {
			bad("account.post_loss_pause.pause", "positive")
		}
		if pl.MinLoss.IsNegative() {
			bad("account.post_loss_pause.min_loss", "non-negative")
		}
	}
	if ow := l.Account.OptionWorstCase; ow != nil {
		if ow.MaxWorstCaseLoss != nil && !ow.MaxWorstCaseLoss.IsPositive() {
			bad("account.option_worst_case.max_worst_case_loss", "positive")
		}
	}
}

// validateUpgrades checks the optional controls of ADR 0019 that are set.
func (l Limits) validateUpgrades(bad func(name, want string)) {
	one := decimal.FromInt(1)
	tenK := decimal.FromInt(10000)
	inUnit := func(d decimal.Decimal) bool { return d.IsPositive() && d.LessThanOrEqual(one) }
	bps := func(d decimal.Decimal) bool { return d.IsPositive() && d.LessThan(tenK) }
	rate := func(name string, r RateLimit) {
		if r.MaxOrders < 1 {
			bad(name+".max_orders", "at least 1")
		}
		if r.Window <= 0 {
			bad(name+".window", "positive")
		}
	}
	if e := l.Order.Emergency; e != nil {
		if !bps(e.CollarBPS) || e.CollarBPS.LessThan(l.Order.PriceCollarBPS) {
			bad("order.emergency.collar_bps", "in (0, 10000) and at least order.price_collar_bps")
		}
		rate("order.emergency.rate", e.Rate)
	}
	if r := l.Order.CancelRate; r != nil {
		rate("order.cancel_rate", *r)
	}
	if r := l.Order.IntentRatio; r != nil {
		if r.MaxOrdersPerIntent.LessThan(one) {
			bad("order.intent_ratio.max_orders_per_intent", "at least 1")
		}
		if r.MinOrders < 1 {
			bad("order.intent_ratio.min_orders", "at least 1")
		}
		if r.Window <= 0 {
			bad("order.intent_ratio.window", "positive")
		}
	}
	if dl := l.Instrument.Depth; dl != nil {
		if !bps(dl.NearBPS) || !bps(dl.FarBPS) || !dl.NearBPS.LessThan(dl.FarBPS) {
			bad("instrument.depth.near_bps and far_bps", "in (0, 10000) with near below far")
		}
		if !inUnit(dl.MaxOrderShare) {
			bad("instrument.depth.max_order_share", "in (0, 1]")
		}
		if !inUnit(dl.MaxPositionShare) {
			bad("instrument.depth.max_position_share", "in (0, 1]")
		}
		if !dl.MinDepthToVolume.IsPositive() {
			bad("instrument.depth.min_depth_to_volume", "positive")
		}
		if dl.MaxAge <= 0 {
			bad("instrument.depth.max_age", "positive")
		}
	}
	if ds := l.Strategy.DrawdownScale; ds != nil {
		if !ds.At.IsPositive() || !ds.At.LessThan(l.Strategy.MaxDrawdown) {
			bad("strategy.drawdown_scale.at", "positive and below strategy.max_drawdown")
		}
		if !ds.Factor.IsPositive() || !ds.Factor.LessThan(one) {
			bad("strategy.drawdown_scale.factor", "in (0, 1)")
		}
	}
	if il := l.Strategy.InstrumentLock; il != nil && il.Losses < 1 {
		bad("strategy.instrument_lock.losses", "at least 1")
	}
	if d := l.Account.DrawdownCushion; d != nil {
		if !inUnit(*d) {
			bad("account.drawdown_cushion", "in (0, 1]")
		}
		if l.Account.MaxGrossLeverage == nil {
			bad("account.drawdown_cushion", "set together with account.max_gross_leverage, which it scales")
		}
	}
	if d := l.State.MaxMarkDivergenceBPS; d != nil && !bps(*d) {
		bad("state.max_mark_divergence_bps", "in (0, 10000)")
	}
}
