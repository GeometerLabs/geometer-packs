// From dedun/core/runtime/upgrades_test.go, 5 Dec 2026; changes: module path renamed.

package runtime_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
)

// rig is an engine over the test perpetual with limits the test shapes.
type rig struct {
	e    *runtime.Engine
	sw   *risk.Switch
	gate risk.Gate
	spec instrument.Spec
	s    *scripted
	n    int
}

func newRig(t *testing.T, plan map[time.Time]string, lim func(*risk.Limits)) *rig {
	t.Helper()
	spec := perp(t)
	l := risk.DefaultLimits()
	l.Order.MaxNotional = dp("100000")
	open := 10
	l.Order.MaxOpenOrders = &open
	l.Order.Rate = &risk.RateLimit{MaxOrders: 100, Window: risk.Duration(time.Minute)}
	l.Instrument.MaxPositionShare = dp("10")
	l.Strategy.MaxGrossExposure = dp("10")
	l.Account.MaxGrossLeverage = dp("10")
	l.Account.MaxNetLeverage = dp("10")
	l.Venue.MaxCapitalShare = dp("1")
	if lim != nil {
		lim(&l)
	}
	g, err := risk.NewGate("test-limits-1", "USDT", l)
	if err != nil {
		t.Fatal(err)
	}
	sw := risk.NewSwitch()
	s := &scripted{spec: spec, plan: plan}
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: s,
		Specs:    func(instrument.ID, time.Time) (instrument.Spec, error) { return spec, nil },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Switch: sw, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{e: e, sw: sw, gate: g, spec: spec, s: s}
	cf := account.CashFlow{ID: "opening:USDT", Kind: account.Transfer, Amount: money.New("USDT", d("10000")), Exchange: t0, Received: t0}
	r.execute(t, order.Event{CashFlow: &cf})
	return r
}

func (r *rig) execute(t *testing.T, ev order.Event) []runtime.Action {
	t.Helper()
	actions, err := r.e.OnExecution("binance", ev)
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

func (r *rig) market(t *testing.T, ev marketdata.Event) []runtime.Action {
	t.Helper()
	actions, err := r.e.OnMarket(ev)
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

// fill fills req completely at price.
func (r *rig) fill(t *testing.T, req order.Request, price decimal.Decimal, at time.Time) {
	t.Helper()
	r.n++
	r.e.OnAck(order.Ack{ClientID: req.ClientID, Status: order.Open, Received: at})
	f := order.Fill{ClientID: req.ClientID, TradeID: "T" + string(rune('a'+r.n)), Instrument: req.Instrument, Side: req.Side, Price: price, Size: req.Size,
		Fee: money.New("USDT", decimal.Zero), Liquidity: order.Taker, Exchange: at, Received: at}
	r.execute(t, order.Event{Fill: &f})
	u := order.Update{ClientID: req.ClientID, Instrument: req.Instrument, Status: order.Filled, Filled: req.Size, Exchange: at, Received: at}
	r.execute(t, order.Event{Update: &u})
}

// bar is an hourly bar closing at close, available at the end of hour h.
func bar(spec instrument.Spec, h int, closePrice string) marketdata.Event {
	start := t0.Add(time.Duration(h) * time.Hour)
	c := d(closePrice)
	return marketdata.Event{Kind: marketdata.KindBar, Venue: "binance", Bar: &marketdata.Bar{
		Instrument: spec.ID, Start: start, Interval: time.Hour, Open: c, High: c, Low: c, Close: c,
		Volume: d("1000"), Trades: 100, Times: marketdata.Times{Exchange: start, Received: start.Add(time.Hour)}}}
}

func emergency(l *risk.Limits) {
	l.Order.Emergency = &risk.EmergencyLimits{CollarBPS: d("300"), Rate: risk.RateLimit{MaxOrders: 5, Window: risk.Duration(time.Second)}}
}

// The runtime half of the M6 drill: market data stopped ten minutes ago
// (every new-risk order at the clock would be data_stale) and Flatten is
// engaged. The kill switch's order goes through the emergency lane: approved
// at the clock, flagged emergency, and priced to sweep the book down to the
// lane's 300 bps collar, far outside the ordinary 50 bps one.
func TestTheKillSwitchFlattensThroughTheEmergencyLane(t *testing.T) {
	r := newRig(t, map[time.Time]string{t0.Add(time.Hour): "0.1"}, emergency)
	buy := submits(r.market(t, bar(r.spec, 0, "50050")))
	if len(buy) != 1 {
		t.Fatalf("buy = %+v", buy)
	}
	r.fill(t, buy[0].Approved.Request(), d("50100"), t0.Add(time.Hour))
	r.market(t, bar(r.spec, 1, "50150"))
	last := t0.Add(2 * time.Hour)
	if _, err := r.sw.Engage(risk.StrategyScope("scripted"), risk.Flatten, risk.Human("ops"), "drill", last); err != nil {
		t.Fatal(err)
	}
	clock := last.Add(10 * time.Minute)
	got := submits(r.e.EvaluateAt(clock))
	if len(got) != 1 {
		t.Fatalf("EvaluateAt = %+v", got)
	}
	a := got[0].Approved
	req := a.Request()
	if !a.Emergency() || !a.Reducing() || !a.CheckedAt().Equal(clock) {
		t.Fatalf("approval: emergency %v reducing %v at %s", a.Emergency(), a.Reducing(), a.CheckedAt())
	}
	// 50150 × (1 − 0.03) = 48645.5: a marketable limit that takes the bids
	// down to there, IOC, reduce-only.
	if req.Type != order.Limit || !req.Price.Equal(d("48645.5")) || req.TimeInForce != order.ImmediateOrCancel || !req.ReduceOnly || !req.Size.Equal(d("0.1")) {
		t.Fatalf("request = %+v", req)
	}
	if edge := d("49899.25"); !req.Price.LessThan(edge) {
		t.Fatalf("price %s is inside the ordinary collar (edge %s)", req.Price, edge)
	}
	if err := r.gate.Verify(a, req, clock.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	r.fill(t, req, d("49500"), clock)
	if pos := r.e.Book().Position(r.spec.ID); !pos.IsZero() {
		t.Fatalf("position %s, want flat", pos)
	}
}

// A position whose instrument never had a mark (an opening fill from the
// statements, then silence) could not be flattened by the ordinary lane: the
// State lacks a mark and the book cannot be valued. The emergency lane sends
// a reduce-only market order.
func TestAnUnmarkedPositionIsFlattenedWithAMarketOrder(t *testing.T) {
	r := newRig(t, nil, emergency)
	at := t0.Add(time.Minute)
	f := order.Fill{ClientID: "opening-1", TradeID: "opening", Instrument: r.spec.ID, Side: order.Buy, Price: d("50000"), Size: d("0.1"),
		Fee: money.New("USDT", decimal.Zero), Liquidity: order.Taker, Exchange: at, Received: at}
	r.execute(t, order.Event{Fill: &f})
	if _, ok := r.e.Equity(); ok {
		t.Fatal("the book is valued without a mark")
	}
	if _, err := r.sw.Engage(risk.StrategyScope("scripted"), risk.Flatten, risk.Human("ops"), "drill", at); err != nil {
		t.Fatal(err)
	}
	got := submits(r.e.EvaluateAt(at.Add(time.Minute)))
	if len(got) != 1 {
		t.Fatalf("EvaluateAt = %+v", got)
	}
	req := got[0].Approved.Request()
	if req.Type != order.Market || !req.ReduceOnly || req.Side != order.Sell || !req.Size.Equal(d("0.1")) || !got[0].Approved.Emergency() {
		t.Fatalf("request = %+v", req)
	}
}

// The first drawdown tier halves what the strategy trades toward; the
// decision keeps what the strategy decided, so a warm-up after a restart
// decides exactly as the journal says.
func TestTheDrawdownTierShrinksTheOrdersNotTheDecision(t *testing.T) {
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1", t0.Add(3 * time.Hour): "0.4"}
	r := newRig(t, plan, func(l *risk.Limits) {
		l.Strategy.DrawdownScale = &risk.DrawdownScale{At: d("0.05"), Factor: d("0.5")}
		// The day's loss would stop everything first at the plan's values.
		l.Strategy.MaxDailyLoss, l.Account.MaxDailyLoss = d("0.5"), d("0.5")
	})
	buy := submits(r.market(t, bar(r.spec, 0, "50050")))
	r.fill(t, buy[0].Approved.Request(), d("50100"), t0.Add(time.Hour))
	r.market(t, bar(r.spec, 1, "45000")) // equity 9490: 5.1% under 10000
	more := submits(r.market(t, bar(r.spec, 2, "45000")))
	if len(more) != 1 || !more[0].Approved.Request().Size.Equal(d("0.1")) {
		t.Fatalf("orders = %+v, want one buy of 0.1 (toward 0.4 × 0.5); decisions %+v", more, r.e.Decisions())
	}
	last := r.e.Decisions()[len(r.e.Decisions())-1]
	if q := last.Targets.Positions[r.spec.ID]; !q.Equal(d("0.4")) {
		t.Errorf("decision target %s, want the strategy's own 0.4", q)
	}
}

// Two losing exits in a row in one instrument lock it until a human re-arms,
// and the count survives a restart in the baselines.
func TestLosingExitsLockTheInstrument(t *testing.T) {
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1", t0.Add(2 * time.Hour): "0", t0.Add(3 * time.Hour): "0.1", t0.Add(4 * time.Hour): "0", t0.Add(5 * time.Hour): "0.1"}
	r := newRig(t, plan, func(l *risk.Limits) { l.Strategy.InstrumentLock = &risk.InstrumentLock{Losses: 2} })
	trade := func(h int, price string) {
		t.Helper()
		got := submits(r.market(t, bar(r.spec, h, price)))
		if len(got) != 1 {
			t.Fatalf("hour %d: orders %+v", h, got)
		}
		r.fill(t, got[0].Approved.Request(), d(price), t0.Add(time.Duration(h+1)*time.Hour))
	}
	trade(0, "50000")
	trade(1, "49900") // a loss
	if m := r.sw.EffectiveFor("binance", "scripted", string(r.spec.ID)); m != risk.Armed {
		t.Fatalf("one loss locked: %s", m)
	}
	trade(2, "50000")
	trade(3, "49900") // a second loss
	if m := r.sw.EffectiveFor("binance", "scripted", string(r.spec.ID)); m != risk.NoNewRisk {
		t.Fatalf("two losses: %s", m)
	}
	if got := submits(r.market(t, bar(r.spec, 4, "50000"))); len(got) != 0 {
		t.Fatalf("a locked instrument traded: %+v", got)
	}
	last := r.e.Decisions()[len(r.e.Decisions())-1]
	if len(last.Refusals) != 1 || last.Refusals[0].Code != risk.CodeKillNoNewRisk {
		t.Errorf("refusals = %+v", last.Refusals)
	}
	b := r.e.Baselines()
	if b.InstrumentLosses[r.spec.ID] != 2 {
		t.Fatalf("baselines = %+v", b)
	}
	fresh := newRig(t, nil, nil)
	if err := fresh.e.RestoreBaselines(b); err != nil {
		t.Fatal(err)
	}
	if got := fresh.e.Baselines().InstrumentLosses[r.spec.ID]; got != 2 {
		t.Errorf("restored %d", got)
	}
	bad := b
	bad.InstrumentLosses = map[instrument.ID]int{r.spec.ID: -1}
	if err := newRig(t, nil, nil).e.RestoreBaselines(bad); !errors.Is(err, runtime.ErrConfig) {
		t.Errorf("a negative streak restored: %v", err)
	}
}

// A replan's cancel waits on the cancel rate: the order stays, nothing new
// is sent on the instrument, and the decision says why.
func TestTheCancelRateHoldsAReplanCancel(t *testing.T) {
	plan := map[time.Time]string{t0.Add(time.Hour): "0.1", t0.Add(2 * time.Hour): "0.2", t0.Add(3 * time.Hour): "0.3"}
	r := newRig(t, plan, func(l *risk.Limits) {
		l.Order.CancelRate = &risk.RateLimit{MaxOrders: 1, Window: risk.Duration(2 * time.Hour)}
	})
	r.s.style = runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 10 * time.Hour}
	first := submits(r.market(t, bar(r.spec, 0, "50000")))
	if len(first) != 1 {
		t.Fatalf("first = %+v", first)
	}
	r.e.OnAck(order.Ack{ClientID: first[0].ClientID, Status: order.Open, Received: t0.Add(time.Hour)})
	acts := r.market(t, bar(r.spec, 1, "50000"))
	if len(acts) != 1 || acts[0].Kind != runtime.Cancel {
		t.Fatalf("second decision = %+v, want the cancel", acts)
	}
	// The cancel is confirmed and the replan sends the next order.
	follow := r.e.OnAck(order.Ack{ClientID: first[0].ClientID, Status: order.Canceled, Received: t0.Add(2 * time.Hour)})
	second := submits(follow)
	if len(second) != 1 {
		t.Fatalf("replan = %+v", follow)
	}
	r.e.OnAck(order.Ack{ClientID: second[0].ClientID, Status: order.Open, Received: t0.Add(2 * time.Hour)})
	// Within two hours a second cancel is over the rate.
	if acts := r.market(t, bar(r.spec, 2, "50000")); len(acts) != 0 {
		t.Fatalf("third decision = %+v, want nothing", acts)
	}
	last := r.e.Decisions()[len(r.e.Decisions())-1]
	if len(last.Refusals) != 1 || last.Refusals[0].Code != risk.CodeCancelRate {
		t.Errorf("refusals = %+v", last.Refusals)
	}
}
