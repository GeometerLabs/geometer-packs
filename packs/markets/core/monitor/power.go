package monitor

import (
	"fmt"
	"math"

	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// Power, track-record length and the probability that a version is real, on
// the stage records (research upgrade V5).
//
// The gauntlet reports these for G2 to G4 (core/gauntlet power.go); the stage
// gates report them on the record they judge, from the same functions
// (core/validation/overfit power.go) under the same normal law of the Sharpe
// estimator with the record's own skew and kurtosis. They are reported, never
// judged: no gate reads Evidence.Power, and a missing one fails nothing. What
// each stage's figure is a test of:
//
//   - G6 and G7 judge no Sharpe ratio (14 days cannot tell a Sharpe ratio of 1
//     from 0). Their figure reads the record as the one-sided test of no edge,
//     SR <= 0 at level Alpha: how likely 14 days of a real edge are to show
//     one, and how many days it would take.
//   - G8 judges that the live Sharpe interval's upper end is not below the
//     evaluation's lower bound B. In the normal approximation that passes
//     when the observed ratio is at least B - z((1+L)/2) se, L the interval's
//     level: SharpeCritical(B, ..., alpha = (1+L)/2). The test asks "is live
//     significantly worse?", so its size is large and P(real | pass) stays
//     near the base rate: a G8 pass is evidence of no damage, not of edge.
//     MinTRL and DaysForPower are against B.
//
// The P(real | pass) false-positive rate is the larger of the test's size and
// the null suite's pass rate, as for G2 to G4.

// PowerConfig configures the power analysis reported with the stage gates.
// The base rate, the null pass rate and the target should be the evaluator's
// (evaluator.json "power"), so that a version's G2 to G8 figures are read
// against the same prior.
type PowerConfig struct {
	// TargetSharpe is the annualised Sharpe ratio of the real edge the power
	// is computed against.
	TargetSharpe float64 `json:"target_sharpe"`
	// BaseRate is the prior share of real strategies among those tested, and
	// NullPassRate the null suite's measured pass rate.
	BaseRate     float64 `json:"base_rate"`
	NullPassRate float64 `json:"null_pass_rate"`
	// Alpha is the level of G6's and G7's test of no edge and of the test
	// DaysForPower is stated for; Power the power it is stated for.
	Alpha float64 `json:"alpha"`
	Power float64 `json:"power"`
	// Confidence is the confidence of the minimum track record length.
	Confidence float64 `json:"confidence"`
}

// Validate implements part of Thresholds.Validate.
func (c PowerConfig) Validate() error {
	return check("power",
		rule{"target_sharpe", finite(c.TargetSharpe) && c.TargetSharpe > 0, "positive and finite"},
		rule{"base_rate", finite(c.BaseRate) && inOpen(c.BaseRate, 0, 1), "in (0, 1)"},
		rule{"null_pass_rate", finite(c.NullPassRate) && inHalfOpenHi(c.NullPassRate, 0, 1), "in [0, 1)"},
		rule{"alpha", finite(c.Alpha) && inOpen(c.Alpha, 0, 0.5), "in (0, 0.5)"},
		rule{"power", finite(c.Power) && inOpen(c.Power, 0, 1), "in (0, 1)"},
		rule{"confidence", finite(c.Confidence) && inOpen(c.Confidence, 0.5, 1), "in (0.5, 1)"},
	)
}

// PowerReport is one stage record's Sharpe test seen as a test with a size and
// a power. Sharpe ratios are annualised.
type PowerReport struct {
	Gate GateID `json:"gate"`
	// Test says which Sharpe ratio is tested against what.
	Test         string  `json:"test"`
	Observations int     `json:"observations"`
	TargetSharpe float64 `json:"target_sharpe"`
	BaseRate     float64 `json:"base_rate"`
	NullPassRate float64 `json:"null_pass_rate"`
	// ObservedSharpe is the record's Sharpe ratio, and CriticalSharpe the one
	// it must reach for the test to pass.
	ObservedSharpe float64 `json:"observed_sharpe"`
	CriticalSharpe float64 `json:"critical_sharpe"`
	// Power is the chance the test passes a version whose true Sharpe ratio
	// is the target, Size the chance it passes one with none.
	Power float64 `json:"power"`
	Size  float64 `json:"size"`
	// ProbabilityReal is P(real | pass) by Bayes' rule from the base rate,
	// Power and the larger of Size and the null pass rate.
	ProbabilityReal float64 `json:"probability_real"`
	// MinTrackRecordDays is how many days of returns like these show a
	// Sharpe ratio above the test's benchmark at Confidence (MinTRL); missing,
	// with Note, when the observed ratio does not exceed the benchmark.
	MinTrackRecordDays *float64 `json:"min_track_record_days,omitempty"`
	// DaysForPower is how many days the one-sided test against the benchmark
	// at Alpha needs to reach Power against the target (SharpeTestLength);
	// missing, with Note, when the target does not exceed the benchmark.
	DaysForPower *float64 `json:"days_for_power,omitempty"`
	Note         string   `json:"note,omitempty"`
}

// PowerInput is the record StagePower reads.
type PowerInput struct {
	Gate GateID
	// Returns are the record's daily returns.
	Returns []float64
	// Bound is G8's: the evaluation's lower bound on the annualised Sharpe
	// ratio, and Level the live interval's two-sided level. G6 and G7 leave
	// them unset.
	Bound *float64
	Level float64
}

// StagePower states, for a stage record, its Sharpe test's power against the
// target, its size, the probability that a version which passes it is real,
// the minimum track record length at the observed ratio and the record length
// the test needs for the configured power (see the comment at the top of
// this file for what each stage's test is). periodsPerYear annualises
// (Drift.PeriodsPerYear). What cannot be computed is left at zero, or out,
// with a Note; the report is never an error, since nothing is judged on it.
func StagePower(in PowerInput, cfg PowerConfig, periodsPerYear float64) PowerReport {
	r := PowerReport{Gate: in.Gate, Observations: len(in.Returns), TargetSharpe: cfg.TargetSharpe, BaseRate: cfg.BaseRate, NullPassRate: cfg.NullPassRate}
	scale := math.Sqrt(periodsPerYear)
	var bench, alpha float64
	switch in.Gate {
	case IDG6, IDG7:
		r.Test = "the record's Sharpe ratio above zero at level alpha: the gate judges no Sharpe ratio; this is what the record could tell"
		bench, alpha = 0, cfg.Alpha
	case IDG8:
		r.Test = "live Sharpe interval's upper end at least the evaluation's lower bound: the Sharpe ratio against that bound, passing unless significantly below it"
		if in.Bound == nil || !finite(*in.Bound) {
			r.Note = "the evaluation has no lower bound on the Sharpe ratio"
			return r
		}
		if !inOpen(in.Level, 0, 1) {
			r.Note = fmt.Sprintf("the live interval's level %g is not in (0, 1)", in.Level)
			return r
		}
		bench, alpha = *in.Bound/scale, (1+in.Level)/2
	default:
		r.Note = fmt.Sprintf("gate %q has no stage record", in.Gate)
		return r
	}
	if !(periodsPerYear > 0) || !finite(periodsPerYear) {
		r.Note = "periods per year must be positive"
		return r
	}
	s, err := overfit.Summarize(in.Returns)
	if err != nil {
		r.Note = err.Error()
		return r
	}
	r.ObservedSharpe = s.Sharpe * scale
	crit, err := overfit.SharpeCritical(bench, s.N, s.Skew, s.Kurtosis, alpha)
	if err != nil {
		r.Note = err.Error()
		return r
	}
	r.CriticalSharpe = crit * scale
	tau := cfg.TargetSharpe / scale
	if r.Power, err = overfit.SharpeExceedProbability(tau, crit, s.N, s.Skew, s.Kurtosis); err != nil {
		r.Note = err.Error()
		return r
	}
	if r.Size, err = overfit.SharpeExceedProbability(0, crit, s.N, s.Skew, s.Kurtosis); err != nil {
		r.Note = err.Error()
		return r
	}
	if p, err := overfit.ProbabilityReal(cfg.BaseRate, r.Power, math.Max(r.Size, cfg.NullPassRate)); err == nil {
		r.ProbabilityReal = p
	}
	var notes []string
	if l, err := overfit.MinTrackRecordLength(s.Sharpe, bench, s.Skew, s.Kurtosis, cfg.Confidence); err == nil && finite(l) {
		r.MinTrackRecordDays = &l
	} else {
		notes = append(notes, fmt.Sprintf("the observed Sharpe ratio %.3g does not exceed the benchmark %.3g, so no track record is long enough", r.ObservedSharpe, bench*scale))
	}
	if l, err := overfit.SharpeTestLength(tau, bench, s.Skew, s.Kurtosis, cfg.Alpha, cfg.Power); err == nil && finite(l) {
		r.DaysForPower = &l
	} else {
		notes = append(notes, fmt.Sprintf("the target Sharpe ratio %.3g does not exceed the benchmark %.3g, so no record reaches the power", cfg.TargetSharpe, bench*scale))
	}
	for i, n := range notes {
		if i > 0 {
			r.Note += "; "
		}
		r.Note += n
	}
	return r
}
