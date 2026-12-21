// From dedun/core/runtime/evaluateat_test.go, 5 Dec 2026; changes: module path renamed.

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

// stalled is an engine long 0.1 BTC whose market data stopped at 02:00:
// the 01:00 decision bought 0.1 at 50100, and the 01:00 bar (closing 50150
// at 02:00) is the last event it saw. Flatten is engaged on the strategy.
type stalled struct {
	e    *runtime.Engine
	gate risk.Gate
	spec instrument.Spec
	last time.Time
	n    int
}

func newStalled(t *testing.T, rate *risk.RateLimit) *stalled {
	t.Helper()
	spec := perp(t)
	l := risk.DefaultLimits()
	l.Order.MaxNotional = dp("100000")
	open := 10
	l.Order.MaxOpenOrders = &open
	l.Order.Rate = rate
	l.Instrument.MaxPositionShare = dp("10")
	l.Strategy.MaxGrossExposure = dp("10")
	l.Account.MaxGrossLeverage = dp("10")
	l.Account.MaxNetLeverage = dp("10")
	l.Venue.MaxCapitalShare = dp("1")
	g, err := risk.NewGate("test-limits-1", "USDT", l)
	if err != nil {
		t.Fatal(err)
	}
	sw := risk.NewSwitch()
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: &scripted{spec: spec, plan: map[time.Time]string{t0.Add(time.Hour): "0.1"}},
		Specs:    func(instrument.ID, time.Time) (instrument.Spec, error) { return spec, nil },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		Gate:     g, Switch: sw, Reporting: "USDT", Allocation: d("10000"), DefaultMarginRate: d("0.1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	s := &stalled{e: e, gate: g, spec: spec}
	cf := account.CashFlow{ID: "opening:USDT", Kind: account.Transfer, Amount: money.New("USDT", d("10000")), Exchange: t0, Received: t0}
	s.execute(t, order.Event{CashFlow: &cf})
	b := bars(spec, 2)
	buy := s.market(t, b[0])
	if len(buy) != 1 || buy[0].Kind != runtime.Submit {
		t.Fatalf("01:00 actions = %+v", buy)
	}
	s.fill(t, buy[0].Approved.Request(), d("0.1"), d("50100"), t0.Add(2*time.Hour))
	s.market(t, b[1])
	s.last = t0.Add(2 * time.Hour)
	if _, err := sw.Engage(risk.StrategyScope("scripted"), risk.Flatten, risk.Human("ops"), "test", s.last); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *stalled) market(t *testing.T, ev marketdata.Event) []runtime.Action {
	t.Helper()
	actions, err := s.e.OnMarket(ev)
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

func (s *stalled) execute(t *testing.T, ev order.Event) []runtime.Action {
	t.Helper()
	actions, err := s.e.OnExecution("binance", ev)
	if err != nil {
		t.Fatal(err)
	}
	return actions
}

// fill reports a fill of size at price, and the order's state after it.
func (s *stalled) fill(t *testing.T, req order.Request, size, price decimal.Decimal, at time.Time) {
	t.Helper()
	s.n++
	s.e.OnAck(order.Ack{ClientID: req.ClientID, Status: order.Open, Received: at})
	f := order.Fill{ClientID: req.ClientID, TradeID: "T" + string(rune('0'+s.n)), Instrument: req.Instrument, Side: req.Side, Price: price, Size: size,
		Fee: money.New("USDT", decimal.Zero), Liquidity: order.Taker, Exchange: at, Received: at}
	s.execute(t, order.Event{Fill: &f})
	status := order.Filled
	if size.LessThan(req.Size) {
		status = order.Expired
	}
	u := order.Update{ClientID: req.ClientID, Instrument: req.Instrument, Status: status, Filled: size, Remaining: req.Size.Sub(size), Exchange: at, Received: at}
	s.execute(t, order.Event{Update: &u})
}

// submits returns the placements among actions.
func submits(actions []runtime.Action) []runtime.Action {
	var out []runtime.Action
	for _, a := range actions {
		if a.Kind == runtime.Submit {
			out = append(out, a)
		}
	}
	return out
}

// TestFlattenAfterTheMarketDataStops: with market time stuck at the last
// event, a Flatten approved at market time cannot pass the wall-clock check
// the live driver makes before sending. EvaluateAt approves the flattening
// orders at the driver's clock instead, as reducing, reduce-only orders that
// pass the collar and the rate limit, and replaces one that ended unfilled.
func TestFlattenAfterTheMarketDataStops(t *testing.T) {
	s := newStalled(t, &risk.RateLimit{MaxOrders: 100, Window: risk.Duration(time.Minute)})
	clock := s.last.Add(10 * time.Minute)

	// At market time the approval is ten minutes stale by the clock.
	old := submits(s.e.Evaluate())
	if len(old) != 1 {
		t.Fatalf("Evaluate = %+v, want one flattening order", old)
	}
	if err := s.gate.Verify(old[0].Approved, old[0].Approved.Request(), clock); !errors.Is(err, risk.ErrApprovalExpired) {
		t.Fatalf("a market-time approval verified at the clock: %v", err)
	}
	// The driver does not send it and tells the runtime.
	s.e.OnAck(order.Ack{ClientID: old[0].ClientID, Status: order.Rejected, Reason: "engine: approval expired", Received: clock})

	got := submits(s.e.EvaluateAt(clock))
	if len(got) != 1 {
		t.Fatalf("EvaluateAt = %+v, want one flattening order", got)
	}
	a := got[0].Approved
	req := a.Request()
	if !a.CheckedAt().Equal(clock) || !a.Reducing() || !req.ReduceOnly || req.Side != order.Sell || !req.Size.Equal(d("0.1")) {
		t.Fatalf("approval = %+v", a)
	}
	if req.ClientID == old[0].ClientID {
		t.Error("the replacement reused the refused order's client ID")
	}
	if err := s.gate.Verify(a, req, clock.Add(time.Second)); err != nil {
		t.Fatalf("the clock's approval does not verify: %v", err)
	}
	// The price stays inside the 50 bp collar around the last mark, 50150.
	if lo := d("49899.25"); req.Type != order.Limit || req.Price.LessThan(lo) {
		t.Errorf("price %s %s, want a limit at or above %s", req.Type, req.Price, lo)
	}

	// While it is open nothing else is placed, and nothing cancels it.
	if again := s.e.EvaluateAt(clock.Add(time.Minute)); len(again) != 0 {
		t.Fatalf("a second evaluation asked for %+v", again)
	}
	// It fills 0.04 and expires: the next evaluation sends the rest, no more.
	s.fill(t, req, d("0.04"), req.Price, clock.Add(time.Minute))
	rest := submits(s.e.EvaluateAt(clock.Add(2 * time.Minute)))
	if len(rest) != 1 || !rest[0].Approved.Request().Size.Equal(d("0.06")) || rest[0].ClientID == req.ClientID {
		t.Fatalf("after a partial fill = %+v, want one new order for 0.06", rest)
	}
	s.fill(t, rest[0].Approved.Request(), d("0.06"), req.Price, clock.Add(2*time.Minute))
	if pos := s.e.Book().Position(s.spec.ID); !pos.IsZero() {
		t.Fatalf("position %s, want flat", pos)
	}
	if more := s.e.EvaluateAt(clock.Add(3 * time.Minute)); len(more) != 0 {
		t.Errorf("a flat book asked for %+v", more)
	}
}

// TestFlattenAtTheClockKeepsTheRateLimit: orders approved at the clock count
// against the order rate like any other, and the window runs on the clock.
func TestFlattenAtTheClockKeepsTheRateLimit(t *testing.T) {
	s := newStalled(t, &risk.RateLimit{MaxOrders: 1, Window: risk.Duration(time.Minute)})
	clock := s.last.Add(10 * time.Minute)
	first := submits(s.e.EvaluateAt(clock))
	if len(first) != 1 {
		t.Fatalf("EvaluateAt = %+v", first)
	}
	s.e.OnAck(order.Ack{ClientID: first[0].ClientID, Status: order.Expired, Received: clock})
	if refused := s.e.EvaluateAt(clock.Add(30 * time.Second)); len(refused) != 0 {
		t.Fatalf("a second order inside the rate window was approved: %+v", refused)
	}
	if next := submits(s.e.EvaluateAt(clock.Add(61 * time.Second))); len(next) != 1 {
		t.Fatalf("after the window = %+v, want one order", next)
	}
}

// TestEvaluateAtNeverRunsBehindTheMarket: a clock behind market time changes
// nothing: approvals stay at market time, as Evaluate's.
func TestEvaluateAtNeverRunsBehindTheMarket(t *testing.T) {
	s := newStalled(t, &risk.RateLimit{MaxOrders: 100, Window: risk.Duration(time.Minute)})
	got := submits(s.e.EvaluateAt(s.last.Add(-time.Hour)))
	if len(got) != 1 || !got[0].Approved.CheckedAt().Equal(s.last) {
		t.Fatalf("EvaluateAt behind the market = %+v", got)
	}
}
