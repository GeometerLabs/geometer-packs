package explore

import (
	"testing"

	"github.com/GeometerLabs/markets/app/stresscheck"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

func testCtx(gen uint64) geocontracts.ExecutionContext {
	g := gen
	return geocontracts.ExecutionContextTestTrial{
		Generation: &g,
	}
}

func TestOrderLifecycleWorldCleanAndBuggy(t *testing.T) {
	w, err := NewWorld(stresscheck.ModeOrderLifecycle, "")
	if err != nil {
		t.Fatalf("NewWorld clean: %v", err)
	}
	defer w.(*OrderLifecycleWorld).Close()

	if err := w.Reset(testCtx(1)); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	steps := []string{
		"strategy/place",
		"strategy/cancel+lost-ack",
		"strategy/retry-place",
		"venue/partial-fill",
		"timer/guard-poll",
		"modifier/modify-up",
		"operator/kill-cancel-all",
	}
	for _, ch := range steps {
		res := w.Apply("d", ch)
		if len(res.Observations) > 0 {
			t.Fatalf("unexpected violation on clean step %s: %+v", ch, res.Observations)
		}
	}

	// Buggy variant must emit violations on retry-place after cancel+lost-ack.
	wb, err := NewWorld(stresscheck.ModeOrderLifecycle, stresscheck.BugSkipUnknownLock)
	if err != nil {
		t.Fatalf("NewWorld buggy: %v", err)
	}
	defer wb.(*OrderLifecycleWorld).Close()

	if err := wb.Reset(testCtx(2)); err != nil {
		t.Fatalf("Reset buggy: %v", err)
	}
	wb.Apply("d1", "strategy/place")
	wb.Apply("d2", "strategy/cancel+lost-ack")
	res := wb.Apply("d3", "strategy/retry-place")
	if len(res.Observations) == 0 {
		t.Fatal("expected violation observations for skip-unknown-lock after lost-ack + retry-place")
	}
}

func TestOptionsKillWorldClean(t *testing.T) {
	w, err := NewWorld(stresscheck.ModeOptionsKillRace, "")
	if err != nil {
		t.Fatalf("NewWorld options-kill-race: %v", err)
	}
	defer w.(*OptionsKillWorld).Close()

	if err := w.Reset(testCtx(1)); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	steps := []string{
		"spread/open-long-ce",
		"spread/open-short-ce",
		"market_loss/breach",
		"operator/kill-cancel-all",
		"spread/open-new-pe",
		"exit_bot/legout-and-reduce-close",
	}
	for _, ch := range steps {
		res := w.Apply("d", ch)
		if len(res.Observations) > 0 {
			t.Fatalf("unexpected violation on options step %s: %+v", ch, res.Observations)
		}
	}
}
