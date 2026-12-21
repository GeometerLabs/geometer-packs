// Package desk implements the Official Letter & Document Checklist Desk (W3.2 / T24).
//
// Design principles:
//   - Only curated, versioned, dated checklists loaded from disk are served.
//   - Unknown or unverified schemes are refused cleanly rather than inventing rules.
//   - Pre-visit checks flag missing mandatory documents BEFORE a citizen travels.
//   - Formal letters preserve user-supplied names, account numbers, and references verbatim,
//     render in English + local language (plain text and printable A4 HTML), and always carry
//     the explicit disclaimer: "Checklist and draft only — the issuing office decides eligibility."
//   - Uploaded document photos are wiped from disk and SQLite immediately after extraction.
//   - Token follow-up reminders fire at most once per token when overdue (crash/restart safe),
//     and STOP deletes active reminders permanently.
package desk

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// DisclaimerEN is required on every pre-visit summary and formal letter draft.
const DisclaimerEN = "Checklist and draft only — the issuing office decides eligibility."

// DisclaimersByLang holds localized disclaimers; English is always rendered alongside local language.
var DisclaimersByLang = map[string]string{
	"en": DisclaimerEN,
	"hi": "केवल दस्तावेज़ सूची और पत्र प्रारूप — पात्रता का निर्णय संबंधित कार्यालय ही करता है।",
	"kn": "ದಾಖಲೆ ಪಟ್ಟಿ ಮತ್ತು ಕರಡು ಪತ್ರ ಮಾತ್ರ — ಅರ್ಹತೆಯನ್ನು ಸಂಬಂಧಿತ ಕಚೇರಿಯೇ ನಿರ್ಧರಿಸುತ್ತದೆ.",
	"ml": "രേഖാ പട്ടികയും അപേക്ഷാ കരടും മാത്രം — യോഗ്യത തീരുമാനിക്കുന്നത് ബന്ധപ്പെട്ട ഓഫീസാണ്.",
}

// SupportedLanguages lists the languages the desk speaks.
var SupportedLanguages = []string{"en", "hi", "kn", "ml"}

// ErrUnknownScheme is returned when a requested office/scheme is not in the verified checklist registry.
var ErrUnknownScheme = errors.New("unknown or unverified scheme")

// UnknownSchemeError provides a structured refusal without inventing rules.
type UnknownSchemeError struct {
	Query     string
	Available []string
}

func (e *UnknownSchemeError) Error() string {
	return fmt.Sprintf("%s: %q is not in the verified checklist registry; refusing to invent rules", ErrUnknownScheme.Error(), e.Query)
}

func (e *UnknownSchemeError) Unwrap() error {
	return ErrUnknownScheme
}

// RequiredDoc describes a single document required for an office errand.
type RequiredDoc struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	Names     map[string]string `json:"names,omitempty"`
	Mandatory bool              `json:"mandatory"`
	Notes     string            `json:"notes,omitempty"`
	NotesI18n map[string]string `json:"notes_i18n,omitempty"`
}

// LocalizedName returns the document name in lang, falling back to English Name.
func (d RequiredDoc) LocalizedName(lang string) string {
	if d.Names != nil {
		if v := strings.TrimSpace(d.Names[lang]); v != "" {
			return v
		}
	}
	return d.Name
}

// LocalizedNotes returns the document notes in lang, falling back to English Notes.
func (d RequiredDoc) LocalizedNotes(lang string) string {
	if d.NotesI18n != nil {
		if v := strings.TrimSpace(d.NotesI18n[lang]); v != "" {
			return v
		}
	}
	return d.Notes
}

// LetterTemplate holds clean, structured letter templates in English and local languages.
type LetterTemplate struct {
	Subject           map[string]string `json:"subject"`
	Salutation        map[string]string `json:"salutation"`
	Body              map[string]string `json:"body"`
	Closing           map[string]string `json:"closing"`
	EscalationSubject map[string]string `json:"escalation_subject,omitempty"`
	EscalationBody    map[string]string `json:"escalation_body,omitempty"`
}

// Checklist is a versioned, dated official office/scheme checklist loaded from JSON.
type Checklist struct {
	ID               string            `json:"id"`
	Version          string            `json:"version"`
	Title            string            `json:"title"`
	Titles           map[string]string `json:"titles,omitempty"`
	State            string            `json:"state"`
	Office           string            `json:"office"`
	Offices          map[string]string `json:"offices,omitempty"`
	SourceURL        string            `json:"source_url"`
	LastVerifiedDate string            `json:"last_verified_date"`
	Keywords         []string          `json:"keywords,omitempty"`
	RequiredDocs     []RequiredDoc     `json:"required_docs"`
	RequiredFields   []string          `json:"required_fields,omitempty"`
	LetterTemplate   LetterTemplate    `json:"letter_template"`
	SHA256           string            `json:"sha256,omitempty"`
}

// LocalizedTitle returns the checklist title in lang, falling back to Title.
func (c *Checklist) LocalizedTitle(lang string) string {
	if c.Titles != nil {
		if v := strings.TrimSpace(c.Titles[lang]); v != "" {
			return v
		}
	}
	return c.Title
}

// LocalizedOffice returns the office name in lang, falling back to Office.
func (c *Checklist) LocalizedOffice(lang string) string {
	if c.Offices != nil {
		if v := strings.TrimSpace(c.Offices[lang]); v != "" {
			return v
		}
	}
	return c.Office
}

// ValidateChecklist enforces that a checklist is complete, dated, and cites an official source URL.
func ValidateChecklist(c *Checklist) error {
	if c == nil {
		return errors.New("checklist is nil")
	}
	var problems []string
	if strings.TrimSpace(c.ID) == "" {
		problems = append(problems, "missing id")
	}
	if strings.TrimSpace(c.Version) == "" {
		problems = append(problems, "missing version")
	}
	if strings.TrimSpace(c.Title) == "" {
		problems = append(problems, "missing title")
	}
	if strings.TrimSpace(c.State) == "" {
		problems = append(problems, "missing state")
	}
	if strings.TrimSpace(c.Office) == "" {
		problems = append(problems, "missing office")
	}
	src := strings.TrimSpace(c.SourceURL)
	if src == "" || (!strings.HasPrefix(src, "https://") && !strings.HasPrefix(src, "http://")) {
		problems = append(problems, "source_url must start with https:// or http://")
	}
	if _, err := time.Parse("2006-01-02", strings.TrimSpace(c.LastVerifiedDate)); err != nil {
		problems = append(problems, "last_verified_date must be YYYY-MM-DD")
	}
	if len(c.RequiredDocs) == 0 {
		problems = append(problems, "required_docs must contain at least one document")
	}
	seenDocs := map[string]bool{}
	for i, d := range c.RequiredDocs {
		id := strings.TrimSpace(d.ID)
		if id == "" {
			problems = append(problems, fmt.Sprintf("required_docs[%d] missing id", i))
			continue
		}
		if seenDocs[id] {
			problems = append(problems, fmt.Sprintf("duplicate required_docs id %q", id))
		}
		seenDocs[id] = true
		if strings.TrimSpace(d.Name) == "" {
			problems = append(problems, fmt.Sprintf("required_docs[%d] missing name", i))
		}
	}
	if strings.TrimSpace(c.LetterTemplate.Subject["en"]) == "" {
		problems = append(problems, "letter_template.subject.en is required")
	}
	if strings.TrimSpace(c.LetterTemplate.Body["en"]) == "" {
		problems = append(problems, "letter_template.body.en is required")
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid checklist %q: %s", c.ID, strings.Join(problems, "; "))
	}
	return nil
}

// Registry holds all verified checklists loaded at startup.
type Registry struct {
	byID  map[string]*Checklist
	order []*Checklist
}

// NewRegistry builds a validated checklist registry from a slice of checklists.
func NewRegistry(items []*Checklist) (*Registry, error) {
	r := &Registry{byID: make(map[string]*Checklist, len(items))}
	for _, item := range items {
		if err := ValidateChecklist(item); err != nil {
			return nil, err
		}
		if _, exists := r.byID[item.ID]; exists {
			return nil, fmt.Errorf("duplicate checklist id %q", item.ID)
		}
		clone := *item
		if clone.SHA256 == "" {
			clone.SHA256 = digestChecklist(&clone)
		}
		r.byID[clone.ID] = &clone
		r.order = append(r.order, &clone)
	}
	sort.Slice(r.order, func(i, j int) bool { return r.order[i].ID < r.order[j].ID })
	return r, nil
}

// LoadRegistryDir reads all *.json checklist files in dir and validates every one.
func LoadRegistryDir(dir string) (*Registry, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading checklists dir %q: %w", dir, err)
	}
	var items []*Checklist
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		full := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("reading checklist %q: %w", full, err)
		}
		var c Checklist
		if err := json.Unmarshal(raw, &c); err != nil {
			return nil, fmt.Errorf("parsing checklist %q: %w", full, err)
		}
		sum := sha256.Sum256(raw)
		c.SHA256 = hex.EncodeToString(sum[:])
		items = append(items, &c)
	}
	if len(items) == 0 {
		return nil, fmt.Errorf("no checklist JSON files found in %q", dir)
	}
	return NewRegistry(items)
}

func digestChecklist(c *Checklist) string {
	copyC := *c
	copyC.SHA256 = ""
	raw, _ := json.Marshal(copyC)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// List returns all verified checklists in deterministic ID order.
func (r *Registry) List() []*Checklist {
	out := make([]*Checklist, len(r.order))
	copy(out, r.order)
	return out
}

// IDs returns all verified checklist IDs in sorted order.
func (r *Registry) IDs() []string {
	out := make([]string, len(r.order))
	for i, c := range r.order {
		out[i] = c.ID
	}
	return out
}

// Get returns a checklist by exact ID, or UnknownSchemeError if not found.
func (r *Registry) Get(id string) (*Checklist, error) {
	trimmed := strings.TrimSpace(id)
	if c, ok := r.byID[trimmed]; ok {
		return c, nil
	}
	return nil, &UnknownSchemeError{Query: trimmed, Available: r.IDs()}
}

// Resolve matches a checklist by exact ID, exact title, or explicit keyword match.
// If no verified checklist matches unambiguously, it strictly refuses with UnknownSchemeError
// rather than guessing or inventing rules for an unknown scheme.
func (r *Registry) Resolve(query string) (*Checklist, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, &UnknownSchemeError{Query: query, Available: r.IDs()}
	}
	if c, ok := r.byID[q]; ok {
		return c, nil
	}
	lower := strings.ToLower(q)
	// Exact ID case-insensitive match
	for _, c := range r.order {
		if strings.ToLower(c.ID) == lower {
			return c, nil
		}
	}
	// Exact title match (any language)
	for _, c := range r.order {
		if strings.ToLower(c.Title) == lower {
			return c, nil
		}
		for _, t := range c.Titles {
			if strings.ToLower(strings.TrimSpace(t)) == lower {
				return c, nil
			}
		}
	}
	// Deterministic keyword scoring: require an explicit keyword match.
	type scored struct {
		c     *Checklist
		score int
	}
	var matches []scored
	for _, c := range r.order {
		score := 0
		for _, kw := range c.Keywords {
			k := strings.ToLower(strings.TrimSpace(kw))
			if k == "" {
				continue
			}
			if lower == k {
				score += 10
			} else if strings.Contains(lower, k) {
				score += len([]rune(k))
			}
		}
		if score > 0 {
			matches = append(matches, scored{c: c, score: score})
		}
	}
	if len(matches) == 0 {
		return nil, &UnknownSchemeError{Query: q, Available: r.IDs()}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].c.ID < matches[j].c.ID
	})
	// If top two tie with identical score, refuse rather than guessing wrong office.
	if len(matches) > 1 && matches[0].score == matches[1].score {
		return nil, &UnknownSchemeError{Query: q, Available: r.IDs()}
	}
	return matches[0].c, nil
}
