package fees

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/GeometerLabs/agents/go/internal/zone"
)

func TestFundBookEndToEndInvariants(t *testing.T) {
	const treasurer = "+919845000000"
	const appr1 = "+919845000001"
	const appr2 = "+919845000002"
	const member1 = "+919845011111"
	const memberStop = "+919845022222"

	cfg := `{
		"name": "Gram Utsav Committee",
		"timezone": "Asia/Kolkata",
		"languages": ["en", "hi"],
		"fund": {
			"fundName": "Gram Utsav Festival Fund",
			"dualApproveOverInr": 1000,
			"statementSecret": "test-committee-hmac-secret-key-2026",
			"approvers": [
				{"id": "treasurer", "name": "Mohan", "phone": "` + treasurer + `"},
				{"id": "secretary", "name": "Kavita", "phone": "` + appr1 + `"},
				{"id": "president", "name": "Raghav", "phone": "` + appr2 + `"}
			],
			"members": [
				{"name": "Ramesh", "phone": "` + member1 + `"},
				{"name": "Sita", "phone": "` + memberStop + `"}
			]
		},
		"refund": {"limitInr": 0},
		"payment": {"module": "upi", "upi": {"id": "gramutsav@oksbi", "payee": "Gram Utsav"}},
		"owner": {"whatsapp": "` + treasurer + `", "language": "en"}
	}`
	startMs := zone.ZonedToMs(zone.Date{Year: 2026, Month: 12, Day: 10}, 10, 0, "Asia/Kolkata")
	h := newTestHarness(t, cfg, startMs, false)

	// 1. Contribution recorded -> signed statement matches exact total and balance.
	h.send(treasurer, "Ramesh gave 5000", false, "")
	st := h.store.fundOf(false, "")
	if st == nil || st.LastStatement == nil {
		t.Fatalf("expected signed statement after contribution")
	}
	if ok, why := VerifyFundStatement(st.LastStatement, st); !ok {
		t.Fatalf("statement should verify cleanly: %s", why)
	}
	if st.LastStatement.Payload.TotalCollectedInr != 5000 || st.LastStatement.Payload.RemainingBalanceInr != 5000 {
		t.Fatalf("unexpected totals: %+v", st.LastStatement.Payload)
	}
	if len(h.wa.toPhone(member1)) != 1 || !strings.Contains(h.wa.toPhone(member1)[0], "never holds, pools, lends, or moves money") {
		t.Fatalf("contributor should receive signed statement with non-custodial disclaimer, got %v", h.wa.toPhone(member1))
	}

	// 2. Expense under limit (₹800 <= ₹1000) -> approved immediately.
	h.send(treasurer, "Flowers 800 bill:photo-flowers", true, "")
	st = h.store.fundOf(false, "")
	if e1 := st.byID("e-1"); e1 == nil || e1.Status != FundStatusApproved {
		t.Fatalf("expected e-1 approved immediately, got %+v", e1)
	}
	if st.LastStatement.Payload.RemainingBalanceInr != 4200 {
		t.Fatalf("expected balance 4200, got %d", st.LastStatement.Payload.RemainingBalanceInr)
	}

	// 3. Expense over limit (₹3200 > ₹1000) -> held pending_approval until 2 distinct committee approvers approve.
	h.send(treasurer, "Generator 3200 bill:photo-gen", true, "")
	st = h.store.fundOf(false, "")
	if e2 := st.byID("e-2"); e2 == nil || e2.Status != FundStatusPendingApproval {
		t.Fatalf("expected e-2 pending_approval, got %+v", e2)
	}
	if st.LastStatement.Payload.RemainingBalanceInr != 4200 || st.LastStatement.Payload.PendingExpensesInr != 3200 {
		t.Fatalf("pending expense must not deduct from remaining balance yet: %+v", st.LastStatement.Payload)
	}

	// 4. Requester self-approval rejected!
	h.send(treasurer, "approve e-2", false, "")
	st = h.store.fundOf(false, "")
	if len(st.byID("e-2").Approvals) != 0 || st.byID("e-2").Status != FundStatusPendingApproval {
		t.Fatalf("requester self-approval must be rejected: %+v", st.byID("e-2"))
	}

	// 8. 1st distinct approver approves, same approver trying twice is rejected, then crash/restart preserves 1/2 approvals, then 2nd approver completes!
	h.send(appr1, "approve e-2", false, "")
	h.send(appr1, "approve e-2", false, "") // duplicate approver blocked
	st = h.store.fundOf(false, "")
	if len(st.byID("e-2").Approvals) != 1 || st.byID("e-2").Status != FundStatusPendingApproval {
		t.Fatalf("expected exactly 1 approval and still pending_approval, got %+v", st.byID("e-2"))
	}
	h.persistRoundTrip() // restart!
	h.send(appr2, "approve e-2", false, "")
	st = h.store.fundOf(false, "")
	if st.byID("e-2").Status != FundStatusApproved || st.LastStatement.Payload.RemainingBalanceInr != 1000 {
		t.Fatalf("expected e-2 approved after 2nd distinct approver and balance=1000, got %+v / %+v", st.byID("e-2"), st.LastStatement.Payload)
	}

	// 6. Correction appends counter-entry referencing original ID and NEVER erases original row.
	countBefore := len(st.Entries)
	h.send(treasurer, "correct c-1 -200 receipt correction", false, "")
	st = h.store.fundOf(false, "")
	if len(st.Entries) != countBefore+1 {
		t.Fatalf("correction must append a new entry, got %d -> %d", countBefore, len(st.Entries))
	}
	if orig := st.byID("c-1"); orig == nil || orig.AmountInr != 5000 {
		t.Fatalf("original c-1 must remain untouched, got %+v", orig)
	}
	if adj := st.byID("adj-1"); adj == nil || adj.RefEntryID != "c-1" || adj.AmountInr != -200 {
		t.Fatalf("expected adj-1 referencing c-1 for -200, got %+v", adj)
	}
	if st.LastStatement.Payload.RemainingBalanceInr != 800 {
		t.Fatalf("expected balance 800 after -200 correction, got %d", st.LastStatement.Payload.RemainingBalanceInr)
	}

	// 7. Member STOP halts future messages.
	h.send(memberStop, "STOP", false, "")
	h.send(treasurer, "Sita gave 500", false, "")
	if len(h.wa.toPhone(memberStop)) != 0 {
		t.Fatalf("STOP must block all fund notifications to Sita, got %v", h.wa.toPhone(memberStop))
	}

	// 5. Quiet tampering of stored SQLite snapshot immediately breaks verification signature!
	st = h.store.fundOf(false, "")
	if ok, why := VerifyFundStatement(st.LastStatement, st); !ok {
		t.Fatalf("expected clean verification before tamper: %s", why)
	}
	// Quietly alter contribution amount directly inside SQLite agent.db (state_shape.shape) and restart runtime.
	h.stopRuntime()
	sqldb, err := sql.Open("sqlite", "file:"+h.dbPath)
	if err != nil {
		t.Fatalf("open sqlite for tamper: %v", err)
	}
	res, err := sqldb.Exec(`UPDATE state_shape SET shape = replace(shape, '"amountInr":5000', '"amountInr":100') WHERE id = 1`)
	if err != nil {
		t.Fatalf("tamper sqlite: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Fatalf("expected 1 row affected by SQLite tamper, got %d", n)
	}
	_ = sqldb.Close()
	h.startRuntime()
	st = h.store.fundOf(false, "")
	if ok, _ := VerifyFundStatement(st.LastStatement, st); ok {
		t.Fatalf("quiet tampering of SQLite snapshot MUST break statement verification")
	}
	h.send(treasurer, "verify", false, "")
	lastOwner := h.wa.toPhone(treasurer)[len(h.wa.toPhone(treasurer))-1]
	if !strings.Contains(lastOwner, "TAMPERED") {
		t.Fatalf("expected verify command to report TAMPERED, got %q", lastOwner)
	}
}
