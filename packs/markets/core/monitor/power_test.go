package monitor_test

import (
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
)

// twoPoint is n daily returns alternating a+x and a-x: skew 0 and raw
// kurtosis 1, so the variance term of the Sharpe estimator,
// 1 - skew SR + (kurt-1)/4 SR^2, is 1 at every SR and the closed forms below
// need no estimate of either.
func twoPoint(n int, a, x float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = a + x
		if i%2 == 1 {
			out[i] = a - x
		}
	}
	return out
}

// G6 and G7 read the record as the test of no edge. With V = 1, n = 14 and
// a target of 1 a year (tau = 1/sqrt(365) a day) at the 5% level:
//
//	c       = z(0.95) / sqrt(13)                    = 8.7157 a year
//	power   = 1 - Phi(z(0.95) - tau sqrt(13))       = 0.072678
//	P(real) = 0.1 power / (0.1 power + 0.9 x 0.05) = 0.13905
//	days    = 1 + ((z(0.95) + z(0.8)) / tau)^2      = 2257.63
//	MinTRL  = 1 + (z(0.95) / SR)^2, SR = 0.001 / (0.01 sqrt(14/13)) = 292.366
//
// the numbers core/validation/overfit's power tests reproduce: 14 days cannot
// tell a Sharpe ratio of 1 from none, and 80% power takes about 2,258 days.
func TestStagePowerOfTheTestOfNoEdge(t *testing.T) {
	cfg := monitor.DefaultThresholds().Power
	for _, gate := range []monitor.GateID{monitor.IDG6, monitor.IDG7} {
		r := monitor.StagePower(monitor.PowerInput{Gate: gate, Returns: twoPoint(14, 0.001, 0.01)}, cfg, 365)
		if r.Gate != gate || r.Observations != 14 || r.TargetSharpe != 1 || r.BaseRate != 0.1 || r.NullPassRate != 0.05 {
			t.Fatalf("%s: %+v", gate, r)
		}
		near(t, "critical", r.CriticalSharpe, 8.715695, 1e-5)
		near(t, "power", r.Power, 0.0726783, 1e-6)
		near(t, "size", r.Size, 0.05, 1e-9)
		near(t, "P(real)", r.ProbabilityReal, 0.1390497, 1e-6)
		near(t, "observed", r.ObservedSharpe, 1.841001, 1e-5)
		if r.MinTrackRecordDays == nil || r.DaysForPower == nil || r.Note != "" {
			t.Fatalf("%s: %+v", gate, r)
		}
		near(t, "MinTRL", *r.MinTrackRecordDays, 292.3662, 1e-3)
		near(t, "days for power", *r.DaysForPower, 2257.633, 1e-2)
	}
	// A record with no edge has no minimum track record length, and says why.
	r := monitor.StagePower(monitor.PowerInput{Gate: monitor.IDG6, Returns: twoPoint(14, -0.001, 0.01)}, cfg, 365)
	if r.MinTrackRecordDays != nil || r.DaysForPower == nil || !strings.Contains(r.Note, "no track record is long enough") {
		t.Errorf("no edge: %+v", r)
	}
	// Too short a record, or a flat one, is a note, never an error.
	for _, returns := range [][]float64{{0.01, 0.02}, twoPoint(14, 0.001, 0)} {
		if r := monitor.StagePower(monitor.PowerInput{Gate: monitor.IDG7, Returns: returns}, cfg, 365); r.Note == "" || r.Power != 0 {
			t.Errorf("%v: %+v", returns, r)
		}
	}
}

// G8's Sharpe check passes unless live is significantly below the
// evaluation's lower bound B = 0.3: with V = 1, n = 56 and the 90% interval,
//
//	c       = B/sqrt(365) - z(0.95)/sqrt(55)      = -3.93733 a year
//	size    = 1 - Phi(c sqrt(55))                 = 0.936793
//	power   = 1 - Phi((c - tau) sqrt(55))         = 0.972354
//	P(real) = 0.1 power / (0.1 power + 0.9 size) = 0.103404
//	MinTRL  = 1 + (z(0.95) / (SR - b))^2         = 389.972
//	days    = 1 + ((z(0.95) + z(0.8)) / (tau - b))^2 = 4606.37
//
// A G8 pass is evidence that live is not worse, not that it is real.
func TestStagePowerOfG8sCheck(t *testing.T) {
	cfg := monitor.DefaultThresholds().Power
	bound := 0.3
	r := monitor.StagePower(monitor.PowerInput{Gate: monitor.IDG8, Returns: twoPoint(56, 0.001, 0.01), Bound: &bound, Level: 0.9}, cfg, 365)
	near(t, "critical", r.CriticalSharpe, -3.937331, 1e-5)
	near(t, "size", r.Size, 0.9367933, 1e-6)
	near(t, "power", r.Power, 0.9723544, 1e-6)
	near(t, "P(real)", r.ProbabilityReal, 0.1034035, 1e-6)
	if r.MinTrackRecordDays == nil || r.DaysForPower == nil || r.Note != "" {
		t.Fatalf("G8: %+v", r)
	}
	near(t, "MinTRL", *r.MinTrackRecordDays, 389.9719, 1e-3)
	near(t, "days for power", *r.DaysForPower, 4606.374, 1e-2)
	// Without the evaluation's bound there is no test to read.
	if r := monitor.StagePower(monitor.PowerInput{Gate: monitor.IDG8, Returns: twoPoint(56, 0.001, 0.01), Level: 0.9}, cfg, 365); r.Note == "" || r.Power != 0 {
		t.Errorf("no bound: %+v", r)
	}
}

// The power analysis is reported, never judged: a gate's verdict is the same
// with or without it.
func TestPowerIsNotJudged(t *testing.T) {
	th := monitor.DefaultThresholds()
	days := 14
	e := monitor.Evidence{Days: &days}
	without := monitor.Evaluate(th.G6, e)
	pw := monitor.StagePower(monitor.PowerInput{Gate: monitor.IDG6, Returns: twoPoint(14, 0.001, 0.01)}, th.Power, th.Drift.PeriodsPerYear)
	e.Power = &pw
	with := monitor.Evaluate(th.G6, e)
	if len(with.Reasons) != len(without.Reasons) || with.Passed != without.Passed || with.Extend != without.Extend {
		t.Errorf("with power %+v, without %+v", with, without)
	}
	for _, r := range with.Reasons {
		if strings.HasPrefix(r.Metric, "power") {
			t.Errorf("a reason on the power analysis: %+v", r)
		}
	}
}
