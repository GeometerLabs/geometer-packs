// Package layercheck enforces architecture layer rules across Geometer Go
// repositories and industry domain packs: Go import and call restrictions,
// file-extension restrictions, and optional Python import rules, with a
// baseline that can only shrink.
//
// Each repository or domain pack supplies its own JSON rule file via
// `--rules <rules.json>` (see tools/layercheck/rules/ for Commerce, Markets,
// and geometer-packs presets).
//
// Rule evaluation (Config.Check) works purely on plain in-memory data;
// go list and git discovery live in load.go.
package layercheck

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// Config is the content of rules.json.
type Config struct {
	ModulePrefix string          `json:"module_prefix"`
	Go           []GoRule        `json:"go"`
	Files        []FileRule      `json:"files"`
	Python       []PythonRule    `json:"python"`
	Baseline     []BaselineEntry `json:"baseline"`
}

// GoRule constrains the packages matching Packages. Every other field is
// optional. AllowInternal and AllowThirdParty are pointers because a present
// but empty list ("allow nothing") differs from an absent one ("no limit").
type GoRule struct {
	Name            string    `json:"name"`
	Packages        []string  `json:"packages"`
	DenyStd         []string  `json:"deny_std"`
	AllowInternal   *[]string `json:"allow_internal"`
	DenyInternal    []string  `json:"deny_internal"`
	AllowThirdParty *[]string `json:"allow_third_party"`
	DenyCalls       []string  `json:"deny_calls"`
	IsolateSiblings string    `json:"isolate_siblings"`
}

// FileRule forbids file extensions under a directory.
type FileRule struct {
	Name    string   `json:"name"`
	Under   string   `json:"under"`
	Except  []string `json:"except"`
	DenyExt []string `json:"deny_ext"`
}

// PythonRule forbids Python imports in .py files under a directory.
type PythonRule struct {
	Name        string   `json:"name"`
	Under       string   `json:"under"`
	DenyImports []string `json:"deny_imports"`
}

// BaselineEntry accepts one known violation until it is fixed.
type BaselineEntry struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

// LoadConfig reads and validates a rules file.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c, err := ParseConfig(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// ParseConfig decodes and validates rules. Unknown fields are rejected so a
// misspelt rule key cannot silently disable a check.
func ParseConfig(data []byte) (*Config, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var c Config
	if err := dec.Decode(&c); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("unexpected data after the top-level object")
	}
	return &c, c.validate()
}

func (c *Config) validate() error {
	if c.ModulePrefix == "" || strings.HasSuffix(c.ModulePrefix, "/") {
		return fmt.Errorf("module_prefix must be set and must not end with /")
	}
	for _, r := range c.Go {
		if r.Name == "" || len(r.Packages) == 0 {
			return fmt.Errorf("go rule %q: name and packages are required", r.Name)
		}
		pats := slices.Concat(r.Packages, r.DenyStd, r.DenyInternal, deref(r.AllowInternal))
		if r.IsolateSiblings != "" {
			pats = append(pats, r.IsolateSiblings)
		}
		for _, p := range pats {
			if !validPattern(p) {
				return fmt.Errorf("go rule %q: bad pattern %q", r.Name, p)
			}
		}
		for _, d := range r.DenyCalls {
			if i := strings.LastIndex(d, "."); i <= 0 || i == len(d)-1 {
				return fmt.Errorf("go rule %q: deny_calls entry %q must look like pkg.Func", r.Name, d)
			}
		}
	}
	for _, r := range c.Files {
		if r.Name == "" || r.Under == "" || len(r.DenyExt) == 0 {
			return fmt.Errorf("file rule %q: name, under and deny_ext are required", r.Name)
		}
	}
	for _, r := range c.Python {
		if r.Name == "" || r.Under == "" || len(r.DenyImports) == 0 {
			return fmt.Errorf("python rule %q: name, under and deny_imports are required", r.Name)
		}
	}
	for _, b := range c.Baseline {
		if b.ID == "" || b.Reason == "" {
			return fmt.Errorf("baseline entries need an id and a reason (got %+v)", b)
		}
	}
	return nil
}

func deref(p *[]string) []string {
	if p == nil {
		return nil
	}
	return *p
}

// Match reports whether the repo-relative path (or stdlib import path)
// matches pattern. A pattern is a slash-separated path where "*" matches
// exactly one segment and a trailing "/..." (or a lone "...") also matches
// everything below, so "core/..." matches "core" and "core/a/b".
func Match(pattern, path string) bool {
	pat := strings.Split(pattern, "/")
	below := pat[len(pat)-1] == "..."
	if below {
		pat = pat[:len(pat)-1]
	}
	segs := strings.Split(path, "/")
	if len(segs) < len(pat) || (!below && len(segs) != len(pat)) {
		return false
	}
	for i, p := range pat {
		if p != "*" && p != segs[i] {
			return false
		}
	}
	return true
}

// MatchAny reports whether path matches at least one pattern.
func MatchAny(patterns []string, path string) bool {
	for _, p := range patterns {
		if Match(p, path) {
			return true
		}
	}
	return false
}

// validPattern rejects empty segments and "..." anywhere but at the end.
func validPattern(p string) bool {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if s == "" || (s == "..." && i != len(segs)-1) {
			return false
		}
	}
	return true
}
