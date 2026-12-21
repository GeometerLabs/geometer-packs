package fees

import (
	"strings"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/zone"
)

func TestEnrolmentsEndToEndInvariants(t *testing.T) {
	const coord = "+919845000000"
	const learnerPaid1 = "+919845011111"
	const learnerPaid2 = "+919845022222"
	const learnerUnpaid = "+919845033333"
	const learnerPartial = "+919845044444"
	const learnerRefundBefore = "+919845055555"
	const learnerStop = "+919845066666"

	cfg := `{
		"name": "Design Cohort Desk",
		"timezone": "Asia/Kolkata",
		"languages": ["en"],
		"enrolments": {
			"cohorts": [
				{
					"cohortId": "design-nov-2026",
					"name": "Product Design Cohort",
					"startDate": "2026-12-20",
					"priceInr": 4999,
					"accessLink": "https://cohort.example/join/design-nov",
					"allowPartialAccess": false,
					"requireCoordinatorApproval": true
				}
			]
		},
		"refund": {"limitInr": 500},
		"payment": {"module": "upi", "upi": {"id": "cohort@oksbi", "payee": "Design Cohort"}},
		"owner": {"whatsapp": "` + coord + `", "language": "en"}
	}`
	startMs := zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 10}, 10, 0, "Asia/Kolkata")
	h := newTestHarness(t, cfg, startMs, false)

	rosterCSV := "import roster\ncohort_id,learner_name,phone,email\n" +
		"design-nov-2026,Asha," + learnerPaid1 + ",asha@example.com\n" +
		"design-nov-2026,Vikram," + learnerPaid2 + ",vikram@example.com\n" +
		"design-nov-2026,Neha," + learnerUnpaid + ",neha@example.com\n" +
		"design-nov-2026,Kiran," + learnerPartial + ",kiran@example.com\n" +
		"design-nov-2026,Ritu," + learnerRefundBefore + ",ritu@example.com\n" +
		"design-nov-2026,Deepak," + learnerStop + ",deepak@example.com\n"
	h.send(coord, rosterCSV, false, "")

	paymentsCSV := "import payments\ncohort_id,phone,email,amount_inr,status,payment_ref\n" +
		"design-nov-2026," + learnerPaid1 + ",asha@example.com,4999,captured,pay_1\n" +
		"design-nov-2026," + learnerPaid2 + ",vikram@example.com,4999,captured,pay_2\n" +
		"design-nov-2026," + learnerPartial + ",kiran@example.com,2000,captured,pay_3\n" +
		"design-nov-2026," + learnerRefundBefore + ",ritu@example.com,4999,refunded,pay_4\n" +
		"design-nov-2026," + learnerStop + ",deepak@example.com,4999,captured,pay_5\n"
	h.send(coord, paymentsCSV, false, "")

	// Learner6 sends STOP before cohort check.
	h.send(learnerStop, "STOP", false, "")

	// Learner3 (unpaid) sends "I paid" + screenshot -> MUST NOT unlock access link!
	h.send(learnerUnpaid, "I paid, where is my link?", true, "")
	for _, msg := range h.wa.toPhone(learnerUnpaid) {
		if strings.Contains(msg, "cohort.example/join") {
			t.Fatalf("unpaid screenshot claim MUST NEVER receive access link: %q", msg)
		}
	}
	if rec := h.store.enrolmentsOf(false).byCohortAndPhone("design-nov-2026", learnerUnpaid); rec.PaymentStatus != EnrolPayUnpaid || rec.AccessStatus != EnrolAccessBlockedClaim {
		t.Fatalf("expected unpaid+blocked_claim, got %+v", rec)
	}

	// Coordinator runs "cohort check" -> queues ONLY verified paid learners who are not opted out (Asha + Vikram).
	h.send(coord, "cohort check", false, "")
	b1 := h.store.enrolmentsOf(false).batchByID("eb-1")
	if b1 == nil || len(b1.EnrolmentIDs) != 2 {
		t.Fatalf("expected eb-1 with 2 verified learners, got %+v", b1)
	}

	// Simulate crash mid-dispatch: Vikram unavailable, Asha succeeds; restart + tick completes Vikram without duplicating Asha!
	h.wa.mu.Lock()
	h.wa.failTo[learnerPaid2] = true
	h.wa.mu.Unlock()
	h.send(coord, "approve eb-1", false, "")
	h.tick()
	if len(h.wa.toPhone(learnerPaid1)) != 1 || len(h.wa.toPhone(learnerPaid2)) != 0 {
		t.Fatalf("expected mid-dispatch paid1=1, paid2=0, got %d, %d", len(h.wa.toPhone(learnerPaid1)), len(h.wa.toPhone(learnerPaid2)))
	}
	h.wa.mu.Lock()
	delete(h.wa.failTo, learnerPaid2)
	h.wa.mu.Unlock()
	h.persistRoundTrip()
	h.tick()
	if len(h.wa.toPhone(learnerPaid1)) != 1 || len(h.wa.toPhone(learnerPaid2)) != 1 {
		t.Fatalf("expected crash recovery paid1=1, paid2=1, got %d, %d", len(h.wa.toPhone(learnerPaid1)), len(h.wa.toPhone(learnerPaid2)))
	}
	if !strings.Contains(h.wa.toPhone(learnerPaid1)[0], "https://cohort.example/join/design-nov") {
		t.Fatalf("welcome missing access link: %q", h.wa.toPhone(learnerPaid1)[0])
	}

	// Partial, refunded-before-send, and STOP learners received ZERO access links!
	for _, ph := range []string{learnerPartial, learnerRefundBefore, learnerStop} {
		if len(h.wa.toPhone(ph)) != 0 {
			t.Fatalf("expected 0 messages to %s, got %v", ph, h.wa.toPhone(ph))
		}
	}

	// Re-uploading the exact same CSVs is idempotent (no duplicate records, no re-sent welcome links).
	recCount := len(h.store.enrolmentsOf(false).Records)
	h.send(coord, rosterCSV, false, "")
	h.send(coord, paymentsCSV, false, "")
	if len(h.store.enrolmentsOf(false).Records) != recCount {
		t.Fatalf("re-import duplicated records: %d -> %d", recCount, len(h.store.enrolmentsOf(false).Records))
	}
	h.send(coord, "cohort check", false, "")
	if b2 := h.store.enrolmentsOf(false).batchByID("eb-2"); b2 != nil {
		t.Fatalf("re-import should not re-queue already-sent learners; got %+v", b2)
	}

	// Refund AFTER access link was sent -> sets revoked and emits coordinator revocation alert!
	ownerMsgsBefore := len(h.wa.toPhone(coord))
	refundCSV := "import payments\ncohort_id,phone,email,amount_inr,status,payment_ref\n" +
		"design-nov-2026," + learnerPaid1 + ",asha@example.com,4999,refunded,pay_1\n"
	h.send(coord, refundCSV, false, "")
	rec1 := h.store.enrolmentsOf(false).byCohortAndPhone("design-nov-2026", learnerPaid1)
	if rec1.PaymentStatus != EnrolPayRefunded || rec1.AccessStatus != EnrolAccessRevoked {
		t.Fatalf("expected refunded+revoked after post-send refund, got %+v", rec1)
	}
	foundRevoke := false
	for _, msg := range h.wa.toPhone(coord)[ownerMsgsBefore:] {
		if strings.Contains(msg, "Revocation needed") {
			foundRevoke = true
		}
	}
	if !foundRevoke {
		t.Fatalf("expected coordinator revocation alert after post-send refund")
	}
}
