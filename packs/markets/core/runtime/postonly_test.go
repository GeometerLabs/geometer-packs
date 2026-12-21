// From dedun/core/runtime/postonly_test.go, 5 Dec 2026; changes: module path renamed; removed SetFunding call.

package runtime_test

import (
	"slices"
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

// These tests hold the runtime to its rule for a post-only order the venue
// ends itself: the unfilled remainder crosses, as an aggressive order through
// the gate, instead of leaving the leg unfilled. See working.endedByVenue.

// passiveEntry returns an engine with one passive-first entry order working:
// a post-only buy of 0.1 at the touch, with a long deadline.
func passiveEntry(t *testing.T, sw *risk.Switch) (*runtime.Engine, runtime.Action) {
	t.Helper()
	spec := perp(t)
	e := engine(t, &scripted{spec: spec, plan: map[time.Time]string{t0.Add(time.Hour): "0.1"}, style: runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 3 * time.Hour}}, sw)
	var sub []runtime.Action
	for _, ev := range bars(spec, 2) {
		actions, err := e.OnMarket(ev)
		if err != nil {
			t.Fatal(err)
		}
		sub = append(sub, actions...)
	}
	if len(sub) != 1 || sub[0].Kind != runtime.Submit {
		t.Fatalf("actions = %+v, want the passive entry", sub)
	}
	req := sub[0].Approved.Request()
	if !req.PostOnly || req.Type != order.Limit || req.Side != order.Buy || !req.Size.Equal(d("0.1")) {
		t.Fatalf("entry = %+v, want a post-only limit buy of 0.1", req)
	}
	return e, sub[0]
}

// nextEvent feeds the instrument's next bar, the market event on which the
// runtime sends a refused post-only order's follow-up, and returns what it
// asks for.
func nextEvent(t *testing.T, e *runtime.Engine) []runtime.Action {
	t.Helper()
	actions, err := e.OnMarket(bars(perp(t), 3)[2])
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

// followUp checks that actions are exactly one aggressive order for the
// remaining size of the passive order it follows, the next attempt of the
// same decision and leg, and returns it.
func followUp(t *testing.T, passive runtime.Action, actions []runtime.Action, size string) runtime.Action {
	t.Helper()
	if len(actions) != 1 || actions[0].Kind != runtime.Submit {
		t.Fatalf("actions = %+v, want one aggressive submit", actions)
	}
	was, got := passive.Approved.Request(), actions[0].Approved.Request()
	if got.Type != order.Market || got.PostOnly || got.Side != was.Side || got.Instrument != was.Instrument || !got.Size.Equal(d(size)) {
		t.Errorf("follow-up = %+v, want a market %s of %s on %s", got, was.Side, size, was.Instrument)
	}
	if want := was.ClientID[:len(was.ClientID)-1] + "1"; got.ClientID != want {
		t.Errorf("follow-up client ID %s, want attempt 1 of the same decision and leg (%s)", got.ClientID, want)
	}
	if actions[0].Approved.DecisionID() == "" || actions[0].ClientID != got.ClientID {
		t.Errorf("follow-up action %+v is not an approved order", actions[0])
	}
	return actions[0]
}

func TestRejectedPostOnlyOrderCrossesItsRemainder(t *testing.T) {
	e, passive := passiveEntry(t, nil)
	// The venue's answer sends nothing yet: the runtime owns the remainder
	// (Crossed), and sends it when the instrument's next market event shows
	// it the market as it is.
	if acts := e.OnAck(order.Ack{ClientID: passive.ClientID, Status: order.Rejected, Reason: "post_only_would_cross"}); len(acts) != 0 {
		t.Fatalf("the acknowledgement sent %+v at once", acts)
	}
	was, ok := e.Order(passive.ClientID)
	if !ok || was.Status != order.Rejected || !was.Crossed || len(e.Orders()) != 0 {
		t.Errorf("the refused order = %+v, %v; open %+v: want Rejected and Crossed, nothing open yet", was, ok, e.Orders())
	}
	cross := followUp(t, passive, nextEvent(t, e), "0.1")
	if was, _ = e.Order(passive.ClientID); !was.Crossed {
		t.Errorf("the refused order = %+v, want Crossed", was)
	}
	if views := e.Orders(); len(views) != 1 || views[0].Request.ClientID != cross.ClientID || views[0].Crossed {
		t.Errorf("open orders = %+v, want only the follow-up, not crossed", views)
	}
	// The follow-up belongs to the decision, so a fill of it joins to it.
	dec := e.Decisions()[0]
	if len(dec.Orders) != 2 || dec.Orders[1] != cross.ClientID || len(dec.Refusals) != 0 {
		t.Errorf("decision orders %v, refusals %v", dec.Orders, dec.Refusals)
	}

	// The stream saying the same thing, and the acknowledgement repeated, do
	// not send it twice, and neither does the next event.
	for name, again := range map[string]func() []runtime.Action{
		"the acknowledgement again": func() []runtime.Action {
			return e.OnAck(order.Ack{ClientID: passive.ClientID, Status: order.Rejected})
		},
		"the stream's update": func() []runtime.Action {
			acts, err := e.OnExecution("binance", order.Event{Update: &order.Update{ClientID: passive.ClientID, Instrument: was.Request.Instrument, Status: order.Rejected, Remaining: d("0.1")}})
			if err != nil {
				t.Fatal(err)
			}
			return acts
		},
	} {
		if acts := again(); len(acts) != 0 {
			t.Errorf("%s sent %+v", name, acts)
		}
	}
	if acts := nextEvent(t, e); len(acts) != 0 {
		t.Errorf("the event after the follow-up sent %+v", acts)
	}

	// The follow-up fills and the position is the target: the leg is done.
	f := order.Fill{ClientID: cross.ClientID, TradeID: "T1", Instrument: was.Request.Instrument, Side: order.Buy, Price: d("50100"), Size: d("0.1"),
		Fee: fee("2.505"), Liquidity: order.Taker, Exchange: t0.Add(time.Hour), Received: t0.Add(time.Hour)}
	if _, err := e.OnExecution("binance", order.Event{Fill: &f}); err != nil {
		t.Fatal(err)
	}
	if pos := e.Book().Position(was.Request.Instrument); !pos.Equal(d("0.1")) || len(e.Orders()) != 0 {
		t.Errorf("position %s, open orders %+v; want 0.1 and none", pos, e.Orders())
	}
}

func TestExpiredPostOnlyOrderCrossesWhatIsLeft(t *testing.T) {
	e, passive := passiveEntry(t, nil)
	id := passive.Approved.Request().Instrument
	// Part of it traded before the venue expired it on its own.
	f := order.Fill{ClientID: passive.ClientID, TradeID: "T1", Instrument: id, Side: order.Buy, Price: d("50050"), Size: d("0.04"),
		Fee: fee("0.4"), Liquidity: order.Maker, Exchange: t0.Add(time.Hour), Received: t0.Add(time.Hour)}
	if acts, err := e.OnExecution("binance", order.Event{Fill: &f}); err != nil || len(acts) != 0 {
		t.Fatalf("a partial fill: %+v, %v", acts, err)
	}
	acts, err := e.OnExecution("binance", order.Event{Update: &order.Update{ClientID: passive.ClientID, Instrument: id, Status: order.Expired,
		Filled: d("0.04"), Remaining: d("0.06"), Reason: "expired by the venue"}})
	if err != nil || len(acts) != 0 {
		t.Fatalf("the update sent %+v, %v at once", acts, err)
	}
	followUp(t, passive, nextEvent(t, e), "0.06")
}

func TestOnlyAPostOnlyOrderTheVenueEndedIsCrossed(t *testing.T) {
	for _, c := range []struct {
		name   string
		status order.Status
		filled string
		// market makes the first order aggressive instead of passive.
		market bool
		// cross is whether a follow-up order is expected.
		cross bool
	}{
		{"rejected post-only", order.Rejected, "0", false, true},
		{"expired post-only", order.Expired, "0", false, true},
		{"cancelled by the venue", order.Canceled, "0", false, false},
		{"expired but completely filled", order.Expired, "0.1", false, false},
		{"rejected market order", order.Rejected, "0", true, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec := perp(t)
			style := runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 3 * time.Hour}
			if c.market {
				style = runtime.ExecutionStyle{Kind: runtime.Aggressive}
			}
			e := engine(t, &scripted{spec: spec, plan: map[time.Time]string{t0.Add(time.Hour): "0.1"}, style: style}, nil)
			var first runtime.Action
			for _, ev := range bars(spec, 2) {
				actions, err := e.OnMarket(ev)
				if err != nil {
					t.Fatal(err)
				}
				for _, a := range actions {
					first = a
				}
			}
			if first.Kind != runtime.Submit {
				t.Fatal("no entry order")
			}
			filled := d(c.filled)
			acts, err := e.OnExecution("binance", order.Event{Update: &order.Update{ClientID: first.ClientID, Instrument: spec.ID, Status: c.status,
				Filled: filled, Remaining: d("0.1").Sub(filled)}})
			if err != nil {
				t.Fatal(err)
			}
			if len(acts) != 0 {
				t.Errorf("the venue's word sent %+v at once", acts)
			}
			next := nextEvent(t, e)
			if c.cross != (len(next) == 1 && next[0].Kind == runtime.Submit) || len(next) > 1 {
				t.Errorf("actions on the next event = %+v, follow-up expected: %v", next, c.cross)
			}
			if v, _ := e.Order(first.ClientID); v.Crossed != c.cross {
				t.Errorf("Crossed = %v, want %v", v.Crossed, c.cross)
			}
		})
	}
}

func TestACrossingIsCrossedOnlyOnce(t *testing.T) {
	e, passive := passiveEntry(t, nil)
	e.OnAck(order.Ack{ClientID: passive.ClientID, Status: order.Rejected})
	cross := followUp(t, passive, nextEvent(t, e), "0.1")
	// The follow-up is refused too (a balance the venue lacks, say): it is a
	// market order, so it is not sent again, and nothing is open.
	if acts := e.OnAck(order.Ack{ClientID: cross.ClientID, Status: order.Rejected, Reason: "insufficient balance"}); len(acts) != 0 {
		t.Fatalf("a refused follow-up sent %+v", acts)
	}
	if v, _ := e.Order(cross.ClientID); v.Status != order.Rejected || v.Crossed {
		t.Errorf("follow-up = %+v: refused and not crossed", v)
	}
	if len(e.Orders()) != 0 || len(e.Decisions()[0].Orders) != 2 {
		t.Errorf("open orders %+v, decision orders %v; want none open and two sent", e.Orders(), e.Decisions()[0].Orders)
	}
}

func TestTheGateJudgesTheFollowUp(t *testing.T) {
	sw := risk.NewSwitch()
	e, passive := passiveEntry(t, sw)
	// A hold rises while the passive order works: no new risk on the strategy.
	if _, err := sw.Engage(risk.StrategyScope("scripted"), risk.NoNewRisk, risk.Human("ops"), "test", t0); err != nil {
		t.Fatal(err)
	}
	e.OnAck(order.Ack{ClientID: passive.ClientID, Status: order.Rejected})
	if acts := nextEvent(t, e); len(acts) != 0 {
		t.Fatalf("the gate let %+v through under NoNewRisk", acts)
	}
	// The remainder was taken in hand and refused, on the record: a driver
	// watching refusals sees the leg fail there.
	dec := e.Decisions()[0]
	if len(dec.Refusals) != 1 || dec.Refusals[0].Instrument != passive.Instrument || dec.Refusals[0].Code == "" {
		t.Errorf("refusals = %+v, want the gate's refusal of the follow-up", dec.Refusals)
	}
	if v, _ := e.Order(passive.ClientID); !v.Crossed || len(e.Orders()) != 0 {
		t.Errorf("order %+v, open %+v", v, e.Orders())
	}
}

// TestBacktestCrossesAPostOnlyThatWouldTake: the simulator refuses a
// post-only order that would take (ReasonPostOnlyWouldCross) and the runtime
// crosses what is left, so a backtest does what the paper engine does on a
// venue that refuses it. The market falls through the bid between the
// decision and the next bar: the bid is above the next open, which a
// next-bar fill takes as marketable.
func TestBacktestCrossesAPostOnlyThatWouldTake(t *testing.T) {
	spec := perp(t)
	res, eng := fallingBacktest(t, runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 6 * time.Hour})
	if len(res.Decisions) != 1 || len(res.Decisions[0].Orders) != 2 {
		t.Fatalf("decisions = %+v, want one with the passive order and its follow-up", res.Decisions)
	}
	passive, follow := res.Decisions[0].Orders[0], res.Decisions[0].Orders[1]
	if v, _ := eng.Order(passive); v.Status != order.Rejected || !v.Crossed || !v.Request.PostOnly {
		t.Errorf("the passive order = %+v, want a refused post-only order whose remainder was crossed", v)
	}
	if v, _ := eng.Order(follow); v.Status != order.Filled || v.Request.Type != order.Market || v.Attempt != 1 {
		t.Errorf("the follow-up = %+v, want a filled market order, attempt 1", v)
	}
	if len(res.Fills) != 1 || res.Fills[0].Liquidity != order.Taker || !res.Fills[0].Size.Equal(d("0.1")) || res.Fills[0].ClientID != order.ClientID(follow) {
		t.Fatalf("fills = %+v, want the follow-up's one taker fill of 0.1", res.Fills)
	}
	if pos := eng.Book().Position(spec.ID); !pos.Equal(d("0.1")) || len(res.Breaks) != 0 {
		t.Errorf("position %s, breaks %v; want 0.1 and none", pos, res.Breaks)
	}
	// An aggressive entry in the same market, for scale: one order, one fill.
	res2, _ := fallingBacktest(t, runtime.ExecutionStyle{Kind: runtime.Aggressive})
	if len(res2.Decisions[0].Orders) != 1 || len(res2.Fills) != 1 {
		t.Errorf("aggressive: orders %v, fills %d", res2.Decisions[0].Orders, len(res2.Fills))
	}
}

// fallingBacktest decides once, at 02:00, to hold 0.1, over hourly bars that
// fall by 100 an hour with a mark every quarter hour, on next-bar fills.
func fallingBacktest(t *testing.T, style runtime.ExecutionStyle) (backtest.Result, *runtime.Engine) {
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
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: map[time.Time]string{t0.Add(2 * time.Hour): "0.1"}, style: style},
		Specs:    func(id instrument.ID, at time.Time) (instrument.Spec, error) { return rules.Spec(id, at) },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	must(err)

	var events []marketdata.Event
	for h := 0; h < 6; h++ {
		start := t0.Add(time.Duration(h) * time.Hour)
		open := decimal.FromInt(int64(50000 - 100*h))
		closePrice := open.Sub(d("50"))
		events = append(events, marketdata.Event{Kind: marketdata.KindBar, Venue: "binance", Bar: &marketdata.Bar{
			Instrument: spec.ID, Start: start, Interval: time.Hour, Open: open, High: open.Add(d("10")), Low: closePrice.Sub(d("10")), Close: closePrice,
			Volume: d("1000"), Trades: 100, Times: marketdata.Times{Exchange: start, Received: start.Add(time.Hour)}}})
		for q := 1; q <= 3; q++ {
			at := start.Add(time.Duration(q) * 15 * time.Minute)
			events = append(events, marketdata.Event{Kind: marketdata.KindMark, Venue: "binance", Mark: &marketdata.MarkPrice{Instrument: spec.ID,
				Price: open.Sub(decimal.FromInt(int64(10 * q))), Times: marketdata.Times{Exchange: at, Received: at}}})
		}
	}
	slices.SortFunc(events, marketdata.Compare)
	res, err := backtest.Run(engaging(t, events, nil, nil), backtest.Config{Venue: "binance", Exchange: x, Engine: e, Gate: g})
	must(err)
	return res, e
}

// fee is a USDT fee.
func fee(s string) money.Amount { return money.New("USDT", d(s)) }
