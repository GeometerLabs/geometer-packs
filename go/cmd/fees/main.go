// fees runs ONE Fees (and Classes) centre: the Go twin of templates/education/fees/server/main.ts (decision 61, wave 3). The shared runtime (internal/runtime) with the Fees
// template (internal/fees).
//
//	INTERNAL_TOKEN_FILE=token.txt CHANNEL_TOKEN_FILE=channel.txt RECORD_KEY_FILE=record.key fees --client <folder>
//	fees health <url>      one GET of the address (the container's health check); exit 0 on a 200, else 1
//	fees invoices-csv --in <export.csv> --columns 'buyer_name=Party Name,phone=Mobile,...' [--max-inr N] [--owner +91...]
//	                       checks an accountant's invoice export with the agent's own CSV rules (amounts like ₹1,23,456.00 and
//	                       day-first dates like 15/12/2026 are accepted) and prints the standard CSV to send
//	                       after "csv" on WhatsApp (internal/fees invoices_columns.go); exit 1 with line-numbered errors otherwise
//
// The folder, the token files, the environment and the test clock are the TypeScript runtime's (and cmd/bookings'), so a centre's folder starts on either runtime. A "live" centre
// refuses the test clock. Press Ctrl+C (or send SIGTERM) to stop: the step in hand finishes and the store is closed.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/GeometerLabs/agents/go/internal/fees"
	"github.com/GeometerLabs/agents/go/internal/health"
	"github.com/GeometerLabs/agents/go/internal/runtime"
)

func main() {
	args := os.Args[1:]
	if len(args) == 2 && args[0] == "health" {
		os.Exit(health.Check(args[1], func(line string) { fmt.Fprintln(os.Stderr, line) }))
	}
	if len(args) > 0 && args[0] == "invoices-csv" {
		os.Exit(invoicesCSV(args[1:]))
	}
	for _, a := range args {
		if a == "--help" || a == "-h" {
			fmt.Println("Usage: INTERNAL_TOKEN_FILE=<file> fees --client <folder>")
			return
		}
	}
	if len(args) != 2 || args[0] != "--client" || strings.HasPrefix(args[1], "--") {
		fmt.Fprintln(os.Stderr, "Say which client to run: --client <folder>")
		os.Exit(2)
	}
	if err := run(args[1]); err != nil {
		var ce runtime.ClientError
		if errors.As(err, &ce) {
			fmt.Fprintln(os.Stderr, ce.Error())
		} else {
			fmt.Fprintln(os.Stderr, "The agent could not start: "+err.Error())
		}
		os.Exit(1)
	}
}

func run(folder string) error {
	// the start of the centre (the folder, tokens, store, test clock, shop key, the runtime and its face) is runtime.Serve, and the Kit's own wiring internal/fees wire.go: both
	// shared with go/cmd/parts since 25 Nov 2026 (decision 65)
	return runtime.Serve(folder, &fees.Kit{}, runtime.ServeOptions{Label: "Fees agent", Noun: "centre"})
}

// invoicesCSV is `fees invoices-csv`: map the headers of an accountant's export with --columns, check every row with the same
// ParseInvoicesCSV the live agent runs, and print the standard CSV. Nothing is sent and no centre is touched; it only reads the file.
func invoicesCSV(args []string) int {
	fs := flag.NewFlagSet("invoices-csv", flag.ContinueOnError)
	in := fs.String("in", "", "the invoice export to check (CSV)")
	columns := fs.String("columns", "", "which of your headers is which, e.g. 'buyer_name=Party Name,phone=Mobile,invoice_no=Bill No,amount=Pending Amount,due_date=Due Date'; leave out a column your file already names in the standard way")
	maxInr := fs.Int64("max-inr", fees.InvoiceDefaultMaxAmountInr, "the largest invoice amount allowed, in whole rupees (the centre's invoices.maxInvoiceInr)")
	owner := fs.String("owner", "", "the owner's WhatsApp number, refused as a buyer's number (optional)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*in) == "" {
		fmt.Fprintln(os.Stderr, "Say which file to check: --in <export.csv>")
		return 2
	}
	raw, err := os.ReadFile(*in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "Could not read the file: "+err.Error())
		return 2
	}
	text := string(raw)
	if strings.TrimSpace(*columns) != "" {
		mapping, err := fees.ParseColumnsFlag(*columns)
		if err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 2
		}
		if text, err = fees.RemapInvoicesCSV(text, mapping); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			return 1
		}
	}
	// Amounts like "₹1,23,456.00" and day-first dates like 15/12/2026 are rewritten into the standard form; values are not changed.
	if text, err = fees.NormalizeInvoiceValues(text); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	seeds, errs := fees.ParseInvoicesCSV(text, *maxInr, *owner)
	if len(errs) > 0 {
		fmt.Fprintf(os.Stderr, "Not imported: %d row(s) need fixing in %s.\n", len(errs), *in)
		for _, e := range errs {
			fmt.Fprintln(os.Stderr, "  "+e.Error())
		}
		return 1
	}
	fmt.Print(fees.WriteInvoicesCSV(seeds))
	fmt.Fprintf(os.Stderr, "%d invoice(s) checked. Send the lines above on WhatsApp after the word csv.\n", len(seeds))
	return 0
}
