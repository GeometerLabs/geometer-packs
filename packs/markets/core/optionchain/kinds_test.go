// From dedun/core/optionchain/kinds_test.go, 6 Dec 2026; changes: module path renamed.

package optionchain_test

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/optionchain"
)

// kindChain is a 30 day chain around 30000 whose put-call parity holds at no
// rate: five strikes, each with a put and a call. Every quote is the mark less
// and plus 5% unless the key (such as "27000P") is in mark (a different mark)
// or in oneSided (no bid, so the contract cannot be sold).
//
//	strike   call mark / delta     put mark / |delta|
//	24000    0.21   / 0.85         0.01  / 0.15
//	27000    0.12   / 0.70         0.02  / 0.30
//	30000    0.07   / 0.50         0.07  / 0.50
//	33000    0.035  / 0.30         0.135 / 0.70
//	36000    0.015  / 0.15         0.215 / 0.85
func kindChain(mark map[string]float64, oneSided map[string]bool) *optionchain.Book {
	b := optionchain.NewBook(series)
	expiry := t0.Add(30 * 24 * time.Hour)
	for _, row := range []struct {
		k          int
		call, cd   float64
		put, pdAbs float64
	}{
		{24000, 0.21, 0.85, 0.01, 0.15},
		{27000, 0.12, 0.70, 0.02, 0.30},
		{30000, 0.07, 0.50, 0.07, 0.50},
		{33000, 0.035, 0.30, 0.135, 0.70},
		{36000, 0.015, 0.15, 0.215, 0.85},
	} {
		for _, side := range []struct {
			right string
			mark  float64
			delta float64
		}{{"C", row.call, row.cd}, {"P", row.put, -row.pdAbs}} {
			key := fmt.Sprintf("%d%s", row.k, side.right)
			m := side.mark
			if v, ok := mark[key]; ok {
				m = v
			}
			e := ticker(t0, expiry, row.k, side.right, m, 0.5, side.delta, 30000)
			if oneSided[key] {
				e.OptionTicker.Bid = d("0")
			}
			b.Observe(&e)
		}
	}
	return b
}

func describe(s optionchain.Structure) string {
	var parts []string
	for _, l := range s.Legs {
		sign := "+"
		if l.Sign < 0 {
			sign = "-"
		}
		n := ""
		if l.Qty > 1 {
			n = fmt.Sprint(l.Qty) + "x"
		}
		parts = append(parts, fmt.Sprintf("%s%s%d%s", sign, n, int(l.Quote.Strike), string(l.Quote.Right)[:1]))
	}
	return strings.Join(parts, " ")
}

// payoffMin is the structure's worst payoff at expiry net of the premiums at
// the touch, per unit, in the strike asset, found the long way: the payoff is
// piecewise linear, so its minimum is at zero, at a strike or beyond the top
// strike (checked a long way out).
func payoffMin(s optionchain.Structure) float64 {
	points := []float64{0, 10 * s.Underlying}
	for _, l := range s.Legs {
		points = append(points, l.Quote.Strike)
	}
	sort.Float64s(points)
	worst := math.Inf(1)
	for _, p := range points {
		var v float64
		for _, l := range s.Legs {
			intrinsic := math.Max(0, p-l.Quote.Strike)
			price := l.Quote.Ask
			if string(l.Quote.Right) == "put" {
				intrinsic = math.Max(0, l.Quote.Strike-p)
			}
			if l.Sign < 0 {
				price = l.Quote.Bid
			}
			v += float64(l.Sign*l.Qty) * (intrinsic - price*s.Underlying)
		}
		worst = math.Min(worst, v)
	}
	return -worst
}

func TestEveryKindIsSelectedFromAHandBuiltChain(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	delta := func(x float64) optionchain.Target { return optionchain.Target{Delta: x} }
	money := func(x float64) optionchain.Target { return optionchain.Target{Moneyness: x} }
	for _, tc := range []struct {
		name        string
		kind        string
		short, long optionchain.Target
		legs        string
		premium     float64 // net credit; negative is a debit
		maxLoss     float64
	}{
		{"put spread", optionchain.PutSpread, delta(0.3), delta(0.15), "-27000p +24000p",
			0.02*0.95 - 0.01*1.05, 3000 - (0.02*0.95-0.01*1.05)*30000},
		{"put spread by moneyness", optionchain.PutSpread, money(0.9), money(0.8), "-27000p +24000p",
			0.02*0.95 - 0.01*1.05, 3000 - (0.02*0.95-0.01*1.05)*30000},
		{"iron condor", optionchain.IronCondor, delta(0.3), delta(0.15), "-27000p +24000p -33000c +36000c",
			0.02*0.95 - 0.01*1.05 + 0.035*0.95 - 0.015*1.05, 3000 - (0.02*0.95-0.01*1.05+0.035*0.95-0.015*1.05)*30000},
		{"call spread", optionchain.CallSpread, delta(0.3), delta(0.15), "-33000c +36000c",
			0.035*0.95 - 0.015*1.05, 3000 - (0.035*0.95-0.015*1.05)*30000},
		{"call spread by moneyness", optionchain.CallSpread, money(0.9), money(0.8), "-33000c +36000c",
			0.035*0.95 - 0.015*1.05, 3000 - (0.035*0.95-0.015*1.05)*30000},
		{"bull call spread", optionchain.BullCallSpread, delta(0.15), delta(0.3), "+33000c -36000c",
			0.015*0.95 - 0.035*1.05, (0.035*1.05 - 0.015*0.95) * 30000},
		{"bear put spread", optionchain.BearPutSpread, delta(0.15), delta(0.3), "+27000p -24000p",
			0.01*0.95 - 0.02*1.05, (0.02*1.05 - 0.01*0.95) * 30000},
		{"iron butterfly", optionchain.IronButterfly, optionchain.Target{}, delta(0.3), "-30000p -30000c +27000p +33000c",
			2*0.07*0.95 - 0.02*1.05 - 0.035*1.05, 3000 - (2*0.07*0.95-0.02*1.05-0.035*1.05)*30000},
		{"butterfly", optionchain.Butterfly, optionchain.Target{}, delta(0.3), "+27000c -2x30000c +33000c",
			2*0.07*0.95 - 0.12*1.05 - 0.035*1.05, (0.12*1.05 + 0.035*1.05 - 2*0.07*0.95) * 30000},
		{"long straddle", optionchain.LongStraddle, optionchain.Target{}, optionchain.Target{}, "+30000c +30000p",
			-2 * 0.07 * 1.05, 2 * 0.07 * 1.05 * 30000},
		{"long strangle", optionchain.LongStrangle, optionchain.Target{}, delta(0.3), "+27000p +33000c",
			-(0.02*1.05 + 0.035*1.05), (0.02*1.05 + 0.035*1.05) * 30000},
	} {
		req := optionchain.Request{Kind: tc.kind, DTE: 30 * 24 * time.Hour, Short: tc.short, Long: tc.long}
		got, why := kindChain(nil, nil).Select(t0, req, r)
		if why != "" {
			t.Errorf("%s: %s", tc.name, why)
			continue
		}
		if got := describe(got); got != tc.legs {
			t.Errorf("%s: legs = %s, want %s", tc.name, got, tc.legs)
		}
		if math.Abs(got.Credit-tc.premium) > 1e-9 {
			t.Errorf("%s: net credit = %v, want %v", tc.name, got.Credit, tc.premium)
		}
		if math.Abs(got.MaxLossPerUnit-tc.maxLoss) > 1e-6 {
			t.Errorf("%s: max loss per unit = %v, want %v", tc.name, got.MaxLossPerUnit, tc.maxLoss)
		}
		// The same figure, found by evaluating the payoff at zero, at every
		// strike and a long way out.
		if m := payoffMin(got); math.Abs(m-got.MaxLossPerUnit) > 1e-6 {
			t.Errorf("%s: payoff minimum %v, max loss %v", tc.name, m, got.MaxLossPerUnit)
		}
	}
}

func TestACreditKindWithNoCreditAndADebitKindWithNoDebitAreRefused(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	delta := func(x float64) optionchain.Target { return optionchain.Target{Delta: x} }
	none := optionchain.Target{}
	for _, tc := range []struct {
		name        string
		kind        string
		short, long optionchain.Target
		mark        map[string]float64
		want        string
	}{
		// The long wing costs more than the short strike earns.
		{"put spread", optionchain.PutSpread, delta(0.3), delta(0.15), map[string]float64{"24000P": 0.5}, "no credit"},
		{"call spread", optionchain.CallSpread, delta(0.3), delta(0.15), map[string]float64{"36000C": 0.5}, "no credit"},
		{"iron condor", optionchain.IronCondor, delta(0.3), delta(0.15), map[string]float64{"24000P": 0.5, "36000C": 0.5}, "no credit"},
		{"iron butterfly", optionchain.IronButterfly, none, delta(0.3), map[string]float64{"27000P": 0.5, "33000C": 0.5}, "no credit"},
		// The short leg earns more than the long leg costs: a credit, not a debit.
		{"bull call spread", optionchain.BullCallSpread, delta(0.15), delta(0.3), map[string]float64{"36000C": 0.5}, "no debit"},
		{"bear put spread", optionchain.BearPutSpread, delta(0.15), delta(0.3), map[string]float64{"24000P": 0.5}, "no debit"},
		{"butterfly", optionchain.Butterfly, none, delta(0.3), map[string]float64{"30000C": 0.5}, "no debit"},
	} {
		req := optionchain.Request{Kind: tc.kind, DTE: 30 * 24 * time.Hour, Short: tc.short, Long: tc.long}
		got, why := kindChain(tc.mark, nil).Select(t0, req, r)
		if why == "" || !strings.Contains(why, tc.want) {
			t.Errorf("%s: opened %s or refused for %q, want %q", tc.name, describe(got), why, tc.want)
		}
	}
}

func TestAnUnquotedLegRefusesEveryKind(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	delta := func(x float64) optionchain.Target { return optionchain.Target{Delta: x} }
	none := optionchain.Target{}
	for _, tc := range []struct {
		name        string
		kind        string
		short, long optionchain.Target
		bare        []string // each of these, unquoted in turn, refuses the structure
	}{
		{"put spread", optionchain.PutSpread, delta(0.3), delta(0.15), []string{"27000P", "24000P"}},
		{"iron condor", optionchain.IronCondor, delta(0.3), delta(0.15), []string{"27000P", "24000P", "33000C", "36000C"}},
		{"call spread", optionchain.CallSpread, delta(0.3), delta(0.15), []string{"33000C", "36000C"}},
		{"bull call spread", optionchain.BullCallSpread, delta(0.15), delta(0.3), []string{"33000C", "36000C"}},
		{"bear put spread", optionchain.BearPutSpread, delta(0.15), delta(0.3), []string{"27000P", "24000P"}},
		{"iron butterfly", optionchain.IronButterfly, none, delta(0.3), []string{"30000P", "30000C", "27000P", "33000C"}},
		{"butterfly", optionchain.Butterfly, none, delta(0.3), []string{"27000C", "30000C", "33000C"}},
		{"long straddle", optionchain.LongStraddle, none, none, []string{"30000C", "30000P"}},
		{"long strangle", optionchain.LongStrangle, none, delta(0.3), []string{"27000P", "33000C"}},
	} {
		req := optionchain.Request{Kind: tc.kind, DTE: 30 * 24 * time.Hour, Short: tc.short, Long: tc.long}
		if _, why := kindChain(nil, nil).Select(t0, req, r); why != "" {
			t.Errorf("%s: the whole chain refused: %s", tc.name, why)
			continue
		}
		for _, key := range tc.bare {
			if got, why := kindChain(nil, map[string]bool{key: true}).Select(t0, req, r); why == "" {
				t.Errorf("%s with %s unquoted: opened %s", tc.name, key, describe(got))
			}
		}
	}
}

func TestSelectRefusesTargetsThatDoNotFitTheKind(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	delta := func(x float64) optionchain.Target { return optionchain.Target{Delta: x} }
	money := func(x float64) optionchain.Target { return optionchain.Target{Moneyness: x} }
	for name, req := range map[string]optionchain.Request{
		"unknown kind":                         {Kind: "calendar", Short: delta(0.3), Long: delta(0.15)},
		"straddle given a long":                {Kind: optionchain.LongStraddle, Long: delta(0.3)},
		"straddle given a short":               {Kind: optionchain.LongStraddle, Short: delta(0.3)},
		"strangle given a short":               {Kind: optionchain.LongStrangle, Short: delta(0.3), Long: delta(0.3)},
		"strangle without a long":              {Kind: optionchain.LongStrangle},
		"iron butterfly given a short":         {Kind: optionchain.IronButterfly, Short: delta(0.3), Long: delta(0.15)},
		"put spread without a short":           {Kind: optionchain.PutSpread, Long: delta(0.15)},
		"credit spread with the long nearer":   {Kind: optionchain.PutSpread, Short: delta(0.15), Long: delta(0.3)},
		"debit spread with the long further":   {Kind: optionchain.BullCallSpread, Short: delta(0.3), Long: delta(0.15)},
		"credit spread with equal targets":     {Kind: optionchain.CallSpread, Short: delta(0.3), Long: delta(0.3)},
		"spread mixing delta and moneyness":    {Kind: optionchain.PutSpread, Short: delta(0.3), Long: money(0.8)},
		"moneyness credit spread, long nearer": {Kind: optionchain.CallSpread, Short: money(0.8), Long: money(0.9)},
	} {
		req.DTE = 30 * 24 * time.Hour
		if got, why := kindChain(nil, nil).Select(t0, req, r); why == "" {
			t.Errorf("%s: opened %s", name, describe(got))
		}
	}
}

// The table is the only description of a kind: each row says what the kind
// takes, and the reading of it is the same for all.
func TestTheKindTable(t *testing.T) {
	want := []string{"put_spread", "iron_condor", "call_spread", "bull_call_spread", "bear_put_spread", "iron_butterfly", "butterfly", "long_straddle", "long_strangle"}
	if got := optionchain.Kinds(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("kinds = %v", got)
	}
	for _, name := range want {
		k, ok := optionchain.Lookup(name)
		if !ok || k.Name != name || len(k.Legs) == 0 {
			t.Fatalf("lookup %s: %v %v", name, k, ok)
		}
	}
	if _, ok := optionchain.Lookup("calendar"); ok {
		t.Error("an unknown kind was found")
	}
	type uses struct{ short, long, two bool }
	for name, w := range map[string]uses{
		"put_spread": {true, true, false}, "iron_condor": {true, true, true}, "call_spread": {true, true, false},
		"bull_call_spread": {true, true, false}, "bear_put_spread": {true, true, false}, "iron_butterfly": {false, true, true},
		"butterfly": {false, true, true}, "long_straddle": {false, false, false}, "long_strangle": {false, true, true},
	} {
		k, _ := optionchain.Lookup(name)
		if k.UsesShort() != w.short || k.UsesLong() != w.long || k.TwoSided() != w.two {
			t.Errorf("%s: short %v long %v two-sided %v", name, k.UsesShort(), k.UsesLong(), k.TwoSided())
		}
	}
	for _, name := range []string{"put_spread", "iron_condor", "call_spread", "iron_butterfly"} {
		if k, _ := optionchain.Lookup(name); !k.Credit {
			t.Errorf("%s should take a credit", name)
		}
	}
	for _, name := range []string{"bull_call_spread", "bear_put_spread", "butterfly", "long_straddle", "long_strangle"} {
		if k, _ := optionchain.Lookup(name); k.Credit {
			t.Errorf("%s should pay a debit", name)
		}
	}
}
