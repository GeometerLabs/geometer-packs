package gauntlet

import (
	"fmt"
	"math"

	"github.com/GeometerLabs/markets/core/validation/gates"
	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// PowerSettings configures the power analysis of G2 to G4 (research upgrade
// V5).
type PowerSettings struct {
	// TargetSharpe is the annualised Sharpe ratio of the real edge the power
	// is computed against.
	TargetSharpe float64
	// BaseRate is the prior share of real strategies among those submitted,
	// and NullPassRate the null suite's measured pass rate, the gauntlet's
	// false-positive rate as observed: P(real) takes the larger of it and a
	// gate's own size as that gate's false-positive rate.
	BaseRate     float64
	NullPassRate float64
	// Confidence is the confidence of G2's minimum track record length (G3
	// and G4 use their own levels).
	Confidence float64
}

// PowerResult is the power analysis reported with G2 to G4. G5 stays a pass
// or a fail with nothing else, so it has none.
type PowerResult struct {
	TargetSharpe float64     `json:"target_sharpe"`
	BaseRate     float64     `json:"base_rate"`
	NullPassRate float64     `json:"null_pass_rate"`
	Gates        []GatePower `json:"gates"`
}

// GatePower is one gate's Sharpe test seen as a test with a size and a power.
type GatePower struct {
	Gate string `json:"gate"`
	// Test says which Sharpe ratio the gate judges and against what.
	Test         string `json:"test"`
	Observations int    `json:"observations"`
	// CriticalSharpe is the annualised Sharpe ratio the observed one must
	// reach for the gate's test to pass (in the normal approximation).
	CriticalSharpe float64 `json:"critical_sharpe"`
	// Power is the chance the test passes a strategy whose true annualised
	// Sharpe ratio is the target; Size the chance it passes one with none.
	Power float64 `json:"power"`
	Size  float64 `json:"size"`
	// ProbabilityReal is P(real | pass) by Bayes' rule from the base rate,
	// Power and the larger of Size and the null pass rate.
	ProbabilityReal float64 `json:"probability_real"`
	// MinTrackRecordDays is how many days of returns like these the gate's
	// test needs to pass at its confidence; missing (with Note) when the
	// observed Sharpe ratio does not exceed the gate's benchmark, for which no
	// length is enough.
	MinTrackRecordDays *float64 `json:"min_track_record_days,omitempty"`
	Note               string   `json:"note,omitempty"`
}

// assessPower states, for G2, G3 and G4, how much the gate's Sharpe test can
// say on this much data: its power against the target Sharpe ratio, its size,
// the minimum track record length at the observed Sharpe ratio, and the
// probability that a strategy that passes it is real (core/validation/overfit
// power.go). Each gate is read as a one-sided test of a Sharpe ratio under the
// normal approximation with the returns' own skew and kurtosis:
//
//   - G2: the pooled out-of-sample Sharpe ratio must reach min_pooled_sharpe,
//     a fixed hurdle rather than a significance level; MinTRL at the
//     configured confidence.
//   - G3: the deflated Sharpe ratio must reach min_dsr: a PSR test of the
//     baseline's Sharpe ratio against SR0, the best of N strategies with no
//     edge, at level 1 - min_dsr.
//   - G4: the bootstrap's lower quantile must be above min_bootstrap_sharpe:
//     about a test against that value at the quantile's level (the bootstrap
//     also allows for autocorrelation, which this reading does not).
//
// These are reported, not judged; they make plain that a gate run on two or
// three years of daily data has little power against modest Sharpe ratios.
func (a *Assessment) assessPower(in Input) {
	set := in.Power
	if !(set.TargetSharpe > 0) {
		return
	}
	scale := math.Sqrt(PeriodsPerYear)
	tau := set.TargetSharpe / scale
	out := &PowerResult{TargetSharpe: set.TargetSharpe, BaseRate: set.BaseRate, NullPassRate: set.NullPassRate}
	th := in.Thresholds
	add := func(gate gates.ID, test string, returns []float64, bench, alpha, confidence float64, fixed bool) {
		g := GatePower{Gate: string(gate), Test: test, Observations: len(returns)}
		defer func() { out.Gates = append(out.Gates, g) }()
		s, err := overfit.Summarize(returns)
		if err != nil {
			g.Note = err.Error()
			return
		}
		crit := bench
		if !fixed {
			if crit, err = overfit.SharpeCritical(bench, s.N, s.Skew, s.Kurtosis, alpha); err != nil {
				g.Note = err.Error()
				return
			}
		}
		g.CriticalSharpe = crit * scale
		if g.Power, err = overfit.SharpeExceedProbability(tau, crit, s.N, s.Skew, s.Kurtosis); err != nil {
			g.Note = err.Error()
			return
		}
		g.Size, _ = overfit.SharpeExceedProbability(0, crit, s.N, s.Skew, s.Kurtosis)
		if set.BaseRate > 0 && set.BaseRate < 1 {
			if p, err := overfit.ProbabilityReal(set.BaseRate, g.Power, math.Max(g.Size, set.NullPassRate)); err == nil {
				g.ProbabilityReal = p
			}
		}
		if l, err := overfit.MinTrackRecordLength(s.Sharpe, bench, s.Skew, s.Kurtosis, confidence); err == nil {
			g.MinTrackRecordDays = &l
		} else {
			g.Note = fmt.Sprintf("the observed Sharpe ratio %.3g does not exceed the gate's benchmark %.3g (annualised), so no track record is long enough", s.Sharpe*scale, bench*scale)
		}
	}
	add(gates.IDG2, "pooled out-of-sample Sharpe ratio at least min_pooled_sharpe", a.Pooled, th.G2.MinPooledSharpe/scale, 0, set.Confidence, true)
	if d := a.Deflation; d != nil {
		add(gates.IDG3, "deflated Sharpe ratio at least min_dsr: the Sharpe ratio against SR0 at level 1 - min_dsr", in.Baseline.Series.Returns, d.SR0, 1-th.G3.MinDSR, th.G3.MinDSR, false)
	} else {
		out.Gates = append(out.Gates, GatePower{Gate: string(gates.IDG3), Test: "deflated Sharpe ratio", Observations: in.Baseline.Series.Len(), Note: "the deflated Sharpe ratio could not be computed"})
	}
	q := th.G4.BootstrapQuantile
	add(gates.IDG4, "bootstrap Sharpe quantile above min_bootstrap_sharpe: the Sharpe ratio against it at the quantile's level", in.Baseline.Series.Returns, th.G4.MinBootstrapSharpe/scale, q, 1-q, false)
	a.Power = out
}
