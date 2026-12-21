package gauntlet

import (
	"math"

	"github.com/GeometerLabs/markets/core/holdout"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

// G5 as a rationed test (ADR 0017). Besides the G5 thresholds, the holdout's
// one-sided p-value for "the Sharpe ratio is above zero" must be at most the
// test level the online false-discovery account gave the look; and the
// research side is told a pass or fail judged on a holdout Sharpe ratio moved
// by Laplace noise, never the Sharpe ratio or the true verdict.

// CodeHoldoutPValueAboveTestLevel: the holdout's p-value was above the
// look's online-FDR test level.
const CodeHoldoutPValueAboveTestLevel gates.Code = "holdout_p_value_above_test_level"

// OnlineFDRRecord is the sealed stage's account of the look in a report.
type OnlineFDRRecord struct {
	// Test is the holdout's Sharpe test (absent, with Note, when the holdout
	// cannot give a p-value).
	Test *holdout.SharpeTest `json:"test,omitempty"`
	Note string              `json:"note,omitempty"`
	// TestLevel is the level the account gave this look; Look is the look's
	// number in its account (t in LORD++).
	TestLevel float64 `json:"test_level"`
	Look      int     `json:"look"`
	// The account's settings.
	TargetFDR     float64 `json:"target_fdr"`
	InitialWealth float64 `json:"initial_wealth"`
	Horizon       int     `json:"horizon"`
	MinLevel      float64 `json:"min_level"`
	// Noise is how the research side's answer was made.
	Noise NoiseRecord `json:"noise"`
}

// NoiseRecord states the noise of the research side's G5 answer.
type NoiseRecord struct {
	Seed  uint64  `json:"seed"`
	Scale float64 `json:"scale"`
	// Derivation names how the evaluator made the seed from the version ID.
	// Empty is the older public rule, Seed(versionID, "g5-noise"); a record
	// that names a derivation was made under a key the record does not hold.
	Derivation string `json:"derivation,omitempty"`
	// Draw is the Laplace draw added to the holdout's annualised Sharpe
	// ratio, and ResearchPassed what the research side was told.
	Draw           float64 `json:"draw"`
	ResearchPassed bool    `json:"research_passed"`
}

// JudgeHoldoutOnline judges G5 with the online-FDR requirement: the G5
// thresholds as JudgeHoldout has them, and the p-value at most level. A
// missing p-value fails as missing.
func JudgeHoldoutOnline(t gates.Thresholds, m gates.Metrics, test *holdout.SharpeTest, level float64) gates.Result {
	r := JudgeHoldout(t, m)
	switch {
	case test == nil || !finiteNumber(test.P):
		r.Reasons = append(r.Reasons, gates.Reason{Gate: gates.IDG5, Code: gates.CodeMetricMissing, Metric: "holdout_p_value", Op: gates.OpAtMost, Threshold: level})
	case !(test.P <= level):
		r.Reasons = append(r.Reasons, gates.Reason{Gate: gates.IDG5, Code: CodeHoldoutPValueAboveTestLevel, Metric: "holdout_p_value", Op: gates.OpAtMost, Threshold: level, Observed: test.P})
	}
	r.Passed = len(r.Reasons) == 0
	return r
}

// NoisedHoldoutPassed is the G5 answer the research side gets: G5 judged as
// JudgeHoldoutOnline judges it, but on the holdout's annualised Sharpe ratio
// plus one Laplace draw of the given scale from the seed, with the p-value
// recomputed at the moved Sharpe ratio (same length, skew and kurtosis). This
// is the threshold comparison of the reusable holdout (Dwork et al. 2015): an
// answer near the boundary is a coin the research side cannot see, and a
// retry of the same version asks with the same seed and gets the same answer.
func NoisedHoldoutPassed(t gates.Thresholds, ho HoldoutResult, test *holdout.SharpeTest, level float64, seed uint64, scale float64) (passed bool, draw float64) {
	draw = holdout.Laplace(seed, scale)
	m := ho.Metrics
	if m.HoldoutSharpe != nil {
		moved := *m.HoldoutSharpe + draw
		m.HoldoutSharpe = &moved
	}
	var moved *holdout.SharpeTest
	if test != nil {
		sr := test.Sharpe + draw/math.Sqrt(PeriodsPerYear)
		if p, err := holdout.PValueAt(sr, test.Observations, test.Skew, test.Kurtosis); err == nil {
			moved = &holdout.SharpeTest{P: p, Sharpe: sr, Skew: test.Skew, Kurtosis: test.Kurtosis, Observations: test.Observations}
		}
	}
	return JudgeHoldoutOnline(t, m, moved, level).Passed, draw
}
