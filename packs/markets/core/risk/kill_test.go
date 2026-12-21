// From dedun/core/risk/kill_test.go, 5 Dec 2026; changes: module path renamed; removed liquidation distance kill test cases.

package risk_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

var (
	alice = risk.Human("alice")
	bot   = risk.System("risk-engine")
)

func at(sec int) time.Time { return now.Add(time.Duration(sec) * time.Second) }

func TestModesAreOrderedByHowMuchTheyIntervene(t *testing.T) {
	want := []risk.Mode{risk.Armed, risk.NoNewRisk, risk.CancelAll, risk.Flatten, risk.Halted}
	if got := risk.Modes(); !slices.Equal(got, want) {
		t.Fatalf("Modes() = %v", got)
	}
	for i, m := range want {
		if m.Rank() != i || !m.Valid() {
			t.Errorf("%s: rank %d, valid %v", m, m.Rank(), m.Valid())
		}
		for j, o := range want {
			wantStricter := m
			if j > i {
				wantStricter = o
			}
			if got := risk.Stricter(m, o); got != wantStricter {
				t.Errorf("Stricter(%s, %s) = %s", m, o, got)
			}
		}
	}
	if risk.Mode("").Valid() || risk.Mode("panic").Valid() || risk.Mode("").Rank() != -1 {
		t.Error("an undefined mode is valid")
	}
}

func TestTheStrictestScopeWins(t *testing.T) {
	sw := risk.NewSwitch()
	mustEngage := func(sc risk.Scope, m risk.Mode) {
		t.Helper()
		if _, err := sw.Engage(sc, m, alice, "test", now); err != nil {
			t.Fatal(err)
		}
	}
	if got := sw.Effective("binance", "funding"); got != risk.Armed {
		t.Fatalf("a new switch is %s", got)
	}

	mustEngage(risk.GlobalScope(), risk.NoNewRisk)
	mustEngage(risk.VenueScope("binance"), risk.CancelAll)
	mustEngage(risk.StrategyScope("vol"), risk.NoNewRisk)

	for _, c := range []struct {
		venue, strategy string
		want            risk.Mode
	}{
		{"binance", "funding", risk.CancelAll}, // the venue over the global
		{"binance", "vol", risk.CancelAll},
		{"deribit", "funding", risk.NoNewRisk}, // only the global
		{"deribit", "vol", risk.NoNewRisk},
	} {
		if got := sw.Effective(c.venue, c.strategy); got != c.want {
			t.Errorf("Effective(%s, %s) = %s, want %s", c.venue, c.strategy, got, c.want)
		}
	}

	mustEngage(risk.StrategyScope("vol"), risk.Halted)
	if got := sw.Effective("deribit", "vol"); got != risk.Halted {
		t.Errorf("strategy halt = %s", got)
	}
	if got := sw.Effective("deribit", "funding"); got != risk.NoNewRisk {
		t.Errorf("another strategy = %s", got)
	}
	// A global flatten reaches every strategy that is not halted; a halted one
	// stays hands-off.
	mustEngage(risk.GlobalScope(), risk.Flatten)
	if got := sw.Effective("binance", "funding"); got != risk.Flatten {
		t.Errorf("a global flatten must reach funding, got %s", got)
	}
	if got := sw.Effective("binance", "vol"); got != risk.Halted {
		t.Errorf("a halted strategy stays halted under a flatten, got %s", got)
	}
	// ... and the engaged mode of a scope is replaced by a later engage.
	mustEngage(risk.GlobalScope(), risk.NoNewRisk)
	if got := sw.Effective("deribit", "funding"); got != risk.NoNewRisk {
		t.Errorf("after replacing the global hold: %s", got)
	}
}

func TestOnlyAHumanEngagesAndRearms(t *testing.T) {
	sw := risk.NewSwitch()
	sc := risk.StrategyScope("funding")

	for name, c := range map[string]struct {
		by     risk.Actor
		reason string
		want   error
	}{
		"system actor": {bot, "because", risk.ErrHumanRequired},
		"no ID":        {risk.Human(""), "because", risk.ErrHumanRequired},
		"blank ID":     {risk.Human("  "), "because", risk.ErrHumanRequired},
		"no kind":      {risk.Actor{ID: "alice"}, "because", risk.ErrHumanRequired},
		"no reason":    {alice, "", risk.ErrReasonRequired},
		"blank reason": {alice, "  ", risk.ErrReasonRequired},
	} {
		if _, err := sw.Engage(sc, risk.NoNewRisk, c.by, c.reason, now); !errors.Is(err, c.want) {
			t.Errorf("Engage by %s: %v, want %v", name, err, c.want)
		}
	}
	if sw.ModeOf(sc) != risk.Armed || len(sw.Log()) != 0 {
		t.Fatal("a refused command changed the switch")
	}

	if _, err := sw.Engage(sc, risk.Halted, alice, "console button", at(1)); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		by     risk.Actor
		reason string
		want   error
	}{
		"system actor": {bot, "all clear", risk.ErrHumanRequired},
		"no ID":        {risk.Human(""), "all clear", risk.ErrHumanRequired},
		"no reason":    {alice, "", risk.ErrReasonRequired},
	} {
		if _, err := sw.Rearm(sc, c.by, c.reason, at(2)); !errors.Is(err, c.want) {
			t.Errorf("Rearm by %s: %v, want %v", name, err, c.want)
		}
		if sw.ModeOf(sc) != risk.Halted {
			t.Fatalf("a refused Rearm by %s lifted the halt", name)
		}
	}

	trs, err := sw.Rearm(sc, alice, "positions checked", at(3))
	if err != nil || len(trs) != 1 {
		t.Fatalf("Rearm = %v, %v", trs, err)
	}
	if tr := trs[0]; tr.Actor != alice || tr.Reason != "positions checked" || tr.From != risk.Halted || tr.To != risk.Armed || tr.Event != risk.EventRearm {
		t.Errorf("transition = %+v", tr)
	}
	if sw.ModeOf(sc) != risk.Armed {
		t.Error("the human re-arm did not re-arm")
	}
}

func TestEngageValidatesItsArguments(t *testing.T) {
	sw := risk.NewSwitch()
	for name, c := range map[string]struct {
		sc   risk.Scope
		mode risk.Mode
	}{
		"armed (use Rearm)":  {risk.GlobalScope(), risk.Armed},
		"unknown mode":       {risk.GlobalScope(), "panic"},
		"unnamed venue":      {risk.VenueScope(""), risk.NoNewRisk},
		"named global":       {risk.Scope{Kind: risk.ScopeGlobal, Name: "x"}, risk.NoNewRisk},
		"unknown scope kind": {risk.Scope{Kind: "region", Name: "eu"}, risk.NoNewRisk},
	} {
		if _, err := sw.Engage(c.sc, c.mode, alice, "test", now); !errors.Is(err, risk.ErrInvalidCommand) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRearmWithNothingToLiftIsAnError(t *testing.T) {
	sw := risk.NewSwitch()
	if _, err := sw.Rearm(risk.GlobalScope(), alice, "just in case", now); !errors.Is(err, risk.ErrNothingToClear) {
		t.Errorf("err = %v", err)
	}
	if _, err := sw.Rearm(risk.Scope{Kind: "region"}, alice, "x", now); !errors.Is(err, risk.ErrInvalidCommand) {
		t.Errorf("bad scope: %v", err)
	}
}

// ---- Automatic triggers -----------------------------------------------------------

func evaluate(t *testing.T, sw *risk.Switch, s risk.State) []risk.Transition {
	t.Helper()
	return sw.Evaluate(limits(), s)
}

func causes(trs []risk.Transition) []risk.Cause {
	out := make([]risk.Cause, 0, len(trs))
	for _, tr := range trs {
		out = append(out, tr.Cause)
	}
	return out
}

func TestStrategyLossHaltsTheStrategyAndRequestsDemotion(t *testing.T) {
	for name, breach := range map[string]struct {
		set   func(*risk.State)
		cause risk.Cause
	}{
		"daily loss": {func(s *risk.State) { s.Strategy.DailyPnL = d("-2000.01") }, risk.CauseStrategyDailyLoss},
		"drawdown":   {func(s *risk.State) { s.Strategy.Equity = d("89999.99") }, risk.CauseStrategyDrawdown},
	} {
		t.Run(name, func(t *testing.T) {
			sw := risk.NewSwitch()
			s := state()
			// At the limit nothing happens.
			if trs := evaluate(t, sw, s); len(trs) != 0 {
				t.Fatalf("a healthy state made transitions: %+v", trs)
			}

			breach.set(&s)
			trs := evaluate(t, sw, s)
			if len(trs) != 1 {
				t.Fatalf("transitions = %+v", trs)
			}
			tr := trs[0]
			if tr.Scope != risk.StrategyScope("funding") || tr.Cause != breach.cause || tr.From != risk.Armed || tr.To != risk.Halted ||
				tr.Event != risk.EventTrip || !tr.Demote || tr.Actor != bot || tr.Reason == "" {
				t.Errorf("transition = %+v", tr)
			}
			if !sw.DemotionRequested("funding") || sw.DemotionRequested("vol") {
				t.Error("the demotion request is not on the right strategy")
			}
			if sw.Effective("binance", "funding") != risk.Halted || sw.Effective("binance", "vol") != risk.Armed {
				t.Error("only the breaching strategy halts")
			}

			// Evaluating again changes nothing: the trip is idempotent.
			if trs := evaluate(t, sw, s); len(trs) != 0 {
				t.Errorf("a second evaluation made transitions: %+v", trs)
			}
			// The loss "recovers": a halt does not lift itself.
			if trs := evaluate(t, sw, state()); len(trs) != 0 {
				t.Errorf("the recovery lifted something: %+v", trs)
			}
			if sw.Effective("binance", "funding") != risk.Halted {
				t.Fatal("a halt cleared without a human")
			}
			// Nobody but a human re-arm lifts it.
			if _, err := sw.Resolve(risk.StrategyScope("funding"), breach.cause, alice, "ok", at(1)); !errors.Is(err, risk.ErrNothingToClear) {
				t.Errorf("Resolve lifted a trip: %v", err)
			}
			if _, err := sw.Rearm(risk.StrategyScope("funding"), bot, "ok", at(1)); !errors.Is(err, risk.ErrHumanRequired) {
				t.Errorf("a system re-arm: %v", err)
			}
			if _, err := sw.Rearm(risk.StrategyScope("funding"), alice, "reviewed", at(1)); err != nil {
				t.Fatal(err)
			}
			if sw.Effective("binance", "funding") != risk.Armed || sw.DemotionRequested("funding") {
				t.Error("the human re-arm did not clear the halt")
			}
		})
	}
}

func TestAccountBreachesFlattenEverythingUntilAHumanRearms(t *testing.T) {
	for name, breach := range map[string]struct {
		set   func(*risk.State)
		cause risk.Cause
	}{
		"daily loss": {func(s *risk.State) { s.Account.DailyPnL = d("-15000.01") }, risk.CauseAccountDailyLoss},
		"margin use": {func(s *risk.State) { s.Account.MarginUsed = d("175000.01") }, risk.CauseAccountMarginUse},
	} {
		t.Run(name, func(t *testing.T) {
			sw := risk.NewSwitch()
			s := state()
			// Exactly on the limits does nothing.
			s.Account.DailyPnL = d("-15000")
			s.Account.MarginUsed = d("175000")
			if trs := evaluate(t, sw, s); len(trs) != 0 {
				t.Fatalf("on the limits: %+v", trs)
			}

			s = state()
			breach.set(&s)
			trs := evaluate(t, sw, s)
			if len(trs) != 1 || trs[0].Scope != risk.GlobalScope() || trs[0].To != risk.Flatten || trs[0].Cause != breach.cause || trs[0].Demote {
				t.Fatalf("transitions = %+v", trs)
			}
			// It reaches every venue and strategy.
			for _, v := range []string{"binance", "deribit"} {
				for _, st := range []string{"funding", "vol"} {
					if got := sw.Effective(v, st); got != risk.Flatten {
						t.Errorf("Effective(%s, %s) = %s", v, st, got)
					}
				}
			}
			// It stays when the number recovers.
			evaluate(t, sw, state())
			if sw.Effective("binance", "funding") != risk.Flatten {
				t.Fatal("a flatten cleared without a human")
			}
			if _, err := sw.Rearm(risk.GlobalScope(), alice, "reviewed", at(1)); err != nil {
				t.Fatal(err)
			}
			if sw.Effective("binance", "funding") != risk.Armed {
				t.Error("not re-armed")
			}
		})
	}
}

func TestReArmingWhileTheBreachPersistsTripsAgain(t *testing.T) {
	sw := risk.NewSwitch()
	s := state()
	s.Strategy.DailyPnL = d("-2500")
	evaluate(t, sw, s)
	if _, err := sw.Rearm(risk.StrategyScope("funding"), alice, "I know", at(1)); err != nil {
		t.Fatal(err)
	}
	if sw.Effective("binance", "funding") != risk.Armed {
		t.Fatal("not re-armed")
	}
	trs := evaluate(t, sw, s)
	if len(trs) != 1 || trs[0].To != risk.Halted {
		t.Fatalf("a still-breached limit did not trip again: %+v", trs)
	}
}

func TestStateChecksStopNewRiskAndClearThemselves(t *testing.T) {
	cases := []struct {
		name  string
		bad   func(*risk.State)
		scope risk.Scope
		cause risk.Cause
	}{
		{"disconnect", func(s *risk.State) { s.Health.Connection = risk.ConnDisconnected }, risk.VenueScope("binance"), risk.CauseDisconnected},
		{"stale data", func(s *risk.State) { s.Health.LastMarketData = at(0).Add(-5*time.Second - time.Nanosecond) }, risk.VenueScope("binance"), risk.CauseDataStale},
		{"no data", func(s *risk.State) { s.Health.LastMarketData = time.Time{} }, risk.VenueScope("binance"), risk.CauseDataStale},
		{"clock skew", func(s *risk.State) { s.Health.ClockSkew = -300 * time.Millisecond }, risk.VenueScope("binance"), risk.CauseClockSkew},
		{"crisis regime", func(s *risk.State) { s.Health.Regime = risk.RegimeCrisis }, risk.GlobalScope(), risk.CauseRegimeCrisis},
		{"invalid state", func(s *risk.State) { s.Mark = s.Mark.Neg() }, risk.VenueScope("binance"), risk.CauseStateInvalid},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sw := risk.NewSwitch()
			s := state()
			c.bad(&s)
			trs := evaluate(t, sw, s)
			if len(trs) != 1 {
				t.Fatalf("transitions = %+v", trs)
			}
			if tr := trs[0]; tr.Scope != c.scope || tr.Cause != c.cause || tr.To != risk.NoNewRisk || tr.Event != risk.EventHold || tr.Actor != bot {
				t.Errorf("transition = %+v", tr)
			}
			if sw.Effective("binance", "funding") != risk.NoNewRisk {
				t.Error("the order's mode did not change")
			}
			// Again: nothing new.
			if trs := evaluate(t, sw, s); len(trs) != 0 {
				t.Errorf("repeat: %+v", trs)
			}
			// The condition clears: the hold lifts by itself, with no human.
			trs = evaluate(t, sw, state())
			if len(trs) != 1 || trs[0].Event != risk.EventClear || trs[0].To != risk.Armed || trs[0].Cause != c.cause {
				t.Fatalf("clear = %+v", trs)
			}
			if sw.Effective("binance", "funding") != risk.Armed {
				t.Error("not armed after the condition cleared")
			}
		})
	}
}

func TestReconciliationBreakNeedsAnExplicitResolve(t *testing.T) {
	sw := risk.NewSwitch()
	venue := risk.VenueScope("binance")
	s := state()
	s.Health.Reconciliation = risk.ReconBroken
	trs := evaluate(t, sw, s)
	if len(trs) != 1 || trs[0].Cause != risk.CauseReconciliationBreak || trs[0].To != risk.NoNewRisk {
		t.Fatalf("transitions = %+v", trs)
	}

	// Reconciliation comes back clean: the hold stays.
	if trs := evaluate(t, sw, state()); len(trs) != 0 {
		t.Fatalf("a clean reconciliation lifted the hold: %+v", trs)
	}
	if sw.Effective("binance", "funding") != risk.NoNewRisk {
		t.Fatal("the break cleared without a resolve")
	}
	// A re-arm does not stand in for it.
	if _, err := sw.Rearm(venue, alice, "looks fine", at(1)); !errors.Is(err, risk.ErrNothingToClear) {
		t.Errorf("Rearm lifted a reconciliation hold: %v", err)
	}
	// Resolving needs a named actor and a reason, and a hold that is waiting.
	if _, err := sw.Resolve(venue, risk.CauseReconciliationBreak, risk.Human(""), "re-synced", at(1)); !errors.Is(err, risk.ErrActorRequired) {
		t.Errorf("no actor: %v", err)
	}
	if _, err := sw.Resolve(venue, risk.CauseReconciliationBreak, risk.Actor{ID: "x"}, "re-synced", at(1)); !errors.Is(err, risk.ErrActorRequired) {
		t.Errorf("no actor kind: %v", err)
	}
	if _, err := sw.Resolve(venue, risk.CauseReconciliationBreak, alice, " ", at(1)); !errors.Is(err, risk.ErrReasonRequired) {
		t.Errorf("no reason: %v", err)
	}
	if _, err := sw.Resolve(venue, risk.CauseDataStale, alice, "x", at(1)); !errors.Is(err, risk.ErrNothingToClear) {
		t.Errorf("resolving a hold that is not there: %v", err)
	}
	tr, err := sw.Resolve(venue, risk.CauseReconciliationBreak, alice, "re-synced from the venue statement", at(2))
	if err != nil {
		t.Fatal(err)
	}
	if tr.Event != risk.EventResolve || tr.Actor != alice || tr.Reason == "" || tr.From != risk.NoNewRisk || tr.To != risk.Armed {
		t.Errorf("transition = %+v", tr)
	}
	if sw.Effective("binance", "funding") != risk.Armed {
		t.Error("not armed after the resolve")
	}
	// A break that is still there after a resolve raises the hold again.
	if trs := evaluate(t, sw, s); len(trs) != 1 {
		t.Errorf("a continuing break did not hold again: %+v", trs)
	}
}

func TestAnAutomaticClearNeverLowersAnotherHold(t *testing.T) {
	stale := func() risk.State {
		s := state()
		s.Health.LastMarketData = at(0).Add(-time.Minute)
		return s
	}
	t.Run("loss trip", func(t *testing.T) {
		sw := risk.NewSwitch()
		s := stale()
		s.Strategy.DailyPnL = d("-2500")
		evaluate(t, sw, s) // halts the strategy, and holds the venue
		if sw.ModeOf(risk.StrategyScope("funding")) != risk.Halted || sw.ModeOf(risk.VenueScope("binance")) != risk.NoNewRisk {
			t.Fatal("setup")
		}
		// Data recovers; the loss has not been re-armed.
		healthy := state()
		healthy.Strategy.DailyPnL = d("-2500")
		evaluate(t, sw, healthy)
		if sw.Effective("binance", "funding") != risk.Halted {
			t.Fatalf("effective = %s, the halt was lowered", sw.Effective("binance", "funding"))
		}
		if sw.Effective("binance", "vol") != risk.Armed {
			t.Error("the venue's stale-data hold should have lifted")
		}
	})
	t.Run("human engagement on the same scope", func(t *testing.T) {
		sw := risk.NewSwitch()
		venue := risk.VenueScope("binance")
		if _, err := sw.Engage(venue, risk.Flatten, alice, "venue incident", at(0)); err != nil {
			t.Fatal(err)
		}
		evaluate(t, sw, stale()) // stale data holds the same scope
		if got := sw.ModeOf(venue); got != risk.Flatten {
			t.Fatalf("mode = %s", got)
		}
		trs := evaluate(t, sw, state()) // and clears
		if len(trs) != 1 || trs[0].From != risk.Flatten || trs[0].To != risk.Flatten {
			t.Errorf("clear = %+v: the scope was Flatten before and after", trs)
		}
		if got := sw.ModeOf(venue); got != risk.Flatten {
			t.Fatalf("mode = %s, the human's flatten was lowered", got)
		}
		if holds := sw.Holds(venue); len(holds) != 1 || holds[0].Cause != risk.CauseManual {
			t.Errorf("holds = %+v", holds)
		}
	})
	t.Run("reconciliation", func(t *testing.T) {
		sw := risk.NewSwitch()
		s := stale()
		s.Health.Reconciliation = risk.ReconBroken
		evaluate(t, sw, s)
		if got := len(sw.Holds(risk.VenueScope("binance"))); got != 2 {
			t.Fatalf("holds = %d", got)
		}
		// Data recovers but the book still does not reconcile.
		s = state()
		s.Health.Reconciliation = risk.ReconBroken
		evaluate(t, sw, s)
		if got := sw.Effective("binance", "funding"); got != risk.NoNewRisk {
			t.Fatalf("effective = %s", got)
		}
		if holds := sw.Holds(risk.VenueScope("binance")); len(holds) != 1 || holds[0].Cause != risk.CauseReconciliationBreak {
			t.Errorf("holds = %+v", holds)
		}
	})
	t.Run("re-arm leaves what is still true", func(t *testing.T) {
		sw := risk.NewSwitch()
		if _, err := sw.Engage(risk.VenueScope("binance"), risk.Halted, alice, "incident", at(0)); err != nil {
			t.Fatal(err)
		}
		evaluate(t, sw, stale())
		if _, err := sw.Rearm(risk.VenueScope("binance"), alice, "incident over", at(1)); err != nil {
			t.Fatal(err)
		}
		if got := sw.Effective("binance", "funding"); got != risk.NoNewRisk {
			t.Errorf("effective = %s: the stale-data hold must outlast the re-arm", got)
		}
		evaluate(t, sw, state())
		if got := sw.Effective("binance", "funding"); got != risk.Armed {
			t.Errorf("effective = %s after the data recovered", got)
		}
	})
	t.Run("regime is global", func(t *testing.T) {
		sw := risk.NewSwitch()
		s := state()
		s.Health.Regime = risk.RegimeCrisis
		evaluate(t, sw, s)
		if sw.Effective("kraken", "anything") != risk.NoNewRisk {
			t.Error("the crisis regime did not reach every venue")
		}
		s.Health.Regime = risk.RegimeElevated
		evaluate(t, sw, s)
		if sw.Effective("kraken", "anything") != risk.Armed {
			t.Error("elevated is not a hold")
		}
	})
}

func TestTripEscalatesAndNeverLowers(t *testing.T) {
	sw := risk.NewSwitch()
	sc := risk.StrategyScope("funding")
	if _, ok, err := sw.Trip(sc, risk.CauseStrategyDrawdown, risk.NoNewRisk, false, bot, "first", at(0)); err != nil || !ok {
		t.Fatalf("trip: %v %v", ok, err)
	}
	// A weaker or equal trip for the same cause is a no-op.
	if _, ok, err := sw.Trip(sc, risk.CauseStrategyDrawdown, risk.NoNewRisk, false, bot, "again", at(1)); err != nil || ok {
		t.Errorf("an equal trip: %v %v", ok, err)
	}
	if tr, ok, err := sw.Trip(sc, risk.CauseStrategyDrawdown, risk.Halted, true, bot, "worse", at(2)); err != nil || !ok || tr.From != risk.NoNewRisk || tr.To != risk.Halted {
		t.Errorf("an escalation: %+v %v %v", tr, ok, err)
	}
	if _, ok, _ := sw.Trip(sc, risk.CauseStrategyDrawdown, risk.CancelAll, false, bot, "milder", at(3)); ok {
		t.Error("a milder trip replaced a stricter one")
	}
	if sw.ModeOf(sc) != risk.Halted {
		t.Errorf("mode = %s", sw.ModeOf(sc))
	}
	for _, bad := range []struct {
		sc    risk.Scope
		cause risk.Cause
		mode  risk.Mode
	}{
		{sc, risk.CauseManual, risk.Halted},
		{sc, "", risk.Halted},
		{sc, risk.CauseDataStale, risk.Armed},
		{sc, risk.CauseDataStale, "panic"},
		{risk.VenueScope(""), risk.CauseDataStale, risk.Halted},
	} {
		if _, _, err := sw.Trip(bad.sc, bad.cause, bad.mode, false, bot, "x", at(4)); !errors.Is(err, risk.ErrInvalidCommand) {
			t.Errorf("Trip(%+v) = %v", bad, err)
		}
	}
}

func TestAHumanCanMoveAScopeFromFlattenToHalted(t *testing.T) {
	sw := risk.NewSwitch()
	sc := risk.GlobalScope()
	if _, err := sw.Engage(sc, risk.Flatten, alice, "get out", at(0)); err != nil {
		t.Fatal(err)
	}
	tr, err := sw.Engage(sc, risk.Halted, alice, "flat; hands off", at(1))
	if err != nil {
		t.Fatal(err)
	}
	if tr.From != risk.Flatten || tr.To != risk.Halted || sw.ModeOf(sc) != risk.Halted {
		t.Errorf("transition = %+v", tr)
	}
	if got := len(sw.Holds(sc)); got != 1 {
		t.Errorf("holds = %d, the second engage replaces the first", got)
	}
}

// ---- Audit and consistency with the gate ---------------------------------------------

func TestTransitionLogIsTheAuditTrail(t *testing.T) {
	sw := risk.NewSwitch()
	step := func(f func()) { f() }
	var s risk.State

	// 12:00:00 data goes stale
	s = state()
	s.Now = at(0)
	s.Health.LastMarketData = at(-30)
	sw.Evaluate(limits(), s)
	// 12:00:10 data recovers
	s = state()
	s.Now = at(10)
	s.Health.LastMarketData = at(9)
	sw.Evaluate(limits(), s)
	// 12:00:20 the strategy loses more than 2% and the book stops reconciling
	s = state()
	s.Now = at(20)
	s.Health.LastMarketData = at(19)
	s.Health.Reconciliation = risk.ReconBroken
	s.Strategy.DailyPnL = d("-2100")
	sw.Evaluate(limits(), s)
	// 12:00:30 a human flattens the venue
	step(func() {
		if _, err := sw.Engage(risk.VenueScope("binance"), risk.Flatten, alice, "venue incident", at(30)); err != nil {
			t.Fatal(err)
		}
	})
	// 12:00:40 reconciliation is fixed and resolved
	step(func() {
		if _, err := sw.Resolve(risk.VenueScope("binance"), risk.CauseReconciliationBreak, alice, "re-synced", at(40)); err != nil {
			t.Fatal(err)
		}
	})
	// 12:00:50 the account loses too much
	s = state()
	s.Now = at(50)
	s.Health.LastMarketData = at(49)
	s.Strategy.DailyPnL = d("-2100")
	s.Account.DailyPnL = d("-16000")
	sw.Evaluate(limits(), s)
	// 12:01:00 a human re-arms the venue, then the strategy, then the account
	for i, sc := range []risk.Scope{risk.VenueScope("binance"), risk.StrategyScope("funding"), risk.GlobalScope()} {
		if _, err := sw.Rearm(sc, alice, "reviewed", at(60+i)); err != nil {
			t.Fatal(err)
		}
	}

	log := sw.Log()
	for i, tr := range log {
		if tr.Seq != uint64(i+1) {
			t.Errorf("transition %d has Seq %d", i, tr.Seq)
		}
		if tr.Actor.ID == "" || tr.Cause == "" || tr.At.IsZero() {
			t.Errorf("transition %d is not fully recorded: %+v", i, tr)
		}
	}
	if sw.Effective("binance", "funding") != risk.Armed {
		t.Errorf("end state = %s", sw.Effective("binance", "funding"))
	}
	golden(t, "kill_transitions", log)

	// The returned log is a copy.
	log[0].Reason = "tampered"
	if sw.Log()[0].Reason == "tampered" {
		t.Error("Log returns the live slice")
	}
}

func TestSwitchAndGateApplyTheSameDefinitions(t *testing.T) {
	// For each condition: the gate refuses an opening order with the condition's
	// code exactly when the switch raises the hold for it, at and beyond the
	// limit.
	type cond struct {
		name  string
		code  risk.Code
		cause risk.Cause
		set   func(*risk.State, bool)
	}
	conds := []cond{
		{"stale data", risk.CodeDataStale, risk.CauseDataStale, func(s *risk.State, bad bool) {
			age := 5 * time.Second
			if bad {
				age += time.Nanosecond
			}
			s.Health.LastMarketData = s.Now.Add(-age)
		}},
		{"clock skew", risk.CodeClockSkew, risk.CauseClockSkew, func(s *risk.State, bad bool) {
			s.Health.ClockSkew = 250 * time.Millisecond
			if bad {
				s.Health.ClockSkew++
			}
		}},
		{"crisis", risk.CodeRegimeCrisis, risk.CauseRegimeCrisis, func(s *risk.State, bad bool) {
			if bad {
				s.Health.Regime = risk.RegimeCrisis
			} else {
				s.Health.Regime = risk.RegimeElevated
			}
		}},
		{"disconnect", risk.CodeDisconnected, risk.CauseDisconnected, func(s *risk.State, bad bool) {
			s.Health.Connection = risk.ConnConnected
			if bad {
				s.Health.Connection = risk.ConnDisconnected
			}
		}},
		{"reconciliation", risk.CodeReconciliationBreak, risk.CauseReconciliationBreak, func(s *risk.State, bad bool) {
			if bad {
				s.Health.Reconciliation = risk.ReconBroken
			}
		}},
		{"strategy daily loss", risk.CodeStrategyDailyLoss, risk.CauseStrategyDailyLoss, func(s *risk.State, bad bool) {
			s.Strategy.DailyPnL = d("-2000")
			if bad {
				s.Strategy.DailyPnL = d("-2000.01")
			}
		}},
		{"strategy drawdown", risk.CodeStrategyDrawdown, risk.CauseStrategyDrawdown, func(s *risk.State, bad bool) {
			s.Strategy.Equity = d("90000")
			if bad {
				s.Strategy.Equity = d("89999.99")
			}
		}},
		{"account daily loss", risk.CodeAccountDailyLoss, risk.CauseAccountDailyLoss, func(s *risk.State, bad bool) {
			s.Account.DailyPnL = d("-15000")
			if bad {
				s.Account.DailyPnL = d("-15000.01")
			}
		}},
		{"margin use", risk.CodeAccountMarginUse, risk.CauseAccountMarginUse, func(s *risk.State, bad bool) {
			s.Account.MarginUsed = d("171500") // + 3500 for the order = the limit
			if bad {
				s.Account.MarginUsed = d("175001") // already over before the order
			}
		}},
	}
	g := gate(t, limits())
	for _, c := range conds {
		for _, bad := range []bool{false, true} {
			s := state()
			c.set(&s, bad)
			refused := slices.Contains(codes(g.CheckAll(buy("0.5", "70000"), s)), c.code)
			sw := risk.NewSwitch()
			held := false
			for _, tr := range sw.Evaluate(limits(), s) {
				held = held || tr.Cause == c.cause
			}
			if refused != bad || held != bad {
				t.Errorf("%s (beyond the limit: %v): gate refused %v, switch held %v", c.name, bad, refused, held)
			}
		}
	}
}

func TestTheEffectiveModeFeedsTheGate(t *testing.T) {
	sw := risk.NewSwitch()
	g := gate(t, limits())
	s := long(state(), "1")

	s.Kill = sw.Effective("binance", "funding")
	wantApproved(t, g, buy("0.1", "70000"), s)

	if _, err := sw.Engage(risk.StrategyScope("funding"), risk.CancelAll, alice, "review", at(0)); err != nil {
		t.Fatal(err)
	}
	s.Kill = sw.Effective("binance", "funding")
	wantRefused(t, g, buy("0.1", "70000"), s, risk.CodeKillCancelAll)
	wantApproved(t, g, sell("0.1", "70000"), s)

	req := marketOrder(order.Sell, "0.1")
	req.ReduceOnly = true
	wantApproved(t, g, req, s)
}

func TestTheZeroSwitchIsUsable(t *testing.T) {
	var sw risk.Switch
	if sw.Effective("binance", "funding") != risk.Armed {
		t.Fatal("a zero switch is not armed")
	}
	if _, err := sw.Engage(risk.GlobalScope(), risk.NoNewRisk, alice, "test", now); err != nil {
		t.Fatal(err)
	}
	if sw.Effective("binance", "funding") != risk.NoNewRisk {
		t.Error("engage on a zero switch did nothing")
	}
}

func TestAHumanStopOutranksAnAutomaticFlatten(t *testing.T) {
	// A human halts everything because the system is misbehaving. A margin
	// breach, perhaps from the same bad data, then trips the global flatten: the
	// halt still rules, so nothing is sent.
	sw := risk.NewSwitch()
	if _, err := sw.Engage(risk.GlobalScope(), risk.Halted, alice, "the feed is lying", at(0)); err != nil {
		t.Fatal(err)
	}
	s := state()
	s.Account.MarginUsed = d("200000")
	trs := evaluate(t, sw, s)
	if len(trs) != 1 || trs[0].To != risk.Halted || trs[0].From != risk.Halted || trs[0].Cause != risk.CauseAccountMarginUse {
		t.Fatalf("transitions = %+v: the flatten hold is added beneath the halt", trs)
	}
	if got := sw.Effective("binance", "funding"); got != risk.Halted {
		t.Fatalf("effective = %s", got)
	}

	holdings, resting := book()
	actions := sw.PlanAll(holdings, resting, planParams())
	if len(ids(actions, risk.ActionPlace)) != 0 {
		t.Errorf("a halt sent orders: %+v", actions)
	}
	if got := len(ids(actions, risk.ActionCancel)); got != 4 {
		t.Errorf("a halt cancels everything resting, got %d", got)
	}
	g := gate(t, limits())
	s = long(state(), "1")
	s.Kill = sw.Effective("binance", "funding")
	wantRefused(t, g, sell("0.1", "70000"), s, risk.CodeKillHalted)

	// The human lifts their halt and leaves the tripped flatten standing: now the
	// desk flattens.
	if _, err := sw.RearmCause(risk.GlobalScope(), risk.CauseManual, alice, "feed is fixed", at(1)); err != nil {
		t.Fatal(err)
	}
	if got := sw.Effective("binance", "funding"); got != risk.Flatten {
		t.Fatalf("effective = %s", got)
	}
	if len(ids(sw.PlanAll(holdings, resting, planParams()), risk.ActionPlace)) == 0 {
		t.Error("the flatten that stood under the halt sent nothing")
	}
}

func TestRearmLiftsEveryHoldAndRearmCauseLiftsOne(t *testing.T) {
	setup := func() *risk.Switch {
		sw := risk.NewSwitch()
		if _, err := sw.Engage(risk.GlobalScope(), risk.Halted, alice, "incident", at(0)); err != nil {
			t.Fatal(err)
		}
		s := state()
		s.Account.DailyPnL = d("-16000")
		evaluate(t, sw, s)
		return sw
	}

	sw := setup()
	trs, err := sw.Rearm(risk.GlobalScope(), alice, "all clear", at(1))
	if err != nil || len(trs) != 2 {
		t.Fatalf("Rearm = %+v, %v", trs, err)
	}
	if causes(trs)[0] != risk.CauseAccountDailyLoss || causes(trs)[1] != risk.CauseManual {
		t.Errorf("causes = %v: each hold has its own record, in cause order", causes(trs))
	}
	if sw.Effective("binance", "funding") != risk.Armed {
		t.Error("not armed")
	}

	sw = setup()
	if _, err := sw.RearmCause(risk.GlobalScope(), risk.CauseAccountDailyLoss, alice, "reviewed the loss", at(1)); err != nil {
		t.Fatal(err)
	}
	if sw.Effective("binance", "funding") != risk.Halted {
		t.Error("the human's halt must stay")
	}
	for name, c := range map[string]struct {
		cause risk.Cause
		by    risk.Actor
		want  error
	}{
		"no such hold": {risk.CauseDataStale, alice, risk.ErrNothingToClear},
		"no cause":     {"", alice, risk.ErrInvalidCommand},
		"a system":     {risk.CauseManual, bot, risk.ErrHumanRequired},
	} {
		if _, err := sw.RearmCause(risk.GlobalScope(), c.cause, c.by, "x", at(2)); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

// The replay drawdown stop judges the breach as the gate does and, once, puts
// the strategy at Flatten.
func TestTripDrawdownFlattensTheStrategyOnTheGatesComparison(t *testing.T) {
	l := risk.DefaultLimits()
	s := risk.NewSwitch()
	st := state().Strategy
	if r, ok := s.TripDrawdown(l, st, now); ok || r != nil {
		t.Fatalf("tripped with no fall: %v", r)
	}
	st.Equity = st.HighWater.Mul(d("0.9")) // exactly the limit passes
	if _, ok := s.TripDrawdown(l, st, now); ok {
		t.Fatal("tripped at exactly the limit, which the gate passes")
	}
	st.Equity = st.Equity.Sub(d("0.01"))
	r, ok := s.TripDrawdown(l, st, now)
	if !ok || r.Code != risk.CodeStrategyDrawdown || !r.Threshold.Equal(d("10000")) {
		t.Fatalf("breach = %+v, %v", r, ok)
	}
	if m := s.Effective("binance", st.Name); m != risk.Flatten {
		t.Errorf("mode = %s, want flatten", m)
	}
	if _, ok := s.TripDrawdown(l, st, now.Add(time.Hour)); ok {
		t.Error("tripped a second time")
	}
}
