// From dedun/core/risk/emergency_test.go, 5 Dec 2026; changes: module path renamed.

package risk_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// emergencyLimits are the test limits with the emergency lane configured: a
// 300 bps collar and a budget of 3 orders a second of its own.
func emergencyLimits() risk.Limits {
	l := limits()
	l.Order.MaxNotional = dp("1000000")
	l.Order.Emergency = &risk.EmergencyLimits{CollarBPS: d("300"), Rate: risk.RateLimit{MaxOrders: 3, Window: risk.Duration(time.Second)}}
	return l
}

// exitSale is a reduce-only immediate-or-cancel limit sale of the test perp.
func exitSale(size, price string) order.Request {
	r := sell(size, price)
	r.TimeInForce, r.ReduceOnly = order.ImmediateOrCancel, true
	return r
}

func wantEmergency(t *testing.T, g risk.Gate, req order.Request, s risk.State) risk.Approved {
	t.Helper()
	a, r := g.CheckEmergency(req, s)
	if r != nil {
		t.Fatalf("the emergency lane refused: %s: %s", r.Code, r.Message)
	}
	if !a.Valid() || !a.Emergency() || !a.Reducing() {
		t.Fatalf("approval = valid %v, emergency %v, reducing %v", a.Valid(), a.Emergency(), a.Reducing())
	}
	if err := g.Verify(a, req, s.Now); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	return a
}

func wantEmergencyRefused(t *testing.T, g risk.Gate, req order.Request, s risk.State, code risk.Code) *risk.Refusal {
	t.Helper()
	a, r := g.CheckEmergency(req, s)
	if r == nil || a.Valid() {
		t.Fatalf("approved, want %s", code)
	}
	if r.Code != code {
		t.Fatalf("refused with %s (%s), want %s", r.Code, r.Message, code)
	}
	return r
}

// The drill of the plan's M6 exit test: the market fell 1% in a minute in
// which the feed went stale and the venue connection dropped. The kill switch
// is in Flatten. The ordinary lane cannot sell at the bid, which is outside
// the 50 bps collar around the last mark it saw; the emergency lane can, and
// stale data does not stop it either.
func TestEmergencyLaneExitsThroughAStaleDataBlockAndACollarBreach(t *testing.T) {
	g := gate(t, emergencyLimits())
	s := long(state(), "1")
	s.Kill = risk.Flatten
	s.Health.LastMarketData = now.Add(-time.Minute)
	s.Health.Connection = risk.ConnDisconnected
	exit := exitSale("1", "69300") // 100 bps under the 70000 mark

	// New risk is stopped by the stale data (and the kill switch).
	all := codes(g.CheckAll(buy("0.1", "70000"), s))
	if !contains(all, risk.CodeDataStale) {
		t.Fatalf("a buy in this state should meet the stale-data block: %v", all)
	}
	// The ordinary lane refuses the exit on the collar.
	if r := wantRefused(t, g, exit, s, risk.CodePriceCollar); r.Limit != "order.price_collar_bps" {
		t.Errorf("ordinary refusal = %+v", r)
	}
	// The emergency lane takes it.
	a := wantEmergency(t, g, exit, s)
	data, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"emergency":true`) || !strings.Contains(string(data), `"reducing":true`) {
		t.Errorf("the audit record does not say the order was an emergency exit: %s", data)
	}
	// An ordinary approval does not carry the flag in its record.
	plain := wantApproved(t, g, exitSale("1", "70000"), s)
	if plain.Emergency() {
		t.Error("an ordinary approval is flagged emergency")
	}
	if data, _ := json.Marshal(plain); strings.Contains(string(data), "emergency") {
		t.Errorf("an ordinary record mentions the emergency lane: %s", data)
	}
	// The lane's collar still binds: 301 bps under the mark is refused.
	if r := wantEmergencyRefused(t, g, exitSale("1", "67893"), s, risk.CodePriceCollar); r.Limit != "order.emergency.collar_bps" {
		t.Errorf("emergency collar refusal = %+v", r)
	}
	wantEmergency(t, g, exitSale("1", "67900"), s) // exactly 300 bps
}

// The preconditions that refuse a whole State in the ordinary lane do not
// block an exit: a missing mark and an unpriced book (equity zero).
func TestEmergencyLaneExitsWithoutAMarkOrAPricedBook(t *testing.T) {
	g := gate(t, emergencyLimits())
	s := long(state(), "1")
	s.Kill = risk.Flatten
	s.Strategy.Equity, s.Strategy.HighWater, s.Strategy.Allocation = decimal.Zero, decimal.Zero, decimal.Zero
	s.Account.Equity, s.Account.DayStartEquity = decimal.Zero, decimal.Zero
	wantRefused(t, g, exitSale("1", "70000"), s, risk.CodeStateInvalid)
	wantEmergency(t, g, exitSale("1", "70000"), s)

	s.Mark, s.QuoteRate = decimal.Zero, decimal.Zero
	market := marketOrder(order.Sell, "1")
	market.ReduceOnly = true
	wantRefused(t, g, market, s, risk.CodeStateInvalid)
	wantEmergency(t, g, market, s)
	// A limit order needs a mark to be collared against.
	if r := wantEmergencyRefused(t, g, exitSale("1", "70000"), s, risk.CodePriceCollar); r.Detail != "no mark" {
		t.Errorf("refusal = %+v", r)
	}
	// What the lane cannot do without is still checked.
	bad := s
	bad.Kill = ""
	wantEmergencyRefused(t, g, market, bad, risk.CodeStateInvalid)
	bad = s
	bad.Now = time.Time{}
	wantEmergencyRefused(t, g, market, bad, risk.CodeStateInvalid)
	tiny := market
	tiny.Size = d("0.0005")
	wantEmergencyRefused(t, g, tiny, s, risk.CodeRequestInvalid)
}

func TestOnlyAnOrderThatProvablyShrinksAPositionMayUseTheLane(t *testing.T) {
	g := gate(t, emergencyLimits())
	held := long(state(), "1")
	cases := []struct {
		name string
		req  order.Request
		s    risk.State
	}{
		{"not flagged reduce-only", sell("1", "70000"), held},
		{"on the side of the position", func() order.Request { r := buy("0.5", "70000"); r.ReduceOnly = true; return r }(), held},
		{"larger than the position", exitSale("1.5", "70000"), held},
		{"flat", exitSale("0.5", "70000"), state()},
		{"already claimed by resting reducing orders", exitSale("0.5", "70000"), func() risk.State {
			s := held
			s.Orders.RestingReduceQty = d("0.6")
			return s
		}()},
		{"the account is flat while the strategy is long", exitSale("0.5", "70000"), func() risk.State {
			s := held
			s.Account.Position = decimal.Zero
			return s
		}()},
		{"larger than the account's smaller position", exitSale("0.8", "70000"), func() risk.State {
			s := held
			s.Account.Position = d("0.5")
			return s
		}()},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wantEmergencyRefused(t, g, c.req, c.s, risk.CodeEmergencyIneligible)
		})
	}
	wantEmergency(t, g, exitSale("0.4", "70000"), func() risk.State {
		s := held
		s.Orders.RestingReduceQty = d("0.6")
		return s
	}())
}

func TestASpotHoldingLeavesTheLaneOnlyBySelling(t *testing.T) {
	spot := withID(instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{
		Venue: "binance", Segment: "spot", Kind: instrument.Spot, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.01")}, QuantityStep: d("0.00001"), MinQuantity: d("0.00001"),
	}})
	g := gate(t, emergencyLimits())
	s := long(state(), "1")
	s.Spec = spot
	s.Account.MarginRate = decimal.Zero
	sale := order.Request{ClientID: "c1", Instrument: spot.ID, Side: order.Sell, Type: order.Market, Size: d("1"), TimeInForce: order.ImmediateOrCancel}
	wantEmergency(t, g, sale, s) // no reduce-only flag: a spot venue refuses it, and refuses a sale past the balance
	short := long(s, "-1")
	cover := sale
	cover.Side = order.Buy
	wantEmergencyRefused(t, g, cover, short, risk.CodeEmergencyIneligible)
}

func TestHaltedStillRefusesTheEmergencyLane(t *testing.T) {
	g := gate(t, emergencyLimits())
	s := long(state(), "1")
	for _, m := range risk.Modes() {
		s.Kill = m
		if m == risk.Halted {
			wantEmergencyRefused(t, g, exitSale("1", "70000"), s, risk.CodeKillHalted)
			continue
		}
		wantEmergency(t, g, exitSale("1", "70000"), s)
	}
}

func TestTheLaneHasItsOwnRateBudget(t *testing.T) {
	g := gate(t, emergencyLimits())
	s := long(state(), "1")
	// The ordinary budget is spent; the lane's is not.
	s.Orders.Recent = []time.Time{now, now, now, now, now}
	wantRefused(t, g, exitSale("1", "70000"), s, risk.CodeOrderRate)
	wantEmergency(t, g, exitSale("1", "70000"), s)
	// The lane's own budget binds: 3 a second.
	s.Orders.EmergencyRecent = []time.Time{now.Add(-999 * time.Millisecond), now, now}
	if r := wantEmergencyRefused(t, g, exitSale("1", "70000"), s, risk.CodeOrderRate); r.Limit != "order.emergency.rate" {
		t.Errorf("refusal = %+v", r)
	}
	s.Orders.EmergencyRecent[0] = now.Add(-time.Second) // out of the window
	wantEmergency(t, g, exitSale("1", "70000"), s)
}

func TestWithoutItsOwnLimitsTheLaneUsesTheOrdinaryOnes(t *testing.T) {
	l := limits()
	l.Order.MaxNotional = dp("1000000")
	g := gate(t, l)
	s := long(state(), "1")
	s.Health.LastMarketData = now.Add(-time.Hour)
	wantEmergency(t, g, exitSale("1", "69650"), s) // exactly 50 bps
	if r := wantEmergencyRefused(t, g, exitSale("1", "69649.9"), s, risk.CodePriceCollar); r.Limit != "order.price_collar_bps" {
		t.Errorf("refusal = %+v", r)
	}
	s.Orders.Recent = []time.Time{now, now, now, now, now}
	if r := wantEmergencyRefused(t, g, exitSale("1", "70000"), s, risk.CodeOrderRate); r.Limit != "order.rate" {
		t.Errorf("refusal = %+v", r)
	}
	// And the plan prices at the touch, as it always has.
	if p := g.PlanParams("seed"); p.Sweep || !p.CollarBPS.Equal(d("50")) {
		t.Errorf("plan params = %+v", p)
	}
}

func TestTheLaneKeepsTheNotionalCapWhenItCanValueTheOrder(t *testing.T) {
	l := emergencyLimits()
	l.Order.MaxNotional = dp("35000")
	g := gate(t, l)
	s := long(state(), "1")
	wantEmergency(t, g, exitSale("0.5", "70000"), s)
	wantEmergencyRefused(t, g, exitSale("0.6", "70000"), s, risk.CodeOrderNotionalCap)
	// With no mark a market order cannot be valued; its size is bounded by
	// the position it closes.
	s.Mark = decimal.Zero
	m := marketOrder(order.Sell, "1")
	m.ReduceOnly = true
	wantEmergency(t, g, m, s)
}

func TestTheEmergencyPlanSweepsInsideTheWiderCollar(t *testing.T) {
	g := gate(t, emergencyLimits())
	p := g.PlanParams("seed")
	if !p.Sweep || !p.CollarBPS.Equal(d("300")) {
		t.Fatalf("plan params = %+v", p)
	}
	h := risk.Holding{Strategy: "funding", Spec: perp(), Size: d("1"), Mark: d("70000"), Bid: d("69990"), Ask: d("70010"), QuoteRate: d("1")}
	acts := risk.Plan(risk.Flatten, []risk.Holding{h}, nil, p)
	if len(acts) != 1 || acts[0].Request == nil {
		t.Fatalf("plan = %+v", acts)
	}
	req := *acts[0].Request
	if req.Type != order.Limit || !req.Price.Equal(d("67900")) || req.TimeInForce != order.ImmediateOrCancel || !req.ReduceOnly || req.Side != order.Sell {
		t.Fatalf("sweep order = %+v", req)
	}
	s := long(state(), "1")
	s.Kill = risk.Flatten
	wantRefused(t, g, req, s, risk.CodePriceCollar)
	wantEmergency(t, g, req, s)

	// A short buys up to the high edge.
	h.Size = d("-1")
	req = *risk.Plan(risk.Flatten, []risk.Holding{h}, nil, p)[0].Request
	if req.Side != order.Buy || !req.Price.Equal(d("72100")) {
		t.Fatalf("sweep buy = %+v", req)
	}
	// Without a mark the sweep is a market order, touch or not.
	h.Mark = decimal.Zero
	req = *risk.Plan(risk.Flatten, []risk.Holding{h}, nil, p)[0].Request
	if req.Type != order.Market || !req.Price.IsZero() {
		t.Fatalf("no mark: %+v", req)
	}
}

func TestEmergencyLimitsAreValidated(t *testing.T) {
	for name, set := range map[string]func(*risk.Limits){
		"collar under the ordinary one": func(l *risk.Limits) { l.Order.Emergency.CollarBPS = d("49") },
		"collar of 100%":                func(l *risk.Limits) { l.Order.Emergency.CollarBPS = d("10000") },
		"no orders":                     func(l *risk.Limits) { l.Order.Emergency.Rate.MaxOrders = 0 },
		"no window":                     func(l *risk.Limits) { l.Order.Emergency.Rate.Window = 0 },
	} {
		l := emergencyLimits()
		set(&l)
		if err := l.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	l := emergencyLimits()
	l.Order.Emergency.CollarBPS = d("50") // as wide as the ordinary collar is allowed
	if err := l.Validate(); err != nil {
		t.Error(err)
	}
}
