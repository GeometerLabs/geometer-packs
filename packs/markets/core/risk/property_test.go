// From dedun/core/risk/property_test.go, 5 Dec 2026; changes: module path renamed; removed LiquidationDistance generation.

package risk_test

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// randomCase draws an order and a state from a seeded generator, spanning
// healthy and badly broken desks.
func randomCase(r *rand.Rand) (order.Request, risk.State) {
	pick := func(vals ...string) decimal.Decimal { return d(vals[r.IntN(len(vals))]) }
	s := state()
	s.Kill = risk.Modes()[r.IntN(len(risk.Modes()))]
	s.Strategy.Position = pick("0", "0", "1", "-1", "0.3", "-0.3", "5")
	s.Account.Position = s.Strategy.Position.Add(pick("0", "0", "2", "-2"))
	s.Orders.RestingReduceQty = pick("0", "0", "0.2", "1")
	s.Orders.Open = r.IntN(8)
	for i, n := 0, r.IntN(8); i < n; i++ {
		s.Orders.Recent = append(s.Orders.Recent, now.Add(-time.Duration(r.IntN(2000))*time.Millisecond))
	}
	s.Volume24h = pick("0", "10", "100", "1000", "100000")
	s.Health.LastMarketData = now.Add(-time.Duration(r.IntN(8000)) * time.Millisecond)
	s.Health.ClockSkew = time.Duration(r.IntN(600)-300) * time.Millisecond
	s.Health.Connection = []risk.ConnStatus{risk.ConnConnected, risk.ConnConnected, risk.ConnDisconnected}[r.IntN(3)]
	s.Health.Reconciliation = []risk.ReconStatus{risk.ReconClean, risk.ReconClean, risk.ReconBroken}[r.IntN(3)]
	s.Health.Regime = []risk.Regime{risk.RegimeNormal, risk.RegimeElevated, risk.RegimeCrisis}[r.IntN(3)]
	s.Strategy.DailyPnL = pick("0", "-1000", "-2000", "-3000", "500")
	s.Strategy.Equity = pick("100000", "95000", "90000", "85000")
	s.Strategy.LosingStreak = r.IntN(5)
	s.Strategy.LastLossAt = now.Add(-time.Duration(r.IntN(5)) * time.Hour)
	s.Strategy.GrossExposure = pick("0", "100000", "190000", "250000")
	s.Account.DailyPnL = pick("0", "-10000", "-15000", "-20000")
	s.Account.MarginUsed = pick("0", "100000", "175000", "200000")
	s.Account.GrossExposure = pick("0", "1000000", "1500000")
	s.Account.NetExposure = pick("0", "-900000", "900000", "1100000")
	s.Venue.Equity = pick("0", "500000", "1000000", "1500000")
	req := limitOrder([]order.Side{order.Buy, order.Sell}[r.IntN(2)],
		pick("0.001", "0.1", "0.5", "1", "3", "10").String(),
		pick("70000", "70350", "71000", "69000", "70001.5").String())
	if r.IntN(4) == 0 {
		req.ReduceOnly = true
	}
	if r.IntN(5) == 0 {
		req = marketOrder(req.Side, req.Size.String())
	}
	return req, s
}

func TestRandomCasesAgreeAcrossCheckAndCheckAll(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 11))
	g := gate(t, limits())
	approved, refused, reducing := 0, 0, 0

	// What can refuse an order that only reduces the position.
	reducingCodes := []risk.Code{
		risk.CodeStateInvalid, risk.CodeRequestInvalid, risk.CodeKillHalted, risk.CodeReduceOnlyViolation,
		risk.CodeOrderNotionalCap, risk.CodePriceCollar, risk.CodeOrderRate, risk.CodeLimitNotConfigured,
	}

	for i := 0; i < 20000; i++ {
		req, s := randomCase(r)
		a, ref := g.Check(req, s)
		all := g.CheckAll(req, s)

		// Check and CheckAll agree, always.
		if (ref == nil) != (len(all) == 0) {
			t.Fatalf("case %d: Check %v, CheckAll %v", i, ref, codes(all))
		}
		if ref != nil {
			refused++
			if a.Valid() {
				t.Fatalf("case %d: a refusal came with an approval", i)
			}
			if all[0].Code != ref.Code {
				t.Fatalf("case %d: Check %s, CheckAll starts %s", i, ref.Code, all[0].Code)
			}
			continue
		}
		approved++
		if err := g.Verify(a, a.Request(), s.Now); err != nil {
			t.Fatalf("case %d: Verify: %v", i, err)
		}

		// An approval under any kill mode is an approval when armed.
		armed := s
		armed.Kill = risk.Armed
		if _, r2 := g.Check(req, armed); r2 != nil {
			t.Fatalf("case %d: approved under %s but refused when armed: %v", i, s.Kill, r2)
		}
		// Nothing but a reducing order is approved under a stricter mode.
		if s.Kill != risk.Armed && !a.Reducing() {
			t.Fatalf("case %d: an order that opens risk was approved under %s", i, s.Kill)
		}
		if a.Reducing() {
			reducing++
		}
	}

	// Reducing orders are refused only by the checks that apply to them.
	for i := 0; i < 20000; i++ {
		req, s := randomCase(r)
		s.Kill = risk.Armed
		s.Strategy.Position = d("1")
		s.Account.Position = d("1")
		s.Orders.RestingReduceQty = decimal.Zero
		req.Side = order.Sell
		if req.Type == order.Limit {
			req.ReduceOnly = r.IntN(2) == 0
		}
		if req.Size.GreaterThan(d("1")) {
			continue
		}
		for _, ref := range g.CheckAll(req, s) {
			if !slices.Contains(reducingCodes, ref.Code) {
				t.Fatalf("case %d: a reducing order was refused with %s", i, ref.Code)
			}
		}
	}
	if approved < 500 || refused < 500 || reducing < 100 {
		t.Errorf("the generator is lopsided: %d approved, %d refused, %d reducing", approved, refused, reducing)
	}
}
