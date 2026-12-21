package gauntlet_test

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/gauntlet"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

// auditRuns are runs of the given daily Sharpe ratios over the baseline's
// days.
func auditRuns(t *testing.T, in gauntlet.Input, prefix string, sharpes ...float64) []gauntlet.Run {
	t.Helper()
	days := in.Baseline.Series.Days
	out := make([]gauntlet.Run, len(sharpes))
	for i, sr := range sharpes {
		out[i] = gauntlet.Run{Label: prefix + string(rune('a'+i)), Series: withDailySharpe(t, days[0], len(days), sr)}
	}
	return out
}

// A baseline of daily Sharpe 0.10 keeps 0.08 when perturbed (retention
// 0.8); two random walks of daily Sharpe 0.01 and -0.03 average an annual
// Sharpe of -0.01 x sqrt(365); of nine controls one, at 0.12, beats the
// baseline and one, at exactly 0.10, ties it, so two are at or above it and
// p = (1 + 2) / (1 + 9) = 0.3, which fails the threshold of 0.1.
func TestAssessAuditMeasures(t *testing.T) {
	in := buildInput(t, 0.10, map[string]float64{"perturb:a:0.8": 0.09})
	perturbed := auditRuns(t, in, "audit:perturbed", 0.08)[0]
	in.Audit = &gauntlet.AuditRuns{
		Perturbed:   &perturbed,
		RandomWalks: auditRuns(t, in, "audit:random_walk:", 0.01, -0.03),
		Controls:    auditRuns(t, in, "audit:control:", 0.12, 0.10, -0.02, 0.01, 0.0, -0.05, 0.03, 0.02, -0.01),
	}
	a := gauntlet.Assess(in)
	m := a.Metrics
	if m.PerturbedSharpeRetention == nil || !near(*m.PerturbedSharpeRetention, 0.8, 1e-9) {
		t.Errorf("retention = %v (%v)", m.PerturbedSharpeRetention, a.Notes)
	}
	if m.RandomWalkSharpe == nil || !near(*m.RandomWalkSharpe, -0.01*math.Sqrt(365), 1e-9) {
		t.Errorf("random-walk Sharpe = %v", m.RandomWalkSharpe)
	}
	if m.NegativeControls == nil || *m.NegativeControls != 9 || m.NegativeControlP == nil || !near(*m.NegativeControlP, 0.3, 1e-12) {
		t.Errorf("controls = %v, p = %v", m.NegativeControls, m.NegativeControlP)
	}
	if a.Audit == nil || a.Audit.AtOrAbove != 2 || len(a.Audit.Controls) != 9 || a.Audit.Controls[0].Label != "audit:control:a" || len(a.Audit.RandomWalks) != 2 {
		t.Errorf("audit = %+v", a.Audit)
	}
	// G4 fails on the controls, and on the regime share, which needs
	// regimes this input does not have.
	res := gates.Evaluate(gates.DefaultThresholds().G4, m)
	var got []string
	for _, r := range res.Reasons {
		got = append(got, string(r.Code)+":"+r.Metric)
	}
	if want := []string{"metric_missing:max_regime_share", "negative_control_p_above_maximum:negative_control_p"}; !reflect.DeepEqual(got, want) {
		t.Errorf("G4 reasons = %v, want %v", got, want)
	}
}

// Without the audit runs the four metrics are missing, with a reason, and
// G4 fails on them; a baseline that loses has nothing to retain.
func TestAssessAuditNeedsItsRuns(t *testing.T) {
	a := gauntlet.Assess(buildInput(t, 0.10, nil))
	m := a.Metrics
	if m.PerturbedSharpeRetention != nil || m.RandomWalkSharpe != nil || m.NegativeControls != nil || m.NegativeControlP != nil || a.Audit != nil {
		t.Fatalf("metrics without runs: %+v", a.Audit)
	}
	for _, k := range []string{"perturbed_sharpe_retention", "random_walk_sharpe", "negative_controls", "negative_control_p"} {
		if a.Notes[k] == "" {
			t.Errorf("no note for %s", k)
		}
	}
	missing := 0
	for _, r := range gates.Evaluate(gates.DefaultThresholds().G4, m).Reasons {
		if r.Code == gates.CodeMetricMissing && (r.Metric == "random_walk_sharpe" || r.Metric == "negative_controls" || r.Metric == "negative_control_p" || r.Metric == "perturbed_sharpe_retention") {
			missing++
		}
	}
	if missing != 4 {
		t.Errorf("%d of the four audit metrics reported missing", missing)
	}

	in := buildInput(t, -0.05, nil)
	p := auditRuns(t, in, "audit:perturbed", 0.02)[0]
	in.Audit = &gauntlet.AuditRuns{Perturbed: &p}
	a = gauntlet.Assess(in)
	if a.Metrics.PerturbedSharpeRetention != nil || a.Notes["perturbed_sharpe_retention"] == "" || a.Audit.Perturbed == nil {
		t.Errorf("a losing baseline: %v %q", a.Metrics.PerturbedSharpeRetention, a.Notes["perturbed_sharpe_retention"])
	}
}

// The stress section by hand. The crash replay's window holds returns of
// +10%, -20% and +5%: compounded 1.1 x 0.8 x 1.05 - 1 = -7.6%, a drawdown
// of 20% from the peak of 1.1, a worst day of -20%. The baseline over the
// same days is shown beside it. Three bootstrap paths with Sharpes in
// increasing order summarise to their minimum, median and maximum, and one
// of them lost money. None of it reaches the metrics or the gates.
func TestAssessStressReportsAndIsNeverJudged(t *testing.T) {
	in := buildInput(t, 0.10, map[string]float64{"perturb:a:0.8": 0.09})
	plain := gauntlet.Assess(in)
	days := in.Baseline.Series.Days
	from := days[10]
	crashDays := []time.Time{days[10], days[11], days[12]}
	crash, err := gauntlet.NewSeries(crashDays, []float64{0.1, -0.2, 0.05}, []float64{1000, -2200, 440})
	if err != nil {
		t.Fatal(err)
	}
	in.Stress = []gauntlet.StressRun{
		{Label: "stress:crash:x", Scenario: "x", Kind: gauntlet.StressCrashReplay, From: from, To: from.Add(3 * gauntlet.Day), Series: crash, Deleveraged: 1, HaltRefusals: 2},
		{Label: "stress:regime_bootstrap:1", Kind: gauntlet.StressRegimeBootstrap, From: days[0], To: days[len(days)-1].Add(gauntlet.Day), Series: withDailySharpe(t, days[0], len(days), 0.05)},
		{Label: "stress:regime_bootstrap:2", Kind: gauntlet.StressRegimeBootstrap, From: days[0], To: days[len(days)-1].Add(gauntlet.Day), Series: withDailySharpe(t, days[0], len(days), -0.02)},
		{Label: "stress:regime_bootstrap:3", Kind: gauntlet.StressRegimeBootstrap, From: days[0], To: days[len(days)-1].Add(gauntlet.Day), Series: withDailySharpe(t, days[0], len(days), 0.08)},
	}
	in.StressSkipped = []gauntlet.StressSkip{{Scenario: "later", Reason: "after the seal"}}
	a := gauntlet.Assess(in)
	if !reflect.DeepEqual(a.Metrics, plain.Metrics) || !reflect.DeepEqual(gauntlet.Judge(in.Thresholds, a.Metrics), gauntlet.Judge(in.Thresholds, plain.Metrics)) {
		t.Fatal("stress runs changed the metrics or the verdict")
	}
	s := a.Stress
	if s == nil || len(s.Runs) != 4 || len(s.Skipped) != 1 {
		t.Fatalf("stress = %+v", s)
	}
	c := s.Runs[0]
	if c.Label != "stress:crash:x" || c.Days != 3 || !near(c.Return, 1.1*0.8*1.05-1, 1e-12) || !near(c.MaxDrawdown, 0.2, 1e-12) ||
		c.WorstDay != -0.2 || c.PnL != -760 || c.Deleveraged != 1 || c.HaltRefusals != 2 || c.Baseline == nil || c.Baseline.Days != 3 {
		t.Errorf("crash = %+v", c)
	}
	b := s.Bootstrap
	want := []float64{-0.02 * math.Sqrt(365), 0.05 * math.Sqrt(365), 0.08 * math.Sqrt(365)}
	if b == nil || b.Paths != 3 || !near(b.SharpeMin, want[0], 1e-9) || !near(b.SharpeMedian, want[1], 1e-9) || !near(b.SharpeMax, want[2], 1e-9) || !near(b.LossShare, 1.0/3, 1e-12) {
		t.Errorf("bootstrap = %+v", b)
	}
	if s.Runs[1].Baseline != nil {
		t.Error("a bootstrap path was compared with calendar days")
	}
}
