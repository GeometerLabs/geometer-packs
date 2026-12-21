package gauntlet

import (
	"math"
	"sort"
	"strings"
	"time"
)

// Stress kinds.
const (
	// StressCrashReplay replays a crash day of the research period with
	// venue shocks injected.
	StressCrashReplay = "crash_replay"
	// StressAnalogue applies the shocks of a crash that falls after the
	// seal to a research-period window, because its own data must not be
	// read.
	StressAnalogue = "synthetic_analogue"
	// StressRegimeBootstrap is the research period's days in a new order
	// drawn by the regime-switching bootstrap.
	StressRegimeBootstrap = "regime_bootstrap"
)

// StressRun is one stress run reduced to what the report shows.
type StressRun struct {
	// Label is the run's role, such as "stress:crash:2025-10-10".
	Label    string
	Scenario string
	Kind     string
	// From and To bound the days the results are shown for: a crash
	// replay's window, or a bootstrap path's whole run.
	From, To time.Time
	Series   Series
	// Deleveraged, Liquidations and HaltRefusals count what the venue did:
	// positions cut by ADL, positions liquidated, orders refused in a halt.
	Deleveraged, Liquidations, HaltRefusals int
	// Note says what the scenario is and what it assumes.
	Note string
}

// StressSkip is a scenario that was not run, and why.
type StressSkip struct {
	Scenario string `json:"scenario"`
	Reason   string `json:"reason"`
}

// WindowOutcome is a run's result over a window of days.
type WindowOutcome struct {
	Days int `json:"days"`
	// Return is compounded over the window; MaxDrawdown is the largest fall
	// of the compounded equity from a peak within it; WorstDay is the
	// lowest daily return; PnL is the sum of daily P&L.
	Return      float64 `json:"return"`
	MaxDrawdown float64 `json:"max_drawdown"`
	WorstDay    float64 `json:"worst_day"`
	PnL         float64 `json:"pnl"`
}

// StressOutcome is one stress run's result.
type StressOutcome struct {
	Label    string    `json:"label"`
	Scenario string    `json:"scenario"`
	Kind     string    `json:"kind"`
	From     time.Time `json:"from"`
	To       time.Time `json:"to"`
	WindowOutcome
	Sharpe       float64 `json:"sharpe"`
	Deleveraged  int     `json:"deleveraged"`
	Liquidations int     `json:"liquidations"`
	HaltRefusals int     `json:"halt_refusals"`
	// Baseline is the baseline run over the same days, for comparison. A
	// bootstrap path's days are not the calendar's, so it has none.
	Baseline *WindowOutcome `json:"baseline,omitempty"`
	Note     string         `json:"note,omitempty"`
}

// BootstrapPaths summarises the regime-bootstrap paths.
type BootstrapPaths struct {
	Paths        int     `json:"paths"`
	SharpeMin    float64 `json:"sharpe_min"`
	SharpeMedian float64 `json:"sharpe_median"`
	SharpeMax    float64 `json:"sharpe_max"`
	// LossShare is the share of paths that lost money; WorstDrawdown the
	// largest drawdown on any path.
	LossShare     float64 `json:"loss_share"`
	WorstDrawdown float64 `json:"worst_drawdown"`
}

// StressResult is the stress section of an assessment. It is information
// for the people who decide on a strategy: no gate reads it, Judge never
// sees it, and nothing in it is evidence that a strategy works.
type StressResult struct {
	Runs      []StressOutcome `json:"runs"`
	Bootstrap *BootstrapPaths `json:"regime_bootstrap,omitempty"`
	Skipped   []StressSkip    `json:"skipped"`
}

// outcome measures a series of daily returns.
func outcome(s Series) WindowOutcome {
	w := WindowOutcome{Days: s.Len()}
	equity, peak := 1.0, 1.0
	for i, r := range s.Returns {
		equity *= 1 + r
		peak = math.Max(peak, equity)
		w.MaxDrawdown = math.Max(w.MaxDrawdown, 1-equity/peak)
		if i == 0 || r < w.WorstDay {
			w.WorstDay = r
		}
		w.PnL += s.PnL[i]
	}
	w.Return = equity - 1
	return w
}

// assessStress summarises the stress runs. Every crash replay is shown
// beside the baseline over the same days, so the cost of the injected
// shocks can be read off; the bootstrap paths are summarised as a
// distribution.
func (a *Assessment) assessStress(in Input) {
	if len(in.Stress) == 0 && len(in.StressSkipped) == 0 {
		return
	}
	res := &StressResult{Runs: []StressOutcome{}, Skipped: append([]StressSkip{}, in.StressSkipped...)}
	var paths []StressOutcome
	for _, r := range in.Stress {
		window := r.Series.Window(r.From, r.To)
		o := StressOutcome{
			Label: r.Label, Scenario: r.Scenario, Kind: r.Kind, From: r.From, To: r.To, WindowOutcome: outcome(window),
			Sharpe: AnnualSharpe(window.Returns), Deleveraged: r.Deleveraged, Liquidations: r.Liquidations, HaltRefusals: r.HaltRefusals, Note: r.Note,
		}
		if r.Kind != StressRegimeBootstrap {
			b := outcome(in.Baseline.Series.Window(r.From, r.To))
			o.Baseline = &b
		}
		res.Runs = append(res.Runs, o)
		if r.Kind == StressRegimeBootstrap {
			paths = append(paths, o)
		}
	}
	sort.Slice(res.Runs, func(i, j int) bool { return res.Runs[i].Label < res.Runs[j].Label })
	sort.Slice(res.Skipped, func(i, j int) bool { return strings.Compare(res.Skipped[i].Scenario, res.Skipped[j].Scenario) < 0 })
	if len(paths) > 0 {
		sharpes := make([]float64, len(paths))
		b := &BootstrapPaths{Paths: len(paths)}
		losses := 0
		for i, p := range paths {
			sharpes[i] = p.Sharpe
			if p.Return < 0 {
				losses++
			}
			b.WorstDrawdown = math.Max(b.WorstDrawdown, p.MaxDrawdown)
		}
		sort.Float64s(sharpes)
		b.SharpeMin, b.SharpeMax = sharpes[0], sharpes[len(sharpes)-1]
		b.SharpeMedian = sharpes[len(sharpes)/2]
		if len(sharpes)%2 == 0 {
			b.SharpeMedian = (sharpes[len(sharpes)/2-1] + sharpes[len(sharpes)/2]) / 2
		}
		b.LossShare = float64(losses) / float64(len(paths))
		res.Bootstrap = b
	}
	a.Stress = res
}
