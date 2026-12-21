// From dedun/core/risk/config.go, 5 Dec 2026; changes: module path renamed.

package risk

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/GeometerLabs/markets/core/money"
)

// SchemaVersion is the configuration schema version Decode accepts.
const SchemaVersion = 1

// ErrUnknownScope is returned by Config.Resolve for a venue, account or
// strategy the configuration does not declare. Lookups fail rather than
// default: a deployment lists every scope it trades, with an empty override
// ({}) where the defaults apply unchanged.
var ErrUnknownScope = errors.New("risk: unknown scope")

// Config is a versioned set of limits: the defaults plus overrides per venue,
// account and strategy. It round-trips through JSON.
//
//	{
//	  "schema": 1,
//	  "version": "limits-2026-10-13",
//	  "reporting_asset": "USD",
//	  "defaults":   { ...every limit the plan numbers, see DefaultLimits... },
//	  "venues":     { "binance":  { "order": { "max_notional": "25000" } } },
//	  "accounts":   { "main":     { "account": { "max_gross_leverage": "3" } } },
//	  "strategies": { "funding":   { "strategy": { "max_daily_loss": "0.015" } } }
//	}
//
// An override is a partial limits object holding only the keys it changes.
// For one order the effective limits are the defaults, then the venue's
// override, then the account's, then the strategy's; a later key replaces an
// earlier one. Overrides are free to loosen a default: configuration is data,
// reviewed and versioned like code, and Version is carried on every Approved
// so a decision can be traced to the numbers that admitted it.
type Config struct {
	// Schema is the configuration schema version; it must equal SchemaVersion.
	Schema int `json:"schema"`
	// Version names this set of limits. It is free text, such as a date or a
	// content hash, and appears in every Approved.
	Version string `json:"version"`
	// ReportingAsset is the asset every absolute amount in the limits and in
	// State is expressed in.
	ReportingAsset money.Asset `json:"reporting_asset"`
	Defaults       Limits      `json:"defaults"`

	Venues     map[string]json.RawMessage `json:"venues,omitempty"`
	Accounts   map[string]json.RawMessage `json:"accounts,omitempty"`
	Strategies map[string]json.RawMessage `json:"strategies,omitempty"`
}

// Selector names the scopes one gate serves.
type Selector struct {
	Venue    string
	Account  string
	Strategy string
}

// DefaultConfig returns a configuration holding only DefaultLimits. It
// declares no scope, so no gate can be built from it until the deployment adds
// its venues, accounts and strategies.
func DefaultConfig(version string, reporting money.Asset) Config {
	return Config{Schema: SchemaVersion, Version: version, ReportingAsset: reporting, Defaults: DefaultLimits()}
}

// Resolve returns the limits in force for a selector: the defaults overlaid
// with the venue, account and strategy overrides, in that order. An
// undeclared scope is ErrUnknownScope.
func (c Config) Resolve(sel Selector) (Limits, error) {
	out := c.Defaults.clone()
	for _, step := range []struct {
		kind, name string
		set        map[string]json.RawMessage
	}{
		{"venue", sel.Venue, c.Venues},
		{"account", sel.Account, c.Accounts},
		{"strategy", sel.Strategy, c.Strategies},
	} {
		raw, ok := step.set[step.name]
		if !ok {
			return Limits{}, fmt.Errorf("%w: %s %q is not declared in limits %q", ErrUnknownScope, step.kind, step.name, c.Version)
		}
		var err error
		if out, err = applyOverride(out, raw); err != nil {
			return Limits{}, fmt.Errorf("%s %q: %w", step.kind, step.name, err)
		}
	}
	if err := out.Validate(); err != nil {
		return Limits{}, err
	}
	return out, nil
}

// Gate builds the gate for a selector from the resolved limits.
func (c Config) Gate(sel Selector) (Gate, error) {
	l, err := c.Resolve(sel)
	if err != nil {
		return Gate{}, err
	}
	return NewGate(c.Version, c.ReportingAsset, l)
}

// Validate checks the schema, the names, the defaults and that every override
// applies cleanly to the defaults; all problems are reported together.
func (c Config) Validate() error {
	var errs []error
	if c.Schema != SchemaVersion {
		errs = append(errs, fmt.Errorf("schema %d, want %d", c.Schema, SchemaVersion))
	}
	if !plainName(c.Version) {
		errs = append(errs, fmt.Errorf("version %q must be non-empty without whitespace", c.Version))
	}
	if err := c.ReportingAsset.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("reporting_asset: %w", err))
	}
	if err := c.Defaults.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("defaults: %w", err))
	}
	for _, set := range []struct {
		kind string
		m    map[string]json.RawMessage
	}{{"venues", c.Venues}, {"accounts", c.Accounts}, {"strategies", c.Strategies}} {
		for _, name := range sortedKeys(set.m) {
			if !plainName(name) {
				errs = append(errs, fmt.Errorf("%s: name %q must be non-empty without whitespace", set.kind, name))
				continue
			}
			l, err := applyOverride(c.Defaults.clone(), set.m[name])
			if err == nil {
				err = l.Validate()
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("%s[%q]: %w", set.kind, name, err))
			}
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalidConfig, errors.Join(errs...))
}

// Decode parses and validates a JSON configuration. It is strict on purpose:
// unknown fields, a missing default, a null anywhere, a value of the wrong
// type (decimals are JSON strings) and trailing data are errors, because a
// limit that is silently absent would decode to zero and could quietly loosen
// the gate. Overrides may omit keys, but not name unknown ones.
func Decode(data []byte) (Config, error) {
	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if rest := bytes.TrimSpace(data[dec.InputOffset():]); len(rest) != 0 {
		return Config{}, fmt.Errorf("%w: trailing data after the configuration object", ErrInvalidConfig)
	}
	if err := rejectNull(data, "config"); err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := requireFields(reflect.TypeOf(cfg), data, "config"); err != nil {
		return Config{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Encode returns the canonical JSON form of a validated configuration
// (indented; map keys sorted by encoding/json).
func (c Config) Encode() ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return json.MarshalIndent(c, "", "  ")
}

// applyOverride overlays the keys present in raw onto base, which must be a
// private copy. encoding/json leaves absent keys alone, so only what the
// override names changes; DisallowUnknownFields rejects any other key.
func applyOverride(base Limits, raw json.RawMessage) (Limits, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Limits{}, fmt.Errorf("%w: an override must be a JSON object", ErrInvalidConfig)
	}
	if err := rejectNull(trimmed, "override"); err != nil {
		return Limits{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&base); err != nil {
		return Limits{}, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
	}
	if rest := bytes.TrimSpace(trimmed[dec.InputOffset():]); len(rest) != 0 {
		return Limits{}, fmt.Errorf("%w: trailing data after the override object", ErrInvalidConfig)
	}
	return base, nil
}

// isScalar reports whether t decodes itself from a JSON scalar, as decimal.Decimal
// and Duration do, so it has no fields to require.
func isScalar(t reflect.Type) bool {
	p := reflect.PointerTo(t)
	return p.Implements(reflect.TypeFor[json.Unmarshaler]()) || p.Implements(reflect.TypeFor[encoding.TextUnmarshaler]())
}

func plainName(s string) bool {
	return s != "" && strings.TrimSpace(s) == s && !strings.ContainsAny(s, " \t\r\n")
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// rejectNull fails if raw JSON holds a null anywhere. A null would decode to
// the zero value, or to "unset", without anyone having said so.
func rejectNull(raw []byte, path string) error {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	return walkNull(v, path)
}

func walkNull(v any, path string) error {
	switch t := v.(type) {
	case nil:
		return fmt.Errorf("%s: must not be null", path)
	case map[string]any:
		for _, k := range sortedKeys(t) {
			if err := walkNull(t[k], path+"."+k); err != nil {
				return err
			}
		}
	case []any:
		for i, e := range t {
			if err := walkNull(e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

// requireFields checks that raw JSON carries every field of the struct type rt
// (recursively) under its exact tag name, except fields tagged omitempty, which
// are optional limits with no default. A present optional pointer to a struct
// must itself be complete. Override maps are not descended into: an override
// is partial by design.
func requireFields(rt reflect.Type, raw json.RawMessage, path string) error {
	for rt.Kind() == reflect.Pointer {
		rt = rt.Elem()
	}
	if rt.Kind() != reflect.Struct || isScalar(rt) {
		return nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return fmt.Errorf("%s: want an object", path)
	}
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		tag := strings.Split(f.Tag.Get("json"), ",")
		name := tag[0]
		if !f.IsExported() || name == "" || name == "-" {
			continue
		}
		optional := len(tag) > 1 && tag[1] == "omitempty"
		v, ok := obj[name]
		if !ok {
			if optional {
				continue
			}
			return fmt.Errorf("%s.%s: missing (a limit the plan numbers must be stated explicitly, never defaulted by omission)", path, name)
		}
		if f.Type.Kind() == reflect.Map {
			continue
		}
		if err := requireFields(f.Type, v, path+"."+name); err != nil {
			return err
		}
	}
	return nil
}
