// From dedun/core/runtime/live_test.go, 5 Dec 2026; changes: module path renamed.

package runtime_test

import (
	"errors"
	"slices"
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

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func dp(s string) *decimal.Decimal { v := d(s); return &v }

var t0 = time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)

func perp(t *testing.T) instrument.Spec {
	t.Helper()
	s := instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "usdm",
		Kind: instrument.Perpetual, ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT",
		QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: d("0.1")},
		QuantityStep: d("0.001"), MinQuantity: d("0.001"), MinNotional: dp("100")}}
	s.ID = s.CanonicalID()
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	return s
}

// scripted decides at fixed times and records the allocation it saw.
type scripted struct {
	spec  instrument.Spec
	plan  map[time.Time]string
	style runtime.ExecutionStyle
	seen  []decimal.Decimal
}

func (s *scripted) Name() string { return "scripted" }
func (s *scripted) Universe() runtime.Universe {
	return runtime.Universe{Instruments: []instrument.ID{s.spec.ID}}
}
func (s *scripted) OnMarket(marketdata.Event) error { return nil }
func (s *scripted) Due(t time.Time) bool            { _, ok := s.plan[t]; return ok }
func (s *scripted) Decide(v runtime.View) (runtime.Targets, error) {
	s.seen = append(s.seen, v.Allocation().Value)
	return runtime.Targets{At: v.Now(), Positions: map[instrument.ID]decimal.Decimal{s.spec.ID: d(s.plan[v.Now()])}, Execution: s.style, Reason: "scripted"}, nil
}

// hourly bars opening at 50000 + 100h.
func bars(spec instrument.Spec, n int) []marketdata.Event {
	var out []marketdata.Event
	for h := 0; h < n; h++ {
		start := t0.Add(time.Duration(h) * time.Hour)
		open := decimal.FromInt(int64(50000 + 100*h))
		closePrice := open.Add(d("50"))
		out = append(out, marketdata.Event{Kind: marketdata.KindBar, Venue: "binance", Bar: &marketdata.Bar{
			Instrument: spec.ID, Start: start, Interval: time.Hour, Open: open, High: closePrice.Add(d("10")), Low: open.Sub(d("10")), Close: closePrice,
			Volume: d("1000"), Trades: 100, Times: marketdata.Times{Exchange: start, Received: start.Add(time.Hour)}}})
	}
	return out
}

func gate(t *testing.T) risk.Gate {
	t.Helper()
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
	g, err := risk.NewGate("test-limits-1", "USDT", l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func engine(t *testing.T, s *scripted, sw *risk.Switch) *runtime.Engine {
	t.Helper()
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: s,
		Specs: func(id instrument.ID, _ time.Time) (instrument.Spec, error) {
			if id != s.spec.ID {
				return instrument.Spec{}, errors.New("unknown instrument")
			}
			return s.spec, nil
		},
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     gate(t), Switch: sw, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	// Fund the account as a driver would from the venue's statement.
	cf := account.CashFlow{ID: "opening:USDT", Kind: account.Transfer, Amount: money.New("USDT", d("10000")), Exchange: t0, Received: t0}
	if _, err := e.OnExecution("binance", order.Event{CashFlow: &cf}); err != nil {
		t.Fatal(err)
	}
	return e
}

func TestWarmUpDecidesLikeAReplayWithoutTrading(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{t0.Add(2 * time.Hour): "0.1", t0.Add(4 * time.Hour): "0", t0.Add(6 * time.Hour): "0.2"}
	events := bars(spec, 8)

	replay := engine(t, &scripted{spec: spec, plan: plan}, nil)
	for _, ev := range events {
		if _, err := replay.OnMarket(ev); err != nil {
			t.Fatal(err)
		}
	}

	warm := engine(t, &scripted{spec: spec, plan: plan}, nil)
	var got []runtime.Decision
	for _, ev := range events {
		dec, err := warm.WarmUp(ev)
		if err != nil {
			t.Fatal(err)
		}
		if dec != nil {
			got = append(got, *dec)
		}
	}
	want := replay.Decisions()
	if len(got) != len(want) {
		t.Fatalf("warm-up decided %d times, replay %d", len(got), len(want))
	}
	for i := range got {
		if got[i].ID != want[i].ID || !got[i].At.Equal(want[i].At) || !got[i].Targets.Positions[spec.ID].Equal(want[i].Targets.Positions[spec.ID]) {
			t.Errorf("decision %d: warm-up %+v, replay %+v", i, got[i], want[i])
		}
		if len(got[i].Orders) != 0 {
			t.Errorf("a warm-up decision planned orders: %v", got[i].Orders)
		}
	}
	if len(warm.Decisions()) != 0 || len(warm.Orders()) != 0 || !warm.Book().Position(spec.ID).IsZero() {
		t.Error("warm-up must not record decisions, send orders or change the book")
	}
	if warm.Seq() != uint64(len(want)) {
		t.Errorf("seq = %d, want %d", warm.Seq(), len(want))
	}
}

func TestWarmUpThenLiveContinuesTheSequence(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{t0.Add(2 * time.Hour): "0.1", t0.Add(5 * time.Hour): "0", t0.Add(7 * time.Hour): "0.2"}
	events := bars(spec, 8)

	replay := engine(t, &scripted{spec: spec, plan: plan}, nil)
	for _, ev := range events {
		if _, err := replay.OnMarket(ev); err != nil {
			t.Fatal(err)
		}
	}
	resumed := engine(t, &scripted{spec: spec, plan: plan}, nil)
	for _, ev := range events[:3] { // the 02:00 decision is a warm-up one
		if _, err := resumed.WarmUp(ev); err != nil {
			t.Fatal(err)
		}
	}
	for _, ev := range events[3:] {
		if _, err := resumed.OnMarket(ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := resumed.WarmUp(events[0]); !errors.Is(err, runtime.ErrLive) {
		t.Errorf("WarmUp after OnMarket = %v, want ErrLive", err)
	}
	live, all := resumed.Decisions(), replay.Decisions()
	if len(live) != 2 || len(all) != 3 {
		t.Fatalf("decisions: resumed %d, replay %d", len(live), len(all))
	}
	for i := range live {
		if live[i].ID != all[i+1].ID {
			t.Errorf("live decision %d has ID %s, the replay's is %s", i, live[i].ID, all[i+1].ID)
		}
	}
	if len(live[0].Orders) != 0 {
		// The book is flat and the 05:00 target is flat: nothing to send.
		t.Errorf("orders = %v", live[0].Orders)
	}
}

func TestEvaluateAppliesTheKillSwitchWithoutAnEvent(t *testing.T) {
	spec := perp(t)
	sw := risk.NewSwitch()
	e := engine(t, &scripted{spec: spec, plan: map[time.Time]string{t0.Add(time.Hour): "0.1"}, style: runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 3 * time.Hour}}, sw)
	events := bars(spec, 2)
	var submitted []runtime.Action
	for _, ev := range events {
		actions, err := e.OnMarket(ev)
		if err != nil {
			t.Fatal(err)
		}
		submitted = append(submitted, actions...)
	}
	if len(submitted) != 1 || submitted[0].Kind != runtime.Submit {
		t.Fatalf("actions = %+v", submitted)
	}
	if got := e.Evaluate(); len(got) != 0 {
		t.Fatalf("an armed switch asked for %+v", got)
	}
	if _, err := sw.Engage(risk.StrategyScope("scripted"), risk.Halted, risk.Human("ops"), "test", t0); err != nil {
		t.Fatal(err)
	}
	got := e.Evaluate()
	if len(got) != 1 || got[0].Kind != runtime.Cancel || got[0].ClientID != submitted[0].ClientID {
		t.Fatalf("Evaluate under Halted = %+v, want a cancel of %s", got, submitted[0].ClientID)
	}
	if again := e.Evaluate(); len(again) != 0 {
		t.Errorf("a cancel is sent once, got %+v", again)
	}
}

func TestOrdersViewFollowsTheLifecycle(t *testing.T) {
	spec := perp(t)
	e := engine(t, &scripted{spec: spec, plan: map[time.Time]string{t0.Add(time.Hour): "0.1"}, style: runtime.ExecutionStyle{Kind: runtime.PassiveFirst, MaxWait: 3 * time.Hour}}, nil)
	var sub runtime.Action
	for _, ev := range bars(spec, 2) {
		actions, err := e.OnMarket(ev)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range actions {
			sub = a
		}
	}
	views := e.Orders()
	if len(views) != 1 || views[0].Request.ClientID != sub.ClientID || views[0].Status != order.Open || views[0].DecisionID != e.Decisions()[0].ID {
		t.Fatalf("orders = %+v", views)
	}
	if views[0].ApprovalID != sub.Approved.DecisionID() || views[0].Deadline.IsZero() {
		t.Errorf("view = %+v", views[0])
	}
	// The venue refuses the passive order (a post-only order that would have
	// taken): it is not open, and its remainder is sent aggressively on the
	// instrument's next market event instead (see postonly_test.go). Refusing
	// that one too leaves nothing open.
	if acts := e.OnAck(order.Ack{ClientID: sub.ClientID, Status: order.Rejected, Reason: "test"}); len(acts) != 0 || len(e.Orders()) != 0 {
		t.Fatalf("a refused passive order sent %+v at once, orders %+v; its follow-up waits for the next event", acts, e.Orders())
	}
	follow, err := e.OnMarket(bars(spec, 3)[2])
	if err != nil {
		t.Fatal(err)
	}
	if len(follow) != 1 || follow[0].Kind != runtime.Submit || follow[0].Approved.Request().Type != order.Market {
		t.Fatalf("a refused passive order's follow-up = %+v, want one market order", follow)
	}
	if views := e.Orders(); len(views) != 1 || views[0].Request.ClientID != follow[0].ClientID {
		t.Errorf("a rejected order is not open, its follow-up is: %+v", views)
	}
	e.OnAck(order.Ack{ClientID: follow[0].ClientID, Status: order.Rejected, Reason: "test"})
	if len(e.Orders()) != 0 {
		t.Errorf("a rejected order is not open: %+v", e.Orders())
	}
	v, ok := e.Order(sub.ClientID)
	if !ok || v.Status != order.Rejected || !v.Crossed {
		t.Errorf("Order = %+v, %v", v, ok)
	}
	if f, ok := e.Order(follow[0].ClientID); !ok || f.Status != order.Rejected || f.Crossed || f.Attempt != 1 {
		t.Errorf("the follow-up = %+v, %v: refused, not crossed again, attempt 1", f, ok)
	}
	if _, ok := e.Order("nope"); ok {
		t.Error("an unknown order was found")
	}
}

func TestSetAllocationReachesTheStrategy(t *testing.T) {
	spec := perp(t)
	s := &scripted{spec: spec, plan: map[time.Time]string{t0.Add(time.Hour): "0", t0.Add(2 * time.Hour): "0"}}
	e := engine(t, s, nil)
	events := bars(spec, 2)
	if _, err := e.OnMarket(events[0]); err != nil {
		t.Fatal(err)
	}
	if err := e.SetAllocation(decimal.Zero); err == nil {
		t.Error("a zero allocation was accepted")
	}
	if err := e.SetAllocation(d("2500")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.OnMarket(events[1]); err != nil {
		t.Fatal(err)
	}
	if len(s.seen) != 2 || !s.seen[0].Equal(d("10000")) || !s.seen[1].Equal(d("2500")) || !e.Allocation().Equal(d("2500")) {
		t.Errorf("allocations seen = %v", s.seen)
	}
}

func TestBaselinesSurviveARestart(t *testing.T) {
	spec := perp(t)
	plan := map[time.Time]string{}
	first := engine(t, &scripted{spec: spec, plan: plan}, nil)
	for _, ev := range bars(spec, 3) {
		if _, err := first.OnMarket(ev); err != nil {
			t.Fatal(err)
		}
	}
	saved := first.Baselines()
	if !saved.Day.Equal(t0) || !saved.DayStartEquity.Equal(d("10000")) || !saved.HighWater.Equal(d("10000")) {
		t.Fatalf("baselines = %+v", saved)
	}
	// A day that started richer, as if the account lost 500 before the
	// restart.
	saved.DayStartEquity, saved.HighWater, saved.LosingStreak = d("10500"), d("11000"), 2

	second := engine(t, &scripted{spec: spec, plan: plan}, nil)
	if err := second.RestoreBaselines(runtime.Baselines{LosingStreak: -1}); err == nil {
		t.Error("a negative streak was accepted")
	}
	if err := second.RestoreBaselines(saved); err != nil {
		t.Fatal(err)
	}
	for _, ev := range bars(spec, 4)[3:] {
		if _, err := second.OnMarket(ev); err != nil {
			t.Fatal(err)
		}
	}
	got := second.Baselines()
	if !got.Day.Equal(t0) || !got.DayStartEquity.Equal(d("10500")) || !got.HighWater.Equal(d("11000")) || got.LosingStreak != 2 {
		t.Errorf("after restart = %+v", got)
	}
	if err := second.RestoreBaselines(saved); !errors.Is(err, runtime.ErrLive) {
		t.Errorf("RestoreBaselines when live = %v", err)
	}
	if !slices.Equal([]bool{second.Live()}, []bool{true}) {
		t.Error("the engine should be live")
	}
}
