// From dedun/core/runtime/drawdownstop_test.go, 5 Dec 2026; changes: module path renamed; removed SetFunding call.

package runtime_test

import (
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/backtest"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// fallBars is how many bars trendBars moves for before the price stands still.
const fallBars = 8

// trendBars are hourly bars opening at 50000 + step×h for the first fallBars
// bars and flat after, with a mark at :30.
func trendBars(spec instrument.Spec, n int, step int64) []marketdata.Event {
	var out []marketdata.Event
	for h := 0; h < n; h++ {
		start := t0.Add(time.Duration(h) * time.Hour)
		open := decimal.FromInt(50000 + step*int64(min(h, fallBars)))
		closePrice := open.Add(decimal.FromInt(step * int64(min(h+1, fallBars)-min(h, fallBars))))
		out = append(out, marketdata.Event{Kind: marketdata.KindBar, Venue: "binance", Bar: &marketdata.Bar{
			Instrument: spec.ID, Start: start, Interval: time.Hour, Open: open, High: open.Add(d("10")), Low: closePrice.Sub(d("10")), Close: closePrice,
			Volume: d("1000"), Trades: 100, Times: marketdata.Times{Exchange: start, Received: start.Add(time.Hour)}}})
		at := start.Add(90 * time.Minute)
		out = append(out, marketdata.Event{Kind: marketdata.KindMark, Venue: "binance", Mark: &marketdata.MarkPrice{Instrument: spec.ID,
			Price: closePrice, Times: marketdata.Times{Exchange: at, Received: at}}})
	}
	sortEvents(out)
	return out
}

func sortEvents(ev []marketdata.Event) {
	for i := 1; i < len(ev); i++ {
		for j := i; j > 0 && marketdata.Compare(ev[j], ev[j-1]) < 0; j-- {
			ev[j], ev[j-1] = ev[j-1], ev[j]
		}
	}
}

// growing asks for a little more every hour from 01:00, up to 0.6 BTC (about
// 30% of the 10,000 account at the opening price, under the margin limit).
func growing(plan map[time.Time]string) {
	for h := 1; h < 14; h++ {
		plan[t0.Add(time.Duration(h)*time.Hour)] = decimal.FromInt(int64(h)).Mul(d("0.045")).String()
	}
}

// drawdownRun replays a scripted strategy through the next-bar simulator.
func drawdownRun(t *testing.T, plan map[time.Time]string, step int64, cfg func(*runtime.Config)) (backtest.Result, *runtime.Engine) {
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
	g := gate(t)
	c := runtime.Config{
		Strategy: &scripted{spec: spec, plan: plan, style: runtime.ExecutionStyle{Kind: runtime.Aggressive}},
		Specs:    func(id instrument.ID, at time.Time) (instrument.Spec, error) { return rules.Spec(id, at) },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	}
	if cfg != nil {
		cfg(&c)
	}
	e, err := runtime.NewEngine(c)
	must(err)
	events := trendBars(spec, 14, step)
	res, err := backtest.Run(func(yield func(marketdata.Event, error) bool) {
		for _, ev := range events {
			if !yield(ev, nil) {
				return
			}
		}
	}, backtest.Config{Venue: "binance", Exchange: x, Engine: e, Gate: g, EquityEvery: time.Hour})
	must(err)
	return res, e
}

// A strategy that goes long and keeps adding into a falling market breaches
// its drawdown limit. With StopOnDrawdown the runtime closes the position,
// asks the strategy for nothing more, and says
// when it stopped; without it, the position sits frozen with every later
// decision refused.
func TestAReplayFlattensAndStopsAtTheDrawdownLimit(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{}
	growing(plan)
	frozen, frozenEngine := drawdownRun(t, plan, -1500, nil)
	if frozenEngine.Stopped() != nil || frozen.Stopped != nil {
		t.Fatal("a replay without StopOnDrawdown must not stop")
	}
	if frozenEngine.Book().Position(spec.ID).IsZero() {
		t.Fatal("control: the position should still be open at the end without the stop")
	}
	var frozenRefusals int
	for _, dec := range frozen.Decisions {
		frozenRefusals += len(dec.Refusals)
	}
	if frozenRefusals == 0 {
		t.Fatal("control: nothing was refused after the losses, so the scenario does not freeze")
	}

	res, eng := drawdownRun(t, plan, -1500, func(c *runtime.Config) { c.StopOnDrawdown = true })
	st := res.Stopped
	if st == nil || eng.Stopped() == nil || *st != *eng.Stopped() {
		t.Fatalf("stopped = %+v, want a record", st)
	}
	if st.Cause != "strategy_drawdown" || !st.Equity.LessThan(st.HighWaterMark) || !st.HighWaterMark.Sub(st.Equity).GreaterThan(st.Limit) {
		t.Errorf("record = %+v: the fall must exceed the limit", st)
	}
	if !eng.Book().Position(spec.ID).IsZero() {
		t.Errorf("position %s at the end, want flat", eng.Book().Position(spec.ID))
	}
	for _, dec := range res.Decisions {
		if dec.At.After(st.At) {
			t.Errorf("decision at %s after the stop at %s", dec.At, st.At)
		}
	}
	var closing int
	for _, f := range res.Fills {
		if f.Exchange.After(st.At) {
			closing++
			if !strings.HasPrefix(string(f.ClientID), "kf") {
				t.Errorf("fill after the stop is not a flattening fill: %+v", f)
			}
			if f.Exchange.After(st.At.Add(4 * time.Hour)) {
				t.Errorf("flattening fill at %s, more than a few bars after the stop at %s", f.Exchange, st.At)
			}
		}
	}
	if closing == 0 {
		t.Error("no fill closed the position after the stop")
	}
	if len(res.Breaks) != 0 || len(res.Rejected) != 0 {
		t.Errorf("breaks %+v rejected %+v", res.Breaks, res.Rejected)
	}
}

// A run that never breaches is the same run with the option on.
func TestTheDrawdownStopLeavesARunThatNeverBreachesAlone(t *testing.T) {
	plan := map[time.Time]string{t0.Add(time.Hour): "0.5", t0.Add(5 * time.Hour): "0.2"}
	plain, _ := drawdownRun(t, plan, 100, nil)
	stop, _ := drawdownRun(t, plan, 100, func(c *runtime.Config) { c.StopOnDrawdown = true })
	if stop.Stopped != nil {
		t.Fatalf("stopped = %+v on a rising market", stop.Stopped)
	}
	if plain.Digest != stop.Digest || len(plain.Fills) == 0 {
		t.Errorf("digests differ: %s and %s (fills %d)", plain.Digest, stop.Digest, len(plain.Fills))
	}
}

// With a kill switch configured the switch halts the strategy as it does live
// and the option is ignored: nothing is flattened here.
func TestTheDrawdownStopYieldsToAConfiguredSwitch(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{}
	growing(plan)
	sw := risk.NewSwitch()
	res, eng := drawdownRun(t, plan, -1500, func(c *runtime.Config) { c.StopOnDrawdown, c.Switch = true, sw })
	if res.Stopped != nil {
		t.Fatalf("stopped = %+v, want the switch alone to act", res.Stopped)
	}
	if got := sw.ModeOf(risk.StrategyScope("scripted")); got != risk.Halted {
		t.Errorf("strategy mode = %s, want halted: the live behaviour", got)
	}
	if eng.Book().Position(spec.ID).IsZero() {
		t.Error("Halted places no orders, so the position stays open")
	}
}
