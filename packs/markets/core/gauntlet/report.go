package gauntlet

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/GeometerLabs/markets/core/validation/gates"
)

// ReportSchema names the report format.
const ReportSchema = "geometer-evaluation-report/1"

// Stages of the gauntlet.
const (
	StageRobustness = "robustness"
	StageSealed     = "sealed_evaluation"
)

// Report is the full record of one evaluation: what was evaluated, under
// which method and thresholds, every run behind the numbers, the numbers, and
// the verdict of each gate. It contains no creation time and no host, so the
// same evaluation always encodes to the same bytes.
type Report struct {
	Schema string `json:"schema"`
	// Build is the evaluator build that produced it.
	Build string `json:"build"`
	Stage string `json:"stage"`

	Version VersionRecord `json:"version"`
	Family  string        `json:"family"`
	// ThresholdsFamily is the family whose thresholds were used, which is the
	// family itself unless it has none of its own.
	ThresholdsFamily string        `json:"thresholds_family"`
	Strategy         *StrategyMeta `json:"strategy,omitempty"`
	Spec             SpecRecord    `json:"spec"`

	Periods    PeriodsRecord    `json:"periods"`
	Settings   SettingsRecord   `json:"settings"`
	Thresholds gates.Thresholds `json:"thresholds"`
	Trials     TrialRecord      `json:"trials"`
	// Seeds are the random seeds used, as decimal strings.
	Seeds map[string]string `json:"seeds"`
	// AssumedTerms lists instruments whose terms came from assumed windows.
	AssumedTerms []string `json:"assumed_terms"`

	Runs    []RunRecord  `json:"runs"`
	Skipped []SkipRecord `json:"skipped_perturbations"`

	Assessment Assessment     `json:"assessment"`
	Holdout    *HoldoutRecord `json:"holdout,omitempty"`
	Gates      []GateRecord   `json:"gates"`
	Verdict    string         `json:"verdict"`

	// Screen is the screen stage's evidence (a screen report only).
	Screen *ScreenRecord `json:"screen,omitempty"`
	// Contribution is what the candidate adds to the reference book and the
	// generic factors, judged with G1 (research reports).
	Contribution *ContributionRecord `json:"contribution,omitempty"`
	// ReferenceBook is the SHA-256 of the reference book the contribution
	// was measured against, because the measure moves with the book.
	ReferenceBook string `json:"reference_book_sha256,omitempty"`
}

// VersionRecord is the version ID and what it was made from.
type VersionRecord struct {
	ID                    string `json:"id"`
	SpecFingerprint       string `json:"spec_fingerprint"`
	FeatureLibraryVersion string `json:"feature_library_version"`
	DataManifest          string `json:"data_manifest"`
	CostModelVersion      string `json:"cost_model_version"`
}

// SpecRecord identifies the spec.
type SpecRecord struct {
	Name                 string  `json:"name"`
	Fingerprint          string  `json:"fingerprint"`
	BehaviourFingerprint string  `json:"behaviour_fingerprint"`
	WarmupDays           int     `json:"warmup_days"`
	Parameters           []Param `json:"parameters"`
	// Complexity is the spec's degrees of freedom against its family's cap,
	// and the penalty it put on the trial count (research upgrade R6).
	Complexity *ComplexityRecord `json:"complexity,omitempty"`
}

// ComplexityRecord is a strategy's complexity budget: its degrees of freedom
// (Complexity), the family's cap, and the uncounted trials each degree is
// taken to stand for, which inflate the deflated Sharpe ratio's N.
type ComplexityRecord struct {
	Complexity
	Cap             int     `json:"cap"`
	TrialsPerDegree float64 `json:"trials_per_degree_of_freedom"`
}

// Param is a parameter of the spec that was perturbed.
type Param struct {
	Path  string `json:"path"`
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// PeriodsRecord states the periods of the evaluation.
type PeriodsRecord struct {
	ResearchStart time.Time `json:"research_start"`
	// RunsFrom is the first day every research run trades: the research start
	// plus the longest warm-up among the baseline and its variants.
	RunsFrom time.Time `json:"runs_from"`
	Seal     time.Time `json:"seal"`
	// HoldoutStart and HoldoutEnd are present in a sealed evaluation only.
	HoldoutStart *time.Time `json:"holdout_start,omitempty"`
	HoldoutEnd   *time.Time `json:"holdout_end,omitempty"`
}

// SettingsRecord states the method's settings.
type SettingsRecord struct {
	Reporting          string    `json:"reporting_asset"`
	LimitsVersion      string    `json:"limits_version"`
	Allocation         string    `json:"allocation"`
	DerivativesBalance string    `json:"derivatives_balance"`
	SpotBalance        string    `json:"spot_balance"`
	SlippageBps        string    `json:"slippage_bps"`
	EquityEvery        string    `json:"equity_every"`
	PeriodsPerYear     int       `json:"periods_per_year"`
	TestDays           int       `json:"walk_forward_test_days"`
	ESSMaxLag          int       `json:"ess_max_lag"`
	Replicates         int       `json:"bootstrap_replicates"`
	MeanBlockDays      float64   `json:"bootstrap_mean_block_days"`
	PBOPartitions      int       `json:"pbo_partitions"`
	RegimesVersion     string    `json:"regimes_version"`
	Factors            []float64 `json:"perturbation_factors"`
	CostFactor         float64   `json:"cost_factor"`

	// The bootstrap's block mode and, in auto mode, the range the
	// Politis-White length is held to.
	BlockMode    string  `json:"bootstrap_block_mode"`
	MinBlockDays float64 `json:"bootstrap_min_block_days"`
	MaxBlockDays float64 `json:"bootstrap_max_block_days"`
	// G2's combinatorial purged cross-validation.
	CPCVGroups      int `json:"cpcv_groups"`
	CPCVTestGroups  int `json:"cpcv_test_groups"`
	CPCVPurgeDays   int `json:"cpcv_purge_days"`
	CPCVEmbargoDays int `json:"cpcv_embargo_days"`
	// EquivalenceTolerance folds scale-equivalent columns before ranking.
	EquivalenceTolerance float64 `json:"equivalence_tolerance"`
	// G3's benchmarks, null suite and haircut.
	BenchmarkInstrument   string    `json:"benchmark_instrument"`
	NullSuiteMaxSize      int       `json:"null_suite_max_size"`
	NullSuiteMeanHoldDays float64   `json:"null_suite_mean_hold_days"`
	HaircutCorrelations   []float64 `json:"haircut_correlations"`
	HaircutSimulations    int       `json:"haircut_simulations"`
	// The power analysis: the target Sharpe ratio, the base rate of real
	// strategies, the null suite's pass rate and G2's MinTRL confidence.
	PowerTargetSharpe float64 `json:"power_target_sharpe"`
	PowerBaseRate     float64 `json:"power_base_rate"`
	NullPassRate      float64 `json:"null_pass_rate"`
	PowerConfidence   float64 `json:"power_confidence"`
	// MinBacktestTargetSharpe is the Sharpe ratio at which the minimum
	// backtest length caps a family's trials at admission.
	MinBacktestTargetSharpe float64 `json:"min_backtest_target_sharpe"`
}

// TrialRecord states how the selection bias was accounted for.
type TrialRecord struct {
	TrialContext
	// FromLedger is the number of distinct specs the evaluator has seen in
	// the family; Claimed is the number of variants the client says the
	// hypothesis explored. N is the larger of the two and CellTrials, and at least 1.
	FromLedger int `json:"from_ledger"`
	Claimed    int `json:"claimed_variants"`
	// CellKey and CellTrials are the research side's behaviour-archive cell
	// and the trials counted there, when it named one. N is also at least
	// CellTrials: a cell elite is a maximum over its cell's trials.
	CellKey    string `json:"cell_key,omitempty"`
	CellTrials int    `json:"cell_trials,omitempty"`
	// PriorTrials names the earlier trials whose daily returns went into PBO.
	PriorTrials []string `json:"prior_trials"`
	// PriorTruncated is true when more earlier trials existed than the limit.
	PriorTruncated bool `json:"prior_truncated"`
}

// RunRecord is one backtest.
type RunRecord struct {
	Role   string `json:"role"`
	Digest string `json:"digest"`
	// SpecFingerprint is the fingerprint of the spec the run used.
	SpecFingerprint string     `json:"spec_fingerprint"`
	From            time.Time  `json:"from"`
	To              time.Time  `json:"to"`
	Summary         RunSummary `json:"summary"`
	Days            []string   `json:"days"`
	Returns         []float64  `json:"returns"`
	PnL             []float64  `json:"pnl"`
	// Transform names the replay transform an audit, control or stress run
	// read the data through, with its parameters and seed; Shocks the venue
	// shocks a stress run imposed. Runs on the stored data have neither.
	Transform *TransformRecord `json:"transform,omitempty"`
	Shocks    []ShockRecord    `json:"shocks,omitempty"`
	// Stopped is present when the drawdown limit stopped the run: the
	// strategy was flattened then and traded no more (ADR 0044), so the
	// run's later days are cash, not the strategy.
	Stopped *StopRecord `json:"stopped,omitempty"`
}

// StopRecord states where a run was stopped by the strategy's drawdown limit:
// the time, the cause (the gate's refusal code), and the equity, high-water
// mark and permitted fall at that moment, as decimal strings.
type StopRecord struct {
	At            time.Time `json:"at"`
	Cause         string    `json:"cause"`
	Equity        string    `json:"equity"`
	HighWaterMark string    `json:"high_water_mark"`
	Limit         string    `json:"limit"`
}

// TransformRecord identifies a replay transform: its versioned name, its
// parameters and its seed (in decimal), and the steps of a composed one.
type TransformRecord struct {
	Name   string            `json:"name"`
	Params map[string]string `json:"params,omitempty"`
	Seed   string            `json:"seed,omitempty"`
	Steps  []TransformRecord `json:"steps,omitempty"`
}

// ShockRecord is a venue shock a stress run imposed.
type ShockRecord struct {
	Kind     string    `json:"kind"`
	At       time.Time `json:"at"`
	Until    time.Time `json:"until,omitzero"`
	Fraction string    `json:"fraction,omitempty"`
}

// RunSummary carries the headline numbers of a run.
type RunSummary struct {
	StartEquity  string  `json:"start_equity"`
	EndEquity    string  `json:"end_equity"`
	Return       float64 `json:"return"`
	SharpeAnnual float64 `json:"sharpe_annual"`
	MaxDrawdown  float64 `json:"max_drawdown"`
	Fills        int     `json:"fills"`
	Decisions    int     `json:"decisions"`
	Refusals     int     `json:"refusals"`
	Fees         string  `json:"fees"`
	Funding      string  `json:"funding"`
	Breaks       int     `json:"breaks"`
	Ruined       bool    `json:"ruined"`
}

// SkipRecord is a perturbation that was not made, and why.
type SkipRecord struct {
	Path   string  `json:"path"`
	Factor float64 `json:"factor"`
	Reason string  `json:"reason"`
}

// HoldoutRecord is the sealed stage's G5 evidence.
type HoldoutRecord struct {
	HoldoutResult
	// OnlineFDR is the look's online false-discovery accounting: its p-value,
	// its test level and the noise of the research side's answer.
	OnlineFDR *OnlineFDRRecord `json:"online_fdr,omitempty"`
	// Regimes counts the holdout's days by regime: which markets it saw, in
	// aggregate. It holds no result by regime, so it says nothing of how the
	// strategy did in each.
	Regimes *RegimeCoverage `json:"regimes,omitempty"`
}

// GateRecord is one gate's verdict.
type GateRecord struct {
	Gate    string         `json:"gate"`
	Passed  bool           `json:"passed"`
	Reasons []gates.Reason `json:"reasons"`
	Waived  []string       `json:"waived,omitempty"`
}

// Gate converts a gates.Result.
func Gate(r gates.Result) GateRecord {
	reasons := r.Reasons
	if reasons == nil {
		reasons = []gates.Reason{}
	}
	return GateRecord{Gate: string(r.Gate), Passed: r.Passed, Reasons: reasons, Waived: r.Waived}
}

// Encode writes v in the canonical encoding used for reports: one JSON
// value, object keys sorted by byte order at every level, no whitespace, no
// HTML escaping, numbers exactly as the standard encoder writes them. A value
// the encoder cannot represent (NaN, infinity) is an error, never a gap.
func Encode(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("gauntlet: encoding: %w", err)
	}
	return Canonicalize(raw)
}

// Canonicalize rewrites JSON text into the canonical encoding. Numbers keep
// their text, so an encoded report decodes and re-encodes to the same bytes.
func Canonicalize(data []byte) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var tree any
	if err := dec.Decode(&tree); err != nil {
		return nil, fmt.Errorf("gauntlet: canonicalising: %w", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("gauntlet: canonicalising: trailing data after the JSON value")
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(tree); err != nil { // maps encode with sorted keys
		return nil, fmt.Errorf("gauntlet: canonicalising: %w", err)
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

// ReportSum is the SHA-256 of a report's canonical bytes, in hex: the name a
// report is stored under.
func ReportSum(canonical []byte) string {
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:])
}

// ReportID is the identifier a report's hash gives it.
func ReportID(sum string) string { return "reports/" + sum }

// ReportBytes encodes a report canonically and returns the bytes and their hash.
func ReportBytes(r Report) (canonical []byte, sum string, err error) {
	r.Schema = ReportSchema
	canonical, err = Encode(r)
	if err != nil {
		return nil, "", err
	}
	return canonical, ReportSum(canonical), nil
}

// CheckReport verifies that data is a canonical report whose hash is sum.
func CheckReport(data []byte, sum string) error {
	again, err := Canonicalize(data)
	if err != nil {
		return err
	}
	if !bytes.Equal(again, data) {
		return errors.New("gauntlet: the report is not in canonical form")
	}
	if got := ReportSum(data); got != sum {
		return fmt.Errorf("gauntlet: the report hashes to %s, not %s", got, sum)
	}
	var head struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal(data, &head); err != nil || head.Schema != ReportSchema {
		return fmt.Errorf("gauntlet: not a %s report", ReportSchema)
	}
	return nil
}
