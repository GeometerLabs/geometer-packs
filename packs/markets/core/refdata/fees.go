// From dedun/core/refdata/fees.go, 5 Dec 2026; changes: module path renamed; removed validateFunding and FundingAt.

package refdata

import (
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// FeeSchedule is one account tier's fees for a set of instruments.
type FeeSchedule struct {
	ID string `json:"id"`
	// Tier is the venue account tier the schedule prices, such as "regular".
	Tier    string                   `json:"tier"`
	Applies Selector                 `json:"applies"`
	Terms   Timeline[costs.FeeTerms] `json:"terms"`
}

// Selector picks the instruments a schedule covers, in one of three ways:
// by segment (optionally narrowed to kinds and settle assets), by series, or
// by instrument ID. When several schedules for a tier cover an instrument,
// an instrument match beats a series match, which beats a segment match.
type Selector struct {
	Segment     string            `json:"segment,omitempty"`
	Kinds       []instrument.Kind `json:"kinds,omitempty"`
	Settle      []money.Asset     `json:"settle,omitempty"`
	Series      []instrument.ID   `json:"series,omitempty"`
	Instruments []instrument.ID   `json:"instruments,omitempty"`
}

const (
	noMatch = iota
	segmentMatch
	seriesMatch
	instrumentMatch
)

// match returns how specifically s covers spec, or noMatch.
func (s Selector) match(spec instrument.Spec) int {
	switch {
	case len(s.Instruments) > 0:
		if slices.Contains(s.Instruments, spec.ID) {
			return instrumentMatch
		}
	case len(s.Series) > 0:
		if spec.Kind.Expires() && slices.Contains(s.Series, instrument.Series{Terms: spec.Terms}.CanonicalID()) {
			return seriesMatch
		}
	default:
		if string(spec.Segment) == s.Segment && (len(s.Kinds) == 0 || slices.Contains(s.Kinds, spec.Kind)) &&
			(len(s.Settle) == 0 || slices.Contains(s.Settle, spec.Settle)) {
			return segmentMatch
		}
	}
	return noMatch
}

func (s Selector) validate(segments map[string]bool) error {
	forms := 0
	if len(s.Instruments) > 0 {
		forms++
	}
	if len(s.Series) > 0 {
		forms++
	}
	if s.Segment != "" || len(s.Kinds) > 0 || len(s.Settle) > 0 {
		forms++
		if !segments[s.Segment] {
			return fmt.Errorf("%w: selector names unknown segment %q", ErrInvalid, s.Segment)
		}
		for _, kind := range s.Kinds {
			if !kind.Valid() {
				return fmt.Errorf("%w: selector names unknown kind %q", ErrInvalid, kind)
			}
		}
		for _, asset := range s.Settle {
			if err := asset.Validate(); err != nil {
				return fmt.Errorf("%w: selector: %v", ErrInvalid, err)
			}
		}
	}
	if forms > 1 {
		return fmt.Errorf("%w: a selector uses one of segment and kinds, series, or instruments", ErrInvalid)
	}
	return nil
}

func (v *Venue) validateFees(sources, segments map[string]bool) error {
	ids := map[string]bool{}
	for _, schedule := range v.Fees {
		if schedule.ID == "" || ids[schedule.ID] {
			return fmt.Errorf("%w: fee schedule %q is unnamed or listed twice", ErrInvalid, schedule.ID)
		}
		ids[schedule.ID] = true
		if schedule.Tier == "" {
			return fmt.Errorf("%w: fee schedule %q needs a tier", ErrInvalid, schedule.ID)
		}
		if err := schedule.Applies.validate(segments); err != nil {
			return fmt.Errorf("fee schedule %q: %w", schedule.ID, err)
		}
		err := schedule.Terms.validate("fee schedule "+schedule.ID, sources, func(t costs.FeeTerms) error {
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

// FeesAt returns the fee terms for spec at tier in force at t: those of the
// most specific schedule covering spec. Two equally specific schedules in
// force at once are ambiguous, which is an error rather than a guess.
func (v *Venue) FeesAt(spec instrument.Spec, tier string, at time.Time) (costs.FeeTerms, Provenance, error) {
	candidates := make([]candidate[costs.FeeTerms], 0, len(v.Fees))
	for _, schedule := range v.Fees {
		candidates = append(candidates, candidate[costs.FeeTerms]{schedule.ID, schedule.Tier, schedule.Applies, schedule.Terms})
	}
	return pickSchedule(v, "fee schedule", candidates, spec, tier, at)
}

// candidate is one schedule, as pickSchedule sees it.
type candidate[T any] struct {
	id      string
	tier    string
	applies Selector
	terms   Timeline[T]
}

// pickSchedule returns the value of the most specific schedule at tier that
// covers spec and is in force at t, with its provenance. Equally specific
// schedules in force at once are ErrAmbiguous; none is a MissingError of the
// given kind.
func pickSchedule[T any](v *Venue, kind string, schedules []candidate[T], spec instrument.Spec, tier string, at time.Time) (T, Provenance, error) {
	type match struct {
		id    string
		entry Dated[T]
	}
	best := noMatch
	var matches []match
	for _, schedule := range schedules {
		if schedule.tier != tier {
			continue
		}
		level := schedule.applies.match(spec)
		entry, ok := schedule.terms.At(at)
		if level == noMatch || level < best || !ok {
			continue
		}
		if level > best {
			best, matches = level, nil
		}
		matches = append(matches, match{schedule.id, entry})
	}
	var zero T
	switch len(matches) {
	case 0:
		return zero, Provenance{}, missing(kind, fmt.Sprintf("%s tier %s", spec.ID, tier), at)
	case 1:
		return matches[0].entry.Value, provenance(v, matches[0].entry), nil
	}
	return zero, Provenance{}, fmt.Errorf("%w: %ss %q and %q both price %s for tier %q", ErrAmbiguous, kind, matches[0].id, matches[1].id, spec.ID, tier)
}
