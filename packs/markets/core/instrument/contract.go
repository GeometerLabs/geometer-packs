// From dedun/core/instrument/contract.go, 5 Dec 2026; changes: module path renamed.

package instrument

import (
	"errors"
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
)

// ErrNotApplicable is returned when a calculation does not apply to the
// instrument's kind, such as an option payoff for a perpetual.
var ErrNotApplicable = errors.New("instrument: calculation does not apply")

// ErrPriceNotPositive is returned when a calculation needs a positive price.
var ErrPriceNotPositive = errors.New("instrument: price must be positive")

// Every function below takes signed quantities (positive long, negative
// short), returns an amount with the same sign convention, and rounds once,
// at the end, with the caller's rounding.

// Notional returns the settle-asset value of qty at price for spot,
// perpetuals and futures: qty × multiplier × price for linear instruments,
// qty × multiplier ÷ price for inverse ones. Funding and fees on notional are
// charged on this value.
func (s Spec) Notional(qty, price decimal.Decimal, r decimal.Rounding) (money.Amount, error) {
	if s.Kind == Option {
		return money.Amount{}, fmt.Errorf("%w: use Premium or UnderlyingNotional for option %s", ErrNotApplicable, s.ID)
	}
	if err := checkInputs(r, price); err != nil {
		return money.Amount{}, err
	}
	multiplier, _ := s.Multiplier()
	exposure := qty.Mul(multiplier)
	if s.ContractType == Inverse {
		value, err := exposure.Quo(price, r.Places, r.Mode)
		return money.New(s.Settle, value), err
	}
	return money.New(s.Settle, r.Apply(exposure.Mul(price))), nil
}

// PnL returns the settle-asset profit of holding qty from entry to exit.
// Linear instruments and options earn qty × multiplier × (exit − entry);
// inverse perpetuals and futures earn qty × multiplier × (1/entry − 1/exit),
// computed exactly and rounded once.
func (s Spec) PnL(qty, entry, exit decimal.Decimal, r decimal.Rounding) (money.Amount, error) {
	if err := checkInputs(r, entry, exit); err != nil {
		return money.Amount{}, err
	}
	multiplier, _ := s.Multiplier()
	exposure := qty.Mul(multiplier)
	move := exit.Sub(entry)
	if s.ContractType == Inverse && s.Kind != Option {
		value, err := exposure.Mul(move).Quo(entry.Mul(exit), r.Places, r.Mode)
		return money.New(s.Settle, value), err
	}
	return money.New(s.Settle, r.Apply(exposure.Mul(move))), nil
}

// Premium returns the quote-asset value of qty options at a premium price:
// qty × multiplier × price. The premium asset is the base asset for inverse
// options and the strike asset for linear ones.
func (s Spec) Premium(qty, price decimal.Decimal, r decimal.Rounding) (money.Amount, error) {
	if s.Kind != Option {
		return money.Amount{}, fmt.Errorf("%w: %s is not an option", ErrNotApplicable, s.ID)
	}
	if err := r.Validate(); err != nil {
		return money.Amount{}, err
	}
	if price.IsNegative() {
		return money.Amount{}, fmt.Errorf("%w: premium %s", ErrPriceNotPositive, price)
	}
	multiplier, _ := s.Multiplier()
	return money.New(s.Quote, r.Apply(qty.Mul(multiplier).Mul(price))), nil
}

// UnderlyingNotional returns the settle-asset value of the underlying that
// qty options control when the underlying trades at underlyingPrice:
// qty × multiplier × price for linear options, qty × multiplier for inverse
// ones, whose base asset is already the settle asset. Venues charge option
// fees on this value.
func (s Spec) UnderlyingNotional(qty, underlyingPrice decimal.Decimal, r decimal.Rounding) (money.Amount, error) {
	if s.Kind != Option {
		return money.Amount{}, fmt.Errorf("%w: %s is not an option", ErrNotApplicable, s.ID)
	}
	if err := checkInputs(r, underlyingPrice); err != nil {
		return money.Amount{}, err
	}
	multiplier, _ := s.Multiplier()
	exposure := qty.Mul(multiplier)
	if s.ContractType == Inverse {
		return money.New(s.Settle, r.Apply(exposure)), nil
	}
	return money.New(s.Settle, r.Apply(exposure.Mul(underlyingPrice))), nil
}

// Payoff returns the settle-asset value at expiry of qty options when the
// underlying settles at settlementPrice: qty × multiplier × intrinsic value
// for linear options and qty × multiplier × intrinsic ÷ settlementPrice for
// inverse ones, where intrinsic is max(S − K, 0) for calls and max(K − S, 0)
// for puts.
func (s Spec) Payoff(qty, settlementPrice decimal.Decimal, r decimal.Rounding) (money.Amount, error) {
	if s.Kind != Option {
		return money.Amount{}, fmt.Errorf("%w: %s is not an option", ErrNotApplicable, s.ID)
	}
	if err := checkInputs(r, settlementPrice); err != nil {
		return money.Amount{}, err
	}
	intrinsic := settlementPrice.Sub(s.Strike)
	if s.Right == Put {
		intrinsic = intrinsic.Neg()
	}
	if intrinsic.IsNegative() {
		intrinsic = decimal.Zero
	}
	multiplier, _ := s.Multiplier()
	value := qty.Mul(multiplier).Mul(intrinsic)
	if s.ContractType == Inverse {
		quotient, err := value.Quo(settlementPrice, r.Places, r.Mode)
		return money.New(s.Settle, quotient), err
	}
	return money.New(s.Settle, r.Apply(value)), nil
}

func checkInputs(r decimal.Rounding, prices ...decimal.Decimal) error {
	if err := r.Validate(); err != nil {
		return err
	}
	for _, price := range prices {
		if !price.IsPositive() {
			return fmt.Errorf("%w: got %s", ErrPriceNotPositive, price)
		}
	}
	return nil
}
