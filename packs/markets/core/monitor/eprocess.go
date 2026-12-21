package monitor

import (
	"fmt"
	"math"
)

// ScalingConfig sets the anytime-valid capital scaling of a live version: the
// growth e-process whose crossings allow the capital cap to double, and the
// haircut e-process whose crossing asks for demotion. See Scale.
type ScalingConfig struct {
	// PeriodsPerYear converts TargetSharpe into a daily figure. It must equal
	// the drift section's.
	PeriodsPerYear float64 `json:"periods_per_year"`
	// GrowthAlpha is the level of the growth test: the e-process crosses at
	// 1 / GrowthAlpha, and the chance that a version with no edge ever earns
	// a doubling, however often it is looked at, is at most GrowthAlpha per
	// doubling.
	GrowthAlpha float64 `json:"growth_alpha"`
	// TargetSharpe is the annualised Sharpe ratio the mixture is tuned to: the
	// scale of its half-normal mixing distribution over betting fractions is
	// TargetSharpe / sqrt(PeriodsPerYear), a daily Sharpe ratio. Evidence
	// accumulates fastest for an edge near it; validity does not depend on it.
	TargetSharpe float64 `json:"target_sharpe"`
	// Haircut is the share h of the expected return the live record must keep:
	// the haircut e-process tests "live mean >= h x expected mean" and asks for
	// demotion when it crosses 1 / HaircutAlpha.
	Haircut      float64 `json:"haircut"`
	HaircutAlpha float64 `json:"haircut_alpha"`
}

// Validate implements part of Thresholds.Validate.
func (c ScalingConfig) Validate() error {
	return check("scaling",
		rule{"periods_per_year", finite(c.PeriodsPerYear) && c.PeriodsPerYear > 0, "positive and finite"},
		rule{"growth_alpha", finite(c.GrowthAlpha) && inOpen(c.GrowthAlpha, 0, 0.5), "in (0, 0.5)"},
		rule{"target_sharpe", finite(c.TargetSharpe) && c.TargetSharpe > 0, "positive and finite"},
		rule{"haircut", finite(c.Haircut) && c.Haircut >= 0 && c.Haircut <= 1, "in [0, 1]"},
		rule{"haircut_alpha", finite(c.HaircutAlpha) && inOpen(c.HaircutAlpha, 0, 0.5), "in (0, 0.5)"},
	)
}

// rho is the precision of the mixing distribution, in standardised days: the
// reciprocal of the squared daily target Sharpe ratio.
func (c ScalingConfig) rho() float64 {
	daily := c.TargetSharpe / math.Sqrt(c.PeriodsPerYear)
	return 1 / (daily * daily)
}

// EProcess is the state of one one-sided normal-mixture e-process over the
// live days, restarted after each crossing. It is plain data, so a service
// can store it and continue from it, or rebuild it by folding every day from
// the first.
type EProcess struct {
	// Start is the 1-based live day the current run began on; Days and Sum
	// are its number of days and the sum of its standardised increments.
	Start int     `json:"start"`
	Days  int     `json:"days"`
	Sum   float64 `json:"sum"`
	// LogValue is the logarithm of the current run's e-value after its last
	// day (0 at a start) and MaxLogValue the largest it reached.
	LogValue    float64 `json:"log_value"`
	MaxLogValue float64 `json:"max_log_value"`
	// Crossings counts the runs that reached the threshold, and CrossedOn the
	// live days on which they did.
	Crossings int   `json:"crossings"`
	CrossedOn []int `json:"crossed_on"`
	// SumSquares is the sum of the squared raw increments over every live day,
	// across restarts: the predictable variance estimate's running total.
	SumSquares float64 `json:"sum_squares"`
}

// ScalingState is everything Scale carries from one evaluation to the next.
type ScalingState struct {
	// Days is the number of live days folded in.
	Days int `json:"days"`
	// CapIncreases counts the days that began trading at a raised capital cap:
	// the doublings already used.
	CapIncreases int      `json:"cap_increases"`
	Growth       EProcess `json:"growth"`
	Haircut      EProcess `json:"haircut"`
}

func (p EProcess) validate(days int, name string) error {
	switch {
	case p.Days < 0 || p.Start < 1 || p.Start+p.Days != days+1:
		return invalid("scaling state: %s run of %d days from day %d does not fit %d live days", name, p.Days, p.Start, days)
	case p.Crossings != len(p.CrossedOn) || p.Crossings < 0:
		return invalid("scaling state: %s counts %d crossings but lists %d", name, p.Crossings, len(p.CrossedOn))
	case !finite(p.Sum) || !finite(p.LogValue) || !finite(p.MaxLogValue) || !finite(p.SumSquares) || p.SumSquares < 0:
		return invalid("scaling state: %s holds a value that is not finite", name)
	}
	return nil
}

func (s ScalingState) validate() error {
	if s.Days < 0 || s.CapIncreases < 0 || s.CapIncreases > s.Days {
		return invalid("scaling state: %d days and %d cap increases", s.Days, s.CapIncreases)
	}
	if err := s.Growth.validate(s.Days, "growth"); err != nil {
		return err
	}
	return s.Haircut.validate(s.Days, "haircut")
}

// ScalingDay is one live day.
type ScalingDay struct {
	// Return is the day's net P&L over the capital cap in force that day:
	// the unit of the evaluation's daily returns, so that a doubling of the
	// cap does not change its scale.
	Return float64 `json:"return"`
	// Expected is what the evaluation expected the day to return, in the same
	// unit: its mean daily return, or a backtest of the day's own events.
	Expected float64 `json:"expected"`
	// CapIncreased marks the first day traded at a raised cap.
	CapIncreased bool `json:"cap_increased,omitempty"`
}

// ScalingInput is a state and the live days after it.
type ScalingInput struct {
	// State is where the previous evaluation left off; the zero value starts
	// at live day 1.
	State ScalingState
	// Days are the live days after State.Days, oldest first.
	Days []ScalingDay
	// ReferenceSD is the standard deviation of the evaluation's daily returns
	// (the pooled out-of-sample returns): the floor of the variance each
	// increment is standardised with.
	ReferenceSD float64
	// VarianceRatio is the long-run variance of the evaluation's daily returns
	// over their variance, at least 1 (1 for independent returns; the
	// reference length over its effective sample size otherwise). The
	// predictable variance is multiplied by it, so that serially correlated
	// returns, whose sums spread faster than their days, do not inflate the
	// level. Zero means 1.
	VarianceRatio float64
}

// ScalingStep is one day of the two e-processes.
type ScalingStep struct {
	Day int `json:"day"`
	// GrowthZ and HaircutZ are the day's standardised increments, and
	// GrowthLog and HaircutLog the logarithms of the e-values after it (0 on
	// a day whose run crossed and restarted).
	GrowthZ    float64 `json:"growth_z"`
	GrowthLog  float64 `json:"growth_log"`
	HaircutZ   float64 `json:"haircut_z"`
	HaircutLog float64 `json:"haircut_log"`
	// GrowthCrossed and HaircutCrossed mark a crossing on the day.
	GrowthCrossed  bool `json:"growth_crossed,omitempty"`
	HaircutCrossed bool `json:"haircut_crossed,omitempty"`
}

// ScalingReport is the outcome of Scale: the state to carry forward and what
// it allows.
type ScalingReport struct {
	// Days is the number of live days behind the report.
	Days          int     `json:"days"`
	ReferenceSD   float64 `json:"reference_sd"`
	VarianceRatio float64 `json:"variance_ratio"`
	// GrowthThreshold and HaircutThreshold are 1/alpha of each process; the
	// logarithms in State and Steps are compared with their logarithms.
	GrowthThreshold  float64      `json:"growth_threshold"`
	HaircutThreshold float64      `json:"haircut_threshold"`
	State            ScalingState `json:"state"`
	// DoublingsEarned is the growth process's crossings and DoublingsUsed the
	// capital increases so far. DoublingAllowed is whether one more doubling
	// is earned and unused.
	DoublingsEarned int  `json:"doublings_earned"`
	DoublingsUsed   int  `json:"doublings_used"`
	DoublingAllowed bool `json:"doubling_allowed"`
	// HaircutCrossed is whether the haircut process ever crossed: evidence,
	// valid at any stopping time, that the live mean return is below Haircut
	// times the expected one. HaircutCrossedOn is the first such day.
	HaircutCrossed   bool `json:"haircut_crossed"`
	HaircutCrossedOn int  `json:"haircut_crossed_on,omitempty"`
	// Steps lists the days folded in by this call.
	Steps []ScalingStep `json:"steps"`
}

// Scale folds live days into the two e-processes behind capital scaling at
// gate G8, and reports what they allow.
//
// Both are one-sided normal-mixture e-processes (Robbins 1970; the mixture
// boundaries of Howard, Ramdas, McAuliffe and Sekhon 2021, "Time-uniform,
// nonparametric, nonasymptotic confidence sequences", Ann. Statist. 49(2); the
// framework of Ramdas, Grünwald, Vovk and Shafer 2023, "Game-theoretic
// statistics and safe anytime-valid inference", Statist. Sci. 38(4)). Each day
// t contributes a raw increment u_t, standardised by a predictable scale:
//
//	z_t = u_t / s_(t-1),   s_(t-1)^2 = max(ReferenceSD^2, (u_1^2 + ... + u_(t-1)^2) / (t - 1))
//
// using only days before t (times VarianceRatio, the long-run variance
// ratio of the reference returns). Over a run of n days since its start, with S =
// z_1 + ... + z_n and rho = PeriodsPerYear / TargetSharpe^2, the e-value is
// the half-normal mixture over betting fractions lambda >= 0 of
// prod exp(lambda z_i - lambda^2 / 2):
//
//	E_n = 2 sqrt(rho / (n + rho)) exp(S^2 / (2 (n + rho))) Phi(S / sqrt(n + rho)).
//
// Assumption. Under the null, each z_t is conditionally 1-sub-Gaussian with a
// mean of at most zero on its upper side: E[exp(lambda z_t) | past] <=
// exp(lambda^2 / 2) for every lambda >= 0. Then every product above is a
// nonnegative supermartingale, so is their mixture, and by Ville's inequality
// P(E_n >= 1/alpha for some n) <= alpha: the test may be looked at every day,
// and stopped whenever, without losing its level. The assumption holds for
// normal increments whose standard deviation the predictable scale does not
// understate, and for increments bounded above (a carry trade's small gains
// and rare large losses); it fails for increments with a heavy upper tail. The
// floor at the reference deviation keeps a calm stretch from shrinking the
// scale, and the running mean of squares (which includes the mean) lets a
// live volatility above the evaluation's take over. The tests measure the
// level under normal, heavy-tailed, volatility-clustered and skewed returns.
//
// Growth: u_t = Return, null "the mean daily return is at most 0". A crossing
// of 1 / GrowthAlpha is evidence of an edge, earns one doubling of the capital
// cap, and restarts the process from the next day, so each further doubling
// needs evidence of its own. Haircut: u_t = Haircut x Expected - Return, null
// "the live mean is at least Haircut times the expected mean". A crossing of
// 1 / HaircutAlpha asks for demotion.
//
// The price of validity under daily looks is power: at a true Sharpe ratio of
// 1 the first doubling takes years, which is the honest answer (ADR 0018 gives
// the simulated times).
func Scale(in ScalingInput, cfg ScalingConfig) (ScalingReport, error) {
	if err := cfg.Validate(); err != nil {
		return ScalingReport{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	if !(in.ReferenceSD > 0) || !finite(in.ReferenceSD) {
		return ScalingReport{}, invalid("reference standard deviation must be positive and finite, got %g", in.ReferenceSD)
	}
	ratio := in.VarianceRatio
	if ratio == 0 {
		ratio = 1
	}
	if !(ratio >= 1) || !finite(ratio) {
		return ScalingReport{}, invalid("variance ratio must be at least 1 and finite, got %g", in.VarianceRatio)
	}
	st := in.State
	if st.Days == 0 && st.Growth.Start == 0 {
		st.Growth.Start = 1
	}
	if st.Days == 0 && st.Haircut.Start == 0 {
		st.Haircut.Start = 1
	}
	// The caller's state is not changed: the lists are copied before they grow.
	st.Growth.CrossedOn = append([]int{}, st.Growth.CrossedOn...)
	st.Haircut.CrossedOn = append([]int{}, st.Haircut.CrossedOn...)
	if err := st.validate(); err != nil {
		return ScalingReport{}, err
	}
	growthLog, haircutLog := math.Log(1/cfg.GrowthAlpha), math.Log(1/cfg.HaircutAlpha)
	rho, ref2 := cfg.rho(), in.ReferenceSD*in.ReferenceSD
	rep := ScalingReport{ReferenceSD: in.ReferenceSD, VarianceRatio: ratio, GrowthThreshold: 1 / cfg.GrowthAlpha, HaircutThreshold: 1 / cfg.HaircutAlpha,
		Steps: make([]ScalingStep, 0, len(in.Days))}
	for i, d := range in.Days {
		if !finite(d.Return) || !finite(d.Expected) {
			return ScalingReport{}, invalid("live day %d has a return or expectation that is not finite", st.Days+i+1)
		}
	}
	for _, d := range in.Days {
		prior := st.Days
		st.Days++
		if d.CapIncreased {
			st.CapIncreases++
		}
		step := ScalingStep{Day: st.Days}
		step.GrowthZ, step.GrowthLog, step.GrowthCrossed = st.Growth.step(d.Return, prior, st.Days, ref2, ratio, rho, growthLog)
		step.HaircutZ, step.HaircutLog, step.HaircutCrossed = st.Haircut.step(cfg.Haircut*d.Expected-d.Return, prior, st.Days, ref2, ratio, rho, haircutLog)
		rep.Steps = append(rep.Steps, step)
	}
	rep.Days, rep.State = st.Days, st
	rep.DoublingsEarned, rep.DoublingsUsed = st.Growth.Crossings, st.CapIncreases
	rep.DoublingAllowed = rep.DoublingsEarned > rep.DoublingsUsed
	if st.Haircut.Crossings > 0 {
		rep.HaircutCrossed, rep.HaircutCrossedOn = true, st.Haircut.CrossedOn[0]
	}
	return rep, nil
}

// step folds one raw increment into the process: prior days have been seen
// before it, and day is its 1-based live day. It returns the standardised
// increment, the run's log e-value after it (0 after a crossing's restart)
// and whether the run crossed.
func (p *EProcess) step(u float64, prior, day int, ref2, ratio, rho, threshold float64) (z, logValue float64, crossed bool) {
	v := ref2
	if prior > 0 {
		if mean := p.SumSquares / float64(prior); mean > v {
			v = mean
		}
	}
	z = u / math.Sqrt(v*ratio)
	p.SumSquares += u * u
	p.Days++
	p.Sum += z
	p.LogValue = mixtureLogE(p.Sum, float64(p.Days), rho)
	if p.LogValue > p.MaxLogValue {
		p.MaxLogValue = p.LogValue
	}
	if p.LogValue >= threshold {
		logValue, crossed = p.LogValue, true
		p.Crossings++
		p.CrossedOn = append(p.CrossedOn, day)
		p.Start, p.Days, p.Sum, p.LogValue, p.MaxLogValue = day+1, 0, 0, 0, 0
		return z, logValue, crossed
	}
	return z, p.LogValue, false
}

// mixtureLogE is the logarithm of the one-sided normal-mixture e-value of a
// sum s of n standardised increments with mixing precision rho:
// log 2 + (log rho - log(n + rho)) / 2 + s^2 / (2 (n + rho)) + log Phi(s / sqrt(n + rho)).
func mixtureLogE(s, n, rho float64) float64 {
	a := n + rho
	return math.Ln2 + 0.5*(math.Log(rho)-math.Log(a)) + s*s/(2*a) + logNormCDF(s/math.Sqrt(a))
}

// MixtureLogE exposes the e-value formula of Scale for a sum s of n
// standardised increments, for reports and tests.
func (c ScalingConfig) MixtureLogE(s float64, n int) float64 {
	return mixtureLogE(s, float64(n), c.rho())
}
