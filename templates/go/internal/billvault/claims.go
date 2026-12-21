package billvault

import (
	"fmt"
	"sort"
	"strings"
)

const (
	WarrantyActive  = "active"
	WarrantyExpired = "expired"
	WarrantyUnknown = "unknown"

	// ClaimDraftNotice is attached to every generated claim draft so it is unmistakably user-sent only.
	ClaimDraftNotice = "DRAFT ONLY — NOT SENT to seller or service centre. Review and copy/send yourself."
)

// ClaimDraft is a formal English service/warranty request drafted for the user to review and send.
// Hard invariant: AutoSent is always false; the vault never sends messages to sellers or service centres.
type ClaimDraft struct {
	DraftID        string `json:"draft_id"`
	UserID         string `json:"user_id"`
	BillID         string `json:"bill_id"`
	Item           string `json:"item"`
	Seller         string `json:"seller"`
	PhotoRef       string `json:"photo_ref"`
	PurchaseDate   string `json:"purchase_date"`
	ExpiryDate     string `json:"expiry_date"`
	CheckedDate    string `json:"checked_date"`
	WarrantyStatus string `json:"warranty_status"` // active | expired | unknown
	DaysRemaining  int    `json:"days_remaining"`  // >=0 when active, <0 when expired
	Subject        string `json:"subject"`
	Body           string `json:"body"`
	Notice         string `json:"notice"`
	AutoSent       bool   `json:"auto_sent"` // ALWAYS false
	CreatedAtMs    int64  `json:"created_at_ms"`
}

// CheckWarrantyStatus deterministically compares todayDate against expiryDate (YYYY-MM-DD).
func CheckWarrantyStatus(todayDate, expiryDate string) (status string, daysDiff int, err error) {
	if err := validateDate("today", todayDate, true); err != nil {
		return "", 0, err
	}
	expiryDate = strings.TrimSpace(expiryDate)
	if expiryDate == "" {
		return WarrantyUnknown, 0, nil
	}
	diff, err := daysBetweenDates(todayDate, expiryDate)
	if err != nil {
		return "", 0, err
	}
	if diff >= 0 {
		return WarrantyActive, diff, nil
	}
	return WarrantyExpired, diff, nil
}

// tokenize splits a natural-language query like "my inverter stopped working" into searchable tokens.
func tokenize(s string) []string {
	stop := map[string]bool{
		"my": true, "the": true, "is": true, "not": true, "working": true, "stopped": true,
		"broken": true, "for": true, "bill": true, "warranty": true, "claim": true, "please": true,
		"help": true, "with": true, "and": true, "has": true, "a": true, "an": true, "to": true, "of": true,
	}
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return ' '
	}, strings.ToLower(s))
	raw := strings.Fields(clean)
	var out []string
	for _, w := range raw {
		if len(w) >= 2 && !stop[w] {
			out = append(out, w)
		}
	}
	if len(out) == 0 {
		return raw
	}
	return out
}

// LookupBills searches a user's own confirmed bills by natural query (item, seller, category, serial, or bill_id).
func (v *Vault) LookupBills(userID, query string) ([]Bill, error) {
	bills, err := v.ListBills(userID)
	if err != nil {
		return nil, err
	}
	q := strings.TrimSpace(query)
	if q == "" {
		return bills, nil
	}
	tokens := tokenize(q)
	type scored struct {
		bill  Bill
		score int
	}
	var matches []scored
	for _, b := range bills {
		if strings.EqualFold(b.BillID, q) {
			return []Bill{b}, nil
		}
		haystack := strings.ToLower(b.Item + " " + b.Seller + " " + b.Category + " " + b.SerialNo)
		score := 0
		for _, tok := range tokens {
			if strings.Contains(haystack, tok) {
				score++
			}
		}
		if score > 0 {
			matches = append(matches, scored{bill: b, score: score})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].bill.PurchaseDate > matches[j].bill.PurchaseDate
	})
	out := make([]Bill, 0, len(matches))
	for _, m := range matches {
		out = append(out, m.bill)
	}
	return out, nil
}

// DraftWarrantyClaim looks up a confirmed bill for userID, checks whether its warranty is active
// or expired on todayDate, and produces a formal English service/warranty request draft.
// Hard invariant: NEVER auto-sends to seller or service centre (AutoSent is always false).
func (v *Vault) DraftWarrantyClaim(userID, billID, query, issue, todayDate string, nowMs int64) (ClaimDraft, error) {
	userID = normalizeUserID(userID)
	if userID == "" {
		return ClaimDraft{}, fmt.Errorf("%w: user_id is required", ErrInvalidInput)
	}
	if err := validateDate("today", todayDate, true); err != nil {
		return ClaimDraft{}, err
	}

	var bill Bill
	var err error
	if strings.TrimSpace(billID) != "" {
		bill, err = v.GetBill(userID, billID)
		if err != nil {
			return ClaimDraft{}, err
		}
	} else {
		q := strings.TrimSpace(query)
		if q == "" {
			q = strings.TrimSpace(issue)
		}
		matches, err := v.LookupBills(userID, q)
		if err != nil {
			return ClaimDraft{}, err
		}
		if len(matches) == 0 {
			return ClaimDraft{}, ErrNotFound
		}
		bill = matches[0]
	}

	status, daysDiff, err := CheckWarrantyStatus(todayDate, bill.ExpiryDate)
	if err != nil {
		return ClaimDraft{}, err
	}

	issueClean := strings.TrimSpace(issue)
	if issueClean == "" {
		issueClean = "the product is not functioning properly and requires inspection/service"
	}

	serialLine := ""
	if bill.SerialNo != "" {
		serialLine = fmt.Sprintf("Serial / Model No.: %s\n", bill.SerialNo)
	}

	var subject, statusParagraph string
	switch status {
	case WarrantyActive:
		subject = fmt.Sprintf("Warranty Service Request — %s (Purchased %s)", bill.Item, bill.PurchaseDate)
		statusParagraph = fmt.Sprintf(
			"Warranty Status (checked on %s): ACTIVE (%d day(s) remaining; valid until %s).\n"+
				"I request warranty inspection and covered repair/replacement at the earliest.",
			todayDate, daysDiff, bill.ExpiryDate,
		)
	case WarrantyExpired:
		subject = fmt.Sprintf("Out-of-Warranty Service Estimate Request — %s (Purchased %s)", bill.Item, bill.PurchaseDate)
		statusParagraph = fmt.Sprintf(
			"Warranty Status (checked on %s): EXPIRED (%d day(s) ago, on %s).\n"+
				"As the warranty period has ended, please share a written service inspection and repair estimate before starting paid work.",
			todayDate, -daysDiff, bill.ExpiryDate,
		)
	default:
		subject = fmt.Sprintf("Service & Warranty Check Request — %s (Purchased %s)", bill.Item, bill.PurchaseDate)
		statusParagraph = fmt.Sprintf(
			"Warranty Status (checked on %s): Expiry date not recorded on vault entry.\n"+
				"Please confirm warranty eligibility from the attached purchase bill and advise next steps.",
			todayDate,
		)
	}

	body := fmt.Sprintf(
		"Dear %s Service Team,\n\n"+
			"I am writing regarding the %s purchased from %s.\n\n"+
			"Purchase Details:\n"+
			"Item: %s\n"+
			"Seller: %s\n"+
			"Purchase Date: %s\n"+
			"Bill Amount: ₹%d\n"+
			"%s"+
			"Saved Bill Reference: %s\n\n"+
			"Reported Issue:\n%s\n\n"+
			"%s\n\n"+
			"Please reply with the service ticket number and next steps.\n\n"+
			"Regards,\n[Your Name & Phone]\n\n"+
			"%s",
		bill.Seller, bill.Item, bill.Seller,
		bill.Item, bill.Seller, bill.PurchaseDate, bill.AmountInr,
		serialLine, bill.PhotoRef, issueClean, statusParagraph, ClaimDraftNotice,
	)

	draft := ClaimDraft{
		DraftID:        newID("claim"),
		UserID:         userID,
		BillID:         bill.BillID,
		Item:           bill.Item,
		Seller:         bill.Seller,
		PhotoRef:       bill.PhotoRef,
		PurchaseDate:   bill.PurchaseDate,
		ExpiryDate:     bill.ExpiryDate,
		CheckedDate:    todayDate,
		WarrantyStatus: status,
		DaysRemaining:  daysDiff,
		Subject:        subject,
		Body:           body,
		Notice:         ClaimDraftNotice,
		AutoSent:       false,
		CreatedAtMs:    nowMs,
	}

	tx, err := v.db.Begin()
	if err != nil {
		return ClaimDraft{}, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.Exec(
		`INSERT INTO claim_drafts (draft_id, user_id, bill_id, checked_date, warranty_status, subject, body, auto_sent, created_at_ms)
		 VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?)`,
		draft.DraftID, draft.UserID, draft.BillID, draft.CheckedDate, draft.WarrantyStatus, draft.Subject, draft.Body, draft.CreatedAtMs,
	)
	if err != nil {
		return ClaimDraft{}, err
	}

	// Only deliver the draft to the user themselves (never to the seller or service centre).
	if err := appendOutboxTx(tx, userID, "claim_draft", subject+"\n\n"+body, nowMs); err != nil {
		return ClaimDraft{}, err
	}

	if err := tx.Commit(); err != nil {
		return ClaimDraft{}, err
	}
	return draft, nil
}

// ListClaimDrafts lists all claim drafts generated for userID.
func (v *Vault) ListClaimDrafts(userID string) ([]ClaimDraft, error) {
	rows, err := v.db.Query(
		`SELECT c.draft_id, c.user_id, c.bill_id, b.item, b.seller, b.photo_ref, b.purchase_date, b.expiry_date,
		        c.checked_date, c.warranty_status, c.subject, c.body, c.auto_sent, c.created_at_ms
		 FROM claim_drafts c
		 LEFT JOIN bills b ON b.bill_id = c.bill_id
		 WHERE c.user_id = ?
		 ORDER BY c.created_at_ms ASC`,
		normalizeUserID(userID),
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ClaimDraft
	for rows.Next() {
		var d ClaimDraft
		var autoSent int
		var item, seller, photoRef, purchaseDate, expiryDate sqlNullString
		if err := rows.Scan(
			&d.DraftID, &d.UserID, &d.BillID, &item, &seller, &photoRef, &purchaseDate, &expiryDate,
			&d.CheckedDate, &d.WarrantyStatus, &d.Subject, &d.Body, &autoSent, &d.CreatedAtMs,
		); err != nil {
			return nil, err
		}
		d.Item = item.val
		d.Seller = seller.val
		d.PhotoRef = photoRef.val
		d.PurchaseDate = purchaseDate.val
		d.ExpiryDate = expiryDate.val
		d.AutoSent = autoSent != 0
		d.Notice = ClaimDraftNotice
		out = append(out, d)
	}
	return out, rows.Err()
}

type sqlNullString struct{ val string }

func (s *sqlNullString) Scan(src any) error {
	if src == nil {
		s.val = ""
		return nil
	}
	switch v := src.(type) {
	case string:
		s.val = v
	case []byte:
		s.val = string(v)
	default:
		s.val = fmt.Sprint(v)
	}
	return nil
}
