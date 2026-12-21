// From dedun/core/sim/inject.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
)

// ShockKind names a venue event that a stress replay imposes on the
// simulated exchange.
type ShockKind string

// Shock kinds.
const (
	// ShockDeleverage is auto-deleveraging (ADL): the venue closes part of
	// the positions on the profitable side to cover a bankrupt counterparty.
	// At the shock's time, every perpetual or future position the shock
	// covers that shows an unrealised profit at the mark is reduced by
	// Fraction of its size, rounded down to the instrument's quantity step,
	// at the mark, the way Exchange.Deleverage closes a position: an
	// order.ADLFill with no fee, recorded in Deleveraged. A position at a
	// loss or flat at the mark is left alone: ADL ranks the profitable side
	// first, and the simulator takes the account to be at the front of the
	// queue.
	ShockDeleverage ShockKind = "adl"
	// ShockHalt is a trading halt over [At, Until): every order submitted in
	// it is refused with ReasonVenueHalted and resting orders do not match.
	// Cancels are still accepted, and funding, margin and liquidation go on
	// as on a venue whose matching engine has stopped but whose risk engine
	// has not.
	ShockHalt ShockKind = "halt"
)

// ReasonVenueHalted is the refusal of an order submitted during a ShockHalt.
const ReasonVenueHalted Reason = "venue_halted"

// Shock is one venue event imposed on the exchange at a set time. It is
// stress-test machinery only: no shock is ever configured for a validation
// run, and a run with shocks is reported as a stress run.
//
// A shock takes effect at the first market event at or after At, so its
// effective time has the granularity of the replay (one bar for bar data),
// and the marks it uses are the ones that event leaves.
type Shock struct {
	Kind ShockKind
	At   time.Time
	// Until ends a halt; it must be after At. Unused by other kinds.
	Until time.Time
	// Fraction is the share of each covered position an ADL closes, in
	// (0, 1]. Unused by other kinds.
	Fraction decimal.Decimal
	// Instruments limits an ADL to these instruments; empty means every
	// perpetual and future. Unused by other kinds.
	Instruments []instrument.ID
}

// shockState is the exchange's schedule of shocks and the halt refusals;
// the deleveragings are in Exchange.Deleveraged with any other.
type shockState struct {
	// pending are the ADL shocks not yet applied, by time then index.
	pending []Shock
	halts   []Shock
	refused int
}

// validateShocks checks the shocks and returns them in the order they apply.
func validateShocks(shocks []Shock) (*shockState, error) {
	if len(shocks) == 0 {
		return nil, nil
	}
	st := &shockState{}
	for i, s := range shocks {
		if s.At.IsZero() {
			return nil, fmt.Errorf("%w: shock %d has no time", ErrInvalidConfig, i)
		}
		switch s.Kind {
		case ShockDeleverage:
			if !s.Fraction.IsPositive() || s.Fraction.GreaterThan(decimal.FromInt(1)) {
				return nil, fmt.Errorf("%w: ADL shock %d: fraction %s must be in (0, 1]", ErrInvalidConfig, i, s.Fraction)
			}
			s.Instruments = slices.Clone(s.Instruments)
			slices.Sort(s.Instruments)
			st.pending = append(st.pending, s)
		case ShockHalt:
			if !s.Until.After(s.At) {
				return nil, fmt.Errorf("%w: halt %d must end after it starts", ErrInvalidConfig, i)
			}
			st.halts = append(st.halts, s)
		default:
			return nil, fmt.Errorf("%w: shock %d has unknown kind %q", ErrInvalidConfig, i, s.Kind)
		}
	}
	sort.SliceStable(st.pending, func(i, j int) bool { return st.pending[i].At.Before(st.pending[j].At) })
	return st, nil
}

// HaltRefusals is the number of orders refused because of a halt.
func (x *Exchange) HaltRefusals() int {
	if x.shocks == nil {
		return 0
	}
	return x.shocks.refused
}

// haltedAt reports whether a halt covers t.
func (x *Exchange) haltedAt(t time.Time) bool {
	if x.shocks == nil {
		return false
	}
	for _, h := range x.shocks.halts {
		if !t.Before(h.At) && t.Before(h.Until) {
			return true
		}
	}
	return false
}

// refuseHalted counts a refusal made because of a halt.
func (x *Exchange) refuseHalted() {
	if x.shocks != nil {
		x.shocks.refused++
	}
}

// applyShocks applies the ADL shocks that have fallen due by the exchange's
// clock. It runs as a step of OnMarket, after the event has updated the
// marks.
func (x *Exchange) applyShocks(marketdata.Event) ([]order.Event, error) {
	if x.shocks == nil {
		return nil, nil
	}
	var events []order.Event
	for len(x.shocks.pending) > 0 && !x.shocks.pending[0].At.After(x.now) {
		s := x.shocks.pending[0]
		x.shocks.pending = x.shocks.pending[1:]
		more, err := x.deleverage(s)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}

// matchUnlessHalted matches working orders except during a halt.
func (x *Exchange) matchUnlessHalted(e marketdata.Event) ([]order.Event, error) {
	if x.haltedAt(x.now) {
		return nil, nil
	}
	return x.matchWorking(e)
}

// deleverage applies one ADL shock: it closes Fraction of every covered
// position in profit at its mark, at the mark, through autoDeleverage, the
// path Exchange.Deleverage takes.
func (x *Exchange) deleverage(s Shock) ([]order.Event, error) {
	var events []order.Event
	for _, id := range x.sortedPositions() {
		spec := x.specs[id]
		if spec.Kind != instrument.Perpetual && spec.Kind != instrument.Future {
			continue
		}
		if len(s.Instruments) > 0 {
			if _, found := slices.BinarySearch(s.Instruments, id); !found {
				continue
			}
		}
		h := x.positions[id]
		mark, ok := x.market.price(id)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoPrice, id)
		}
		if h.unrealised(spec, mark).Sign() <= 0 {
			continue
		}
		size, err := h.size.Abs().Mul(s.Fraction).RoundToStep(spec.QuantityStep, decimal.ToZero)
		if err != nil {
			return nil, err
		}
		if !size.IsPositive() {
			continue
		}
		more, err := x.autoDeleverage(id, size, mark)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	return events, nil
}
