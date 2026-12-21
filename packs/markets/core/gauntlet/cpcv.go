package gauntlet

import (
	"fmt"
	"math"
	"time"

	"github.com/GeometerLabs/markets/core/validation/cvpaths"
	"github.com/GeometerLabs/markets/core/validation/folds"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

// CPCVSettings configures G2's combinatorial purged cross-validation.
type CPCVSettings struct {
	// Groups and TestGroups are N and k: the research days are cut into N
	// contiguous groups and every choice of k of them is held out once.
	Groups, TestGroups int
	// Purge is the label horizon of one daily return (a day's return is
	// known at the end of the day, so at least a day); Embargo is the gap kept
	// on both sides of every held-out run of groups.
	Purge, Embargo time.Duration
}

// CPCVResult is G2's combinatorial purged cross-validation evidence: the
// out-of-sample paths of choosing, on each split's training groups, the best
// of the baseline and its perturbed variants (core/validation/cvpaths).
type CPCVResult struct {
	Groups      int `json:"groups"`
	TestGroups  int `json:"test_groups"`
	PurgeDays   int `json:"purge_days"`
	EmbargoDays int `json:"embargo_days"`
	Splits      int `json:"splits"`
	Paths       int `json:"paths"`
	Days        int `json:"days"`
	// Candidates are the strategies chosen among, the baseline first;
	// Folded maps a scale-equivalent copy to the candidate it was folded
	// into, and Excluded names variants that do not cover every day.
	Candidates []string          `json:"candidates"`
	Folded     map[string]string `json:"folded,omitempty"`
	Excluded   []string          `json:"excluded,omitempty"`
	// BaselineChosen is how many splits chose the baseline.
	BaselineChosen int `json:"baseline_chosen"`
	// PathSharpes are the paths' annualised Sharpe ratios, in path order.
	PathSharpes []float64 `json:"path_sharpes"`
	// Level and Value are the quantile G2 judges; Median is the paths'
	// median.
	Level  float64 `json:"level"`
	Value  float64 `json:"value"`
	Median float64 `json:"median"`
}

// assessCPCV measures G2's combinatorial purged cross-validation. Specs have
// no fitted parameters, so a path differs from the baseline's own series only
// where the choice among the baseline and its variants, made on the training
// groups, differs from the baseline: what is tested is whether that choice,
// made on one part of the history, still earns on the rest. A spec with no
// perturbable parameter has one candidate and every path is its own series;
// the paths then say no more than the walk-forward, and the report says so by
// listing a single candidate.
func (a *Assessment) assessCPCV(in Input) {
	const metric = "cpcv_path_sharpe"
	base := in.Baseline.Series
	level := in.Thresholds.G2.CPCVPathQuantile
	if base.Len() == 0 {
		a.Notes[metric] = "no daily returns"
		return
	}
	columns := []Column{{Name: in.Baseline.Label, Series: base}}
	for _, p := range in.Perturbed {
		columns = append(columns, Column{Name: p.Label, Series: p.Series})
	}
	var used []Column
	var cols [][]float64
	var excluded []string
	for _, c := range columns {
		r, err := c.Series.ReturnsOn(base.Days)
		if err != nil {
			excluded = append(excluded, c.Name)
			continue
		}
		used, cols = append(used, c), append(cols, r)
	}
	if len(used) == 0 || used[0].Name != columns[0].Name {
		a.Notes[metric] = "the baseline does not cover its own days"
		return
	}
	used, cols, folded, err := foldEquivalent(base.Days, used, cols, in.EquivalenceTolerance)
	if err != nil {
		a.Notes[metric] = err.Error()
		return
	}
	matrix := make([][]float64, base.Len())
	for t := range matrix {
		matrix[t] = make([]float64, len(cols))
		for j := range cols {
			matrix[t][j] = cols[j][t]
		}
	}
	cfg := folds.CPCVConfig{Groups: in.CPCV.Groups, TestGroups: in.CPCV.TestGroups, Purge: in.CPCV.Purge, Embargo: in.CPCV.Embargo}
	res, err := cvpaths.Build(matrix, folds.FromTimes(base.Days), cfg)
	if err != nil {
		a.Notes[metric] = fmt.Sprintf("the CPCV paths could not be built: %v", err)
		return
	}
	scale := math.Sqrt(PeriodsPerYear)
	out := &CPCVResult{
		Groups: cfg.Groups, TestGroups: cfg.TestGroups, PurgeDays: int(cfg.Purge / Day), EmbargoDays: int(cfg.Embargo / Day),
		Splits: res.Splits, Paths: res.Paths, Days: base.Len(), Folded: folded, Excluded: excluded,
		BaselineChosen: res.Chosen(0), Level: level, Value: res.Quantile(level) * scale, Median: res.Quantile(0.5) * scale,
	}
	for _, c := range used {
		out.Candidates = append(out.Candidates, c.Name)
	}
	for _, s := range res.PathSharpes {
		out.PathSharpes = append(out.PathSharpes, s*scale)
	}
	if math.IsNaN(out.Value) {
		a.Notes[metric] = "the path quantile is undefined"
		return
	}
	a.CPCV = out
	a.Metrics.CPCVPathSharpe = &gates.Quantile{Level: level, Value: out.Value}
}
