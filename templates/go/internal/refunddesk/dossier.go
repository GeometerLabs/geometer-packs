package refunddesk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"strings"
	"time"
)

// PolicySnapshot captures the immutable policy metadata cited in a dossier.
type PolicySnapshot struct {
	PolicyID         string `json:"policy_id"`
	Version          string `json:"version"`
	EffectiveFromMs  int64  `json:"effective_from_ms"`
	EffectiveToMs    *int64 `json:"effective_to_ms,omitempty"`
	ReturnWindowDays int    `json:"return_window_days"`
	AutoCapMinor     int64  `json:"auto_cap_minor"`
	Currency         string `json:"currency"`
	SHA256           string `json:"sha256"`
}

// Dossier is an exportable, tamper-evident reviewer packet for one ticket.
type Dossier struct {
	Schema            int                 `json:"schema"`
	GeneratedAtMs     int64               `json:"generated_at_ms"`
	CompanyName       string              `json:"company_name"`
	LiveMoneyMovement bool                `json:"live_money_movement"`
	TicketID          string              `json:"ticket_id"`
	OrderID           string              `json:"order_id"`
	Verdict           string              `json:"verdict"`
	PolicyClause      string              `json:"policy_clause"`
	Policy            *PolicySnapshot     `json:"policy,omitempty"`
	UpstreamOrder     *UpstreamOrderState `json:"upstream_order,omitempty"`
	PriorActions      ActionSummary       `json:"prior_actions"`
	LatestEvaluation  *Evaluation         `json:"latest_evaluation,omitempty"`
	Actions           []ActionRecord      `json:"actions"`
	Approvals         []ApprovalRecord    `json:"approvals"`
	AuditTrail        []AuditEvent        `json:"audit_trail"`
	DossierSHA256     string              `json:"dossier_sha256"`
}

func computeDossierDigest(d Dossier) string {
	d.DossierSHA256 = ""
	raw, _ := json.Marshal(d)
	sum := sha256.Sum256(raw)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ExportDossier assembles a complete, sealed reviewer dossier for ticketID.
func (d *Desk) ExportDossier(ctx context.Context, ticketID string) (Dossier, error) {
	_ = ctx
	ticketID = strings.TrimSpace(ticketID)
	if ticketID == "" {
		return Dossier{}, errors.New("ticket_id is required")
	}

	ev, err := d.Ledger.LatestEvaluationByTicket(ticketID)
	if err != nil {
		return Dossier{}, err
	}
	actions, err := d.Ledger.ActionsByTicket(ticketID)
	if err != nil {
		return Dossier{}, err
	}
	approvals, err := d.Ledger.ApprovalsByTicket(ticketID)
	if err != nil {
		return Dossier{}, err
	}
	audit, err := d.Ledger.AuditEventsByTicket(ticketID)
	if err != nil {
		return Dossier{}, err
	}
	if ev == nil && len(actions) == 0 && len(approvals) == 0 && len(audit) == 0 {
		return Dossier{}, fmt.Errorf("no records found for ticket %q", ticketID)
	}

	dossier := Dossier{
		Schema:            1,
		GeneratedAtMs:     d.NowMs(),
		CompanyName:       d.Config.CompanyName,
		LiveMoneyMovement: d.Config.LiveMoneyMovement,
		TicketID:          ticketID,
		Actions:           actions,
		Approvals:         approvals,
		AuditTrail:        audit,
	}

	if ev != nil {
		dossier.OrderID = ev.OrderID
		dossier.Verdict = ev.Verdict
		dossier.PolicyClause = ev.PolicyClause
		dossier.UpstreamOrder = ev.UpstreamOrder
		dossier.PriorActions = ev.PriorActions
		dossier.LatestEvaluation = ev
		if ev.PolicyHash != "" {
			snap := &PolicySnapshot{
				PolicyID:         ev.PolicyID,
				Version:          ev.PolicyVersion,
				EffectiveFromMs:  ev.PolicyEffectiveFromMs,
				EffectiveToMs:    ev.PolicyEffectiveToMs,
				ReturnWindowDays: ev.ReturnWindowDays,
				AutoCapMinor:     ev.AutoCapMinor,
				Currency:         ev.Currency,
				SHA256:           ev.PolicyHash,
			}
			dossier.Policy = snap
		}
	} else if len(actions) > 0 {
		dossier.OrderID = actions[0].OrderID
		if p, perr := d.Policies.GetPolicyByHash(actions[0].PolicyHash); perr == nil {
			dossier.Policy = &PolicySnapshot{
				PolicyID:         p.PolicyID,
				Version:          p.Version,
				EffectiveFromMs:  p.EffectiveFromMs,
				EffectiveToMs:    p.EffectiveToMs,
				ReturnWindowDays: p.ReturnWindowDays,
				AutoCapMinor:     p.AutoCapMinor,
				Currency:         p.Currency,
				SHA256:           p.SHA256,
			}
		}
	} else if len(approvals) > 0 {
		dossier.OrderID = approvals[0].OrderID
	} else if len(audit) > 0 {
		dossier.OrderID = audit[0].OrderID
	}

	dossier.DossierSHA256 = computeDossierDigest(dossier)
	return dossier, nil
}

// RenderDossierJSON marshals a sealed dossier as pretty JSON.
func RenderDossierJSON(d Dossier) ([]byte, error) {
	if d.DossierSHA256 == "" {
		d.DossierSHA256 = computeDossierDigest(d)
	}
	return json.MarshalIndent(d, "", "  ")
}

// VerifyDossierJSON checks that a serialized dossier's DossierSHA256 matches its contents.
func VerifyDossierJSON(data []byte) (bool, error) {
	var d Dossier
	if err := json.Unmarshal(data, &d); err != nil {
		return false, err
	}
	if d.DossierSHA256 == "" {
		return false, nil
	}
	return computeDossierDigest(d) == d.DossierSHA256, nil
}

// RenderDossierHTML renders a self-contained, printable reviewer dossier HTML page
// with zero external scripts, fonts, or styles.
func RenderDossierHTML(d Dossier) string {
	esc := html.EscapeString
	var b strings.Builder
	mode := "Pilot (review-only — live payouts blocked)"
	if d.LiveMoneyMovement {
		mode = "Guarded live mode"
	}
	genTime := time.UnixMilli(d.GeneratedAtMs).UTC().Format(time.RFC3339)

	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<title>Refund Desk Dossier · " + esc(d.TicketID) + "</title>\n")
	b.WriteString(`<style>
body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;max-width:860px;margin:24px auto;padding:0 16px;color:#111827;line-height:1.45}
h1,h2{margin:0 0 8px}
h2{margin-top:22px;font-size:1.05rem;border-bottom:1px solid #e5e7eb;padding-bottom:4px}
.meta{color:#4b5563;font-size:.9rem;margin-bottom:16px}
.badge{display:inline-block;padding:3px 10px;border-radius:4px;font-weight:600;font-size:.85rem;background:#e5e7eb}
.eligible_within_limit{background:#dcfce7;color:#166534}
.hold_for_reviewer{background:#fef3c7;color:#92400e}
.blocked_already_acted,.blocked_out_of_policy{background:#fee2e2;color:#991b1b}
table{width:100%;border-collapse:collapse;margin-top:8px;font-size:.9rem}
th,td{text-align:left;padding:6px 8px;border-bottom:1px solid #e5e7eb;vertical-align:top}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.82rem;word-break:break-all}
.seal{margin-top:24px;padding:10px 12px;background:#f9fafb;border:1px solid #e5e7eb;border-radius:6px;font-size:.85rem}
</style>`)
	b.WriteString("\n</head>\n<body>\n")
	b.WriteString("<h1>Reviewer Dossier: " + esc(d.TicketID) + "</h1>\n")
	b.WriteString("<div class=\"meta\">" + esc(d.CompanyName) + " · Order <code>" + esc(d.OrderID) + "</code> · " + esc(mode) + " · Generated " + esc(genTime) + "</div>\n")

	b.WriteString("<p><span class=\"badge " + esc(d.Verdict) + "\">" + esc(d.Verdict) + "</span></p>\n")
	if d.PolicyClause != "" {
		b.WriteString("<p>" + esc(d.PolicyClause) + "</p>\n")
	}

	b.WriteString("<h2>Pinned Policy Version</h2>\n")
	if d.Policy != nil {
		b.WriteString("<table><tbody>")
		b.WriteString("<tr><th>Policy ID &amp; Version</th><td><code>" + esc(d.Policy.PolicyID) + "@" + esc(d.Policy.Version) + "</code></td></tr>")
		b.WriteString("<tr><th>Effective From</th><td>" + esc(formatDateUTC(d.Policy.EffectiveFromMs)) + "</td></tr>")
		b.WriteString("<tr><th>Return Window</th><td>" + fmt.Sprintf("%d days", d.Policy.ReturnWindowDays) + "</td></tr>")
		b.WriteString("<tr><th>Auto-Refund Cap</th><td>" + fmt.Sprintf("%d %s (minor)", d.Policy.AutoCapMinor, esc(d.Policy.Currency)) + "</td></tr>")
		b.WriteString("<tr><th>Policy SHA-256</th><td><code>" + esc(d.Policy.SHA256) + "</code></td></tr>")
		b.WriteString("</tbody></table>\n")
	} else {
		b.WriteString("<p>No policy version matched.</p>\n")
	}

	b.WriteString("<h2>Prior Actions Checked</h2>\n<table><tbody>")
	b.WriteString(fmt.Sprintf("<tr><th>Order Paid</th><td>%d (minor)</td></tr>", d.PriorActions.OrderPaidMinor))
	b.WriteString(fmt.Sprintf("<tr><th>Already Refunded</th><td>%d (minor)</td></tr>", d.PriorActions.AlreadyRefundedMinor))
	b.WriteString(fmt.Sprintf("<tr><th>Already Credited</th><td>%d (minor)</td></tr>", d.PriorActions.AlreadyCreditedMinor))
	b.WriteString(fmt.Sprintf("<tr><th>Remaining Refundable</th><td>%d (minor)</td></tr>", d.PriorActions.RemainingRefundableMinor))
	b.WriteString(fmt.Sprintf("<tr><th>Ticket Has Refund / Credit</th><td>%t / %t</td></tr>", d.PriorActions.TicketHasRefund, d.PriorActions.TicketHasCredit))
	if d.PriorActions.PendingReconciliationKey != "" {
		b.WriteString("<tr><th>Pending Reconciliation</th><td><code>" + esc(d.PriorActions.PendingReconciliationKey) + "</code></td></tr>")
	}
	b.WriteString("</tbody></table>\n")

	b.WriteString("<h2>Actions</h2>\n")
	if len(d.Actions) == 0 {
		b.WriteString("<p>No payout actions recorded.</p>\n")
	} else {
		b.WriteString("<table><thead><tr><th>Idempotency Key</th><th>Action</th><th>Amount</th><th>Status</th><th>Upstream Ref</th><th>Approval</th></tr></thead><tbody>")
		for _, a := range d.Actions {
			b.WriteString(fmt.Sprintf("<tr><td><code>%s</code></td><td>%s</td><td>%d %s</td><td>%s</td><td><code>%s</code></td><td><code>%s</code></td></tr>",
				esc(a.IdempotencyKey), esc(a.Action), a.AmountMinor, esc(a.Currency), esc(a.Status), esc(a.UpstreamRef), esc(a.ApprovalID)))
		}
		b.WriteString("</tbody></table>\n")
	}

	b.WriteString("<h2>Reviewer Approvals</h2>\n")
	if len(d.Approvals) == 0 {
		b.WriteString("<p>No reviewer approvals recorded.</p>\n")
	} else {
		b.WriteString("<table><thead><tr><th>Approval ID</th><th>Requested By</th><th>Reviewer</th><th>Decision</th><th>Amount</th><th>Bound Payload Hash</th></tr></thead><tbody>")
		for _, a := range d.Approvals {
			b.WriteString(fmt.Sprintf("<tr><td><code>%s</code></td><td>%s</td><td>%s</td><td>%s</td><td>%d %s</td><td><code>%s</code></td></tr>",
				esc(a.ApprovalID), esc(a.RequestedBy), esc(a.ReviewerID), esc(a.Decision), a.AmountMinor, esc(a.Currency), esc(a.PayloadHash)))
		}
		b.WriteString("</tbody></table>\n")
	}

	b.WriteString("<h2>Audit Trail</h2>\n")
	if len(d.AuditTrail) == 0 {
		b.WriteString("<p>No audit events.</p>\n")
	} else {
		b.WriteString("<table><thead><tr><th>Seq</th><th>Time (UTC)</th><th>Event</th><th>Actor</th><th>Detail</th></tr></thead><tbody>")
		for _, ev := range d.AuditTrail {
			ts := time.UnixMilli(ev.AtMs).UTC().Format(time.RFC3339)
			b.WriteString(fmt.Sprintf("<tr><td>%d</td><td>%s</td><td><code>%s</code></td><td>%s</td><td><code>%s</code></td></tr>",
				ev.Seq, esc(ts), esc(ev.EventType), esc(ev.Actor), esc(string(ev.Detail))))
		}
		b.WriteString("</tbody></table>\n")
	}

	b.WriteString("<div class=\"seal\"><strong>Dossier SHA-256:</strong> <code>" + esc(d.DossierSHA256) + "</code></div>\n")
	b.WriteString("</body>\n</html>\n")
	return b.String()
}
