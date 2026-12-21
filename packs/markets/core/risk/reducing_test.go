// From dedun/core/risk/reducing_test.go, 5 Dec 2026; changes: module path renamed; removed liquidation distance check from reducing test.

package risk_test

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// A strategy long 1 BTC. Selling part of it only reduces its position.

func holding() risk.State { return long(state(), "1") }

func TestReducingOrdersPassWhereNewRiskIsStopped(t *testing.T) {
	stop := func(s *risk.State) {
		s.Health.Reconciliation = risk.ReconBroken
		s.Health.LastMarketData = now.Add(-time.Minute) // stale
		s.Health.ClockSkew = time.Second
		s.Health.Regime = risk.RegimeCrisis
		s.Orders.Open = 99
		s.Strategy.DailyPnL = d("-50000")
		s.Strategy.Equity = d("50000")
		s.Strategy.LosingStreak, s.Strategy.LastLossAt = 9, now
		s.Account.DailyPnL = d("-100000")
		s.Account.MarginUsed = d("400000")
		s.Account.GrossExposure = d("9000000")
		s.Account.NetExposure = d("9000000")
		s.Venue.Equity = d("2000000")
	}
	g := gate(t, limits())

	s := holding()
	stop(&s)
	// A buy is new risk and is refused for the first reason in the order.
	wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeReconciliationBreak)
	all := codes(g.CheckAll(buy("0.1", "70000"), s))
	for _, want := range []risk.Code{
		risk.CodeReconciliationBreak, risk.CodeDataStale, risk.CodeClockSkew, risk.CodeRegimeCrisis,
		risk.CodeOpenOrders, risk.CodeStrategyDailyLoss, risk.CodeStrategyDrawdown, risk.CodeStrategyLosingStreak,
		risk.CodeAccountDailyLoss, risk.CodeAccountMarginUse,
		risk.CodeAccountGrossLeverage, risk.CodeAccountNetLeverage, risk.CodeVenueCapital,
	} {
		if !contains(all, want) {
			t.Errorf("CheckAll for a buy lacks %s: %v", want, all)
		}
	}

	// A sale that only reduces the position passes every one of them.
	a := wantApproved(t, g, sell("0.5", "70000"), s)
	if !a.Reducing() {
		t.Error("the approval does not say the order was reducing")
	}
	wantApproved(t, g, sell("0.7", "70000"), s)
	wantApproved(t, g, marketOrder(order.Sell, "0.7"), s)
}

func contains(cs []risk.Code, c risk.Code) bool {
	for _, x := range cs {
		if x == c {
			return true
		}
	}
	return false
}

func TestReducingOrdersUnderEachKillMode(t *testing.T) {
	g := gate(t, limits())
	cases := []struct {
		mode      risk.Mode
		buyCode   risk.Code // "" means the buy is approved
		sellCode  risk.Code // for a reducing sale
		newRisk   risk.Code // same as buyCode, kept apart to read clearly
		reduceTxt string
	}{
		{risk.Armed, "", "", "", "approved"},
		{risk.NoNewRisk, risk.CodeKillNoNewRisk, "", risk.CodeKillNoNewRisk, "approved"},
		{risk.CancelAll, risk.CodeKillCancelAll, "", risk.CodeKillCancelAll, "approved"},
		{risk.Flatten, risk.CodeKillFlatten, "", risk.CodeKillFlatten, "approved"},
		{risk.Halted, risk.CodeKillHalted, risk.CodeKillHalted, risk.CodeKillHalted, "refused"},
	}
	for _, c := range cases {
		t.Run(string(c.mode), func(t *testing.T) {
			s := holding()
			s.Kill = c.mode
			if c.buyCode == "" {
				wantApproved(t, g, buy("0.1", "70000"), s)
			} else {
				r := wantRefused(t, g, buy("0.1", "70000"), s, c.buyCode)
				if r.Layer != risk.LayerKill || r.Detail != string(c.mode) {
					t.Errorf("refusal = %+v", r)
				}
			}
			if c.sellCode == "" {
				wantApproved(t, g, sell("0.4", "70000"), s)
				wantApproved(t, g, marketOrder(order.Sell, "0.7"), s)
			} else {
				wantRefused(t, g, sell("0.4", "70000"), s, c.sellCode)
				wantRefused(t, g, marketOrder(order.Sell, "0.7"), s, c.sellCode)
			}
		})
	}
}

func TestOrdersThatDoNotOnlyReduceAreNewRisk(t *testing.T) {
	g := gate(t, limits())
	s := holding()
	s.Kill = risk.NoNewRisk

	// Flipping through zero opens a short.
	wantRefused(t, g, sell("1.5", "70000"), s, risk.CodeKillNoNewRisk)
	// Adding to the position is new risk.
	wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeKillNoNewRisk)
	// A flat strategy has nothing to reduce.
	flat := state()
	flat.Kill = risk.NoNewRisk
	wantRefused(t, g, sell("0.1", "70000"), flat, risk.CodeKillNoNewRisk)
	// A short is reduced by buying.
	short := long(state(), "-1")
	short.Kill = risk.NoNewRisk
	wantApproved(t, g, buy("0.3", "70000"), short)
	wantRefused(t, g, sell("0.3", "70000"), short, risk.CodeKillNoNewRisk)
}

func TestRestingReducingOrdersClaimThePositionTheyReduce(t *testing.T) {
	// Without this two "reducing" sales of 0.8 BTC against a 1 BTC position
	// would each pass, and together flip it to a 0.6 BTC short in NoNewRisk.
	g := gate(t, limits())
	s := holding()
	s.Kill = risk.NoNewRisk
	s.Orders.RestingReduceQty = d("0.8")
	wantApproved(t, g, sell("0.2", "70000"), s)
	wantRefused(t, g, sell("0.201", "70000"), s, risk.CodeKillNoNewRisk)
	s.Orders.RestingReduceQty = d("1")
	wantRefused(t, g, sell("0.001", "70000"), s, risk.CodeKillNoNewRisk)
}

func TestReduceOnlyFlagMustBeTrue(t *testing.T) {
	g := gate(t, limits())
	reduceOnly := func(r order.Request) order.Request { r.ReduceOnly = true; return r }

	// It is honoured when the order reduces, in every mode but Halted.
	for _, m := range []risk.Mode{risk.Armed, risk.NoNewRisk, risk.CancelAll, risk.Flatten} {
		s := holding()
		s.Kill = m
		wantApproved(t, g, reduceOnly(sell("0.5", "70000")), s)
	}

	for name, c := range map[string]struct {
		req order.Request
		s   risk.State
	}{
		"flat":               {reduceOnly(sell("0.5", "70000")), state()},
		"same side":          {reduceOnly(buy("0.5", "70000")), holding()},
		"larger than held":   {reduceOnly(sell("1.5", "70000")), holding()},
		"claimed by resting": {reduceOnly(sell("0.5", "70000")), func() risk.State { s := holding(); s.Orders.RestingReduceQty = d("0.8"); return s }()},
	} {
		t.Run(name, func(t *testing.T) {
			r := wantRefused(t, g, c.req, c.s, risk.CodeReduceOnlyViolation)
			if r.Layer != risk.LayerOrder || r.Detail == "" {
				t.Errorf("refusal = %+v", r)
			}
		})
	}
}

func TestOrderLayerSanityAppliesToReducingOrders(t *testing.T) {
	g := gate(t, limits())
	s := holding()

	// Collar: a sale far below the mark is refused even though it reduces.
	wantRefused(t, g, sell("0.5", "69649.9"), s, risk.CodePriceCollar)
	wantApproved(t, g, sell("0.5", "69650"), s)

	// Notional cap.
	l := limits()
	l.Order.MaxNotional = dp("34999.99")
	wantRefused(t, gate(t, l), sell("0.5", "70000"), s, risk.CodeOrderNotionalCap)

	// Rate.
	s.Orders.Recent = []time.Time{now, now, now, now, now}
	wantRefused(t, g, sell("0.5", "70000"), s, risk.CodeOrderRate)

	// The open-order count does not stop an exit.
	s = holding()
	s.Orders.Open = 99
	wantApproved(t, g, sell("0.5", "70000"), s)
}

func TestUnsetOrderLimitsDoNotBlockAnExit(t *testing.T) {
	l := limits()
	l.Order.MaxNotional, l.Order.Rate, l.Order.MaxOpenOrders = nil, nil, nil
	g := gate(t, l)
	s := holding()
	wantApproved(t, g, sell("0.5", "70000"), s)
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeLimitNotConfigured)
}

func TestHaltedRefusesEvenReduceOnlyOrders(t *testing.T) {
	g := gate(t, limits())
	s := holding()
	s.Kill = risk.Halted
	req := sell("0.5", "70000")
	req.ReduceOnly = true
	wantRefused(t, g, req, s, risk.CodeKillHalted)
}

func TestRiskReducingFlagIsOnTheApproval(t *testing.T) {
	g := gate(t, limits())
	if wantApproved(t, g, buy("0.5", "70000"), state()).Reducing() {
		t.Error("an opening order is not reducing")
	}
}

func TestAnOrderThatGrowsTheAccountsPositionIsNotReducing(t *testing.T) {
	// The strategy is long 1, but other strategies leave the account short 2.
	// Selling 0.5 flattens the strategy and makes the account less flat, and the
	// account checks are skipped for reducing orders, so it must not pass as one.
	g := gate(t, limits())
	s := state()
	s.Strategy.Position = d("1")
	s.Account.Position = d("-2")
	s.Kill = risk.NoNewRisk
	wantRefused(t, g, sell("0.5", "70000"), s, risk.CodeKillNoNewRisk)

	// Flagged reduce-only the order is also a violation, which the kill switch
	// shadows in NoNewRisk and which is the first refusal when armed.
	flagged := sell("0.5", "70000")
	flagged.ReduceOnly = true
	wantRefused(t, g, flagged, s, risk.CodeKillNoNewRisk)
	if all := codes(g.CheckAll(flagged, s)); !contains(all, risk.CodeReduceOnlyViolation) {
		t.Errorf("CheckAll = %v", all)
	}
	armed := s
	armed.Kill = risk.Armed
	r := wantRefused(t, g, flagged, armed, risk.CodeReduceOnlyViolation)
	if r.Detail == "" || r.Layer != risk.LayerOrder {
		t.Errorf("refusal = %+v", r)
	}

	// When the account is long as well, the same sale reduces both.
	s.Account.Position = d("3")
	wantApproved(t, g, sell("0.5", "70000"), s)
	wantApproved(t, g, flagged, s)
	// A buy reduces an account that is short, even for a strategy that is long:
	// but it adds to the strategy, so it is not reducing.
	s.Account.Position = d("-2")
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeKillNoNewRisk)

	// When it is armed the account checks see the order and judge it as new risk.
	s.Kill = risk.Armed
	s.Account.MarginUsed = d("200000")
	wantRefused(t, g, sell("0.5", "70000"), s, risk.CodeAccountMarginUse)
}
