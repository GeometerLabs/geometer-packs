package monitor

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/GeometerLabs/markets/core/validation/overfit"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

// minReferenceDaysFloor is the smallest MinReferenceDays the configuration
// accepts: under it the reference mean and deviation are noise.
const minReferenceDaysFloor = 30

// DriftConfig sets how live returns are compared with the evaluation's.
type DriftConfig struct {
	// PeriodsPerYear annualises Sharpe ratios (365 for daily returns of a
	// market that never closes). It must match the evaluation's.
	PeriodsPerYear float64 `json:"periods_per_year"`
	// MinDays is the fewest live days at which the Sharpe, drawdown and
	// volatility checks are evaluated. Below it they are reported as not
	// evaluated; the CUSUM runs from the first day.
	MinDays int `json:"min_days"`
	// MinReferenceDays is the fewest out-of-sample (and baseline) days from
	// which drift is judged. The CUSUM standardises live returns with the
	// out-of-sample mean and deviation, so the estimation error of those two
	// numbers adds to its false-alarm rate: the chance of an alarm in the
	// first year is about 2.6% with known moments, 8% with a 250-day
	// reference, 6.5% with 365 days and 4.5% with 730 (ADR 0008). Fewer days
	// is an error, not a weaker check.
	MinReferenceDays int `json:"min_reference_days"`

	// BootstrapReplicates and BootstrapBlockDays configure the stationary
	// block bootstrap of the out-of-sample returns behind the Sharpe band and
	// the drawdown distribution. BootstrapBlockDays is the mean block length
	// in days; the seed comes with each call.
	BootstrapReplicates int     `json:"bootstrap_replicates"`
	BootstrapBlockDays  float64 `json:"bootstrap_block_days"`

	// SharpeSoftQuantile and SharpeHardQuantile are the lower-tail levels of
	// the bootstrap distribution of n-day Sharpe ratios below which the live
	// Sharpe is a soft or a hard alarm. The hard level is the lower one.
	SharpeSoftQuantile float64 `json:"sharpe_soft_quantile"`
	SharpeHardQuantile float64 `json:"sharpe_hard_quantile"`

	// CUSUMK and CUSUMH are the reference value and decision interval of the
	// one-sided (downward) CUSUM of standardised daily returns, in standard
	// deviations of one daily return. See CUSUM for what they cost.
	CUSUMK float64 `json:"cusum_k"`
	CUSUMH float64 `json:"cusum_h"`

	// DrawdownSoftQuantile is the upper-tail level of the bootstrap
	// distribution of n-day maximum drawdowns above which the live drawdown
	// is a soft alarm. DrawdownHardMultiple times the baseline backtest's
	// maximum drawdown is the hard limit.
	DrawdownSoftQuantile float64 `json:"drawdown_soft_quantile"`
	DrawdownHardMultiple float64 `json:"drawdown_hard_multiple"`

	// VolatilityMinRatio and VolatilityMaxRatio bound the ratio of live to
	// expected volatility; outside the band is a soft alarm.
	VolatilityMinRatio float64 `json:"volatility_min_ratio"`
	VolatilityMaxRatio float64 `json:"volatility_max_ratio"`
}

// Validate implements part of Thresholds.Validate.
func (c DriftConfig) Validate() error {
	tail := func(level float64) float64 { return float64(c.BootstrapReplicates) * level }
	return check("drift",
		rule{"periods_per_year", finite(c.PeriodsPerYear) && c.PeriodsPerYear > 0, "positive and finite"},
		rule{"min_days", c.MinDays >= 2, "at least 2"},
		rule{"min_reference_days", c.MinReferenceDays >= minReferenceDaysFloor, fmt.Sprintf("at least %d", minReferenceDaysFloor)},
		rule{"bootstrap_replicates", c.BootstrapReplicates >= 1000, "at least 1000"},
		rule{"bootstrap_block_days", finite(c.BootstrapBlockDays) && c.BootstrapBlockDays >= 1, "at least 1"},
		rule{"sharpe_soft_quantile", finite(c.SharpeSoftQuantile) && inOpen(c.SharpeSoftQuantile, 0, 0.5), "in (0, 0.5)"},
		rule{"sharpe_hard_quantile", finite(c.SharpeHardQuantile) && c.SharpeHardQuantile > 0 && c.SharpeHardQuantile < c.SharpeSoftQuantile, "in (0, sharpe_soft_quantile)"},
		rule{"sharpe_hard_quantile tail", tail(c.SharpeHardQuantile) >= 10, "estimable: bootstrap_replicates x level at least 10"},
		rule{"cusum_k", finite(c.CUSUMK) && c.CUSUMK > 0, "positive and finite"},
		rule{"cusum_h", finite(c.CUSUMH) && c.CUSUMH > 0, "positive and finite"},
		rule{"drawdown_soft_quantile", finite(c.DrawdownSoftQuantile) && inHalfOpenHi(c.DrawdownSoftQuantile, 0.5, 1), "in [0.5, 1)"},
		rule{"drawdown_soft_quantile tail", tail(1-c.DrawdownSoftQuantile) >= 10, "estimable: bootstrap_replicates x (1 - level) at least 10"},
		rule{"drawdown_hard_multiple", finite(c.DrawdownHardMultiple) && c.DrawdownHardMultiple >= 1, "at least 1"},
		rule{"volatility_min_ratio", finite(c.VolatilityMinRatio) && inHalfOpenLo(c.VolatilityMinRatio, 0, 1), "in (0, 1]"},
		rule{"volatility_max_ratio", finite(c.VolatilityMaxRatio) && c.VolatilityMaxRatio >= 1, "at least 1"},
	)
}

// ExpectedFalseAlarmsPerYear is the CUSUM's long-run false-alarm rate under
// no drift, by Siegmund's approximation (see SiegmundARL and
// FalseAlarmsPerYear), for known out-of-sample moments and independent
// normal returns.
func (c DriftConfig) ExpectedFalseAlarmsPerYear() (float64, error) {
	return FalseAlarmsPerYear(c.CUSUMK, c.CUSUMH, c.PeriodsPerYear)
}

// Severity grades a drift alarm. A soft alarm asks for less capital; a hard
// one asks for demotion.
type Severity string

// Severities.
const (
	SeverityNone Severity = ""
	SeveritySoft Severity = "soft"
	SeverityHard Severity = "hard"
)

// Check names a drift check.
type Check string

// Drift checks.
const (
	CheckSharpeBand Check = "sharpe_band"
	CheckCUSUM      Check = "cusum"
	CheckDrawdown   Check = "drawdown"
	CheckVolatility Check = "volatility"
)

// Alarm is one fired drift check, stated as the requirement it broke:
// "observed Op threshold" did not hold.
type Alarm struct {
	Check     Check    `json:"check"`
	Severity  Severity `json:"severity"`
	Code      Code     `json:"code"`
	Metric    string   `json:"metric"`
	Op        Op       `json:"op"`
	Threshold float64  `json:"threshold"`
	Observed  float64  `json:"observed"`
	// Day is the 1-based live day on which a CUSUM alarm fired; 0 otherwise.
	Day int `json:"day,omitempty"`
}

// Reason renders the alarm as a reason for a gate or a rule.
func (a Alarm) Reason(gate GateID) Reason {
	return Reason{Gate: gate, Code: a.Code, Metric: a.Metric, Op: a.Op, Threshold: a.Threshold, Observed: a.Observed,
		Detail: string(a.Severity) + " alarm"}
}

// SharpeResult locates the live Sharpe ratio in the bootstrap distribution of
// Sharpe ratios of samples as long as the live record.
type SharpeResult struct {
	Evaluated bool `json:"evaluated"`
	Days      int  `json:"days"`
	// Live is the annualised Sharpe ratio of the live returns. A live record
	// with no variance (a strategy that has not traded) has no Sharpe ratio;
	// it is valued 0, as the bootstrap values such replicates, and flagged
	// Degenerate.
	Live       float64 `json:"live"`
	Degenerate bool    `json:"degenerate,omitempty"`
	// Percentile is the share of bootstrap Sharpe ratios below Live (ties
	// count half).
	Percentile float64 `json:"percentile"`
	// SoftCut and HardCut are the quantiles of the bootstrap distribution at
	// the configured levels: Live below one of them is an alarm.
	SoftCut    float64  `json:"soft_cut"`
	HardCut    float64  `json:"hard_cut"`
	Replicates int      `json:"replicates"`
	Severity   Severity `json:"severity,omitempty"`
}

// CUSUMResult is the outcome of the downward CUSUM.
type CUSUMResult struct {
	Evaluated bool    `json:"evaluated"`
	Days      int     `json:"days"`
	K         float64 `json:"k"`
	H         float64 `json:"h"`
	// Mean and SD are the out-of-sample daily mean and standard deviation the
	// returns are standardised with.
	Mean float64 `json:"mean"`
	SD   float64 `json:"sd"`
	// Max is the largest value the statistic reached and Final its last value.
	Max   float64 `json:"max"`
	Final float64 `json:"final"`
	// Alarmed is whether the statistic ever exceeded H, and AlarmDay the
	// 1-based live day on which it first did (0 when it did not).
	Alarmed  bool `json:"alarmed"`
	AlarmDay int  `json:"alarm_day,omitempty"`
	// AtAlarm is the statistic's value on the alarm day.
	AtAlarm float64 `json:"at_alarm,omitempty"`
}

// DrawdownResult compares the live maximum drawdown with the baseline
// backtest's and with the bootstrap distribution of drawdowns over as many
// days. Drawdowns are fractions of the running peak of compounded equity.
type DrawdownResult struct {
	Evaluated bool    `json:"evaluated"`
	Days      int     `json:"days"`
	Live      float64 `json:"live"`
	// Backtest is the baseline's maximum drawdown and HardLimit the configured
	// multiple of it.
	Backtest  float64 `json:"backtest"`
	HardLimit float64 `json:"hard_limit"`
	// SoftCut is the bootstrap quantile at the configured upper level.
	SoftCut  float64  `json:"soft_cut"`
	Severity Severity `json:"severity,omitempty"`
}

// VolatilityResult compares live with expected daily volatility.
type VolatilityResult struct {
	Evaluated bool `json:"evaluated"`
	Days      int  `json:"days"`
	// Live and Expected are sample standard deviations of daily returns.
	Live     float64  `json:"live"`
	Expected float64  `json:"expected"`
	Ratio    float64  `json:"ratio"`
	Severity Severity `json:"severity,omitempty"`
}

// DriftReport gathers the four drift checks.
type DriftReport struct {
	Days       int              `json:"days"`
	Sharpe     SharpeResult     `json:"sharpe"`
	CUSUM      CUSUMResult      `json:"cusum"`
	Drawdown   DrawdownResult   `json:"drawdown"`
	Volatility VolatilityResult `json:"volatility"`
	// Alarms lists every fired check in the order Sharpe, CUSUM, drawdown,
	// volatility.
	Alarms []Alarm `json:"alarms"`
}

// Alarmed reports whether any check fired, soft or hard.
func (r DriftReport) Alarmed() bool { return len(r.Alarms) > 0 }

// Hard lists the hard alarms.
func (r DriftReport) Hard() []Alarm { return r.withSeverity(SeverityHard) }

// Soft lists the soft alarms.
func (r DriftReport) Soft() []Alarm { return r.withSeverity(SeveritySoft) }

func (r DriftReport) withSeverity(s Severity) []Alarm {
	var out []Alarm
	for _, a := range r.Alarms {
		if a.Severity == s {
			out = append(out, a)
		}
	}
	return out
}

// FullyEvaluated reports whether every check had enough data to run.
func (r DriftReport) FullyEvaluated() bool {
	return r.Sharpe.Evaluated && r.CUSUM.Evaluated && r.Drawdown.Evaluated && r.Volatility.Evaluated
}

// DriftInput is what the drift checks compare.
type DriftInput struct {
	// OOS are the evaluation's pooled walk-forward out-of-sample daily
	// returns: the reference for the Sharpe band, the CUSUM's mean and
	// deviation, the drawdown distribution and the expected volatility.
	OOS []float64
	// Baseline are the evaluation's baseline backtest daily returns, whose
	// maximum drawdown the hard drawdown limit multiplies.
	Baseline []float64
	// Live are the running version's daily returns (excess returns, in the
	// same unit as OOS).
	Live []float64
	// Seed seeds the bootstraps; the caller derives it from the version.
	Seed uint64
}

func (in DriftInput) validate(minReference int) error {
	switch {
	case len(in.OOS) < minReference:
		return invalid("need at least %d out-of-sample returns, have %d", minReference, len(in.OOS))
	case len(in.Baseline) < minReference:
		return invalid("need at least %d baseline returns, have %d", minReference, len(in.Baseline))
	case !allFinite(in.OOS), !allFinite(in.Baseline), !allFinite(in.Live):
		return invalid("returns must be finite")
	}
	return nil
}

// Drift runs the four drift checks of a live record against the evaluation.
// The CUSUM runs on any live record; the others need cfg.MinDays days.
func Drift(in DriftInput, cfg DriftConfig) (DriftReport, error) {
	if err := cfg.Validate(); err != nil {
		return DriftReport{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	if err := in.validate(cfg.MinReferenceDays); err != nil {
		return DriftReport{}, err
	}
	n := len(in.Live)
	rep := DriftReport{Days: n, Alarms: []Alarm{}}
	mean, sd := meanSD(in.OOS)
	if !hasSpread(mean, sd) {
		return DriftReport{}, invalid("out-of-sample returns have no variance")
	}

	rep.Sharpe = SharpeResult{Days: n}
	rep.Drawdown = DrawdownResult{Days: n}
	rep.Volatility = VolatilityResult{Days: n}
	if n >= cfg.MinDays {
		band, err := BootstrapSharpeBand(in.OOS, n, cfg, in.Seed)
		if err != nil {
			return DriftReport{}, err
		}
		if rep.Sharpe, err = band.Assess(in.Live); err != nil {
			return DriftReport{}, err
		}
		if rep.Drawdown, err = DrawdownCheck(in.OOS, in.Baseline, in.Live, cfg, in.Seed); err != nil {
			return DriftReport{}, err
		}
		if rep.Volatility, err = VolatilityDrift(sd, in.Live, cfg); err != nil {
			return DriftReport{}, err
		}
	}
	var err error
	if rep.CUSUM, err = CUSUM(in.Live, mean, sd, cfg.CUSUMK, cfg.CUSUMH); err != nil {
		return DriftReport{}, err
	}

	if a, ok := rep.Sharpe.alarm(); ok {
		rep.Alarms = append(rep.Alarms, a)
	}
	if a, ok := rep.CUSUM.alarm(); ok {
		rep.Alarms = append(rep.Alarms, a)
	}
	if a, ok := rep.Drawdown.alarm(); ok {
		rep.Alarms = append(rep.Alarms, a)
	}
	if a, ok := rep.Volatility.alarm(cfg); ok {
		rep.Alarms = append(rep.Alarms, a)
	}
	return rep, nil
}

func (r SharpeResult) alarm() (Alarm, bool) {
	switch r.Severity {
	case SeverityHard:
		return Alarm{Check: CheckSharpeBand, Severity: SeverityHard, Code: CodeDriftSharpeBelowBand,
			Metric: "drift.sharpe.live", Op: OpAtLeast, Threshold: r.HardCut, Observed: r.Live}, true
	case SeveritySoft:
		return Alarm{Check: CheckSharpeBand, Severity: SeveritySoft, Code: CodeDriftSharpeBelowBand,
			Metric: "drift.sharpe.live", Op: OpAtLeast, Threshold: r.SoftCut, Observed: r.Live}, true
	}
	return Alarm{}, false
}

func (r CUSUMResult) alarm() (Alarm, bool) {
	if !r.Alarmed {
		return Alarm{}, false
	}
	return Alarm{Check: CheckCUSUM, Severity: SeverityHard, Code: CodeDriftCUSUM,
		Metric: "drift.cusum.statistic", Op: OpAtMost, Threshold: r.H, Observed: r.AtAlarm, Day: r.AlarmDay}, true
}

func (r DrawdownResult) alarm() (Alarm, bool) {
	switch r.Severity {
	case SeverityHard:
		return Alarm{Check: CheckDrawdown, Severity: SeverityHard, Code: CodeDriftDrawdownBeyondHard,
			Metric: "drift.drawdown.live", Op: OpAtMost, Threshold: r.HardLimit, Observed: r.Live}, true
	case SeveritySoft:
		return Alarm{Check: CheckDrawdown, Severity: SeveritySoft, Code: CodeDriftDrawdownBeyondSoft,
			Metric: "drift.drawdown.live", Op: OpAtMost, Threshold: r.SoftCut, Observed: r.Live}, true
	}
	return Alarm{}, false
}

func (r VolatilityResult) alarm(cfg DriftConfig) (Alarm, bool) {
	if r.Severity == SeverityNone {
		return Alarm{}, false
	}
	a := Alarm{Check: CheckVolatility, Severity: SeveritySoft, Code: CodeDriftVolatilityOutsideBand, Metric: "drift.volatility.ratio", Observed: r.Ratio}
	if r.Ratio < cfg.VolatilityMinRatio {
		a.Op, a.Threshold = OpAtLeast, cfg.VolatilityMinRatio
	} else {
		a.Op, a.Threshold = OpAtMost, cfg.VolatilityMaxRatio
	}
	return a, true
}

// ---- Sharpe in band ----------------------------------------------------------

// SharpeBand is the distribution of Sharpe ratios of n-day samples of the
// out-of-sample returns, with the soft and hard cuts read from it. Build it
// once per (out-of-sample series, n, seed) and assess any number of live
// records of n days against it.
type SharpeBand struct {
	Length         int
	PeriodsPerYear float64
	SoftLevel      float64
	HardLevel      float64
	Dist           resample.Distribution
}

// NewSharpeBand builds a band from a given bootstrap distribution (sorted
// ascending, as resample produces it) of annualised Sharpe ratios of samples
// of length days. It exists so that the comparison can be tested without
// randomness, and so a stored distribution can be reused.
func NewSharpeBand(d resample.Distribution, length int, periodsPerYear, softLevel, hardLevel float64) (SharpeBand, error) {
	switch {
	case length < 2:
		return SharpeBand{}, invalid("band length must be at least 2, got %d", length)
	case len(d.Stats) < 2 || !sort.Float64sAreSorted(d.Stats) || !allFinite(d.Stats):
		return SharpeBand{}, invalid("band needs at least 2 sorted finite replicates")
	case !(periodsPerYear > 0) || !finite(periodsPerYear):
		return SharpeBand{}, invalid("periodsPerYear must be positive and finite, got %g", periodsPerYear)
	case !(hardLevel > 0 && hardLevel < softLevel && softLevel < 0.5):
		return SharpeBand{}, invalid("levels must satisfy 0 < hard < soft < 0.5, got %g and %g", hardLevel, softLevel)
	}
	return SharpeBand{Length: length, PeriodsPerYear: periodsPerYear, SoftLevel: softLevel, HardLevel: hardLevel, Dist: d}, nil
}

// subSeed derives an independent seed for one purpose from a caller's seed.
func subSeed(seed uint64, purpose string) uint64 {
	h := sha256.Sum256(append(binary.BigEndian.AppendUint64(nil, seed), purpose...))
	return binary.BigEndian.Uint64(h[:8])
}

func bootstrapConfig(n int, cfg DriftConfig, seed uint64, purpose string) resample.Config {
	return resample.Config{Scheme: resample.StationaryBlock, BlockLen: math.Min(cfg.BootstrapBlockDays, float64(n)), Seed: subSeed(seed, purpose)}
}

// BootstrapSharpeBand draws the band from the out-of-sample returns: the
// stationary block bootstrap Sharpe distribution at length n
// (resample.SharpeDistributionLen), annualised with cfg.PeriodsPerYear.
func BootstrapSharpeBand(oos []float64, n int, cfg DriftConfig, seed uint64) (SharpeBand, error) {
	d, err := resample.SharpeDistributionLen(oos, n, bootstrapConfig(len(oos), cfg, seed, "drift/sharpe-band"), cfg.BootstrapReplicates, cfg.PeriodsPerYear)
	if err != nil {
		return SharpeBand{}, fmt.Errorf("monitor: sharpe band: %w", err)
	}
	return NewSharpeBand(d, n, cfg.PeriodsPerYear, cfg.SharpeSoftQuantile, cfg.SharpeHardQuantile)
}

// Assess locates a live record of exactly Length days in the band. Live below
// the hard cut is a hard alarm, below the soft cut a soft one; the cuts are
// the band's lower quantiles and the comparison is strict.
func (b SharpeBand) Assess(live []float64) (SharpeResult, error) {
	if len(live) != b.Length {
		return SharpeResult{}, invalid("band is for %d days, live record has %d", b.Length, len(live))
	}
	if !allFinite(live) {
		return SharpeResult{}, invalid("live returns must be finite")
	}
	res := SharpeResult{Evaluated: true, Days: len(live), Replicates: len(b.Dist.Stats),
		SoftCut: b.Dist.Quantile(b.SoftLevel), HardCut: b.Dist.Quantile(b.HardLevel)}
	sr, err := overfit.SharpeAnnualized(live, b.PeriodsPerYear)
	switch {
	case errors.Is(err, overfit.ErrZeroVariance):
		sr, res.Degenerate = 0, true
	case err != nil:
		return SharpeResult{}, fmt.Errorf("monitor: live sharpe: %w", err)
	}
	res.Live = sr
	stats := b.Dist.Stats
	less := sort.SearchFloat64s(stats, sr)
	equal := 0
	for i := less; i < len(stats) && stats[i] == sr; i++ {
		equal++
	}
	res.Percentile = (float64(less) + 0.5*float64(equal)) / float64(len(stats))
	switch {
	case sr < res.HardCut:
		res.Severity = SeverityHard
	case sr < res.SoftCut:
		res.Severity = SeveritySoft
	}
	return res, nil
}

// SharpeCI is a confidence interval for the live Sharpe ratio.
type SharpeCI struct {
	Level      float64 `json:"level"`
	Lo         float64 `json:"lo"`
	Hi         float64 `json:"hi"`
	Point      float64 `json:"point"`
	Days       int     `json:"days"`
	Replicates int     `json:"replicates"`
	// Degenerate marks a live record with no variance, whose Sharpe ratio and
	// interval are valued 0.
	Degenerate bool `json:"degenerate,omitempty"`
}

// LiveSharpeInterval is the percentile block-bootstrap confidence interval,
// at the given two-sided level, of the annualised Sharpe ratio of the live
// returns. It is the evidence of gate G8.
func LiveSharpeInterval(live []float64, level float64, cfg DriftConfig, seed uint64) (SharpeCI, error) {
	if err := cfg.Validate(); err != nil {
		return SharpeCI{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	if !(level > 0 && level < 1) {
		return SharpeCI{}, invalid("level must be in (0,1), got %g", level)
	}
	if len(live) < 2 || !allFinite(live) {
		return SharpeCI{}, invalid("need at least 2 finite live returns, have %d", len(live))
	}
	iv, err := resample.SharpeInterval(live, bootstrapConfig(len(live), cfg, seed, "drift/live-sharpe-ci"), cfg.BootstrapReplicates, level, cfg.PeriodsPerYear)
	if errors.Is(err, overfit.ErrZeroVariance) {
		return SharpeCI{Level: level, Days: len(live), Replicates: cfg.BootstrapReplicates, Degenerate: true}, nil
	}
	if err != nil {
		return SharpeCI{}, fmt.Errorf("monitor: live sharpe interval: %w", err)
	}
	return SharpeCI{Level: level, Lo: iv.Lo, Hi: iv.Hi, Point: iv.Point, Days: len(live), Replicates: iv.Replicates}, nil
}

// ---- CUSUM -------------------------------------------------------------------

// CUSUM runs the one-sided CUSUM for a fall in the mean daily return. Each
// return is standardised against the out-of-sample mean and standard
// deviation, z = (r - mean) / sd, and the statistic is
//
//	S(0) = 0,   S(t) = max(0, S(t-1) - z(t) - k)
//
// which grows while returns run below the out-of-sample mean by more than k
// standard deviations and is reflected at 0 otherwise. It alarms on the first
// day S exceeds h (strictly).
//
// What k and h cost: for independent normal returns with known mean and
// deviation, the average number of days to a false alarm (ARL0) and to detect
// a mean fall of d standard deviations (ARL1) follow Siegmund's
// approximation, see SiegmundARL. The defaults k = 0.1 and h = 25 give an
// ARL0 of about 9058 days, a long-run 0.040 false alarms a year of 365 days
// (about 2.6% chance of any alarm in the first year from a fresh start); the
// same CUSUM needs about 632 days on average to see a fall of 0.105 sd (an
// annual Sharpe ratio falling by 2), 198 days for a fall of 0.21 sd (by 4)
// and 62 days for a fall of half a standard deviation. The mean and
// deviation are estimated from the out-of-sample returns, whose error adds to
// the false-alarm rate (about 6.5% in the first year with a reference of 365
// days), and serial correlation of daily returns raises it further (about
// 6.6% with a first-order autocorrelation of 0.1); ADR 0008 gives the
// simulated figures.
func CUSUM(live []float64, mean, sd, k, h float64) (CUSUMResult, error) {
	if !finite(mean) || !(sd > 0) || !finite(sd) {
		return CUSUMResult{}, invalid("cusum needs a finite mean and a positive finite deviation, got %g and %g", mean, sd)
	}
	if !(k > 0) || !finite(k) || !(h > 0) || !finite(h) {
		return CUSUMResult{}, invalid("cusum needs positive finite k and h, got %g and %g", k, h)
	}
	if !allFinite(live) {
		return CUSUMResult{}, invalid("live returns must be finite")
	}
	res := CUSUMResult{Evaluated: len(live) > 0, Days: len(live), K: k, H: h, Mean: mean, SD: sd}
	s := 0.0
	for i, r := range live {
		s = math.Max(0, s-(r-mean)/sd-k)
		if s > res.Max {
			res.Max = s
		}
		if !res.Alarmed && s > h {
			res.Alarmed, res.AlarmDay, res.AtAlarm = true, i+1, s
		}
	}
	res.Final = s
	return res, nil
}

// siegmundOffset is Siegmund's continuity correction for normal data.
const siegmundOffset = 1.166

// SiegmundARL is Siegmund's approximation (Siegmund 1985, as given in
// Montgomery, Introduction to Statistical Quality Control, section 9.1) to the
// average run length, in observations, of a one-sided CUSUM with reference
// value k and decision interval h, both in standard deviations, on
// independent normal observations whose mean has shifted by shift standard
// deviations in the direction the CUSUM watches:
//
//	ARL = (exp(-2 D b) + 2 D b - 1) / (2 D^2),   D = shift - k,   b = h + 1.166
//
// and b^2 when D = 0. A shift of 0 gives the in-control ARL0. The result is +Inf
// when it exceeds the range of float64. For k = 0.5 and h = 5 it gives 938,
// the published one-sided ARL0. Seeded simulations (see the tests) agree with
// it to within their standard errors, a few per cent, for the default k and
// h at shifts of 0, 0.105, 0.21 and 0.5, and for k = 0.05 and h = 30.
func SiegmundARL(k, h, shift float64) (float64, error) {
	if !(k > 0) || !(h > 0) || !finite(k) || !finite(h) || !finite(shift) {
		return 0, invalid("k and h must be positive and shift finite, got %g, %g, %g", k, h, shift)
	}
	b := h + siegmundOffset
	d := shift - k
	if math.Abs(d) < 1e-12 {
		return b * b, nil
	}
	arl := (math.Exp(-2*d*b) + 2*d*b - 1) / (2 * d * d)
	if math.IsNaN(arl) || math.IsInf(arl, 0) {
		return math.Inf(1), nil
	}
	return arl, nil
}

// FalseAlarmsPerYear is periodsPerYear divided by the in-control ARL0: the
// long-run number of false alarms a year when the CUSUM restarts at each one.
// It is a rate, not the chance of an alarm in the first year after a fresh
// start: with a decision interval of tens of standard deviations the
// statistic takes a long time to climb from 0, so that chance is lower than
// 1 - exp(-rate) (for the defaults, about 4.7% against 9.4%).
func FalseAlarmsPerYear(k, h, periodsPerYear float64) (float64, error) {
	if !(periodsPerYear > 0) || !finite(periodsPerYear) {
		return 0, invalid("periodsPerYear must be positive and finite, got %g", periodsPerYear)
	}
	arl, err := SiegmundARL(k, h, 0)
	if err != nil {
		return 0, err
	}
	return periodsPerYear / arl, nil
}

// ---- Drawdown ----------------------------------------------------------------

// MaxDrawdown is the largest fall from a running peak of the equity curve
// that compounds the returns from 1, as a fraction of the peak (0.2 for a
// 20% drawdown). A return of -1 or less wipes the equity out: the drawdown is
// then 1, the largest there is, and the result is returned at once rather
// than refused, because a total loss is the event a drawdown limit exists
// for. A non-finite return is an error.
func MaxDrawdown(returns []float64) (float64, error) {
	equity, peak, worst := 1.0, 1.0, 0.0
	for i, r := range returns {
		if !finite(r) {
			return 0, invalid("return %d (%g) is not finite", i, r)
		}
		if r <= -1 {
			if !allFinite(returns[i+1:]) {
				return 0, invalid("returns after %d are not finite", i)
			}
			return 1, nil
		}
		equity *= 1 + r
		if equity > peak {
			peak = equity
		}
		if dd := 1 - equity/peak; dd > worst {
			worst = dd
		}
	}
	return worst, nil
}

// DrawdownBand is the distribution of maximum drawdowns of samples of the
// out-of-sample returns that are as long as the live record, with the soft
// cut read from its upper tail. Like SharpeBand it is built once for an
// (out-of-sample series, n, seed) and assesses any number of live records of
// n days.
type DrawdownBand struct {
	Length int
	// Level is the upper-tail level of the soft cut, such as 0.95.
	Level float64
	// Dist holds the replicates' maximum drawdowns, ascending.
	Dist resample.Distribution
}

// NewDrawdownBand builds a band from a given distribution (ascending
// maximum drawdowns, each within [0, 1]) of samples of length days.
func NewDrawdownBand(d resample.Distribution, length int, level float64) (DrawdownBand, error) {
	switch {
	case length < 2:
		return DrawdownBand{}, invalid("band length must be at least 2, got %d", length)
	case len(d.Stats) < 2 || !sort.Float64sAreSorted(d.Stats) || !allFinite(d.Stats):
		return DrawdownBand{}, invalid("band needs at least 2 sorted finite replicates")
	case d.Stats[0] < 0 || d.Stats[len(d.Stats)-1] > 1:
		return DrawdownBand{}, invalid("drawdowns must lie within [0, 1]")
	case !(level >= 0.5 && level < 1):
		return DrawdownBand{}, invalid("level must be in [0.5, 1), got %g", level)
	}
	return DrawdownBand{Length: length, Level: level, Dist: d}, nil
}

// BootstrapDrawdownBand draws the band: the stationary block bootstrap of
// the out-of-sample returns into cfg.BootstrapReplicates samples of n days,
// each reduced to its maximum drawdown.
func BootstrapDrawdownBand(oos []float64, n int, cfg DriftConfig, seed uint64) (DrawdownBand, error) {
	rc := bootstrapConfig(len(oos), cfg, seed, "drift/drawdown")
	if err := rc.Validate(len(oos)); err != nil {
		return DrawdownBand{}, fmt.Errorf("monitor: drawdown bootstrap: %w", err)
	}
	if n < 2 {
		return DrawdownBand{}, invalid("band length must be at least 2, got %d", n)
	}
	point, err := MaxDrawdown(oos)
	if err != nil {
		return DrawdownBand{}, fmt.Errorf("monitor: out-of-sample drawdown: %w", err)
	}
	rng := resample.NewSource(rc.Seed)
	stats := make([]float64, cfg.BootstrapReplicates)
	path := make([]float64, n)
	for i := range stats {
		idx, err := resample.Sequence(len(oos), n, rc, rng)
		if err != nil {
			return DrawdownBand{}, err
		}
		for j, k := range idx {
			path[j] = oos[k]
		}
		if stats[i], err = MaxDrawdown(path); err != nil {
			return DrawdownBand{}, fmt.Errorf("monitor: bootstrap drawdown: %w", err)
		}
	}
	sort.Float64s(stats)
	return NewDrawdownBand(resample.Distribution{Point: point, Stats: stats}, n, cfg.DrawdownSoftQuantile)
}

// Assess compares a live record of exactly Length days with the band and with
// hardMultiple times the baseline's maximum drawdown. The alarm is in the
// UPPER tail: a larger drawdown is worse. Exceeding the hard limit is a hard
// alarm, the band's quantile a soft one; both comparisons are strict.
func (b DrawdownBand) Assess(live []float64, baselineMaxDD, hardMultiple float64) (DrawdownResult, error) {
	switch {
	case len(live) != b.Length:
		return DrawdownResult{}, invalid("band is for %d days, live record has %d", b.Length, len(live))
	case !(baselineMaxDD > 0 && baselineMaxDD <= 1):
		return DrawdownResult{}, invalid("baseline drawdown must be in (0, 1], got %g", baselineMaxDD)
	case !(hardMultiple >= 1) || !finite(hardMultiple):
		return DrawdownResult{}, invalid("hard multiple must be at least 1 and finite, got %g", hardMultiple)
	}
	liveDD, err := MaxDrawdown(live)
	if err != nil {
		return DrawdownResult{}, fmt.Errorf("monitor: live drawdown: %w", err)
	}
	res := DrawdownResult{Evaluated: true, Days: len(live), Live: liveDD, Backtest: baselineMaxDD,
		HardLimit: hardMultiple * baselineMaxDD, SoftCut: b.Dist.Quantile(b.Level)}
	switch {
	case liveDD > res.HardLimit:
		res.Severity = SeverityHard
	case liveDD > res.SoftCut:
		res.Severity = SeveritySoft
	}
	return res, nil
}

// DrawdownCheck compares the live maximum drawdown with DrawdownHardMultiple
// times the baseline's, and with the DrawdownSoftQuantile quantile of the
// bootstrap distribution of maximum drawdowns of len(live)-day samples of the
// out-of-sample returns (see DrawdownBand).
func DrawdownCheck(oos, baseline, live []float64, cfg DriftConfig, seed uint64) (DrawdownResult, error) {
	n := len(live)
	if n < 2 {
		return DrawdownResult{}, invalid("drawdown check needs at least 2 live days, have %d", n)
	}
	base, err := MaxDrawdown(baseline)
	if err != nil {
		return DrawdownResult{}, fmt.Errorf("monitor: baseline drawdown: %w", err)
	}
	if !(base > 0) {
		return DrawdownResult{}, invalid("baseline has no drawdown, so a multiple of it means nothing")
	}
	band, err := BootstrapDrawdownBand(oos, n, cfg, seed)
	if err != nil {
		return DrawdownResult{}, err
	}
	return band.Assess(live, base, cfg.DrawdownHardMultiple)
}

// ---- Volatility --------------------------------------------------------------

// VolatilityDrift compares the live standard deviation of daily returns with
// the expected one: ratio = live / expected, outside
// [VolatilityMinRatio, VolatilityMaxRatio] is a soft alarm. A live ratio equal
// to either bound is inside the band.
func VolatilityDrift(expected float64, live []float64, cfg DriftConfig) (VolatilityResult, error) {
	if !(expected > 0) || !finite(expected) {
		return VolatilityResult{}, invalid("expected volatility must be positive and finite, got %g", expected)
	}
	if len(live) < 2 || !allFinite(live) {
		return VolatilityResult{}, invalid("volatility needs at least 2 finite live returns, have %d", len(live))
	}
	_, sd := meanSD(live)
	res := VolatilityResult{Evaluated: true, Days: len(live), Live: sd, Expected: expected, Ratio: sd / expected}
	if res.Ratio < cfg.VolatilityMinRatio || res.Ratio > cfg.VolatilityMaxRatio {
		res.Severity = SeveritySoft
	}
	return res, nil
}

// hasSpread reports whether a series with this mean and sample deviation has
// any spread. A constant series does not: its deviation is 0, or, because
// the mean of equal values is rounded, a few units in the last place of the
// mean, which would pass for a real deviation and then standardise everything
// by it.
func hasSpread(mean, sd float64) bool {
	return finite(sd) && sd > 1e-12*math.Max(math.Abs(mean), 1e-12)
}

// meanSD returns the mean and the sample (n-1) standard deviation. For fewer
// than two values the deviation is 0.
func meanSD(xs []float64) (mean, sd float64) {
	if len(xs) == 0 {
		return 0, 0
	}
	for _, x := range xs {
		mean += x
	}
	mean /= float64(len(xs))
	if len(xs) < 2 {
		return mean, 0
	}
	var ss float64
	for _, x := range xs {
		ss += (x - mean) * (x - mean)
	}
	return mean, math.Sqrt(ss / float64(len(xs)-1))
}
