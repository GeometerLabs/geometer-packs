// From dedun/core/risk/state.go, 5 Dec 2026; changes: module path renamed; removed peg, liquidation-distance, margin-mode, and collateral fields; added retail and Fair-derived state inputs (daily trades, account losing streak / last loss, unknown outcomes, estimated charges, and core/optrisk inputs).

package risk

import (
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/optrisk"
)

// Regime is the market regime a classifier reports.
type Regime string

// Regimes.
const (
	RegimeNormal   Regime = "normal"
	RegimeElevated Regime = "elevated"
	// RegimeCrisis stops new risk. Elevated has no effect on the gate: it is
	// for the strategies and the sizer, which see the same classification.
	RegimeCrisis Regime = "crisis"
)

// Valid reports whether r is a defined regime.
func (r Regime) Valid() bool { return r == RegimeNormal || r == RegimeElevated || r == RegimeCrisis }

// ReconStatus is the result of the latest reconciliation of the book with the
// venue's statements.
type ReconStatus string

// Reconciliation statuses. The zero value is not Clean: an unknown status is
// never read as clean.
const (
	ReconClean  ReconStatus = "clean"
	ReconBroken ReconStatus = "broken"
)

// Valid reports whether s is a defined status.
func (s ReconStatus) Valid() bool { return s == ReconClean || s == ReconBroken }

// ConnStatus says whether the caller's connection to the venue is up: both the
// market-data stream and the execution stream.
type ConnStatus string

// Connection statuses. The zero value is not Connected: an unknown status is
// never read as up.
const (
	ConnConnected    ConnStatus = "connected"
	ConnDisconnected ConnStatus = "disconnected"
)

// Valid reports whether s is a defined status.
func (s ConnStatus) Valid() bool { return s == ConnConnected || s == ConnDisconnected }

// Health is what the caller knows about whether its view of the world can be
// trusted. The checks on it are the state layer, and the kill switch's
// automatic triggers read the same fields (see Switch.Evaluate), so the gate
// and the switch cannot disagree.
type Health struct {
	// LastMarketData is the time of the latest market data the caller's marks
	// rest on. Zero means none.
	LastMarketData time.Time
	// ClockSkew is the measured offset between the local clock and the venue's,
	// either sign.
	ClockSkew time.Duration
	// Connection is the venue connection. Fresh prices do not make a dead
	// execution stream safe, so a disconnect stops new risk on its own.
	Connection     ConnStatus
	Reconciliation ReconStatus
	Regime         Regime
	// MarkDivergence is how far the order's instrument's mark sits from the
	// farthest of its independent references (the venue's index, a
	// cross-venue median), in basis points of the reference; zero when none
	// is known. MarkReference names that reference, for the message.
	MarkDivergence decimal.Decimal
	MarkReference  string
}

// BookDepth is the displayed size near the touch of the order's instrument,
// measured from the mid at two bands (the depth limits' near and far bands,
// which it must match). Sizes are in the instrument's quantity unit.
type BookDepth struct {
	// At is the time of the book the depth was measured on.
	At  time.Time
	Mid decimal.Decimal
	// NearBPS and FarBPS are the bands, in basis points of the mid.
	NearBPS, FarBPS decimal.Decimal
	// BidNear is the bid size priced within NearBPS below the mid, and so on.
	BidNear, AskNear decimal.Decimal
	BidFar, AskFar   decimal.Decimal
}

// StrategyState is the strategy's own book. Amounts are in the reporting
// asset.
type StrategyState struct {
	Name string
	// Allocation is the capital the strategy may risk.
	Allocation decimal.Decimal
	Equity     decimal.Decimal
	// HighWater is the highest equity the strategy has reached; at least Equity.
	HighWater decimal.Decimal
	// DailyPnL is the day's profit and loss, negative for a loss, net of costs.
	DailyPnL decimal.Decimal
	// Position is the strategy's signed position in the order's instrument.
	Position decimal.Decimal
	// GrossExposure and NetExposure are the notional of the strategy's
	// positions at marks, before the order: gross is the sum of absolute
	// values, net the signed sum.
	GrossExposure decimal.Decimal
	NetExposure   decimal.Decimal
	// LosingStreak is the number of consecutive losing closed trades, and
	// LastLossAt when the latest one closed.
	LosingStreak int
	LastLossAt   time.Time
	// InstrumentLosses is the number of consecutive losing closing trades in
	// the order's instrument, the count the instrument lock reads.
	InstrumentLosses int
	// OptionMaxLoss is the sum of the maximum losses of the strategy's open
	// option structures, excluding the structure the order belongs to when
	// State.Structure is set.
	OptionMaxLoss decimal.Decimal
}

// AccountState is the whole account across strategies. Amounts are in the
// reporting asset.
type AccountState struct {
	Equity decimal.Decimal
	// DayStartEquity is the equity at the start of the risk day, the base of
	// the daily loss limit.
	DayStartEquity decimal.Decimal
	DailyPnL       decimal.Decimal
	// Position is the account's signed net position in the order's instrument.
	Position      decimal.Decimal
	GrossExposure decimal.Decimal
	NetExposure   decimal.Decimal
	// MarginUsed is the margin currently held against positions and orders.
	MarginUsed decimal.Decimal
	// MarginRate is the initial margin the venue requires per unit of added
	// notional of this instrument, as a fraction (0.1 for 10x). It is 0 for
	// instruments that use no margin.
	MarginRate decimal.Decimal
	// HighWater is the highest equity the account has reached, the base of
	// the drawdown cushion; zero when the caller does not track it.
	HighWater decimal.Decimal
	// DailyTrades is the number of opening trades already submitted or filled
	// on the account today, read by the daily_trade_count check.
	DailyTrades int
	// LosingStreak is the count of consecutive losing closed trades on the
	// account (unknown outcomes neither extend nor end a streak, per Fair's
	// guard_brakes.go), and LastLossAt is when the latest losing trade closed.
	LosingStreak int
	LastLossAt   time.Time
	// LastLossAmount is the positive loss magnitude (in the reporting asset) of
	// the latest losing trade, read by the post_loss_pause check when MinLoss
	// is configured.
	LastLossAmount decimal.Decimal
}

// VenueState is the capital held at the order's venue against the fund's.
type VenueState struct {
	// Equity is the capital held at the venue, in the reporting asset: what
	// the fund would lose if the venue failed (Bybit, February 2025) or
	// stopped withdrawals.
	Equity decimal.Decimal
	// FundEquity is the fund's equity across every venue and off-venue
	// holding, in the reporting asset; at least Equity.
	FundEquity decimal.Decimal
}

// OrderFlow is the strategy's order activity at the venue.
type OrderFlow struct {
	// Open is the number of the strategy's resting orders.
	Open int
	// Recent holds the send times of the strategy's orders, emergency ones
	// included, in any order: the rate limit counts those in its window and
	// the orders-per-intent ratio those in its own. Older times are ignored.
	Recent []time.Time
	// EmergencyRecent holds the send times of the orders the emergency lane
	// approved, which its own rate budget counts (EmergencyLimits.Rate).
	EmergencyRecent []time.Time
	// Intents holds the times intents arrived: decision legs and the kill
	// switch's placements, which the orders-per-intent ratio counts against
	// Recent.
	Intents []time.Time
	// RestingReduceQty is the unfilled size of the strategy's orders in this
	// instrument that already count as reducing its position, resting or in
	// flight (sent and not yet acknowledged). An order only reduces what they
	// have not already claimed, so two reducing orders can never flip the
	// position between them.
	RestingReduceQty decimal.Decimal
	// UnknownOutcomeCount is the number of unresolved orders on the account
	// whose broker outcome is unknown (Fair exposure_gate.go, ADR 002 §5.4).
	// When positive (or when UnknownInstrumentOrders is non-empty), new opening
	// orders are refused with CodeUnknownOutcome.
	UnknownOutcomeCount int
	// UnknownInstrumentOrders lists unresolved outcome_unknown orders on the
	// same instrument as the order being checked, used for conservative
	// two-branch reduce_only evaluation across filled and unfilled branches
	// (ADR 002 §5.4).
	UnknownInstrumentOrders []UnknownOrder
}

// UnknownOrder describes an unsettled order on the request's instrument whose
// broker execution outcome is unknown. The gate evaluates risk reduction across
// both the unfilled branch and the filled branch so a reduce-only order cannot
// accidentally flip or increase exposure if the unknown order filled.
type UnknownOrder struct {
	// ClientID identifies the unsettled order (optional, for refusal messages).
	ClientID string
	// SignedQty is the signed quantity the order adds if filled (+buy, -sell).
	SignedQty decimal.Decimal
	// OptionStructureFilled optionally holds the option structure risk before
	// and after the incoming order assuming this unknown order filled.
	OptionStructureFilled *OptionStructure
}

// OptionRiskInput supplies option legs and open worst-case usage for the
// core/optrisk defined-risk policy and worst-case loss budget check
// (CodeOptionWorstCase). When nil or when Legs is empty on an option
// instrument, the gate synthesizes a single optrisk.Leg from the request,
// State.Spec, and State.Mark.
type OptionRiskInput struct {
	// Legs is the resulting option/hedge structure after the incoming order.
	Legs []optrisk.Leg
	// BeforeLegs is the optional structure before the incoming order, used with
	// optrisk.NoMoreExposure to verify risk reduction on multi-leg books.
	BeforeLegs []optrisk.Leg
	// Underlyings optionally names each leg's underlying (passed to
	// optrisk.EvaluatePolicy to reject mixed underlyings).
	Underlyings []string
	// Holding optionally supplies share holdings covering short calls.
	Holding *optrisk.PolicyHolding
	// UsedWorstCaseLoss is the worst-case loss already reserved or held by
	// other open and working option structures on the account, in the reporting
	// asset.
	UsedWorstCaseLoss decimal.Decimal
}

// RiskOf is the loss profile of an option structure at one moment.
type RiskOf struct {
	// Defined reports that the structure's loss is bounded (every short leg is
	// covered).
	Defined bool
	// MaxLoss is the structure's maximum loss in the reporting asset, premiums
	// included: what the option budget is spent on. Meaningful only when Defined.
	MaxLoss decimal.Decimal
	// Floor is the lowest payoff at expiry ignoring premiums, in the reporting
	// asset (negative is a loss): the exposure the structure keeps, which is
	// what decides whether an order reduces it (NoMoreExposure).
	Floor decimal.Decimal
}

// OptionStructure describes the option structure an order belongs to, as the
// caller computes it (Bounds does the arithmetic for single-expiry linear
// structures). It is required to open or grow a short option, and optional
// otherwise.
type OptionStructure struct {
	// Before and After are the structure's risk without and with the order
	// filled.
	Before RiskOf
	After  RiskOf
}

// State is everything the gate decides on, assembled by the caller from its
// book, feeds and kill switch. It is plain data: the gate reads no clock and
// no store. Amounts are in the reporting asset unless a field says otherwise.
type State struct {
	// Now is the check time.
	Now time.Time
	// Spec is the instrument's terms in force at Now.
	Spec instrument.Spec
	// Mark and Index are positive prices; Index is the underlying's index price
	// and is needed for options only.
	Mark  decimal.Decimal
	Index decimal.Decimal
	// Volume24h is the instrument's traded volume over 24 hours, in its
	// quantity unit.
	Volume24h decimal.Decimal
	// Reporting is the asset the amounts are in; it must equal the
	// configuration's. QuoteRate is the value of one unit of Spec.Quote in it
	// (1 when they are the same asset). Nothing converts silently.
	Reporting money.Asset
	QuoteRate decimal.Decimal

	Strategy StrategyState
	Account  AccountState
	Venue    VenueState
	Orders   OrderFlow
	Health   Health
	// Kill is the effective kill-switch mode for the order's venue and strategy
	// (Switch.Effective). It must be set; the zero value is invalid.
	Kill Mode
	// Structure is the option structure the order belongs to; nil for
	// instruments that are not options or orders that stand alone.
	Structure *OptionStructure
	// Depth is the order book near the touch; nil when no book is known.
	Depth *BookDepth
	// EstimatedCharges is the estimated transaction charges for the order in
	// the reporting asset (computed by the caller, e.g. via core/costs/india),
	// read by the charges_share check when order.max_charges_share is set.
	EstimatedCharges decimal.Decimal
	// ExpectedMove is the optional denominator in the reporting asset for the
	// charges_share check (e.g. target move or premium at risk). When zero,
	// charges_share compares EstimatedCharges against order notional.
	ExpectedMove decimal.Decimal
	// OptionRisk optionally supplies multi-leg option inputs and open
	// worst-case loss usage for the core/optrisk option_worst_case check.
	OptionRisk *OptionRiskInput
}
