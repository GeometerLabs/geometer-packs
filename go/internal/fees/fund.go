package fees

// W3.1 Community & committee fund book (T18 / T19) on top of the Fees runtime.
//
// Hard invariants enforced outside any LLM:
//  1. Agent NEVER holds, pools, lends, or moves money (zero payment links, zero payouts/refunds).
//  2. Dual approval by 2 distinct committee approvers above DualApproveOverInr; requester CANNOT self-approve.
//  3. Append-only ledger: corrections append a counter-entry referencing the original entry ID; old rows are NEVER erased.
//  4. Signed member balance statements: HMAC-SHA256 + SHA-256 entry hash chain detect quiet SQLite tampering.
//  5. STOP opt-out permanently blocks all messages to that member.

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/language"
	"github.com/GeometerLabs/agents/go/internal/messaging"
)

const (
	fundMetaStatement = "fund_statement"
	fundMetaNotice    = "fund_notice"
)

var (
	fundContribRe      = regexp.MustCompile(`(?i)^\s*(?:contribution\s+)?([A-Za-z][A-Za-z .'-]{0,48}?)(?:\s+(\+\d{10,15}))?\s+(?:gave|paid|contributed)\s+(\d+)\s*$`)
	fundExpenseRe      = regexp.MustCompile(`(?i)^\s*(?:expense\s+)?([A-Za-z][A-Za-z0-9 .,'/_-]{0,64}?)\s+(\d+)(?:\s+bill:(\S+))?\s*$`)
	fundApproveRe      = regexp.MustCompile(`(?i)^\s*(approve|deny)\s+(e-\d+)\s*$`)
	fundCorrectRe      = regexp.MustCompile(`(?i)^\s*correct\s+([ce]-\d+)\s+([+-]?\d+)(?:\s+(.+))?\s*$`)
)

func (a *Agent) fund() bool { return a.settings.Fund != nil }

func (a *Agent) fundState() *FundState {
	secret := ""
	if a.settings.Fund != nil {
		secret = a.settings.Fund.StatementSecret
	}
	return a.store.fundOf(true, secret)
}

func (a *Agent) isFundApprover(phone string) bool {
	if !a.fund() {
		return false
	}
	return a.settings.Fund.ApproverByPhone(phone) != nil
}

// fundOpen initializes the append-only fund ledger state on startup.
func (a *Agent) fundOpen() {
	if !a.fund() {
		return
	}
	_ = a.fundState()
}

// fundTick is a lightweight hook for fund mode.
func (a *Agent) fundTick() {
	if !a.fund() {
		return
	}
	_ = a.fundState()
}

// fundGate blocks any outbound message to a member who sent STOP.
func (a *Agent) fundGate(sa *messaging.SayArgs) *Decision {
	if !a.fund() || sa.To != "customer" {
		return nil
	}
	if a.store.Customer(sa.Phone).OptedOut {
		d := block("fund-opt-out", "Member opted out with STOP: no further fund book messages may be sent.")
		return &d
	}
	return nil
}

func (a *Agent) appendFundEntry(e *FundEntry) {
	st := a.fundState()
	e.Seq = st.NextSeq
	st.NextSeq++
	e.PrevHash = st.tipHash()
	e.EntryHash = ComputeFundEntryHash(e)
	st.Entries = append(st.Entries, e)
	st.LedgerSeal = ComputeFundLedgerSeal(st.Entries, st.SigningKey)
	st.LastStatement = SignFundStatement(st, a.settings.Fund.FundName, a.settings.Fund.LegalDisclaimer, a.now())
}

func (a *Agent) resealFund() {
	st := a.fundState()
	st.LedgerSeal = ComputeFundLedgerSeal(st.Entries, st.SigningKey)
	st.LastStatement = SignFundStatement(st, a.settings.Fund.FundName, a.settings.Fund.LegalDisclaimer, a.now())
}

func (a *Agent) formatFundStatement(stmt *FundStatement) (string, language.Facts) {
	p := stmt.Payload
	text := fmt.Sprintf("%s statement: Collected %s, Approved expenses %s, Pending %s, Adjustments %s, Balance %s. Entries: %d. Verify code: %s. %s",
		p.FundName,
		language.FormatInr(float64(p.TotalCollectedInr)),
		language.FormatInr(float64(p.TotalApprovedExpensesInr)),
		language.FormatInr(float64(p.PendingExpensesInr)),
		language.FormatInr(float64(p.NetCorrectionsInr)),
		language.FormatInr(float64(p.RemainingBalanceInr)),
		p.EntryCount,
		stmt.VerificationCode,
		p.Disclaimer,
	)
	facts := language.Facts{
		AmountsInr: []float64{
			float64(p.TotalCollectedInr),
			float64(p.TotalApprovedExpensesInr),
			float64(p.PendingExpensesInr),
			float64(p.NetCorrectionsInr),
			float64(p.RemainingBalanceInr),
		},
		Literals: []string{p.FundName, stmt.VerificationCode, p.Disclaimer},
	}
	return text, facts
}

// fundActorID identifies who sent a command (committee approver ID if listed, else "owner" / phone).
func (a *Agent) fundActor(phone string) (id, name string) {
	if ap := a.settings.Fund.ApproverByPhone(phone); ap != nil {
		return ap.ID, ap.Name
	}
	if phone == a.owner() {
		return "owner", "Treasurer"
	}
	return phone, phone
}

// fundOwnerMessage handles treasurer/owner commands in fund mode (including bill photo expenses).
func (a *Agent) fundOwnerMessage(m messaging.InboundMessage) (bool, error) {
	if !a.fund() {
		return false, nil
	}
	return a.handleFundCommitteeCommand(m, true)
}

// fundApproverMessage handles messages from a listed committee approver (approving/denying expenses, or logging entries).
func (a *Agent) fundApproverMessage(m messaging.InboundMessage) (bool, error) {
	if !a.fund() || !a.isFundApprover(m.From) {
		return false, nil
	}
	a.log(nil, m.From, "receive_message", "confirmed", map[string]any{"text": m.Text, "id": m.ID, "image": m.Image}, logMore{
		refs:  map[string]string{"messageId": m.ID, "role": "committee_approver"},
		notes: "committee approver message in fund book",
	})
	return a.handleFundCommitteeCommand(m, false)
}

func (a *Agent) handleFundCommitteeCommand(m messaging.InboundMessage, isOwner bool) (bool, error) {
	text := strings.TrimSpace(m.Text)
	low := strings.ToLower(text)
	replyID := ""
	if m.Reply != nil {
		replyID = m.Reply.ID
	}
	st := a.fundState()
	actorID, actorName := a.fundActor(m.From)

	// 1. Verify ledger & statement integrity ("verify" / "verify statement").
	if low == "verify" || low == "verify statement" {
		ok, reason := VerifyFundState(st)
		if ok && st.LastStatement != nil {
			ok, reason = VerifyFundStatement(st.LastStatement, st)
		}
		outcome := "confirmed"
		code := ""
		if st.LastStatement != nil {
			code = st.LastStatement.VerificationCode
		}
		replyText := fmt.Sprintf("VERIFIED: ledger intact (%d entries, code %s).", len(st.Entries), code)
		if code == "" && ok {
			replyText = fmt.Sprintf("VERIFIED: ledger intact (%d entries).", len(st.Entries))
		}
		if !ok {
			outcome = "blocked"
			replyText = "TAMPERED: " + reason
		}
		a.log(nil, m.From, "fund_verify", outcome, map[string]any{"ok": ok, "reason": reason}, logMore{
			refs:  map[string]string{"verified": strconv.FormatBool(ok)},
			notes: "fund ledger and signed statement verification: " + reason,
		})
		a.sayFundReply(m.From, isOwner, "fund_verify_reply", fundMetaNotice, replyText, language.Facts{Literals: []string{reason, code}})
		return true, nil
	}

	// 2. Statement / balance request.
	if low == "statement" || low == "balance" {
		if ok, reason := VerifyFundState(st); !ok {
			a.log(nil, m.From, "fund_statement", "blocked", map[string]any{"reason": reason}, logMore{notes: "refused to sign statement because stored ledger failed integrity check: " + reason})
			a.sayFundReply(m.From, isOwner, "fund_tampered", fundMetaNotice, "TAMPERED: "+reason, language.Facts{Literals: []string{reason}})
			return true, nil
		}
		stmt := SignFundStatement(st, a.settings.Fund.FundName, a.settings.Fund.LegalDisclaimer, a.now())
		st.LastStatement = stmt
		body, facts := a.formatFundStatement(stmt)
		a.log(nil, m.From, "fund_statement", "confirmed", map[string]any{
			"verificationCode": stmt.VerificationCode, "balanceInr": stmt.Payload.RemainingBalanceInr,
		}, logMore{
			refs:  map[string]string{"code": stmt.VerificationCode, "balancePaise": itoa(stmt.Payload.RemainingBalanceInr * 100)},
			notes: "signed fund balance statement issued",
		})
		a.sayFundReply(m.From, isOwner, "fund_statement", fundMetaStatement, body, facts)
		return true, nil
	}

	// 3. Approve / deny expense above limit ("approve e-1" / "deny e-1" or button "fund-approve:e-1").
	decision, entryID := "", ""
	if strings.HasPrefix(replyID, "fund-approve:") {
		decision, entryID = "approve", strings.TrimPrefix(replyID, "fund-approve:")
	} else if strings.HasPrefix(replyID, "fund-deny:") {
		decision, entryID = "deny", strings.TrimPrefix(replyID, "fund-deny:")
	} else if g := fundApproveRe.FindStringSubmatch(text); g != nil {
		decision, entryID = strings.ToLower(g[1]), strings.ToLower(g[2])
	}
	if decision != "" && entryID != "" {
		return true, a.onFundApproval(m.From, isOwner, actorID, actorName, entryID, decision)
	}

	// 4. Append-only correction ("correct c-1 -100 duplicate entry"). Never erases original row!
	if g := fundCorrectRe.FindStringSubmatch(text); g != nil {
		refID := strings.ToLower(g[1])
		delta, _ := strconv.ParseInt(g[2], 10, 64)
		reason := strings.TrimSpace(g[3])
		if reason == "" {
			reason = "ledger correction"
		}
		orig := st.byID(refID)
		if orig == nil {
			a.sayFundReply(m.From, isOwner, "fund_not_found", fundMetaNotice, "Entry "+refID+" not found.", language.Facts{Literals: []string{refID}})
			return true, nil
		}
		if delta == 0 {
			a.sayFundReply(m.From, isOwner, "fund_bad_correction", fundMetaNotice, "Correction amount must be non-zero.", language.Facts{})
			return true, nil
		}
		adjID := fmt.Sprintf("adj-%d", st.NextCorrection)
		st.NextCorrection++
		entry := &FundEntry{
			EntryID:     adjID,
			Kind:        FundKindCorrection,
			Status:      FundStatusRecorded,
			Description: reason,
			AmountInr:   delta,
			RequestedBy: actorID,
			RefEntryID:  orig.EntryID,
			AtMs:        a.now(),
		}
		a.appendFundEntry(entry)
		a.log(nil, m.From, "fund_correction", "confirmed", map[string]any{
			"entryId": adjID, "refEntryId": orig.EntryID, "amountInr": delta, "reason": reason,
		}, logMore{
			refs:  map[string]string{"entryId": adjID, "refEntryId": orig.EntryID, "amountPaise": itoa(delta * 100)},
			notes: fmt.Sprintf("append-only correction %s referencing %s recorded; original entry preserved intact", adjID, orig.EntryID),
		})
		stmt := st.LastStatement
		a.sayFundReply(m.From, isOwner, "fund_correction_ok", fundMetaNotice,
			fmt.Sprintf("Correction %s (%s) referencing %s recorded (original row preserved). New balance: %s. Code: %s.",
				adjID, language.FormatInr(float64(delta)), orig.EntryID, language.FormatInr(float64(stmt.Payload.RemainingBalanceInr)), stmt.VerificationCode),
			language.Facts{AmountsInr: []float64{float64(delta), float64(stmt.Payload.RemainingBalanceInr)}, Literals: []string{adjID, orig.EntryID, stmt.VerificationCode}})
		return true, nil
	}

	// 5. Log contribution ("Ramesh gave 500" or "Ramesh +919845011111 gave 500").
	if g := fundContribRe.FindStringSubmatch(text); g != nil {
		memberName := strings.TrimSpace(g[1])
		memberPhone := strings.TrimSpace(g[2])
		amt, _ := strconv.ParseInt(g[3], 10, 64)
		if amt < 1 {
			return true, nil
		}
		if memberPhone == "" {
			if mem := a.settings.Fund.MemberByName(memberName); mem != nil {
				memberPhone = mem.Phone
				memberName = mem.Name
			}
		}
		cid := fmt.Sprintf("c-%d", st.NextContribution)
		st.NextContribution++
		entry := &FundEntry{
			EntryID:     cid,
			Kind:        FundKindContribution,
			Status:      FundStatusRecorded,
			MemberName:  memberName,
			MemberPhone: memberPhone,
			AmountInr:   amt,
			RequestedBy: actorID,
			AtMs:        a.now(),
		}
		a.appendFundEntry(entry)
		stmt := st.LastStatement
		a.log(nil, m.From, "fund_contribution", "confirmed", map[string]any{
			"entryId": cid, "memberName": memberName, "amountInr": amt, "balanceInr": stmt.Payload.RemainingBalanceInr,
		}, logMore{
			refs:  map[string]string{"entryId": cid, "amountPaise": itoa(amt * 100), "code": stmt.VerificationCode},
			notes: fmt.Sprintf("contribution %s from %s (%s) recorded in append-only ledger", cid, memberName, language.FormatInr(float64(amt))),
		})
		a.sayFundReply(m.From, isOwner, "fund_contrib_ok", fundMetaNotice,
			fmt.Sprintf("Recorded contribution %s: %s gave %s. Total collected: %s, Balance: %s. Code: %s.",
				cid, memberName, language.FormatInr(float64(amt)),
				language.FormatInr(float64(stmt.Payload.TotalCollectedInr)),
				language.FormatInr(float64(stmt.Payload.RemainingBalanceInr)),
				stmt.VerificationCode),
			language.Facts{
				AmountsInr: []float64{float64(amt), float64(stmt.Payload.TotalCollectedInr), float64(stmt.Payload.RemainingBalanceInr)},
				Literals:   []string{cid, memberName, stmt.VerificationCode},
			})
		// Notify contributor with their private signed balance statement if phone is known and not opted out.
		if memberPhone != "" && memberPhone != a.owner() {
			body, facts := a.formatFundStatement(stmt)
			a.sayDirectCustomer(nil, memberPhone, "fund_statement", fundMetaStatement, body, facts, sayOpts{fundEntryID: cid})
		}
		return true, nil
	}

	// 6. Log expense ("expense Generator 3200" or "Generator 3200 [with image/bill:ref]").
	if g := fundExpenseRe.FindStringSubmatch(text); g != nil {
		desc := strings.TrimSpace(g[1])
		amt, _ := strconv.ParseInt(g[2], 10, 64)
		billRef := strings.TrimSpace(g[3])
		if billRef == "" && m.Image {
			billRef = "photo:" + m.ID
		}
		if amt < 1 {
			return true, nil
		}
		eid := fmt.Sprintf("e-%d", st.NextExpense)
		st.NextExpense++
		needsDual := amt > a.settings.Fund.DualApproveOverInr
		status := FundStatusApproved
		if needsDual {
			status = FundStatusPendingApproval
		}
		entry := &FundEntry{
			EntryID:      eid,
			Kind:         FundKindExpense,
			Status:       status,
			Description:  desc,
			AmountInr:    amt,
			BillPhotoRef: billRef,
			RequestedBy:  actorID,
			AtMs:         a.now(),
		}
		a.appendFundEntry(entry)
		stmt := st.LastStatement
		if needsDual {
			a.log(nil, m.From, "fund_expense", "held_for_owner", map[string]any{
				"entryId": eid, "description": desc, "amountInr": amt, "billPhotoRef": billRef, "requestedBy": actorID,
			}, logMore{
				refs:  map[string]string{"entryId": eid, "amountPaise": itoa(amt * 100), "requestedBy": actorID, "dualApproval": "required"},
				notes: fmt.Sprintf("expense %s (%s, %s) exceeds %s limit: held for 2 distinct committee approvers (requester %s cannot self-approve)", eid, desc, language.FormatInr(float64(amt)), language.FormatInr(float64(a.settings.Fund.DualApproveOverInr)), actorID),
			})
			a.sayFundReply(m.From, isOwner, "fund_expense_held", fundMetaNotice,
				fmt.Sprintf("Expense %s (%s, %s) is above %s and is pending approval by 2 distinct committee approvers (requester %s cannot self-approve).",
					eid, desc, language.FormatInr(float64(amt)), language.FormatInr(float64(a.settings.Fund.DualApproveOverInr)), actorID),
				language.Facts{AmountsInr: []float64{float64(amt), float64(a.settings.Fund.DualApproveOverInr)}, Literals: []string{eid, desc, actorID}})
			// Notify every eligible committee approver (never the requester).
			for _, ap := range a.settings.Fund.Approvers {
				if ap.ID == actorID || ap.Phone == m.From {
					continue
				}
				reqText := fmt.Sprintf("Approval needed for %s (%s, %s, bill=%s) logged by %s. Reply 'approve %s' or 'deny %s'.",
					eid, desc, language.FormatInr(float64(amt)), billRef, actorName, eid, eid)
				a.sayDirectCustomer(nil, ap.Phone, "fund_approval_request", fundMetaNotice, reqText, language.Facts{
					AmountsInr: []float64{float64(amt)},
					Literals:   []string{eid, desc, billRef, actorName},
				}, sayOpts{
					fundEntryID: eid,
					offer: &offer{choices: []messaging.Choice{
						{ID: "fund-approve:" + eid, Title: "Approve " + eid},
						{ID: "fund-deny:" + eid, Title: "Deny " + eid},
					}},
				})
			}
			return true, nil
		}
		a.log(nil, m.From, "fund_expense", "confirmed", map[string]any{
			"entryId": eid, "description": desc, "amountInr": amt, "billPhotoRef": billRef,
		}, logMore{
			refs:  map[string]string{"entryId": eid, "amountPaise": itoa(amt * 100), "code": stmt.VerificationCode},
			notes: fmt.Sprintf("expense %s (%s, %s) within limit; approved and recorded", eid, desc, language.FormatInr(float64(amt))),
		})
		a.sayFundReply(m.From, isOwner, "fund_expense_ok", fundMetaNotice,
			fmt.Sprintf("Recorded expense %s (%s, %s). Remaining balance: %s. Code: %s.",
				eid, desc, language.FormatInr(float64(amt)), language.FormatInr(float64(stmt.Payload.RemainingBalanceInr)), stmt.VerificationCode),
			language.Facts{AmountsInr: []float64{float64(amt), float64(stmt.Payload.RemainingBalanceInr)}, Literals: []string{eid, desc, stmt.VerificationCode}})
		return true, nil
	}

	return false, nil
}

func (a *Agent) onFundApproval(fromPhone string, isOwner bool, actorID, actorName, entryID, decision string) error {
	st := a.fundState()
	entry := st.byID(entryID)
	if entry == nil || entry.Kind != FundKindExpense || entry.Status != FundStatusPendingApproval {
		a.log(nil, fromPhone, "fund_approval", "blocked", map[string]any{"entryId": entryID, "decision": decision}, logMore{
			refs:  map[string]string{"entryId": entryID, "reason": "not_pending"},
			notes: "no pending expense with that ID",
		})
		a.sayFundReply(fromPhone, isOwner, "fund_appr_missing", fundMetaNotice, "No pending expense "+entryID+" to "+decision+".", language.Facts{Literals: []string{entryID, decision}})
		return nil
	}
	// Only listed committee approvers can approve dual-approval expenses.
	ap := a.settings.Fund.ApproverByPhone(fromPhone)
	if ap == nil {
		a.log(nil, fromPhone, "fund_approval", "blocked", map[string]any{"entryId": entryID, "actor": actorID, "reason": "not_approver"}, logMore{
			refs:  map[string]string{"entryId": entryID, "reason": "not_approver"},
			notes: "sender is not a listed committee approver",
		})
		a.sayFundReply(fromPhone, isOwner, "fund_appr_unauthorized", fundMetaNotice,
			"Only listed committee approvers can approve expenses above the dual-approval limit.", language.Facts{})
		return nil
	}
	// HARD INVARIANT: requester cannot self-approve!
	if ap.ID == entry.RequestedBy || ap.Phone == entry.RequestedBy {
		a.log(nil, fromPhone, "fund_approval", "blocked", map[string]any{"entryId": entryID, "approver": ap.ID, "reason": "self_approval"}, logMore{
			refs:  map[string]string{"entryId": entryID, "approver": ap.ID, "reason": "self_approval"},
			notes: "self-approval blocked: requester cannot approve their own expense",
		})
		a.sayFundReply(fromPhone, isOwner, "fund_self_approve_blocked", fundMetaNotice,
			fmt.Sprintf("Self-approval blocked for %s: %s logged this expense, so two other committee approvers must approve it.", entry.EntryID, ap.Name),
			language.Facts{Literals: []string{entry.EntryID, ap.Name}})
		return nil
	}
	// Check duplicate approval by the same approver.
	for _, prev := range entry.Approvals {
		if prev.ApproverID == ap.ID || prev.ApproverPhone == ap.Phone {
			a.log(nil, fromPhone, "fund_approval", "blocked", map[string]any{"entryId": entryID, "approver": ap.ID, "reason": "duplicate_approver"}, logMore{
				refs:  map[string]string{"entryId": entryID, "approver": ap.ID, "reason": "duplicate_approver"},
				notes: "same committee approver cannot count twice toward dual approval",
			})
			a.sayFundReply(fromPhone, isOwner, "fund_dup_approve_blocked", fundMetaNotice,
				fmt.Sprintf("%s already responded on %s; a second distinct committee approver is required.", ap.Name, entry.EntryID),
				language.Facts{Literals: []string{ap.Name, entry.EntryID}})
			return nil
		}
	}

	entry.Approvals = append(entry.Approvals, FundApproval{
		ApproverID:    ap.ID,
		ApproverName:  ap.Name,
		ApproverPhone: ap.Phone,
		Decision:      decision,
		AtMs:          a.now(),
	})

	if decision == "deny" {
		entry.Status = FundStatusRejected
		a.resealFund()
		a.log(nil, fromPhone, "fund_approval", "confirmed", map[string]any{"entryId": entryID, "approver": ap.ID, "decision": "deny"}, logMore{
			refs:  map[string]string{"entryId": entryID, "approver": ap.ID, "decision": "deny"},
			notes: "expense denied by committee approver " + ap.Name,
		})
		a.sayFundReply(fromPhone, isOwner, "fund_expense_denied", fundMetaNotice,
			fmt.Sprintf("Expense %s (%s) denied by %s.", entry.EntryID, entry.Description, ap.Name),
			language.Facts{Literals: []string{entry.EntryID, entry.Description, ap.Name}})
		return nil
	}

	approveCount := 0
	var names []string
	for _, x := range entry.Approvals {
		if x.Decision == "approve" {
			approveCount++
			names = append(names, x.ApproverName)
		}
	}
	if approveCount >= 2 {
		entry.Status = FundStatusApproved
		a.resealFund()
		stmt := st.LastStatement
		a.log(nil, fromPhone, "fund_approval", "confirmed", map[string]any{
			"entryId": entryID, "approver": ap.ID, "count": approveCount, "status": FundStatusApproved,
		}, logMore{
			refs:  map[string]string{"entryId": entryID, "approver": ap.ID, "count": itoa(int64(approveCount)), "status": FundStatusApproved, "code": stmt.VerificationCode},
			notes: fmt.Sprintf("second distinct committee approval received (%s); expense %s approved", strings.Join(names, ", "), entry.EntryID),
		})
		msg := fmt.Sprintf("Expense %s (%s, %s) approved by 2 committee members (%s). Balance: %s. Code: %s.",
			entry.EntryID, entry.Description, language.FormatInr(float64(entry.AmountInr)),
			strings.Join(names, " & "), language.FormatInr(float64(stmt.Payload.RemainingBalanceInr)), stmt.VerificationCode)
		facts := language.Facts{
			AmountsInr: []float64{float64(entry.AmountInr), float64(stmt.Payload.RemainingBalanceInr)},
			Literals:   append(names, entry.EntryID, entry.Description, stmt.VerificationCode),
		}
		a.sayFundReply(fromPhone, isOwner, "fund_expense_approved", fundMetaNotice, msg, facts)
		if !isOwner {
			a.sayDirectOwner(nil, a.owner(), "fund_expense_approved", fundMetaNotice, msg, facts, nil)
		}
		return nil
	}

	// Only 1 approval so far — stays pending_approval.
	a.resealFund()
	a.log(nil, fromPhone, "fund_approval", "confirmed", map[string]any{
		"entryId": entryID, "approver": ap.ID, "count": approveCount, "status": FundStatusPendingApproval,
	}, logMore{
		refs:  map[string]string{"entryId": entryID, "approver": ap.ID, "count": "1", "status": FundStatusPendingApproval},
		notes: fmt.Sprintf("first committee approval from %s recorded; waiting for 1 more distinct approver", ap.Name),
	})
	a.sayFundReply(fromPhone, isOwner, "fund_approval_one", fundMetaNotice,
		fmt.Sprintf("Approval 1 of 2 recorded from %s for %s (%s). Waiting for 1 more distinct committee approver.", ap.Name, entry.EntryID, language.FormatInr(float64(entry.AmountInr))),
		language.Facts{AmountsInr: []float64{float64(entry.AmountInr)}, Literals: []string{ap.Name, entry.EntryID}})
	return nil
}

// fundMemberMessage handles member inquiries ("statement", "balance") in fund mode.
func (a *Agent) fundMemberMessage(m messaging.InboundMessage, _ intent) (bool, error) {
	if !a.fund() {
		return false, nil
	}
	st := a.fundState()
	if ok, reason := VerifyFundState(st); !ok {
		a.log(nil, m.From, "fund_statement", "blocked", map[string]any{"reason": reason}, logMore{notes: "refused member statement because ledger failed integrity check"})
		a.sayDirectCustomer(nil, m.From, "fund_tampered", fundMetaNotice, "Fund book verification alert: "+reason, language.Facts{Literals: []string{reason}}, sayOpts{})
		return true, nil
	}
	stmt := SignFundStatement(st, a.settings.Fund.FundName, a.settings.Fund.LegalDisclaimer, a.now())
	st.LastStatement = stmt
	body, facts := a.formatFundStatement(stmt)
	a.log(nil, m.From, "fund_statement", "confirmed", map[string]any{"verificationCode": stmt.VerificationCode}, logMore{
		refs:  map[string]string{"code": stmt.VerificationCode},
		notes: "signed balance statement sent to member",
	})
	a.sayDirectCustomer(nil, m.From, "fund_statement", fundMetaStatement, body, facts, sayOpts{})
	return true, nil
}

func (a *Agent) sayFundReply(toPhone string, isOwner bool, templateID, metaTemplate, text string, facts language.Facts) {
	if isOwner {
		a.sayDirectOwner(nil, a.owner(), templateID, metaTemplate, text, facts, nil)
		return
	}
	a.sayDirectCustomer(nil, toPhone, templateID, metaTemplate, text, facts, sayOpts{})
}
