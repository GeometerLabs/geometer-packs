// From dedun/core/risk/order_test.go, 5 Dec 2026; changes: module path renamed; removed liquidation distance check from order tests.

package risk_test

import (
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// everythingWrong is an opening order that breaks every check that applies to
// a perpetual, in a desk where everything is wrong at once.
func everythingWrong() (order.Request, risk.State) {
	req := buy("10", "71000")
	req.ReduceOnly = true // the strategy is flat, so this is untrue

	s := state()
	s.Kill = risk.NoNewRisk
	s.Health.Connection = risk.ConnDisconnected
	s.Health.Reconciliation = risk.ReconBroken
	s.Health.LastMarketData = now.Add(-time.Minute)
	s.Health.ClockSkew = time.Second
	s.Health.Regime = risk.RegimeCrisis
	s.Volume24h = d("100")
	s.Orders.Open = 5
	s.Orders.Recent = []time.Time{now, now, now, now, now}
	s.Strategy.DailyPnL = d("-3000")
	s.Strategy.Equity = d("80000")
	s.Strategy.LosingStreak, s.Strategy.LastLossAt = 3, now
	s.Strategy.GrossExposure = d("190000")
	s.Account.DailyPnL = d("-20000")
	s.Account.MarginUsed = d("170000")
	s.Account.GrossExposure = d("1400000")
	s.Account.NetExposure = d("900000")
	s.Venue.Equity = d("1500000")
	return req, s
}

// The documented check order, as the codes a state that breaks every check
// produces. The package documentation lists the same order.
func documentedOrder() []risk.Code {
	return []risk.Code{
		risk.CodeKillNoNewRisk,
		risk.CodeReduceOnlyViolation,
		risk.CodeDisconnected,
		risk.CodeReconciliationBreak,
		risk.CodeDataStale,
		risk.CodeClockSkew,
		risk.CodeRegimeCrisis,
		risk.CodeOrderNotionalCap,
		risk.CodePriceCollar,
		risk.CodeOrderRate,
		risk.CodeOpenOrders,
		risk.CodePositionSize,
		risk.CodeLiquidityShare,
		risk.CodeStrategyDailyLoss,
		risk.CodeStrategyDrawdown,
		risk.CodeStrategyLosingStreak,
		risk.CodeStrategyGrossExposure,
		risk.CodeAccountDailyLoss,
		risk.CodeAccountMarginUse,
		risk.CodeAccountGrossLeverage,
		risk.CodeAccountNetLeverage,
		risk.CodeVenueCapital,
	}
}

func TestCheckAllReturnsEveryRefusalInTheDocumentedOrder(t *testing.T) {
	req, s := everythingWrong()
	g := gate(t, limits())
	all := g.CheckAll(req, s)
	if got, want := codes(all), documentedOrder(); !slices.Equal(got, want) {
		t.Fatalf("CheckAll order\n got %v\nwant %v", got, want)
	}
	// Check returns the first of them.
	_, r := g.Check(req, s)
	if r == nil || r.Code != all[0].Code {
		t.Fatalf("Check = %+v, want %s", r, all[0].Code)
	}
	golden(t, "check_order", all)
}

func TestEachCheckIsTheFirstRefusalOnceTheOnesBeforeItAreFixed(t *testing.T) {
	// Fixing the failures one by one from the front shows each in turn is the
	// first refusal, and that each can fire on its own.
	req, s := everythingWrong()
	l := limits()
	fixes := []func(){
		func() { s.Kill = risk.Armed },
		func() { req.ReduceOnly = false },
		func() { s.Health.Connection = risk.ConnConnected },
		func() { s.Health.Reconciliation = risk.ReconClean },
		func() { s.Health.LastMarketData = now },
		func() { s.Health.ClockSkew = 0 },
		func() { s.Health.Regime = risk.RegimeNormal },
		func() { l.Order.MaxNotional = dp("10000000") },
		func() { req.Price = d("70000") },
		func() { s.Orders.Recent = nil },
		func() { s.Orders.Open = 0 },
		func() { l.Instrument.MaxPositionShare = dp("100") },
		func() { s.Volume24h = d("100000") },
		func() { s.Strategy.DailyPnL = d("0") },
		func() { s.Strategy.Equity = d("100000") },
		func() { s.Strategy.LosingStreak = 0 },
		func() { l.Strategy.MaxGrossExposure = dp("100") },
		func() { s.Account.DailyPnL = d("0") },
		func() { s.Account.MarginUsed = d("0") },
		func() { l.Account.MaxGrossLeverage = dp("100") },
		func() { l.Account.MaxNetLeverage = dp("100") },
		func() { s.Venue.Equity = d("500000") },
	}
	want := documentedOrder()
	if len(fixes) != len(want) {
		t.Fatalf("%d fixes for %d checks", len(fixes), len(want))
	}
	for i, fix := range fixes {
		g := gate(t, l)
		_, r := g.Check(req, s)
		if r == nil || r.Code != want[i] {
			t.Fatalf("step %d: first refusal %+v, want %s", i, r, want[i])
		}
		fix()
	}
	wantApproved(t, gate(t, l), req, s)
}

func TestStateAndRequestFailuresAreTheWholeAnswer(t *testing.T) {
	req, s := everythingWrong()
	s.Mark = d("0")
	s.Strategy.Allocation = d("0")
	g := gate(t, limits())
	all := g.CheckAll(req, s)
	for _, r := range all {
		if r.Code != risk.CodeStateInvalid {
			t.Errorf("an invalid state also produced %s", r.Code)
		}
	}
	if len(all) < 2 {
		t.Errorf("want every invalid field reported, got %v", codes(all))
	}
	// Check reports the first of them.
	if _, r := g.Check(req, s); r == nil || r.Code != risk.CodeStateInvalid || r.Limit != all[0].Limit {
		t.Errorf("Check = %+v, want the first state_invalid", r)
	}

	// A valid state with an invalid request.
	req, s = everythingWrong()
	req.Size = d("0.0005")
	if got := codes(g.CheckAll(req, s)); !slices.Equal(got, []risk.Code{risk.CodeRequestInvalid}) {
		t.Errorf("an invalid request: %v", got)
	}
}

func TestOptionChecksComeBetweenTheInstrumentAndStrategyLayers(t *testing.T) {
	spec := option("72500", instrument.Call)
	req := order.Request{
		ClientID: "c1", Instrument: spec.ID, Side: order.Sell, Type: order.Limit,
		Size: d("5"), Price: d("2000"), TimeInForce: order.GoodTillCancel,
	}
	s := state()
	s.Spec = spec
	s.Mark = d("2000")     // the option's own price
	s.Volume24h = d("100") // 1% is 1 BTC
	s.Strategy.DailyPnL = d("-3000")
	// A structure that is not defined, with a loss far over budget.
	s.Structure = &risk.OptionStructure{After: risk.RiskOf{Defined: false, MaxLoss: d("90000")}}
	l := limits()
	l.Order.MaxNotional = dp("1000000")
	l.Instrument.MaxPositionShare = dp("100")
	l.Strategy.MaxGrossExposure = dp("100")
	l.Account.MaxGrossLeverage = dp("100")
	l.Account.MaxNetLeverage = dp("100")

	got := codes(gate(t, l).CheckAll(req, s))
	want := []risk.Code{
		risk.CodeLiquidityShare,
		risk.CodeOptionUndefinedRisk,
		risk.CodeOptionMaxLoss,
		risk.CodeStrategyDailyLoss,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
