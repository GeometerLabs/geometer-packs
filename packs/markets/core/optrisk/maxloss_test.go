// From fairstake/trader/pkg/risk/maxloss_test.go, 5 Dec 2026; changes: package renamed to optrisk.

package optrisk

import (
	"encoding/json"
	"math"
	"os"
	"slices"
	"testing"
)

type fixtureLeg struct {
	InstrumentType string   `json:"instrument_type"`
	OptionType     string   `json:"option_type"`
	Side           string   `json:"side"`
	Strike         float64  `json:"strike"`
	Lots           int      `json:"lots"`
	Price          *float64 `json:"price"`
	Expiry         string   `json:"expiry"`
}

type fixtureCase struct {
	Name     string       `json:"name"`
	LotSize  int          `json:"lot_size"`
	Legs     []fixtureLeg `json:"legs"`
	Expected struct {
		MaxLoss     *float64 `json:"max_loss"`
		Unbounded   bool     `json:"unbounded"`
		Unpriceable bool     `json:"unpriceable"`
	} `json:"expected"`
	TS *struct {
		MaxLoss       *float64 `json:"max_loss"`
		LossUnbounded bool     `json:"loss_unbounded"`
	} `json:"ts"`
	TSNote string `json:"ts_note"`
}

func loadFixtures(t *testing.T) []fixtureCase {
	t.Helper()
	raw, err := os.ReadFile("testdata/max_loss_fixtures.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []fixtureCase `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) == 0 {
		t.Fatal("no fixture cases")
	}
	return f.Cases
}

func (c fixtureCase) legs() []Leg {
	out := make([]Leg, len(c.Legs))
	for i, l := range c.Legs {
		out[i] = Leg{
			Instrument: Instrument(l.InstrumentType),
			Call:       l.OptionType == "CE",
			Strike:     l.Strike,
			Expiry:     l.Expiry,
			Long:       l.Side == "BUY",
			Units:      l.Lots * c.LotSize,
			Priced:     l.Price != nil,
		}
		if l.Price != nil {
			out[i].Price = *l.Price
		}
	}
	return out
}

func TestMaxLossFixtures(t *testing.T) {
	for _, c := range loadFixtures(t) {
		t.Run(c.Name, func(t *testing.T) {
			got := Bounds(c.legs())
			if got.LossUnbounded != c.Expected.Unbounded {
				t.Errorf("unbounded = %v, want %v", got.LossUnbounded, c.Expected.Unbounded)
			}
			if (len(got.Unpriceable) > 0) != c.Expected.Unpriceable {
				t.Errorf("unpriceable legs = %v, want unpriceable %v", got.Unpriceable, c.Expected.Unpriceable)
			}
			if c.Expected.MaxLoss == nil {
				if got.Bounded() {
					t.Errorf("max loss %v reported for a case with no bound", got.MaxLoss)
				}
				return
			}
			// Expected values are in rupees to the paisa.
			if !got.Bounded() || math.Abs(got.MaxLoss-*c.Expected.MaxLoss) > 0.005 {
				t.Errorf("max loss = %v (bounded %v), want %v", got.MaxLoss, got.Bounded(), *c.Expected.MaxLoss)
			}
		})
	}
}

// tsStructureBounds is src/utils/tools/structure.ts structureBounds() ported
// line for line (options only, expiry ignored), so the fixtures' `ts` values
// are checked here before the app's parity test relies on them.
func tsStructureBounds(c fixtureCase) (maxLoss *float64, lossUnbounded bool) {
	payoff := func(s float64) float64 {
		var total float64
		for _, l := range c.Legs {
			intrinsic := math.Max(0, l.Strike-s)
			if l.OptionType == "CE" {
				intrinsic = math.Max(0, s-l.Strike)
			}
			per := *l.Price - intrinsic
			if l.Side == "BUY" {
				per = intrinsic - *l.Price
			}
			total += per * float64(l.Lots*c.LotSize)
		}
		return total
	}
	var slope float64
	points := []float64{0}
	for _, l := range c.Legs {
		points = append(points, l.Strike)
		if l.OptionType == "CE" {
			if l.Side == "BUY" {
				slope += float64(l.Lots * c.LotSize)
			} else {
				slope -= float64(l.Lots * c.LotSize)
			}
		}
	}
	worst := math.Inf(1)
	for _, p := range points {
		worst = math.Min(worst, payoff(p))
	}
	if slope < 0 {
		return nil, true
	}
	ml := math.Max(0, -worst)
	return &ml, false
}

func TestMaxLossFixturesTSColumn(t *testing.T) {
	for _, c := range loadFixtures(t) {
		if c.TS == nil {
			continue
		}
		t.Run(c.Name, func(t *testing.T) {
			ml, unbounded := tsStructureBounds(c)
			if unbounded != c.TS.LossUnbounded {
				t.Fatalf("ts loss_unbounded = %v, fixture says %v", unbounded, c.TS.LossUnbounded)
			}
			if (ml == nil) != (c.TS.MaxLoss == nil) || (ml != nil && math.Abs(*ml-*c.TS.MaxLoss) > 1e-6) {
				t.Fatalf("ts max_loss = %v, fixture says %v", ml, c.TS.MaxLoss)
			}
			same := c.Expected.Unbounded == c.TS.LossUnbounded &&
				(c.Expected.MaxLoss == nil) == (c.TS.MaxLoss == nil) &&
				(c.Expected.MaxLoss == nil || *c.Expected.MaxLoss == *c.TS.MaxLoss)
			if !same && c.TSNote == "" {
				t.Fatal("the tool and the server disagree: say why in ts_note")
			}
			if same && c.TSNote != "" {
				t.Fatal("ts_note on a case where the tool and the server agree")
			}
		})
	}
}

func opt(call, long bool, strike float64, units int, price float64, expiry string) Leg {
	return Leg{Instrument: Option, Call: call, Strike: strike, Long: long, Units: units, Price: price, Priced: true, Expiry: expiry}
}

func TestMaxLossFutureCoversShortCall(t *testing.T) {
	// Long future + short call is a covered call: the slope beyond the strike
	// is flat, and the worst case is the future falling to 0 less the premium.
	got := Bounds([]Leg{
		{Instrument: Future, Long: true, Units: 75, Price: 25000, Priced: true, Expiry: "2026-10-27"},
		opt(true, false, 25100, 75, 120, "2026-10-27"),
	})
	if !got.Bounded() || got.MaxLoss != (25000-120)*75 {
		t.Fatalf("got %+v", got)
	}
}

func TestMaxLossEarlierFutureLeavesLaterCallUncovered(t *testing.T) {
	// The future settles first; the call it covered is still open and short.
	got := Bounds([]Leg{
		{Instrument: Future, Long: true, Units: 75, Price: 25000, Priced: true, Expiry: "2026-10-27"},
		opt(true, false, 25100, 75, 120, "2026-11-24"),
	})
	if !got.LossUnbounded {
		t.Fatalf("got %+v", got)
	}
}

func TestMaxLossShortFutureCoversShortPut(t *testing.T) {
	fut := func(long bool, units int, expiry string) Leg {
		return Leg{Instrument: Future, Long: long, Units: units, Price: 25050, Priced: true, Expiry: expiry}
	}
	reversal := func(futureExpiry string) []Leg {
		return []Leg{
			opt(true, true, 25000, 75, 180, "2026-10-27"),
			opt(false, false, 25000, 75, 110, "2026-10-27"),
			fut(false, 75, futureExpiry),
		}
	}
	// The reversal fixture's legs, payoff F - K + p - c = 25050 - 25000 + 110 - 180
	// = -20 a unit at every price, with the future expiring after the options:
	// a future is linear in the price whatever its expiry, so it covers the put
	// and the loss is 20 x 75.
	if got := Bounds(reversal("2026-11-24")); !got.Bounded() || math.Abs(got.MaxLoss-20*75) > 1e-9 || got.ProfitUnbounded {
		t.Errorf("later future: got %+v, want a max loss of 1500", got)
	}
	// A future of unknown expiry covers nothing: nothing shows it outlives the
	// put. With no expiry known on any leg either.
	if got := Bounds(reversal("")); !got.LossUnbounded {
		t.Errorf("future of unknown expiry: got %+v", got)
	}
	noExpiries := reversal("")
	noExpiries[0].Expiry, noExpiries[1].Expiry = "", ""
	if got := Bounds(noExpiries); !got.LossUnbounded {
		t.Errorf("no expiry known: got %+v", got)
	}

	// A future bought gains nothing as the price falls: the put is naked.
	if got := Bounds([]Leg{opt(false, false, 25000, 75, 110, "2026-10-27"), fut(true, 75, "2026-10-27")}); !got.LossUnbounded {
		t.Errorf("long future: got %+v", got)
	}
	// One future sold covers one put's units, not two.
	got := Bounds([]Leg{
		opt(true, true, 25000, 150, 180, "2026-10-27"),
		opt(false, false, 25000, 150, 110, "2026-10-27"),
		fut(false, 75, "2026-10-27"),
	})
	if !got.LossUnbounded {
		t.Errorf("150 puts sold against 75 futures: got %+v", got)
	}
}

func TestMaxLossLaterLongsAtTheirLowerBound(t *testing.T) {
	// Near long put, far long call: the far call is worth its intrinsic value
	// at the near expiry, nothing between the strikes, so both premiums are
	// at risk there.
	got := Bounds([]Leg{
		opt(false, true, 25000, 75, 110, "2026-10-27"),
		opt(true, true, 26000, 75, 200, "2026-11-24"),
	})
	if !got.Bounded() || got.MaxLoss != (110+200)*75 {
		t.Fatalf("got %+v", got)
	}

	// A far long put covers a near short put down to its discounted strike:
	// a year apart, 25000 x (1 - e^-0.08) of cover is lost at a price of 0.
	got = Bounds([]Leg{
		opt(false, false, 25000, 75, 100, "2026-10-27"),
		opt(false, true, 25000, 75, 300, "2027-10-27"),
	})
	want := (200 + 25000*(1-math.Exp(-PutDiscountRate))) * 75
	if !got.Bounded() || math.Abs(got.MaxLoss-want) > 1e-6 {
		t.Fatalf("put calendar a year apart: got %+v, want %v", got, want)
	}

	// A far long call bought at a lower strike than the near short call it
	// covers: the diagonal gains the gap, so the loss is only the debit.
	got = Bounds([]Leg{
		opt(true, false, 25200, 75, 90, "2026-10-27"),
		opt(true, true, 25000, 75, 250, "2026-11-24"),
	})
	if !got.Bounded() || got.MaxLoss != (250-90)*75 {
		t.Fatalf("got %+v", got)
	}

	// A far short leg is never covered.
	if got := Bounds([]Leg{opt(true, true, 25000, 75, 100, "2026-10-27"), opt(true, false, 25000, 75, 180, "2026-11-24")}); !got.LossUnbounded {
		t.Fatalf("far short: %+v", got)
	}
	// An unparseable later expiry is an unknown one: the long is worth nothing.
	got = Bounds([]Leg{opt(true, false, 25000, 75, 100, "2026-10-27"), opt(true, true, 25000, 75, 180, "later"), opt(true, true, 25100, 75, 40, "2026-10-27")})
	if !got.Bounded() || got.MaxLoss != (180+40-100+100)*75 {
		t.Fatalf("unknown expiry: %+v", got)
	}
}

func TestYearsBetween(t *testing.T) {
	if y, ok := yearsBetween("2026-10-27", "2026-11-24"); !ok || math.Abs(y-28.0/365) > 1e-12 {
		t.Fatalf("got %v %v", y, ok)
	}
	for _, c := range [][2]string{{"2026-11-24", "2026-10-27"}, {"x", "2026-10-27"}, {"2026-10-27", ""}} {
		if _, ok := yearsBetween(c[0], c[1]); ok {
			t.Errorf("%v accepted", c)
		}
	}
}

func TestMaxLossUnknownExpiries(t *testing.T) {
	spread := []Leg{opt(true, true, 25000, 75, 120, ""), opt(true, false, 25100, 75, 80, "")}
	if got := Bounds(spread); !got.Bounded() || got.MaxLoss != 3000 {
		t.Fatalf("no expiries known: legs expire together, got %+v", got)
	}
	// One expiry known: the short leg of unknown expiry may expire later.
	spread[0].Expiry = "2026-10-27"
	if got := Bounds(spread); !got.LossUnbounded {
		t.Fatalf("short leg of unknown expiry must be unbounded, got %+v", got)
	}
	// A long leg of unknown expiry is valued at 0 instead.
	long := []Leg{opt(true, false, 25000, 75, 120, "2026-10-27"), opt(true, true, 24900, 75, 180, "")}
	long = append(long, opt(true, true, 25000, 75, 130, "2026-10-27"))
	if got := Bounds(long); !got.Bounded() || got.MaxLoss != (180+130-120)*75 {
		t.Fatalf("got %+v", got)
	}
}

func TestMaxLossEquity(t *testing.T) {
	if got := Bounds([]Leg{{Instrument: Equity, Long: true, Units: 10, Price: 1500, Priced: true}}); !got.Bounded() || got.MaxLoss != 15000 {
		t.Fatalf("long shares: got %+v", got)
	}
	if got := Bounds([]Leg{{Instrument: Equity, Long: false, Units: 10, Price: 1500, Priced: true}}); !got.LossUnbounded {
		t.Fatalf("short shares: got %+v", got)
	}
}

func TestMaxLossUnusableLegs(t *testing.T) {
	cases := map[string]Leg{
		"no price":           {Instrument: Option, Call: true, Strike: 25000, Long: true, Units: 75},
		"no strike":          {Instrument: Option, Call: true, Long: true, Units: 75, Price: 10, Priced: true},
		"+Inf strike":        {Instrument: Option, Call: true, Strike: math.Inf(1), Long: true, Units: 75, Price: 10, Priced: true},
		"-Inf strike":        {Instrument: Option, Call: true, Strike: math.Inf(-1), Long: true, Units: 75, Price: 10, Priced: true},
		"NaN strike":         {Instrument: Option, Call: true, Strike: math.NaN(), Long: true, Units: 75, Price: 10, Priced: true},
		"no units":           {Instrument: Option, Call: true, Strike: 25000, Long: true, Price: 10, Priced: true},
		"negative price":     {Instrument: Future, Long: true, Units: 75, Price: -1, Priced: true},
		"NaN price":          {Instrument: Future, Long: true, Units: 75, Price: math.NaN(), Priced: true},
		"unknown instrument": {Instrument: "bond", Long: true, Units: 1, Price: 10, Priced: true},
	}
	for name, l := range cases {
		got := Bounds([]Leg{opt(true, true, 24000, 75, 5, "2026-10-27"), l})
		if !slices.Equal(got.Unpriceable, []int{1}) || got.Bounded() {
			t.Errorf("%s: got %+v", name, got)
		}
	}
}

func TestMaxLossOverflowFailsClosed(t *testing.T) {
	// An overflowing leg price×units product must fail closed as unbounded
	// rather than reporting NaN or +Inf MaxLoss with Bounded() == true.
	got := Bounds([]Leg{
		opt(true, true, 25000, 1000, 1e307, "2026-10-27"),
	})
	if got.Bounded() || !got.LossUnbounded {
		t.Fatalf("overflowing price: expected LossUnbounded=true and Bounded()=false, got %+v", got)
	}
	if math.IsNaN(got.MaxLoss) || math.IsInf(got.MaxLoss, 0) {
		t.Fatalf("overflowing price: unexpected non-finite MaxLoss %v", got.MaxLoss)
	}

	// +Inf strike alone must be rejected as unpriceable and never produce NaN MaxLoss.
	infStrike := Bounds([]Leg{
		opt(true, true, math.Inf(1), 75, 10, "2026-10-27"),
	})
	if infStrike.Bounded() || len(infStrike.Unpriceable) != 1 {
		t.Fatalf("+Inf strike: expected Unpriceable=[0] and Bounded()=false, got %+v", infStrike)
	}
	if math.IsNaN(infStrike.MaxLoss) || math.IsInf(infStrike.MaxLoss, 0) {
		t.Fatalf("+Inf strike: unexpected non-finite MaxLoss %v", infStrike.MaxLoss)
	}
}

func TestMaxLossUnboundedAndUnpriceableTogether(t *testing.T) {
	got := Bounds([]Leg{{Instrument: Option, Call: true, Strike: 25000, Units: 75}})
	if !got.LossUnbounded || len(got.Unpriceable) != 1 {
		t.Fatalf("a naked short call is unbounded whatever its price: %+v", got)
	}
}

func TestMaxLossArbitrageIsZero(t *testing.T) {
	// A spread bought for less than nothing cannot lose.
	got := Bounds([]Leg{opt(true, true, 25000, 75, 80, "d"), opt(true, false, 25100, 75, 120, "d")})
	if !got.Bounded() || got.MaxLoss != 0 {
		t.Fatalf("got %+v", got)
	}
}

func TestBoundsBestCase(t *testing.T) {
	cases := []struct {
		name      string
		legs      []Leg
		profit    float64
		unbounded bool
	}{
		// Debit spread: the strikes' gap less the debit.
		{"bull call spread", []Leg{opt(true, true, 25000, 75, 120, "d"), opt(true, false, 25100, 75, 80, "d")}, (100 - 40) * 75, false},
		// Credit spread: the credit.
		{"bull put spread", []Leg{opt(false, false, 25000, 75, 110, "d"), opt(false, true, 24900, 75, 70, "d")}, 40 * 75, false},
		// Butterfly: at the body.
		{"butterfly", []Leg{opt(true, true, 24900, 75, 150, "d"), opt(true, false, 25000, 150, 100, "d"), opt(true, true, 25100, 75, 60, "d")}, 90 * 75, false},
		{"long call", []Leg{opt(true, true, 25000, 75, 120, "d")}, 0, true},
		// A long put gains most with the price at 0.
		{"long put", []Leg{opt(false, true, 25000, 75, 110, "d")}, (25000 - 110) * 75, false},
		// A structure that can only lose has a best case of 0.
		{"call calendar", []Leg{opt(true, false, 25000, 75, 100, "2026-10-27"), opt(true, true, 25000, 75, 180, "2026-11-24")}, 0, false},
	}
	for _, c := range cases {
		got := Bounds(c.legs)
		if !got.Bounded() || got.ProfitUnbounded != c.unbounded || (!c.unbounded && math.Abs(got.MaxProfit-c.profit) > 1e-6) {
			t.Errorf("%s: got %+v, want profit %v unbounded %v", c.name, got, c.profit, c.unbounded)
		}
	}
}

// Worst is the lowest payoff itself: negative for a loss (MaxLoss is its
// size) and positive for a structure that keeps a gain whatever the price
// does, which MaxLoss (0) cannot say.
func TestWorstIsTheUnclampedLowestPayoff(t *testing.T) {
	call := func(strike, price float64, long bool) Leg {
		return Leg{Instrument: Option, Call: true, Strike: strike, Expiry: "2026-10-29", Long: long, Units: 50, Price: price, Priced: true}
	}
	cases := []struct {
		name  string
		legs  []Leg
		worst float64
	}{
		{"long call", []Leg{call(1000, 10, true)}, -500},
		// Bought the 1000 call at 10, sold the 1050 at 12: 2 a unit kept below 1000.
		{"locked call spread", []Leg{call(1000, 10, true), call(1050, 12, false)}, 100},
		{"debit spread", []Leg{call(1000, 30, true), call(1050, 12, false)}, -900},
	}
	for _, tc := range cases {
		res := Bounds(tc.legs)
		if !res.Bounded() || math.Abs(res.Worst-tc.worst) > 1e-9 || math.Abs(res.MaxLoss-math.Max(0, -tc.worst)) > 1e-9 {
			t.Errorf("%s: worst %v max loss %v, want worst %v", tc.name, res.Worst, res.MaxLoss, tc.worst)
		}
	}
}
