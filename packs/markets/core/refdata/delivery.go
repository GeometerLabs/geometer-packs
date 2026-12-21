// From dedun/core/refdata/delivery.go, 5 Dec 2026; changes: module path renamed.

package refdata

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/instrument"
)

// DeliverySchedule is one account tier's delivery fees for a set of dated
// instruments: what a venue charges when a future is delivered or an option
// is settled at expiry. It selects instruments the way a FeeSchedule does and
// is dated and sourced the same way; it is kept apart from trading fees
// because nothing is traded at delivery, so there is no maker or taker, and
// because the basis and the cap differ (a cap on the settled value, not on a
// premium).
type DeliverySchedule struct {
	ID string `json:"id"`
	// Tier is the venue account tier the schedule prices, such as "standard".
	Tier    string                        `json:"tier"`
	Applies Selector                      `json:"applies"`
	Terms   Timeline[costs.DeliveryTerms] `json:"terms"`
}

func (v *Venue) validateDeliveryFees(sources, segments map[string]bool) error {
	ids := map[string]bool{}
	for _, schedule := range v.DeliveryFees {
		if schedule.ID == "" || ids[schedule.ID] {
			return fmt.Errorf("%w: delivery fee schedule %q is unnamed or listed twice", ErrInvalid, schedule.ID)
		}
		ids[schedule.ID] = true
		if schedule.Tier == "" {
			return fmt.Errorf("%w: delivery fee schedule %q needs a tier", ErrInvalid, schedule.ID)
		}
		if err := schedule.Applies.validate(segments); err != nil {
			return fmt.Errorf("delivery fee schedule %q: %w", schedule.ID, err)
		}
		// Only dated instruments are delivered. A selector by kind may not
		// name any other, so a perpetual or a spot pair can never be charged a
		// delivery fee by a typo.
		for _, kind := range schedule.Applies.Kinds {
			if !kind.Expires() {
				return fmt.Errorf("%w: delivery fee schedule %q names kind %q, which is never delivered", ErrInvalid, schedule.ID, kind)
			}
		}
		for _, id := range schedule.Applies.Instruments {
			if timeline, ok := v.Instruments[id]; ok && len(timeline) > 0 && !timeline[0].Value.Kind.Expires() {
				return fmt.Errorf("%w: delivery fee schedule %q names %s, which is never delivered", ErrInvalid, schedule.ID, id)
			}
		}
		err := schedule.Terms.validate("delivery fee schedule "+schedule.ID, sources, func(t costs.DeliveryTerms) error {
			if err := t.Validate(); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// DeliveryFeesAt returns the delivery fee terms for spec at tier in force at
// t: those of the most specific schedule covering spec, as FeesAt picks. No
// schedule is a MissingError, which callers that can live without delivery
// terms (a venue whose are not in the data yet) tell apart with
// errors.Is(err, ErrMissing). The terms' basis is checked against the
// instrument when the fee is computed (costs.DeliveryFee).
func (v *Venue) DeliveryFeesAt(spec instrument.Spec, tier string, at time.Time) (costs.DeliveryTerms, Provenance, error) {
	candidates := make([]candidate[costs.DeliveryTerms], 0, len(v.DeliveryFees))
	for _, schedule := range v.DeliveryFees {
		candidates = append(candidates, candidate[costs.DeliveryTerms]{schedule.ID, schedule.Tier, schedule.Applies, schedule.Terms})
	}
	return pickSchedule(v, "delivery fee schedule", candidates, spec, tier, at)
}
