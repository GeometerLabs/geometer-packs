// From dedun/core/risk/plan_test.go, 5 Dec 2026; changes: module path renamed.

package risk_test

import (
	"slices"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

func deribitPerp() instrument.Spec { return inversePerp() }

// book is a desk with positions on two venues and orders resting.
func book() ([]risk.Holding, []risk.Resting) {
	call := option("72500", instrument.Call)
	holdings := []risk.Holding{
		{Strategy: "funding", Spec: perp(), Size: d("2.5"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70000.1"), QuoteRate: d("1")},
		{Strategy: "funding", Spec: ethPerp(), Size: d("-10"), Mark: d("3500"), Bid: d("3499.95"), Ask: d("3500.05"), QuoteRate: d("1")},
		{Strategy: "vol", Spec: call, Size: d("1"), Mark: d("2000"), Bid: d("1995"), Ask: d("2005"), Index: d("70000"), QuoteRate: d("1")},
		{Strategy: "funding", Spec: deribitPerp(), Size: d("20000"), Mark: d("70000"), Bid: d("69999.5"), Ask: d("70000.5"), QuoteRate: d("1")},
		{Strategy: "funding", Spec: ethPerp(), Size: d("0"), Mark: d("3500"), Bid: d("3499.95"), Ask: d("3500.05"), QuoteRate: d("1")}, // flat: nothing to do
	}
	resting := []risk.Resting{
		{ClientID: "open-1", Venue: "binance", Strategy: "funding", Instrument: perp().ID},
		{ClientID: "exit-1", Venue: "binance", Strategy: "funding", Instrument: perp().ID, ReduceOnly: true},
		{ClientID: "open-2", Venue: "binance", Strategy: "vol", Instrument: call.ID},
		{ClientID: "open-3", Venue: "deribit", Strategy: "funding", Instrument: deribitPerp().ID},
	}
	return holdings, resting
}

func planParams() risk.PlanParams {
	return risk.PlanParams{Seed: "round-1", CollarBPS: d("50")}
}

func ids(as []risk.Action, kind risk.ActionKind) []string {
	var out []string
	for _, a := range as {
		if a.Kind == kind {
			if kind == risk.ActionCancel {
				out = append(out, string(a.ClientID))
			} else {
				out = append(out, string(a.Request.ClientID))
			}
		}
	}
	return out
}

func TestPlanForEachMode(t *testing.T) {
	holdings, resting := book()
	for _, m := range []risk.Mode{risk.Armed, risk.NoNewRisk, risk.CancelAll, risk.Halted, risk.Flatten} {
		t.Run(string(m), func(t *testing.T) {
			actions := risk.Plan(m, holdings, resting, planParams())
			// Cancels come before placements.
			seenPlace := false
			for _, a := range actions {
				if a.Kind == risk.ActionPlace {
					seenPlace = true
				} else if seenPlace {
					t.Fatal("a cancel after a placement")
				}
				if a.Reason != string(m) {
					t.Errorf("reason = %q", a.Reason)
				}
			}
			switch m {
			case risk.Armed, risk.NoNewRisk:
				if len(actions) != 0 {
					t.Errorf("actions = %+v", actions)
				}
			case risk.CancelAll:
				// Risk-adding orders are cancelled; the reduce-only exit stays.
				if got := ids(actions, risk.ActionCancel); !slices.Equal(got, []string{"open-1", "open-2", "open-3"}) || len(ids(actions, risk.ActionPlace)) != 0 {
					t.Errorf("actions = %+v", actions)
				}
			case risk.Halted:
				// Everything is cancelled and nothing is placed.
				if got := ids(actions, risk.ActionCancel); !slices.Equal(got, []string{"exit-1", "open-1", "open-2", "open-3"}) || len(ids(actions, risk.ActionPlace)) != 0 {
					t.Errorf("actions = %+v", actions)
				}
			case risk.Flatten:
				if got := ids(actions, risk.ActionCancel); !slices.Equal(got, []string{"exit-1", "open-1", "open-2", "open-3"}) {
					t.Errorf("cancels = %v", got)
				}
				if got := len(ids(actions, risk.ActionPlace)); got != 4 {
					t.Errorf("%d placements for 4 open positions", got)
				}
			}
			golden(t, "plan_"+string(m), actions)
		})
	}
}

func TestPlanIsDeterministic(t *testing.T) {
	holdings, resting := book()
	first := risk.Plan(risk.Flatten, holdings, resting, planParams())
	// The input order does not matter.
	slices.Reverse(holdings)
	slices.Reverse(resting)
	second := risk.Plan(risk.Flatten, holdings, resting, planParams())
	if len(first) != len(second) {
		t.Fatalf("%d actions, then %d", len(first), len(second))
	}
	for i := range first {
		a, b := first[i], second[i]
		if a.Kind != b.Kind || a.ClientID != b.ClientID || a.Instrument != b.Instrument || (a.Request == nil) != (b.Request == nil) {
			t.Fatalf("action %d differs: %+v vs %+v", i, a, b)
		}
		if a.Request != nil && (a.Request.ClientID != b.Request.ClientID || !a.Request.Price.Equal(b.Request.Price) || !a.Request.Size.Equal(b.Request.Size)) {
			t.Fatalf("request %d differs: %+v vs %+v", i, a.Request, b.Request)
		}
	}
	// A new round makes new orders, never a duplicate of the last.
	p := planParams()
	p.Seed = "round-2"
	third := risk.Plan(risk.Flatten, holdings, resting, p)
	for _, id := range ids(third, risk.ActionPlace) {
		if slices.Contains(ids(first, risk.ActionPlace), id) {
			t.Errorf("client ID %s repeats across rounds", id)
		}
	}
}

func TestFlattenRequestsAreReduceOnlyAndValid(t *testing.T) {
	holdings, resting := book()
	actions := risk.Plan(risk.Flatten, holdings, resting, planParams())
	specs := map[instrument.ID]instrument.Spec{}
	for _, h := range holdings {
		specs[h.Spec.ID] = h.Spec
	}
	seen := map[order.ClientID]bool{}
	for _, a := range actions {
		if a.Kind != risk.ActionPlace {
			continue
		}
		r := *a.Request
		if !r.ReduceOnly || r.TimeInForce != order.ImmediateOrCancel || r.Type != order.Limit || r.PostOnly {
			t.Errorf("request = %+v", r)
		}
		if err := r.ClientID.Validate(); err != nil || len(r.ClientID) > 36 {
			t.Errorf("client ID %q: %v", r.ClientID, err)
		}
		if seen[r.ClientID] {
			t.Errorf("client ID %s is used twice", r.ClientID)
		}
		seen[r.ClientID] = true
		if err := r.Validate(specs[r.Instrument]); err != nil {
			t.Errorf("request does not validate against its spec: %v", err)
		}
		if a.Instrument != r.Instrument {
			t.Errorf("action instrument %s, request instrument %s", a.Instrument, r.Instrument)
		}
	}
}

// stateFor builds the State a gate would see for a holding, in a given kill
// mode, with the strategy and the account both holding the position.
func stateFor(h risk.Holding, mode risk.Mode) risk.State {
	s := state()
	s.Spec = h.Spec
	s.Mark = h.Mark
	s.Index = h.Index
	if h.Spec.Kind != instrument.Option {
		s.Index = h.Mark
	}
	s.Volume24h = d("1000000000")
	s.Strategy.Name = h.Strategy
	s.Strategy.Position, s.Account.Position = h.Size, h.Size
	s.Kill = mode
	// A desk in the worst shape: only reducing orders may pass.
	s.Health.Reconciliation = risk.ReconBroken
	s.Health.Regime = risk.RegimeCrisis
	return s
}

func TestEveryFlattenRequestPassesTheGateInFlattenMode(t *testing.T) {
	holdings, resting := book()
	l := limits()
	l.Order.MaxNotional = dp("100000")
	g := gate(t, l)

	byInstrument := map[instrument.ID]risk.Holding{}
	for _, h := range holdings {
		if !h.Size.IsZero() {
			byInstrument[h.Spec.ID] = h
		}
	}
	// Planning with the gate's own parameters keeps every order inside its
	// collar and notional cap: a position worth 175000 is cut into orders of at
	// most 100000.
	actions := risk.Plan(risk.Flatten, holdings, resting, g.PlanParams("round-1"))
	n := 0
	for _, a := range actions {
		if a.Kind != risk.ActionPlace {
			continue
		}
		n++
		h := byInstrument[a.Instrument]
		s := stateFor(h, risk.Flatten)
		ap := wantApproved(t, g, *a.Request, s)
		if !ap.Reducing() {
			t.Errorf("%s: the approval is not reducing", a.Instrument)
		}
		// The order manager would submit exactly this request.
		if err := g.Verify(ap, ap.Request(), s.Now); err != nil {
			t.Errorf("Verify: %v", err)
		}
	}
	if n == 0 {
		t.Fatal("no placements to check")
	}

	// And not in Halted: nothing is approved there, so Plan places nothing.
	if got := len(ids(risk.Plan(risk.Halted, holdings, resting, planParams()), risk.ActionPlace)); got != 0 {
		t.Errorf("Halted placed %d orders", got)
	}
	for _, a := range actions {
		if a.Kind == risk.ActionPlace {
			wantRefused(t, g, *a.Request, stateFor(byInstrument[a.Instrument], risk.Halted), risk.CodeKillHalted)
			break
		}
	}
}

func TestFlattenPriceIsTheTouchWithinTheCollar(t *testing.T) {
	g := gate(t, limits())
	cases := []struct {
		name  string
		hold  risk.Holding
		price string // empty: a market order
		typ   order.Type
	}{
		{"long sells at the bid", risk.Holding{Spec: perp(), Size: d("0.5"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70000.1")}, "69999.9", order.Limit},
		{"short buys at the ask", risk.Holding{Spec: perp(), Size: d("-0.5"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70000.1")}, "70000.1", order.Limit},
		{"a bid beyond the collar is clamped up to its edge", risk.Holding{Spec: perp(), Size: d("0.5"), Mark: d("70000.3"), Bid: d("69000"), Ask: d("70000.4")}, "69650.3", order.Limit},
		{"an ask beyond the collar is clamped down to its edge", risk.Holding{Spec: perp(), Size: d("-0.5"), Mark: d("70000.3"), Bid: d("69999.9"), Ask: d("71000")}, "70350.3", order.Limit},
		{"a sell rounds up to the tick", risk.Holding{Spec: perp(), Size: d("0.5"), Mark: d("70000"), Bid: d("69650.04"), Ask: d("70000.1")}, "69650.1", order.Limit},
		{"a buy rounds down to the tick", risk.Holding{Spec: perp(), Size: d("-0.5"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70349.96")}, "70349.9", order.Limit},
		{"no bid: the low edge", risk.Holding{Spec: perp(), Size: d("0.5"), Mark: d("70000"), Ask: d("70000.1")}, "69650", order.Limit},
		{"no ask: the high edge", risk.Holding{Spec: perp(), Size: d("-0.5"), Mark: d("70000"), Bid: d("69999.9")}, "70350", order.Limit},
		{"a bid above the collar is clamped down", risk.Holding{Spec: perp(), Size: d("0.5"), Mark: d("70000"), Bid: d("71000"), Ask: d("71001")}, "70350", order.Limit},
		{"no mark: the touch as it is", risk.Holding{Spec: perp(), Size: d("0.5"), Bid: d("69999.9")}, "69999.9", order.Limit},
		{"no mark and no touch: a market order", risk.Holding{Spec: perp(), Size: d("0.5")}, "", order.Market},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.hold.QuoteRate = d("1")
			actions := risk.Plan(risk.Flatten, []risk.Holding{c.hold}, nil, planParams())
			if len(actions) != 1 || actions[0].Request == nil {
				t.Fatalf("actions = %+v", actions)
			}
			r := actions[0].Request
			if r.Type != c.typ {
				t.Fatalf("type = %s, want %s", r.Type, c.typ)
			}
			if c.price != "" && !r.Price.Equal(d(c.price)) {
				t.Errorf("price = %s, want %s", r.Price, c.price)
			}
			if c.hold.Mark.IsPositive() {
				// Inside the collar the gate enforces, always.
				s := stateFor(risk.Holding{Spec: c.hold.Spec, Size: c.hold.Size, Mark: c.hold.Mark, Strategy: "funding"}, risk.Flatten)
				wantApproved(t, g, *r, s)
			}
		})
	}
}

func TestLargePositionsAreSplitToFitTheVenueAndTheCap(t *testing.T) {
	// By the notional cap: 25 BTC is 1.75 million; 50000 buys 0.714 BTC at a time.
	h := risk.Holding{Strategy: "funding", Spec: perp(), Size: d("25"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70000.1"), QuoteRate: d("1")}
	p := planParams()
	p.MaxOrderNotional = dp("50000")
	actions := risk.Plan(risk.Flatten, []risk.Holding{h}, nil, p)

	total := decimal.Zero
	seen := map[order.ClientID]bool{}
	g := gate(t, limits())
	for _, a := range actions {
		r := *a.Request
		total = total.Add(r.Size)
		if seen[r.ClientID] {
			t.Errorf("client ID %s is used twice", r.ClientID)
		}
		seen[r.ClientID] = true
		if notional := r.Size.Mul(r.Price); notional.GreaterThan(d("50000")) {
			t.Errorf("%s: notional %s is over the cap", r.ClientID, notional)
		}
		wantApproved(t, g, r, stateFor(h, risk.Flatten))
	}
	if !total.Equal(d("25")) {
		t.Errorf("the orders flatten %s of 25", total)
	}
	if len(actions) != 36 {
		t.Errorf("%d orders, want 36 (35 of 0.714 and the remainder)", len(actions))
	}

	// By the venue's maximum quantity (perp: 1000 BTC); no cap given.
	big := risk.Holding{Strategy: "funding", Spec: perp(), Size: d("-2500"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70000.1"), QuoteRate: d("1")}
	actions = risk.Plan(risk.Flatten, []risk.Holding{big}, nil, planParams())
	var sizes []string
	for _, a := range actions {
		sizes = append(sizes, a.Request.Size.String())
		if a.Request.Side != order.Buy {
			t.Errorf("a short is closed by buying, got %s", a.Request.Side)
		}
	}
	if !slices.Equal(sizes, []string{"1000", "1000", "500"}) {
		t.Errorf("sizes = %v", sizes)
	}

	// A cap too small for one lot still sends the smallest order the venue takes.
	tiny := risk.Holding{Strategy: "funding", Spec: perp(), Size: d("0.01"), Mark: d("70000"), Bid: d("69999.9"), Ask: d("70000.1"), QuoteRate: d("1")}
	p.MaxOrderNotional = dp("10")
	actions = risk.Plan(risk.Flatten, []risk.Holding{tiny}, nil, p)
	if len(actions) != 10 || !actions[0].Request.Size.Equal(d("0.001")) {
		t.Errorf("tiny: %d orders, first %+v", len(actions), actions[0].Request)
	}
}

func TestPlanAllUsesEachScopesEffectiveMode(t *testing.T) {
	holdings, resting := book()
	sw := risk.NewSwitch()
	mustEngage := func(sc risk.Scope, m risk.Mode) {
		t.Helper()
		if _, err := sw.Engage(sc, m, alice, "test", now); err != nil {
			t.Fatal(err)
		}
	}
	mustEngage(risk.VenueScope("binance"), risk.Flatten)
	mustEngage(risk.StrategyScope("vol"), risk.CancelAll)

	actions := sw.PlanAll(holdings, resting, planParams())
	// binance/funding and binance/vol are both Flatten (the venue's is stricter
	// than the strategy's CancelAll); deribit/funding is Armed.
	if got := ids(actions, risk.ActionCancel); !slices.Equal(got, []string{"exit-1", "open-1", "open-2"}) {
		t.Errorf("cancels = %v", got)
	}
	placed := map[instrument.ID]bool{}
	for _, a := range actions {
		if a.Kind == risk.ActionPlace {
			placed[a.Instrument] = true
		}
	}
	if !placed[perp().ID] || !placed[ethPerp().ID] || !placed[option("72500", instrument.Call).ID] || placed[deribitPerp().ID] {
		t.Errorf("placed %v", placed)
	}
	// All cancels precede all placements.
	seenPlace := false
	for _, a := range actions {
		if a.Kind == risk.ActionPlace {
			seenPlace = true
		} else if seenPlace {
			t.Fatal("a cancel after a placement")
		}
	}

	// A global CancelAll with the venue still Flatten: each scope keeps its own.
	sw = risk.NewSwitch()
	mustEngage(risk.GlobalScope(), risk.CancelAll)
	mustEngage(risk.VenueScope("deribit"), risk.Halted)
	actions = sw.PlanAll(holdings, resting, planParams())
	if got := ids(actions, risk.ActionCancel); !slices.Equal(got, []string{"open-1", "open-2", "open-3"}) {
		t.Errorf("cancels = %v", got) // the exit stays on binance; deribit is halted, so its open-3 goes too
	}
	if len(ids(actions, risk.ActionPlace)) != 0 {
		t.Errorf("no placements without a flatten: %+v", actions)
	}
	golden(t, "plan_all_mixed", actions)
}

func TestPlanForUnknownOrArmedModesDoesNothing(t *testing.T) {
	holdings, resting := book()
	for _, m := range []risk.Mode{risk.Armed, "", "panic"} {
		if got := risk.Plan(m, holdings, resting, planParams()); len(got) != 0 {
			t.Errorf("Plan(%q) = %+v", m, got)
		}
	}
	if got := risk.Plan(risk.Flatten, nil, nil, planParams()); len(got) != 0 {
		t.Errorf("an empty book: %+v", got)
	}
}
