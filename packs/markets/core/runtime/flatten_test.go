// From dedun/core/runtime/flatten_test.go, 5 Dec 2026; changes: module path renamed; removed SetFunding call.

package runtime_test

import (
	"iter"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/backtest"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// barsAndMarks are hourly bars (as bars) plus a mark at :15, :30 and :45 of
// every hour, priced on the bar's path, in replay order.
func barsAndMarks(spec instrument.Spec, n int) []marketdata.Event {
	out := bars(spec, n)
	for h := 0; h < n; h++ {
		for q := 1; q <= 3; q++ {
			at := t0.Add(time.Duration(h)*time.Hour + time.Duration(q)*15*time.Minute)
			price := decimal.FromInt(int64(50000 + 100*h + 10*q))
			out = append(out, marketdata.Event{Kind: marketdata.KindMark, Venue: "binance", Mark: &marketdata.MarkPrice{Instrument: spec.ID, Price: price, Times: marketdata.Times{Exchange: at, Received: at}}})
		}
	}
	slices.SortFunc(out, marketdata.Compare)
	return out
}

// engagement is a kill-switch mode a human engages on the strategy at At.
type engagement struct {
	At   time.Time
	Mode risk.Mode
}

// engaging yields the events, engaging each mode on the switch just before
// the first event available at its time: the simulated venue then sees that
// event first and the runtime evaluates the switch on it, as a driver that
// engages between events and evaluates at once would.
func engaging(t *testing.T, events []marketdata.Event, sw *risk.Switch, eng []engagement) iter.Seq2[marketdata.Event, error] {
	return func(yield func(marketdata.Event, error) bool) {
		next := 0
		for _, e := range events {
			for next < len(eng) && !e.AvailableAt().Before(eng[next].At) {
				if _, err := sw.Engage(risk.StrategyScope("scripted"), eng[next].Mode, risk.Human("ops"), "test", eng[next].At); err != nil {
					t.Fatal(err)
				}
				next++
			}
			if !yield(e, nil) {
				return
			}
		}
	}
}

// flattenBacktest runs the scripted strategy through core/backtest on the
// next-bar simulator, with bars and marks, engaging the modes as it goes.
func flattenBacktest(t *testing.T, plan map[time.Time]string, eng []engagement) (backtest.Result, *runtime.Engine) {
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
	sw := risk.NewSwitch()
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: plan, style: runtime.ExecutionStyle{Kind: runtime.Aggressive}},
		Specs:    func(id instrument.ID, at time.Time) (instrument.Spec, error) { return rules.Spec(id, at) },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Switch: sw, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	must(err)
	res, err := backtest.Run(engaging(t, barsAndMarks(spec, 8), sw, eng), backtest.Config{Venue: "binance", Exchange: x, Engine: e, Gate: g, EquityEvery: time.Hour})
	must(err)
	return res, e
}

// TestFlattenClosesThePositionInABacktest opens a position, engages Flatten
// between bars, and lets marks arrive while the flattening order waits for
// its bar, and the strategy decide (to add) on the bar in between. Under the
// next-bar model the order must survive both and fill: the book ends flat,
// the venue agrees, and the fill is recorded.
func TestFlattenClosesThePositionInABacktest(t *testing.T) {
	spec := perp(t)
	// Long 0.1 decided at 01:00, filled at the 01:00 bar's open (reported at
	// 02:00); a decision to go to 0.2 at 03:00, while the flattening order
	// placed at 02:15 waits for the 03:00 bar (reported at 04:00).
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1", t0.Add(3 * time.Hour): "0.2"}
	res, eng := flattenBacktest(t, plan, []engagement{{t0.Add(2*time.Hour + 15*time.Minute), risk.Flatten}})
	if len(res.Breaks) != 0 {
		t.Fatalf("book and venue disagree: %+v", res.Breaks)
	}
	if pos := eng.Book().Position(spec.ID); !pos.IsZero() {
		t.Fatalf("position %s after Flatten, want flat; fills %+v", pos, res.Fills)
	}
	if len(res.Fills) != 2 {
		t.Fatalf("fills = %+v, want the entry and one flattening fill", res.Fills)
	}
	entry, exit := res.Fills[0], res.Fills[1]
	if entry.Side != order.Buy || !entry.Size.Equal(d("0.1")) {
		t.Errorf("entry = %+v", entry)
	}
	if !strings.HasPrefix(string(exit.ClientID), "kf") || exit.Side != order.Sell || !exit.Size.Equal(d("0.1")) {
		t.Errorf("exit = %+v, want a kill-switch sell of 0.1", exit)
	}
	// The 03:00 bar opens at 50300; the order fills there, at 04:00.
	if !exit.Exchange.Equal(t0.Add(4*time.Hour)) || !exit.Price.Equal(d("50300")) {
		t.Errorf("exit at %s for %s, want the 03:00 bar's open 50300 reported at 04:00", exit.Exchange, exit.Price)
	}
	// The flattening order was placed once and never cancelled.
	view, ok := eng.Order(exit.ClientID)
	if !ok || view.Status != order.Filled || view.CancelSent {
		t.Errorf("flattening order = %+v", view)
	}
	if len(res.Rejected) != 0 {
		t.Errorf("rejected: %+v", res.Rejected)
	}
	// The 03:00 decision to add waited for the flattening order, then was
	// refused by the switch rather than sent.
	var at3 *runtime.Decision
	for i := range res.Decisions {
		if res.Decisions[i].At.Equal(t0.Add(3 * time.Hour)) {
			at3 = &res.Decisions[i]
		}
	}
	if at3 == nil || len(at3.Orders) != 0 || len(at3.Refusals) == 0 || at3.Refusals[0].Code != risk.CodeKillFlatten {
		t.Errorf("03:00 decision = %+v, want its order refused under Flatten", at3)
	}
}

// TestHaltedStillCancelsAFlatteningOrder: Halted, the hands-off stop, takes
// back a flattening order still waiting for its bar, so the position stays.
func TestHaltedStillCancelsAFlatteningOrder(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1"}
	res, eng := flattenBacktest(t, plan, []engagement{
		{t0.Add(2*time.Hour + 15*time.Minute), risk.Flatten},
		{t0.Add(2*time.Hour + 30*time.Minute), risk.Halted},
	})
	if pos := eng.Book().Position(spec.ID); !pos.Equal(d("0.1")) {
		t.Fatalf("position %s, want 0.1 kept under Halted; fills %+v", pos, res.Fills)
	}
	if len(res.Fills) != 1 || len(res.Breaks) != 0 {
		t.Errorf("fills = %+v, breaks %+v; want only the entry", res.Fills, res.Breaks)
	}
	if len(eng.Orders()) != 0 {
		t.Errorf("orders still open under Halted: %+v", eng.Orders())
	}
}
