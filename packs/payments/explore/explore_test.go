package main

import (
	"bytes"
	"testing"

	"github.com/GeometerLabs/monorepo/contracts/go/geoadapter"
	"github.com/GeometerLabs/monorepo/contracts/go/geocontracts"
)

func runSchedule(t *testing.T, w cleanupWorld, choices []string) []geoadapter.ObservationSpec {
	t.Helper()
	if err := w.Reset(geocontracts.ExecutionContextTestTrial{}); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	var violations []geoadapter.ObservationSpec
	for i, c := range choices {
		offer := w.Offer()
		found := false
		for _, a := range offer.Eligible {
			if a.Id == c {
				found = true
				break
			}
		}
		if !found {
			ids := make([]string, len(offer.Eligible))
			for j, a := range offer.Eligible {
				ids[j] = a.Id
			}
			t.Fatalf("step %d: choice %q not offered (eligible=%v)", i, c, ids)
		}
		res := w.Apply("d", c)
		for _, o := range res.Observations {
			if o.Op.Name == "violation" {
				violations = append(violations, o)
			}
		}
	}
	return violations
}

func TestBookingsTimerRaceCleanAndBuggy(t *testing.T) {
	// Critical race: Customer A holds slot -> 15m timer expires -> Customer B books ->
	// Customer A's payment settles -> Customer B pays -> tick sweep.
	raceSchedule := []string{
		"custA/book",
		"timer/hold-clock-expire",
		"custB/book",
		"custA/pay",
		"custB/pay",
		"timer/tick-sweep",
	}

	clean := newBookingsWorld("")
	defer clean.cleanup()
	if vs := runSchedule(t, clean, raceSchedule); len(vs) != 0 {
		t.Fatalf("expected 0 violations on clean bookings runtime, got %d: %+v", len(vs), vs)
	}

	// Also verify lost-ack + delayed webhook redelivery after hold expiry + reassignment.
	lostAckSchedule := []string{
		"custA/book",
		"timer/hold-clock-expire",
		"custA/pay+lost-ack",
		"custB/book",
		"timer/tick-sweep",
		"custB/pay",
		"custA/webhook-redeliver",
	}
	if vs := runSchedule(t, clean, lostAckSchedule); len(vs) != 0 {
		t.Fatalf("expected 0 violations on clean lost-ack schedule, got %d: %+v", len(vs), vs)
	}

	// Negative test: -bug=skip-expiry-recheck must trigger no_double_booking.
	buggy := newBookingsWorld("skip-expiry-recheck")
	defer buggy.cleanup()
	vs := runSchedule(t, buggy, raceSchedule)
	if len(vs) == 0 {
		t.Fatalf("expected no_double_booking violation with -bug=skip-expiry-recheck, got 0")
	}
	if !bytes.Equal(vs[0].Values["rule"].Encode(), geocontracts.ValStr("no_double_booking").Encode()) {
		t.Fatalf("expected rule=no_double_booking, got %s", string(vs[0].Values["rule"].Encode()))
	}
}

func TestRefundDeskRaceCleanAndBuggy(t *testing.T) {
	lostAckRace := []string{
		"support/request-approval",
		"reviewer/approve",
		"support/execute+lost-ack",
		"webhook/execute",
		"timer/approval-expiry",
	}

	clean := newRefundDeskWorld("")
	defer clean.cleanup()
	if vs := runSchedule(t, clean, lostAckRace); len(vs) != 0 {
		t.Fatalf("expected 0 violations on clean refund-desk runtime, got %d: %+v", len(vs), vs)
	}

	// Verify approval expiry blocks execution cleanly.
	expiredSchedule := []string{
		"support/request-approval",
		"reviewer/approve",
		"timer/approval-expiry",
		"support/execute",
		"webhook/execute",
	}
	if vs := runSchedule(t, clean, expiredSchedule); len(vs) != 0 {
		t.Fatalf("expected 0 violations on expired approval schedule, got %d: %+v", len(vs), vs)
	}

	// Negative test: -bug=skip-idempotency must trigger at_most_once_refund.
	buggy := newRefundDeskWorld("skip-idempotency")
	defer buggy.cleanup()
	vs := runSchedule(t, buggy, lostAckRace)
	if len(vs) == 0 {
		t.Fatalf("expected at_most_once_refund violation with -bug=skip-idempotency, got 0")
	}
	if !bytes.Equal(vs[0].Values["rule"].Encode(), geocontracts.ValStr("at_most_once_refund").Encode()) {
		t.Fatalf("expected rule=at_most_once_refund, got %s", string(vs[0].Values["rule"].Encode()))
	}
}

func TestOrdersJobsRaceClean(t *testing.T) {
	// Exercise BOTH critical races we fixed in production:
	// 1. Orders: approve b1 (lost-ack + retry) -> pickup hold expires -> approve b2 -> late collect b1.
	// 2. Jobs: approve est-v1 -> complete (ready + handover) -> stale decline est-v1 -> revise est-v2.
	schedule := []string{
		"orders/approve-b1+lost-ack",
		"timer/pickup-hold-expiry",
		"orders/approve-b2",
		"orders/collect-b1",
		"jobs/approve-v1",
		"jobs/complete-flow",
		"jobs/decline-v1",
		"jobs/revise-v2",
	}

	w := newOrdersJobsWorld()
	defer w.cleanup()
	if vs := runSchedule(t, w, schedule); len(vs) != 0 {
		t.Fatalf("expected 0 violations on clean orders-jobs runtime, got %d: %+v", len(vs), vs)
	}

	// Second reset in the same world must isolate SQLite state cleanly.
	schedule2 := []string{
		"orders/approve-b1",
		"orders/collect-b1",
		"orders/approve-b2",
		"timer/pickup-hold-expiry",
		"jobs/approve-v1",
		"jobs/revise-v2",
		"jobs/complete-flow",
		"jobs/decline-v1",
	}
	if vs := runSchedule(t, w, schedule2); len(vs) != 0 {
		t.Fatalf("expected 0 violations on second clean trial, got %d: %+v", len(vs), vs)
	}
}

func TestGeoAdapterServerFramingRoundTrip(t *testing.T) {
	w := newRefundDeskWorld("")
	defer w.cleanup()
	srv := geoadapter.NewServer(w, geoadapter.WithSourceID("test-refund-desk"))

	gen := uint64(1)
	resetEnv := geocontracts.Envelope{
		Protocol: geocontracts.Protocol,
		Session:  "sess-1",
		Context:  geocontracts.ExecutionContextTestTrial{Trial: "t1", Generation: &gen},
		Seq:      0,
		Command:  "cmd-reset",
		Body:     geocontracts.CommandReset{Generation: gen},
	}
	if rej := srv.HandleFrame(resetEnv.Encode()); len(rej) != 0 {
		t.Fatalf("unexpected frames on reset: %s", string(rej[0]))
	}
	frames := srv.HandleFrame(nil) // poll -> Offer
	if len(frames) != 1 {
		t.Fatalf("expected 1 offer frame after reset poll, got %d", len(frames))
	}
	env, err := geocontracts.DecodeEnvelopeBytes(frames[0])
	if err != nil {
		t.Fatalf("decode offer envelope: %v", err)
	}
	offer, ok := env.Body.(geocontracts.CommandOffer)
	if !ok || len(offer.Decision.Eligible) == 0 {
		t.Fatalf("expected non-empty CommandOffer, got %T", env.Body)
	}
}

func TestUnknownChoiceAndExactExpiryBoundary(t *testing.T) {
	// Unknown choices must emit an explicit violation across all three worlds.
	worlds := []cleanupWorld{
		newBookingsWorld(""),
		newRefundDeskWorld(""),
		newOrdersJobsWorld(),
	}
	for _, w := range worlds {
		defer w.cleanup()
		if err := w.Reset(geocontracts.ExecutionContextTestTrial{}); err != nil {
			t.Fatalf("Reset: %v", err)
		}
		res := w.Apply("d", "bogus/choice")
		if len(res.Observations) != 1 || !bytes.Equal(res.Observations[0].Values["rule"].Encode(), geocontracts.ValStr("unknown_choice").Encode()) {
			t.Fatalf("expected unknown_choice violation, got %+v", res.Observations)
		}
	}

	// Verify bookingsWorld's timer/hold-clock-expire hits exact boundary now == HoldExpiresAt.
	bw := newBookingsWorld("")
	defer bw.cleanup()
	if err := bw.Reset(geocontracts.ExecutionContextTestTrial{}); err != nil {
		t.Fatalf("Reset: %v", err)
	}
	_ = bw.Apply("d", "custA/book")
	b := bw.bookingsStore().Booking("b-1")
	if b == nil || b.HoldExpiresAt == nil {
		t.Fatalf("expected b-1 hold")
	}
	_ = bw.Apply("d", "timer/hold-clock-expire")
	if bw.nowMs != *b.HoldExpiresAt {
		t.Fatalf("expected exact boundary nowMs=%d == HoldExpiresAt=%d", bw.nowMs, *b.HoldExpiresAt)
	}
}
