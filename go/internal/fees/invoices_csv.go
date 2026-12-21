package fees

// Deterministic CSV parser for W1.1 Outstanding invoice follow-up (and shared CSVRowError type).
// Expected header: buyer_name,phone,invoice_no,amount,due_date[,bill_ref[,language]]
// Rejects malformed rows loudly with 1-based line numbers so no partial or corrupted invoice is imported.

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// CSVRowError names the exact 1-based line number and reason a CSV row was rejected.
type CSVRowError struct {
	Line   int
	Reason string
}

func (e CSVRowError) Error() string {
	return fmt.Sprintf("line %d: %s", e.Line, e.Reason)
}

// ParseInvoicesCSV parses an invoice CSV string deterministically and reports every malformed row with its 1-based line number.
func ParseInvoicesCSV(raw string, maxAmountInr int64, ownerPhone string) ([]InvoiceSeed, []CSVRowError) {
	if maxAmountInr <= 0 {
		maxAmountInr = InvoiceDefaultMaxAmountInr
	}
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if trimmed == "" {
		return nil, []CSVRowError{{Line: 1, Reason: "CSV input is empty"}}
	}
	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true

	header, err := r.Read()
	if err != nil {
		return nil, []CSVRowError{{Line: 1, Reason: "could not read header row: " + err.Error()}}
	}
	col := map[string]int{}
	for i, h := range header {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))
		col[key] = i
	}
	required := []string{"buyer_name", "phone", "invoice_no", "amount", "due_date"}
	var missing []string
	for _, req := range required {
		if _, ok := col[req]; !ok {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return nil, []CSVRowError{{Line: 1, Reason: "missing required column(s): " + strings.Join(missing, ", ")}}
	}

	cell := func(row []string, name string) string {
		idx, ok := col[name]
		if !ok || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	var seeds []InvoiceSeed
	var errs []CSVRowError
	seenNo := map[string]int{}
	line := 1
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		line++
		if err != nil {
			errs = append(errs, CSVRowError{Line: line, Reason: "malformed CSV row: " + err.Error()})
			continue
		}
		// Skip completely blank lines.
		allEmpty := true
		for _, c := range row {
			if strings.TrimSpace(c) != "" {
				allEmpty = false
				break
			}
		}
		if allEmpty {
			continue
		}
		buyerName := cell(row, "buyer_name")
		phone := cell(row, "phone")
		invNo := cell(row, "invoice_no")
		amtStr := cell(row, "amount")
		dueDate := cell(row, "due_date")
		billRef := cell(row, "bill_ref")
		lang := strings.ToLower(cell(row, "language"))

		var problems []string
		if buyerName == "" {
			problems = append(problems, "buyer_name is empty")
		}
		if !phoneRe.MatchString(phone) {
			problems = append(problems, fmt.Sprintf("phone %q must start with + and 10-15 digits", phone))
		} else if ownerPhone != "" && phone == ownerPhone {
			problems = append(problems, "phone cannot be the owner's number")
		}
		if invNo == "" {
			problems = append(problems, "invoice_no is empty")
		} else if prev, dup := seenNo[strings.ToLower(invNo)]; dup {
			problems = append(problems, fmt.Sprintf("duplicate invoice_no %q (already on line %d)", invNo, prev))
		}
		amtClean := strings.ReplaceAll(strings.TrimPrefix(amtStr, "₹"), ",", "")
		amt, amtErr := strconv.ParseInt(amtClean, 10, 64)
		if amtErr != nil || amt < 1 || amt > maxAmountInr {
			problems = append(problems, fmt.Sprintf("amount %q must be whole rupees from 1 to %d", amtStr, maxAmountInr))
		}
		if _, _, _, ok := ParseJoined(dueDate); !ok {
			problems = append(problems, fmt.Sprintf("due_date %q must be a real YYYY-MM-DD date", dueDate))
		}
		if lang != "" && lang != "en" && lang != "hi" && lang != "ml" && lang != "kn" {
			problems = append(problems, fmt.Sprintf("unsupported language %q", lang))
		}
		if len(problems) > 0 {
			errs = append(errs, CSVRowError{Line: line, Reason: strings.Join(problems, "; ")})
			continue
		}
		seenNo[strings.ToLower(invNo)] = line
		seeds = append(seeds, InvoiceSeed{
			InvoiceNo:  invNo,
			BuyerName:  buyerName,
			BuyerPhone: phone,
			AmountInr:  amt,
			DueDate:    dueDate,
			BillRef:    billRef,
			Language:   lang,
		})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	if len(seeds) == 0 {
		return nil, []CSVRowError{{Line: 1, Reason: "CSV contains header only and no invoice rows"}}
	}
	return seeds, nil
}
