package refunddesk

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	ApprovalPending  = "pending"
	ApprovalApproved = "approved"
	ApprovalDenied   = "denied"
	ApprovalConsumed = "consumed"
	ApprovalExpired  = "expired"
)

var (
	// ErrPilotModeBlocked is returned when live execution is attempted while liveMoneyMovement is false.
	ErrPilotModeBlocked = errors.New("live money movement is disabled (pilot review-only mode)")
	// ErrSelfApprovalRejected is returned when the requester attempts to approve their own request.
	ErrSelfApprovalRejected = errors.New("self-approval rejected: reviewer_id cannot match requested_by")
	// ErrUnauthorizedReviewer is returned when reviewer_id is not in AllowedReviewers.
	ErrUnauthorizedReviewer = errors.New("reviewer is not authorized")
	// ErrApprovalNotFound is returned when an approval_id does not exist.
	ErrApprovalNotFound = errors.New("approval not found")
	// ErrApprovalNotPending is returned when deciding an approval that is no longer pending.
	ErrApprovalNotPending = errors.New("approval is not pending")
	// ErrApprovalExpired is returned when an approval has expired.
	ErrApprovalExpired = errors.New("approval has expired")
	// ErrApprovalRequired is returned when an action requires reviewer approval before execution.
	ErrApprovalRequired = errors.New("reviewer approval required before execution")
	// ErrApprovalNotApproved is returned when an approval is still pending, denied, or already consumed.
	ErrApprovalNotApproved = errors.New("approval is not in approved state")
	// ErrApprovalPayloadMismatch is returned when any bound field changed after approval was requested.
	ErrApprovalPayloadMismatch = errors.New("approval payload hash mismatch: call parameters changed after approval")
	// ErrPendingReconciliation is returned when a prior attempt had a lost acknowledgement and must be reconciled first.
	ErrPendingReconciliation = errors.New("action held pending reconciliation after lost acknowledgement")
	// ErrAlreadyActed is returned when a refund/credit has already been executed for this ticket or order.
	ErrAlreadyActed = errors.New("already acted on this ticket or order")
	// ErrMutualExclusion is returned when attempting both a refund and a store credit on the same ticket.
	ErrMutualExclusion = errors.New("refund and store credit are mutually exclusive for the same ticket")
	// ErrOutOfPolicy is returned when the request violates policy or remaining refundable balance.
	ErrOutOfPolicy = errors.New("request blocked out of policy")
	// ErrExceedsRemainingBalance is returned when requested_minor > remaining_refundable_minor.
	ErrExceedsRemainingBalance = errors.New("requested amount exceeds remaining refundable balance")
)

// ApprovalRecord represents a single-use, exact call-bound reviewer approval.
type ApprovalRecord struct {
	ApprovalID  string `json:"approval_id"`
	PayloadHash string `json:"payload_hash"`
	TicketID    string `json:"ticket_id"`
	OrderID     string `json:"order_id"`
	Action      string `json:"action"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	PolicyHash  string `json:"policy_hash"`
	RequestedBy string `json:"requested_by"`
	ReviewerID  string `json:"reviewer_id,omitempty"`
	Decision    string `json:"decision"`
	Note        string `json:"note,omitempty"`
	CreatedAtMs int64  `json:"created_at_ms"`
	DecidedAtMs int64  `json:"decided_at_ms,omitempty"`
	ExpiresAtMs int64  `json:"expires_at_ms"`
}

// ApprovalRequest requests a reviewer decision bound to exact call parameters.
type ApprovalRequest struct {
	TicketID    string `json:"ticket_id"`
	OrderID     string `json:"order_id"`
	Action      string `json:"action"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	PolicyHash  string `json:"policy_hash"`
	RequestedBy string `json:"requested_by"`
	Note        string `json:"note,omitempty"`
}

// ExecuteRequest submits an evaluated ticket for payout execution.
type ExecuteRequest struct {
	Ticket     TicketRequest `json:"ticket"`
	ApprovalID string        `json:"approval_id,omitempty"`
}

// ExecuteResult reports the outcome of an Execute call.
type ExecuteResult struct {
	Status         string       `json:"status"`
	Replayed       bool         `json:"replayed"`
	IdempotencyKey string       `json:"idempotency_key"`
	PayloadHash    string       `json:"payload_hash"`
	UpstreamRef    string       `json:"upstream_ref,omitempty"`
	Action         ActionRecord `json:"action"`
	Evaluation     Evaluation   `json:"evaluation"`
}

type callPayloadTuple struct {
	TicketID    string `json:"ticket_id"`
	OrderID     string `json:"order_id"`
	Action      string `json:"action"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	PolicyHash  string `json:"policy_hash"`
}

// ComputeCallPayloadHash computes the exact SHA-256 digest binding an approval
// to (ticket_id, order_id, action, amount_minor, currency, policy_hash).
// Altering any field—even by 1 minor unit—produces a different hash.
func ComputeCallPayloadHash(ticketID, orderID, action string, amountMinor int64, currency, policyHash string) string {
	tuple := callPayloadTuple{
		TicketID:    strings.TrimSpace(ticketID),
		OrderID:     strings.TrimSpace(orderID),
		Action:      strings.ToLower(strings.TrimSpace(action)),
		AmountMinor: amountMinor,
		Currency:    strings.ToUpper(strings.TrimSpace(currency)),
		PolicyHash:  strings.TrimPrefix(strings.ToLower(strings.TrimSpace(policyHash)), "sha256:"),
	}
	raw, _ := json.Marshal(tuple)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

func scanApprovalRow(r rowScanner) (ApprovalRecord, error) {
	var a ApprovalRecord
	err := r.Scan(
		&a.ApprovalID, &a.PayloadHash, &a.TicketID, &a.OrderID, &a.Action,
		&a.AmountMinor, &a.Currency, &a.PolicyHash, &a.RequestedBy, &a.ReviewerID,
		&a.Decision, &a.Note, &a.CreatedAtMs, &a.DecidedAtMs, &a.ExpiresAtMs,
	)
	return a, err
}

func (d *Desk) isAllowedReviewer(reviewerID string) bool {
	if len(d.Config.AllowedReviewers) == 0 {
		return true
	}
	want := strings.TrimSpace(strings.ToLower(reviewerID))
	for _, allowed := range d.Config.AllowedReviewers {
		if strings.TrimSpace(strings.ToLower(allowed)) == want {
			return true
		}
	}
	return false
}

// RequestApproval creates a pending reviewer approval bound to the exact
// SHA-256 of (ticket_id, order_id, action, amount_minor, currency, policy_hash).
func (d *Desk) RequestApproval(ctx context.Context, req ApprovalRequest) (ApprovalRecord, error) {
	_ = ctx
	req.TicketID = strings.TrimSpace(req.TicketID)
	req.OrderID = strings.TrimSpace(req.OrderID)
	req.Action = strings.ToLower(strings.TrimSpace(req.Action))
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	req.PolicyHash = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(req.PolicyHash)), "sha256:")
	req.RequestedBy = strings.TrimSpace(req.RequestedBy)

	if req.TicketID == "" || req.OrderID == "" || (req.Action != ActionRefund && req.Action != ActionCredit) || req.AmountMinor <= 0 || req.Currency == "" || req.PolicyHash == "" {
		return ApprovalRecord{}, errors.New("approval request requires ticket_id, order_id, action, amount_minor > 0, currency, and policy_hash")
	}
	if req.RequestedBy == "" {
		return ApprovalRecord{}, errors.New("requested_by is required")
	}

	nowMs := d.NowMs()
	ttlMs := d.Config.ApprovalTTLSeconds * 1000
	if ttlMs <= 0 {
		ttlMs = 3600 * 1000
	}
	rec := ApprovalRecord{
		ApprovalID:  newID("apr"),
		PayloadHash: ComputeCallPayloadHash(req.TicketID, req.OrderID, req.Action, req.AmountMinor, req.Currency, req.PolicyHash),
		TicketID:    req.TicketID,
		OrderID:     req.OrderID,
		Action:      req.Action,
		AmountMinor: req.AmountMinor,
		Currency:    req.Currency,
		PolicyHash:  req.PolicyHash,
		RequestedBy: req.RequestedBy,
		Decision:    ApprovalPending,
		Note:        req.Note,
		CreatedAtMs: nowMs,
		ExpiresAtMs: nowMs + ttlMs,
	}

	err := d.Ledger.inTx(func(x sqlExec) error {
		_, err := x.Exec(`
			INSERT INTO approvals (
				approval_id, payload_hash, ticket_id, order_id, action,
				amount_minor, currency, policy_hash, requested_by, reviewer_id,
				decision, note, created_at_ms, decided_at_ms, expires_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, ?, 0, ?)
		`,
			rec.ApprovalID, rec.PayloadHash, rec.TicketID, rec.OrderID, rec.Action,
			rec.AmountMinor, rec.Currency, rec.PolicyHash, rec.RequestedBy,
			rec.Decision, rec.Note, rec.CreatedAtMs, rec.ExpiresAtMs,
		)
		if err != nil {
			return err
		}
		return appendAuditTx(x, rec.TicketID, rec.OrderID, "approval_requested", rec.RequestedBy, map[string]any{
			"approval_id":  rec.ApprovalID,
			"payload_hash": rec.PayloadHash,
			"amount_minor": rec.AmountMinor,
			"currency":     rec.Currency,
			"policy_hash":  rec.PolicyHash,
		}, nowMs)
	})
	if err != nil {
		return ApprovalRecord{}, err
	}
	return rec, nil
}

// DecideApproval records a named reviewer's approval or denial.
// It rejects self-approval (requested_by == reviewer_id) and unauthorized reviewers.
func (d *Desk) DecideApproval(ctx context.Context, approvalID, reviewerID, decision, note string) (ApprovalRecord, error) {
	_ = ctx
	approvalID = strings.TrimSpace(approvalID)
	reviewerID = strings.TrimSpace(reviewerID)
	decision = strings.ToLower(strings.TrimSpace(decision))
	if approvalID == "" {
		return ApprovalRecord{}, errors.New("approval_id is required")
	}
	if reviewerID == "" {
		return ApprovalRecord{}, errors.New("reviewer_id is required")
	}
	if decision != ApprovalApproved && decision != ApprovalDenied {
		return ApprovalRecord{}, fmt.Errorf("decision must be %q or %q", ApprovalApproved, ApprovalDenied)
	}
	if !d.isAllowedReviewer(reviewerID) {
		return ApprovalRecord{}, fmt.Errorf("%w: %s", ErrUnauthorizedReviewer, reviewerID)
	}

	nowMs := d.NowMs()
	var updated ApprovalRecord
	var rejectedSelf bool
	var approvalExpired bool
	var rejectedTicket, rejectedOrder string

	err := d.Ledger.inTx(func(x sqlExec) error {
		row := x.QueryRow(`
			SELECT approval_id, payload_hash, ticket_id, order_id, action,
			       amount_minor, currency, policy_hash, requested_by, reviewer_id,
			       decision, note, created_at_ms, decided_at_ms, expires_at_ms
			FROM approvals
			WHERE approval_id = ?
		`, approvalID)
		rec, err := scanApprovalRow(row)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrApprovalNotFound
		}
		if err != nil {
			return err
		}
		if rec.Decision != ApprovalPending {
			return fmt.Errorf("%w (current=%s)", ErrApprovalNotPending, rec.Decision)
		}
		if nowMs > rec.ExpiresAtMs {
			if _, err := x.Exec(`UPDATE approvals SET decision = ? WHERE approval_id = ?`, ApprovalExpired, approvalID); err != nil {
				return err
			}
			approvalExpired = true
			return nil
		}
		if strings.EqualFold(strings.TrimSpace(rec.RequestedBy), reviewerID) {
			rejectedSelf = true
			rejectedTicket = rec.TicketID
			rejectedOrder = rec.OrderID
			return ErrSelfApprovalRejected
		}
		rec.ReviewerID = reviewerID
		rec.Decision = decision
		rec.DecidedAtMs = nowMs
		if note != "" {
			rec.Note = note
		}
		_, err = x.Exec(`
			UPDATE approvals
			SET reviewer_id = ?, decision = ?, note = ?, decided_at_ms = ?
			WHERE approval_id = ?
		`, rec.ReviewerID, rec.Decision, rec.Note, rec.DecidedAtMs, approvalID)
		if err != nil {
			return err
		}
		updated = rec
		return appendAuditTx(x, rec.TicketID, rec.OrderID, "approval_"+decision, reviewerID, map[string]any{
			"approval_id":  rec.ApprovalID,
			"payload_hash": rec.PayloadHash,
			"note":         rec.Note,
		}, nowMs)
	})
	if rejectedSelf {
		_ = d.Ledger.AppendAudit(rejectedTicket, rejectedOrder, "self_approval_rejected", reviewerID, map[string]any{
			"approval_id": approvalID,
		}, nowMs)
	}
	if err != nil {
		return ApprovalRecord{}, err
	}
	if approvalExpired {
		return ApprovalRecord{}, ErrApprovalExpired
	}
	return updated, nil
}

// ApprovalsByTicket returns all approval records for a ticket.
func (l *Ledger) ApprovalsByTicket(ticketID string) ([]ApprovalRecord, error) {
	rows, err := l.db.Query(`
		SELECT approval_id, payload_hash, ticket_id, order_id, action,
		       amount_minor, currency, policy_hash, requested_by, reviewer_id,
		       decision, note, created_at_ms, decided_at_ms, expires_at_ms
		FROM approvals
		WHERE ticket_id = ?
		ORDER BY created_at_ms ASC, approval_id ASC
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ApprovalRecord, 0)
	for rows.Next() {
		a, err := scanApprovalRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Execute enforces all invariants atomically in SQLite before calling PayoutExecutor:
//   - Hard-blocks when liveMoneyMovement is false (pilot review-only mode).
//   - Enforces at-most-once across concurrent workers and lost acknowledgements.
//   - Enforces refund OR credit per ticket, never both.
//   - Enforces exact call-bound approval hash and non-self-approval when held.
func (d *Desk) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error) {
	normTicket, err := normalizeTicketRequest(req.Ticket)
	if err != nil {
		return ExecuteResult{}, err
	}
	// Authoritative desk clock for approval TTL expiry and ledger timestamps;
	// untrusted caller ReviewedAtMs is used only inside evaluateInternal for policy semantics.
	deskNowMs := d.NowMs()

	// Hard pilot-mode gate outside any upstream call.
	if !d.Config.LiveMoneyMovement {
		_ = d.Ledger.AppendAudit(normTicket.TicketID, normTicket.OrderID, "pilot_mode_blocked", normTicket.RequestedBy, map[string]any{
			"action":       normTicket.Action,
			"amount_minor": normTicket.RequestedMinor,
			"currency":     normTicket.Currency,
		}, deskNowMs)
		return ExecuteResult{}, ErrPilotModeBlocked
	}
	if d.Executor == nil {
		return ExecuteResult{}, errors.New("payout executor is not configured")
	}

	ev, policy, err := d.evaluateInternal(ctx, normTicket, true)
	if err != nil {
		return ExecuteResult{}, err
	}
	if policy == nil {
		return ExecuteResult{Evaluation: ev}, ErrApprovalRequired
	}

	idemKey := ev.IdempotencyKey
	payloadHash := ev.PayloadHash
	approvalID := strings.TrimSpace(req.ApprovalID)

	var replayed *ActionRecord
	var reserved ActionRecord
	var auditRejection func()
	var approvalExpired bool

	// Step 1: Atomic SQLite BEGIN IMMEDIATE reservation transaction.
	// Serializes concurrent workers so at most ONE worker can reserve a ticket/idempotency key.
	err = d.Ledger.inTx(func(x sqlExec) error {
		// 1a. Check exact idempotency key first.
		if !d.SkipIdempotencyCheck {
			row := x.QueryRow(`
				SELECT idempotency_key, ticket_id, order_id, action,
				       amount_minor, currency, policy_id, policy_version, policy_hash,
				       status, upstream_ref, requested_by, approval_id, error_message,
				       created_at_ms, updated_at_ms
				FROM actions
				WHERE idempotency_key = ?
			`, idemKey)
			existing, scanErr := scanActionRow(row)
			if scanErr == nil {
				switch existing.Status {
				case ActionStatusSucceeded:
					cp := existing
					replayed = &cp
					return nil
				case ActionStatusPendingReconciliation:
					auditRejection = func() {
						_ = d.Ledger.AppendAudit(normTicket.TicketID, normTicket.OrderID, "retry_held_pending_reconciliation", normTicket.RequestedBy, map[string]any{
							"idempotency_key": idemKey,
						}, deskNowMs)
					}
					return fmt.Errorf("%w: %s", ErrPendingReconciliation, idemKey)
				}
			} else if !errors.Is(scanErr, sql.ErrNoRows) {
				return scanErr
			}

			// 1b. Re-check ticket & order actions inside the write lock (prevents concurrent worker races).
			orderActions, err := queryActions(x, "order_id = ?", normTicket.OrderID)
			if err != nil {
				return err
			}
			if ev.UpstreamOrder == nil {
				return ErrUpstreamUnavailable
			}
			txSummary := computeSummary(*ev.UpstreamOrder, orderActions, normTicket.TicketID)
			if txSummary.PendingReconciliationKey != "" {
				return fmt.Errorf("%w: %s", ErrPendingReconciliation, txSummary.PendingReconciliationKey)
			}
			if !policy.AllowSplitRefundAndCredit {
				if normTicket.Action == ActionRefund && txSummary.TicketHasCredit {
					return ErrMutualExclusion
				}
				if normTicket.Action == ActionCredit && txSummary.TicketHasRefund {
					return ErrMutualExclusion
				}
			}
			if normTicket.Action == ActionRefund && txSummary.TicketHasRefund {
				return ErrAlreadyActed
			}
			if normTicket.Action == ActionCredit && txSummary.TicketHasCredit {
				return ErrAlreadyActed
			}
			if txSummary.OrderPaidMinor > 0 && txSummary.AlreadyRefundedMinor >= txSummary.OrderPaidMinor {
				return ErrAlreadyActed
			}
			if normTicket.RequestedMinor > txSummary.RemainingRefundableMinor {
				return ErrExceedsRemainingBalance
			}
		}

		// 1c. Enforce deterministic verdict.
		switch ev.Verdict {
		case VerdictBlockedAlreadyActed:
			for _, r := range ev.Reasons {
				if strings.HasPrefix(r, "mutual_exclusion_") {
					return ErrMutualExclusion
				}
			}
			return ErrAlreadyActed
		case VerdictBlockedOutOfPolicy:
			return fmt.Errorf("%w: %s", ErrOutOfPolicy, strings.Join(ev.Reasons, ", "))
		case VerdictHoldForReviewer:
			if approvalID == "" {
				return fmt.Errorf("%w (%s)", ErrApprovalRequired, strings.Join(ev.Reasons, ", "))
			}
			arow := x.QueryRow(`
				SELECT approval_id, payload_hash, ticket_id, order_id, action,
				       amount_minor, currency, policy_hash, requested_by, reviewer_id,
				       decision, note, created_at_ms, decided_at_ms, expires_at_ms
				FROM approvals
				WHERE approval_id = ?
			`, approvalID)
			apr, aerr := scanApprovalRow(arow)
			if errors.Is(aerr, sql.ErrNoRows) {
				return ErrApprovalNotFound
			}
			if aerr != nil {
				return aerr
			}
			if apr.Decision != ApprovalApproved {
				return fmt.Errorf("%w (status=%s)", ErrApprovalNotApproved, apr.Decision)
			}
			if deskNowMs > apr.ExpiresAtMs {
				if _, err := x.Exec(`UPDATE approvals SET decision = ? WHERE approval_id = ?`, ApprovalExpired, approvalID); err != nil {
					return err
				}
				approvalExpired = true
				return nil
			}
			if strings.EqualFold(strings.TrimSpace(apr.ReviewerID), strings.TrimSpace(apr.RequestedBy)) ||
				strings.EqualFold(strings.TrimSpace(apr.ReviewerID), strings.TrimSpace(normTicket.RequestedBy)) {
				return ErrSelfApprovalRejected
			}
			if apr.PayloadHash != payloadHash {
				auditRejection = func() {
					_ = d.Ledger.AppendAudit(normTicket.TicketID, normTicket.OrderID, "approval_payload_mismatch", normTicket.RequestedBy, map[string]any{
						"approval_id":            approvalID,
						"approved_payload_hash":  apr.PayloadHash,
						"attempted_payload_hash": payloadHash,
						"approved_amount_minor":  apr.AmountMinor,
						"attempted_amount_minor": normTicket.RequestedMinor,
					}, deskNowMs)
				}
				return fmt.Errorf("%w (approved=%s, got=%s)", ErrApprovalPayloadMismatch, apr.PayloadHash, payloadHash)
			}
			// Single-use approval: consume atomically with reservation.
			if !d.SkipIdempotencyCheck {
				if _, err := x.Exec(`UPDATE approvals SET decision = ? WHERE approval_id = ?`, ApprovalConsumed, approvalID); err != nil {
					return err
				}
			}
		case VerdictEligibleWithinLimit:
			// Permitted within policy & auto-cap.
		default:
			return fmt.Errorf("unexpected verdict %q", ev.Verdict)
		}

		// 1d. Write durable reservation BEFORE touching upstream payment gateway.
		reserved = ActionRecord{
			IdempotencyKey: idemKey,
			TicketID:       normTicket.TicketID,
			OrderID:        normTicket.OrderID,
			Action:         normTicket.Action,
			AmountMinor:    normTicket.RequestedMinor,
			Currency:       ev.Currency,
			PolicyID:       policy.PolicyID,
			PolicyVersion:  policy.Version,
			PolicyHash:     policy.SHA256,
			Status:         ActionStatusPendingReconciliation,
			RequestedBy:    normTicket.RequestedBy,
			ApprovalID:     approvalID,
			CreatedAtMs:    deskNowMs,
			UpdatedAtMs:    deskNowMs,
		}
		_, err = x.Exec(`
			INSERT INTO actions (
				idempotency_key, ticket_id, order_id, action,
				amount_minor, currency, policy_id, policy_version, policy_hash,
				status, upstream_ref, requested_by, approval_id, error_message,
				created_at_ms, updated_at_ms
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', ?, ?, '', ?, ?)
			ON CONFLICT(idempotency_key) DO UPDATE SET
				status = excluded.status,
				amount_minor = excluded.amount_minor,
				policy_hash = excluded.policy_hash,
				approval_id = excluded.approval_id,
				error_message = '',
				updated_at_ms = excluded.updated_at_ms
		`,
			reserved.IdempotencyKey, reserved.TicketID, reserved.OrderID, reserved.Action,
			reserved.AmountMinor, reserved.Currency, reserved.PolicyID, reserved.PolicyVersion, reserved.PolicyHash,
			reserved.Status, reserved.RequestedBy, reserved.ApprovalID,
			reserved.CreatedAtMs, reserved.UpdatedAtMs,
		)
		if err != nil {
			return err
		}
		return appendAuditTx(x, reserved.TicketID, reserved.OrderID, "payout_reserved", reserved.RequestedBy, map[string]any{
			"idempotency_key": idemKey,
			"payload_hash":    payloadHash,
			"amount_minor":    reserved.AmountMinor,
			"approval_id":     approvalID,
		}, deskNowMs)
	})
	if auditRejection != nil {
		auditRejection()
	}
	if err != nil {
		return ExecuteResult{
			IdempotencyKey: idemKey,
			PayloadHash:    payloadHash,
			Evaluation:     ev,
		}, err
	}
	if approvalExpired {
		return ExecuteResult{
			IdempotencyKey: idemKey,
			PayloadHash:    payloadHash,
			Evaluation:     ev,
		}, ErrApprovalExpired
	}
	if replayed != nil {
		return ExecuteResult{
			Status:         replayed.Status,
			Replayed:       true,
			IdempotencyKey: replayed.IdempotencyKey,
			PayloadHash:    payloadHash,
			UpstreamRef:    replayed.UpstreamRef,
			Action:         *replayed,
			Evaluation:     ev,
		}, nil
	}

	// Step 2: Invoke upstream payout executor outside the DB lock.
	receipt, execErr := d.Executor.ExecutePayout(ctx, PayoutRequest{
		IdempotencyKey: idemKey,
		TicketID:       normTicket.TicketID,
		OrderID:        normTicket.OrderID,
		Action:         normTicket.Action,
		AmountMinor:    normTicket.RequestedMinor,
		Currency:       ev.Currency,
		Reason:         normTicket.Reason,
		PolicyHash:     policy.SHA256,
		RequestedBy:    normTicket.RequestedBy,
		ApprovalID:     approvalID,
	})
	doneMs := d.NowMs()

	if execErr != nil {
		// Upstream Guard held the payout for reviewer approval (HTTP 202): money has NOT moved.
		if errors.Is(execErr, ErrApprovalRequired) {
			_ = d.Ledger.inTx(func(x sqlExec) error {
				_, _ = x.Exec(`UPDATE actions SET status = ?, error_message = ?, updated_at_ms = ? WHERE idempotency_key = ?`,
					ActionStatusFailedConfirmed, execErr.Error(), doneMs, idemKey)
				return appendAuditTx(x, reserved.TicketID, reserved.OrderID, "payout_held_by_guard", reserved.RequestedBy, map[string]any{
					"idempotency_key": idemKey,
					"error":           execErr.Error(),
				}, doneMs)
			})
			reserved.Status = ActionStatusFailedConfirmed
			reserved.ErrorMessage = execErr.Error()
			reserved.UpdatedAtMs = doneMs
			return ExecuteResult{
				Status:         ActionStatusFailedConfirmed,
				IdempotencyKey: idemKey,
				PayloadHash:    payloadHash,
				Action:         reserved,
				Evaluation:     ev,
			}, execErr
		}

		// Lost acknowledgement or deadline/network uncertainty: KEEP status = pending_reconciliation.
		if errors.Is(execErr, ErrLostAcknowledgement) || errors.Is(execErr, context.DeadlineExceeded) || !errors.Is(execErr, ErrUpstreamRejected) {
			_ = d.Ledger.inTx(func(x sqlExec) error {
				_, _ = x.Exec(`UPDATE actions SET error_message = ?, updated_at_ms = ? WHERE idempotency_key = ?`, execErr.Error(), doneMs, idemKey)
				return appendAuditTx(x, reserved.TicketID, reserved.OrderID, "payout_lost_ack_held", reserved.RequestedBy, map[string]any{
					"idempotency_key": idemKey,
					"error":           execErr.Error(),
				}, doneMs)
			})
			reserved.ErrorMessage = execErr.Error()
			reserved.UpdatedAtMs = doneMs
			return ExecuteResult{
				Status:         ActionStatusPendingReconciliation,
				IdempotencyKey: idemKey,
				PayloadHash:    payloadHash,
				Action:         reserved,
				Evaluation:     ev,
			}, fmt.Errorf("%w: %v", ErrLostAcknowledgement, execErr)
		}

		// Definitive upstream rejection before money moved.
		_ = d.Ledger.inTx(func(x sqlExec) error {
			_, _ = x.Exec(`UPDATE actions SET status = ?, error_message = ?, updated_at_ms = ? WHERE idempotency_key = ?`,
				ActionStatusFailedConfirmed, execErr.Error(), doneMs, idemKey)
			return appendAuditTx(x, reserved.TicketID, reserved.OrderID, "payout_failed_confirmed", reserved.RequestedBy, map[string]any{
				"idempotency_key": idemKey,
				"error":           execErr.Error(),
			}, doneMs)
		})
		reserved.Status = ActionStatusFailedConfirmed
		reserved.ErrorMessage = execErr.Error()
		reserved.UpdatedAtMs = doneMs
		return ExecuteResult{
			Status:         ActionStatusFailedConfirmed,
			IdempotencyKey: idemKey,
			PayloadHash:    payloadHash,
			Action:         reserved,
			Evaluation:     ev,
		}, execErr
	}

	// Step 3: Commit upstream receipt.
	reserved.Status = ActionStatusSucceeded
	reserved.UpstreamRef = receipt.UpstreamRef
	reserved.UpdatedAtMs = doneMs
	if err := d.Ledger.inTx(func(x sqlExec) error {
		_, err := x.Exec(`UPDATE actions SET status = ?, upstream_ref = ?, updated_at_ms = ? WHERE idempotency_key = ?`,
			ActionStatusSucceeded, receipt.UpstreamRef, doneMs, idemKey)
		if err != nil {
			return err
		}
		return appendAuditTx(x, reserved.TicketID, reserved.OrderID, "payout_succeeded", reserved.RequestedBy, map[string]any{
			"idempotency_key": idemKey,
			"upstream_ref":    receipt.UpstreamRef,
			"amount_minor":    reserved.AmountMinor,
			"currency":        reserved.Currency,
		}, doneMs)
	}); err != nil {
		return ExecuteResult{}, err
	}

	return ExecuteResult{
		Status:         ActionStatusSucceeded,
		Replayed:       false,
		IdempotencyKey: idemKey,
		PayloadHash:    payloadHash,
		UpstreamRef:    receipt.UpstreamRef,
		Action:         reserved,
		Evaluation:     ev,
	}, nil
}

// ReconcilePending resolves a pending_reconciliation action after a person checks
// the upstream payment gateway ("happened" or "did_not_happen").
func (d *Desk) ReconcilePending(ctx context.Context, idemKey, resolution, upstreamRef, reviewerID string) (ActionRecord, error) {
	_ = ctx
	idemKey = strings.TrimSpace(idemKey)
	resolution = strings.ToLower(strings.TrimSpace(resolution))
	reviewerID = strings.TrimSpace(reviewerID)
	if idemKey == "" || reviewerID == "" {
		return ActionRecord{}, errors.New("idempotency_key and reviewer_id are required")
	}
	if !d.isAllowedReviewer(reviewerID) {
		return ActionRecord{}, fmt.Errorf("%w: %s", ErrUnauthorizedReviewer, reviewerID)
	}
	var newStatus string
	switch resolution {
	case "happened":
		newStatus = ActionStatusSucceeded
	case "did_not_happen":
		newStatus = ActionStatusFailedConfirmed
	default:
		return ActionRecord{}, errors.New(`resolution must be "happened" or "did_not_happen"`)
	}

	nowMs := d.NowMs()
	var updated ActionRecord
	err := d.Ledger.inTx(func(x sqlExec) error {
		row := x.QueryRow(`
			SELECT idempotency_key, ticket_id, order_id, action,
			       amount_minor, currency, policy_id, policy_version, policy_hash,
			       status, upstream_ref, requested_by, approval_id, error_message,
			       created_at_ms, updated_at_ms
			FROM actions
			WHERE idempotency_key = ?
		`, idemKey)
		rec, err := scanActionRow(row)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("action %s not found", idemKey)
		}
		if err != nil {
			return err
		}
		if rec.Status != ActionStatusPendingReconciliation {
			return fmt.Errorf("action %s is %s, not pending_reconciliation", idemKey, rec.Status)
		}
		rec.Status = newStatus
		if upstreamRef != "" {
			rec.UpstreamRef = upstreamRef
		}
		rec.UpdatedAtMs = nowMs
		_, err = x.Exec(`UPDATE actions SET status = ?, upstream_ref = ?, updated_at_ms = ? WHERE idempotency_key = ?`,
			rec.Status, rec.UpstreamRef, nowMs, idemKey)
		if err != nil {
			return err
		}
		updated = rec
		return appendAuditTx(x, rec.TicketID, rec.OrderID, "reconciled_"+resolution, reviewerID, map[string]any{
			"idempotency_key": idemKey,
			"upstream_ref":    rec.UpstreamRef,
			"new_status":      newStatus,
		}, nowMs)
	})
	if err != nil {
		return ActionRecord{}, err
	}
	return updated, nil
}
