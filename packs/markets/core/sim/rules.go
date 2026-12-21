// From dedun/core/sim/rules.go, 5 Dec 2026; changes: module path renamed; removed Funding from Rules interface and implementations.

package sim

import (
	"errors"
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/refdata"
)

// Rules is everything the exchange needs to know about the venue's market
// rules, each answered as of a time. *refdata.Venue can back it through
// VenueRules; StaticRules serves fixed rules for tests and what-if runs.
type Rules interface {
	// Spec returns the instrument's terms in force at the time. It wraps
	// ErrUnknownInstrument when the venue lists no such instrument then.
	Spec(id instrument.ID, at time.Time) (instrument.Spec, error)
	// Fees returns the fee terms for the instrument at the account tier.
	Fees(spec instrument.Spec, tier string, at time.Time) (costs.FeeTerms, error)
	// Ledger returns how the venue rounds balances, fees and P&L in asset.
	Ledger(asset money.Asset) (decimal.Rounding, error)
}

// DeliveryRules is implemented by a Rules that knows the fees a venue charges
// when a dated instrument is delivered or settled at expiry. It is a separate
// interface, which Rules need not implement, so rules written before delivery
// fees were in the data keep working; the exchange asks for it at expiry.
type DeliveryRules interface {
	// DeliveryFees returns the delivery terms for the instrument at the
	// account tier in force at the time. ok is false, with no error, when the
	// rules hold no delivery terms for it (the venue's are not in the data, or
	// none is in force then); the exchange then falls back to
	// Config.DeliveryFeeRate. Any other failure is an error.
	DeliveryFees(spec instrument.Spec, tier string, at time.Time) (terms costs.DeliveryTerms, ok bool, err error)
}

// StaticRules is a Rules whose answers do not change over time. It is for
// tests and for runs that pin one set of rules; real backtests use
// VenueRules so that tick sizes and fees follow their effective dates.
type StaticRules struct {
	specs    map[instrument.ID]instrument.Spec
	fees     map[feeKey]costs.FeeTerms
	delivery map[feeKey]costs.DeliveryTerms
	ledger   map[money.Asset]decimal.Rounding
}

type feeKey struct {
	tier string
	id   instrument.ID
}

// NewStaticRules returns empty static rules.
func NewStaticRules() *StaticRules {
	return &StaticRules{
		specs:    map[instrument.ID]instrument.Spec{},
		fees:     map[feeKey]costs.FeeTerms{},
		delivery: map[feeKey]costs.DeliveryTerms{},
		ledger:   map[money.Asset]decimal.Rounding{},
	}
}

// AddInstrument lists a validated spec.
func (r *StaticRules) AddInstrument(spec instrument.Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	r.specs[spec.ID] = spec
	return nil
}

// SetFees sets the fee terms of one instrument at a tier.
func (r *StaticRules) SetFees(tier string, id instrument.ID, terms costs.FeeTerms) error {
	if err := terms.Validate(); err != nil {
		return err
	}
	r.fees[feeKey{tier, id}] = terms
	return nil
}

// SetDeliveryFees sets the delivery terms of one dated instrument at a tier.
func (r *StaticRules) SetDeliveryFees(tier string, id instrument.ID, terms costs.DeliveryTerms) error {
	if err := terms.Validate(); err != nil {
		return err
	}
	r.delivery[feeKey{tier, id}] = terms
	return nil
}

// SetLedger sets how an asset is rounded.
func (r *StaticRules) SetLedger(asset money.Asset, rounding decimal.Rounding) error {
	if err := rounding.Validate(); err != nil {
		return err
	}
	r.ledger[asset] = rounding
	return nil
}

// Spec implements Rules.
func (r *StaticRules) Spec(id instrument.ID, _ time.Time) (instrument.Spec, error) {
	spec, ok := r.specs[id]
	if !ok {
		return instrument.Spec{}, fmt.Errorf("%w: %s", ErrUnknownInstrument, id)
	}
	return spec, nil
}

// Fees implements Rules.
func (r *StaticRules) Fees(spec instrument.Spec, tier string, _ time.Time) (costs.FeeTerms, error) {
	terms, ok := r.fees[feeKey{tier, spec.ID}]
	if !ok {
		return costs.FeeTerms{}, fmt.Errorf("sim: no fees for %s at tier %q", spec.ID, tier)
	}
	return terms, nil
}

// DeliveryFees implements DeliveryRules.
func (r *StaticRules) DeliveryFees(spec instrument.Spec, tier string, _ time.Time) (costs.DeliveryTerms, bool, error) {
	terms, ok := r.delivery[feeKey{tier, spec.ID}]
	return terms, ok, nil
}

// Ledger implements Rules.
func (r *StaticRules) Ledger(asset money.Asset) (decimal.Rounding, error) {
	rounding, ok := r.ledger[asset]
	if !ok {
		return decimal.Rounding{}, fmt.Errorf("sim: no ledger rounding for %s", asset)
	}
	return rounding, nil
}

// Listing names one dated instrument (a future or an option) of a refdata
// series, which reference data builds from the series' terms in force when
// the instrument is first used.
type Listing struct {
	Series instrument.ID
	Symbol string
	Expiry time.Time
	Strike decimal.Decimal
	Right  instrument.Right
}

// VenueRules backs Rules with a refdata.Venue. Long-lived instruments are
// looked up by ID; dated instruments must be registered as Listings, since
// reference data only holds their series.
type VenueRules struct {
	venue    *refdata.Venue
	listings map[instrument.ID]Listing
}

// NewVenueRules wraps a venue and registers the dated instruments the run
// will trade.
func NewVenueRules(venue *refdata.Venue, listings ...Listing) (*VenueRules, error) {
	r := &VenueRules{venue: venue, listings: map[instrument.ID]Listing{}}
	for _, l := range listings {
		timeline := venue.Series[l.Series]
		if len(timeline) == 0 {
			return nil, fmt.Errorf("%w: venue %s has no series %s", ErrInvalidConfig, venue.ID, l.Series)
		}
		spec, _, err := venue.Listing(l.Series, l.Symbol, l.Expiry, l.Strike, l.Right, timeline[0].From)
		if err != nil {
			return nil, fmt.Errorf("%w: listing %s: %v", ErrInvalidConfig, l.Symbol, err)
		}
		r.listings[spec.ID] = l
	}
	return r, nil
}

// Spec implements Rules.
func (r *VenueRules) Spec(id instrument.ID, at time.Time) (instrument.Spec, error) {
	if l, ok := r.listings[id]; ok {
		spec, _, err := r.venue.Listing(l.Series, l.Symbol, l.Expiry, l.Strike, l.Right, at)
		return spec, unknownIfMissing(id, err)
	}
	spec, _, err := r.venue.InstrumentAt(id, at)
	if errors.Is(err, refdata.ErrMissing) {
		// A dated instrument that was not registered as a Listing is still
		// pinned by its canonical ID: its series gives the terms, and the ID
		// the expiry, strike and right. This is how a run reaches the
		// contracts of an option chain it could not name in advance. The venue
		// symbol is not part of the identity, and the simulated venue has none
		// to give: the ID stands in for it.
		if d, ok := instrument.SplitDated(id); ok {
			if listed, _, lerr := r.venue.Listing(d.Series, string(id), d.Expiry, d.Strike, d.Right, at); lerr == nil && listed.ID == id {
				return listed, nil
			}
		}
	}
	return spec, unknownIfMissing(id, err)
}

// unknownIfMissing maps reference data's missing-entry error to
// ErrUnknownInstrument, keeping both in the chain.
func unknownIfMissing(id instrument.ID, err error) error {
	if errors.Is(err, refdata.ErrMissing) {
		return fmt.Errorf("%w: %s: %w", ErrUnknownInstrument, id, err)
	}
	return err
}

// Fees implements Rules.
func (r *VenueRules) Fees(spec instrument.Spec, tier string, at time.Time) (costs.FeeTerms, error) {
	terms, _, err := r.venue.FeesAt(spec, tier, at)
	return terms, err
}

// DeliveryFees implements DeliveryRules: the delivery terms in force at the
// time, or ok false when reference data has none for the instrument.
func (r *VenueRules) DeliveryFees(spec instrument.Spec, tier string, at time.Time) (costs.DeliveryTerms, bool, error) {
	terms, _, err := r.venue.DeliveryFeesAt(spec, tier, at)
	if errors.Is(err, refdata.ErrMissing) {
		return costs.DeliveryTerms{}, false, nil
	}
	return terms, err == nil, err
}

// Ledger implements Rules.
func (r *VenueRules) Ledger(asset money.Asset) (decimal.Rounding, error) {
	a, err := r.venue.Asset(asset)
	if err != nil {
		return decimal.Rounding{}, err
	}
	return a.Ledger, nil
}
