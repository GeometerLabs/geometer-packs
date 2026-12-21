// From dedun/core/sim/margin.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

// MarginParams are the margin terms of one instrument. Reference data does
// not hold margin rules yet, so they are configuration.
//
// Rates are fractions of notional: linear and inverse notional at the mark
// price for perpetuals and futures, and the underlying notional for short
// options (long options need no margin beyond their premium). Real venues
// tier these rates by position size; here they are flat, which understates
// the requirement for very large positions.
type MarginParams struct {
	// Initial is the fraction of notional that must be free to open or
	// increase a position (1 ÷ maximum leverage).
	Initial decimal.Decimal `json:"initial"`
	// Maintenance is the fraction of notional the pool's equity must stay
	// above; below it the pool is liquidated.
	Maintenance decimal.Decimal `json:"maintenance"`
	// LiquidationFee is charged on the notional of a liquidated position, in
	// the settle asset.
	LiquidationFee decimal.Decimal `json:"liquidation_fee"`
}

// Validate checks 0 < Maintenance < Initial < 1 and 0 <= LiquidationFee < 0.1.
func (p MarginParams) Validate() error {
	one := decimal.FromInt(1)
	switch {
	case !p.Maintenance.IsPositive() || !p.Initial.GreaterThan(p.Maintenance) || !p.Initial.LessThan(one):
		return fmt.Errorf("%w: margin needs 0 < maintenance %s < initial %s < 1", ErrInvalidConfig, p.Maintenance, p.Initial)
	case p.LiquidationFee.IsNegative() || !p.LiquidationFee.LessThan(decimal.MustParse("0.1")):
		return fmt.Errorf("%w: liquidation fee %s must be in [0, 0.1)", ErrInvalidConfig, p.LiquidationFee)
	}
	return nil
}

// MarginSource answers margin terms per instrument.
type MarginSource interface {
	Params(spec instrument.Spec) (MarginParams, error)
}

// MarginTable is a MarginSource with a default, per-kind terms and
// per-instrument overrides, most specific first.
type MarginTable struct {
	Default      MarginParams
	ByKind       map[instrument.Kind]MarginParams
	ByInstrument map[instrument.ID]MarginParams
}

// Params implements MarginSource.
func (t MarginTable) Params(spec instrument.Spec) (MarginParams, error) {
	p := t.Default
	if k, ok := t.ByKind[spec.Kind]; ok {
		p = k
	}
	if i, ok := t.ByInstrument[spec.ID]; ok {
		p = i
	}
	if err := p.Validate(); err != nil {
		return MarginParams{}, fmt.Errorf("%s: %w", spec.ID, err)
	}
	return p, nil
}

// AssumedMargin returns ASSUMED margin terms for a venue. They are not
// sourced from the venue's margin schedules, which are tiered and change;
// they are deliberately conservative (maintenance above the venue's lowest
// tier, so backtests liquidate earlier than the venue would) and must be
// replaced by sourced terms before results are relied on.
//
//   - binance: initial 10% (10x), maintenance 1% (the lowest BTC tier is
//     0.4%), liquidation fee 1.25%, which is the liquidationFee in the
//     USDⓈ-M exchangeInfo.
//   - deribit: initial 5%, maintenance 1%, liquidation fee 1% (the fee the
//     task brief gives for Deribit; not read from a venue source). Options
//     are margined on short positions only, at 15% initial and 7.5%
//     maintenance of the underlying notional, a flat stand-in for Deribit's
//     standard-margin option formula.
//   - any other venue: initial 20%, maintenance 5%, liquidation fee 1.25%.
func AssumedMargin(venue string) MarginTable {
	switch venue {
	case "binance":
		return MarginTable{Default: MarginParams{
			Initial: decimal.MustParse("0.10"), Maintenance: decimal.MustParse("0.01"), LiquidationFee: decimal.MustParse("0.0125")}}
	case "deribit":
		return MarginTable{
			Default: MarginParams{Initial: decimal.MustParse("0.05"), Maintenance: decimal.MustParse("0.01"), LiquidationFee: decimal.MustParse("0.01")},
			ByKind: map[instrument.Kind]MarginParams{instrument.Option: {
				Initial: decimal.MustParse("0.15"), Maintenance: decimal.MustParse("0.075"), LiquidationFee: decimal.MustParse("0.01")}},
		}
	}
	return MarginTable{Default: MarginParams{
		Initial: decimal.MustParse("0.20"), Maintenance: decimal.MustParse("0.05"), LiquidationFee: decimal.MustParse("0.0125")}}
}
