package monitor_test

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/validation/resample"
)

func tost(t *testing.T, s monitor.Stat, margin, alpha float64) monitor.Equivalence {
	t.Helper()
	e, err := monitor.EquivalenceTest(s, margin, alpha)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// With three clusters (two degrees of freedom) Student's t has the closed form
// F(t) = 1/2 + t / (2 sqrt(2 + t^2)), so the two one-sided tests can be worked
// by hand: mean 0.5, SE 1, margin 3.
//
//	TLower = 3.5:  PLower = 1/2 - 3.5 / (2 sqrt(14.25)) = 0.036411
//	TUpper = -2.5: PUpper = 1/2 - 2.5 / (2 sqrt(8.25))  = 0.064806
//
// P = 0.064806: not equivalent at 5% (the 90% interval 0.5 -+ 2.919986 reaches
// past 3), equivalent at 10% (the 80% interval 0.5 -+ 1.885618 does not).
func TestEquivalenceTestByHand(t *testing.T) {
	s := monitor.Stat{N: 7, Clusters: 3, Mean: 0.5, SE: 1, TDefined: true}
	e := tost(t, s, 3, 0.05)
	if !e.Evaluated || e.DF != 2 || e.N != 7 || e.Clusters != 3 {
		t.Fatalf("equivalence = %+v", e)
	}
	near(t, "t lower", e.TLower, 3.5, 1e-12)
	near(t, "t upper", e.TUpper, -2.5, 1e-12)
	near(t, "p lower", e.PLower, 0.5-3.5/(2*math.Sqrt(14.25)), 1e-10)
	near(t, "p upper", e.PUpper, 0.5-2.5/(2*math.Sqrt(8.25)), 1e-10)
	near(t, "p", e.P, e.PUpper, 0)
	near(t, "critical", e.Critical, 2.919985580, 1e-8)
	near(t, "ci lo", e.CILo, 0.5-2.919985580, 1e-8)
	near(t, "ci hi", e.CIHi, 0.5+2.919985580, 1e-8)
	if e.Equivalent {
		t.Fatal("equivalent at 5%")
	}
	e = tost(t, s, 3, 0.1)
	near(t, "critical at 10%", e.Critical, 1.885618083, 1e-8)
	if !e.Equivalent || e.CIHi >= 3 || e.CILo <= -3 {
		t.Fatalf("not equivalent at 10%%: %+v", e)
	}
}

// The p-value rule and the interval rule are the same rule.
func TestEquivalenceDecisionIsTheIntervalInsideTheMargin(t *testing.T) {
	rng := resample.NewSource(3)
	for i := 0; i < 2000; i++ {
		s := monitor.Stat{N: 50, Clusters: 2 + rng.IntN(60), Mean: 4 * (rng.Float64() - 0.5), SE: 0.05 + rng.Float64(), TDefined: true}
		e := tost(t, s, 1.5, 0.05)
		inside := e.CILo >= -1.5 && e.CIHi <= 1.5
		if inside != e.Equivalent && math.Abs(e.CIHi-1.5) > 1e-9 && math.Abs(e.CILo+1.5) > 1e-9 {
			t.Fatalf("interval [%g, %g] inside %v but equivalent %v (P %g)", e.CILo, e.CIHi, inside, e.Equivalent, e.P)
		}
	}
}

func TestEquivalenceOfASampleWithoutSpread(t *testing.T) {
	for _, c := range []struct {
		mean  float64
		equiv bool
		p     float64
	}{{0, true, 0}, {0.99, true, 0}, {-0.99, true, 0}, {1, false, 0.5}, {-1, false, 0.5}, {2, false, 1}} {
		e := tost(t, monitor.Stat{N: 10, Clusters: 5, Mean: c.mean, SE: 0, TDefined: true}, 1, 0.05)
		if e.Equivalent != c.equiv || e.P != c.p || e.CILo != c.mean || e.CIHi != c.mean {
			t.Errorf("mean %g: %+v", c.mean, e)
		}
		if math.IsInf(e.TLower, 0) || math.IsInf(e.TUpper, 0) {
			t.Errorf("mean %g: infinite t statistics %g %g", c.mean, e.TLower, e.TUpper)
		}
	}
}

func TestEquivalenceNeedsTwoClusters(t *testing.T) {
	e := tost(t, monitor.Stat{N: 4, Clusters: 1, Mean: 0}, 1, 0.05)
	if e.Evaluated || e.Equivalent || e.N != 4 || e.Clusters != 1 {
		t.Fatalf("one cluster: %+v", e)
	}
}

func TestEquivalenceRefusesBadArguments(t *testing.T) {
	ok := monitor.Stat{N: 10, Clusters: 5, SE: 1, TDefined: true}
	for name, c := range map[string]struct {
		s             monitor.Stat
		margin, alpha float64
	}{
		"zero margin":   {ok, 0, 0.05},
		"nan margin":    {ok, math.NaN(), 0.05},
		"alpha half":    {ok, 1, 0.5},
		"alpha zero":    {ok, 1, 0},
		"nan mean":      {monitor.Stat{N: 10, Clusters: 5, Mean: math.NaN(), SE: 1, TDefined: true}, 1, 0.05},
		"negative se":   {monitor.Stat{N: 10, Clusters: 5, SE: -1, TDefined: true}, 1, 0.05},
		"infinite mean": {monitor.Stat{N: 10, Clusters: 5, Mean: math.Inf(1), SE: 1, TDefined: true}, 1, 0.05},
	} {
		if _, err := monitor.EquivalenceTest(c.s, c.margin, c.alpha); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

// ---- ExecutionFidelity ------------------------------------------------------------

func fdec(id string, at time.Time) monitor.FidelityDecision {
	return monitor.FidelityDecision{ID: id, At: at}
}

func ford(client, decision string, inst instrument.ID, side order.Side, size string) monitor.FidelityOrder {
	return monitor.FidelityOrder{ClientID: order.ClientID(client), DecisionID: decision, Instrument: inst, Side: side, Size: d(size)}
}

func ffill(client string, inst instrument.ID, side order.Side, price, size string, at time.Time) order.Fill {
	return order.Fill{ClientID: order.ClientID(client), TradeID: client + "@" + at.Format(time.RFC3339Nano), Instrument: inst, Side: side,
		Price: d(price), Size: d(size), Fee: usd("0"), Liquidity: order.Taker, Exchange: at}
}

// A model and a run of the same three decisions. Decision d1 sent a buy and a
// sell (two legs), d2 one buy, d3 one sell that only the model sent; the run
// sent an extra order x of its own on d2, and order c of d2 on another side.
func fidelityFixture() monitor.FidelityInput {
	m := monitor.FidelityRun{
		Decisions: []monitor.FidelityDecision{fdec("d1", t0), fdec("d2", t0.Add(time.Hour)), fdec("d3", t0.Add(2*time.Hour))},
		Orders: []monitor.FidelityOrder{
			ford("a", "d1", idx, order.Buy, "2"), ford("b", "d1", sec, order.Sell, "10"),
			ford("c", "d2", idx, order.Buy, "1"), ford("e", "d2", idx, order.Buy, "1"), ford("f", "d3", sec, order.Sell, "5"),
		},
		Fills: []order.Fill{
			ffill("a", idx, order.Buy, "100", "2", t0.Add(10*time.Second)),
			ffill("b", sec, order.Sell, "50", "10", t0.Add(20*time.Second)),
			ffill("c", idx, order.Buy, "100", "1", t0.Add(time.Hour+time.Second)),
			ffill("f", sec, order.Sell, "50", "5", t0.Add(2*time.Hour+time.Second)),
		},
	}
	r := monitor.FidelityRun{
		Decisions: []monitor.FidelityDecision{fdec("d1", t0), fdec("d2", t0.Add(time.Hour))},
		Orders: []monitor.FidelityOrder{
			ford("a", "d1", idx, order.Buy, "2"), ford("b", "d1", sec, order.Sell, "10"),
			ford("c", "d2", idx, order.Sell, "1"), ford("e", "d2", idx, order.Buy, "1"), ford("x", "d2", sec, order.Buy, "1"),
		},
		Fills: []order.Fill{
			// a: half at 100.1, half at 100.3 -> VWAP 100.2, 20 bps worse for a buy; first fill 50 s
			// after the decision against the model's 10 s, so 40 s slower.
			ffill("a", idx, order.Buy, "100.1", "1", t0.Add(50*time.Second)),
			ffill("a", idx, order.Buy, "100.3", "1", t0.Add(70*time.Second)),
			// b: sold at 49.95 -> 10 bps worse for a sell, 5 s earlier than the model; filled 6 of 10.
			ffill("b", sec, order.Sell, "49.95", "6", t0.Add(15*time.Second)),
			// e: the model did not fill it; the run did.
			ffill("e", idx, order.Buy, "100", "1", t0.Add(time.Hour+time.Second)),
			// A liquidation and a fill of an unknown order are outside the comparison.
			{Kind: order.LiquidationFill, ClientID: "", TradeID: "liq", Instrument: idx, Side: order.Sell, Price: d("90"), Size: d("1"), Exchange: t0.Add(3 * time.Hour)},
			ffill("zzz", idx, order.Buy, "100", "1", t0.Add(3*time.Hour)),
		},
	}
	return monitor.FidelityInput{Model: m, Run: r}
}

func TestExecutionFidelityPairsOrdersAndMeasuresEachDifference(t *testing.T) {
	rep, err := monitor.ExecutionFidelity(fidelityFixture())
	if err != nil {
		t.Fatal(err)
	}
	if rep.ModelOrders != 5 || rep.RunOrders != 5 || rep.Paired != 3 || rep.ModelOnly != 1 || rep.RunOnly != 1 || rep.Mismatched != 1 || rep.Unattributed != 2 {
		t.Fatalf("counts = %+v", rep)
	}
	if len(rep.Orders) != 3 || rep.Orders[0].ClientID != "a" || rep.Orders[1].ClientID != "b" || rep.Orders[2].ClientID != "e" {
		t.Fatalf("paired orders = %+v", rep.Orders)
	}
	a, b, e := rep.Orders[0], rep.Orders[1], rep.Orders[2]
	near(t, "a adverse bps", a.AdversePriceBPS, 20, 1e-9)
	near(t, "a latency", a.LatencyDiffSeconds, 40, 1e-9)
	near(t, "b adverse bps", b.AdversePriceBPS, 10, 1e-9)
	near(t, "b latency", b.LatencyDiffSeconds, -5, 1e-9)
	near(t, "b fill share diff", b.FillShareDiff, -0.4, 1e-12)
	if !a.BothFilled || !b.BothFilled || e.BothFilled || e.FillShareDiff != 1 || e.ModelFillShare != 0 {
		t.Fatalf("fill flags: a %+v b %+v e %+v", a, b, e)
	}
	// Missed trades over all six client IDs, clustered by decision: d1 {a 0, b 0},
	// d2 {c 1, e 0, x 1}, d3 {f 1}. Mean 3/6.
	near(t, "missed mean", rep.MissedTrades.Mean, 0.5, 1e-12)
	if rep.MissedTrades.N != 6 || rep.MissedTrades.Clusters != 3 {
		t.Fatalf("missed stat = %+v", rep.MissedTrades)
	}
	// Fill share differences a 0, b -0.4 (d1), e +1 (d2).
	if rep.FillRate.N != 3 || rep.FillRate.Clusters != 2 {
		t.Fatalf("fill rate stat = %+v", rep.FillRate)
	}
	near(t, "fill rate mean", rep.FillRate.Mean, 0.2, 1e-12)
	// Slippage and latency over a and b, one decision: no standard error.
	if rep.Slippage.N != 2 || rep.Slippage.Clusters != 1 || rep.Slippage.TDefined || rep.Latency.N != 2 {
		t.Fatalf("slippage %+v latency %+v", rep.Slippage, rep.Latency)
	}
	near(t, "slippage mean", rep.Slippage.Mean, 15, 1e-9)
}

func TestExecutionFidelityRefusesRecordsThatContradictThemselves(t *testing.T) {
	cases := map[string]func(*monitor.FidelityInput){
		"order of an unlisted decision": func(in *monitor.FidelityInput) { in.Run.Orders[0].DecisionID = "nope" },
		"decision listed twice":         func(in *monitor.FidelityInput) { in.Model.Decisions = append(in.Model.Decisions, fdec("d1", t0)) },
		"decision without a time":       func(in *monitor.FidelityInput) { in.Model.Decisions[0].At = time.Time{} },
		"order listed twice":            func(in *monitor.FidelityInput) { in.Run.Orders = append(in.Run.Orders, in.Run.Orders[0]) },
		"order without size":            func(in *monitor.FidelityInput) { in.Run.Orders[0].Size = d("0") },
		"fill before its decision":      func(in *monitor.FidelityInput) { in.Run.Fills[0].Exchange = t0.Add(-time.Second) },
		"filled more than sent":         func(in *monitor.FidelityInput) { in.Run.Fills[0].Size = d("5") },
		"fill on another side":          func(in *monitor.FidelityInput) { in.Model.Fills[0].Side = order.Sell },
		"fill without a price":          func(in *monitor.FidelityInput) { in.Model.Fills[0].Price = d("0") },
	}
	for name, mut := range cases {
		in := fidelityFixture()
		mut(&in)
		if _, err := monitor.ExecutionFidelity(in); !errors.Is(err, monitor.ErrInvalidInput) {
			t.Errorf("%s: error %v", name, err)
		}
	}
	// Nothing at all is an empty comparison, not an error.
	rep, err := monitor.ExecutionFidelity(monitor.FidelityInput{})
	if err != nil || rep.Paired != 0 || rep.Orders == nil || rep.MissedTrades.N != 0 {
		t.Fatalf("empty: %+v %v", rep, err)
	}
}

// ---- simulations ------------------------------------------------------------------

// clusteredDiffs draws paired differences for g decisions of 1 to 4 orders
// each: a decision effect with deviation tau shared by its orders, plus an
// order effect with deviation sigma, around the true mean.
func clusteredDiffs(rng resample.Generator, g int, mean, tau, sigma float64) (xs []float64, cluster []string) {
	for i := 0; i < g; i++ {
		u := tau * rng.NormFloat64()
		k := 1 + rng.IntN(4)
		for j := 0; j < k; j++ {
			xs = append(xs, mean+u+sigma*rng.NormFloat64())
			cluster = append(cluster, fmt.Sprint(i))
		}
	}
	return xs, cluster
}

// The two one-sided tests on decision-clustered standard errors hold their
// level: with the true mean on the margin, the boundary of the null, the
// chance of declaring equivalence is at most alpha. Treating each order as
// independent, as an unclustered test would, declares equivalence far more
// often when orders of one decision move together.
func TestSimEquivalenceHoldsItsSizeWithClusteredOrders(t *testing.T) {
	t.Parallel()
	const runs, alpha, margin = 4000, 0.05, 1.0
	for _, c := range []struct {
		g          int
		tau, sigma float64
	}{{40, 1, 1}, {15, 1, 0.5}, {80, 0.5, 2}} {
		rng := resample.NewSource(uint64(900 + c.g))
		clustered, naive := 0, 0
		for r := 0; r < runs; r++ {
			mean := margin
			if r%2 == 1 {
				mean = -margin // both boundaries
			}
			xs, cl := clusteredDiffs(rng, c.g, mean, c.tau, c.sigma)
			if tost(t, monitor.ClusteredStat(xs, cl), margin, alpha).Equivalent {
				clustered++
			}
			own := make([]string, len(xs))
			for i := range own {
				own[i] = fmt.Sprint(i)
			}
			if tost(t, monitor.ClusteredStat(xs, own), margin, alpha).Equivalent {
				naive++
			}
		}
		p, q := float64(clustered)/runs, float64(naive)/runs
		se := math.Sqrt(alpha * (1 - alpha) / runs)
		t.Logf("%d decisions, tau %.1f sigma %.1f: size %.4f clustered (se %.4f), %.4f treating orders as independent", c.g, c.tau, c.sigma, p, se, q)
		if p > alpha+3.5*se+0.005 {
			t.Errorf("clustered size %.4f exceeds alpha %.2f", p, alpha)
		}
		if c.tau >= c.sigma && q < p+0.03 {
			t.Errorf("ignoring the clusters should inflate the size: %.4f against %.4f", q, p)
		}
	}
}

// Power at the defaults' scale: paired differences with no true difference,
// margins of one standard deviation of an order's difference. The figures are
// logged for ADR 0018; the test pins that power rises with the number of
// decisions and is useful at the gate's minimum record.
func TestSimEquivalencePower(t *testing.T) {
	t.Parallel()
	const runs, alpha = 3000, 0.05
	prev := 0.0
	for i, g := range []int{10, 20, 40, 80} {
		rng := resample.NewSource(uint64(1300 + i))
		pass := 0
		for r := 0; r < runs; r++ {
			xs, cl := clusteredDiffs(rng, g, 0, 0.5, 1)
			if tost(t, monitor.ClusteredStat(xs, cl), 1, alpha).Equivalent {
				pass++
			}
		}
		p := float64(pass) / runs
		t.Logf("%d decisions (about %d orders): power %.3f to show equivalence within one order sd", g, int(2.5*float64(g)), p)
		if p < prev {
			t.Errorf("power fell from %.3f to %.3f with more decisions", prev, p)
		}
		prev = p
	}
	if prev < 0.95 {
		t.Errorf("80 decisions give power %.3f, want at least 0.95", prev)
	}
}

// Why fidelity is judged once: testing every day as orders accrue, and
// passing on the first day the test passes, declares equivalence far more
// often than alpha when the true difference sits on the margin.
func TestSimDailyLooksInflateTheEquivalenceSize(t *testing.T) {
	t.Parallel()
	const runs, alpha, margin = 3000, 0.05, 1.0
	rng := resample.NewSource(1501)
	once, daily := 0, 0
	for r := 0; r < runs; r++ {
		// 3 decisions a day for 28 days; judged at day 14, or every day from 14.
		var xs []float64
		var cl []string
		passedAny := false
		for day := 1; day <= 28; day++ {
			x, c := clusteredDiffs(rng, 3, margin, 0.5, 1)
			for i := range c {
				c[i] = fmt.Sprintf("%d/%s", day, c[i])
			}
			xs, cl = append(xs, x...), append(cl, c...)
			if day < 14 {
				continue
			}
			pass := tost(t, monitor.ClusteredStat(xs, cl), margin, alpha).Equivalent
			if day == 14 && pass {
				once++
			}
			passedAny = passedAny || pass
		}
		if passedAny {
			daily++
		}
	}
	p1, pd := float64(once)/runs, float64(daily)/runs
	t.Logf("true difference on the margin: judged once %.4f, judged daily for 15 days %.4f", p1, pd)
	if p1 > alpha+0.015 || pd < 2*p1 {
		t.Errorf("judged once %.4f, daily %.4f", p1, pd)
	}
}
