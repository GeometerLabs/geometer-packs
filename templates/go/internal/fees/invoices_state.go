package fees

// Persisted state for W1.1 Outstanding invoice follow-up inside agent.db (member `invoices`).
// Every open invoice links to one underlying Fees `Due` (`DueRef`) so payments, partial payments,
// payment links, refunds via Guard, and accounting stay in the single Fees ledger.

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Invoice lifecycle states.
const (
	InvoiceOpen            = "open"
	InvoiceDisputed        = "disputed"
	InvoicePaidVerified    = "paid_verified"
	InvoicePaidOwnerMarked = "paid_owner_marked"
	InvoiceWaived          = "waived"
	InvoiceCancelled       = "cancelled"
)

// Batch approval states.
const (
	BatchPending   = "pending"
	BatchApproved  = "approved"
	BatchCompleted = "completed"
	BatchCancelled = "cancelled"
)

// InvoicePaymentNote records the most recent owner-marked payment on an invoice for one-tap WhatsApp receipts.
type InvoicePaymentNote struct {
	AmountInr    int64  `json:"amountInr"`
	Via          string `json:"via"`
	AtMs         int64  `json:"atMs"`
	RemainingInr int64  `json:"remainingInr"`
	PaymentID    string `json:"paymentId"`
}

// CashbookInflow records one daily cashbook inflow (cash, UPI, NEFT, or bank transfer).
type CashbookInflow struct {
	ID        string `json:"id"`
	Date      string `json:"date"` // YYYY-MM-DD in shop timezone
	AmountInr int64  `json:"amountInr"`
	Via       string `json:"via"` // "cash", "upi", "neft", "bank"
	Note      string `json:"note"`
	AtMs      int64  `json:"atMs"`
}

// CashbookExpense records one daily cashbook outflow (cash or UPI expense).
type CashbookExpense struct {
	ID        string `json:"id"`
	Date      string `json:"date"` // YYYY-MM-DD in shop timezone
	AmountInr int64  `json:"amountInr"`
	Via       string `json:"via"` // "cash" or "upi"
	Note      string `json:"note"`
	AtMs      int64  `json:"atMs"`
}

// InvoiceRecord is one B2B invoice tracked by the invoices desk.
type InvoiceRecord struct {
	InvoiceID           string              `json:"invoiceId"`
	InvoiceNo           string              `json:"invoiceNo"`
	BuyerName           string              `json:"buyerName"`
	BuyerPhone          string              `json:"buyerPhone"`
	Language            string              `json:"language,omitempty"`
	AmountInr           int64               `json:"amountInr"`
	DueDate             string              `json:"dueDate"` // YYYY-MM-DD
	BillFileID          string              `json:"billFileId,omitempty"`
	Status              string              `json:"status"`
	DisputeReason       string              `json:"disputeReason,omitempty"`
	DisputedAtMs        *int64              `json:"disputedAtMs,omitempty"`
	PromisedDate        string              `json:"promisedDate,omitempty"`
	PromisedNote        string              `json:"promisedNote,omitempty"`
	LastPayment         *InvoicePaymentNote `json:"lastPayment,omitempty"`
	DueRef              string              `json:"dueRef"`
	LastApprovedBatchID string              `json:"lastApprovedBatchId,omitempty"`
	RemindersSent       int64               `json:"remindersSent,omitempty"`
	LastReminderAtMs    *int64              `json:"lastReminderAtMs,omitempty"`
	SentDates           []string            `json:"sentDates,omitempty"`
}

// InvoiceBatchApproval binds an owner's approval to a specific batch ID, date, exact invoice IDs, and rupee total.
type InvoiceBatchApproval struct {
	BatchID      string           `json:"batchId"`
	Date         string           `json:"date"` // YYYY-MM-DD
	InvoiceIDs   []string         `json:"invoiceIds"`
	TotalInr     int64            `json:"totalInr"`
	Status       string           `json:"status"`
	CreatedAtMs  int64            `json:"createdAtMs"`
	ApprovedAtMs *int64           `json:"approvedAtMs,omitempty"`
	Dispatched   []string         `json:"dispatched,omitempty"`
	ManualReady  bool             `json:"manualReady,omitempty"`
	OneTapTaps   map[string]int64 `json:"oneTapTaps,omitempty"`
}

// InvoicesState is persisted as the `invoices` member of the Fees store.
type InvoicesState struct {
	Invoices    []*InvoiceRecord        `json:"invoices"`
	Batches     []*InvoiceBatchApproval `json:"batches"`
	Inflows     []*CashbookInflow       `json:"inflows,omitempty"`
	Expenses    []*CashbookExpense      `json:"expenses,omitempty"`
	NextInvoice int64                   `json:"nextInvoice"`
	NextBatch   int64                   `json:"nextBatch"`
	NextExpense int64                   `json:"nextExpense,omitempty"`
}

func (s *Store) invoicesOf(create bool) *InvoicesState {
	if s.invoices == nil && s.Invoices != nil {
		var st InvoicesState
		if json.Unmarshal(s.Invoices, &st) == nil {
			if st.NextInvoice < 1 {
				st.NextInvoice = 1
			}
			if st.NextBatch < 1 {
				st.NextBatch = 1
			}
			if st.NextExpense < 1 {
				st.NextExpense = 1
			}
			if st.Invoices == nil {
				st.Invoices = []*InvoiceRecord{}
			}
			if st.Batches == nil {
				st.Batches = []*InvoiceBatchApproval{}
			}
			s.invoices = &st
		}
	}
	if s.invoices == nil && create {
		s.invoices = &InvoicesState{
			Invoices:    []*InvoiceRecord{},
			Batches:     []*InvoiceBatchApproval{},
			NextInvoice: 1,
			NextBatch:   1,
			NextExpense: 1,
		}
	}
	return s.invoices
}

func (st *InvoicesState) byID(id string) *InvoiceRecord {
	if st == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(id))
	for _, inv := range st.Invoices {
		if strings.ToLower(inv.InvoiceID) == low {
			return inv
		}
	}
	return nil
}

func (st *InvoicesState) byInvoiceNo(no string) *InvoiceRecord {
	if st == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(no))
	for _, inv := range st.Invoices {
		if strings.ToLower(inv.InvoiceNo) == low {
			return inv
		}
	}
	return nil
}

func (st *InvoicesState) byDueRef(dueRef string) *InvoiceRecord {
	if st == nil {
		return nil
	}
	for _, inv := range st.Invoices {
		if inv.DueRef == dueRef {
			return inv
		}
	}
	return nil
}

func (st *InvoicesState) openForBuyer(phone string) []*InvoiceRecord {
	if st == nil {
		return nil
	}
	var out []*InvoiceRecord
	for _, inv := range st.Invoices {
		if inv.BuyerPhone == phone && (inv.Status == InvoiceOpen || inv.Status == InvoiceDisputed) {
			out = append(out, inv)
		}
	}
	return out
}

func (st *InvoicesState) batchByID(id string) *InvoiceBatchApproval {
	if st == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(id))
	for _, b := range st.Batches {
		if strings.ToLower(b.BatchID) == low {
			return b
		}
	}
	return nil
}

func (st *InvoicesState) nextInvoiceID() string {
	id := fmt.Sprintf("inv-%d", st.NextInvoice)
	st.NextInvoice++
	return id
}

func (st *InvoicesState) nextBatchID() string {
	id := fmt.Sprintf("batch-%d", st.NextBatch)
	st.NextBatch++
	return id
}

func (st *InvoicesState) nextExpenseID() string {
	if st.NextExpense < 1 {
		st.NextExpense = 1
	}
	id := fmt.Sprintf("exp-%d", st.NextExpense)
	st.NextExpense++
	return id
}

func (b *InvoiceBatchApproval) containsInvoice(id string) bool {
	for _, x := range b.InvoiceIDs {
		if x == id {
			return true
		}
	}
	return false
}

func (b *InvoiceBatchApproval) wasDispatched(id string) bool {
	for _, x := range b.Dispatched {
		if x == id {
			return true
		}
	}
	return false
}

func (b *InvoiceBatchApproval) oneTapAt(id string) *int64 {
	if b == nil || b.OneTapTaps == nil {
		return nil
	}
	if ts, ok := b.OneTapTaps[id]; ok {
		v := ts
		return &v
	}
	return nil
}

func (b *InvoiceBatchApproval) recordOneTap(id string, atMs int64) bool {
	if b == nil {
		return false
	}
	if b.OneTapTaps == nil {
		b.OneTapTaps = map[string]int64{}
	}
	_, existed := b.OneTapTaps[id]
	b.OneTapTaps[id] = atMs
	return !existed
}
