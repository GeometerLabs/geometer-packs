// From dedun/core/risk/structure_test.go, 5 Dec 2026; changes: module path renamed.

package risk_test

import (
	"slices"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/risk"
)

// These cases are the defined-risk rules of the legacy max-loss logic, carried
// over to decimals and to crypto-sized numbers: the underlying is BTC, strikes
// and premiums are in USDT per BTC, and quantities are BTC.

func call(strike string, long bool, qty, price string) risk.Leg {
	return risk.Leg{Kind: risk.LegCall, Strike: d(strike), Long: long, Quantity: d(qty), Price: d(price)}
}

func put(strike string, long bool, qty, price string) risk.Leg {
	return risk.Leg{Kind: risk.LegPut, Strike: d(strike), Long: long, Quantity: d(qty), Price: d(price)}
}

func linearLeg(long bool, qty, price string) risk.Leg {
	return risk.Leg{Kind: risk.LegLinear, Long: long, Quantity: d(qty), Price: d(price)}
}

func TestStructureBounds(t *testing.T) {
	tests := []struct {
		name string
		legs []risk.Leg
		// loss and profit are the expected maximums; unbounded loss has no loss.
		loss, profit    string
		lossUnbounded   bool
		profitUnbounded bool
	}{
		{"long call", []risk.Leg{call("25000", true, "0.75", "120")}, "90", "", false, true},
		{"long put", []risk.Leg{put("25000", true, "0.75", "110")}, "82.5", "18667.5", false, false},
		{"bull call spread", []risk.Leg{call("25000", true, "0.75", "120"), call("25100", false, "0.75", "80")},
			"30", "45", false, false},
		{"bull put spread, a credit", []risk.Leg{put("25000", false, "0.75", "110"), put("24900", true, "0.75", "70")},
			"45", "30", false, false},
		{"butterfly", []risk.Leg{call("24900", true, "0.75", "150"), call("25000", false, "1.5", "100"), call("25100", true, "0.75", "60")},
			"7.5", "67.5", false, false},
		{"covered call: a long future and a short call",
			[]risk.Leg{linearLeg(true, "0.75", "25000"), call("25100", false, "0.75", "120")},
			"18660", "", false, false},
		{"reversal: long call, short put, short future",
			[]risk.Leg{call("25000", true, "0.75", "180"), put("25000", false, "0.75", "110"), linearLeg(false, "0.75", "25050")},
			"15", "", false, false},
		{"arbitrage cannot lose", []risk.Leg{call("25000", true, "0.75", "80"), call("25100", false, "0.75", "120")},
			"0", "", false, false},

		{"naked short call", []risk.Leg{call("25000", false, "0.75", "120")}, "", "", true, false},
		{"naked short put", []risk.Leg{put("25000", false, "0.75", "110")}, "", "", true, false},
		{"short put and short future: a synthetic short call",
			[]risk.Leg{put("25000", false, "0.75", "110"), linearLeg(false, "0.75", "25050")}, "", "", true, false},
		{"short put against a bought future covers nothing",
			[]risk.Leg{put("25000", false, "0.75", "110"), linearLeg(true, "0.75", "25050")}, "", "", true, false},
		{"more puts sold than futures sold",
			[]risk.Leg{call("25000", true, "1.5", "180"), put("25000", false, "1.5", "110"), linearLeg(false, "0.75", "25050")},
			"", "", true, false},
		{"short linear", []risk.Leg{linearLeg(false, "1", "25000")}, "", "", true, false},
		{"long linear", []risk.Leg{linearLeg(true, "1", "25000")}, "25000", "", false, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b := risk.StructureBounds(tc.legs)
			if len(b.Unusable) != 0 {
				t.Fatalf("unusable legs %v", b.Unusable)
			}
			if b.LossUnbounded != tc.lossUnbounded || b.Bounded() == tc.lossUnbounded {
				t.Fatalf("LossUnbounded = %v, want %v", b.LossUnbounded, tc.lossUnbounded)
			}
			if tc.lossUnbounded {
				return
			}
			if !b.MaxLoss.Equal(d(tc.loss)) {
				t.Errorf("MaxLoss = %s, want %s", b.MaxLoss, tc.loss)
			}
			if b.ProfitUnbounded != tc.profitUnbounded {
				t.Errorf("ProfitUnbounded = %v, want %v", b.ProfitUnbounded, tc.profitUnbounded)
			}
			if tc.profit != "" && !b.MaxProfit.Equal(d(tc.profit)) {
				t.Errorf("MaxProfit = %s, want %s", b.MaxProfit, tc.profit)
			}
		})
	}
}

func TestWorstIsTheUnclampedLowestPayoff(t *testing.T) {
	// Bought the 1000 call at 10, sold the 1050 at 12: 2 a unit is kept below
	// 1000, so the worst payoff is a gain and the maximum loss is zero.
	b := risk.StructureBounds([]risk.Leg{call("1000", true, "50", "10"), call("1050", false, "50", "12")})
	if !b.Worst.Equal(d("100")) || !b.MaxLoss.IsZero() {
		t.Fatalf("worst %s, max loss %s", b.Worst, b.MaxLoss)
	}
	b = risk.StructureBounds([]risk.Leg{call("1000", true, "50", "30"), call("1050", false, "50", "12")})
	if !b.Worst.Equal(d("-900")) || !b.MaxLoss.Equal(d("900")) {
		t.Fatalf("worst %s, max loss %s", b.Worst, b.MaxLoss)
	}
}

func TestUnusableLegs(t *testing.T) {
	good := call("24000", true, "0.75", "50")
	cases := map[string]risk.Leg{
		"no quantity":     {Kind: risk.LegCall, Strike: d("25000"), Long: true, Price: d("10")},
		"no strike":       {Kind: risk.LegCall, Long: true, Quantity: d("0.75"), Price: d("10")},
		"negative price":  {Kind: risk.LegLinear, Long: true, Quantity: d("0.75"), Price: d("-1")},
		"unknown kind":    {Kind: "bond", Long: true, Quantity: d("1"), Price: d("10")},
		"negative amount": {Kind: risk.LegLinear, Long: true, Quantity: d("-1"), Price: d("10")},
	}
	for name, leg := range cases {
		b := risk.StructureBounds([]risk.Leg{good, leg})
		if !slices.Equal(b.Unusable, []int{1}) || b.Bounded() {
			t.Errorf("%s: %+v", name, b)
		}
		if risk.StructureBounds([]risk.Leg{good, leg}).Risk(d("1")).Defined {
			t.Errorf("%s: an unusable structure must not be defined risk", name)
		}
	}
}

func TestFloorIgnoresPremiums(t *testing.T) {
	bull := risk.StructureBounds([]risk.Leg{call("25000", true, "1", "1200"), call("25100", false, "1", "800")})
	bear := risk.StructureBounds([]risk.Leg{call("25000", false, "1", "1200"), call("25100", true, "1", "800")})
	if !bull.Floor.IsZero() || !bear.Floor.Equal(d("-100")) {
		t.Fatalf("floors: bull %s, bear %s", bull.Floor, bear.Floor)
	}
	// MaxLoss is premium-inclusive, Floor is not.
	if !bull.MaxLoss.Equal(d("400")) || !bear.MaxLoss.Equal(d("0")) {
		t.Fatalf("max losses: bull %s, bear %s", bull.MaxLoss, bear.MaxLoss)
	}
	if got := bull.Risk(d("0.5")); !got.Defined || !got.MaxLoss.Equal(d("200")) {
		t.Fatalf("risk = %+v", got)
	}
}

func TestNoMoreExposure(t *testing.T) {
	defined := func(floor string) risk.RiskOf {
		return risk.RiskOf{Defined: true, MaxLoss: d("1"), Floor: d(floor)}
	}
	undefined := risk.RiskOf{}
	tests := []struct {
		name          string
		before, after risk.RiskOf
		want          bool
	}{
		{"defined, floor rises", defined("-100"), defined("-40"), true},
		{"defined, floor unchanged", defined("-100"), defined("-100"), true},
		{"defined, floor falls", defined("-40"), defined("-100"), false},
		{"defined becomes undefined", defined("-100"), undefined, false},
		{"undefined becomes defined", undefined, defined("-100"), true},
		{"undefined stays undefined", undefined, undefined, false},
	}
	for _, tc := range tests {
		if got := risk.NoMoreExposure(tc.before, tc.after); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
	_ = decimal.Zero
}
