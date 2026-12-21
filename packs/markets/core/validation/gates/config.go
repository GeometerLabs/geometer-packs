package gates

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strings"
)

// ErrUnknownFamily is returned by Config.Thresholds for a family the
// configuration does not define.
var ErrUnknownFamily = errors.New("gates: unknown strategy family")

// SchemaVersion is the configuration schema version Decode accepts.
const SchemaVersion = 1

// DefaultFamily is the name under which Default registers the starting
// thresholds.
const DefaultFamily = "default"

// G0 holds the static gate's complexity budget (research upgrade R6). G0 is
// not a Gate here: it judges the spec, not Metrics, and its checks run in
// spec.CheckG0 and spec.CheckComplexity. Its settings live with the other
// gates' because they are per family.
type G0 struct {
	// MaxComplexity is the most degrees of freedom (spec.MeasureComplexity:
	// parameters + features + nesting depth) a spec of the family may have.
	MaxComplexity int `json:"max_complexity"`
	// TrialsPerDegree is how many uncounted trials each degree of freedom
	// stands for: the deflated Sharpe ratio's trial count N becomes
	// ceil(N * (1 + TrialsPerDegree * degrees of freedom)), so a spec with
	// more room to have been tuned is deflated harder. 0 turns the penalty
	// off.
	TrialsPerDegree float64 `json:"trials_per_degree_of_freedom"`
}

// G1 holds the evidence-gate thresholds.
type G1 struct {
	// MinExpectancy: net expectancy per trade must be strictly above it.
	MinExpectancy float64 `json:"min_expectancy"`
	// MinTrades and MinIndependentBets: at least one of the two must be reached.
	MinTrades          int     `json:"min_trades"`
	MinIndependentBets float64 `json:"min_independent_bets"`
}

// G2 holds the walk-forward thresholds.
type G2 struct {
	// MinPositiveFoldShare: the share of folds with out-of-sample net Sharpe
	// strictly above 0 must be at least this fraction.
	MinPositiveFoldShare float64 `json:"min_positive_fold_share"`
	// MinPooledSharpe: pooled out-of-sample Sharpe, annualised, at least this.
	MinPooledSharpe float64 `json:"min_pooled_sharpe"`
	// CPCVPathQuantile is the lower-tail level (0.1 is the 10th percentile)
	// of the combinatorial purged cross-validation path Sharpe ratios whose
	// value, annualised, must be strictly above MinCPCVPathSharpe.
	CPCVPathQuantile  float64 `json:"cpcv_path_quantile"`
	MinCPCVPathSharpe float64 `json:"min_cpcv_path_sharpe"`
}

// G3 holds the selection-bias thresholds.
type G3 struct {
	MinDSR float64 `json:"min_dsr"`
	MaxPBO float64 `json:"max_pbo"`
	// MaxSPAPValue bounds Hansen's SPA p-value (consistent) against every
	// benchmark, and MaxStepMPValue the strategy's Romano-Wolf StepM adjusted
	// p-value against every benchmark: at most these.
	MaxSPAPValue   float64 `json:"max_spa_pvalue"`
	MaxStepMPValue float64 `json:"max_stepm_pvalue"`
	// MaxBHYPValue bounds the Harvey-Liu BHY-adjusted p-value at the most
	// conservative assumed correlation: at most this.
	MaxBHYPValue float64 `json:"max_bhy_pvalue"`
	// MinTStat: the t-statistic of the mean daily return must be strictly
	// above it (Harvey, Liu and Zhu 2016 argue for 3).
	MinTStat float64 `json:"min_t_stat"`
}

// G4 holds the robustness thresholds.
type G4 struct {
	// ParameterPerturbation is the fraction parameters must have been moved by
	// (0.2 is plus and minus 20%); MinParameterRetention is the fraction of the
	// Sharpe every perturbed rerun must keep.
	ParameterPerturbation float64 `json:"parameter_perturbation"`
	MinParameterRetention float64 `json:"min_parameter_retention"`
	// CostFactor is the cost multiple that must have been tested, and
	// MinNetPnLAtCostFactor the strict lower bound of net P&L there.
	CostFactor            float64 `json:"cost_factor"`
	MinNetPnLAtCostFactor float64 `json:"min_net_pnl_at_cost_factor"`
	// BootstrapQuantile is the lower-tail level (0.05 is the 5th percentile)
	// whose bootstrap Sharpe must be strictly above MinBootstrapSharpe.
	BootstrapQuantile  float64 `json:"bootstrap_quantile"`
	MinBootstrapSharpe float64 `json:"min_bootstrap_sharpe"`
	// MaxRegimeShare and MaxMonthShare bound the largest regime's and the
	// largest calendar month's share of total net P&L.
	MaxRegimeShare float64 `json:"max_regime_share"`
	MaxMonthShare  float64 `json:"max_month_share"`
	// MinPerturbedRetention is the fraction of the Sharpe the strategy must
	// keep on perturbed data (small noise on prices, its times shifted): the
	// memorisation audit's check that the edge is not the exact path of
	// history.
	MinPerturbedRetention float64 `json:"min_perturbed_retention"`
	// MaxRandomWalkSharpe bounds the mean Sharpe on random-walk data
	// calibrated to the real series: the edge must vanish when there is no
	// path to find it in.
	MaxRandomWalkSharpe float64 `json:"max_random_walk_sharpe"`
	// MinNegativeControls is how many negative-control runs (block-shuffled
	// days, sign-flipped moves) must have been made, and MaxNegativeControlP
	// the largest rank p-value of the real Sharpe among them that passes. It
	// must be at least 1/(MinNegativeControls+1), the smallest p-value that
	// many controls can give, or no strategy could pass.
	MinNegativeControls int     `json:"min_negative_controls"`
	MaxNegativeControlP float64 `json:"max_negative_control_p"`
}

// G5 holds the holdout thresholds.
type G5 struct {
	// MinHoldoutSharpe: holdout Sharpe must be strictly above it.
	MinHoldoutSharpe float64 `json:"min_holdout_sharpe"`
	// RequireInsideInterval requires the holdout Sharpe to lie within the
	// walk-forward interval at IntervalLevel.
	RequireInsideInterval bool    `json:"require_inside_interval"`
	IntervalLevel         float64 `json:"interval_level"`
}

// Thresholds are the gate settings of one strategy family.
type Thresholds struct {
	G0 G0 `json:"g0"`
	G1 G1 `json:"g1"`
	G2 G2 `json:"g2"`
	G3 G3 `json:"g3"`
	G4 G4 `json:"g4"`
	G5 G5 `json:"g5"`
}

// Gates returns the five configured gates in order G1 to G5.
func (t Thresholds) Gates() []Gate { return []Gate{t.G1, t.G2, t.G3, t.G4, t.G5} }

// DefaultThresholds are the starting thresholds of the gauntlet.
func DefaultThresholds() Thresholds {
	return Thresholds{
		G0: G0{MaxComplexity: 30, TrialsPerDegree: 1},
		G1: G1{MinExpectancy: 0, MinTrades: 200, MinIndependentBets: 30},
		G2: G2{MinPositiveFoldShare: 0.70, MinPooledSharpe: 0.8, CPCVPathQuantile: 0.10, MinCPCVPathSharpe: 0},
		G3: G3{MinDSR: 0.95, MaxPBO: 0.25, MaxSPAPValue: 0.05, MaxStepMPValue: 0.05, MaxBHYPValue: 0.05, MinTStat: 3},
		G4: G4{
			ParameterPerturbation: 0.20, MinParameterRetention: 0.70,
			CostFactor: 2, MinNetPnLAtCostFactor: 0,
			BootstrapQuantile: 0.05, MinBootstrapSharpe: 0,
			MaxRegimeShare: 0.60, MaxMonthShare: 0.30,
			MinPerturbedRetention: 0.5, MaxRandomWalkSharpe: 1.0,
			MinNegativeControls: 9, MaxNegativeControlP: 0.1,
		},
		G5: G5{MinHoldoutSharpe: 0, RequireInsideInterval: true, IntervalLevel: 0.90},
	}
}

// Config is the gate configuration: thresholds per strategy family.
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
		names := make([]string, 0, len(c.Families))
		for n := range c.Families {
			names = append(names, n)
		}
		sort.Strings(names)
		return Thresholds{}, fmt.Errorf("%w: %q (defined: %s)", ErrUnknownFamily, family, strings.Join(names, ", "))
	}
	return t, nil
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
	names := make([]string, 0, len(c.Families))
	for n := range c.Families {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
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

// Validate checks every gate of the family; all problems are reported together.
func (t Thresholds) Validate() error {
	errs := []error{t.G0.Validate()}
	for _, g := range t.Gates() {
		if err := g.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// rule is one validation constraint and the wording of its failure.
type rule struct {
	name string
	ok   bool
	want string
}

func check(gate ID, rules ...rule) error {
	var errs []error
	for _, r := range rules {
		if !r.ok {
			errs = append(errs, fmt.Errorf("%s %s: must be %s", gate, r.name, r.want))
		}
	}
	return errors.Join(errs...)
}

func isFinite(xs ...float64) bool {
	for _, x := range xs {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

func inOpen(x, lo, hi float64) bool       { return x > lo && x < hi }
func inHalfOpenLo(x, lo, hi float64) bool { return x > lo && x <= hi }
func inHalfOpenHi(x, lo, hi float64) bool { return x >= lo && x < hi }

// idG0 names the static gate in validation messages; the gate's ID proper
// belongs to core/gauntlet.
const idG0 ID = "G0"

// Validate checks the complexity budget.
func (g G0) Validate() error {
	return check(idG0,
		rule{"max_complexity", g.MaxComplexity >= 1, "at least 1"},
		rule{"trials_per_degree_of_freedom", isFinite(g.TrialsPerDegree) && g.TrialsPerDegree >= 0, "finite and not negative"},
	)
}

// Validate implements Gate.
func (g G1) Validate() error {
	return check(IDG1,
		rule{"min_expectancy", isFinite(g.MinExpectancy), "finite"},
		rule{"min_trades", g.MinTrades >= 1, "at least 1"},
		rule{"min_independent_bets", isFinite(g.MinIndependentBets) && g.MinIndependentBets > 0, "positive and finite"},
	)
}

// Validate implements Gate.
func (g G2) Validate() error {
	return check(IDG2,
		rule{"min_positive_fold_share", isFinite(g.MinPositiveFoldShare) && inHalfOpenLo(g.MinPositiveFoldShare, 0, 1), "in (0, 1]"},
		rule{"min_pooled_sharpe", isFinite(g.MinPooledSharpe), "finite"},
		rule{"cpcv_path_quantile", isFinite(g.CPCVPathQuantile) && inHalfOpenLo(g.CPCVPathQuantile, 0, 0.5), "in (0, 0.5]"},
		rule{"min_cpcv_path_sharpe", isFinite(g.MinCPCVPathSharpe), "finite"},
	)
}

// Validate implements Gate.
func (g G3) Validate() error {
	return check(IDG3,
		rule{"min_dsr", isFinite(g.MinDSR) && inHalfOpenLo(g.MinDSR, 0, 1), "in (0, 1]"},
		rule{"max_pbo", isFinite(g.MaxPBO) && inHalfOpenHi(g.MaxPBO, 0, 1), "in [0, 1)"},
		rule{"max_spa_pvalue", isFinite(g.MaxSPAPValue) && inHalfOpenLo(g.MaxSPAPValue, 0, 1), "in (0, 1]"},
		rule{"max_stepm_pvalue", isFinite(g.MaxStepMPValue) && inHalfOpenLo(g.MaxStepMPValue, 0, 1), "in (0, 1]"},
		rule{"max_bhy_pvalue", isFinite(g.MaxBHYPValue) && inHalfOpenLo(g.MaxBHYPValue, 0, 1), "in (0, 1]"},
		rule{"min_t_stat", isFinite(g.MinTStat) && g.MinTStat >= 0, "finite and not negative"},
	)
}

// Validate implements Gate.
func (g G4) Validate() error {
	return check(IDG4,
		rule{"parameter_perturbation", isFinite(g.ParameterPerturbation) && inOpen(g.ParameterPerturbation, 0, 1), "in (0, 1)"},
		rule{"min_parameter_retention", isFinite(g.MinParameterRetention) && inHalfOpenLo(g.MinParameterRetention, 0, 1), "in (0, 1]"},
		rule{"cost_factor", isFinite(g.CostFactor) && g.CostFactor >= 1, "at least 1"},
		rule{"min_net_pnl_at_cost_factor", isFinite(g.MinNetPnLAtCostFactor), "finite"},
		rule{"bootstrap_quantile", isFinite(g.BootstrapQuantile) && inHalfOpenLo(g.BootstrapQuantile, 0, 0.5), "in (0, 0.5]"},
		rule{"min_bootstrap_sharpe", isFinite(g.MinBootstrapSharpe), "finite"},
		rule{"max_regime_share", isFinite(g.MaxRegimeShare) && inHalfOpenLo(g.MaxRegimeShare, 0, 1), "in (0, 1]"},
		rule{"max_month_share", isFinite(g.MaxMonthShare) && inHalfOpenLo(g.MaxMonthShare, 0, 1), "in (0, 1]"},
		rule{"min_perturbed_retention", isFinite(g.MinPerturbedRetention) && inHalfOpenLo(g.MinPerturbedRetention, 0, 1), "in (0, 1]"},
		rule{"max_random_walk_sharpe", isFinite(g.MaxRandomWalkSharpe), "finite"},
		rule{"min_negative_controls", g.MinNegativeControls >= 1, "at least 1"},
		rule{"max_negative_control_p", isFinite(g.MaxNegativeControlP) && inOpen(g.MaxNegativeControlP, 0, 1) &&
			g.MaxNegativeControlP*float64(g.MinNegativeControls+1) >= 1, "in (0, 1) and at least 1/(min_negative_controls+1)"},
	)
}

// Validate implements Gate.
func (g G5) Validate() error {
	return check(IDG5,
		rule{"min_holdout_sharpe", isFinite(g.MinHoldoutSharpe), "finite"},
		rule{"interval_level", isFinite(g.IntervalLevel) && inOpen(g.IntervalLevel, 0, 1), "in (0, 1)"},
	)
}

// Decode parses and validates a JSON configuration. It is strict on purpose:
// unknown fields, missing fields, null values and trailing data are errors,
// because a threshold that is silently absent would decode to zero and could
// quietly loosen a gate.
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
// null.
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
			if !f.IsExported() || name == "" || name == "-" {
				continue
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
