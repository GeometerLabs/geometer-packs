package monitor

import (
	"fmt"
	"math"
	"sort"
)

// TrackingConfig sets the tracking band of a running version: adaptive
// conformal bands around its expected daily P&L and its modelled slippage,
// and a CUSUM of the shortfall of P&L against expectation. See Track.
type TrackingConfig struct {
	// Level is the coverage the bands aim at: with 0.9 a day falls outside
	// about one time in ten when the version tracks as it did before.
	Level float64 `json:"level"`
	// Gamma is the step size of adaptive conformal inference: how fast the
	// working level moves after a miss or a hit.
	Gamma float64 `json:"gamma"`
	// CalibrationDays is how many of the most recent residuals the band's
	// quantile is read from, and MinCalibrationDays how many are needed
	// before a band is formed; live days before that only calibrate.
	CalibrationDays    int `json:"calibration_days"`
	MinCalibrationDays int `json:"min_calibration_days"`
	// WindowDays is the trailing window, in judged days, over which misses
	// are counted, and MissSignificance the level of the binomial test that
	// turns too many misses into an alarm.
	WindowDays       int     `json:"window_days"`
	MissSignificance float64 `json:"miss_significance"`
	// CUSUMK and CUSUMH are the reference value and decision interval of the
	// one-sided CUSUM of live-minus-expected P&L, in standard deviations of
	// the calibration residuals.
	CUSUMK float64 `json:"cusum_k"`
	CUSUMH float64 `json:"cusum_h"`
}

// Validate implements part of Thresholds.Validate.
func (c TrackingConfig) Validate() error {
	return check("tracking",
		rule{"level", finite(c.Level) && inOpen(c.Level, 0.5, 1), "in (0.5, 1)"},
		rule{"gamma", finite(c.Gamma) && inHalfOpenHi(c.Gamma, 0, 0.1), "in [0, 0.1)"},
		rule{"min_calibration_days", c.MinCalibrationDays >= 10, "at least 10"},
		rule{"calibration_days", c.CalibrationDays >= c.MinCalibrationDays, "at least min_calibration_days"},
		rule{"window_days", c.WindowDays >= 7, "at least 7"},
		rule{"miss_significance", finite(c.MissSignificance) && inOpen(c.MissSignificance, 0, 0.5), "in (0, 0.5)"},
		rule{"cusum_k", finite(c.CUSUMK) && c.CUSUMK > 0, "positive and finite"},
		rule{"cusum_h", finite(c.CUSUMH) && c.CUSUMH > 0, "positive and finite"},
	)
}

// BandState says what a band made of one day.
type BandState string

// Band states.
const (
	// BandCalibrating: too few residuals yet to form a band; the day only
	// adds its residual to the calibration.
	BandCalibrating BandState = "calibrating"
	BandInside      BandState = "inside"
	BandOutside     BandState = "outside"
	// BandUnbounded: the working level had fallen so far that the band had no
	// upper end. The day is not a miss of adaptive conformal inference, but it
	// is not "inside the band" either: the band could not hold the residual
	// without giving up.
	BandUnbounded BandState = "unbounded"
)

// BandDay is one day of a band.
type BandDay struct {
	// Index is the 1-based position of the day in its series.
	Index    int     `json:"index"`
	Residual float64 `json:"residual"`
	// HalfWidth is the band's half width around the expectation (0 while
	// calibrating, MaxFloat64 when unbounded) and Level the working
	// miscoverage level the band was formed at.
	HalfWidth float64   `json:"half_width"`
	Level     float64   `json:"level"`
	State     BandState `json:"state"`
}

// BandReport is one adaptive conformal band over a series of residuals.
type BandReport struct {
	// Evaluated is whether any day was judged.
	Evaluated bool `json:"evaluated"`
	// Days counts the residuals, Calibrating those before the band formed and
	// Judged the rest. Misses counts the judged days outside the band or with
	// an unbounded band; Unbounded the latter alone.
	Days        int `json:"days"`
	Calibrating int `json:"calibrating"`
	Judged      int `json:"judged"`
	Misses      int `json:"misses"`
	Unbounded   int `json:"unbounded"`
	// MissRate is Misses over Judged, against the target Alpha = 1 - Level.
	MissRate float64 `json:"miss_rate"`
	Alpha    float64 `json:"alpha"`
	// FinalLevel is the working miscoverage level after the last day.
	FinalLevel float64 `json:"final_level"`
	// WindowJudged and WindowMisses are the judged days and misses among the
	// last WindowDays judged days, and MissBound the most misses in a window
	// of WindowJudged days that are not significant at MissSignificance.
	// Alarmed is set when a full window holds more.
	WindowJudged int  `json:"window_judged"`
	WindowMisses int  `json:"window_misses"`
	MissBound    int  `json:"miss_bound"`
	Alarmed      bool `json:"alarmed"`
	// RMS is the root mean square of the residuals the band first formed on:
	// the scale the P&L CUSUM standardises with.
	RMS     float64   `json:"rms"`
	PerDays []BandDay `json:"per_day"`
}

// conformalBand runs adaptive conformal inference (Gibbs and Candès 2021,
// "Adaptive conformal inference under distribution shift", NeurIPS) over
// live residuals, with absolute residuals as the nonconformity score.
//
// The calibration set on a day is the last CalibrationDays residuals before
// it, reference residuals first (the previous stage's), then live ones. With
// m of them and working level alpha_t, the band's half width is the
// ceil((1 - alpha_t)(m + 1))-th smallest score: the split-conformal quantile,
// which covers a new exchangeable residual with probability at least
// 1 - alpha_t. A rank above m means no upper end (unbounded), and alpha_t >= 1
// an empty band. The day is inside when its score is at most the half width.
// After it, alpha_(t+1) = alpha_t + gamma (alpha - err_t), where err_t is 1 for
// a residual outside the band: a miss widens the next band and a hit narrows
// it. Whatever the residuals do, the miss rate over T judged days is within
// (max(alpha, 1 - alpha) + gamma) / (gamma T) of alpha (Gibbs and Candès,
// Proposition 4.1), so it is the band's width and the trailing count of
// misses, not the long-run rate, that show a version which stopped tracking.
func conformalBand(reference, live []float64, cfg TrackingConfig) BandReport {
	alpha := 1 - cfg.Level
	rep := BandReport{Days: len(live), Alpha: alpha, FinalLevel: alpha, PerDays: make([]BandDay, 0, len(live))}
	history := append([]float64{}, reference...)
	level := alpha
	var misses []bool
	rmsSet := false
	if len(history) >= cfg.MinCalibrationDays {
		rep.RMS, rmsSet = rootMeanSquare(history[max(0, len(history)-cfg.CalibrationDays):]), true
	}
	for i, r := range live {
		day := BandDay{Index: i + 1, Residual: r}
		calib := history[max(0, len(history)-cfg.CalibrationDays):]
		if len(calib) < cfg.MinCalibrationDays {
			day.State = BandCalibrating
			rep.Calibrating++
		} else {
			if !rmsSet {
				rep.RMS, rmsSet = rootMeanSquare(calib), true
			}
			day.Level = level
			half, bounded := conformalQuantile(calib, level)
			score := math.Abs(r)
			err := 0.0
			switch {
			case !bounded:
				day.State, day.HalfWidth = BandUnbounded, math.MaxFloat64
				rep.Unbounded++
			case score <= half:
				day.State, day.HalfWidth = BandInside, half
			default:
				day.State, day.HalfWidth, err = BandOutside, half, 1
			}
			miss := day.State != BandInside
			if miss {
				rep.Misses++
			}
			misses = append(misses, miss)
			rep.Judged++
			level += cfg.Gamma * (alpha - err)
		}
		rep.PerDays = append(rep.PerDays, day)
		history = append(history, r)
	}
	rep.FinalLevel = level
	rep.Evaluated = rep.Judged > 0
	if rep.Judged > 0 {
		rep.MissRate = float64(rep.Misses) / float64(rep.Judged)
	}
	window := misses[max(0, len(misses)-cfg.WindowDays):]
	rep.WindowJudged = len(window)
	for _, m := range window {
		if m {
			rep.WindowMisses++
		}
	}
	if rep.WindowJudged > 0 {
		rep.MissBound = binomialMissBound(rep.WindowJudged, alpha, cfg.MissSignificance)
		// Only a full window alarms: a few early days prove little either way,
		// and the CUSUM watches them.
		rep.Alarmed = rep.WindowJudged == cfg.WindowDays && rep.WindowMisses > rep.MissBound
	}
	return rep
}

// conformalQuantile is the split-conformal quantile of scores at miscoverage
// level: the ceil((1 - level)(m + 1))-th smallest absolute score of m. It
// reports false when the band has no upper end (a rank above m, or a level
// at or below 0). A level of 1 or more gives the empty band, half width -1.
func conformalQuantile(residuals []float64, level float64) (float64, bool) {
	if level <= 0 {
		return 0, false
	}
	if level >= 1 {
		return -1, true
	}
	m := len(residuals)
	k := int(math.Ceil((1 - level) * float64(m+1)))
	if k > m {
		return 0, false
	}
	if k < 1 {
		k = 1
	}
	scores := make([]float64, m)
	for i, r := range residuals {
		scores[i] = math.Abs(r)
	}
	sort.Float64s(scores)
	return scores[k-1], true
}

func rootMeanSquare(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	var ss float64
	for _, x := range xs {
		ss += x * x
	}
	return math.Sqrt(ss / float64(len(xs)))
}

// TrackingInput is what the tracking band compares.
type TrackingInput struct {
	// Live and Expected are the running version's daily returns (net P&L over
	// the capital in force) and what the model expected of the same days: a
	// backtest of the day's own recorded events with the evaluation's
	// settings, or the evaluation baseline's daily figure. They are
	// day-aligned and equally long.
	Live     []float64
	Expected []float64
	// Reference are earlier residuals, live minus expected, from the stage
	// before (paper for live), oldest first: the band is first calibrated on
	// them. Without them the first MinCalibrationDays live days calibrate.
	Reference []float64
	// SlippageExcess is, for each day with fills, the mean realised slippage
	// less the modelled one, in basis points, oldest first, and
	// SlippageReference the same from the stage before.
	SlippageExcess    []float64
	SlippageReference []float64
}

// TrackingReport is the tracking band of a running version.
type TrackingReport struct {
	// PnL is the band around expected daily P&L and Slippage the band around
	// modelled slippage.
	PnL      BandReport `json:"pnl"`
	Slippage BandReport `json:"slippage"`
	// CUSUM runs on the judged days of the P&L band, on the residuals
	// standardised by the RMS of the residuals the band first formed on, with
	// mean 0: it accumulates while live P&L runs below expectation. Its days
	// count judged days; the alarm's Day is the live day.
	CUSUM CUSUMResult `json:"cusum"`
	// Alarms lists the P&L band, slippage band and CUSUM alarms, in that
	// order. Each is soft: it asks for less capital.
	Alarms []Alarm `json:"alarms"`
}

// Tracking checks.
const (
	CheckTrackingPnL      Check = "tracking_pnl_band"
	CheckTrackingSlippage Check = "tracking_slippage_band"
	CheckTrackingCUSUM    Check = "tracking_cusum"
)

// Track defines "inside the tracking band" (upgrade V13): adaptive conformal
// bands around expected daily P&L and around modelled slippage
// (conformalBand), each alarming when its misses over the trailing window are
// more than a binomial test at MissSignificance allows, and a one-sided CUSUM
// (Page 1954, "Continuous inspection schemes", Biometrika 41) of live-minus-
// expected P&L that alarms when live keeps falling short. Every alarm is soft:
// it de-risks (reduce_cap) rather than demotes, and the stage gate G8 fails on
// any.
//
// The miss test treats the window's misses as binomial at 1 - Level. They
// are not quite: the days share a calibration set, which spreads the count,
// and adaptive conformal inference makes misses repel each other, which
// narrows it; the tests measure the resulting false-alarm rate at the
// defaults.
func Track(in TrackingInput, cfg TrackingConfig) (TrackingReport, error) {
	if err := cfg.Validate(); err != nil {
		return TrackingReport{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	switch {
	case len(in.Live) != len(in.Expected):
		return TrackingReport{}, invalid("%d live days and %d expected", len(in.Live), len(in.Expected))
	case !allFinite(in.Live), !allFinite(in.Expected), !allFinite(in.Reference), !allFinite(in.SlippageExcess), !allFinite(in.SlippageReference):
		return TrackingReport{}, invalid("tracking series must be finite")
	}
	residuals := make([]float64, len(in.Live))
	for i := range in.Live {
		residuals[i] = in.Live[i] - in.Expected[i]
	}
	rep := TrackingReport{Alarms: []Alarm{}}
	rep.PnL = conformalBand(in.Reference, residuals, cfg)
	rep.Slippage = conformalBand(in.SlippageReference, in.SlippageExcess, cfg)

	judged := make([]float64, 0, rep.PnL.Judged)
	for _, d := range rep.PnL.PerDays {
		if d.State != BandCalibrating {
			judged = append(judged, d.Residual)
		}
	}
	rep.CUSUM = CUSUMResult{K: cfg.CUSUMK, H: cfg.CUSUMH, Days: len(judged)}
	if len(judged) > 0 && rep.PnL.RMS > 0 {
		c, err := CUSUM(judged, 0, rep.PnL.RMS, cfg.CUSUMK, cfg.CUSUMH)
		if err != nil {
			return TrackingReport{}, err
		}
		rep.CUSUM = c
	}

	if rep.PnL.Alarmed {
		rep.Alarms = append(rep.Alarms, Alarm{Check: CheckTrackingPnL, Severity: SeveritySoft, Code: CodeTrackingPnLOutsideBand,
			Metric: "tracking.pnl.window_misses", Op: OpAtMost, Threshold: float64(rep.PnL.MissBound), Observed: float64(rep.PnL.WindowMisses)})
	}
	if rep.Slippage.Alarmed {
		rep.Alarms = append(rep.Alarms, Alarm{Check: CheckTrackingSlippage, Severity: SeveritySoft, Code: CodeTrackingSlippageOutsideBand,
			Metric: "tracking.slippage.window_misses", Op: OpAtMost, Threshold: float64(rep.Slippage.MissBound), Observed: float64(rep.Slippage.WindowMisses)})
	}
	if rep.CUSUM.Alarmed {
		rep.Alarms = append(rep.Alarms, Alarm{Check: CheckTrackingCUSUM, Severity: SeveritySoft, Code: CodeTrackingCUSUM,
			Metric: "tracking.cusum.statistic", Op: OpAtMost, Threshold: rep.CUSUM.H, Observed: rep.CUSUM.AtAlarm, Day: rep.PnL.Calibrating + rep.CUSUM.AlarmDay})
	}
	return rep, nil
}
