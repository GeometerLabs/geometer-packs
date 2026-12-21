package fees

// Deterministic CSV parsers and reconciliation engine for W2.2 Enrolment and access desk.
// Roster CSV header:   cohort_id,learner_name,phone[,email]
// Payments CSV header: cohort_id,phone,email,amount_inr,status,payment_ref

import (
	"encoding/csv"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// RosterRow is one parsed learner row from a checkout/form CSV.
type RosterRow struct {
	CohortID    string
	LearnerName string
	Phone       string
	Email       string
}

// PaymentRow is one parsed verified payment export row (Razorpay / gateway settlement / verified UTR).
type PaymentRow struct {
	CohortID   string
	Phone      string
	Email      string
	AmountInr  int64
	Status     string // verified | refunded
	PaymentRef string
}

// ParseRosterCSV parses a cohort roster CSV and returns line-numbered errors on malformed input.
func ParseRosterCSV(raw string, settings *EnrolmentsSettings, ownerPhone string) ([]RosterRow, []CSVRowError) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if trimmed == "" {
		return nil, []CSVRowError{{Line: 1, Reason: "roster CSV is empty"}}
	}
	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true

	header, err := r.Read()
	if err != nil {
		return nil, []CSVRowError{{Line: 1, Reason: "could not read header: " + err.Error()}}
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, req := range []string{"cohort_id", "learner_name", "phone"} {
		if _, ok := col[req]; !ok {
			return nil, []CSVRowError{{Line: 1, Reason: "missing required column: " + req}}
		}
	}
	cell := func(row []string, name string) string {
		idx, ok := col[name]
		if !ok || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	var rows []RosterRow
	var errs []CSVRowError
	line := 1
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		line++
		if err != nil {
			errs = append(errs, CSVRowError{Line: line, Reason: "malformed CSV row: " + err.Error()})
			continue
		}
		allEmpty := true
		for _, c := range rec {
			if strings.TrimSpace(c) != "" {
				allEmpty = false
				break
			}
		}
		if allEmpty {
			continue
		}
		cid := cell(rec, "cohort_id")
		name := cell(rec, "learner_name")
		phone := cell(rec, "phone")
		email := strings.ToLower(cell(rec, "email"))
		var problems []string
		if settings != nil && settings.CohortByID(cid) == nil {
			problems = append(problems, fmt.Sprintf("unknown cohort_id %q", cid))
		} else if cid == "" {
			problems = append(problems, "cohort_id is empty")
		}
		if name == "" {
			problems = append(problems, "learner_name is empty")
		}
		if !phoneRe.MatchString(phone) {
			problems = append(problems, fmt.Sprintf("phone %q must start with + and 10-15 digits", phone))
		} else if ownerPhone != "" && phone == ownerPhone {
			problems = append(problems, "phone cannot be the coordinator's number")
		}
		if len(problems) > 0 {
			errs = append(errs, CSVRowError{Line: line, Reason: strings.Join(problems, "; ")})
			continue
		}
		rows = append(rows, RosterRow{CohortID: cid, LearnerName: name, Phone: phone, Email: email})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	if len(rows) == 0 {
		return nil, []CSVRowError{{Line: 1, Reason: "roster CSV contains no learner rows"}}
	}
	return rows, nil
}

// ParsePaymentsCSV parses a verified payment export CSV (Razorpay settlements / verified UTRs).
func ParsePaymentsCSV(raw string, settings *EnrolmentsSettings) ([]PaymentRow, []CSVRowError) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if trimmed == "" {
		return nil, []CSVRowError{{Line: 1, Reason: "payments CSV is empty"}}
	}
	r := csv.NewReader(strings.NewReader(trimmed))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true

	header, err := r.Read()
	if err != nil {
		return nil, []CSVRowError{{Line: 1, Reason: "could not read header: " + err.Error()}}
	}
	col := map[string]int{}
	for i, h := range header {
		col[strings.ToLower(strings.TrimSpace(strings.TrimPrefix(h, "\ufeff")))] = i
	}
	for _, req := range []string{"cohort_id", "amount_inr", "status", "payment_ref"} {
		if _, ok := col[req]; !ok {
			return nil, []CSVRowError{{Line: 1, Reason: "missing required column: " + req}}
		}
	}
	cell := func(row []string, name string) string {
		idx, ok := col[name]
		if !ok || idx >= len(row) {
			return ""
		}
		return strings.TrimSpace(row[idx])
	}

	var rows []PaymentRow
	var errs []CSVRowError
	line := 1
	for {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		line++
		if err != nil {
			errs = append(errs, CSVRowError{Line: line, Reason: "malformed CSV row: " + err.Error()})
			continue
		}
		allEmpty := true
		for _, c := range rec {
			if strings.TrimSpace(c) != "" {
				allEmpty = false
				break
			}
		}
		if allEmpty {
			continue
		}
		cid := cell(rec, "cohort_id")
		phone := cell(rec, "phone")
		email := strings.ToLower(cell(rec, "email"))
		amtStr := cell(rec, "amount_inr")
		statusRaw := strings.ToLower(cell(rec, "status"))
		ref := cell(rec, "payment_ref")

		var problems []string
		if settings != nil && settings.CohortByID(cid) == nil {
			problems = append(problems, fmt.Sprintf("unknown cohort_id %q", cid))
		} else if cid == "" {
			problems = append(problems, "cohort_id is empty")
		}
		if phone == "" && email == "" && ref == "" {
			problems = append(problems, "need at least one of phone, email, or payment_ref")
		}
		if phone != "" && !phoneRe.MatchString(phone) {
			problems = append(problems, fmt.Sprintf("phone %q is invalid", phone))
		}
		amtClean := strings.ReplaceAll(strings.TrimPrefix(amtStr, "₹"), ",", "")
		amt, amtErr := strconv.ParseInt(amtClean, 10, 64)
		if amtErr != nil || amt < 0 {
			problems = append(problems, fmt.Sprintf("amount_inr %q must be a non-negative whole rupee amount", amtStr))
		}
		status := ""
		switch statusRaw {
		case "captured", "paid", "verified", "verified_paid", "settled":
			status = "verified"
		case "refunded", "refund":
			status = "refunded"
		default:
			problems = append(problems, fmt.Sprintf("status %q must be captured/paid/verified or refunded", statusRaw))
		}
		if ref == "" {
			problems = append(problems, "payment_ref is empty")
		}
		if len(problems) > 0 {
			errs = append(errs, CSVRowError{Line: line, Reason: strings.Join(problems, "; ")})
			continue
		}
		rows = append(rows, PaymentRow{
			CohortID:   cid,
			Phone:      phone,
			Email:      email,
			AmountInr:  amt,
			Status:     status,
			PaymentRef: ref,
		})
	}
	if len(errs) > 0 {
		return nil, errs
	}
	if len(rows) == 0 {
		return nil, []CSVRowError{{Line: 1, Reason: "payments CSV contains no rows"}}
	}
	return rows, nil
}
