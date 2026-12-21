// From fairstake/trader/pkg/tca/shortfall_exact_test.go, 6 Dec 2026; changes:
// adapted to core/tca types and exact RateCard pricer.
package tca

import (
	"math/big"
	"math/rand"
	"testing"
	"time"
)

func ratRound(r *big.Rat) int64 { // half away from zero
	n, d := new(big.Int).Set(r.Num()), r.Denom()
	neg := n.Sign() < 0
	n.Abs(n)
	n.Mul(n, big.NewInt(2))
	n.Add(n, d)
	n.Quo(n, new(big.Int).Mul(d, big.NewInt(2)))
	v := n.Int64()
	if neg {
		return -v
	}
	return v
}

// Compute vs an exact rational derivation (math/big, half away from zero,
// written independently of shortfall.go) of the textbook formulas.
func TestShortfallMatchesExactRationals(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < 20000; i++ {
		side := SideBuy
		if rng.Intn(2) == 0 {
			side = SideSell
		}
		s := int64(Sign(side))
		units := 1 + rng.Intn(500)
		ordered := units + rng.Intn(100)
		p4 := int64(10000 + rng.Intn(2000000)) // 1/10000 major unit
		bid4 := int64(10000 + rng.Intn(2000000))
		ask4 := bid4 + int64(rng.Intn(5000))
		dbid4 := int64(10000 + rng.Intn(2000000))
		dask4 := dbid4 + int64(rng.Intn(5000))
		ebid4 := int64(10000 + rng.Intn(2000000))
		eask4 := ebid4 + int64(rng.Intn(5000))
		chg := int64(rng.Intn(100000))
		mk := func(b, a int64) Benchmark {
			return Known(Quote{Bid: float64(b) / 10000, Ask: float64(a) / 10000, SourceTime: shortfallNow, SourceClock: "x"})
		}
		in := Input{
			Side: side, OrderedUnits: ordered, FilledUnits: units, AvgFillPrice: float64(p4) / 10000,
			Decision: mk(dbid4, dask4), Arrival: mk(bid4, ask4), End: mk(ebid4, eask4), ExplicitCharges: &chg,
		}
		out := Compute(in)
		rat := func(num int64, den int64) *big.Rat { return big.NewRat(num, den) }
		midArr := rat(bid4+ask4, 2)
		midDec := rat(dbid4+dask4, 2)
		midEnd := rat(ebid4+eask4, 2)
		p := rat(p4, 1)
		toPaise := func(x4 *big.Rat) int64 { // x4 in 1/10000 major -> minor (1/100)
			return ratRound(new(big.Rat).Quo(x4, big.NewRat(100, 1)))
		}
		exec := new(big.Rat).Mul(big.NewRat(s*int64(units), 1), new(big.Rat).Sub(p, midArr))
		delay := new(big.Rat).Mul(big.NewRat(s*int64(units), 1), new(big.Rat).Sub(midArr, midDec))
		impl := new(big.Rat).Mul(big.NewRat(s*int64(units), 1), new(big.Rat).Sub(p, midDec))
		opp := new(big.Rat).Mul(big.NewRat(s*int64(ordered-units), 1), new(big.Rat).Sub(midEnd, midDec))
		half := new(big.Rat).Mul(big.NewRat(int64(units), 1), big.NewRat(ask4-bid4, 2))
		chk := func(name string, a Amount, want int64) {
			v, ok := a.Value()
			if !ok || v != want {
				t.Fatalf("trial %d %s side=%v: got %v (known %v) want %d", i, name, side, v, ok, want)
			}
		}
		chk("execution", out.Execution, toPaise(exec))
		chk("delay", out.Delay, toPaise(delay))
		chk("implementation", out.Implementation, toPaise(impl)+chg)
		chk("opportunity", out.Opportunity, toPaise(opp))
		chk("half spread", out.QuotedHalfSpread, toPaise(half))
	}
}

// ChildOrderCharges over several fills vs the calculator on the exact turnover.
func TestChildChargesMatchTheCalculatorOnExactTurnover(t *testing.T) {
	f := loadFixture(t)
	card := f.RateCard
	rng := rand.New(rand.NewSource(5))
	bad := 0
	for i := 0; i < 20000; i++ {
		var fills []Fill
		var turnoverPaise int64
		for k := 0; k < 1+rng.Intn(5); k++ {
			q := 1 + rng.Intn(300)
			pp := int64(5 + rng.Intn(400000)) // paise
			fills = append(fills, Fill{Qty: q, Price: float64(pp) / 100})
			turnoverPaise += int64(q) * pp
		}
		seg := SegmentOptions
		side := SideSell
		got, err := ChildOrderCharges(card, ChildOrder{
			ChildID: "c", Route: RoutePaper, PlanID: "free", Segment: seg, Side: side, Fills: fills,
		})
		if err != nil {
			t.Fatal(err)
		}
		wantCC, err := ChildOrderCharges(card, ChildOrder{
			ChildID: "c", Route: RoutePaper, PlanID: "free", Segment: seg, Side: side,
			Fills: []Fill{{Qty: 1, Price: float64(turnoverPaise) / 100}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if got.TotalPaise != wantCC.TotalPaise {
			bad++
			if bad <= 5 {
				t.Logf("trial %d: ChildOrderCharges %d vs exact-turnover %d (fills %v)", i, got.TotalPaise, wantCC.TotalPaise, fills)
			}
		}
	}
	if bad != 0 {
		t.Fatalf("mismatches: %d / 20000", bad)
	}
}

var shortfallNow = time.Date(2026, 10, 9, 4, 0, 0, 0, time.UTC)
