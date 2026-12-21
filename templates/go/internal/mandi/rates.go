package mandi

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	// RateDisclaimer MUST appear on every mandi quote and comparison output.
	RateDisclaimer = "Past mandi modal rate is not a guaranteed sale price."
	// DefaultMaxAgeHours is the strict freshness limit for mandi modal-rate feeds (48 hours).
	DefaultMaxAgeHours = 48.0
)

var (
	// ErrFeedMissing is returned when no feed or matching quote exists (never guesses a price).
	ErrFeedMissing = errors.New("mandi: official rate feed missing or no matching quote")
	// ErrFeedStale is returned when the latest official quote is older than MaxAgeHours (>48h).
	ErrFeedStale = errors.New("mandi: official rate feed is stale (>48h); refusing to quote")
	// ErrQuoteIncomplete is returned when mandatory attribution fields are missing.
	ErrQuoteIncomplete = errors.New("mandi: quote missing required source/mandi/crop/unit/date metadata")
)

// MandiQuote represents one dated official modal-rate record from Agmarknet, e-NAM,
// or an operator-uploaded daily CSV/JSON feed.
type MandiQuote struct {
	Source       string    `json:"source"`
	MandiName    string    `json:"mandi_name"`
	State        string    `json:"state,omitempty"`
	Crop         string    `json:"crop"`
	Grade        string    `json:"grade"`
	Unit         string    `json:"unit"`
	ModalRateInr float64   `json:"modal_rate_inr"`
	MinRateInr   float64   `json:"min_rate_inr,omitempty"`
	MaxRateInr   float64   `json:"max_rate_inr,omitempty"`
	QuoteDate    string    `json:"quote_date"` // YYYY-MM-DD or RFC3339
	QuotedAt     time.Time `json:"quoted_at"`
	Disclaimer   string    `json:"disclaimer"`
}

// Feed holds an in-memory collection of dated official mandi quotes.
type Feed struct {
	Quotes []MandiQuote
}

// ParseQuoteTime parses RFC3339 or YYYY-MM-DD quote dates deterministically in UTC.
func ParseQuoteTime(quoteDate string) (time.Time, error) {
	s := strings.TrimSpace(quoteDate)
	if s == "" {
		return time.Time{}, fmt.Errorf("%w: quote_date is empty", ErrQuoteIncomplete)
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		// Date-only official mandi quote represents that date's reported session (00:00 UTC).
		return t.UTC(), nil
	}
	return time.Time{}, fmt.Errorf("%w: unsupported quote_date %q (use YYYY-MM-DD or RFC3339)", ErrQuoteIncomplete, quoteDate)
}

func validateQuote(q MandiQuote) (MandiQuote, error) {
	q.Source = strings.TrimSpace(q.Source)
	q.MandiName = strings.TrimSpace(q.MandiName)
	q.State = strings.TrimSpace(q.State)
	q.Crop = strings.TrimSpace(q.Crop)
	q.Grade = strings.TrimSpace(q.Grade)
	if q.Grade == "" {
		q.Grade = "FAQ"
	}
	q.Unit = strings.TrimSpace(q.Unit)
	q.QuoteDate = strings.TrimSpace(q.QuoteDate)

	if q.Source == "" || q.MandiName == "" || q.Crop == "" || q.Unit == "" || q.QuoteDate == "" {
		return MandiQuote{}, fmt.Errorf("%w: source, mandi_name, crop, unit, and quote_date are mandatory", ErrQuoteIncomplete)
	}
	if q.ModalRateInr <= 0 {
		return MandiQuote{}, fmt.Errorf("%w: modal_rate_inr must be > 0", ErrInvalidInput)
	}
	ts, err := ParseQuoteTime(q.QuoteDate)
	if err != nil {
		return MandiQuote{}, err
	}
	q.QuotedAt = ts
	q.ModalRateInr = round2(q.ModalRateInr)
	q.MinRateInr = round2(q.MinRateInr)
	q.MaxRateInr = round2(q.MaxRateInr)
	q.Disclaimer = RateDisclaimer
	return q, nil
}

// LoadRatesCSV loads dated mandi modal rates from a CSV stream.
// Expected header columns: source,mandi_name,state,crop,grade,unit,modal_rate_inr,min_rate_inr,max_rate_inr,quote_date
func LoadRatesCSV(r io.Reader) (*Feed, error) {
	cr := csv.NewReader(r)
	cr.TrimLeadingSpace = true
	records, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("mandi: parse CSV: %w", err)
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("%w: CSV has no data rows", ErrFeedMissing)
	}

	colIdx := make(map[string]int)
	for i, h := range records[0] {
		colIdx[strings.ToLower(strings.TrimSpace(h))] = i
	}
	for _, req := range []string{"source", "mandi_name", "crop", "unit", "modal_rate_inr", "quote_date"} {
		if _, ok := colIdx[req]; !ok {
			return nil, fmt.Errorf("%w: CSV missing required column %q", ErrQuoteIncomplete, req)
		}
	}

	cell := func(row []string, name string) string {
		i, ok := colIdx[name]
		if !ok || i >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[i])
	}
	parseOptFloat := func(s string) float64 {
		if s == "" {
			return 0
		}
		v, _ := strconv.ParseFloat(s, 64)
		return v
	}

	var quotes []MandiQuote
	for lineNo, row := range records[1:] {
		if len(row) == 0 || (len(row) == 1 && strings.TrimSpace(row[0]) == "") {
			continue
		}
		modal, err := strconv.ParseFloat(cell(row, "modal_rate_inr"), 64)
		if err != nil {
			return nil, fmt.Errorf("mandi: CSV line %d invalid modal_rate_inr: %w", lineNo+2, err)
		}
		q, err := validateQuote(MandiQuote{
			Source:       cell(row, "source"),
			MandiName:    cell(row, "mandi_name"),
			State:        cell(row, "state"),
			Crop:         cell(row, "crop"),
			Grade:        cell(row, "grade"),
			Unit:         cell(row, "unit"),
			ModalRateInr: modal,
			MinRateInr:   parseOptFloat(cell(row, "min_rate_inr")),
			MaxRateInr:   parseOptFloat(cell(row, "max_rate_inr")),
			QuoteDate:    cell(row, "quote_date"),
		})
		if err != nil {
			return nil, fmt.Errorf("mandi: CSV line %d: %w", lineNo+2, err)
		}
		quotes = append(quotes, q)
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("%w: no quotes parsed from CSV", ErrFeedMissing)
	}
	return &Feed{Quotes: quotes}, nil
}

// LoadRatesJSON loads dated mandi modal rates from a JSON array or {"quotes": [...]} object.
func LoadRatesJSON(r io.Reader) (*Feed, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return nil, ErrFeedMissing
	}
	var rawQuotes []MandiQuote
	if strings.HasPrefix(trimmed, "[") {
		if err := json.Unmarshal([]byte(trimmed), &rawQuotes); err != nil {
			return nil, fmt.Errorf("mandi: parse JSON array: %w", err)
		}
	} else {
		var wrapper struct {
			Quotes []MandiQuote `json:"quotes"`
		}
		if err := json.Unmarshal([]byte(trimmed), &wrapper); err != nil {
			return nil, fmt.Errorf("mandi: parse JSON object: %w", err)
		}
		rawQuotes = wrapper.Quotes
	}
	if len(rawQuotes) == 0 {
		return nil, ErrFeedMissing
	}
	var quotes []MandiQuote
	for i, rq := range rawQuotes {
		q, err := validateQuote(rq)
		if err != nil {
			return nil, fmt.Errorf("mandi: quote[%d]: %w", i, err)
		}
		quotes = append(quotes, q)
	}
	return &Feed{Quotes: quotes}, nil
}

// LoadRatesFile loads a CSV or JSON mandi feed file from disk.
func LoadRatesFile(path string) (*Feed, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrFeedMissing, err)
	}
	defer f.Close()
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		return LoadRatesJSON(f)
	default:
		return LoadRatesCSV(f)
	}
}

// LookupFreshQuote finds the latest quote matching crop (and optional mandiName & grade)
// and enforces strict freshness (age <= maxAgeHours, default 48h).
// Hard invariant: refuses to quote if feed is missing or stale (>48h); never guesses.
func (f *Feed) LookupFreshQuote(crop, mandiName, grade string, now time.Time, maxAgeHours float64) (MandiQuote, error) {
	if f == nil || len(f.Quotes) == 0 {
		return MandiQuote{}, fmt.Errorf("%w: no official mandi rate feed loaded", ErrFeedMissing)
	}
	if maxAgeHours <= 0 {
		maxAgeHours = DefaultMaxAgeHours
	}
	cropWant := strings.ToLower(strings.TrimSpace(crop))
	mandiWant := strings.ToLower(strings.TrimSpace(mandiName))
	gradeWant := strings.ToLower(strings.TrimSpace(grade))
	if cropWant == "" {
		return MandiQuote{}, fmt.Errorf("%w: crop is required", ErrInvalidInput)
	}

	var matches []MandiQuote
	for _, q := range f.Quotes {
		if strings.ToLower(q.Crop) != cropWant {
			continue
		}
		if mandiWant != "" && !strings.Contains(strings.ToLower(q.MandiName), mandiWant) {
			continue
		}
		if gradeWant != "" && strings.ToLower(q.Grade) != gradeWant {
			continue
		}
		matches = append(matches, q)
	}
	if len(matches) == 0 {
		return MandiQuote{}, fmt.Errorf("%w: no official quote for crop=%q mandi=%q", ErrFeedMissing, crop, mandiName)
	}

	sort.SliceStable(matches, func(i, j int) bool {
		return matches[i].QuotedAt.After(matches[j].QuotedAt)
	})
	latest := matches[0]
	latest, err := validateQuote(latest)
	if err != nil {
		return MandiQuote{}, err
	}

	age := now.UTC().Sub(latest.QuotedAt)
	maxAge := time.Duration(maxAgeHours * float64(time.Hour))
	if age > maxAge {
		return MandiQuote{}, fmt.Errorf(
			"%w: latest quote from %s (%s) is %.1f hours old (quote_date=%s, limit=%.0fh)",
			ErrFeedStale, latest.Source, latest.MandiName, age.Hours(), latest.QuoteDate, maxAgeHours,
		)
	}
	latest.Disclaimer = RateDisclaimer
	return latest, nil
}
