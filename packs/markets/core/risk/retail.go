// Package risk — Retail limits file format (limits.json).
//
// Why this file exists: Geometer Markets users configure their guard through a
// single plain-language limits.json file rather than institutional multi-scope
// override trees. DecodeRetailLimits enforces strict decoding (unknown fields,
// nulls, floats, and missing mandatory fields all fail flat), DefaultRetailLimits
// provides fixed uncustomized starting values that geometer-markets init asks
// the user to confirm (never personalized to user capital, per compliance
// Policy §9a Rule 5), and ToLimits / ToGateConfig translate RetailLimits into
// core/risk's Limits, Config, and a deterministic configuration hash.

package risk

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// RetailLimitsSchemaVersion is the schema version accepted by DecodeRetailLimits.
const RetailLimitsSchemaVersion = 1

// MaxRetailOrdersPerSecond is the exchange retail API order-rate ceiling (10 OPS).
const MaxRetailOrdersPerSecond = 10

// RetailReportingAsset is the reporting currency of RetailLimits (Indian Rupee).
const RetailReportingAsset money.Asset = "INR"

// RetailLimits is the plain, trader-friendly limits.json configuration format.
//
// Every mandatory field is non-omitempty and must be explicitly stated in JSON;
// DecodeRetailLimits fails flat if any mandatory field is absent, null, or
// invalid, so an incomplete configuration can never open risk silently.
// Percentages (PriceBandPct, MaxChargesSharePct) are written in percent points
// (e.g. "0.5" for 0.5%, "2" for 2%) as exact decimal strings.
type RetailLimits struct {
	// Schema is the file schema version; must equal RetailLimitsSchemaVersion.
	Schema int `json:"schema"`
	// Version names this limits revision (no whitespace); carried on every Approved.
	Version string `json:"version"`
	// AccountID identifies the broker or paper account governed by this file.
	AccountID string `json:"account_id"`

	// Order caps and price protection.
	MaxOrderQty             decimal.Decimal `json:"max_order_qty"`
	MaxOrderValueINR        decimal.Decimal `json:"max_order_value_inr"`
	MaxOpenOrders           int             `json:"max_open_orders"`
	MaxOrdersPerSecond      int             `json:"max_orders_per_second"`
	PriceBandPct            decimal.Decimal `json:"price_band_pct"`
	PriceBandMinINR         decimal.Decimal `json:"price_band_min_inr"`
	RejectUnprotectedMarket bool            `json:"reject_unprotected_market"`

	// Daily loss and behavioral brakes.
	MaxDailyLossINR            decimal.Decimal `json:"max_daily_loss_inr"`
	MaxDailyTrades             int             `json:"max_daily_trades"`
	LosingStreakLimit          int             `json:"losing_streak_limit"`
	LosingStreakCooloffMinutes int             `json:"losing_streak_cooloff_minutes"`
	// Optional post-loss pause after a single losing trade.
	PostLossPauseMinutes *int             `json:"post_loss_pause_minutes,omitempty"`
	PostLossMinINR       *decimal.Decimal `json:"post_loss_min_inr,omitempty"`

	// Explicit allowlists ("*" permitted in AllowedSymbols).
	AllowedSymbols  []string             `json:"allowed_symbols"`
	AllowedProducts []order.Product      `json:"allowed_products"`
	AllowedSegments []instrument.Segment `json:"allowed_segments"`

	// Option risk controls (evaluated via core/optrisk).
	AllowNakedShortOptions bool            `json:"allow_naked_short_options"`
	MaxOptionWorstCaseINR  decimal.Decimal `json:"max_option_worst_case_inr"`

	// Optional cap on estimated charges as a percentage of expected move or
	// order notional (e.g. "2" for 2%).
	MaxChargesSharePct *decimal.Decimal `json:"max_charges_share_pct,omitempty"`
}

// DefaultRetailLimits returns fixed, uncustomized starting defaults for
// geometer-markets init. These are static generic values (never computed from
// or tailored to a user's capital, per Compliance Rule 5) that the user reviews
// and confirms or edits on first run.
func DefaultRetailLimits() RetailLimits {
	return RetailLimits{
		Schema:                     RetailLimitsSchemaVersion,
		Version:                    "retail-default-1",
		AccountID:                  "default",
		MaxOrderQty:                decimal.FromInt(100),
		MaxOrderValueINR:           decimal.FromInt(50000),
		MaxOpenOrders:              10,
		MaxOrdersPerSecond:         8,
		PriceBandPct:               decimal.MustParse("0.5"),
		PriceBandMinINR:            decimal.FromInt(2),
		RejectUnprotectedMarket:    true,
		MaxDailyLossINR:            decimal.FromInt(5000),
		MaxDailyTrades:             20,
		LosingStreakLimit:          5,
		LosingStreakCooloffMinutes: 30,
		AllowedSymbols:             []string{"NSE:NIFTYBEES"},
		AllowedProducts:            []order.Product{order.ProductDelivery, order.ProductIntraday},
		AllowedSegments:            []instrument.Segment{instrument.SegmentNSEEQ, instrument.SegmentNSEFO},
		AllowNakedShortOptions:     false,
		MaxOptionWorstCaseINR:      decimal.FromInt(10000),
	}
}

// DecodeRetailLimits strictly decodes and validates a retail limits.json file.
// Unknown fields, trailing data, JSON nulls, JSON floats for decimal fields,
// missing mandatory fields, or out-of-range values all return an error wrapping
// ErrInvalidConfig (fail flat).
func DecodeRetailLimits(data []byte) (RetailLimits, error) {
	var r RetailLimits
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return RetailLimits{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if rest := bytes.TrimSpace(data[dec.InputOffset():]); len(rest) != 0 {
		return RetailLimits{}, fmt.Errorf("%w: trailing data after the retail limits object", ErrInvalidConfig)
	}
	if err := rejectNull(data, "retail_limits"); err != nil {
		return RetailLimits{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := requireFields(reflect.TypeOf(r), data, "retail_limits"); err != nil {
		return RetailLimits{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := r.Validate(); err != nil {
		return RetailLimits{}, err
	}
	return r, nil
}

// Validate checks every field of r; all failures are reported together.
func (r RetailLimits) Validate() error {
	var errs []error
	bad := func(name, want string) { errs = append(errs, fmt.Errorf("%s: must be %s", name, want)) }

	hundred := decimal.FromInt(100)

	if r.Schema != RetailLimitsSchemaVersion {
		errs = append(errs, fmt.Errorf("schema %d, want %d", r.Schema, RetailLimitsSchemaVersion))
	}
	if !plainName(r.Version) {
		bad("version", "non-empty without whitespace")
	}
	if !plainName(r.AccountID) {
		bad("account_id", "non-empty without whitespace")
	}
	if !r.MaxOrderQty.IsPositive() {
		bad("max_order_qty", "positive")
	}
	if !r.MaxOrderValueINR.IsPositive() {
		bad("max_order_value_inr", "positive")
	}
	if r.MaxOpenOrders < 1 {
		bad("max_open_orders", "at least 1")
	}
	if r.MaxOrdersPerSecond < 1 || r.MaxOrdersPerSecond > MaxRetailOrdersPerSecond {
		bad("max_orders_per_second", fmt.Sprintf("in [1, %d]", MaxRetailOrdersPerSecond))
	}
	if !r.PriceBandPct.IsPositive() || !r.PriceBandPct.LessThan(hundred) {
		bad("price_band_pct", "in (0, 100)")
	}
	if r.PriceBandMinINR.IsNegative() {
		bad("price_band_min_inr", "non-negative")
	}
	if !r.MaxDailyLossINR.IsPositive() {
		bad("max_daily_loss_inr", "positive")
	}
	if r.MaxDailyTrades < 1 {
		bad("max_daily_trades", "at least 1")
	}
	if r.LosingStreakLimit < 1 {
		bad("losing_streak_limit", "at least 1")
	}
	if r.LosingStreakCooloffMinutes < 1 {
		bad("losing_streak_cooloff_minutes", "at least 1")
	}
	if r.PostLossPauseMinutes != nil && *r.PostLossPauseMinutes < 1 {
		bad("post_loss_pause_minutes", "at least 1")
	}
	if r.PostLossMinINR != nil {
		if r.PostLossPauseMinutes == nil {
			bad("post_loss_min_inr", "set together with post_loss_pause_minutes")
		}
		if r.PostLossMinINR.IsNegative() {
			bad("post_loss_min_inr", "non-negative")
		}
	}
	if len(r.AllowedSymbols) == 0 {
		bad("allowed_symbols", "non-empty (use [\"*\"] to allow all symbols)")
	}
	for _, sym := range r.AllowedSymbols {
		if !plainName(sym) {
			bad("allowed_symbols", fmt.Sprintf("non-empty without whitespace, got %q", sym))
		}
	}
	if len(r.AllowedProducts) == 0 {
		bad("allowed_products", "non-empty")
	}
	for _, p := range r.AllowedProducts {
		if p == "" || !p.Valid() {
			bad("allowed_products", fmt.Sprintf("valid product (intraday, delivery, carry), got %q", p))
		}
	}
	if len(r.AllowedSegments) == 0 {
		bad("allowed_segments", "non-empty")
	}
	for _, seg := range r.AllowedSegments {
		if !seg.Valid() {
			bad("allowed_segments", fmt.Sprintf("valid segment (NSE_EQ, NSE_FO, BSE_EQ, BSE_FO), got %q", seg))
		}
	}
	if !r.MaxOptionWorstCaseINR.IsPositive() {
		bad("max_option_worst_case_inr", "positive")
	}
	if r.MaxChargesSharePct != nil {
		if !r.MaxChargesSharePct.IsPositive() || r.MaxChargesSharePct.GreaterThan(hundred) {
			bad("max_charges_share_pct", "in (0, 100]")
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalidConfig, errors.Join(errs...))
}

// Encode returns the canonical indented JSON representation of a validated
// RetailLimits.
func (r RetailLimits) Encode() ([]byte, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return json.MarshalIndent(r, "", "  ")
}

// ConfigHash returns a deterministic SHA-256 hash ("sha256:<hex>") over the
// canonical JSON encoding of r, suitable for Gate.WithProvenance and audit
// decision records.
func (r RetailLimits) ConfigHash() (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	// Compact canonical JSON (struct fields are always encoded in declaration
	// order with normalised decimal strings).
	raw, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

// ToLimits converts a validated RetailLimits into core/risk's Limits in INR.
// Retail-specific caps (quantity, value, price band, OPS rate, allowlists,
// daily loss in INR, daily trade cap, losing-streak cool-off, post-loss pause,
// option worst-case loss, and optional charges share) are wired directly;
// institutional-only allocation/leverage fields are set to non-blocking valid
// values so Gate.Check enforces every retail rule without spurious
// limit_not_configured refusals.
func (r RetailLimits) ToLimits() (Limits, error) {
	if err := r.Validate(); err != nil {
		return Limits{}, err
	}
	pctScale := decimal.MustParse("0.01")
	maxQty := r.MaxOrderQty
	maxVal := r.MaxOrderValueINR
	maxOpen := r.MaxOpenOrders
	maxDailyLoss := r.MaxDailyLossINR
	maxTrades := r.MaxDailyTrades
	maxOptLoss := r.MaxOptionWorstCaseINR
	one := decimal.FromInt(1)
	generous := decimal.FromInt(1000)

	l := DefaultLimits()
	l.Order.MaxQuantity = &maxQty
	l.Order.MaxNotional = &maxVal
	l.Order.MaxOpenOrders = &maxOpen
	l.Order.Rate = &RateLimit{
		MaxOrders: r.MaxOrdersPerSecond,
		Window:    Duration(time.Second),
	}
	l.Order.AllowedProducts = slices.Clone(r.AllowedProducts)
	l.Order.PriceBand = &PriceBandLimits{
		Pct:                     r.PriceBandPct.Mul(pctScale),
		MinAbs:                  r.PriceBandMinINR,
		RejectUnprotectedMarket: r.RejectUnprotectedMarket,
	}
	if r.MaxChargesSharePct != nil {
		share := r.MaxChargesSharePct.Mul(pctScale)
		l.Order.MaxChargesShare = &share
	}

	l.Instrument.AllowedSymbols = slices.Clone(r.AllowedSymbols)
	l.Instrument.AllowedSegments = slices.Clone(r.AllowedSegments)
	l.Instrument.MaxPositionShare = cloneDec(&generous)
	l.Instrument.MaxLiquidityShare = one

	l.Strategy.MaxGrossExposure = cloneDec(&generous)
	l.Strategy.MaxDailyLoss = one
	l.Strategy.MaxDrawdown = one
	l.Strategy.LosingStreak = LosingStreak{
		Losses:  r.LosingStreakLimit,
		Cooloff: Duration(time.Duration(r.LosingStreakCooloffMinutes) * time.Minute),
	}

	l.Account.MaxGrossLeverage = cloneDec(&generous)
	l.Account.MaxNetLeverage = cloneDec(&generous)
	l.Account.MaxMarginUse = one
	l.Account.MaxDailyLoss = one
	l.Account.MaxDailyLossAmount = &maxDailyLoss
	l.Account.MaxDailyTrades = &maxTrades
	l.Account.LosingStreakCooloff = &LosingStreakCooloff{
		Losses:  r.LosingStreakLimit,
		Cooloff: Duration(time.Duration(r.LosingStreakCooloffMinutes) * time.Minute),
	}
	if r.PostLossPauseMinutes != nil {
		pl := &PostLossPause{
			Pause: Duration(time.Duration(*r.PostLossPauseMinutes) * time.Minute),
		}
		if r.PostLossMinINR != nil {
			pl.MinLoss = *r.PostLossMinINR
		}
		l.Account.PostLossPause = pl
	}
	l.Account.OptionWorstCase = &OptionWorstCaseLimits{
		AllowNakedShortOptions: r.AllowNakedShortOptions,
		MaxWorstCaseLoss:       &maxOptLoss,
	}

	l.Venue.MaxCapitalShare = cloneDec(&one)

	if err := l.Validate(); err != nil {
		return Limits{}, err
	}
	return l, nil
}

// ToGateConfig converts RetailLimits into a validated core/risk Config (in INR)
// along with its deterministic configuration hash. The returned Config
// declares default venue/strategy scopes and the retail AccountID so Config.Gate
// can build a Gate immediately, and the config hash can be passed to
// Gate.WithProvenance.
func (r RetailLimits) ToGateConfig() (Config, string, error) {
	l, err := r.ToLimits()
	if err != nil {
		return Config{}, "", err
	}
	hash, err := r.ConfigHash()
	if err != nil {
		return Config{}, "", err
	}
	emptyObj := json.RawMessage(`{}`)
	cfg := Config{
		Schema:         SchemaVersion,
		Version:        r.Version,
		ReportingAsset: RetailReportingAsset,
		Defaults:       l,
		Venues:         map[string]json.RawMessage{"default": emptyObj},
		Accounts:       map[string]json.RawMessage{r.AccountID: emptyObj},
		Strategies:     map[string]json.RawMessage{"default": emptyObj},
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, "", err
	}
	return cfg, hash, nil
}
