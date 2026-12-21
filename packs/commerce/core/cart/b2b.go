// B2B wholesale GSTIN validation and credit-account model for Indian distributors.
package cart

import (
	"fmt"
	"regexp"
)

var gstinRe = regexp.MustCompile(`^[0-9]{2}[A-Z]{5}[0-9]{4}[A-Z]{1}[1-9A-Z]{1}Z[0-9A-Z]{1}$`)

// ValidateGSTIN checks whether s matches the 15-character Indian GSTIN format.
func ValidateGSTIN(s string) error {
	if !gstinRe.MatchString(s) {
		return fmt.Errorf("cart: invalid GSTIN %q", s)
	}
	return nil
}

// B2BAccount represents a wholesale dealer's credit limit and current outstanding balance.
type B2BAccount struct {
	BuyerID             string `json:"buyer_id"`
	LegalName           string `json:"legal_name"`
	GSTIN               string `json:"gstin,omitempty"`
	CreditLimitMinor    int64  `json:"credit_limit_minor"`
	OutstandingMinor    int64  `json:"outstanding_minor"`
	OverdueInvoiceCount int    `json:"overdue_invoice_count"`
}

// AvailableCreditMinor returns remaining usable credit in minor units.
func (a B2BAccount) AvailableCreditMinor() int64 {
	if a.CreditLimitMinor <= a.OutstandingMinor {
		return 0
	}
	return a.CreditLimitMinor - a.OutstandingMinor
}
