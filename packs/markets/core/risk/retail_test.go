// Tests for Geometer Markets retail risk checks, Fair-derived trading-guard
// rules, core/optrisk integration, ADR 002 two-branch unknown-outcome
// evaluation, RetailLimits strict decoding, and sub-second rate windows.

package risk_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/optrisk"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// ---- Indian NSE test fixtures --------------------------------------------------

func nseEquity(symbol string) instrument.Spec {
	return withID(instrument.Spec{Symbol: symbol, Terms: instrument.Terms{
		Venue: "nse", Segment: instrument.SegmentNSEEQ, Kind: instrument.Spot, ContractType: instrument.Linear,
		Base: "NIFTYBEES", Quote: "INR", Settle: "INR", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.05")}, QuantityStep: d("1"), MinQuantity: d("1"),
	}})
}

func nseOption(symbol, strike string, right instrument.Right) instrument.Spec {
	s := instrument.Series{ExpiryTime: "10:00", Terms: instrument.Terms{
		Venue: "nse", Segment: instrument.SegmentNSEFO, Kind: instrument.Option, ContractType: instrument.Linear,
		Base: "NIFTY", Quote: "INR", Settle: "INR", StrikeAsset: "INR",
		QuantityUnit: instrument.UnitContracts, ContractSize: d("75"), ContractSizeAsset: "NIFTY",
		PriceTicks: instrument.TickRule{Size: d("0.05")}, QuantityStep: d("1"), MinQuantity: d("1"),
		Exercise: instrument.European, Settlement: instrument.Cash, Underlying: "NIFTY",
	}}
	s.ID = s.CanonicalID()
	spec, err := s.Instrument(symbol, time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC), d(strike), right)
	if err != nil {
		panic(err)
	}
	return spec
}

func nseState(spec instrument.Spec, mark string) risk.State {
	return risk.State{
		Now: now, Spec: spec, Mark: d(mark), Index: d("24000"), Volume24h: d("1000000"),
		Reporting: "INR", QuoteRate: d("1"),
		Strategy: risk.StrategyState{
			Name: "retail", Allocation: d("500000"), Equity: d("500000"), HighWater: d("500000"),
		},
		Account: risk.AccountState{
			Equity: d("500000"), DayStartEquity: d("500000"), MarginRate: d("0.2"),
		},
		Venue: risk.VenueState{Equity: d("500000"), FundEquity: d("500000")},
		Health: risk.Health{
			LastMarketData: now.Add(-time.Second), Connection: risk.ConnConnected,
			Reconciliation: risk.ReconClean, Regime: risk.RegimeNormal,
		},
		Kill: risk.Armed,
	}
}

func nseGate(t testing.TB, l risk.Limits) risk.Gate {
	t.Helper()
	g, err := risk.NewGate("retail-test-1", "INR", l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// ---- Fair rule: validatePriceBands (price_band) --------------------------------

// TestFairPriceBand verifies Fair's validatePriceBands rule: limit prices must
// lie within max(pct × ref, min_abs) of the reference price (e.g. 0.5% or ₹2
// minimum band, passed as data), and unprotected market/trigger orders are
// refused when RejectUnprotectedMarket is set.
func TestFairPriceBand(t *testing.T) {
	eq := nseEquity("NIFTYBEES")
	l, err := risk.DefaultRetailLimits().ToLimits()
	if err != nil {
		t.Fatal(err)
	}
	// DefaultRetailLimits sets PriceBand: 0.5% pct, ₹2 min_abs, RejectUnprotectedMarket: true.
	g := nseGate(t, l)

	// High-priced instrument: ref = ₹1000 -> 0.5% = ₹5 > ₹2 min band.
	// Band is [995, 1005] inclusive.
	sHigh := nseState(eq, "1000")
	makeLimit := func(side order.Side, qty, price string) order.Request {
		return order.Request{
			ClientID: "pb1", Instrument: eq.ID, Side: side, Type: order.Limit,
			Size: d(qty), Price: d(price), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
		}
	}
	wantApproved(t, g, makeLimit(order.Buy, "10", "1005"), sHigh)
	wantApproved(t, g, makeLimit(order.Buy, "10", "995"), sHigh)
	r := wantRefused(t, g, makeLimit(order.Buy, "10", "1005.05"), sHigh, risk.CodePriceBand)
	if r.Layer != risk.LayerOrder || !r.Threshold.Equal(d("5")) || !r.Observed.Equal(d("5.05")) || r.Unit != risk.UnitPrice {
		t.Errorf("high-price refusal = %+v", r)
	}
	wantRefused(t, g, makeLimit(order.Buy, "10", "994.95"), sHigh, risk.CodePriceBand)

	// Low-priced instrument: ref = ₹10 -> 0.5% = ₹0.05 < ₹2 min band.
	// Minimum ₹2 band governs: [8, 12] inclusive (must not be blocked by bps-only price_collar).
	sLow := nseState(eq, "10")
	wantApproved(t, g, makeLimit(order.Buy, "10", "12"), sLow)
	wantApproved(t, g, makeLimit(order.Buy, "10", "8"), sLow)
	r = wantRefused(t, g, makeLimit(order.Buy, "10", "12.05"), sLow, risk.CodePriceBand)
	if !r.Threshold.Equal(d("2")) || !r.Observed.Equal(d("2.05")) {
		t.Errorf("low-price refusal = %+v", r)
	}

	// Unprotected MARKET and StopMarket orders refused when RejectUnprotectedMarket is true.
	mkt := order.Request{
		ClientID: "mkt1", Instrument: eq.ID, Side: order.Buy, Type: order.Market,
		Size: d("10"), TimeInForce: order.ImmediateOrCancel, Product: order.ProductDelivery,
	}
	r = wantRefused(t, g, mkt, sHigh, risk.CodePriceBand)
	if r.Detail != string(order.Market) {
		t.Errorf("market refusal detail = %q, want %q", r.Detail, order.Market)
	}
	stopMkt := order.Request{
		ClientID: "slm1", Instrument: eq.ID, Side: order.Sell, Type: order.StopMarket,
		Size: d("10"), TriggerPrice: d("995"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
	}
	wantRefused(t, g, stopMkt, sHigh, risk.CodePriceBand)

	// When RejectUnprotectedMarket is false, bare market orders are allowed.
	lAllowMkt := l
	pbCopy := *l.Order.PriceBand
	pbCopy.RejectUnprotectedMarket = false
	lAllowMkt.Order.PriceBand = &pbCopy
	wantApproved(t, nseGate(t, lAllowMkt), mkt, sHigh)

	// Price band also guards risk-reducing limit orders (prevents fat-finger exit).
	sLong := sHigh
	sLong.Strategy.Position, sLong.Account.Position = d("20"), d("20")
	wantRefused(t, g, makeLimit(order.Sell, "10", "990"), sLong, risk.CodePriceBand)
	wantApproved(t, g, makeLimit(order.Sell, "10", "995"), sLong)
}

// ---- Fair rule: core/optrisk policy & worst-case budget (option_worst_case) ----

// TestFairOptionWorstCase verifies Fair's defined-risk option policy
// (optrisk.EvaluatePolicy) and worst-case loss budget (optrisk.Bounds), plus
// exposure-reduction checks (optrisk.NoMoreExposure).
func TestFairOptionWorstCase(t *testing.T) {
	ce24500 := nseOption("NIFTY26DEC24500CE", "24500", instrument.Call)
	pe23500 := nseOption("NIFTY26DEC23500PE", "23500", instrument.Put)

	rl := risk.DefaultRetailLimits()
	rl.AllowedSymbols = []string{"*"}
	rl.AllowedProducts = []order.Product{order.ProductCarry, order.ProductIntraday}
	rl.MaxOrderValueINR = decimal.FromInt(5000000)
	rl.MaxOptionWorstCaseINR = decimal.FromInt(10000)
	rl.AllowNakedShortOptions = false
	l, err := rl.ToLimits()
	if err != nil {
		t.Fatal(err)
	}
	g := nseGate(t, l)

	optReq := func(spec instrument.Spec, side order.Side, lots, price string) order.Request {
		return order.Request{
			ClientID: "opt1", Instrument: spec.ID, Side: side, Type: order.Limit,
			Size: d(lots), Price: d(price), TimeInForce: order.GoodTillCancel, Product: order.ProductCarry,
		}
	}

	// 1. Naked short call without permission: refused by option_worst_case (Scenario 9).
	sShortCall := nseState(ce24500, "100")
	r := wantRefused(t, g, optReq(ce24500, order.Sell, "1", "100"), sShortCall, risk.CodeOptionWorstCase)
	if !strings.Contains(r.Detail, string(optrisk.ReasonUnboundedLoss)) {
		t.Errorf("naked short call detail = %q", r.Detail)
	}

	// 2. Naked short put without permission: refused by option_worst_case.
	sShortPut := nseState(pe23500, "80")
	r = wantRefused(t, g, optReq(pe23500, order.Sell, "1", "80"), sShortPut, risk.CodeOptionWorstCase)
	if !strings.Contains(r.Detail, string(optrisk.ReasonNakedShortPut)) {
		t.Errorf("naked short put detail = %q", r.Detail)
	}

	// 3. Long call within budget: 1 lot = 75 units × ₹100 = ₹7,500 <= ₹10,000 budget -> approved.
	wantApproved(t, g, optReq(ce24500, order.Buy, "1", "100"), nseState(ce24500, "100"))

	// 4. Long call over budget: 2 lots = 150 units × ₹100 = ₹15,000 > ₹10,000 -> refused.
	r = wantRefused(t, g, optReq(ce24500, order.Buy, "2", "100"), nseState(ce24500, "100"), risk.CodeOptionWorstCase)
	if !r.Threshold.Equal(d("10000")) || !r.Observed.Equal(d("15000")) {
		t.Errorf("budget refusal = %+v", r)
	}

	// 5. Existing reserved worst-case loss adds to the incoming order's max loss.
	sUsed := nseState(ce24500, "100")
	sUsed.OptionRisk = &risk.OptionRiskInput{UsedWorstCaseLoss: d("2500")}
	wantApproved(t, g, optReq(ce24500, order.Buy, "1", "100"), sUsed) // 2500 + 7500 = 10000 (at boundary)
	sUsed.OptionRisk.UsedWorstCaseLoss = d("2500.01")
	wantRefused(t, g, optReq(ce24500, order.Buy, "1", "100"), sUsed, risk.CodeOptionWorstCase)

	// 6. Defined-risk bull call spread (multi-leg via OptionRisk.Legs):
	//    Long 24500 CE @ 150, Short 24600 CE @ 100 (75 units).
	//    Net debit = (150 - 100) × 75 = ₹3,750 max loss -> approved!
	sSpread := nseState(ce24500, "100")
	sSpread.OptionRisk = &risk.OptionRiskInput{
		Legs: []optrisk.Leg{
			{Instrument: optrisk.Option, Call: true, Strike: 24500, Expiry: "2026-12-31", Long: true, Units: 75, Price: 150, Priced: true},
			{Instrument: optrisk.Option, Call: true, Strike: 24600, Expiry: "2026-12-31", Long: false, Units: 75, Price: 100, Priced: true},
		},
		Underlyings: []string{"NIFTY", "NIFTY"},
	}
	wantApproved(t, g, optReq(ce24500, order.Sell, "1", "100"), sSpread)

	// 7. Mixed underlyings refused even if strikes look paired.
	sMixed := sSpread
	sMixed.OptionRisk = &risk.OptionRiskInput{
		Legs:        sSpread.OptionRisk.Legs,
		Underlyings: []string{"NIFTY", "BANKNIFTY"},
	}
	r = wantRefused(t, g, optReq(ce24500, order.Sell, "1", "100"), sMixed, risk.CodeOptionWorstCase)
	if !strings.Contains(r.Detail, string(optrisk.ReasonMixedUnderlying)) {
		t.Errorf("mixed underlying detail = %q", r.Detail)
	}

	// 8. Covered call with verified holding passes; unverified holding is refused (indicative).
	sCov := nseState(ce24500, "100")
	sCov.OptionRisk = &risk.OptionRiskInput{
		Legs:    []optrisk.Leg{{Instrument: optrisk.Option, Call: true, Strike: 24500, Expiry: "2026-12-31", Long: false, Units: 75, Price: 100, Priced: true}},
		Holding: &optrisk.PolicyHolding{Units: 75, Verified: false},
	}
	r = wantRefused(t, g, optReq(ce24500, order.Sell, "1", "100"), sCov, risk.CodeOptionWorstCase)
	if !strings.Contains(r.Detail, string(optrisk.ReasonUnverifiedCover)) {
		t.Errorf("unverified holding detail = %q", r.Detail)
	}
	sCov.OptionRisk.Holding.Verified = true
	wantApproved(t, g, optReq(ce24500, order.Sell, "1", "100"), sCov)

	// 9. Explicit AllowNakedShortOptions: true permits naked short call & put.
	rlNaked := rl
	rlNaked.AllowNakedShortOptions = true
	lNaked, err := rlNaked.ToLimits()
	if err != nil {
		t.Fatal(err)
	}
	gNaked := nseGate(t, lNaked)
	wantApproved(t, gNaked, optReq(ce24500, order.Sell, "1", "100"), sShortCall)
	wantApproved(t, gNaked, optReq(pe23500, order.Sell, "1", "80"), sShortPut)
	// Defined-risk budget STILL applies even when naked shorts are allowed.
	wantRefused(t, gNaked, optReq(ce24500, order.Buy, "2", "100"), nseState(ce24500, "100"), risk.CodeOptionWorstCase)

	// 10. Selling the long hedge leg of a credit spread fails optrisk.NoMoreExposure
	//     so it is NOT treated as risk-reducing (refused in NoNewRisk and by option_worst_case).
	sUnwindHedge := nseState(ce24500, "150")
	sUnwindHedge.Strategy.Position, sUnwindHedge.Account.Position = d("1"), d("1")
	sUnwindHedge.OptionRisk = &risk.OptionRiskInput{
		BeforeLegs: sSpread.OptionRisk.Legs,
		Legs:       []optrisk.Leg{sSpread.OptionRisk.Legs[1]}, // leaves naked short 24600 CE
	}
	sUnwindHedge.Kill = risk.NoNewRisk
	wantRefused(t, g, optReq(ce24500, order.Sell, "1", "150"), sUnwindHedge, risk.CodeKillNoNewRisk)
	sUnwindHedge.Kill = risk.Armed
	wantRefused(t, g, optReq(ce24500, order.Sell, "1", "150"), sUnwindHedge, risk.CodeOptionWorstCase)
}

// ---- Fair rule: guard_brakes.go daily_trade_cap (daily_trade_count) ------------

// TestFairDailyTradeCap verifies Fair's daily_trade_cap brake: opening orders
// pass up to MaxDailyTrades-1, are refused once DailyTrades reaches
// MaxDailyTrades, and risk-reducing orders remain permitted.
func TestFairDailyTradeCap(t *testing.T) {
	l := limits()
	l.Account.MaxDailyTrades = ip(5)
	g := gate(t, l)

	s := state()
	s.Account.DailyTrades = 4
	wantApproved(t, g, buy("0.5", "70000"), s)

	s.Account.DailyTrades = 5
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeDailyTradeCount)
	if r.Layer != risk.LayerAccount || !r.Threshold.Equal(d("5")) || !r.Observed.Equal(d("6")) {
		t.Errorf("refusal = %+v", r)
	}

	// Risk-reducing exit still passes at or above the daily trade cap.
	sLong := long(s, "1")
	wantApproved(t, g, sell("0.5", "70000"), sLong)
}

// ---- Fair rule: guard_brakes.go streak_cooloff (losing_streak_cooloff) ---------

// TestFairLosingStreakCoolOff verifies Fair's streak_cooloff brake using
// injected State.Now (never wall clock): pauses opening orders after N
// consecutive losses until Cooloff has elapsed, and allows exits throughout.
func TestFairLosingStreakCoolOff(t *testing.T) {
	l := limits()
	l.Account.LosingStreakCooloff = &risk.LosingStreakCooloff{
		Losses:  5,
		Cooloff: risk.Duration(30 * time.Minute),
	}
	g := gate(t, l)

	// 4 consecutive losses: below threshold -> approved.
	s := state()
	s.Account.LosingStreak = 4
	s.Account.LastLossAt = now.Add(-time.Minute)
	wantApproved(t, g, buy("0.5", "70000"), s)

	// 5 consecutive losses, 29m59s ago: refused.
	s.Account.LosingStreak = 5
	s.Account.LastLossAt = now.Add(-30*time.Minute + time.Nanosecond)
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeLosingStreakCooloff)
	if r.Layer != risk.LayerAccount || !r.Threshold.Equal(d("4")) || !r.Observed.Equal(d("5")) {
		t.Errorf("refusal = %+v", r)
	}

	// Zero LastLossAt when streak >= limit fails safe (cannot prove cooloff elapsed).
	sZero := s
	sZero.Account.LastLossAt = time.Time{}
	wantRefused(t, g, buy("0.5", "70000"), sZero, risk.CodeLosingStreakCooloff)

	// Exactly 30m after latest loss: cool-off lifted -> approved.
	s.Account.LastLossAt = now.Add(-30 * time.Minute)
	wantApproved(t, g, buy("0.5", "70000"), s)

	// Risk-reducing exit passes during cool-off.
	sActive := long(state(), "1")
	sActive.Account.LosingStreak = 5
	sActive.Account.LastLossAt = now.Add(-5 * time.Minute)
	wantApproved(t, g, sell("0.5", "70000"), sActive)
}

// ---- Fair rule: guard_brakes.go post_loss_pause (post_loss_pause) --------------

// TestFairPostLossPause verifies Fair's post_loss_pause brake: pauses new
// opening orders after a single loss exceeding optional MinLoss, using
// injected State.Now, while allowing risk-reducing exits.
func TestFairPostLossPause(t *testing.T) {
	l := limits()
	l.Account.PostLossPause = &risk.PostLossPause{
		Pause:   risk.Duration(15 * time.Minute),
		MinLoss: d("1000"),
	}
	g := gate(t, l)

	// Loss at or below threshold (1000 <= 1000): does not trigger pause.
	s := state()
	s.Account.LastLossAt = now.Add(-5 * time.Minute)
	s.Account.LastLossAmount = d("1000")
	wantApproved(t, g, buy("0.5", "70000"), s)

	// Loss above threshold (1000.01 > 1000) within 15m window: refused.
	s.Account.LastLossAmount = d("1000.01")
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodePostLossPause)
	if r.Layer != risk.LayerAccount || r.Op != risk.OpAtLeast || r.Unit != risk.UnitMillis {
		t.Errorf("refusal = %+v", r)
	}

	// Exactly 15m elapsed: pause ends -> approved.
	s.Account.LastLossAt = now.Add(-15 * time.Minute)
	wantApproved(t, g, buy("0.5", "70000"), s)

	// With MinLoss == 0, any recorded loss triggers pause.
	lAny := limits()
	lAny.Account.PostLossPause = &risk.PostLossPause{Pause: risk.Duration(10 * time.Minute)}
	sAny := state()
	sAny.Account.LastLossAt = now.Add(-2 * time.Minute)
	wantRefused(t, gate(t, lAny), buy("0.5", "70000"), sAny, risk.CodePostLossPause)

	// Risk-reducing exit passes during pause.
	wantApproved(t, gate(t, lAny), sell("0.5", "70000"), long(sAny, "1"))
}

// ---- Fair rule: exposure_gate.go & ADR 002 §5.4 (unknown_outcome) --------------

// TestFairUnknownOutcomeGate verifies Fair's unknown-outcome exposure gate and
// ADR 002 §5.4's conservative two-branch reduce_only evaluation across both
// filled and unfilled branches of unresolved unknown-outcome orders.
func TestFairUnknownOutcomeGate(t *testing.T) {
	g := gate(t, limits())

	// 1. Account has an unresolved unknown-outcome order on another instrument:
	//    opening order is refused; reducing order on this unaffected instrument passes.
	s := long(state(), "1")
	s.Orders.UnknownOutcomeCount = 1
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeUnknownOutcome)
	if r.Layer != risk.LayerState {
		t.Errorf("layer = %s, want state", r.Layer)
	}
	wantApproved(t, g, sell("0.5", "70000"), s)

	// 2. ADR 002 §5.4 two-branch reduce_only on same instrument:
	//    Position is +1.0 BTC, with an unsettled unknown-outcome SELL of -0.7 BTC.
	//    Unfilled branch = +1.0 BTC; Filled branch = +0.3 BTC.
	sBranch := long(state(), "1")
	sBranch.Orders.UnknownOutcomeCount = 1
	sBranch.Orders.UnknownInstrumentOrders = []risk.UnknownOrder{
		{ClientID: "unk1", SignedQty: d("-0.7")},
	}

	// Selling 0.3 with reduce_only reduces BOTH branches (+1.0->+0.7 and +0.3->0): APPROVED.
	ro := func(size string) order.Request {
		req := sell(size, "70000")
		req.ReduceOnly = true
		return req
	}
	wantApproved(t, g, ro("0.3"), sBranch)

	// Selling 0.5 with reduce_only reduces unfilled (+1.0->+0.5) but FLIPS filled (+0.3->-0.2):
	// REFUSED with CodeUnknownOutcome (not CodeReduceOnlyViolation, per ADR 002 §5.4).
	r = wantRefused(t, g, ro("0.5"), sBranch, risk.CodeUnknownOutcome)
	if r.Detail != "ambiguous_reduce_only" {
		t.Errorf("two-branch refusal = %+v", r)
	}

	// Selling 1.5 with reduce_only fails even the unfilled branch (+1.0->-0.5):
	// REFUSED with CodeReduceOnlyViolation as usual.
	wantRefused(t, g, ro("1.5"), sBranch, risk.CodeReduceOnlyViolation)

	// 3. Option structure filled branch check: unknown order filled would leave
	//    an option structure riskier under this exit -> refused with CodeUnknownOutcome.
	call := option("72500", instrument.Call)
	sOpt := optionState(call)
	sOpt.Strategy.Position, sOpt.Account.Position = d("1"), d("1")
	sOpt.Orders.UnknownOutcomeCount = 1
	sOpt.Orders.UnknownInstrumentOrders = []risk.UnknownOrder{
		{
			ClientID:  "unk-opt",
			SignedQty: d("-0.2"),
			OptionStructureFilled: &risk.OptionStructure{
				Before: risk.RiskOf{Defined: true, Floor: d("-500")},
				After:  risk.RiskOf{Defined: false}, // removing hedge on filled branch
			},
		},
	}
	optExit := optionOrder(call, order.Sell, "0.5", "2000")
	optExit.ReduceOnly = true
	wantRefused(t, gate(t, optionLimits()), optExit, sOpt, risk.CodeUnknownOutcome)
}

// ---- Allowlists: symbol, product, segment --------------------------------------

func TestSymbolProductSegmentAllowlists(t *testing.T) {
	eq := nseEquity("NIFTYBEES")
	l := limits()
	l.Venue.MaxCapitalShare = dp("1")
	l.Instrument.AllowedSymbols = []string{"NSE:NIFTYBEES"}
	l.Order.AllowedProducts = []order.Product{order.ProductDelivery, order.ProductIntraday}
	l.Instrument.AllowedSegments = []instrument.Segment{instrument.SegmentNSEEQ}
	g := nseGate(t, l)

	req := order.Request{
		ClientID: "al1", Instrument: eq.ID, Side: order.Buy, Type: order.Limit,
		Size: d("10"), Price: d("250"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
	}
	s := nseState(eq, "250")
	wantApproved(t, g, req, s)

	// Disallowed product refused; unset product refused.
	badProd := req
	badProd.Product = order.ProductCarry
	wantRefused(t, g, badProd, s, risk.CodeProductNotAllowed)
	unsetProd := req
	unsetProd.Product = ""
	wantRefused(t, g, unsetProd, s, risk.CodeProductNotAllowed)

	// Disallowed segment refused.
	badSeg := s
	badSeg.Spec.Segment = instrument.SegmentNSEFO
	wantRefused(t, g, req, badSeg, risk.CodeSegmentNotAllowed)

	// Disallowed symbol refused.
	otherEq := nseEquity("BANKBEES")
	otherReq := req
	otherReq.Instrument = otherEq.ID
	wantRefused(t, g, otherReq, nseState(otherEq, "250"), risk.CodeSymbolNotAllowed)

	// Wildcard "*" permits any symbol.
	lWild := l
	lWild.Instrument.AllowedSymbols = []string{"*"}
	wantApproved(t, nseGate(t, lWild), otherReq, nseState(otherEq, "250"))

	// Empty non-nil allowlist fails flat (refuses every opening order).
	lEmpty := l
	lEmpty.Instrument.AllowedSymbols = []string{}
	wantRefused(t, nseGate(t, lEmpty), req, s, risk.CodeSymbolNotAllowed)

	// Risk-reducing orders are ALWAYS allowed across all three allowlists unless Halted.
	sHeld := nseState(otherEq, "250")
	sHeld.Spec.Segment = instrument.SegmentBSEEQ
	sHeld.Strategy.Position, sHeld.Account.Position = d("20"), d("20")
	exitReq := otherReq
	exitReq.Side = order.Sell
	exitReq.Product = order.ProductCarry
	wantApproved(t, g, exitReq, sHeld)

	sHeld.Kill = risk.Halted
	wantRefused(t, g, exitReq, sHeld, risk.CodeKillHalted)
}

// ---- Charges share limit -------------------------------------------------------

func TestChargesShareLimit(t *testing.T) {
	l := limits()
	l.Order.MaxChargesShare = dp("0.02") // 2%
	g := gate(t, l)

	// Order notional = 0.5 × 70000 = 35000. 2% = 700.
	s := state()
	s.EstimatedCharges = d("700")
	wantApproved(t, g, buy("0.5", "70000"), s)

	s.EstimatedCharges = d("700.01")
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeChargesShare)
	if r.Layer != risk.LayerOrder || !r.Threshold.Equal(d("0.02")) || r.Unit != risk.UnitRatio {
		t.Errorf("refusal = %+v", r)
	}

	// When ExpectedMove is set, charges are compared against ExpectedMove instead of notional.
	sMove := state()
	sMove.ExpectedMove = d("1000") // 2% = 20
	sMove.EstimatedCharges = d("20")
	wantApproved(t, g, buy("0.5", "70000"), sMove)
	sMove.EstimatedCharges = d("20.01")
	wantRefused(t, g, buy("0.5", "70000"), sMove, risk.CodeChargesShare)

	// Risk-reducing orders are exempt from charges_share.
	wantApproved(t, g, sell("0.5", "70000"), long(sMove, "1"))
}

// ---- Order quantity cap & absolute account daily loss --------------------------

func TestOrderQuantityCapAndAbsoluteDailyLoss(t *testing.T) {
	l := limits()
	l.Order.MaxQuantity = dp("0.5")
	l.Account.MaxDailyLossAmount = dp("5000")
	g := gate(t, l)

	// Quantity cap boundary.
	wantApproved(t, g, buy("0.5", "70000"), state())
	wantRefused(t, g, buy("0.501", "70000"), state(), risk.CodeOrderQuantityCap)

	// Absolute daily loss cap boundary (5000 passes, 5000.01 refused; much tighter than 3% of 500000 = 15000).
	s := state()
	s.Account.DailyPnL = d("-5000")
	wantApproved(t, g, buy("0.5", "70000"), s)

	s.Account.DailyPnL = d("-5000.01")
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeAccountDailyLoss)
	if r.Limit != "account.max_daily_loss_amount" || !r.Threshold.Equal(d("5000")) {
		t.Errorf("refusal = %+v", r)
	}

	// Switch.Evaluate also triggers Flatten on MaxDailyLossAmount.
	sw := risk.NewSwitch()
	trs := sw.Evaluate(l, s)
	if sw.ModeOf(risk.GlobalScope()) != risk.Flatten || len(trs) == 0 {
		t.Errorf("switch did not trip Flatten on absolute daily loss: mode=%s trs=%+v", sw.ModeOf(risk.GlobalScope()), trs)
	}
}

// ---- Sub-second order.rate.window JSON support ---------------------------------

// TestOrderRateSubSecondJSON verifies that order.rate.window decodes,
// round-trips, and enforces sub-second durations such as "500ms" and "250ms".
func TestOrderRateSubSecondJSON(t *testing.T) {
	raw := strings.Replace(sample, `"window": "1s"`, `"window": "500ms"`, 1)
	cfg, err := risk.Decode([]byte(raw))
	if err != nil {
		t.Fatalf("Decode sub-second window: %v", err)
	}
	l, err := cfg.Resolve(risk.Selector{Venue: "binance", Account: "main", Strategy: "funding"})
	if err != nil {
		t.Fatal(err)
	}
	if l.Order.Rate == nil || l.Order.Rate.Window.Std() != 500*time.Millisecond {
		t.Fatalf("resolved window = %+v, want 500ms", l.Order.Rate)
	}

	// Round-trip preserves "500ms".
	encoded, err := cfg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"window": "500ms"`) {
		t.Errorf("encoded config missing 500ms window:\n%s", encoded)
	}

	// Enforce exact 500ms sliding window boundary.
	lTest := limits()
	lTest.Order.Rate = &risk.RateLimit{MaxOrders: 2, Window: risk.Duration(500 * time.Millisecond)}
	g := gate(t, lTest)

	s := state()
	// One order at now-500ms (outside (now-500ms, now]) and one at now-100ms -> 1 in window -> 2nd approved.
	s.Orders.Recent = []time.Time{now.Add(-500 * time.Millisecond), now.Add(-100 * time.Millisecond)}
	wantApproved(t, g, buy("0.5", "70000"), s)

	// Move older order 1ms inside window -> 2 in window -> 3rd refused.
	s.Orders.Recent = []time.Time{now.Add(-499 * time.Millisecond), now.Add(-100 * time.Millisecond)}
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeOrderRate)
}

// ---- RetailLimits strict decoding, defaults, fail-flat, config hash ------------

// TestRetailLimitsFailFlat verifies that RetailLimits fails flat on any
// missing mandatory field, null, unknown field, float, empty allowlist, or
// invalid value, that DefaultRetailLimits is valid and round-trips cleanly, and
// that ToGateConfig produces a deterministic config hash and working Gate.
func TestRetailLimitsFailFlat(t *testing.T) {
	def := risk.DefaultRetailLimits()
	if err := def.Validate(); err != nil {
		t.Fatalf("DefaultRetailLimits does not validate: %v", err)
	}
	encoded, err := def.Encode()
	if err != nil {
		t.Fatalf("Encode: %v", err)
	}
	decoded, err := risk.DecodeRetailLimits(encoded)
	if err != nil {
		t.Fatalf("DecodeRetailLimits(Encode): %v", err)
	}
	h1, err := def.ConfigHash()
	if err != nil {
		t.Fatal(err)
	}
	h2, err := decoded.ConfigHash()
	if err != nil {
		t.Fatal(err)
	}
	if h1 != h2 || !strings.HasPrefix(h1, "sha256:") || len(h1) != len("sha256:")+64 {
		t.Fatalf("ConfigHash not deterministic/valid: %q vs %q", h1, h2)
	}

	// Mutating any field changes the deterministic config hash.
	changed := decoded
	changed.MaxDailyTrades++
	h3, err := changed.ConfigHash()
	if err != nil {
		t.Fatal(err)
	}
	if h3 == h1 {
		t.Fatal("changing MaxDailyTrades did not change ConfigHash")
	}

	// ToGateConfig produces a valid Config + Gate that enforces all retail limits on NSE orders.
	cfg, cfgHash, err := def.ToGateConfig()
	if err != nil {
		t.Fatalf("ToGateConfig: %v", err)
	}
	if cfgHash != h1 {
		t.Errorf("ToGateConfig hash %q != ConfigHash %q", cfgHash, h1)
	}
	g, err := cfg.Gate(risk.Selector{Venue: "default", Account: def.AccountID, Strategy: "default"})
	if err != nil {
		t.Fatalf("cfg.Gate: %v", err)
	}
	g, err = g.WithProvenance("test-build", cfgHash)
	if err != nil {
		t.Fatalf("WithProvenance: %v", err)
	}

	eq := nseEquity("NIFTYBEES")
	s := nseState(eq, "250")
	req := order.Request{
		ClientID: "ret1", Instrument: eq.ID, Side: order.Buy, Type: order.Limit,
		Size: d("10"), Price: d("250"), TimeInForce: order.GoodTillCancel, Product: order.ProductDelivery,
	}
	a := wantApproved(t, g, req, s)
	if a.ConfigHash() != cfgHash || a.LimitsVersion() != def.Version {
		t.Errorf("approval provenance = (%q, %q), want (%q, %q)", a.ConfigHash(), a.LimitsVersion(), cfgHash, def.Version)
	}

	// Helper to mutate encoded JSON map.
	mutate := func(fn func(map[string]any)) []byte {
		var m map[string]any
		if err := json.Unmarshal(encoded, &m); err != nil {
			t.Fatal(err)
		}
		fn(m)
		b, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// Every mandatory field missing must fail flat with ErrInvalidConfig.
	mandatory := []string{
		"schema", "version", "account_id",
		"max_order_qty", "max_order_value_inr", "max_open_orders", "max_orders_per_second",
		"price_band_pct", "price_band_min_inr", "reject_unprotected_market",
		"max_daily_loss_inr", "max_daily_trades", "losing_streak_limit", "losing_streak_cooloff_minutes",
		"allowed_symbols", "allowed_products", "allowed_segments",
		"allow_naked_short_options", "max_option_worst_case_inr",
	}
	for _, field := range mandatory {
		t.Run("missing_"+field, func(t *testing.T) {
			_, err := risk.DecodeRetailLimits(mutate(func(m map[string]any) { delete(m, field) }))
			if !errors.Is(err, risk.ErrInvalidConfig) || !strings.Contains(err.Error(), field) {
				t.Fatalf("missing %s: err = %v", field, err)
			}
		})
	}

	// Additional strictness / fail-flat checks.
	badCases := []struct {
		name string
		data []byte
		want string
	}{
		{"unknown field", mutate(func(m map[string]any) { m["extra_field"] = 1 }), "unknown field"},
		{"null value", mutate(func(m map[string]any) { m["max_charges_share_pct"] = nil }), "null"},
		{"float decimal", mutate(func(m map[string]any) { m["max_order_value_inr"] = 50000.0 }), "decimal"},
		{"wrong schema", mutate(func(m map[string]any) { m["schema"] = 2 }), "schema"},
		{"empty allowed_symbols", mutate(func(m map[string]any) { m["allowed_symbols"] = []string{} }), "allowed_symbols"},
		{"empty allowed_products", mutate(func(m map[string]any) { m["allowed_products"] = []string{} }), "allowed_products"},
		{"empty allowed_segments", mutate(func(m map[string]any) { m["allowed_segments"] = []string{} }), "allowed_segments"},
		{"invalid product", mutate(func(m map[string]any) { m["allowed_products"] = []string{"mis"} }), "allowed_products"},
		{"invalid segment", mutate(func(m map[string]any) { m["allowed_segments"] = []string{"MCX"} }), "allowed_segments"},
		{"ops above 10 ceiling", mutate(func(m map[string]any) { m["max_orders_per_second"] = 11 }), "max_orders_per_second"},
		{"zero daily loss", mutate(func(m map[string]any) { m["max_daily_loss_inr"] = "0" }), "max_daily_loss_inr"},
		{"post_loss_min without pause", mutate(func(m map[string]any) { m["post_loss_min_inr"] = "500" }), "post_loss_min_inr"},
		{"charges share over 100%", mutate(func(m map[string]any) { m["max_charges_share_pct"] = "101" }), "max_charges_share_pct"},
		{"trailing garbage", append(append([]byte(nil), encoded...), []byte(" {}")...), "trailing"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := risk.DecodeRetailLimits(tc.data)
			if !errors.Is(err, risk.ErrInvalidConfig) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: err = %v, want ErrInvalidConfig mentioning %q", tc.name, err, tc.want)
			}
		})
	}

	// Optional fields (post_loss_pause_minutes, post_loss_min_inr, max_charges_share_pct) decode and wire cleanly.
	withOpt := mutate(func(m map[string]any) {
		m["post_loss_pause_minutes"] = 15
		m["post_loss_min_inr"] = "1000"
		m["max_charges_share_pct"] = "1.5"
	})
	optRL, err := risk.DecodeRetailLimits(withOpt)
	if err != nil {
		t.Fatalf("DecodeRetailLimits with optional fields: %v", err)
	}
	optL, err := optRL.ToLimits()
	if err != nil {
		t.Fatal(err)
	}
	if optL.Account.PostLossPause == nil || optL.Account.PostLossPause.Pause.Std() != 15*time.Minute || !optL.Account.PostLossPause.MinLoss.Equal(d("1000")) {
		t.Errorf("PostLossPause = %+v", optL.Account.PostLossPause)
	}
	if optL.Order.MaxChargesShare == nil || !optL.Order.MaxChargesShare.Equal(d("0.015")) {
		t.Errorf("MaxChargesShare = %+v", optL.Order.MaxChargesShare)
	}
}
