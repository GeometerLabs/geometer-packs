// From dedun/core/refdata/lookup.go, 5 Dec 2026; changes: module path renamed.

package refdata

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/calendar"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

func provenance[T any](v *Venue, entry Dated[T]) Provenance {
	p := Provenance{Version: v.version, Basis: entry.Basis, From: entry.From, To: entry.To}
	for _, source := range v.Sources {
		if source.ID == entry.Source {
			p.Source = source
		}
	}
	return p
}

// CalendarAt returns the venue's calendar in force at t.
func (v *Venue) CalendarAt(at time.Time) (calendar.Spec, Provenance, error) {
	entry, ok := v.Calendar.At(at)
	if !ok {
		return calendar.Spec{}, Provenance{}, missing("calendar", v.ID, at)
	}
	return entry.Value, provenance(v, entry), nil
}

// Asset returns how the venue handles an asset.
func (v *Venue) Asset(code money.Asset) (Asset, error) {
	for _, asset := range v.Assets {
		if asset.Code == code {
			return asset, nil
		}
	}
	return Asset{}, fmt.Errorf("%w: venue %s has no asset %s", ErrMissing, v.ID, code)
}

// InstrumentAt returns the spec of a long-lived instrument in force at t.
func (v *Venue) InstrumentAt(id instrument.ID, at time.Time) (instrument.Spec, Provenance, error) {
	entry, ok := v.Instruments[id].At(at)
	if !ok {
		return instrument.Spec{}, Provenance{}, missing("instrument", string(id), at)
	}
	return entry.Value, provenance(v, entry), nil
}

// SeriesAt returns a series' terms in force at t.
func (v *Venue) SeriesAt(id instrument.ID, at time.Time) (instrument.Series, Provenance, error) {
	entry, ok := v.Series[id].At(at)
	if !ok {
		return instrument.Series{}, Provenance{}, missing("series", string(id), at)
	}
	return entry.Value, provenance(v, entry), nil
}

// Listing builds the spec of one dated instrument from its series' terms in
// force at t.
func (v *Venue) Listing(series instrument.ID, symbol string, expiry time.Time, strike decimal.Decimal, right instrument.Right, at time.Time) (instrument.Spec, Provenance, error) {
	terms, p, err := v.SeriesAt(series, at)
	if err != nil {
		return instrument.Spec{}, Provenance{}, err
	}
	spec, err := terms.Instrument(symbol, expiry, strike, right)
	return spec, p, err
}

// Compare reports how a spec a venue lists differs from the reference data
// in force at t: field by field against the instrument's own entry for
// long-lived instruments, or against its series' terms and expiry time of
// day for dated ones. An empty result means the listing agrees. Extensions
// are not compared.
func (v *Venue) Compare(listed instrument.Spec, at time.Time) ([]string, error) {
	if !listed.Kind.Expires() {
		known, _, err := v.InstrumentAt(listed.ID, at)
		if err != nil {
			return nil, err
		}
		listed.Extensions, known.Extensions = nil, nil
		return diffJSON(known, listed)
	}
	id := instrument.Series{Terms: listed.Terms}.CanonicalID()
	series, _, err := v.SeriesAt(id, at)
	if err != nil {
		return nil, err
	}
	diffs, err := diffJSON(series.Terms, listed.Terms)
	if err != nil {
		return nil, err
	}
	if got := listed.Expiry.UTC().Format("15:04"); got != series.ExpiryTime {
		diffs = append(diffs, fmt.Sprintf("expiry_time: %q → %q", series.ExpiryTime, got))
		slices.Sort(diffs)
	}
	return diffs, nil
}

// diffJSON lists the top-level fields whose canonical JSON differs, as
// "field: want → got". Decimals are normalised, so formatting never shows up
// as a difference.
func diffJSON(want, got any) ([]string, error) {
	fields := func(v any) (map[string]string, error) {
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		var raw map[string]json.RawMessage
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		out := make(map[string]string, len(raw))
		for k, value := range raw {
			out[k] = string(value)
		}
		return out, nil
	}
	a, err := fields(want)
	if err != nil {
		return nil, err
	}
	b, err := fields(got)
	if err != nil {
		return nil, err
	}
	var diffs []string
	for k := range a {
		if a[k] != b[k] {
			diffs = append(diffs, fmt.Sprintf("%s: %s → %s", k, orAbsent(a[k]), orAbsent(b[k])))
		}
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			diffs = append(diffs, fmt.Sprintf("%s: absent → %s", k, b[k]))
		}
	}
	slices.Sort(diffs)
	return diffs, nil
}

func orAbsent(s string) string {
	if s == "" {
		return "absent"
	}
	return s
}

// Book is the reference data for every venue.
type Book struct {
	venues map[string]*Venue
}

// NewBook collects venues, which must have distinct IDs.
func NewBook(venues ...*Venue) (*Book, error) {
	book := &Book{venues: map[string]*Venue{}}
	for _, venue := range venues {
		if _, ok := book.venues[venue.ID]; ok {
			return nil, fmt.Errorf("%w: venue %q given twice", ErrInvalid, venue.ID)
		}
		book.venues[venue.ID] = venue
	}
	return book, nil
}

// Venue returns one venue's reference data.
func (b *Book) Venue(id string) (*Venue, error) {
	venue, ok := b.venues[id]
	if !ok {
		return nil, fmt.Errorf("%w: no venue %q", ErrMissing, id)
	}
	return venue, nil
}

// Venues returns the venue IDs in order.
func (b *Book) Venues() []string {
	ids := make([]string, 0, len(b.venues))
	for id := range b.venues {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// InstrumentAt returns a long-lived instrument's spec in force at t, from the
// venue its ID names.
func (b *Book) InstrumentAt(id instrument.ID, at time.Time) (instrument.Spec, Provenance, error) {
	venueID, _, _ := strings.Cut(string(id), ":")
	venue, err := b.Venue(venueID)
	if err != nil {
		return instrument.Spec{}, Provenance{}, err
	}
	return venue.InstrumentAt(id, at)
}
