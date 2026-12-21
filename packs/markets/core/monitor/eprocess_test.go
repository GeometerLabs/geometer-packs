package monitor_test

import (
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

func scalingCfg() monitor.ScalingConfig { return monitor.DefaultThresholds().Scaling }

func scale(t *testing.T, in monitor.ScalingInput, cfg monitor.ScalingConfig) monitor.ScalingReport {
	t.Helper()
	rep, err := monitor.Scale(in, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func days(returns ...float64) []monitor.ScalingDay {
	out := make([]monitor.ScalingDay, len(returns))
	for i, r := range returns {
		out[i] = monitor.ScalingDay{Return: r}
	}
	return out
}

// The closed form is the half-normal mixture of exp(lambda S - lambda^2 n / 2)
// with scale 1/sqrt(rho): checked against a direct numerical integral, and it
// is 1 before any day.
func TestMixtureEValueIsItsIntegral(t *testing.T) {
	cfg := scalingCfg()
	daily := cfg.TargetSharpe / math.Sqrt(cfg.PeriodsPerYear)
	rho := 1 / (daily * daily)
	near(t, "log E_0", cfg.MixtureLogE(0, 0), 0, 1e-15)
	for _, c := range []struct {
		s float64
		n int
	}{{0, 10}, {5, 50}, {-8, 200}, {30, 400}, {60, 1000}, {-1, 1}} {
		// Simpson's rule over lambda in [0, 3] (the density is negligible beyond).
		const steps = 200000
		h := 3.0 / steps
		f := func(l float64) float64 {
			dens := 2 * math.Sqrt(rho/(2*math.Pi)) * math.Exp(-rho*l*l/2)
			return dens * math.Exp(l*c.s-l*l*float64(c.n)/2)
		}
		sum := f(0) + f(3)
		for i := 1; i < steps; i++ {
			w := 2.0
			if i%2 == 1 {
				w = 4
			}
			sum += w * f(float64(i)*h)
		}
		want := math.Log(sum * h / 3)
		near(t, "log E", cfg.MixtureLogE(c.s, c.n), want, 1e-7*math.Max(1, math.Abs(want)))
	}
}

// Each day is standardised with the larger of the reference variance and the
// mean square of the days before it: never with its own value.
func TestScaleStandardisesWithAPredictableScale(t *testing.T) {
	cfg := scalingCfg()
	in := monitor.ScalingInput{ReferenceSD: 0.01, Days: []monitor.ScalingDay{{Return: 0.02, Expected: 0.002}, {Return: 0.03, Expected: 0.002}, {Return: 0.001, Expected: 0.002}}}
	rep := scale(t, in, cfg)
	if len(rep.Steps) != 3 || rep.Days != 3 {
		t.Fatalf("steps = %+v", rep.Steps)
	}
	// Day 1: the reference scale. Day 2: mean square 0.0004 > 0.0001, scale 0.02.
	// Day 3: mean square (0.0004 + 0.0009) / 2 = 0.00065.
	near(t, "z1", rep.Steps[0].GrowthZ, 2, 1e-12)
	near(t, "z2", rep.Steps[1].GrowthZ, 1.5, 1e-12)
	near(t, "z3", rep.Steps[2].GrowthZ, 0.001/math.Sqrt(0.00065), 1e-12)
	// Haircut: u = 0.5 x 0.002 - r; day 2's scale is |u1| = 0.019.
	near(t, "h1", rep.Steps[0].HaircutZ, -1.9, 1e-12)
	near(t, "h2", rep.Steps[1].HaircutZ, -0.029/0.019, 1e-12)
	near(t, "log E growth after day 3", rep.State.Growth.LogValue, cfg.MixtureLogE(2+1.5+0.001/math.Sqrt(0.00065), 3), 1e-12)
	if rep.Steps[2].GrowthLog != rep.State.Growth.LogValue || rep.State.Growth.Start != 1 || rep.State.Growth.Days != 3 {
		t.Fatalf("growth state = %+v", rep.State.Growth)
	}
	// A variance ratio scales the variance.
	in.VarianceRatio = 4
	rep = scale(t, in, cfg)
	near(t, "z1 with ratio 4", rep.Steps[0].GrowthZ, 1, 1e-12)
	if rep.VarianceRatio != 4 {
		t.Fatalf("ratio = %g", rep.VarianceRatio)
	}
}

// Monitoring is stateless: folding the days one call at a time, through a
// JSON round trip of the state, gives exactly the state of one call over all
// of them, and a call never changes the state it was given.
func TestScaleStateInStateOut(t *testing.T) {
	cfg := scalingCfg()
	rng := resample.NewSource(21)
	all := make([]monitor.ScalingDay, 900)
	for i := range all {
		all[i] = monitor.ScalingDay{Return: 0.004 + 0.01*rng.NormFloat64(), Expected: 0.003, CapIncreased: i == 400}
	}
	whole := scale(t, monitor.ScalingInput{Days: all, ReferenceSD: 0.01}, cfg)
	if whole.State.Growth.Crossings == 0 {
		t.Fatal("the fixture should cross at least once")
	}
	var st monitor.ScalingState
	for lo := 0; lo < len(all); lo += 37 {
		hi := min(lo+37, len(all))
		before, _ := json.Marshal(st)
		rep := scale(t, monitor.ScalingInput{State: st, Days: all[lo:hi], ReferenceSD: 0.01}, cfg)
		after, _ := json.Marshal(st)
		if string(before) != string(after) {
			t.Fatal("Scale changed the state it was given")
		}
		raw, err := json.Marshal(rep.State)
		if err != nil {
			t.Fatal(err)
		}
		st = monitor.ScalingState{}
		if err := json.Unmarshal(raw, &st); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(st, whole.State) {
		t.Fatalf("incremental state differs\n got %+v\nwant %+v", st, whole.State)
	}
	if st.Days != 900 || st.CapIncreases != 1 {
		t.Fatalf("state = %+v", st)
	}
}

// A crossing earns a doubling and restarts the run the next day; a raised cap
// uses it; the haircut process asks for demotion once it crosses.
func TestScaleCrossesRestartsAndCountsDoublings(t *testing.T) {
	cfg := scalingCfg()
	// A steady gain every day: from day 2 each is one standard deviation of
	// the days before it, so the growth process crosses within weeks.
	steady := func(r float64) []monitor.ScalingDay {
		out := make([]monitor.ScalingDay, 60)
		for i := range out {
			out[i] = monitor.ScalingDay{Return: r}
		}
		return out
	}
	in := monitor.ScalingInput{Days: steady(0.03), ReferenceSD: 0.01}
	rep := scale(t, in, cfg)
	g := rep.State.Growth
	if g.Crossings == 0 || len(g.CrossedOn) != g.Crossings {
		t.Fatalf("no crossing: %+v", g)
	}
	first := g.CrossedOn[0]
	step := rep.Steps[first-1]
	if !step.GrowthCrossed || step.GrowthLog < math.Log(rep.GrowthThreshold) {
		t.Fatalf("crossing step = %+v", step)
	}
	if rep.Steps[first-2].GrowthLog >= math.Log(rep.GrowthThreshold) {
		t.Fatal("the day before the crossing was already over the threshold")
	}
	// The current run began the day after the last crossing and runs to today.
	if g.Start != g.CrossedOn[len(g.CrossedOn)-1]+1 || g.Start+g.Days != rep.Days+1 {
		t.Fatalf("run after the restart: %+v over %d days", g, rep.Days)
	}
	if !rep.DoublingAllowed || rep.DoublingsEarned != g.Crossings || rep.DoublingsUsed != 0 || rep.HaircutCrossed {
		t.Fatalf("report = %+v", rep)
	}
	// Using every earned doubling leaves none.
	for i := 0; i < g.Crossings; i++ {
		in.Days = append(in.Days, monitor.ScalingDay{Return: 0, CapIncreased: true})
	}
	rep = scale(t, in, cfg)
	if rep.DoublingsUsed != g.Crossings || rep.DoublingsEarned != g.Crossings || rep.DoublingAllowed {
		t.Fatalf("after using every doubling: %+v", rep)
	}
	// A steady loss against an expectation of 0: the haircut crosses.
	rep = scale(t, monitor.ScalingInput{Days: steady(-0.03), ReferenceSD: 0.01}, cfg)
	if !rep.HaircutCrossed || rep.HaircutCrossedOn != rep.State.Haircut.CrossedOn[0] || rep.DoublingsEarned != 0 {
		t.Fatalf("haircut = %+v", rep)
	}
}

func TestScaleRefusesBadInput(t *testing.T) {
	cfg := scalingCfg()
	good := monitor.ScalingInput{Days: days(0.01), ReferenceSD: 0.01}
	if _, err := monitor.Scale(good, cfg); err != nil {
		t.Fatal(err)
	}
	bad := cfg
	bad.GrowthAlpha = 0.6
	if _, err := monitor.Scale(good, bad); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Fatalf("bad config: %v", err)
	}
	for name, in := range map[string]monitor.ScalingInput{
		"no reference":       {Days: days(0.01)},
		"nan reference":      {Days: days(0.01), ReferenceSD: math.NaN()},
		"ratio below one":    {Days: days(0.01), ReferenceSD: 0.01, VarianceRatio: 0.5},
		"nan return":         {Days: days(math.NaN()), ReferenceSD: 0.01},
		"inf expected":       {Days: []monitor.ScalingDay{{Return: 0, Expected: math.Inf(1)}}, ReferenceSD: 0.01},
		"state off its days": {State: monitor.ScalingState{Days: 5, Growth: monitor.EProcess{Start: 1, Days: 2}, Haircut: monitor.EProcess{Start: 1, Days: 5}}, ReferenceSD: 0.01},
		"crossings unlisted": {State: monitor.ScalingState{Days: 1, Growth: monitor.EProcess{Start: 1, Days: 1, Crossings: 1}, Haircut: monitor.EProcess{Start: 1, Days: 1}}, ReferenceSD: 0.01},
		"more increases than days": {State: monitor.ScalingState{Days: 1, CapIncreases: 2, Growth: monitor.EProcess{Start: 1, Days: 1},
			Haircut: monitor.EProcess{Start: 1, Days: 1}}, ReferenceSD: 0.01},
	} {
		if _, err := monitor.Scale(in, cfg); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

// ---- simulations ------------------------------------------------------------------

// returnModel draws n daily returns with the given mean and a unit-free shape
// scaled to deviation sd.
type returnModel func(rng resample.Generator, n int, mean, sd float64) []float64

func normalReturns(rng resample.Generator, n int, mean, sd float64) []float64 {
	out := make([]float64, n)
	for i := range out {
		out[i] = mean + sd*rng.NormFloat64()
	}
	return out
}

func studentReturns(nu int) returnModel {
	return func(rng resample.Generator, n int, mean, sd float64) []float64 {
		scale := sd / math.Sqrt(float64(nu)/float64(nu-2))
		out := make([]float64, n)
		for i := range out {
			var c float64
			for k := 0; k < nu; k++ {
				z := rng.NormFloat64()
				c += z * z
			}
			out[i] = mean + scale*rng.NormFloat64()/math.Sqrt(c/float64(nu))
		}
		return out
	}
}

// garchReturns is a GARCH(1,1) with a = 0.1, b = 0.85 and unconditional
// deviation sd: volatility clusters.
func garchReturns(rng resample.Generator, n int, mean, sd float64) []float64 {
	a, b := 0.1, 0.85
	w, v := sd*sd*(1-a-b), sd*sd
	out := make([]float64, n)
	for i := range out {
		e := math.Sqrt(v) * rng.NormFloat64()
		out[i] = mean + e
		v = w + a*e*e + b*v
	}
	return out
}

// skewReturns draws up with probability p and down otherwise, centred and
// scaled: p 0.99, up 1, down -99 is a carry trade's small gains and rare
// crash; p 0.01, up 99, down -1 a trend follower's rare large gain.
func skewReturns(p, up, down float64) returnModel {
	m := p*up + (1-p)*down
	v := p*(up-m)*(up-m) + (1-p)*(down-m)*(down-m)
	return func(rng resample.Generator, n int, mean, sd float64) []float64 {
		s := sd / math.Sqrt(v)
		out := make([]float64, n)
		for i := range out {
			x := down
			if rng.Float64() < p {
				x = up
			}
			out[i] = mean + (x-m)*s
		}
		return out
	}
}

func ar1Returns(phi float64) returnModel {
	return func(rng resample.Generator, n int, mean, sd float64) []float64 {
		out := make([]float64, n)
		prev := 0.0
		for i := range out {
			prev = phi*prev + math.Sqrt(1-phi*phi)*rng.NormFloat64()
			out[i] = mean + sd*prev
		}
		return out
	}
}

// everCrosses runs the e-processes over runs records of n days of a null
// return model and returns how often each ever crossed, looked at every day as
// the monitor will be. With an expectation of 0 the haircut increment is minus
// the return, so one record tests both nulls (mean 0 for growth; live mean
// equal to the haircut share of the expectation, for haircut), each skew
// direction meeting the other process mirrored.
// TestHaircutDependsOnlyOnTheShortfall shows the shift to a nonzero
// expectation changes nothing.
func everCrosses(t *testing.T, seed uint64, runs, n int, model returnModel, sdScale, ratio float64) (growth, haircut float64) {
	t.Helper()
	cfg := scalingCfg()
	const sd = 0.01
	rng := resample.NewSource(seed)
	g, h := 0, 0
	for r := 0; r < runs; r++ {
		xs := model(rng, n, 0, sd*sdScale)
		ds := make([]monitor.ScalingDay, n)
		for i := range ds {
			ds[i] = monitor.ScalingDay{Return: xs[i]}
		}
		rep := scale(t, monitor.ScalingInput{Days: ds, ReferenceSD: sd, VarianceRatio: ratio}, cfg)
		if rep.State.Growth.Crossings > 0 {
			g++
		}
		if rep.State.Haircut.Crossings > 0 {
			h++
		}
	}
	return float64(g) / float64(runs), float64(h) / float64(runs)
}

// The haircut process sees only Haircut x Expected - Return: a record whose
// returns are shifted by the haircut share of a nonzero expectation gives the
// same haircut process, day for day, as the unshifted record against an
// expectation of 0.
func TestHaircutDependsOnlyOnTheShortfall(t *testing.T) {
	cfg := scalingCfg()
	xs := normals(51, 500, 0, 0.01)
	expected := 0.0015
	plain, shifted := make([]monitor.ScalingDay, len(xs)), make([]monitor.ScalingDay, len(xs))
	for i, x := range xs {
		plain[i] = monitor.ScalingDay{Return: x}
		shifted[i] = monitor.ScalingDay{Return: x + cfg.Haircut*expected, Expected: expected}
	}
	a := scale(t, monitor.ScalingInput{Days: plain, ReferenceSD: 0.01}, cfg)
	b := scale(t, monitor.ScalingInput{Days: shifted, ReferenceSD: 0.01}, cfg)
	for i := range a.Steps {
		near(t, "haircut z", b.Steps[i].HaircutZ, a.Steps[i].HaircutZ, 1e-12)
		near(t, "haircut log e", b.Steps[i].HaircutLog, a.Steps[i].HaircutLog, 1e-9)
	}
}

// The e-processes are valid under daily looks: a version with no edge earns a
// doubling, and one that keeps exactly its haircut share is demoted, with
// probability at most alpha over ten years of daily evaluations. That holds
// for normal returns and, as measured here, for heavy tails, clustered
// volatility, a live volatility above the reference, and skew either way.
// Serially correlated returns need the variance ratio (see the next test).
func TestSimEProcessesAreValidUnderDailyLooks(t *testing.T) {
	t.Parallel()
	const runs, n, alpha = 1200, 3650, 0.05
	se := math.Sqrt(alpha * (1 - alpha) / runs)
	for i, c := range []struct {
		name    string
		model   returnModel
		sdScale float64
	}{
		{"normal", normalReturns, 1},
		{"normal, live volatility 2x the reference", normalReturns, 2},
		{"student t, 3 degrees of freedom", studentReturns(3), 1},
		{"garch(1,1), a 0.1, b 0.85", garchReturns, 1},
		{"carry: +1 w.p. 0.99, -99", skewReturns(0.99, 1, -99), 1},
		{"trend: +99 w.p. 0.01, -1", skewReturns(0.01, 99, -1), 1},
		{"trend: +9 w.p. 0.1, -1", skewReturns(0.1, 9, -1), 1},
	} {
		g, h := everCrosses(t, uint64(2100+i), runs, n, c.model, c.sdScale, 1)
		t.Logf("%-42s P(ever crosses in 10 years of daily looks): growth %.4f, haircut %.4f (alpha %.2f, se %.4f)", c.name, g, h, alpha, se)
		if g > alpha+3.5*se || h > alpha+3.5*se {
			t.Errorf("%s: growth %.4f, haircut %.4f exceed alpha %.2f", c.name, g, h, alpha)
		}
	}
}

// Returns predictable from yesterday's break the conditional assumption: with
// a first-order autocorrelation of 0.2 the growth process crosses about one
// time in ten. Standardising with the long-run variance ratio (1 + phi) /
// (1 - phi) restores the level.
func TestSimVarianceRatioKeepsTheLevelUnderAutocorrelation(t *testing.T) {
	t.Parallel()
	const runs, n, alpha = 1200, 3650, 0.05
	se := math.Sqrt(alpha * (1 - alpha) / runs)
	g, _ := everCrosses(t, 2201, runs, n, ar1Returns(0.2), 1, 1)
	gr, hr := everCrosses(t, 2202, runs, n, ar1Returns(0.2), 1, 1.2/0.8)
	t.Logf("autocorrelation 0.2: growth crosses %.4f without the ratio, %.4f with it (haircut %.4f)", g, gr, hr)
	if g < alpha+3*se {
		t.Errorf("without the ratio the level should break: %.4f", g)
	}
	if gr > alpha+3.5*se || hr > alpha+3.5*se {
		t.Errorf("with the ratio: growth %.4f, haircut %.4f exceed alpha", gr, hr)
	}
}

// What validity costs: days to the first doubling at true annual Sharpe
// ratios of 1, 2 and 3 (normal daily returns, the defaults). The figures are
// in ADR 0018; the test pins their order of magnitude.
func TestSimDaysToTheFirstDoubling(t *testing.T) {
	t.Parallel()
	cfg := scalingCfg()
	const runs, n, sd = 400, 3650, 0.01
	for i, c := range []struct {
		sharpe           float64
		minIn2y, maxIn1y float64
	}{{1, 0.05, 0.15}, {2, 0.5, 0.5}, {3, 0.9, 0.85}} {
		rng := resample.NewSource(uint64(2300 + i))
		var first []float64
		in1, in2 := 0, 0
		for r := 0; r < runs; r++ {
			xs := normalReturns(rng, n, c.sharpe/math.Sqrt(365)*sd, sd)
			ds := make([]monitor.ScalingDay, n)
			for k := range ds {
				ds[k] = monitor.ScalingDay{Return: xs[k]}
			}
			rep := scale(t, monitor.ScalingInput{Days: ds, ReferenceSD: sd}, cfg)
			if rep.State.Growth.Crossings == 0 {
				first = append(first, math.Inf(1))
				continue
			}
			d := float64(rep.State.Growth.CrossedOn[0])
			first = append(first, d)
			if d <= 365 {
				in1++
			}
			if d <= 730 {
				in2++
			}
		}
		med := medianOf(first)
		p1, p2 := float64(in1)/runs, float64(in2)/runs
		t.Logf("true Sharpe %.0f: median days to the first doubling %.0f; within a year %.3f, within two %.3f", c.sharpe, med, p1, p2)
		if p2 < c.minIn2y || (c.sharpe == 1 && p1 > c.maxIn1y) {
			t.Errorf("Sharpe %.0f: within a year %.3f, two %.3f", c.sharpe, p1, p2)
		}
	}
}

func medianOf(xs []float64) float64 {
	s := append([]float64(nil), xs...)
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
	return s[len(s)/2]
}

// The haircut process catches an edge that died: a backtest Sharpe ratio of 3,
// live returns with none. Ten years of a version that keeps exactly half its
// expectation is the null (TestSimEProcessesAreValidUnderDailyLooks).
func TestSimHaircutCatchesADeadEdge(t *testing.T) {
	t.Parallel()
	cfg := scalingCfg()
	const runs, n, sd = 400, 1460, 0.01
	expected := 3 / math.Sqrt(365) * sd
	rng := resample.NewSource(2401)
	var first []float64
	for r := 0; r < runs; r++ {
		xs := normalReturns(rng, n, 0, sd)
		ds := make([]monitor.ScalingDay, n)
		for k := range ds {
			ds[k] = monitor.ScalingDay{Return: xs[k], Expected: expected}
		}
		rep := scale(t, monitor.ScalingInput{Days: ds, ReferenceSD: sd}, cfg)
		d := math.Inf(1)
		if rep.HaircutCrossed {
			d = float64(rep.HaircutCrossedOn)
		}
		first = append(first, d)
	}
	crossed := 0
	for _, d := range first {
		if !math.IsInf(d, 1) {
			crossed++
		}
	}
	p := float64(crossed) / runs
	t.Logf("backtest Sharpe 3, live 0: demoted within 4 years %.3f, median day %.0f", p, medianOf(first))
	if p < 0.6 {
		t.Errorf("the haircut process demoted only %.3f of dead edges within 4 years", p)
	}
}
