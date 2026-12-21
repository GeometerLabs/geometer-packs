package scenarios

import "strings"

// PositionKind identifies the instrument class of a portfolio leg.
type PositionKind string

const (
	KindEquity     PositionKind = "equity"
	KindFuture     PositionKind = "future"
	KindOptionCall PositionKind = "option_call"
	KindOptionPut  PositionKind = "option_put"
)

// NormalizeKind maps canonical and common short-hand instrument kinds to a
// canonical PositionKind. It returns false when kind is unsupported.
func NormalizeKind(kind PositionKind) (PositionKind, bool) {
	switch strings.ToLower(strings.TrimSpace(string(kind))) {
	case "equity", "stock", "share":
		return KindEquity, true
	case "future", "fut":
		return KindFuture, true
	case "option_call", "ce", "call": // wordcheck:ignore
		return KindOptionCall, true
	case "option_put", "pe", "put":
		return KindOptionPut, true
	default:
		return "", false
	}
}

// Explicit unpriced-leg reason codes surfaced in Provenance.Unpriced.
const (
	ReasonMissingSpot     = "missing_spot"
	ReasonMissingIV       = "missing_iv"
	ReasonMissingStrike   = "missing_strike"
	ReasonExpiredOption   = "expired_option"
	ReasonUnsupportedKind = "unsupported_kind"
	ReasonZeroQuantity    = "zero_quantity"
	ReasonInvalidNumber   = "invalid_number"
)

// Underlying pricing status values matching the Scenario Lab view model.
const (
	StatusOK       = "ok"
	StatusPartial  = "partial"
	StatusUnpriced = "unpriced"
)

// ProvenanceKindSimulation tags simulation outputs clearly at the data layer.
const (
	ProvenanceKindSimulation = "simulation"
	PricingModelBlack76      = "black76_and_linear"
)

// Position represents one leg of a stock, index, futures, or options portfolio.
// Qty is signed: positive for long exposure, negative for short exposure.
// LotSize defaults to 1 when zero. ImpliedVol and Rate are annualized decimals
// (for example 0.20 for 20% volatility and 0.05 for 5% rate).
type Position struct {
	Symbol     string       `json:"symbol"`
	Underlying string       `json:"underlying"`
	Currency   string       `json:"currency,omitempty"`
	Kind       PositionKind `json:"kind"`
	Qty        float64      `json:"qty"`
	EntryPrice float64      `json:"entry_price,omitempty"`
	Spot       float64      `json:"spot"`
	Strike     float64      `json:"strike,omitempty"`
	ExpiryDays float64      `json:"expiry_days,omitempty"`
	ImpliedVol float64      `json:"implied_vol,omitempty"`
	Rate       float64      `json:"rate,omitempty"`
	LotSize    float64      `json:"lot_size,omitempty"`
}

// UnpricedLeg records a position that could not be priced and the exact reason.
type UnpricedLeg struct {
	Symbol     string `json:"symbol"`
	Underlying string `json:"underlying,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Reason     string `json:"reason"`
}

// Provenance makes the scope, model, and completeness of a scenario run
// explicit so unpriced legs are never silently omitted.
type Provenance struct {
	Kind         string        `json:"kind"`
	PricingModel string        `json:"pricing_model"`
	PricedLegs   int           `json:"priced_legs"`
	TotalLegs    int           `json:"total_legs"`
	Partial      bool          `json:"partial"`
	Unpriced     []UnpricedLeg `json:"unpriced,omitempty"`
	Assumptions  []string      `json:"assumptions,omitempty"`
}

// ShockRequest configures a 2D spot-move × volatility-shift stress grid.
// When SpotMovesPct or VolShiftsPct are omitted, default symmetric grids are used.
type ShockRequest struct {
	Positions      []Position `json:"positions"`
	SpotMovesPct   []float64  `json:"spot_moves_pct,omitempty"`
	VolShiftsPct   []float64  `json:"vol_shifts_pct,omitempty"`
	TimeDays       float64    `json:"time_days,omitempty"`
	PortfolioValue float64    `json:"portfolio_value,omitempty"`
}

// ShockCell holds the portfolio P&L at one (SpotMovePct, VolShiftPct, TimeDays) point.
type ShockCell struct {
	SpotMovePct float64 `json:"spot_move_pct"`
	VolShiftPct float64 `json:"vol_shift_pct"`
	TimeDays    float64 `json:"time_days"`
	PnL         float64 `json:"pnl"`
	PnLPct      float64 `json:"pnl_pct"`
}

// LossDriver reports one priced position's contribution at the worst-case scenario.
// Drivers are ordered from largest negative contribution (loss) to largest positive offset.
type LossDriver struct {
	Symbol     string       `json:"symbol"`
	Underlying string       `json:"underlying"`
	Kind       PositionKind `json:"kind"`
	Qty        float64      `json:"qty"`
	PnL        float64      `json:"pnl"`
	SharePct   float64      `json:"share_pct"`
}

// UnderlyingSummary groups coverage, spot reference, and stress P&L by underlying.
type UnderlyingSummary struct {
	Underlying   string        `json:"underlying"`
	Currency     string        `json:"currency,omitempty"`
	Status       string        `json:"status"`
	Spot         float64       `json:"spot,omitempty"`
	TotalLegs    int           `json:"total_legs"`
	PricedLegs   int           `json:"priced_legs"`
	BaseValue    float64       `json:"base_value"`
	WorstCasePnL float64       `json:"worst_case_pnl"`
	BestCasePnL  float64       `json:"best_case_pnl"`
	Unpriced     []UnpricedLeg `json:"unpriced,omitempty"`
}

// ShockResponse is the complete result of RunShockGrid.
type ShockResponse struct {
	SpotMovesPct []float64           `json:"spot_moves_pct"`
	VolShiftsPct []float64           `json:"vol_shifts_pct"`
	TimeDays     float64             `json:"time_days"`
	BaseValue    float64             `json:"base_value"`
	Grid         [][]ShockCell       `json:"grid,omitempty"`
	WorstCase    *ShockCell          `json:"worst_case,omitempty"`
	BestCase     *ShockCell          `json:"best_case,omitempty"`
	LossDrivers  []LossDriver        `json:"loss_drivers,omitempty"`
	ByUnderlying []UnderlyingSummary `json:"by_underlying,omitempty"`
	Provenance   Provenance          `json:"provenance"`
}

// Episode defines a named stress scenario combining a spot move, a relative
// implied-volatility shift, and elapsed holding time in days.
type Episode struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Regime      string  `json:"regime,omitempty"`
	SpotMovePct float64 `json:"spot_move_pct"`
	VolShiftPct float64 `json:"vol_shift_pct"`
	TimeDays    float64 `json:"time_days"`
}

// EpisodeOutcome records the portfolio's simulated P&L under one Episode.
type EpisodeOutcome struct {
	Episode     Episode      `json:"episode"`
	PnL         float64      `json:"pnl"`
	PnLPct      float64      `json:"pnl_pct"`
	LossDrivers []LossDriver `json:"loss_drivers,omitempty"`
}

// EpisodeReport aggregates outcomes across all evaluated episodes with full provenance.
type EpisodeReport struct {
	BaseValue    float64             `json:"base_value"`
	Outcomes     []EpisodeOutcome    `json:"outcomes,omitempty"`
	WorstEpisode *EpisodeOutcome     `json:"worst_episode,omitempty"`
	BestEpisode  *EpisodeOutcome     `json:"best_episode,omitempty"`
	ByUnderlying []UnderlyingSummary `json:"by_underlying,omitempty"`
	Provenance   Provenance          `json:"provenance"`
}
