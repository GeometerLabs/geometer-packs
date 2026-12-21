// From dedun/core/costs/fees.go, 5 Dec 2026; changes: module path renamed.

// Package costs computes what trading costs: venue fees on fills and funding
// on perpetual positions. The rates come from reference data; this package
// holds the arithmetic.
//
// Invariants:
//   - Costs are signed from the account's point of view: a fee is negative
//     (money out) and a rebate positive; funding received is positive.
//   - Every result is in the asset the venue charges or pays it in, and is
//     rounded once with the caller's rounding, normally the venue's ledger
//     precision for that asset.
package costs

import (
	"errors"
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// ErrInvalidTerms is wrapped by every fee or funding terms validation
// failure.
var ErrInvalidTerms = errors.New("costs: invalid terms")

// FeeBasis is what a fee rate is applied to.
type FeeBasis string

// Fee bases.
const (
	// OnNotional charges rate × the fill's notional, in the settle asset.
	OnNotional FeeBasis = "notional"
	// OnReceived charges rate × the asset the fill delivers: the base asset
	// on a spot buy, the quote asset on a spot sell.
	OnReceived FeeBasis = "received"
	// OnUnderlying charges rate × the underlying notional the options
	// control, in the settle asset, capped at PremiumCap × the premium.
	OnUnderlying FeeBasis = "underlying_notional"
)

// maxRate bounds fee rates to catch data entered as percentages.
var maxRate = decimal.MustParse("0.01")

// FeeTerms are one tier's fee rates for a set of instruments.
type FeeTerms struct {
	// Maker and Taker are fractions of the basis; a negative rate is a
	// rebate.
	Maker decimal.Decimal `json:"maker"`
	Taker decimal.Decimal `json:"taker"`
	Basis FeeBasis        `json:"basis"`
	// PremiumCap caps an option fee at this fraction of the premium.
	PremiumCap *decimal.Decimal `json:"premium_cap,omitempty"`
}

// Validate checks the basis, that rates are fractions below 1% in size
// (a percentage typed as a whole number would fail), and that only option
// fees carry a premium cap.
func (t FeeTerms) Validate() error {
	switch t.Basis {
	case OnNotional, OnReceived:
		if t.PremiumCap != nil {
			return fmt.Errorf("%w: a premium cap only applies to the %s basis", ErrInvalidTerms, OnUnderlying)
		}
	case OnUnderlying:
		if t.PremiumCap == nil || !t.PremiumCap.IsPositive() || t.PremiumCap.GreaterThan(decimal.FromInt(1)) {
			return fmt.Errorf("%w: the %s basis needs a premium cap in (0, 1]", ErrInvalidTerms, OnUnderlying)
		}
	default:
		return fmt.Errorf("%w: unknown fee basis %q", ErrInvalidTerms, t.Basis)
	}
	for name, rate := range map[string]decimal.Decimal{"maker": t.Maker, "taker": t.Taker} {
		if rate.Abs().GreaterThanOrEqual(maxRate) {
			return fmt.Errorf("%w: %s rate %s is not a fraction below 0.01", ErrInvalidTerms, name, rate)
		}
	}
	return nil
}

// Fill describes the trade a fee is charged on.
type Fill struct {
	Side      order.Side
	Liquidity order.Liquidity
	// Size is unsigned, in the instrument's quantity unit.
	Size  decimal.Decimal
	Price decimal.Decimal
	// UnderlyingPrice is the index price at the fill, needed for option
	// fees on the underlying notional.
	UnderlyingPrice decimal.Decimal
}

// TradeFee returns the fee for one fill, negative for a cost and positive
// for a rebate.
func TradeFee(spec instrument.Spec, terms FeeTerms, fill Fill, r decimal.Rounding) (money.Amount, error) {
	if err := terms.Validate(); err != nil {
		return money.Amount{}, err
	}
	if !fill.Size.IsPositive() {
		return money.Amount{}, fmt.Errorf("costs: fill size %s must be positive", fill.Size)
	}
	if fill.Side != order.Buy && fill.Side != order.Sell {
		return money.Amount{}, fmt.Errorf("costs: unknown side %q", fill.Side)
	}
	var rate decimal.Decimal
	switch fill.Liquidity {
	case order.Maker:
		rate = terms.Maker
	case order.Taker:
		rate = terms.Taker
	default:
		return money.Amount{}, fmt.Errorf("costs: unknown liquidity %q", fill.Liquidity)
	}
	// The basis is computed exactly and rounded only once, with the fee.
	exact := decimal.Rounding{Places: decimal.MaxDigits, Mode: decimal.ToNearestEven}
	var basis money.Amount
	var err error
	switch terms.Basis {
	case OnNotional:
		if spec.Kind == instrument.Option {
			return money.Amount{}, fmt.Errorf("%w: option %s needs the %s basis", ErrInvalidTerms, spec.ID, OnUnderlying)
		}
		basis, err = spec.Notional(fill.Size, fill.Price, exact)
	case OnReceived:
		if spec.Kind != instrument.Spot {
			return money.Amount{}, fmt.Errorf("%w: the %s basis is for spot, not %s", ErrInvalidTerms, OnReceived, spec.ID)
		}
		if fill.Side == order.Buy {
			multiplier, _ := spec.Multiplier()
			basis = money.New(spec.Base, fill.Size.Mul(multiplier))
		} else {
			basis, err = spec.Notional(fill.Size, fill.Price, exact)
		}
	case OnUnderlying:
		if spec.Kind != instrument.Option {
			return money.Amount{}, fmt.Errorf("%w: the %s basis is for options, not %s", ErrInvalidTerms, OnUnderlying, spec.ID)
		}
		basis, err = spec.UnderlyingNotional(fill.Size, fill.UnderlyingPrice, exact)
	}
	if err != nil {
		return money.Amount{}, err
	}
	fee := basis.Mul(rate)
	if terms.Basis == OnUnderlying && rate.IsPositive() {
		premium, err := spec.Premium(fill.Size, fill.Price, exact)
		if err != nil {
			return money.Amount{}, err
		}
		if limit := premium.Mul(*terms.PremiumCap); limit.Value.LessThan(fee.Value) {
			fee = limit
		}
	}
	return fee.Neg().Round(r), nil
}
