// From dedun/core/instrument/checks.go, 5 Dec 2026; changes: module path renamed.

package instrument

import (
	"errors"
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Order checks. Each failure wraps one of these sentinels, so callers can map
// it to a typed refusal reason.
var (
	ErrOffTick              = errors.New("instrument: price is not on the tick grid")
	ErrQuantityNotPositive  = errors.New("instrument: quantity must be positive")
	ErrOffLotStep           = errors.New("instrument: quantity is not a multiple of the lot step")
	ErrBelowMinimumQuantity = errors.New("instrument: quantity is below the minimum")
	ErrAboveMaximumQuantity = errors.New("instrument: quantity is above the maximum")
	ErrBelowMinimumNotional = errors.New("instrument: order value is below the minimum notional")
)

// CheckPrice reports whether a limit price is positive and on the tick grid.
func (s Spec) CheckPrice(price decimal.Decimal) error {
	if !price.IsPositive() {
		return fmt.Errorf("%s: %w: got %s", s.ID, ErrPriceNotPositive, price)
	}
	if !s.PriceTicks.IsValid(price) {
		return fmt.Errorf("%s: %w: %s with tick %s", s.ID, ErrOffTick, price, s.PriceTicks.SizeAt(price))
	}
	return nil
}

// CheckQuantity reports whether an unsigned order size is positive, a
// multiple of the lot step and within the venue's limits.
func (s Spec) CheckQuantity(size decimal.Decimal) error {
	switch {
	case !size.IsPositive():
		return fmt.Errorf("%s: %w: got %s", s.ID, ErrQuantityNotPositive, size)
	case !size.IsMultipleOf(s.QuantityStep):
		return fmt.Errorf("%s: %w: %s with step %s", s.ID, ErrOffLotStep, size, s.QuantityStep)
	case size.LessThan(s.MinQuantity):
		return fmt.Errorf("%s: %w: %s below %s", s.ID, ErrBelowMinimumQuantity, size, s.MinQuantity)
	case s.MaxQuantity != nil && size.GreaterThan(*s.MaxQuantity):
		return fmt.Errorf("%s: %w: %s above %s", s.ID, ErrAboveMaximumQuantity, size, *s.MaxQuantity)
	}
	return nil
}

// CheckOrder runs CheckPrice and CheckQuantity, then the minimum notional in
// the quote asset: size × multiplier × price for linear instruments and
// options, face value size × multiplier for inverse perpetuals and futures.
func (s Spec) CheckOrder(price, size decimal.Decimal) error {
	if err := s.CheckPrice(price); err != nil {
		return err
	}
	if err := s.CheckQuantity(size); err != nil {
		return err
	}
	if s.MinNotional == nil {
		return nil
	}
	multiplier, _ := s.Multiplier()
	value := size.Mul(multiplier)
	if s.ContractType == Linear || s.Kind == Option {
		value = value.Mul(price)
	}
	if value.LessThan(*s.MinNotional) {
		return fmt.Errorf("%s: %w: %s below %s %s", s.ID, ErrBelowMinimumNotional, value, *s.MinNotional, s.Quote)
	}
	return nil
}

// CheckOrderReducing is CheckOrder for an order that may only shrink a
// position: price and quantity rules still apply, but not the minimum
// notional, which venues waive for reduce-only orders so a residual
// position below the minimum can always be closed.
func (s Spec) CheckOrderReducing(price, size decimal.Decimal) error {
	if err := s.CheckPrice(price); err != nil {
		return err
	}
	return s.CheckQuantity(size)
}
