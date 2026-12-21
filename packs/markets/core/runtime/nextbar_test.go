// From dedun/core/runtime/nextbar_test.go, 5 Dec 2026; changes: module path renamed; removed SetFunding call.

package runtime_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/backtest"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/runtime"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

func TestCheckNextBarExecution(t *testing.T) {
	passive := func(w time.Duration) runtime.ExecutionStyle {
		return runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: w}
	}
	h := time.Hour
	for _, c := range []struct {
		name           string
		style          runtime.ExecutionStyle
		bar, rebalance time.Duration
		ok             bool
	}{
		{"30m wait, every 1h bar", passive(30 * time.Minute), h, h, false},
		{"1h wait, every 1h bar", passive(h), h, h, false},
		{"30m wait, every 2h", passive(30 * time.Minute), h, 2 * h, true},
		{"1h wait, every 2h", passive(h), h, 2 * h, true},
		{"30m wait, every 4h (the engine's parity spec)", passive(30 * time.Minute), h, 4 * h, true},
		{"90m wait, every 2h", passive(90 * time.Minute), h, 2 * h, false},
		{"90m wait, every 3h", passive(90 * time.Minute), h, 3 * h, true},
		{"5m wait on 1m bars, every 2m", passive(5 * time.Minute), time.Minute, 2 * time.Minute, false},
		{"aggressive every bar", runtime.ExecutionStyle{Kind: runtime.Aggressive}, h, h, true},
		{"no bars", passive(30 * time.Minute), 0, h, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			err := runtime.CheckNextBarExecution(c.style, c.bar, c.rebalance)
			if c.ok != (err == nil) {
				t.Fatalf("err = %v, want ok %v", err, c.ok)
			}
			if err != nil && (!errors.Is(err, runtime.ErrNextBarExecution) || !strings.Contains(err.Error(), "rebalance at least every")) {
				t.Errorf("refusal %q does not say what to change", err)
			}
		})
	}
	err := runtime.CheckNextBarExecution(passive(30*time.Minute), h, h)
	if err == nil || !strings.Contains(err.Error(), "every 2h0m0s") || strings.Contains(err.Error(), "at most 0s") {
		t.Errorf("refusal = %v", err)
	}
}

// passiveBacktest runs the scripted strategy, deciding to hold 0.1 at every
// one of decide (aligned to bar closes), passive first with maxWait, on
// next-bar fills over eight hours of bars and marks.
func passiveBacktest(t *testing.T, decide []time.Time, maxWait time.Duration) backtest.Result {
	t.Helper()
	spec := perp(t)
	rules := sim.NewStaticRules()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(rules.AddInstrument(spec))
	must(rules.SetFees("regular", spec.ID, costs.FeeTerms{Maker: d("0.0002"), Taker: d("0.0005"), Basis: costs.OnNotional}))
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	must(rules.SetLedger("USDT", ledger))
	model, err := fill.NewNextBar(fill.NextBarConfig{})
	must(err)
	x, err := sim.New(sim.Config{Venue: "binance", Rules: rules, FeeTier: "regular", Fill: model, Margin: sim.AssumedMargin("binance"),
		Balances: map[money.Asset]decimal.Decimal{"USDT": d("10000")}})
	must(err)
	plan := map[time.Time]string{}
	for _, at := range decide {
		plan[at] = "0.1"
	}
	g := gate(t)
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: plan, style: runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: maxWait}},
		Specs:    func(id instrument.ID, at time.Time) (instrument.Spec, error) { return rules.Spec(id, at) },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	must(err)
	res, err := backtest.Run(engaging(t, barsAndMarks(spec, 8), nil, nil), backtest.Config{Venue: "binance", Exchange: x, Engine: e, Gate: g})
	must(err)
	return res
}

// TestNextBarExecutionIsWhatTheBacktestDoes: the combination the check
// refuses really never trades in a backtest, and the one it allows does.
// The bars rise all day, so a resting bid never trades through: only the
// crossed remainder can fill.
func TestNextBarExecutionIsWhatTheBacktestDoes(t *testing.T) {
	var hourly, twoHourly []time.Time
	for h := 1; h <= 7; h++ {
		hourly = append(hourly, t0.Add(time.Duration(h)*time.Hour))
		if h%2 == 1 {
			twoHourly = append(twoHourly, t0.Add(time.Duration(h)*time.Hour))
		}
	}
	if err := runtime.CheckNextBarExecution(runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 30 * time.Minute}, time.Hour, time.Hour); err == nil {
		t.Fatal("the check allows a 30m wait every hour")
	}
	if res := passiveBacktest(t, hourly, 30*time.Minute); len(res.Fills) != 0 {
		t.Errorf("hourly with a 30m wait filled: %+v", res.Fills)
	}
	if err := runtime.CheckNextBarExecution(runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 30 * time.Minute}, time.Hour, 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	if res := passiveBacktest(t, twoHourly, 30*time.Minute); len(res.Fills) == 0 {
		t.Error("every two hours with a 30m wait never filled")
	}
}
