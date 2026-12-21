package refunddesk

// replay.go runs a company's past refunds and store credits back through the
// desk's own rules, read-only, and counts the money the rules would have
// stopped or held. It is the sales opener for this template: before a support
// team turns anything on, they export last month's payouts as a CSV and see
// concrete findings (paid twice, refund plus credit on one ticket, paid after
// the return window, paid for a reason the policy does not cover) priced in
// their own money.
//
// Why it reuses evaluateInternal and the SQLite ledger instead of a separate
// rule copy: the replay must give exactly the verdict the live desk would give.
// A second copy of the rules would drift. Each past payout is evaluated with
// persist=false (nothing written for the evaluation), then recorded as it
// actually happened in a throwaway ledger and billing state, so later rows see
// the earlier payouts the way the live desk would have. No money moves and no
// network call is made: billing is an in-memory stand-in built from the CSV.

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"html"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ReplayRow is one past refund or store credit read from the payouts CSV.
type ReplayRow struct {
	Line        int    `json:"line"`
	TicketID    string `json:"ticket_id"`
	OrderID     string `json:"order_id"`
	Action      string `json:"action"`
	AmountMinor int64  `json:"amount_minor"`
	Currency    string `json:"currency"`
	Reason      string `json:"reason"`
	PlanTier    string `json:"plan_tier,omitempty"`
	OrderPaid   int64  `json:"order_paid_minor"`
	PurchasedMs int64  `json:"purchased_at_ms"`
	TicketMs    int64  `json:"ticket_created_at_ms"`
	PaidMs      int64  `json:"paid_at_ms"`
}

// Replay finding keys. Every past payout gets exactly one.
const (
	FindingPaidTwice       = "paid_twice"
	FindingRefundAndCredit = "refund_and_credit"
	FindingOutsideWindow   = "outside_window"
	FindingAgainstPolicy   = "against_policy"
	FindingNeedsOK         = "needs_ok"
	FindingRoutine         = "routine"
)

// replayLeakFindings are the findings that count as money the rules would have
// stopped or held. needs_ok (above the auto limit) and routine are not leaks.
var replayLeakFindings = []string{FindingPaidTwice, FindingRefundAndCredit, FindingOutsideWindow, FindingAgainstPolicy}

// replayFindingLabels are the plain words a support lead reads in the report.
var replayFindingLabels = map[string]string{
	FindingPaidTwice:       "Paid twice, or more than the order had left",
	FindingRefundAndCredit: "Got both a refund and a store credit",
	FindingOutsideWindow:   "Paid after the return window",
	FindingAgainstPolicy:   "Paid for a reason or plan your policy does not cover",
	FindingNeedsOK:         "Would wait for your OK (above the auto limit or an exception)",
	FindingRoutine:         "Would close on its own",
}

// ReplayItem is the desk's verdict for one past payout.
type ReplayItem struct {
	ReplayRow
	Finding       string   `json:"finding"`
	Verdict       string   `json:"verdict"`
	Reasons       []string `json:"reasons"`
	PolicyVersion string   `json:"policy_version,omitempty"`
}

// ReplayFindingTotal counts and prices one finding, per currency.
type ReplayFindingTotal struct {
	Finding string           `json:"finding"`
	Label   string           `json:"label"`
	Count   int              `json:"count"`
	Minor   map[string]int64 `json:"minor_by_currency"`
}

// ReplayReport is the whole read-only replay result.
type ReplayReport struct {
	CompanyName string               `json:"company_name"`
	Total       int                  `json:"total"`
	PaidMinor   map[string]int64     `json:"paid_minor_by_currency"`
	LeakCount   int                  `json:"leak_count"`
	LeakMinor   map[string]int64     `json:"leak_minor_by_currency"`
	Findings    []ReplayFindingTotal `json:"findings"`
	Items       []ReplayItem         `json:"items"`
}

// replayRequired are the CSV columns every payouts file must have. currency,
// paid_on and plan_tier are optional.
var replayRequired = []string{"ticket_id", "order_id", "action", "amount", "reason", "order_paid", "purchased_on", "ticket_on"}

// ParseReplayCSV reads a past-payouts CSV. Amounts are in whole currency units
// with up to two decimals ("1499" or "1,499.50"); dates are YYYY-MM-DD (UTC) or
// RFC 3339. It returns every line error at once so the owner fixes the file in
// one pass.
func ParseReplayCSV(r io.Reader, defaultCurrency string) ([]ReplayRow, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	records, err := cr.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("read payouts CSV: %w", err)
	}
	if len(records) == 0 {
		return nil, errors.New("payouts CSV is empty")
	}
	col := map[string]int{}
	for i, h := range records[0] {
		h = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		col[h] = i
	}
	var missing []string
	for _, name := range replayRequired {
		if _, ok := col[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("payouts CSV is missing column(s): %s", strings.Join(missing, ", "))
	}
	get := func(rec []string, name string) string {
		i, ok := col[name]
		if !ok || i >= len(rec) {
			return ""
		}
		return strings.TrimSpace(rec[i])
	}

	var rows []ReplayRow
	var problems []string
	orderPaidSeen := map[string]ReplayRow{}
	for n, rec := range records[1:] {
		line := n + 2
		if len(rec) == 1 && strings.TrimSpace(rec[0]) == "" {
			continue
		}
		row := ReplayRow{
			Line:     line,
			TicketID: get(rec, "ticket_id"),
			OrderID:  get(rec, "order_id"),
			Action:   strings.ToLower(get(rec, "action")),
			Currency: strings.ToUpper(get(rec, "currency")),
			Reason:   strings.ToLower(get(rec, "reason")),
			PlanTier: strings.ToLower(get(rec, "plan_tier")),
		}
		if row.Currency == "" {
			row.Currency = strings.ToUpper(strings.TrimSpace(defaultCurrency))
		}
		bad := func(format string, a ...any) {
			problems = append(problems, fmt.Sprintf("line %d: %s", line, fmt.Sprintf(format, a...)))
		}
		if row.TicketID == "" {
			bad("ticket_id is empty")
		}
		if row.OrderID == "" {
			bad("order_id is empty")
		}
		if row.Action != ActionRefund && row.Action != ActionCredit {
			bad("action must be refund or credit (got %q)", row.Action)
		}
		var perr error
		if row.AmountMinor, perr = parseMinor(get(rec, "amount")); perr != nil || row.AmountMinor <= 0 {
			bad("amount %q is not a positive amount", get(rec, "amount"))
		}
		if row.OrderPaid, perr = parseMinor(get(rec, "order_paid")); perr != nil || row.OrderPaid <= 0 {
			bad("order_paid %q is not a positive amount", get(rec, "order_paid"))
		}
		if row.PurchasedMs, perr = parseReplayDate(get(rec, "purchased_on")); perr != nil {
			bad("purchased_on %q is not a date (use YYYY-MM-DD)", get(rec, "purchased_on"))
		}
		if row.TicketMs, perr = parseReplayDate(get(rec, "ticket_on")); perr != nil {
			bad("ticket_on %q is not a date (use YYYY-MM-DD)", get(rec, "ticket_on"))
		}
		row.PaidMs = row.TicketMs
		if v := get(rec, "paid_on"); v != "" {
			if row.PaidMs, perr = parseReplayDate(v); perr != nil {
				bad("paid_on %q is not a date (use YYYY-MM-DD)", v)
			}
		}
		// One order has one paid amount; a mismatch means a bad export, and
		// guessing which line is right would change the findings.
		if prev, ok := orderPaidSeen[row.OrderID]; ok && row.OrderID != "" && row.OrderPaid > 0 {
			if prev.OrderPaid != row.OrderPaid || prev.PurchasedMs != row.PurchasedMs {
				bad("order %s has a different order_paid or purchased_on than line %d", row.OrderID, prev.Line)
			}
		} else if row.OrderID != "" {
			orderPaidSeen[row.OrderID] = row
		}
		rows = append(rows, row)
	}
	if len(problems) > 0 {
		return nil, errors.New(strings.Join(problems, "\n"))
	}
	if len(rows) == 0 {
		return nil, errors.New("payouts CSV has a header but no rows")
	}
	return rows, nil
}

// parseMinor turns "1,499.50" into 149950 without floating point.
func parseMinor(s string) (int64, error) {
	s = strings.ReplaceAll(strings.TrimSpace(s), ",", "")
	if s == "" {
		return 0, errors.New("empty")
	}
	whole, frac, hasFrac := strings.Cut(s, ".")
	if hasFrac && (len(frac) == 0 || len(frac) > 2) {
		return 0, errors.New("use at most two decimals")
	}
	for len(frac) < 2 {
		frac += "0"
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || w < 0 {
		return 0, errors.New("not a number")
	}
	f, err := strconv.ParseInt(frac, 10, 64)
	if err != nil || f < 0 {
		return 0, errors.New("not a number")
	}
	return w*100 + f, nil
}

func parseReplayDate(s string) (int64, error) {
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC().UnixMilli(), nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0, err
	}
	return t.UTC().UnixMilli(), nil
}

// replayBilling is the in-memory stand-in for the billing system during a
// replay. It starts each order at its paid amount with nothing refunded, and
// RunReplay adds each past payout after evaluating it.
type replayBilling struct {
	orders map[string]UpstreamOrderState
}

func (b *replayBilling) LookupOrder(_ context.Context, orderID, _ string) (UpstreamOrderState, error) {
	st, ok := b.orders[orderID]
	if !ok {
		return UpstreamOrderState{}, ErrOrderNotFound
	}
	return st, nil
}

// replayFinding maps the desk's verdict and reasons to one plain finding.
func replayFinding(ev Evaluation) string {
	switch ev.Verdict {
	case VerdictEligibleWithinLimit:
		return FindingRoutine
	case VerdictHoldForReviewer:
		for _, r := range ev.Reasons {
			if r == "outside_return_window" {
				return FindingOutsideWindow
			}
		}
		return FindingNeedsOK
	}
	for _, r := range ev.Reasons {
		switch r {
		case "mutual_exclusion_ticket_already_credited", "mutual_exclusion_ticket_already_refunded":
			return FindingRefundAndCredit
		case "ticket_already_refunded", "ticket_already_credited",
			"order_already_refunded_externally",
			"order_partially_refunded_externally_insufficient_balance",
			"requested_exceeds_remaining_balance":
			return FindingPaidTwice
		}
	}
	return FindingAgainstPolicy
}

// RunReplay replays rows (oldest payout first) against settings' policies in a
// fresh ledger under dataDir. Pass a temporary directory; the caller removes it.
func RunReplay(dataDir string, settings SettingsFile, rows []ReplayRow) (ReplayReport, error) {
	if len(settings.Policies) == 0 {
		return ReplayReport{}, errors.New("settings have no policies to replay against")
	}
	ledger, err := OpenLedger(dataDir)
	if err != nil {
		return ReplayReport{}, err
	}
	defer ledger.Close()

	billing := &replayBilling{orders: map[string]UpstreamOrderState{}}
	for _, r := range rows {
		if _, ok := billing.orders[r.OrderID]; !ok {
			billing.orders[r.OrderID] = UpstreamOrderState{
				OrderID:       r.OrderID,
				Currency:      r.Currency,
				PaidMinor:     r.OrderPaid,
				PurchasedAtMs: r.PurchasedMs,
				PlanTier:      r.PlanTier,
			}
		}
	}
	// Executor is nil: the replay never calls Execute, so nothing can pay out.
	desk := NewDesk(DeskConfig{CompanyName: settings.CompanyName, LiveMoneyMovement: true}, ledger, billing, nil)
	for _, p := range settings.Policies {
		if _, err := desk.Policies.UpsertPolicy(p); err != nil {
			return ReplayReport{}, err
		}
	}

	ordered := append([]ReplayRow(nil), rows...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].PaidMs != ordered[j].PaidMs {
			return ordered[i].PaidMs < ordered[j].PaidMs
		}
		return ordered[i].TicketMs < ordered[j].TicketMs
	})

	report := ReplayReport{
		CompanyName: settings.CompanyName,
		PaidMinor:   map[string]int64{},
		LeakMinor:   map[string]int64{},
	}
	totals := map[string]*ReplayFindingTotal{}
	for _, key := range []string{FindingPaidTwice, FindingRefundAndCredit, FindingOutsideWindow, FindingAgainstPolicy, FindingNeedsOK, FindingRoutine} {
		totals[key] = &ReplayFindingTotal{Finding: key, Label: replayFindingLabels[key], Minor: map[string]int64{}}
	}
	leak := map[string]bool{}
	for _, k := range replayLeakFindings {
		leak[k] = true
	}

	ctx := context.Background()
	for n, r := range ordered {
		ev, _, err := desk.evaluateInternal(ctx, TicketRequest{
			TicketID:        r.TicketID,
			OrderID:         r.OrderID,
			Action:          r.Action,
			RequestedMinor:  r.AmountMinor,
			Currency:        r.Currency,
			Reason:          r.Reason,
			PlanTier:        r.PlanTier,
			PurchaseAtMs:    r.PurchasedMs,
			TicketCreatedMs: r.TicketMs,
			RequestedBy:     "replay",
			ReviewedAtMs:    r.PaidMs,
		}, false)
		if err != nil {
			return ReplayReport{}, fmt.Errorf("line %d: %w", r.Line, err)
		}
		finding := replayFinding(ev)
		report.Items = append(report.Items, ReplayItem{
			ReplayRow:     r,
			Finding:       finding,
			Verdict:       ev.Verdict,
			Reasons:       ev.Reasons,
			PolicyVersion: ev.PolicyVersion,
		})
		report.Total++
		report.PaidMinor[r.Currency] += r.AmountMinor
		t := totals[finding]
		t.Count++
		t.Minor[r.Currency] += r.AmountMinor
		if leak[finding] {
			report.LeakCount++
			report.LeakMinor[r.Currency] += r.AmountMinor
		}

		// Record the payout as it really happened, so later rows see it. The
		// upstream ref matches on both sides so computeSummary counts it once.
		ref := fmt.Sprintf("past_%d", n+1)
		if err := recordPastPayout(ledger, r, ref, ev.PolicyHash); err != nil {
			return ReplayReport{}, err
		}
		st := billing.orders[r.OrderID]
		if r.Action == ActionRefund {
			st.RefundedMinor += r.AmountMinor
			st.ExternalRefundRefs = append(st.ExternalRefundRefs, ref)
		} else {
			st.CreditedMinor += r.AmountMinor
			st.ExternalCreditRefs = append(st.ExternalCreditRefs, ref)
		}
		billing.orders[r.OrderID] = st
	}
	for _, key := range []string{FindingPaidTwice, FindingRefundAndCredit, FindingOutsideWindow, FindingAgainstPolicy, FindingNeedsOK, FindingRoutine} {
		report.Findings = append(report.Findings, *totals[key])
	}
	return report, nil
}

// recordPastPayout writes one historical payout into the throwaway replay
// ledger. The key is per row (not IdempotencyKey) so a real duplicate in the
// history is kept as a second action instead of overwriting the first.
func recordPastPayout(l *Ledger, r ReplayRow, ref, policyHash string) error {
	_, err := l.db.Exec(`
		INSERT INTO actions (
			idempotency_key, ticket_id, order_id, action,
			amount_minor, currency, policy_id, policy_version, policy_hash,
			status, upstream_ref, requested_by, approval_id, error_message,
			created_at_ms, updated_at_ms
		) VALUES (?, ?, ?, ?, ?, ?, '', '', ?, ?, ?, 'replay', '', '', ?, ?)`,
		"replay:"+ref, r.TicketID, r.OrderID, r.Action,
		r.AmountMinor, r.Currency, policyHash,
		ActionStatusSucceeded, ref, r.PaidMs, r.PaidMs,
	)
	return err
}

// FormatMinor prints 149950 as "1,499.50" and 150000 as "1,500".
func FormatMinor(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole := strconv.FormatInt(minor/100, 10)
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String()
	if p := minor % 100; p != 0 {
		out += fmt.Sprintf(".%02d", p)
	}
	if neg {
		out = "-" + out
	}
	return out
}

// formatMoney prints a per-currency total as "16,195 INR" (or "a INR + b USD").
func formatMoney(m map[string]int64) string {
	if len(m) == 0 {
		return "0"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, FormatMinor(m[k])+" "+k)
	}
	return strings.Join(parts, " + ")
}

// ReplayText is the plain-English report a support lead reads.
func ReplayText(rep ReplayReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Refund desk replay for %s\n", rep.CompanyName)
	fmt.Fprintf(&b, "%d past refunds and credits, %s paid out.\n\n", rep.Total, formatMoney(rep.PaidMinor))
	if rep.LeakCount == 0 {
		b.WriteString("Your rules would not have stopped or held any of them.\n")
	} else {
		fmt.Fprintf(&b, "Your rules would have stopped or held %d of them, %s.\n", rep.LeakCount, formatMoney(rep.LeakMinor))
	}
	for _, f := range rep.Findings {
		money := ""
		if f.Count > 0 {
			money = formatMoney(f.Minor)
		}
		fmt.Fprintf(&b, "  %-62s %3d   %s\n", f.Label, f.Count, money)
	}
	b.WriteString("\nThis replay is read-only. It changes nothing and moves no money.\n")
	return b.String()
}

// ReplayCSV is one line per past payout with its finding, for the owner to
// sort and check by hand.
func ReplayCSV(rep ReplayReport) string {
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{"line", "ticket_id", "order_id", "action", "amount", "currency", "paid_on", "finding", "what_it_means", "rule_reasons", "policy_version"})
	for _, it := range rep.Items {
		_ = w.Write([]string{
			strconv.Itoa(it.Line), it.TicketID, it.OrderID, it.Action,
			strings.ReplaceAll(FormatMinor(it.AmountMinor), ",", ""), it.Currency,
			time.UnixMilli(it.PaidMs).UTC().Format("2006-01-02"),
			it.Finding, replayFindingLabels[it.Finding],
			strings.Join(it.Reasons, " "), it.PolicyVersion,
		})
	}
	w.Flush()
	return b.String()
}

// ReplayHTML is the same report as a self-contained, printable page (no
// scripts, fonts or outside styles), in the dossier's look, for a builder to
// leave with the client after the first meeting. Leak rows are tinted so the
// support lead sees them first.
func ReplayHTML(rep ReplayReport) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"en\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n")
	b.WriteString("<title>Refund replay · " + esc(rep.CompanyName) + "</title>\n")
	b.WriteString(`<style>
body{font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;max-width:860px;margin:24px auto;padding:0 16px;color:#111827;line-height:1.45}
h1{margin:0 0 6px;font-size:1.5rem}
h2{margin:26px 0 8px;font-size:1.05rem;border-bottom:1px solid #e5e7eb;padding-bottom:4px}
.meta{color:#4b5563;font-size:.9rem}
.big{display:flex;flex-wrap:wrap;gap:12px;margin:18px 0}
.big div{flex:1 1 220px;padding:14px 16px;border:1px solid #e5e7eb;border-radius:8px}
.big b{display:block;font-size:1.6rem}
.big .leak{background:#fef2f2;border-color:#fecaca}
.big .leak b{color:#991b1b}
table{width:100%;border-collapse:collapse;font-size:.9rem}
th,td{text-align:left;padding:6px 8px;border-bottom:1px solid #e5e7eb;vertical-align:top}
td.n{text-align:right;white-space:nowrap}
tr.leak td{background:#fef2f2}
.note{margin-top:24px;padding:10px 12px;background:#f9fafb;border:1px solid #e5e7eb;border-radius:6px;font-size:.85rem}
@media print{body{margin:0}}
</style>`)
	b.WriteString("\n</head>\n<body>\n")
	b.WriteString("<h1>Past refunds and credits, checked against your rules</h1>\n")
	b.WriteString("<div class=\"meta\">" + esc(rep.CompanyName) + " · read-only replay · nothing was changed and no money moved</div>\n")

	b.WriteString("<div class=\"big\">")
	b.WriteString(fmt.Sprintf("<div><b>%d</b>refunds and credits, %s paid out</div>", rep.Total, esc(formatMoney(rep.PaidMinor))))
	b.WriteString(fmt.Sprintf("<div class=\"leak\"><b>%s</b>%d of them your rules would have stopped or held</div>", esc(formatMoney(rep.LeakMinor)), rep.LeakCount))
	b.WriteString("</div>\n")

	leak := map[string]bool{}
	for _, k := range replayLeakFindings {
		leak[k] = true
	}
	b.WriteString("<h2>What the rules found</h2>\n<table><tbody>")
	for _, f := range rep.Findings {
		cls, money := "", ""
		if leak[f.Finding] && f.Count > 0 {
			cls = " class=\"leak\""
		}
		if f.Count > 0 {
			money = formatMoney(f.Minor)
		}
		b.WriteString(fmt.Sprintf("<tr%s><td>%s</td><td class=\"n\">%d</td><td class=\"n\">%s</td></tr>", cls, esc(f.Label), f.Count, esc(money)))
	}
	b.WriteString("</tbody></table>\n")

	b.WriteString("<h2>Each payout</h2>\n<table><thead><tr><th>Paid on</th><th>Ticket</th><th>Order</th><th>Type</th><th class=\"n\">Amount</th><th>Finding</th></tr></thead><tbody>")
	for _, it := range rep.Items {
		cls := ""
		if leak[it.Finding] {
			cls = " class=\"leak\""
		}
		b.WriteString(fmt.Sprintf("<tr%s><td>%s</td><td>%s</td><td>%s</td><td>%s</td><td class=\"n\">%s %s</td><td>%s</td></tr>",
			cls, time.UnixMilli(it.PaidMs).UTC().Format("2 Jan 2006"), esc(it.TicketID), esc(it.OrderID), esc(it.Action),
			esc(FormatMinor(it.AmountMinor)), esc(it.Currency), esc(replayFindingLabels[it.Finding])))
	}
	b.WriteString("</tbody></table>\n")
	b.WriteString("<p class=\"note\">Each payout was checked with the same rule code the refund desk runs live, using the policy in force on the ticket date. The numbers are only as complete as the export: a payout missing from the file is not counted.</p>\n")
	b.WriteString("</body>\n</html>\n")
	return b.String()
}
