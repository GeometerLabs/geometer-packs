package refunddesk

// replay_test.go checks the read-only replay against the template's own example
// settings and past-payouts CSV, so the sample a builder shows a client is the
// sample the tests prove. Expected findings for each line are listed in the
// test so a rule change that shifts a verdict shows up here.

import (
	"os"
	"strings"
	"testing"
)

const (
	replayTemplateDir = "../../../templates/support/policy-refund-desk/"
)

func loadReplaySample(t *testing.T) (SettingsFile, []ReplayRow) {
	t.Helper()
	settings, err := LoadSettingsFile(replayTemplateDir + "settings/acme-saas.example.json")
	if err != nil {
		t.Fatalf("LoadSettingsFile: %v", err)
	}
	f, err := os.Open(replayTemplateDir + "examples/past-payouts.example.csv")
	if err != nil {
		t.Fatalf("open sample: %v", err)
	}
	defer f.Close()
	rows, err := ParseReplayCSV(f, settings.Currency)
	if err != nil {
		t.Fatalf("ParseReplayCSV: %v", err)
	}
	return settings, rows
}

func TestReplaySampleFindings(t *testing.T) {
	settings, rows := loadReplaySample(t)
	rep, err := RunReplay(t.TempDir(), settings, rows)
	if err != nil {
		t.Fatalf("RunReplay: %v", err)
	}

	want := map[int]string{
		2:  FindingRoutine,         // first refund, within window and cap
		3:  FindingPaidTwice,       // same ticket refunded again
		4:  FindingOutsideWindow,   // 33 days after purchase, v2 window is 14
		5:  FindingRoutine,         // store credit
		6:  FindingRefundAndCredit, // refund on a ticket that already got a credit
		7:  FindingNeedsOK,         // 3,000 above the 1,500 auto limit
		8:  FindingAgainstPolicy,   // changed_mind is not an eligible reason
		9:  FindingRoutine,         // duplicate charge refunded
		10: FindingPaidTwice,       // second ticket, same order, already fully refunded
		11: FindingAgainstPolicy,   // non-refundable plan
	}
	if len(rep.Items) != len(want) {
		t.Fatalf("items = %d, want %d", len(rep.Items), len(want))
	}
	for _, it := range rep.Items {
		if it.Finding != want[it.Line] {
			t.Errorf("line %d (%s): finding %s (reasons %v), want %s", it.Line, it.TicketID, it.Finding, it.Reasons, want[it.Line])
		}
	}

	if rep.PaidMinor["INR"] != 1619500 {
		t.Errorf("paid = %d, want 1619500", rep.PaidMinor["INR"])
	}
	// 999 + 1,499 paid twice, 800 refund-and-credit, 1,200 late, 700 + 4,999 against policy.
	if rep.LeakCount != 6 || rep.LeakMinor["INR"] != 1019700 {
		t.Errorf("leak = %d / %d, want 6 / 1019700", rep.LeakCount, rep.LeakMinor["INR"])
	}

	text := ReplayText(rep)
	for _, s := range []string{
		"10 past refunds and credits, 16,195 INR paid out.",
		"Your rules would have stopped or held 6 of them, 10,197 INR.",
		"Paid twice, or more than the order had left",
		"read-only",
	} {
		if !strings.Contains(text, s) {
			t.Errorf("text missing %q:\n%s", s, text)
		}
	}
	page := ReplayHTML(rep)
	for _, s := range []string{"<title>Refund replay · Acme SaaS</title>", "<b>10,197 INR</b>6 of them", "<tr class=\"leak\"><td>6 Nov 2026</td><td>T-101</td>"} {
		if !strings.Contains(page, s) {
			t.Errorf("HTML missing %q", s)
		}
	}
	out := ReplayCSV(rep)
	if !strings.Contains(out, "3,T-101,O-501,refund,999,INR,2026-11-06,paid_twice,") {
		t.Errorf("CSV missing the paid-twice line:\n%s", out)
	}
}

func TestReplayCSVLineErrors(t *testing.T) {
	in := "ticket_id,order_id,action,amount,reason,order_paid,purchased_on,ticket_on\n" +
		"T-1,O-1,refund,12.345,billing_error,100,2026-11-01,2026-11-02\n" +
		"T-2,O-1,swap,10,billing_error,200,01/11/2026,2026-11-02\n"
	_, err := ParseReplayCSV(strings.NewReader(in), "INR")
	if err == nil {
		t.Fatal("want line errors")
	}
	for _, s := range []string{
		`line 2: amount "12.345"`,
		`line 3: action must be refund or credit`,
		`line 3: purchased_on "01/11/2026"`,
		`line 3: order O-1 has a different order_paid`,
	} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("error missing %q:\n%v", s, err)
		}
	}

	_, err = ParseReplayCSV(strings.NewReader("ticket_id,order_id\nT-1,O-1\n"), "INR")
	if err == nil || !strings.Contains(err.Error(), "missing column(s): action, amount") {
		t.Errorf("missing-column error = %v", err)
	}
}

func TestFormatMinor(t *testing.T) {
	for in, want := range map[int64]string{0: "0", 99900: "999", 149950: "1,499.50", 1619500: "16,195", 123456789: "1,234,567.89"} {
		if got := FormatMinor(in); got != want {
			t.Errorf("FormatMinor(%d) = %q, want %q", in, got, want)
		}
	}
}
