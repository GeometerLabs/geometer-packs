package monitor

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"
)

// ErrUnknownFamily is returned by Config.Thresholds for a family the
// configuration does not define.
var ErrUnknownFamily = errors.New("monitor: unknown strategy family")

// ErrInvalidConfig is wrapped by every configuration validation error.
var ErrInvalidConfig = errors.New("monitor: invalid config")

// SchemaVersion is the configuration schema version Decode accepts.
const SchemaVersion = 1

// DefaultFamily is the name under which Default registers the starting
// thresholds.
const DefaultFamily = "default"

// Duration is a time.Duration written as text, such as "24h" or "90s". A bare
// number is rejected by the decoder instead of being read as nanoseconds.
type Duration time.Duration

// Std returns d as a time.Duration.
func (d Duration) Std() time.Duration { return time.Duration(d) }

// MarshalText writes d as Go duration text.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

// UnmarshalText reads Go duration text.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return fmt.Errorf("%w: duration %q: %v", ErrInvalidConfig, string(text), err)
	}
	*d = Duration(v)
	return nil
}

// Thresholds are the settings of one strategy family: how each monitor
// computes, and where each stage gate and the demotion rules draw their lines.
// The shape is deliberately flat: no pointers, no embedded structs, no
// slices, so strict decoding can prove every field was stated.
type Thresholds struct {
	Parity   ParityConfig   `json:"parity"`
	Drift    DriftConfig    `json:"drift"`
	Costs    CostConfig     `json:"costs"`
	G6       G6             `json:"g6"`
	G7       G7             `json:"g7"`
	G8       G8             `json:"g8"`
	Demotion DemotionConfig `json:"demotion"`
	Tracking TrackingConfig `json:"tracking"`
	Scaling  ScalingConfig  `json:"scaling"`
	// Power configures the power analysis reported, not judged, with G6 to
	// G8 (StagePower).
	Power PowerConfig `json:"power"`
}

// Gates returns the configured stage gates in order G6 to G8.
func (t Thresholds) Gates() []Gate { return []Gate{t.G6, t.G7, t.G8} }

// DefaultThresholds are the starting settings. The reasoning for each value
// is in the package documentation and ADR 0008.
func DefaultThresholds() Thresholds {
	return Thresholds{
		Parity: ParityConfig{
			DecisionTimeTolerance: Duration(0),
			DecisionMatchWindow:   Duration(time.Minute),
			FillTimeTolerance:     Duration(0),
		},
		Drift: DriftConfig{
			PeriodsPerYear:       365,
			MinDays:              14,
			MinReferenceDays:     365,
			BootstrapReplicates:  4000,
			BootstrapBlockDays:   5,
			SharpeSoftQuantile:   0.05,
			SharpeHardQuantile:   0.01,
			CUSUMK:               0.1,
			CUSUMH:               25,
			DrawdownSoftQuantile: 0.95,
			DrawdownHardMultiple: 1.5,
			VolatilityMinRatio:   0.5,
			VolatilityMaxRatio:   1.5,
		},
		Costs: CostConfig{MinFills: 30, AlarmStandardErrors: 3, MinExcessBPS: 0.5, MinFundingPayments: 10},
		G6: G6{
			MinDays: 14, MaxBreaks: 0, MaxUnexplainedDifferences: 0, MaxDriftAlarms: 0,
			MinFills: 30, MaxUnpricedFills: 0, MaxMeanExcessBPS: 2, MaxCostAlarms: 0, MaxNonManualKillTrips: 0,
			MinFidelityOrders: 30, FidelityAlpha: 0.05, SlippageMarginBPS: 1, FillRateMargin: 0.05,
			LatencyMargin: Duration(5 * time.Second), MissedTradesMargin: 0.02,
		},
		G7: G7{
			MinDays: 14, MaxUnresolvedBreaks: 0, MaxDriftAlarms: 0,
			MinFills: 30, MaxUnpricedFills: 0, MaxMeanExcessBPS: 3, MaxCostAlarms: 0,
			MinMatchedOrders: 10, MinMatchShare: 0.8, MaxMeanAdversePriceBPS: 5, MaxSizeRatioDeviation: 0.2,
			MinFidelityOrders: 30, FidelityAlpha: 0.05, SlippageMarginBPS: 5, FillRateMargin: 0.1,
			LatencyMargin: Duration(30 * time.Second), MissedTradesMargin: 0.05,
			MinRegimes: 2, MinRegimeDays: 3,
		},
		G8: G8{
			MinDays: 56, MaxBreaks: 0, MaxDriftAlarms: 0,
			MinFills: 60, MaxUnpricedFills: 0, MaxMeanExcessBPS: 3, MaxCostAlarms: 0,
			LiveSharpeLevel: 0.90, MaxTrackingAlarms: 0,
		},
		Demotion: DemotionConfig{MaxUnresolvedBreakAge: Duration(4 * time.Hour)},
		Tracking: TrackingConfig{
			Level: 0.9, Gamma: 0.005, CalibrationDays: 250, MinCalibrationDays: 30,
			WindowDays: 56, MissSignificance: 0.001, CUSUMK: 0.5, CUSUMH: 8,
		},
		Scaling: ScalingConfig{PeriodsPerYear: 365, GrowthAlpha: 0.05, TargetSharpe: 2, Haircut: 0.5, HaircutAlpha: 0.05},
		// The evaluator's power settings (evaluator.json), with the
		// conventional 5% level and 80% power.
		Power: PowerConfig{TargetSharpe: 1, BaseRate: 0.1, NullPassRate: 0.05, Alpha: 0.05, Power: 0.8, Confidence: 0.95},
	}
}

// Validate checks every section and the relations between them; all problems
// are reported together.
func (t Thresholds) Validate() error {
	var errs []error
	errs = append(errs, t.Parity.Validate(), t.Drift.Validate(), t.Costs.Validate(),
		t.G6.Validate(), t.G7.Validate(), t.G8.Validate(), t.Demotion.Validate(),
		t.Tracking.Validate(), t.Scaling.Validate(), t.Power.Validate())
	// The e-processes and the drift checks annualise alike.
	if t.Scaling.PeriodsPerYear != t.Drift.PeriodsPerYear {
		errs = append(errs, fmt.Errorf("scaling periods_per_year %g differs from drift periods_per_year %g", t.Scaling.PeriodsPerYear, t.Drift.PeriodsPerYear))
	}
	// A gate must not be satisfiable before the monitors it relies on have
	// enough data to speak: the days and fills a gate demands cover the
	// minimums the drift and cost checks need.
	rel := func(gate string, days, fills int) {
		if days < t.Drift.MinDays {
			errs = append(errs, fmt.Errorf("%s min_days %d is below drift min_days %d", gate, days, t.Drift.MinDays))
		}
		if fills < t.Costs.MinFills {
			errs = append(errs, fmt.Errorf("%s min_fills %d is below costs min_fills %d", gate, fills, t.Costs.MinFills))
		}
	}
	rel("g6", t.G6.MinDays, t.G6.MinFills)
	rel("g7", t.G7.MinDays, t.G7.MinFills)
	rel("g8", t.G8.MinDays, t.G8.MinFills)
	return errors.Join(errs...)
}

// Config is the monitor configuration: thresholds per strategy family.
type Config struct {
	// Version is the schema version; it must equal SchemaVersion.
	Version  int                   `json:"version"`
	Families map[string]Thresholds `json:"families"`
}

// Default returns the starting configuration: one family named DefaultFamily
// with DefaultThresholds.
func Default() Config {
	return Config{Version: SchemaVersion, Families: map[string]Thresholds{DefaultFamily: DefaultThresholds()}}
}

// Thresholds returns the settings of a family. An unknown family is an error:
// the configuration must say what applies, and nothing falls back silently.
func (c Config) Thresholds(family string) (Thresholds, error) {
	t, ok := c.Families[family]
	if !ok {
		return Thresholds{}, fmt.Errorf("%w: %q (defined: %s)", ErrUnknownFamily, family, strings.Join(c.familyNames(), ", "))
	}
	return t, nil
}

func (c Config) familyNames() []string {
	names := make([]string, 0, len(c.Families))
	for n := range c.Families {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Validate checks every family; all problems are reported together.
func (c Config) Validate() error {
	var errs []error
	if c.Version != SchemaVersion {
		errs = append(errs, fmt.Errorf("version %d, want %d", c.Version, SchemaVersion))
	}
	if len(c.Families) == 0 {
		errs = append(errs, errors.New("no families defined"))
	}
	for _, n := range c.familyNames() {
		if n == "" || strings.TrimSpace(n) != n || strings.ContainsAny(n, " \t\r\n") {
			errs = append(errs, fmt.Errorf("family name %q must be non-empty without whitespace", n))
		}
		if err := c.Families[n].Validate(); err != nil {
			errs = append(errs, fmt.Errorf("family %q: %w", n, err))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrInvalidConfig, errors.Join(errs...))
}

// rule is one validation constraint and the wording of its failure.
type rule struct {
	name string
	ok   bool
	want string
}

func check(section string, rules ...rule) error {
	var errs []error
	for _, r := range rules {
		if !r.ok {
			errs = append(errs, fmt.Errorf("%s %s: must be %s", section, r.name, r.want))
		}
	}
	return errors.Join(errs...)
}

func inOpen(x, lo, hi float64) bool       { return x > lo && x < hi }
func inHalfOpenLo(x, lo, hi float64) bool { return x > lo && x <= hi }
func inHalfOpenHi(x, lo, hi float64) bool { return x >= lo && x < hi }

// Decode parses and validates a JSON configuration. It is strict on purpose:
// unknown fields, missing fields, null values, wrongly typed values (a bare
// number where a duration needs text) and trailing data are errors, because a
// threshold that is silently absent would decode to zero and could quietly
// loosen a gate.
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

// requireFields checks that raw JSON carries every field of the struct type rt
// (recursively, and through map values) under its exact tag name, and none as
// null. Every exported field must carry a json tag name; the config types are
// kept free of pointers and embedded structs so this check is complete.
func requireFields(rt reflect.Type, raw json.RawMessage, path string) error {
	switch rt.Kind() {
	case reflect.Struct:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return fmt.Errorf("%s: want an object", path)
		}
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if !f.IsExported() || name == "-" {
				continue
			}
			if name == "" {
				return fmt.Errorf("%s.%s: config field without a json name", path, f.Name)
			}
			v, ok := obj[name]
			if !ok {
				return fmt.Errorf("%s.%s: missing (every threshold must be stated explicitly)", path, name)
			}
			if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return fmt.Errorf("%s.%s: must not be null", path, name)
			}
			if err := requireFields(f.Type, v, path+"."+name); err != nil {
				return err
			}
		}
	case reflect.Map:
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(raw, &obj); err != nil {
			return fmt.Errorf("%s: want an object", path)
		}
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if err := requireFields(rt.Elem(), obj[k], path+"["+k+"]"); err != nil {
				return err
			}
		}
	}
	return nil
}
