package fees

// Tests for the --columns header mapping (invoices_columns.go): an accountant's export with its own header names passes through
// the same ParseInvoicesCSV checks as a standard file, and every way the mapping can be wrong is refused with a plain reason.

import (
	"strings"
	"testing"
)

func TestInvoiceColumnsMapAnAccountantExport(t *testing.T) {
	// A made-up export with its own header names, an extra column and a column already called "phone" that is not the mobile.
	export := "Party Name,Bill No,Bill Date,Pending Amount,Due Date,Mobile,phone\n" +
		"Rajesh Hardware,INV-2026-001,2026-11-15,18500,2026-12-15,+919845011111,080-2222\n" +
		"Mehta Traders,INV-2026-002,2026-11-18,9200,2026-12-18,+919845022222,\n"
	columns, err := ParseColumnsFlag("buyer=Party Name, invoice=Bill No, amount=Pending Amount, due=Due Date, phone=Mobile")
	if err != nil {
		t.Fatalf("ParseColumnsFlag: %v", err)
	}
	mapped, err := RemapInvoicesCSV(export, columns)
	if err != nil {
		t.Fatalf("RemapInvoicesCSV: %v", err)
	}
	seeds, errs := ParseInvoicesCSV(mapped, 500_000, "+919845000000")
	if len(errs) != 0 || len(seeds) != 2 {
		t.Fatalf("expected 2 invoices, got %d, errs=%v", len(seeds), errs)
	}
	if seeds[0].BuyerName != "Rajesh Hardware" || seeds[0].BuyerPhone != "+919845011111" || seeds[0].AmountInr != 18500 || seeds[0].DueDate != "2026-12-15" {
		t.Fatalf("wrong first invoice: %+v", seeds[0])
	}
	out := WriteInvoicesCSV(seeds)
	if !strings.HasPrefix(out, "buyer_name,phone,invoice_no,amount,due_date,bill_ref,language\n") {
		t.Fatalf("standard header missing: %q", out)
	}
	// What the command prints imports the same way on WhatsApp.
	again, errs := ParseInvoicesCSV(out, 500_000, "+919845000000")
	if len(errs) != 0 || len(again) != 2 || again[1] != seeds[1] {
		t.Fatalf("printed CSV does not import the same: %v %v", again, errs)
	}
}

func TestInvoiceColumnsRefuseWrongMappings(t *testing.T) {
	for _, bad := range []string{"", "buyer", "colour=Red", "buyer=A,buyer_name=B", "amount="} {
		if _, err := ParseColumnsFlag(bad); err == nil {
			t.Errorf("expected --columns %q to be refused", bad)
		}
	}
	export := "Party Name,Bill No\nA,1\n"
	if _, err := RemapInvoicesCSV(export, map[string]string{"buyer_name": "Customer"}); err == nil || !strings.Contains(err.Error(), `"Customer"`) {
		t.Errorf("a missing header must be named, got %v", err)
	}
	if _, err := RemapInvoicesCSV(export, map[string]string{"buyer_name": "Party Name", "bill_ref": "party name"}); err == nil {
		t.Errorf("one header given for two columns must be refused")
	}
	// A bad value is still reported by line, not changed: the mapping renames headers only.
	mapped, err := RemapInvoicesCSV("Party,Mobile,Bill,Amt,Due\nA,+919845011111,1,12500.50,15-12-2026\n",
		map[string]string{"buyer_name": "Party", "phone": "Mobile", "invoice_no": "Bill", "amount": "Amt", "due_date": "Due"})
	if err != nil {
		t.Fatalf("RemapInvoicesCSV: %v", err)
	}
	if _, errs := ParseInvoicesCSV(mapped, 500_000, ""); len(errs) != 1 || errs[0].Line != 2 {
		t.Fatalf("expected one line-2 error for the amount and date, got %v", errs)
	}
}

func TestInvoiceValuesNormalizeFormatsOnly(t *testing.T) {
	// Accounting exports write money and dates their own way. Format changes are made; a value change (paise) is not.
	head := "buyer_name,phone,invoice_no,amount,due_date\n"
	good, err := NormalizeInvoiceValues(head +
		"A,+919845011111,1,\"₹1,23,456.00\",15/12/2026\n" +
		"B,+919845022222,2,Rs. 9200,5-Dec-26\n" +
		"C,+919845033333,3,\"18,500\",15 December 2026\n")
	if err != nil {
		t.Fatalf("NormalizeInvoiceValues: %v", err)
	}
	seeds, errs := ParseInvoicesCSV(good, 500_000, "")
	if len(errs) != 0 || len(seeds) != 3 {
		t.Fatalf("expected 3 good rows, got %d, errs=%v", len(seeds), errs)
	}
	want := []struct {
		amt int64
		due string
	}{{123456, "2026-12-15"}, {9200, "2026-12-05"}, {18500, "2026-12-15"}}
	for i, w := range want {
		if seeds[i].AmountInr != w.amt || seeds[i].DueDate != w.due {
			t.Errorf("row %d = %d %s, want %d %s", i+2, seeds[i].AmountInr, seeds[i].DueDate, w.amt, w.due)
		}
	}
	// Paise are not rounded away, and a date that does not exist is refused, each by its own line.
	bad, err := NormalizeInvoiceValues(head +
		"D,+919845044444,4,12500.50,2026-12-15\n" +
		"E,+919845055555,5,700,31/02/2026\n")
	if err != nil {
		t.Fatalf("NormalizeInvoiceValues: %v", err)
	}
	if _, errs := ParseInvoicesCSV(bad, 500_000, ""); len(errs) != 2 || errs[0].Line != 2 || !strings.Contains(errs[0].Reason, `"12500.50"`) || errs[1].Line != 3 {
		t.Fatalf("expected line 2 (paise) and line 3 (31 Feb) errors, got %v", errs)
	}
}
