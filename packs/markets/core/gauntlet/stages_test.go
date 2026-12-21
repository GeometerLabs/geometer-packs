package gauntlet

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/contribution"
	"github.com/GeometerLabs/markets/core/holdout"
	"github.com/GeometerLabs/markets/core/validation/gates"
)

const stagesDoc = `{
  "version": 1,
  "families": {
    "default": {
      "screen": {"block_days": 365, "min_sharpe": 0, "min_trades": 10},
      "contribution": {"min_residual_sharpe": 0, "max_book_correlation": 0.7, "min_book_sharpe_gain": 0}
    },
    "trend": {
      "screen": {"block_days": 180, "min_sharpe": 0.2, "min_trades": 20},
      "contribution": {"min_residual_sharpe": 0.3, "max_book_correlation": 0.6, "min_book_sharpe_gain": 0.05}
    }
  }
}`

func TestStageThresholdsDecodeStrictly(t *testing.T) {
	st, err := DecodeStageThresholds([]byte(stagesDoc))
	if err != nil {
		t.Fatal(err)
	}
	f, fam, err := st.For("trend", "default")
	if err != nil || fam != "trend" || f.Screen.BlockDays != 180 || f.Contribution.MaxBookCorrelation != 0.6 {
		t.Fatalf("%+v %s %v", f, fam, err)
	}
	if f, fam, err = st.For("funding-carry", "default"); err != nil || fam != "default" || f.Screen.MinTrades != 10 {
		t.Fatalf("the fallback: %+v %s %v", f, fam, err)
	}
	if _, _, err := st.For("x", "y"); !errors.Is(err, ErrStageThresholds) {
		t.Error("no family and no fallback")
	}
	for name, doc := range map[string]string{
		"missing threshold": strings.Replace(stagesDoc, `"min_trades": 10`, `"min_trades_x": 10`, 1),
		"left out":          strings.Replace(stagesDoc, `, "min_trades": 20`, ``, 1),
		"null":              strings.Replace(stagesDoc, `"min_sharpe": 0.2`, `"min_sharpe": null`, 1),
		"trailing":          stagesDoc + "{}",
		"wrong version":     strings.Replace(stagesDoc, `"version": 1`, `"version": 2`, 1),
		"short block":       strings.Replace(stagesDoc, `"block_days": 180`, `"block_days": 5`, 1),
		"correlation 2":     strings.Replace(stagesDoc, `"max_book_correlation": 0.6`, `"max_book_correlation": 2`, 1),
		"no families":       `{"version": 1, "families": {}}`,
		"negative trades":   strings.Replace(stagesDoc, `"min_trades": 20`, `"min_trades": -1`, 1),
	} {
		if _, err := DecodeStageThresholds([]byte(doc)); !errors.Is(err, ErrStageThresholds) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func dailySeries(t *testing.T, returns []float64) Series {
	t.Helper()
	days := make([]time.Time, len(returns))
	pnl := make([]float64, len(returns))
	for i := range returns {
		days[i] = time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(i) * Day)
		pnl[i] = 1000 * returns[i]
	}
	s, err := NewSeries(days, returns, pnl)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func codesOf(r gates.Result) []gates.Code {
	out := []gates.Code{}
	for _, x := range r.Reasons {
		out = append(out, x.Code)
	}
	return out
}

func TestTheScreenJudgesTheOldestBlock(t *testing.T) {
	th := ScreenThresholds{BlockDays: 365, MinSharpe: 0, MinTrades: 3}
	up := dailySeries(t, []float64{0.01, -0.002, 0.004, 0.006, -0.001, 0.003})
	down := dailySeries(t, []float64{-0.01, 0.002, -0.004, -0.006, 0.001, -0.003})
	trades := make([]Trade, 3)
	for name, c := range map[string]struct {
		in   ScreenInput
		want []gates.Code
	}{
		"pass":      {ScreenInput{Thresholds: th, Series: up, Trades: trades}, []gates.Code{}},
		"loses":     {ScreenInput{Thresholds: th, Series: down, Trades: trades}, []gates.Code{CodeScreenSharpeNotAboveMinimum}},
		"too quiet": {ScreenInput{Thresholds: th, Series: up, Trades: trades[:1]}, []gates.Code{CodeScreenTradesBelowMinimum}},
		"no run":    {ScreenInput{Thresholds: th, Skipped: "the block leaves no days after the warm-up"}, []gates.Code{gates.CodeMetricMissing, CodeScreenTradesBelowMinimum}},
	} {
		rec := AssessScreen(c.in)
		r := JudgeScreen(th, rec)
		if got := codesOf(r); !reflect.DeepEqual(got, c.want) || r.Passed != (len(c.want) == 0) || r.Gate != IDScreen {
			t.Errorf("%s: %v %+v", name, got, r)
		}
		if name == "no run" && rec.Notes["screen_sharpe"] == "" {
			t.Errorf("no note for the missing Sharpe ratio")
		}
		if name == "pass" && (rec.Sharpe == nil || rec.NetPnL == nil || rec.Days != 6 || rec.Trades != 3) {
			t.Errorf("record %+v", rec)
		}
	}
}

func TestContributionIsJudgedWithG1(t *testing.T) {
	th := ContributionThresholds{MinResidualSharpe: 0.5, MaxBookCorrelation: 0.7, MinBookSharpeGain: 0}
	f := func(x float64) *float64 { return &x }
	result := func(rs float64, corr, gain *float64) ContributionRecord {
		return ContributionRecord{Result: &contribution.Result{ResidualSharpe: rs, Book: contribution.BookStats{Correlation: corr, SharpeGain: gain}}}
	}
	g1 := gates.Result{Gate: gates.IDG1, Passed: true, Reasons: []gates.Reason{}}
	failedG1 := gates.Result{Gate: gates.IDG1, Reasons: []gates.Reason{{Gate: gates.IDG1, Code: gates.CodeTradesBelowMinimum, Metric: "trades"}}}
	for name, c := range map[string]struct {
		g1    gates.Result
		rec   ContributionRecord
		empty bool
		want  []gates.Code
	}{
		"empty book, alpha":    {g1, result(0.9, nil, nil), true, []gates.Code{}},
		"empty book, no alpha": {g1, result(0.4, nil, nil), true, []gates.Code{CodeResidualSharpeNotAboveMinimum}},
		"not measured":         {g1, ContributionRecord{Note: "too few days"}, true, []gates.Code{gates.CodeMetricMissing}},
		"book, all good":       {g1, result(0.9, f(0.2), f(0.1)), false, []gates.Code{}},
		"a copy of the book":   {g1, result(0.9, f(0.95), f(-0.01)), false, []gates.Code{CodeBookCorrelationAboveMaximum, CodeBookSharpeGainNotAboveMinimum}},
		"book not measured":    {g1, result(0.9, nil, nil), false, []gates.Code{gates.CodeMetricMissing, gates.CodeMetricMissing}},
		"G1 already failed":    {failedG1, result(0.9, nil, nil), true, []gates.Code{gates.CodeTradesBelowMinimum}},
		"correlation at limit": {g1, result(0.9, f(0.7), f(0.01)), false, []gates.Code{}},
	} {
		r := JudgeContribution(c.g1, th, c.rec, c.empty)
		if got := codesOf(r); !reflect.DeepEqual(got, c.want) || r.Passed != (len(c.want) == 0) || r.Gate != gates.IDG1 {
			t.Errorf("%s: %v", name, got)
		}
		if c.empty && !reflect.DeepEqual(r.Waived, []string{"book_correlation", "book_sharpe_gain"}) {
			t.Errorf("%s: waived %v", name, r.Waived)
		}
	}
	if len(failedG1.Reasons) != 1 {
		t.Error("judging changed the result it was given")
	}
}

func holdoutWith(sharpe float64) HoldoutResult {
	return HoldoutResult{Metrics: gates.Metrics{HoldoutSharpe: &sharpe, WalkForwardInterval: &gates.Interval{Level: 0.9, Lo: -1, Hi: 8}}}
}

func TestG5NeedsThePValueWithinTheTestLevel(t *testing.T) {
	th := gates.DefaultThresholds()
	ho := holdoutWith(3)
	pass := JudgeHoldoutOnline(th, ho.Metrics, &holdout.SharpeTest{P: 0.004}, 0.005)
	fail := JudgeHoldoutOnline(th, ho.Metrics, &holdout.SharpeTest{P: 0.006}, 0.005)
	missing := JudgeHoldoutOnline(th, ho.Metrics, nil, 0.005)
	if !pass.Passed || !reflect.DeepEqual(codesOf(fail), []gates.Code{CodeHoldoutPValueAboveTestLevel}) || fail.Reasons[0].Threshold != 0.005 ||
		!reflect.DeepEqual(codesOf(missing), []gates.Code{gates.CodeMetricMissing}) {
		t.Errorf("%+v %+v %+v", pass, fail, missing)
	}
	// The G5 thresholds still apply on their own.
	low := holdoutWith(-0.5)
	if r := JudgeHoldoutOnline(th, low.Metrics, &holdout.SharpeTest{P: 0.001}, 0.005); r.Passed || r.Reasons[0].Code != gates.CodeHoldoutSharpeNotAboveMinimum {
		t.Errorf("%+v", r)
	}
}

// The research side's answer is G5 judged on a noisy Sharpe ratio: the same
// for the same seed, the true answer with no noise, and a coin flip only near
// the boundary.
func TestTheResearchSideGetsANoisedAnswer(t *testing.T) {
	th := gates.DefaultThresholds()
	test := func(sr float64, n int) *holdout.SharpeTest {
		st := &holdout.SharpeTest{Sharpe: sr / math.Sqrt(PeriodsPerYear), Skew: 0, Kurtosis: 3, Observations: n}
		st.P, _ = holdout.PValueAt(st.Sharpe, n, 0, 3)
		return st
	}
	const level = 0.02
	far := holdoutWith(5)
	// p = 0.02 over 181 days is z = 2.054, a daily Sharpe ratio of
	// 2.054/sqrt(180) = 0.153, 2.93 a year: on the boundary.
	near := holdoutWith(2.925)
	a, da := NoisedHoldoutPassed(th, far, test(5, 181), level, 42, 0.5)
	b, db := NoisedHoldoutPassed(th, far, test(5, 181), level, 42, 0.5)
	if a != b || da != db || da == 0 {
		t.Fatal("not deterministic")
	}
	if p, d := NoisedHoldoutPassed(th, near, test(2.925, 181), level, 42, 0); d != 0 || p != JudgeHoldoutOnline(th, near.Metrics, test(2.925, 181), level).Passed {
		t.Error("no noise is the true answer")
	}
	farPass, nearPass := 0, 0
	for seed := uint64(1); seed <= 2000; seed++ {
		if ok, _ := NoisedHoldoutPassed(th, far, test(5, 181), level, seed, 0.5); ok {
			farPass++
		}
		if ok, _ := NoisedHoldoutPassed(th, near, test(2.925, 181), level, seed, 0.5); ok {
			nearPass++
		}
	}
	if farPass < 1950 || nearPass < 600 || nearPass > 1400 {
		t.Errorf("far from the boundary %d of 2000 pass, on it %d", farPass, nearPass)
	}
}
