// From dedun/core/refdata/timeline.go, 5 Dec 2026; changes: module path renamed.

// Package refdata holds venue reference data: the calendars, assets,
// instruments, fee schedules and funding rules that make up each venue's
// market rules. The data lives in versioned files; this package defines its
// shape, decodes it from bytes, validates it and answers point-in-time
// lookups.
//
// Invariants:
//   - Every rule is effective-dated. A lookup names the instant it asks about
//     and gets the value in force then, or an error. A missing entry is
//     always an error, never a default.
//   - Every value records where it came from (a Source) and on what basis it
//     applies at a time (published, observed or assumed), and every lookup
//     returns that provenance with the bundle's content version, so a result
//     can always be traced to the data that produced it.
//   - The package reads no files. Callers pass file contents in; the loader
//     that reads directories lives in adapters.
package refdata

import (
	"errors"
	"fmt"
	"time"
)

var (
	// ErrInvalid is wrapped by every reference data validation failure.
	ErrInvalid = errors.New("refdata: invalid reference data")
	// ErrMissing is wrapped when a lookup has no value in force.
	ErrMissing = errors.New("refdata: missing reference data")
	// ErrAmbiguous is wrapped when more than one value could apply.
	ErrAmbiguous = errors.New("refdata: ambiguous reference data")
)

// MissingError is the typed reason behind ErrMissing.
type MissingError struct {
	Kind string // what was looked up, such as "instrument" or "fee schedule"
	Key  string
	At   time.Time
}

func (e *MissingError) Error() string {
	return fmt.Sprintf("refdata: no %s %q in force at %s", e.Kind, e.Key, e.At.UTC().Format(time.RFC3339))
}

// Unwrap lets errors.Is match ErrMissing.
func (e *MissingError) Unwrap() error { return ErrMissing }

func missing(kind, key string, at time.Time) error {
	return &MissingError{Kind: kind, Key: key, At: at}
}

// Basis says why a dated value is taken to apply over its window.
type Basis string

// Bases, from strongest to weakest.
const (
	// Published values carry effective dates stated by the venue.
	Published Basis = "published"
	// Observed values were seen in a venue source on its retrieval date and
	// apply from then; history before it is unknown.
	Observed Basis = "observed"
	// Assumed values extend a later observation over a period no source
	// covers, for example to replay history. Results that use them must say
	// so.
	Assumed Basis = "assumed"
)

// Valid reports whether b is a defined basis.
func (b Basis) Valid() bool { return b == Published || b == Observed || b == Assumed }

// Dated is one value and the window [From, To) it applies over. A zero To
// leaves the window open-ended.
type Dated[T any] struct {
	From   time.Time `json:"from"`
	To     time.Time `json:"to,omitzero"`
	Basis  Basis     `json:"basis"`
	Source string    `json:"source"`
	Value  T         `json:"value"`
}

// Contains reports whether t lies in [From, To).
func (d Dated[T]) Contains(t time.Time) bool {
	return !t.Before(d.From) && (d.To.IsZero() || t.Before(d.To))
}

// Timeline is a value's history: windows in time order that never overlap.
// Gaps are allowed, and a lookup in a gap is missing.
type Timeline[T any] []Dated[T]

// At returns the entry in force at t.
func (tl Timeline[T]) At(t time.Time) (Dated[T], bool) {
	for i := len(tl) - 1; i >= 0; i-- {
		if !t.Before(tl[i].From) {
			if tl[i].Contains(t) {
				return tl[i], true
			}
			break
		}
	}
	var zero Dated[T]
	return zero, false
}

// validate checks window order and provenance, and each value with check.
// sources holds the IDs a Source field may name.
func (tl Timeline[T]) validate(name string, sources map[string]bool, check func(T) error) error {
	if len(tl) == 0 {
		return fmt.Errorf("%w: %s has no dated values", ErrInvalid, name)
	}
	for i, entry := range tl {
		where := fmt.Sprintf("%s entry %d", name, i)
		if entry.From.IsZero() || entry.From.Location() != time.UTC || (!entry.To.IsZero() && entry.To.Location() != time.UTC) {
			return fmt.Errorf("%w: %s needs UTC window bounds", ErrInvalid, where)
		}
		if !entry.To.IsZero() && !entry.To.After(entry.From) {
			return fmt.Errorf("%w: %s ends at or before it starts", ErrInvalid, where)
		}
		if i > 0 {
			previous := tl[i-1]
			if previous.To.IsZero() || entry.From.Before(previous.To) {
				return fmt.Errorf("%w: %s overlaps the entry before it", ErrInvalid, where)
			}
		}
		if !entry.Basis.Valid() {
			return fmt.Errorf("%w: %s has unknown basis %q", ErrInvalid, where, entry.Basis)
		}
		if !sources[entry.Source] {
			return fmt.Errorf("%w: %s cites unknown source %q", ErrInvalid, where, entry.Source)
		}
		if err := check(entry.Value); err != nil {
			return fmt.Errorf("%s: %w", where, err)
		}
	}
	return nil
}

// Source is a citation for reference data: where a value was read and when.
type Source struct {
	ID string `json:"id"`
	// URL is the venue page or API endpoint the values were read from.
	URL string `json:"url"`
	// Retrieved is the date, "2006-01-02", the source was read.
	Retrieved string `json:"retrieved"`
	Note      string `json:"note,omitempty"`
}

func (s Source) validate() error {
	if s.ID == "" || s.URL == "" {
		return fmt.Errorf("%w: source %q needs an ID and a URL", ErrInvalid, s.ID)
	}
	if _, err := time.Parse("2006-01-02", s.Retrieved); err != nil {
		return fmt.Errorf("%w: source %q retrieval date %q must be YYYY-MM-DD", ErrInvalid, s.ID, s.Retrieved)
	}
	return nil
}

// Provenance describes where a looked-up value came from.
type Provenance struct {
	// Version is the content hash of the reference data the value was read
	// from; see Venue.Version.
	Version string
	Basis   Basis
	Source  Source
	From    time.Time
	To      time.Time
}
