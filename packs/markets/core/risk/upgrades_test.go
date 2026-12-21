// From dedun/core/risk/upgrades_test.go, 5 Dec 2026; changes: module path renamed; removed peg, collateral, margin-mode, and liquidation-distance tests.

package risk_test

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// The upgrade controls of ADR 0019, each off by default and exact at its
// boundary.

func TestUpgradeControlsAreOffUntilConfigured(t *testing.T) {
	// Every input a control reads is at its worst, yet with the controls unset
	// the gate approves as it always did.
	s := state()
	s.Health.MarkDivergence = d("9999")
	s.Depth = nil
	s.Account.HighWater = d("5000000")
	s.Strategy.HighWater = d("200000")
	s.Strategy.Equity = d("181000") // 9.5% down: under the stop, over any tier
	s.Orders.Recent = []time.Time{now.Add(-time.Minute), now.Add(-2 * time.Minute)}
	wantApproved(t, gate(t, limits()), buy("0.5", "70000"), s)
	if r := gate(t, limits()).CheckCancel(now, []time.Time{now, now, now, now, now, now}); r != nil {
		t.Errorf("cancel refused with no cancel limit: %+v", r)
	}
	sw := risk.NewSwitch()
	if trs := sw.Evaluate(limits(), s); len(trs) != 0 {
		t.Errorf("the switch acted on controls that are off: %+v", trs)
	}
}

func TestDepthCapsSizeByTheBookAtTheBoundary(t *testing.T) {
	l := limits()
	l.Order.MaxNotional = dp("1000000")
	depthLimits(&l)
	g := gate(t, l)
	s := state()
	s.Depth = deepBook() // 10 within 10 bps, 40 within 50 bps, each side
	// An order may take a tenth of the near band: 1.
	wantApproved(t, g, buy("1", "70000"), s)
	r := wantRefused(t, g, buy("1.001", "70000"), s, risk.CodeBookDepth)
	if r.Limit != "instrument.depth.max_order_share" || !r.Threshold.Equal(d("1")) {
		t.Errorf("refusal = %+v", r)
	}
	// A sale takes the bids.
	s.Depth.BidNear = d("5")
	wantRefused(t, g, sell("0.6", "70000"), s, risk.CodeBookDepth)
	wantApproved(t, g, buy("0.6", "70000"), s)
	// A long exits into the bids within 50 bps: a quarter of 40 is 10.
	s = long(state(), "9.5")
	s.Depth = deepBook()
	l.Instrument.MaxPositionShare = dp("100")
	l.Strategy.MaxGrossExposure = dp("100")
	l.Account.MaxGrossLeverage, l.Account.MaxNetLeverage = dp("100"), dp("100")
	s.Volume24h = d("100000")
	s.Strategy.Allocation = d("10000000")
	g = gate(t, l)
	wantApproved(t, g, buy("0.5", "70000"), s)
	r = wantRefused(t, g, buy("0.501", "70000"), s, risk.CodeBookDepth)
	if r.Limit != "instrument.depth.max_position_share" || !r.Threshold.Equal(d("10")) {
		t.Errorf("refusal = %+v", r)
	}
	// A short exits into the asks.
	s = long(s, "-9.5")
	s.Depth.AskFar = d("30")
	wantRefused(t, g, sell("0.5", "70000"), s, risk.CodeBookDepth)
	s.Depth.AskFar = d("40")
	wantApproved(t, g, sell("0.5", "70000"), s)
	// A reducing order is never judged by depth.
	s.Depth = nil
	wantApproved(t, g, buy("1", "70000"), s)
}

func TestDepthNeedsAFreshBookAtTheConfiguredBands(t *testing.T) {
	l := limits()
	depthLimits(&l)
	g := gate(t, l)
	s := state()
	if r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeBookDepth); r.Detail != "no book" {
		t.Errorf("no book: %+v", r)
	}
	s.Depth = deepBook()
	s.Depth.FarBPS = d("25")
	if r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeBookDepth); r.Detail != "other bands" {
		t.Errorf("other bands: %+v", r)
	}
	s.Depth = deepBook()
	s.Depth.At = now.Add(-5 * time.Second)
	wantApproved(t, g, buy("0.5", "70000"), s)
	s.Depth.At = now.Add(-5*time.Second - time.Nanosecond)
	if r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeBookDepth); r.Limit != "instrument.depth.max_age" {
		t.Errorf("old book: %+v", r)
	}
	s.Depth = deepBook()
	s.Depth.BidNear = d("50")
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeStateInvalid)
}

func TestThinBookAgainstVolumeStopsNewRiskAndHoldsTheVenue(t *testing.T) {
	l := limits()
	depthLimits(&l)
	l.Instrument.Depth.MinDepthToVolume = d("0.002")
	g := gate(t, l)
	s := state()
	s.Depth = deepBook()
	s.Depth.AskNear, s.Depth.AskFar = d("2"), d("2") // the thinner side
	// 2 >= 0.002 × 1000 passes exactly; a volume spike breaks it.
	if all := g.CheckAll(sell("0.1", "70000"), s); contains(codes(all), risk.CodeDepthFloor) {
		t.Fatalf("at the floor: %v", codes(all))
	}
	s.Volume24h = d("1000.5")
	r := wantRefused(t, g, sell("0.1", "70000"), s, risk.CodeDepthFloor)
	if !r.Threshold.Equal(d("2.001")) || !r.Observed.Equal(d("2")) || r.Op != risk.OpAtLeast {
		t.Errorf("refusal = %+v", r)
	}
	sw := risk.NewSwitch()
	sw.Evaluate(l, s)
	if hs := sw.Holds(risk.VenueScope("binance")); len(hs) != 1 || hs[0].Cause != risk.CauseDepthFloor || hs[0].Mode != risk.NoNewRisk || hs[0].Clearance != risk.ClearAuto {
		t.Fatalf("holds = %+v", hs)
	}
	s.Volume24h = d("1000")
	sw.Evaluate(l, s)
	if m := sw.ModeOf(risk.VenueScope("binance")); m != risk.Armed {
		t.Errorf("the hold did not clear: %s", m)
	}
	// No book holds the venue too: depth that cannot be seen is not trusted.
	s.Depth = nil
	sw.Evaluate(l, s)
	if m := sw.ModeOf(risk.VenueScope("binance")); m != risk.NoNewRisk {
		t.Errorf("no book: %s", m)
	}
}

func TestMarkDivergenceStopsNewRiskAtVenueScope(t *testing.T) {
	l := limits()
	l.State.MaxMarkDivergenceBPS = dp("100")
	g := gate(t, l)
	s := long(state(), "1")
	s.Health.MarkDivergence, s.Health.MarkReference = d("100"), "the cross-venue median"
	wantApproved(t, g, buy("0.1", "70000"), s)
	sw := risk.NewSwitch()
	if trs := sw.Evaluate(l, s); len(trs) != 0 {
		t.Fatalf("at the limits: %+v", trs)
	}

	s.Health.MarkDivergence = d("100.000001")
	wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeMarkDivergence)
	wantApproved(t, g, sell("0.5", "70000"), s) // an exit is never blocked by a bad mark
	sw.Evaluate(l, s)
	if m := sw.ModeOf(risk.VenueScope("binance")); m != risk.NoNewRisk {
		t.Errorf("mark divergence: venue %s", m)
	}

	s.Health.MarkDivergence = d("1")
	sw.Evaluate(l, s)
	if sw.Effective("binance", "funding") != risk.Armed {
		t.Errorf("holds did not clear: %+v %+v", sw.Holds(risk.GlobalScope()), sw.Holds(risk.VenueScope("binance")))
	}
}

func TestOrdersPerIntentHaltsARunawayLoop(t *testing.T) {
	l := limits()
	l.Order.IntentRatio = &risk.IntentRatio{MaxOrdersPerIntent: d("3"), MinOrders: 7, Window: risk.Duration(time.Hour)}
	g := gate(t, l)
	s := state()
	at := func(minutes ...int) []time.Time {
		var out []time.Time
		for _, m := range minutes {
			out = append(out, now.Add(-time.Duration(m)*time.Minute))
		}
		return out
	}
	s.Orders.Intents = at(50, 30)
	// 5 sent, this would be the 6th: under the minimum, not judged.
	s.Orders.Recent = at(1, 2, 3, 4, 5)
	wantApproved(t, g, buy("0.1", "70000"), s)
	// 6 sent, the 7th makes 7 > 3 × 2.
	s.Orders.Recent = at(1, 2, 3, 4, 5, 6)
	r := wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeOrdersPerIntent)
	if !r.Threshold.Equal(d("6")) || !r.Observed.Equal(d("7")) {
		t.Errorf("refusal = %+v", r)
	}
	// A third intent allows 9.
	s.Orders.Intents = at(50, 30, 10)
	wantApproved(t, g, buy("0.1", "70000"), s)
	// Outside the window nothing counts.
	s.Orders.Intents = at(50, 30)
	s.Orders.Recent = at(61, 62, 63, 64, 65, 66, 67)
	wantApproved(t, g, buy("0.1", "70000"), s)
	// The ratio judges exits too: a loop of exits is still a loop.
	s = long(state(), "1")
	s.Orders.Intents = at(50)
	s.Orders.Recent = at(1, 2, 3, 4, 5, 6, 7)
	wantRefused(t, g, sell("0.1", "70000"), s, risk.CodeOrdersPerIntent)
	// Already over the ratio, the switch halts the strategy until a human looks.
	sw := risk.NewSwitch()
	sw.Evaluate(l, s)
	hs := sw.Holds(risk.StrategyScope("funding"))
	if len(hs) != 1 || hs[0].Cause != risk.CauseOrdersPerIntent || hs[0].Mode != risk.Halted || hs[0].Clearance != risk.ClearRearm {
		t.Fatalf("holds = %+v", hs)
	}
}

func TestCancelRate(t *testing.T) {
	l := limits()
	l.Order.CancelRate = &risk.RateLimit{MaxOrders: 2, Window: risk.Duration(time.Second)}
	g := gate(t, l)
	if r := g.CheckCancel(now, []time.Time{now.Add(-time.Second), now}); r != nil {
		t.Errorf("one cancel in the window: %+v", r)
	}
	r := g.CheckCancel(now, []time.Time{now.Add(-999 * time.Millisecond), now})
	if r == nil || r.Code != risk.CodeCancelRate || !r.Observed.Equal(d("3")) {
		t.Errorf("two in the window: %+v", r)
	}
}

func TestTheFirstDrawdownTierHalvesTheAllocation(t *testing.T) {
	l := limits()
	l.Strategy.DrawdownScale = &risk.DrawdownScale{At: d("0.05"), Factor: d("0.5")}
	l.Instrument.MaxPositionShare = dp("0.35") // 35000 of a 100000 allocation
	g := gate(t, l)
	s := state()
	st := s.Strategy
	st.HighWater, st.Equity = d("100000"), d("95000") // exactly 5% down
	if f := risk.AllocationScale(l, st); !f.Equal(d("1")) {
		t.Errorf("at 5%%: %s", f)
	}
	st.Equity = d("94999.99")
	if f := risk.AllocationScale(l, st); !f.Equal(d("0.5")) {
		t.Errorf("past 5%%: %s", f)
	}
	if f := risk.AllocationScale(limits(), st); !f.Equal(d("1")) {
		t.Errorf("tier off: %s", f)
	}
	s.Strategy.HighWater, s.Strategy.Equity = d("100000"), d("95000")
	wantApproved(t, g, buy("0.5", "70000"), s) // 35000 against 35000
	s.Strategy.Equity = d("94999.99")
	r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodePositionSize)
	if !r.Threshold.Equal(d("17500")) || !strings.Contains(r.Message, "scaled to 50000 by the drawdown tier") {
		t.Errorf("refusal = %+v", r)
	}
	wantApproved(t, g, buy("0.25", "70000"), s)
	// The daily loss limit keeps the full allocation: 2% of 100000.
	s.Strategy.DailyPnL = d("-2000")
	wantApproved(t, g, buy("0.25", "70000"), s)
	// The tier must sit below the stop.
	bad := l
	bad.Strategy.DrawdownScale = &risk.DrawdownScale{At: d("0.1"), Factor: d("0.5")}
	if err := bad.Validate(); err == nil {
		t.Error("a tier at the stop was accepted")
	}
}

// CushionScale against hand-computed values of (W − (1 − D)M) ÷ (D × W).
func TestCushionScaleClosedForm(t *testing.T) {
	l := limits()
	l.Account.DrawdownCushion = dp("0.2")
	for _, c := range []struct{ hw, eq, want string }{
		{"100", "100", "1"},
		{"100", "95", "0.789473684210"}, // 15 / 19, rounded down
		{"100", "90", "0.555555555555"}, // 10 / 18
		{"100", "80", "0"},
		{"100", "70", "0"},
		{"100", "120", "1"}, // above the mark: the mark is the equity
		{"0", "50", "1"},    // no mark known: no scaling
	} {
		a := risk.AccountState{HighWater: d(c.hw), Equity: d(c.eq)}
		if got := risk.CushionScale(l, a); !got.Equal(d(c.want)) {
			t.Errorf("M %s W %s: %s, want %s", c.hw, c.eq, got, c.want)
		}
	}
	if got := risk.CushionScale(limits(), risk.AccountState{HighWater: d("100"), Equity: d("50")}); !got.Equal(d("1")) {
		t.Errorf("cushion off: %s", got)
	}
}

// Grossman and Zhou's guarantee, checked by simulation: exposure kept at the
// cushion's cap, rebalanced each step, never lets wealth fall below the floor
// (1 − D) × the running maximum, as long as no single step's return is worse
// than −D ÷ leverage (with continuous rebalancing the bound is exact; with
// steps it needs that much of a gap). Seeded, so it is the same run each time.
func TestTheCushionKeepsDrawdownWithinItsBound(t *testing.T) {
	l := limits()
	l.Account.DrawdownCushion = dp("0.2")
	lev := d("3")
	l.Account.MaxGrossLeverage = &lev
	rng := rand.New(rand.NewPCG(19, 93))
	floor := d("0.8")
	worst := -0.2 / 3 // the largest one-step loss the guarantee allows
	closest := d("1")
	for path := 0; path < 60; path++ {
		w, m := d("1000000"), d("1000000")
		for step := 0; step < 200; step++ {
			scale := risk.CushionScale(l, risk.AccountState{HighWater: m, Equity: w})
			exposure := lev.Mul(w).Mul(scale)
			ret := worst*0.999 + rng.Float64()*(0.04-worst)
			r, err := decimal.FromFloat64(ret)
			if err != nil {
				t.Fatal(err)
			}
			w = w.Add(exposure.Mul(r))
			m = decimal.Max(m, w)
			if w.LessThan(floor.Mul(m)) {
				t.Fatalf("path %d step %d: wealth %s fell below the floor %s of the maximum %s", path, step, w, floor.Mul(m), m)
			}
			if ratio, _ := w.Quo(m, 6, decimal.ToZero); ratio.LessThan(closest) {
				closest = ratio
			}
		}
	}
	// The returns drift down, so the paths do press against the floor: the
	// bound is tested where it binds, not far above it.
	if closest.GreaterThan(d("0.81")) {
		t.Fatalf("the paths never came near the floor: closest %s", closest)
	}
}

func TestTheCushionCapsAccountGrossExposure(t *testing.T) {
	l := limits()
	l.Account.DrawdownCushion = dp("0.2")
	g := gate(t, l)
	s := state()
	s.Account.HighWater = d("600000") // equity 500000: cushion 20000, cap 300000
	s.Account.GrossExposure = d("265000")
	wantApproved(t, g, buy("0.5", "70000"), s) // exactly 300000
	s.Account.GrossExposure = d("265000.01")
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeAccountDrawdownCushion)
	// An order that shrinks gross exposure is new risk elsewhere but not here.
	s = long(s, "1")
	s.Account.GrossExposure = d("400000")
	s.Strategy.Position = d("0") // so the sale is not merely reducing the strategy
	if all := g.CheckAll(sell("0.5", "70000"), s); contains(codes(all), risk.CodeAccountDrawdownCushion) {
		t.Errorf("a shrinking order was refused by the cushion: %v", codes(all))
	}
	// Past the floor nothing new is allowed.
	s = state()
	s.Account.HighWater = d("700000") // 500000 is under 0.8 × 700000
	wantRefused(t, g, buy("0.001", "70000"), s, risk.CodeAccountDrawdownCushion)
	s.Account.HighWater = decimal.Zero
	if r := wantRefused(t, g, buy("0.001", "70000"), s, risk.CodeAccountDrawdownCushion); r.Detail != "no high-water mark" {
		t.Errorf("refusal = %+v", r)
	}
	bad := limits()
	bad.Account.DrawdownCushion = dp("0.2")
	bad.Account.MaxGrossLeverage = nil
	if err := bad.Validate(); err == nil {
		t.Error("a cushion without the gross cap it scales was accepted")
	}
}

func TestVenueCapitalIsAShareOfTheFund(t *testing.T) {
	g := gate(t, limits()) // max_capital_share 0.5
	s := state()
	s.Venue = risk.VenueState{Equity: d("1000000"), FundEquity: d("2000000")}
	wantApproved(t, g, buy("0.5", "70000"), s)
	s.Venue.Equity = d("1000000.01")
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeVenueCapital)
	wantApproved(t, g, sell("0.5", "70000"), long(s, "1")) // an exit is never stopped by it
	s.Venue = risk.VenueState{}
	if r := wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeVenueCapital); r.Detail != "no fund equity" {
		t.Errorf("refusal = %+v", r)
	}
	s.Venue = risk.VenueState{Equity: d("3"), FundEquity: d("2")}
	wantRefused(t, g, buy("0.5", "70000"), s, risk.CodeStateInvalid)
}

func TestRepeatedLosingExitsLockTheInstrumentUntilAHumanRearms(t *testing.T) {
	l := limits()
	l.Strategy.InstrumentLock = &risk.InstrumentLock{Losses: 3}
	sw := risk.NewSwitch()
	s := state()
	id := string(s.Spec.ID)
	s.Strategy.InstrumentLosses = 2
	if trs := sw.EvaluateInstrument(l, s); len(trs) != 0 {
		t.Fatalf("two losses locked: %+v", trs)
	}
	s.Strategy.InstrumentLosses = 3
	trs := sw.EvaluateInstrument(l, s)
	if len(trs) != 1 || trs[0].Scope != risk.InstrumentScope(id) || trs[0].To != risk.NoNewRisk || trs[0].Cause != risk.CauseInstrumentStopOuts {
		t.Fatalf("transitions = %+v", trs)
	}
	if sw.Effective("binance", "funding") != risk.Armed || sw.EffectiveFor("binance", "funding", id) != risk.NoNewRisk {
		t.Errorf("effective = %s / %s", sw.Effective("binance", "funding"), sw.EffectiveFor("binance", "funding", id))
	}
	if sw.EffectiveFor("binance", "funding", string(ethPerp().ID)) != risk.Armed {
		t.Error("the lock reached another instrument")
	}
	s.Kill = sw.EffectiveFor("binance", "funding", id)
	wantRefused(t, gate(t, l), buy("0.5", "70000"), s, risk.CodeKillNoNewRisk)
	wantApproved(t, gate(t, l), sell("0.5", "70000"), long(s, "1"))
	if sc := sw.Scopes(); len(sc) != 1 || sc[0] != risk.InstrumentScope(id) {
		t.Errorf("scopes = %+v", sc)
	}
	// The timer's Evaluate never lifts it.
	sw.Evaluate(l, state())
	if sw.EffectiveFor("binance", "funding", id) != risk.NoNewRisk {
		t.Error("the lock cleared by itself")
	}
	if _, err := sw.Rearm(risk.InstrumentScope(id), risk.Human("ops"), "looked at the stops", now); err != nil {
		t.Fatal(err)
	}
	if sw.EffectiveFor("binance", "funding", id) != risk.Armed {
		t.Error("a re-arm did not lift the lock")
	}
	// Off when unset.
	if trs := risk.NewSwitch().EvaluateInstrument(limits(), s); len(trs) != 0 {
		t.Errorf("lock off: %+v", trs)
	}
}

func TestAnInstrumentFlattenIsPlannedForThatInstrumentOnly(t *testing.T) {
	sw := risk.NewSwitch()
	btc, eth := perp(), ethPerp()
	if _, err := sw.Engage(risk.InstrumentScope(string(eth.ID)), risk.Flatten, risk.Human("ops"), "close ETH", now); err != nil {
		t.Fatal(err)
	}
	holdings := []risk.Holding{
		{Strategy: "funding", Spec: btc, Size: d("1"), Mark: d("70000"), Bid: d("69990"), Ask: d("70010"), QuoteRate: d("1")},
		{Strategy: "funding", Spec: eth, Size: d("-2"), Mark: d("2500"), Bid: d("2499"), Ask: d("2501"), QuoteRate: d("1")},
	}
	resting := []risk.Resting{
		{ClientID: "b1", Venue: "binance", Strategy: "funding", Instrument: btc.ID},
		{ClientID: "e1", Venue: "binance", Strategy: "funding", Instrument: eth.ID},
	}
	acts := sw.PlanAll(holdings, resting, gate(t, limits()).PlanParams("s"))
	if len(acts) != 2 || acts[0].Kind != risk.ActionCancel || acts[0].ClientID != "e1" || acts[1].Instrument != eth.ID || acts[1].Request.Side != order.Buy {
		t.Fatalf("plan = %+v", acts)
	}
	// With no instrument holds the plan is what it always was.
	if acts := risk.NewSwitch().PlanAll(holdings, resting, gate(t, limits()).PlanParams("s")); len(acts) != 0 {
		t.Errorf("armed plan = %+v", acts)
	}
}

func TestProvenanceIsStampedAndVerified(t *testing.T) {
	g, err := gate(t, limits()).WithProvenance("git:abc123", "cfg:0f1e")
	if err != nil {
		t.Fatal(err)
	}
	req := buy("0.5", "70000")
	a := wantApproved(t, g, req, state())
	if a.Build() != "git:abc123" || a.ConfigHash() != "cfg:0f1e" {
		t.Errorf("approval provenance = %q %q", a.Build(), a.ConfigHash())
	}
	data, _ := json.Marshal(a)
	if !strings.Contains(string(data), `"build":"git:abc123"`) || !strings.Contains(string(data), `"config_hash":"cfg:0f1e"`) {
		t.Errorf("record = %s", data)
	}
	if err := g.Verify(a, req, now); err != nil {
		t.Error(err)
	}
	other, _ := gate(t, limits()).WithProvenance("git:def456", "cfg:0f1e")
	if err := other.Verify(a, req, now); !errors.Is(err, risk.ErrBuildChanged) {
		t.Errorf("another build verified it: %v", err)
	}
	if err := gate(t, limits()).Verify(a, req, now); !errors.Is(err, risk.ErrBuildChanged) {
		t.Errorf("a gate without provenance verified it: %v", err)
	}
	if _, err := g.WithProvenance("", "x"); err == nil {
		t.Error("an empty build was accepted")
	}
	if _, err := g.WithProvenance("a b", "x"); err == nil {
		t.Error("a build with a space was accepted")
	}
	// A gate without provenance writes records as before.
	plain := wantApproved(t, gate(t, limits()), req, state())
	if data, _ := json.Marshal(plain); strings.Contains(string(data), "build") || strings.Contains(string(data), "config_hash") {
		t.Errorf("record without provenance = %s", data)
	}
}

func TestUpgradeLimitsAreValidated(t *testing.T) {
	for name, set := range map[string]func(*risk.Limits){
		"cancel rate with no orders": func(l *risk.Limits) { l.Order.CancelRate = &risk.RateLimit{Window: risk.Duration(time.Second)} },
		"intent ratio under one": func(l *risk.Limits) {
			l.Order.IntentRatio = &risk.IntentRatio{MaxOrdersPerIntent: d("0.5"), MinOrders: 1, Window: risk.Duration(time.Hour)}
		},
		"intent ratio without a window": func(l *risk.Limits) {
			l.Order.IntentRatio = &risk.IntentRatio{MaxOrdersPerIntent: d("4"), MinOrders: 1}
		},
		"depth bands reversed":  func(l *risk.Limits) { depthLimits(l); l.Instrument.Depth.NearBPS = d("60") },
		"depth share above one": func(l *risk.Limits) { depthLimits(l); l.Instrument.Depth.MaxOrderShare = d("1.1") },
		"depth floor of zero":   func(l *risk.Limits) { depthLimits(l); l.Instrument.Depth.MinDepthToVolume = decimal.Zero },
		"depth without an age":  func(l *risk.Limits) { depthLimits(l); l.Instrument.Depth.MaxAge = 0 },
		"tier factor of one": func(l *risk.Limits) {
			l.Strategy.DrawdownScale = &risk.DrawdownScale{At: d("0.05"), Factor: d("1")}
		},
		"lock at zero losses":     func(l *risk.Limits) { l.Strategy.InstrumentLock = &risk.InstrumentLock{} },
		"cushion above one":       func(l *risk.Limits) { l.Account.DrawdownCushion = dp("1.5") },
		"mark divergence of zero": func(l *risk.Limits) { l.State.MaxMarkDivergenceBPS = dp("0") },
	} {
		l := limits()
		set(&l)
		if err := l.Validate(); !errors.Is(err, risk.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// fullUpgrades are limits with every upgrade control set.
func fullUpgrades() risk.Limits {
	l := emergencyLimits()
	l.Order.CancelRate = &risk.RateLimit{MaxOrders: 20, Window: risk.Duration(time.Minute)}
	l.Order.IntentRatio = &risk.IntentRatio{MaxOrdersPerIntent: d("4"), MinOrders: 20, Window: risk.Duration(time.Hour)}
	depthLimits(&l)
	l.Strategy.DrawdownScale = &risk.DrawdownScale{At: d("0.05"), Factor: d("0.5")}
	l.Strategy.InstrumentLock = &risk.InstrumentLock{Losses: 3}
	l.Account.DrawdownCushion = dp("0.2")
	l.State.MaxMarkDivergenceBPS = dp("100")
	return l
}

func TestUpgradeLimitsRoundTripThroughTheStrictDecoder(t *testing.T) {
	cfg := risk.DefaultConfig("limits-upgrades", "USD")
	cfg.Defaults = fullUpgrades()
	cfg.Venues = map[string]json.RawMessage{"binance": json.RawMessage(`{"order": {"emergency": {"collar_bps": "500", "rate": {"max_orders": 5, "window": "1s"}}}}`)}
	cfg.Accounts = map[string]json.RawMessage{"main": json.RawMessage(`{}`)}
	cfg.Strategies = map[string]json.RawMessage{"funding": json.RawMessage(`{"strategy": {"instrument_lock": {"losses": 4}}}`)}
	data, err := cfg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := risk.Decode(data)
	if err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	l, err := back.Resolve(risk.Selector{Venue: "binance", Account: "main", Strategy: "funding"})
	if err != nil {
		t.Fatal(err)
	}
	if !l.Order.Emergency.CollarBPS.Equal(d("500")) || l.Order.Emergency.Rate.MaxOrders != 5 ||
		l.Strategy.InstrumentLock.Losses != 4 || !l.Instrument.Depth.FarBPS.Equal(d("50")) {
		t.Errorf("resolved = %+v", l)
	}
	// The defaults the overrides did not touch are unchanged by the merge.
	if !cfg.Defaults.Order.Emergency.CollarBPS.Equal(d("300")) {
		t.Error("an override reached the defaults")
	}

	// A present optional block must be complete: a missing field is not a
	// silent zero.
	for name, c := range map[string]struct {
		path []string
		key  string
	}{
		"emergency without its rate": {[]string{"defaults", "order", "emergency"}, "rate"},
		"depth without its age":      {[]string{"defaults", "instrument", "depth"}, "max_age"},
	} {
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		cur := m
		for _, k := range c.path {
			cur = cur[k].(map[string]any)
		}
		delete(cur, c.key)
		bad, _ := json.Marshal(m)
		_, err := risk.Decode(bad)
		if !errors.Is(err, risk.ErrInvalidConfig) || !strings.Contains(err.Error(), c.key+": missing") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

// With every upgrade control on and every condition broken, CheckAll lists
// the new checks in the places the package documentation gives them, and
// Codes() lists them in the same order.
func TestUpgradeChecksTakeTheirDocumentedPlaces(t *testing.T) {
	req, s := everythingWrong()
	l := fullUpgrades()
	l.Order.MaxNotional = dp("50000")
	s.Health.MarkDivergence = d("150")
	for i := 0; i < 20; i++ {
		s.Orders.Recent = append(s.Orders.Recent, now.Add(-time.Duration(i+1)*time.Minute))
	}
	s.Orders.Intents = []time.Time{now.Add(-time.Minute)}
	s.Depth = deepBook()
	s.Depth.AskNear = d("2")
	s.Depth.BidNear, s.Depth.BidFar = d("0.001"), d("0.001")
	s.Account.HighWater = d("700000")
	want := []risk.Code{
		risk.CodeKillNoNewRisk, risk.CodeReduceOnlyViolation,
		risk.CodeDisconnected, risk.CodeReconciliationBreak, risk.CodeDataStale, risk.CodeClockSkew, risk.CodeRegimeCrisis,
		risk.CodeMarkDivergence,
		risk.CodeOrderNotionalCap, risk.CodePriceCollar, risk.CodeOrderRate, risk.CodeOrdersPerIntent, risk.CodeOpenOrders,
		risk.CodePositionSize, risk.CodeLiquidityShare, risk.CodeBookDepth, risk.CodeDepthFloor,
		risk.CodeStrategyDailyLoss, risk.CodeStrategyDrawdown, risk.CodeStrategyLosingStreak, risk.CodeStrategyGrossExposure,
		risk.CodeAccountDailyLoss, risk.CodeAccountMarginUse,
		risk.CodeAccountGrossLeverage, risk.CodeAccountDrawdownCushion, risk.CodeAccountNetLeverage,
		risk.CodeVenueCapital,
	}
	if got := codes(gate(t, l).CheckAll(req, s)); !slices.Equal(got, want) {
		t.Fatalf("CheckAll order\n got %v\nwant %v", got, want)
	}
	all := risk.Codes()
	last := -1
	for _, c := range want {
		i := slices.Index(all, c)
		if c == risk.CodeKillNoNewRisk {
			i = slices.Index(all, risk.CodeKillHalted)
		}
		if i < last {
			t.Errorf("%s is out of order in Codes()", c)
		}
		last = i
	}
}
