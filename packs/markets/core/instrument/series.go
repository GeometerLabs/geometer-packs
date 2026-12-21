// From dedun/core/instrument/series.go, 5 Dec 2026; changes: module path renamed.

package instrument

import (
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Series holds the terms shared by a family of dated instruments, such as a
// venue's BTC options or its quarterly futures. Venues list and expire these
// instruments continually, so reference data keeps the series and the venue
// listing supplies each instrument's expiry, strike and right.
type Series struct {
	ID ID `json:"id"`
	Terms
	// ExpiryTime is the UTC time of day, "15:04", at which the series'
	// instruments expire.
	ExpiryTime string `json:"expiry_time"`
}

// CanonicalID returns the ID prefix every instrument in the series shares:
// venue:kind:PAIR:SETTLE.
func (s Series) CanonicalID() ID { return s.seriesID() }

// Validate checks the terms, that the series is of a dated kind, its expiry
// time of day and its canonical ID.
func (s Series) Validate() error {
	if err := s.Terms.Validate(); err != nil {
		return fmt.Errorf("%s: %w", s.ID, err)
	}
	if !s.Kind.Expires() {
		return fmt.Errorf("%s: %w: a series must be of futures or options, not %s", s.ID, ErrInvalidSpec, s.Kind)
	}
	if _, err := time.Parse("15:04", s.ExpiryTime); err != nil {
		return fmt.Errorf("%s: %w: expiry time %q must be HH:MM", s.ID, ErrInvalidSpec, s.ExpiryTime)
	}
	if want := s.CanonicalID(); s.ID != want {
		return fmt.Errorf("%w: series ID %q does not match its terms; want %q", ErrInvalidSpec, s.ID, want)
	}
	return nil
}

// Instrument builds and validates the Spec for one listing in the series.
// Futures take a zero strike and empty right. The expiry must fall at the
// series' expiry time of day.
func (s Series) Instrument(symbol string, expiry time.Time, strike decimal.Decimal, right Right) (Spec, error) {
	if err := s.Validate(); err != nil {
		return Spec{}, err
	}
	expiry = expiry.UTC()
	if got := expiry.Format("15:04"); got != s.ExpiryTime {
		return Spec{}, fmt.Errorf("%s: %w: expiry %s is at %s UTC, not the series' %s", s.ID, ErrInvalidSpec, expiry.Format(time.RFC3339), got, s.ExpiryTime)
	}
	spec := Spec{Symbol: symbol, Terms: s.Terms, Expiry: expiry, Strike: strike, Right: right}
	spec.ID = spec.CanonicalID()
	if err := spec.Validate(); err != nil {
		return Spec{}, err
	}
	return spec, nil
}
