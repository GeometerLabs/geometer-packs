// From dedun/core/instrument/ticks.go, 5 Dec 2026; changes: module path renamed.

package instrument

import "github.com/GeometerLabs/markets/core/decimal"

// TickRule gives the price increment, which may widen as the price rises.
// Some option venues tick at 0.0001 below 0.005 and at 0.0005 above it.
type TickRule struct {
	// Size is the increment for prices at or below the first step.
	Size  decimal.Decimal `json:"size"`
	Steps []TickStep      `json:"steps,omitempty"`
}

// TickStep widens the increment for prices strictly above Above. Every Above
// is a multiple of the increments on both sides of it, so a price at the
// boundary is valid under either reading of "above".
type TickStep struct {
	Above decimal.Decimal `json:"above"`
	Size  decimal.Decimal `json:"size"`
}

// Validate checks that the increments are positive and widen in order, that
// each wider increment is a multiple of the narrower one, and that every
// boundary sits on both neighbouring grids. Those conditions guarantee that
// rounding to the increment at a price always lands on a valid price.
func (r TickRule) Validate() error {
	if !r.Size.IsPositive() {
		return invalid("tick size %s must be positive", r.Size)
	}
	previous, previousAbove := r.Size, decimal.Zero
	for i, step := range r.Steps {
		if !step.Above.GreaterThan(previousAbove) {
			return invalid("tick step %d boundary %s must be above %s", i, step.Above, previousAbove)
		}
		if !step.Size.GreaterThan(previous) || !step.Size.IsMultipleOf(previous) {
			return invalid("tick step %d size %s must be a wider multiple of %s", i, step.Size, previous)
		}
		if !step.Above.IsMultipleOf(previous) || !step.Above.IsMultipleOf(step.Size) {
			return invalid("tick step %d boundary %s must be a multiple of %s and %s", i, step.Above, previous, step.Size)
		}
		previous, previousAbove = step.Size, step.Above
	}
	return nil
}

// SizeAt returns the increment that applies at price.
func (r TickRule) SizeAt(price decimal.Decimal) decimal.Decimal {
	size := r.Size
	for _, step := range r.Steps {
		if !price.GreaterThan(step.Above) {
			break
		}
		size = step.Size
	}
	return size
}

// IsValid reports whether price lies on the grid that applies at it.
func (r TickRule) IsValid(price decimal.Decimal) bool {
	return price.IsMultipleOf(r.SizeAt(price))
}

// Round snaps price to a valid tick with mode: ToNegativeInf for the best
// valid bid at or below a limit, ToPositiveInf for the best valid ask at or
// above it. The rule must have passed Validate.
func (r TickRule) Round(price decimal.Decimal, mode decimal.RoundingMode) (decimal.Decimal, error) {
	return price.RoundToStep(r.SizeAt(price), mode)
}
