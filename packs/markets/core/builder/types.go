package builder

import "github.com/GeometerLabs/markets/core/scenarios"

// Leg side constants.
const (
	SideBuy  = "buy"
	SideSell = "sell"
)

// ExitTargetMode specifies how an exit trigger threshold is expressed.
type ExitTargetMode string

const (
	// ModeAmount specifies an explicit currency amount trigger.
	ModeAmount ExitTargetMode = "amount"
	// ModePctOfBound specifies a percentage of the structure's bounded worst-case
	// loss (for stop-loss) or bounded best-case outcome (for upper exit).
	ModePctOfBound ExitTargetMode = "pct_of_bound"
)

// Resolved exit side identifiers.
const (
	ExitSideUpper    = "upper_exit"
	ExitSideStopLoss = "stop_loss"
)

// Exit-target validation problem codes.
const (
	ProblemAmountOnlyUnboundedDownside = "amount_only_unbounded_downside"
	ProblemAmountOnlyUnboundedUpside   = "amount_only_unbounded_upside"
	ProblemInvalidExitMode             = "invalid_exit_mode"
	ProblemNonPositiveValue            = "non_positive_value"
	ProblemPctOutOfRange               = "pct_out_of_range"
	ProblemZeroBoundReference          = "zero_bound_reference"
)

// RuleDraftDisclaimer is attached to every Evaluation to reinforce the
// tools-only boundary.
// wordcheck:ignore
const RuleDraftDisclaimer = "User-authored rule definition only — not a trade idea, advice, or endorsement."

// LegSpec defines one instrument leg in a user-authored multi-leg rule draft.
// Qty must be strictly positive; Side ("buy" or "sell") determines direction.
// LotSize defaults to 1 when zero. ImpliedVol is an annualized decimal
// (for example 0.16 for 16% annualized implied volatility).
type LegSpec struct {
	Symbol     string                 `json:"symbol"`
	Underlying string                 `json:"underlying"`
	Kind       scenarios.PositionKind `json:"kind"`
	Side       string                 `json:"side"`
	Qty        float64                `json:"qty"`
	Strike     float64                `json:"strike,omitempty"`
	ExpiryDays float64                `json:"expiry_days,omitempty"`
	EntryPrice float64                `json:"entry_price,omitempty"`
	Spot       float64                `json:"spot"`
	ImpliedVol float64                `json:"implied_vol,omitempty"`
	LotSize    float64                `json:"lot_size,omitempty"`
}

// ExitTarget configures an optional upper exit or stop-loss trigger on a draft.
type ExitTarget struct {
	Mode    ExitTargetMode `json:"mode"`
	Value   float64        `json:"value"`
	Enabled bool           `json:"enabled"`
}

// RuleDraft captures a blank-canvas, user-authored multi-leg rule definition
// together with risk caps and automated exit parameters.
type RuleDraft struct {
	ID               string      `json:"id"`
	Name             string      `json:"name"`
	Underlying       string      `json:"underlying"`
	Currency         string      `json:"currency"`
	Legs             []LegSpec   `json:"legs"`
	MaxLossCap       float64     `json:"max_loss_cap"`
	UpperExit        *ExitTarget `json:"upper_exit,omitempty"`
	StopLossExit     *ExitTarget `json:"stop_loss_exit,omitempty"`
	TimeExitLocal    string      `json:"time_exit_local,omitempty"`
	ReduceOnlyOnExit bool        `json:"reduce_only_on_exit"`
}

// PayoffPoint records the combined net payoff across all legs at one relative
// spot move percentage.
type PayoffPoint struct {
	SpotMovePct float64 `json:"spot_move_pct"`
	SpotPrice   float64 `json:"spot_price"`
	PnL         float64 `json:"pnl"`
}

// ResolvedExit reports the validation result and currency trigger magnitude
// for one enabled ExitTarget. TriggerAmount is always a non-negative currency
// magnitude (for upper_exit: net gain threshold; for stop_loss: net loss
// threshold).
type ResolvedExit struct {
	Side           string         `json:"side"`
	Mode           ExitTargetMode `json:"mode"`
	InputValue     float64        `json:"input_value"`
	TriggerAmount  float64        `json:"trigger_amount"`
	Valid          bool           `json:"valid"`
	ProblemCode    string         `json:"problem_code,omitempty"`
	ProblemMessage string         `json:"problem_message,omitempty"`
}

// Evaluation is the deterministic output of Evaluate for a RuleDraft.
type Evaluation struct {
	Draft           RuleDraft     `json:"draft"`
	BoundedDownside bool          `json:"bounded_downside"`
	BoundedUpside   bool          `json:"bounded_upside"`
	WorstCaseLoss   float64       `json:"worst_case_loss"`
	BestCaseOutcome float64       `json:"best_case_outcome"`
	FitsDraftCap    bool          `json:"fits_draft_cap"`
	FitsAccountCap  bool          `json:"fits_account_cap"`
	PayoffCurve     []PayoffPoint `json:"payoff_curve"`
	UpperExitResult *ResolvedExit `json:"upper_exit_result,omitempty"`
	StopLossResult  *ResolvedExit `json:"stop_loss_result,omitempty"`
	Warnings        []string      `json:"warnings,omitempty"`
	Disclaimer      string        `json:"disclaimer"`
}
