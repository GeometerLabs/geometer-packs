// From dedun/core/costs/delivery.go, 5 Dec 2026; changes: module path renamed.

package costs

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// DeliveryBasis is what a delivery fee rate is applied to.
type DeliveryBasis string

// Delivery fee bases.
const (
	// DeliveryOnNotional charges rate × the notional of the position at the
	// delivery price, in the settle asset: for futures.
	DeliveryOnNotional DeliveryBasis = "notional"
	// DeliveryOnUnderlying charges rate × the underlying notional the options
	// control at the delivery price, in the settle asset, never more than
	// ValueCap × what the position is worth at delivery: for options.
	DeliveryOnUnderlying DeliveryBasis = "underlying_notional"
)

// DeliveryTerms are the fees a venue charges when a dated instrument is
// delivered at expiry (a future closed at its delivery price) or settled (an
// option exercised, or expiring in the money). They are separate from trading
// fees: nothing is traded, so there is no maker or taker, and the fee is
// charged on every position that is still open at expiry, long or short.
type DeliveryTerms struct {
	// Rate is a fraction of the basis.
	Rate  decimal.Decimal `json:"rate"`
	Basis DeliveryBasis   `json:"basis"`
	// ValueCap caps an option's fee at this fraction of the value the
	// position settles for (its payoff at the delivery price), the way
	// trading fees are capped at a fraction of the premium. Only the options
	// basis carries one.
	ValueCap *decimal.Decimal `json:"value_cap,omitempty"`
}

// Validate checks the basis, that the rate is a fraction below 1% in size (a
// percentage typed as a whole number would fail) and not negative, and that
// the value cap is in (0, 1] and belongs to the options basis.
func (t DeliveryTerms) Validate() error {
	switch t.Basis {
	case DeliveryOnNotional:
		if t.ValueCap != nil {
			return fmt.Errorf("%w: a value cap only applies to the %s basis", ErrInvalidTerms, DeliveryOnUnderlying)
		}
	case DeliveryOnUnderlying:
		if t.ValueCap != nil && (!t.ValueCap.IsPositive() || t.ValueCap.GreaterThan(decimal.FromInt(1))) {
			return fmt.Errorf("%w: delivery value cap %s must be in (0, 1]", ErrInvalidTerms, *t.ValueCap)
		}
	default:
		return fmt.Errorf("%w: unknown delivery fee basis %q", ErrInvalidTerms, t.Basis)
	}
	if t.Rate.IsNegative() || t.Rate.GreaterThanOrEqual(maxRate) {
		return fmt.Errorf("%w: delivery fee rate %s is not a fraction in [0, 0.01)", ErrInvalidTerms, t.Rate)
	}
	return nil
}

// DeliveryFee returns the fee for delivering a position of size (signed, the
// sign is ignored: both sides pay) at deliveryPrice, negative for a cost like
// every cost in this package, rounded once with r.
//
//   - A future pays rate × its notional at the delivery price (the contract
//     arithmetic of Spec.Notional, inverse contracts included).
//   - An option pays rate × its underlying notional (Spec.UnderlyingNotional),
//     but never more than ValueCap × its payoff at the delivery price
//     (Spec.Payoff). One that expires out of the money is worth nothing, is
//     not delivered, and pays nothing, which the cap also gives: a fraction
//     of zero.
//
// The basis must suit the instrument: a future on the notional basis, an
// option on the underlying basis.
func DeliveryFee(spec instrument.Spec, terms DeliveryTerms, size, deliveryPrice decimal.Decimal, r decimal.Rounding) (money.Amount, error) {
	if err := terms.Validate(); err != nil {
		return money.Amount{}, err
	}
	size = size.Abs()
	if size.IsZero() {
		return money.Amount{}, fmt.Errorf("costs: delivery of a zero position of %s", spec.ID)
	}
	exact := decimal.Rounding{Places: decimal.MaxDigits, Mode: decimal.ToNearestEven}
	var fee money.Amount
	switch spec.Kind {
	case instrument.Future:
		if terms.Basis != DeliveryOnNotional {
			return money.Amount{}, fmt.Errorf("%w: future %s needs the %s basis, got %s", ErrInvalidTerms, spec.ID, DeliveryOnNotional, terms.Basis)
		}
		notional, err := spec.Notional(size, deliveryPrice, exact)
		if err != nil {
			return money.Amount{}, err
		}
		fee = notional.Mul(terms.Rate)
	case instrument.Option:
		if terms.Basis != DeliveryOnUnderlying {
			return money.Amount{}, fmt.Errorf("%w: option %s needs the %s basis, got %s", ErrInvalidTerms, spec.ID, DeliveryOnUnderlying, terms.Basis)
		}
		payoff, err := spec.Payoff(size, deliveryPrice, exact)
		if err != nil {
			return money.Amount{}, err
		}
		if !payoff.Value.IsPositive() {
			return money.Zero(spec.Settle), nil
		}
		underlying, err := spec.UnderlyingNotional(size, deliveryPrice, exact)
		if err != nil {
			return money.Amount{}, err
		}
		fee = underlying.Mul(terms.Rate)
		if terms.ValueCap != nil {
			if limit := payoff.Mul(*terms.ValueCap); limit.Value.LessThan(fee.Value) {
				fee = limit
			}
		}
	default:
		return money.Amount{}, fmt.Errorf("%w: %s %s has no delivery", ErrInvalidTerms, spec.Kind, spec.ID)
	}
	return fee.Neg().Round(r), nil
}
