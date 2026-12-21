// From dedun/core/refdata/venue.go, 5 Dec 2026; changes: module path renamed; removed Funding field and funding.json file.

package refdata

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/GeometerLabs/markets/core/calendar"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// Segment is a venue API or account segment, such as Binance's "usdm".
type Segment struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Margin is the margin modes the segment offers an account, dated; empty
	// for a segment without margin (spot).
	Margin Timeline[MarginTerms] `json:"margin,omitempty"`
}

// Asset is an asset as one venue handles it.
type Asset struct {
	Code money.Asset `json:"code"`
	// VenueCode is the venue's spelling when it differs from Code ("XBT").
	VenueCode string `json:"venue_code,omitempty"`
	// Ledger is how the venue rounds balances, fees and P&L in this asset.
	Ledger decimal.Rounding `json:"ledger"`
	Source string           `json:"source"`
	// Class says what stands behind the asset (see AssetClass), and
	// ClassSource cites where that was read. Optional; the risk gate's
	// collateral allow-list refuses an asset whose class it does not know.
	Class       AssetClass `json:"class,omitempty"`
	ClassSource string     `json:"class_source,omitempty"`
	// Peg is what a stablecoin is redeemed for; set exactly for the stable
	// classes.
	Peg *Peg `json:"peg,omitempty"`
}

// Venue is everything Dedun knows about one venue's market rules.
type Venue struct {
	ID       string                  `json:"id"`
	Name     string                  `json:"name"`
	Segments []Segment               `json:"segments,omitempty"`
	Sources  []Source                `json:"sources"`
	Calendar Timeline[calendar.Spec] `json:"calendar"`
	Assets   []Asset                 `json:"assets"`
	// Margin is the margin modes a venue without segments offers an
	// account, dated. A venue with segments puts them on each segment.
	Margin Timeline[MarginTerms] `json:"margin,omitempty"`
	// Instruments holds long-lived instruments such as spot pairs and
	// perpetuals, keyed by instrument ID.
	Instruments map[instrument.ID]Timeline[instrument.Spec] `json:"instruments,omitempty"`
	// Series holds the terms of continually listed dated instruments, keyed
	// by series ID.
	Series map[instrument.ID]Timeline[instrument.Series] `json:"series,omitempty"`
	Fees   []FeeSchedule                                 `json:"fees,omitempty"`
	// DeliveryFees are the fees charged when a dated instrument is delivered
	// or settled at expiry, kept apart from trading fees.
	DeliveryFees []DeliverySchedule `json:"delivery_fees,omitempty"`

	version string
}

// Version is a content hash of the files the venue was decoded from. It
// changes whenever any of them changes, and every lookup reports it.
func (v *Venue) Version() string { return v.version }

// Files are the files a venue's reference data is split across, and which
// fields each one may set.
var Files = map[string][]string{
	"venue.json":       {"id", "name", "segments", "sources", "calendar", "assets", "margin"},
	"instruments.json": {"instruments", "series"},
	"fees.json":        {"fees", "delivery_fees"},
}

// DecodeVenue decodes and validates a venue from its files, keyed by file
// name. Every file in Files must be present (an empty object is allowed for
// a section the venue lacks), no other file may be, and each file may set
// only its own fields. Decoding is strict: unknown fields are errors.
func DecodeVenue(files map[string][]byte) (*Venue, error) {
	names := make([]string, 0, len(files))
	for name := range files {
		if _, ok := Files[name]; !ok {
			return nil, fmt.Errorf("%w: unexpected file %q", ErrInvalid, name)
		}
		names = append(names, name)
	}
	slices.Sort(names)
	for name := range Files {
		if _, ok := files[name]; !ok {
			return nil, fmt.Errorf("%w: missing file %q", ErrInvalid, name)
		}
	}
	var venue Venue
	hash := sha256.New()
	for _, name := range names {
		data := files[name]
		if err := checkFields(name, data); err != nil {
			return nil, err
		}
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&venue); err != nil {
			return nil, fmt.Errorf("%w: %s: %v", ErrInvalid, name, err)
		}
		if decoder.More() {
			return nil, fmt.Errorf("%w: %s has trailing data", ErrInvalid, name)
		}
		fmt.Fprintf(hash, "%s\x00%d\x00", name, len(data))
		hash.Write(data)
	}
	venue.version = "sha256:" + hex.EncodeToString(hash.Sum(nil))
	if err := venue.Validate(); err != nil {
		return nil, err
	}
	return &venue, nil
}

// checkFields rejects a file that sets fields belonging to another file.
func checkFields(name string, data []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return fmt.Errorf("%w: %s: %v", ErrInvalid, name, err)
	}
	for field := range fields {
		if !slices.Contains(Files[name], field) {
			return fmt.Errorf("%w: %s may not set %q", ErrInvalid, name, field)
		}
	}
	return nil
}

// Validate checks the whole venue: identity, provenance, every timeline and
// value, and that keys, IDs and venue names agree.
func (v *Venue) Validate() error {
	if v.ID == "" || v.Name == "" {
		return fmt.Errorf("%w: venue needs an ID and a name", ErrInvalid)
	}
	sources := map[string]bool{}
	for _, source := range v.Sources {
		if err := source.validate(); err != nil {
			return err
		}
		if sources[source.ID] {
			return fmt.Errorf("%w: source %q listed twice", ErrInvalid, source.ID)
		}
		sources[source.ID] = true
	}
	segments := map[string]bool{"": true}
	for _, segment := range v.Segments {
		if segment.ID == "" || segments[segment.ID] {
			return fmt.Errorf("%w: segment %q is empty or listed twice", ErrInvalid, segment.ID)
		}
		segments[segment.ID] = true
	}
	if err := v.Calendar.validate("calendar", sources, func(s calendar.Spec) error { return s.Validate() }); err != nil {
		return err
	}
	assets := map[money.Asset]bool{}
	for _, asset := range v.Assets {
		if err := asset.Code.Validate(); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if assets[asset.Code] {
			return fmt.Errorf("%w: asset %s listed twice", ErrInvalid, asset.Code)
		}
		if err := asset.Ledger.Validate(); err != nil {
			return fmt.Errorf("%w: asset %s ledger rounding: %v", ErrInvalid, asset.Code, err)
		}
		if !sources[asset.Source] {
			return fmt.Errorf("%w: asset %s cites unknown source %q", ErrInvalid, asset.Code, asset.Source)
		}
		if err := validateAsset(asset, sources); err != nil {
			return err
		}
		assets[asset.Code] = true
	}
	if err := v.validateMargin(sources); err != nil {
		return err
	}
	checkTerms := func(t instrument.Terms) error {
		if t.Venue != v.ID {
			return fmt.Errorf("%w: terms name venue %q inside venue %q", ErrInvalid, t.Venue, v.ID)
		}
		if !segments[string(t.Segment)] {
			return fmt.Errorf("%w: unknown segment %q", ErrInvalid, t.Segment)
		}
		// The settle asset is what the venue keeps balances in, so the ledger
		// needs its rounding. Inverse quote assets such as USD are only units
		// of account and need not be listed.
		if !assets[t.Settle] {
			return fmt.Errorf("%w: settle asset %s is not in the venue's asset list", ErrInvalid, t.Settle)
		}
		return nil
	}
	for _, id := range sortedKeys(v.Instruments) {
		err := v.Instruments[id].validate("instrument "+string(id), sources, func(spec instrument.Spec) error {
			if spec.ID != id {
				return fmt.Errorf("%w: keyed as %s but has ID %s", ErrInvalid, id, spec.ID)
			}
			if err := spec.Validate(); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			return checkTerms(spec.Terms)
		})
		if err != nil {
			return err
		}
	}
	for _, id := range sortedKeys(v.Series) {
		err := v.Series[id].validate("series "+string(id), sources, func(series instrument.Series) error {
			if series.ID != id {
				return fmt.Errorf("%w: keyed as %s but has ID %s", ErrInvalid, id, series.ID)
			}
			if err := series.Validate(); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
			return checkTerms(series.Terms)
		})
		if err != nil {
			return err
		}
	}
	if err := v.validateFees(sources, segments); err != nil {
		return err
	}
	if err := v.validateDeliveryFees(sources, segments); err != nil {
		return err
	}
	return nil
}

func sortedKeys[V any](m map[instrument.ID]V) []instrument.ID {
	keys := make([]instrument.ID, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
