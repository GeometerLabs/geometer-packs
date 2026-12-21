// From dedun/core/risk/codes_test.go, 5 Dec 2026; changes: module path renamed; removed peg, liquidation-distance, margin-mode, and collateral refusal scenarios; added Geometer Markets retail and Fair-derived refusal scenarios.

package risk_test

import (
	"encoding/json"
	"regexp"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/optrisk"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// codeScenario is an order, a state and limits that produce one code. via
// asks another entry point than CheckAll (the emergency lane, the cancel
// check); nil means CheckAll.
type codeScenario struct {
	code risk.Code
	req  order.Request
	set  func(*risk.State)
	lim  func(*risk.Limits)
	via  func(risk.Gate, order.Request, risk.State) []risk.Refusal
}

// viaEmergency runs the emergency lane.
func viaEmergency(g risk.Gate, req order.Request, s risk.State) []risk.Refusal {
	if _, r := g.CheckEmergency(req, s); r != nil {
		return []risk.Refusal{*r}
	}
	return nil
}

// viaCancel asks whether one more cancel may go, the state's recent order
// times standing for recent cancels.
func viaCancel(g risk.Gate, _ order.Request, s risk.State) []risk.Refusal {
	if r := g.CheckCancel(s.Now, s.Orders.Recent); r != nil {
		return []risk.Refusal{*r}
	}
	return nil
}

// depthLimits are the plan's bands with shares and a floor for the tests:
// an order may take a tenth of the near band, a position a quarter of the far
// band, and the far band must hold a ten-thousandth of the 24h volume.
func depthLimits(l *risk.Limits) {
	l.Instrument.Depth = &risk.DepthLimits{
		NearBPS: d("10"), FarBPS: d("50"), MaxOrderShare: d("0.1"), MaxPositionShare: d("0.25"),
		MinDepthToVolume: d("0.0001"), MaxAge: risk.Duration(5 * time.Second),
	}
}

// deepBook is a book with 10 a side within 10 bps and 40 within 50 bps.
func deepBook() *risk.BookDepth {
	return &risk.BookDepth{At: now.Add(-time.Second), Mid: d("70000"), NearBPS: d("10"), FarBPS: d("50"),
		BidNear: d("10"), AskNear: d("10"), BidFar: d("40"), AskFar: d("40")}
}

func codeScenarios() []codeScenario {
	call := option("72500", instrument.Call)
	shortCall := option("75000", instrument.Call)
	asOption := func(spec instrument.Spec, mark string) func(*risk.State) {
		return func(s *risk.State) {
			s.Spec, s.Mark = spec, d(mark)
			s.Account.MarginRate = decimal.Zero
		}
	}
	return []codeScenario{
		{risk.CodeStateInvalid, buy("0.5", "70000"), func(s *risk.State) { s.Mark = decimal.Zero }, nil, nil},
		{risk.CodeRequestInvalid, buy("0.0005", "70000"), nil, nil, nil},
		{risk.CodeKillHalted, buy("0.5", "70000"), func(s *risk.State) { s.Kill = risk.Halted }, nil, nil},
		{risk.CodeKillFlatten, buy("0.5", "70000"), func(s *risk.State) { s.Kill = risk.Flatten }, nil, nil},
		{risk.CodeKillCancelAll, buy("0.5", "70000"), func(s *risk.State) { s.Kill = risk.CancelAll }, nil, nil},
		{risk.CodeKillNoNewRisk, buy("0.5", "70000"), func(s *risk.State) { s.Kill = risk.NoNewRisk }, nil, nil},
		{risk.CodeReduceOnlyViolation, func() order.Request { r := buy("0.5", "70000"); r.ReduceOnly = true; return r }(), nil, nil, nil},
		{risk.CodeDisconnected, buy("0.5", "70000"), func(s *risk.State) { s.Health.Connection = risk.ConnDisconnected }, nil, nil},
		{risk.CodeReconciliationBreak, buy("0.5", "70000"), func(s *risk.State) { s.Health.Reconciliation = risk.ReconBroken }, nil, nil},
		{risk.CodeDataStale, buy("0.5", "70000"), func(s *risk.State) { s.Health.LastMarketData = now.Add(-6 * time.Second) }, nil, nil},
		{risk.CodeClockSkew, buy("0.5", "70000"), func(s *risk.State) { s.Health.ClockSkew = 300 * time.Millisecond }, nil, nil},
		{risk.CodeRegimeCrisis, buy("0.5", "70000"), func(s *risk.State) { s.Health.Regime = risk.RegimeCrisis }, nil, nil},
		{risk.CodeOrderNotionalCap, buy("0.5", "70000"), nil, func(l *risk.Limits) { l.Order.MaxNotional = dp("30000") }, nil},
		{risk.CodePriceCollar, buy("0.5", "71000"), nil, nil, nil},
		{risk.CodeOrderRate, buy("0.5", "70000"), func(s *risk.State) { s.Orders.Recent = []time.Time{now, now, now, now, now} }, nil, nil},
		{risk.CodeOpenOrders, buy("0.5", "70000"), func(s *risk.State) { s.Orders.Open = 5 }, nil, nil},
		{risk.CodePositionSize, buy("0.5", "70000"), nil, func(l *risk.Limits) { l.Instrument.MaxPositionShare = dp("0.1") }, nil},
		{risk.CodeLiquidityShare, buy("0.5", "70000"), func(s *risk.State) { s.Volume24h = d("10") }, nil, nil},
		{risk.CodeOptionUndefinedRisk, optionOrder(shortCall, order.Sell, "0.5", "900"), asOption(shortCall, "900"), optionBudget, nil},
		{risk.CodeOptionMaxLoss, optionOrder(call, order.Buy, "0.5", "2000"), asOption(call, "2000"), func(l *risk.Limits) { l.Strategy.OptionMaxLoss = dp("0.001") }, nil},
		{risk.CodeStrategyDailyLoss, buy("0.5", "70000"), func(s *risk.State) { s.Strategy.DailyPnL = d("-5000") }, nil, nil},
		{risk.CodeStrategyDrawdown, buy("0.5", "70000"), func(s *risk.State) { s.Strategy.Equity = d("80000") }, nil, nil},
		{risk.CodeStrategyLosingStreak, buy("0.5", "70000"), func(s *risk.State) { s.Strategy.LosingStreak, s.Strategy.LastLossAt = 3, now }, nil, nil},
		{risk.CodeStrategyGrossExposure, buy("0.5", "70000"), func(s *risk.State) { s.Strategy.GrossExposure = d("190000") }, nil, nil},
		{risk.CodeAccountDailyLoss, buy("0.5", "70000"), func(s *risk.State) { s.Account.DailyPnL = d("-20000") }, nil, nil},
		{risk.CodeAccountMarginUse, buy("0.5", "70000"), func(s *risk.State) { s.Account.MarginUsed = d("180000") }, nil, nil},
		{risk.CodeAccountGrossLeverage, buy("0.5", "70000"), func(s *risk.State) { s.Account.GrossExposure = d("1500000") }, nil, nil},
		{risk.CodeAccountNetLeverage, buy("0.5", "70000"), func(s *risk.State) { s.Account.NetExposure = d("990000") }, nil, nil},
		{risk.CodeVenueCapital, buy("0.5", "70000"), func(s *risk.State) { s.Venue.Equity = d("1500000") }, nil, nil},
		{risk.CodeLimitNotConfigured, buy("0.5", "70000"), nil, func(l *risk.Limits) { l.Order.MaxNotional = nil }, nil},
		{risk.CodeEmergencyIneligible, sell("0.5", "70000"), func(s *risk.State) { *s = long(*s, "1") }, nil, viaEmergency},
		{risk.CodeMarkDivergence, buy("0.5", "70000"), func(s *risk.State) {
			s.Health.MarkDivergence, s.Health.MarkReference = d("150"), "the index btc_usd"
		}, func(l *risk.Limits) { l.State.MaxMarkDivergenceBPS = dp("100") }, nil},
		{risk.CodeOrdersPerIntent, buy("0.5", "70000"), func(s *risk.State) {
			for i := 0; i < 10; i++ {
				s.Orders.Recent = append(s.Orders.Recent, now.Add(-time.Duration(i+1)*time.Minute))
			}
			s.Orders.Intents = []time.Time{now.Add(-20 * time.Minute), now.Add(-5 * time.Minute)}
		}, func(l *risk.Limits) {
			l.Order.IntentRatio = &risk.IntentRatio{MaxOrdersPerIntent: d("4"), MinOrders: 10, Window: risk.Duration(time.Hour)}
		}, nil},
		{risk.CodeBookDepth, buy("0.5", "70000"), func(s *risk.State) { s.Depth = deepBook(); s.Depth.AskNear = d("2") }, depthLimits, nil},
		{risk.CodeDepthFloor, buy("0.5", "70000"), func(s *risk.State) { s.Depth = deepBook(); s.Depth.BidNear, s.Depth.BidFar = d("0.05"), d("0.05") }, depthLimits, nil},
		{risk.CodeAccountDrawdownCushion, buy("0.5", "70000"), func(s *risk.State) {
			// 100000 below a 600000 high-water mark leaves a cushion of 20000:
			// 3 × 20000 ÷ 0.2 = 300000 of gross exposure.
			s.Account.HighWater, s.Account.GrossExposure = d("600000"), d("290000")
		}, func(l *risk.Limits) { l.Account.DrawdownCushion = dp("0.2") }, nil},
		{risk.CodeCancelRate, buy("0.5", "70000"), func(s *risk.State) { s.Orders.Recent = []time.Time{now, now, now, now, now} },
			func(l *risk.Limits) {
				l.Order.CancelRate = &risk.RateLimit{MaxOrders: 5, Window: risk.Duration(time.Second)}
			}, viaCancel},
		{risk.CodeUnknownOutcome, buy("0.5", "70000"), func(s *risk.State) { s.Orders.UnknownOutcomeCount = 1 }, nil, nil},
		{risk.CodeProductNotAllowed, func() order.Request { r := buy("0.5", "70000"); r.Product = order.ProductCarry; return r }(), nil,
			func(l *risk.Limits) {
				l.Order.AllowedProducts = []order.Product{order.ProductDelivery, order.ProductIntraday}
			}, nil},
		{risk.CodeOrderQuantityCap, buy("0.5", "70000"), nil,
			func(l *risk.Limits) { l.Order.MaxQuantity = dp("0.25") }, nil},
		{risk.CodePriceBand, buy("0.5", "71000"), nil,
			func(l *risk.Limits) {
				l.Order.PriceBand = &risk.PriceBandLimits{Pct: d("0.005"), MinAbs: d("2"), RejectUnprotectedMarket: true}
			}, nil},
		{risk.CodeChargesShare, buy("0.5", "70000"), func(s *risk.State) { s.EstimatedCharges = d("1000") },
			func(l *risk.Limits) { l.Order.MaxChargesShare = dp("0.02") }, nil},
		{risk.CodeSegmentNotAllowed, buy("0.5", "70000"), func(s *risk.State) { s.Spec.Segment = instrument.SegmentNSEFO },
			func(l *risk.Limits) { l.Instrument.AllowedSegments = []instrument.Segment{instrument.SegmentNSEEQ} }, nil},
		{risk.CodeSymbolNotAllowed, buy("0.5", "70000"), nil,
			func(l *risk.Limits) { l.Instrument.AllowedSymbols = []string{"NSE:NIFTYBEES"} }, nil},
		{risk.CodeOptionWorstCase, optionOrder(shortCall, order.Sell, "0.5", "900"), func(s *risk.State) {
			asOption(shortCall, "900")(s)
			s.OptionRisk = &risk.OptionRiskInput{
				Legs: []optrisk.Leg{{Instrument: optrisk.Option, Call: true, Strike: 75000, Expiry: "2026-10-14", Long: false, Units: 75, Price: 900, Priced: true}},
			}
		}, func(l *risk.Limits) {
			l.Account.OptionWorstCase = &risk.OptionWorstCaseLimits{MaxWorstCaseLoss: dp("10000")}
		}, nil},
		{risk.CodeDailyTradeCount, buy("0.5", "70000"), func(s *risk.State) { s.Account.DailyTrades = 20 },
			func(l *risk.Limits) { l.Account.MaxDailyTrades = ip(20) }, nil},
		{risk.CodeLosingStreakCooloff, buy("0.5", "70000"), func(s *risk.State) {
			s.Account.LosingStreak, s.Account.LastLossAt = 5, now.Add(-10*time.Minute)
		}, func(l *risk.Limits) {
			l.Account.LosingStreakCooloff = &risk.LosingStreakCooloff{Losses: 5, Cooloff: risk.Duration(30 * time.Minute)}
		}, nil},
		{risk.CodePostLossPause, buy("0.5", "70000"), func(s *risk.State) {
			s.Account.LastLossAt, s.Account.LastLossAmount = now.Add(-5*time.Minute), d("1500")
		}, func(l *risk.Limits) {
			l.Account.PostLossPause = &risk.PostLossPause{Pause: risk.Duration(15 * time.Minute), MinLoss: d("1000")}
		}, nil},
	}
}

func optionBudget(l *risk.Limits) { l.Strategy.OptionMaxLoss = dp("0.01") }

func TestEveryRefusalCodeHasAScenarioAndAStableWireForm(t *testing.T) {
	scenarios := codeScenarios()
	byCode := map[risk.Code]risk.Refusal{}
	for _, sc := range scenarios {
		s := state()
		if sc.set != nil {
			sc.set(&s)
		}
		l := limits()
		if sc.lim != nil {
			sc.lim(&l)
		}
		via := risk.Gate.CheckAll
		if sc.via != nil {
			via = sc.via
		}
		var found *risk.Refusal
		for _, r := range via(gate(t, l), sc.req, s) {
			if r.Code == sc.code {
				r := r
				found = &r
				break
			}
		}
		if found == nil {
			t.Errorf("no scenario refusal for %s", sc.code)
			continue
		}
		if _, dup := byCode[sc.code]; dup {
			t.Errorf("two scenarios for %s", sc.code)
		}
		byCode[sc.code] = *found
	}

	all := risk.Codes()
	if len(all) != len(scenarios) {
		t.Errorf("%d codes but %d scenarios", len(all), len(scenarios))
	}
	snake := regexp.MustCompile(`^[a-z][a-z_]*[a-z]$`)
	seen := map[risk.Code]bool{}
	var wire []risk.Refusal
	for _, c := range all {
		if seen[c] {
			t.Errorf("code %s is listed twice", c)
		}
		seen[c] = true
		if !snake.MatchString(string(c)) {
			t.Errorf("code %q is not snake_case", c)
		}
		r, ok := byCode[c]
		if !ok {
			t.Errorf("code %s has no scenario", c)
			continue
		}
		if r.Layer == "" || r.Limit == "" || r.Message == "" {
			t.Errorf("%s: refusal is not fully typed: %+v", c, r)
		}
		wire = append(wire, r)
	}
	golden(t, "refusals", wire)

	// A Refusal is an error, and round-trips through JSON as a value.
	var e error = wire[0]
	if e.Error() == "" {
		t.Error("empty error text")
	}
	data, err := json.Marshal(wire[0])
	if err != nil {
		t.Fatal(err)
	}
	var back risk.Refusal
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.Code != wire[0].Code || back.Layer != wire[0].Layer || back.Limit != wire[0].Limit {
		t.Errorf("round trip = %+v", back)
	}
}

func TestCodesIsInEvaluationOrder(t *testing.T) {
	// The documented order of the gate's own checks is a subsequence of Codes().
	all := risk.Codes()
	last := -1
	for _, c := range documentedOrder() {
		i := slices.Index(all, c)
		if i < 0 {
			t.Fatalf("%s is not in Codes()", c)
		}
		// Kill codes are listed strictest first, so compare on the first match.
		if c == risk.CodeKillNoNewRisk {
			i = slices.Index(all, risk.CodeKillHalted)
		}
		if i < last {
			t.Errorf("%s is out of order in Codes()", c)
		}
		last = i
	}
}
