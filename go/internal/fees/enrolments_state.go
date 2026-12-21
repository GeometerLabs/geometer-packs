package fees

// Persisted state for W2.2 Enrolment and access desk inside agent.db (member `enrolments`).

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Enrolment payment statuses (only verified payment imports/webhooks can set verified_paid).
const (
	EnrolPayUnpaid   = "unpaid"
	EnrolPayPartial  = "partial"
	EnrolPayVerified = "verified_paid"
	EnrolPayRefunded = "refunded"
)

// Enrolment access delivery statuses.
const (
	EnrolAccessPending      = "pending"
	EnrolAccessSent         = "sent"
	EnrolAccessRevoked      = "revoked"
	EnrolAccessBlockedClaim = "blocked_claim"
)

// Four coordinator reconciliation buckets.
const (
	BucketPaidMissingAccess      = "paid_missing_access"
	BucketUnpaidOrClaim          = "unpaid_or_screenshot_claim"
	BucketPartialOrRefunded      = "partial_or_refunded"
	BucketVerifiedAndSent        = "verified_and_sent"
)

// EnrolmentRecord tracks one learner's enrolment, verified payment status, and access delivery.
type EnrolmentRecord struct {
	EnrolmentID       string `json:"enrolmentId"`
	CohortID          string `json:"cohortId"`
	LearnerName       string `json:"learnerName"`
	LearnerPhone      string `json:"learnerPhone"`
	LearnerEmail      string `json:"learnerEmail,omitempty"`
	Source            string `json:"source"` // csv | webhook | whatsapp
	PaymentStatus     string `json:"paymentStatus"`
	PaidInr           int64  `json:"paidInr"`
	PaymentRef        string `json:"paymentRef,omitempty"`
	AccessStatus      string `json:"accessStatus"`
	AccessSentAtMs    *int64 `json:"accessSentAtMs,omitempty"`
	ClaimNote         string `json:"claimNote,omitempty"`
	ClaimAtMs         *int64 `json:"claimAtMs,omitempty"`
	RevocationAlerted bool   `json:"revocationAlerted,omitempty"`
}

// EnrolmentDispatchBatch binds coordinator approval to a specific queue of verified learners.
type EnrolmentDispatchBatch struct {
	BatchID      string   `json:"batchId"`
	CohortID     string   `json:"cohortId,omitempty"`
	EnrolmentIDs []string `json:"enrolmentIds"`
	Status       string   `json:"status"` // pending | approved | completed
	CreatedAtMs  int64    `json:"createdAtMs"`
	ApprovedAtMs *int64   `json:"approvedAtMs,omitempty"`
	Dispatched   []string `json:"dispatched,omitempty"`
}

// EnrolmentsState is persisted as the `enrolments` member of the Fees store.
type EnrolmentsState struct {
	Records       []*EnrolmentRecord        `json:"records"`
	Batches       []*EnrolmentDispatchBatch `json:"batches"`
	NextEnrolment int64                     `json:"nextEnrolment"`
	NextBatch     int64                     `json:"nextBatch"`
}

func (s *Store) enrolmentsOf(create bool) *EnrolmentsState {
	if s.enrolments == nil && s.Enrolments != nil {
		var st EnrolmentsState
		if json.Unmarshal(s.Enrolments, &st) == nil {
			if st.NextEnrolment < 1 {
				st.NextEnrolment = 1
			}
			if st.NextBatch < 1 {
				st.NextBatch = 1
			}
			if st.Records == nil {
				st.Records = []*EnrolmentRecord{}
			}
			if st.Batches == nil {
				st.Batches = []*EnrolmentDispatchBatch{}
			}
			s.enrolments = &st
		}
	}
	if s.enrolments == nil && create {
		s.enrolments = &EnrolmentsState{
			Records:       []*EnrolmentRecord{},
			Batches:       []*EnrolmentDispatchBatch{},
			NextEnrolment: 1,
			NextBatch:     1,
		}
	}
	return s.enrolments
}

func (st *EnrolmentsState) nextEnrolmentID() string {
	id := fmt.Sprintf("e-%d", st.NextEnrolment)
	st.NextEnrolment++
	return id
}

func (st *EnrolmentsState) nextBatchID() string {
	id := fmt.Sprintf("eb-%d", st.NextBatch)
	st.NextBatch++
	return id
}

func (st *EnrolmentsState) byID(id string) *EnrolmentRecord {
	if st == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(id))
	for _, r := range st.Records {
		if strings.ToLower(r.EnrolmentID) == low {
			return r
		}
	}
	return nil
}

func (st *EnrolmentsState) byCohortAndPhone(cohortID, phone string) *EnrolmentRecord {
	if st == nil {
		return nil
	}
	cid := strings.ToLower(strings.TrimSpace(cohortID))
	for _, r := range st.Records {
		if strings.ToLower(r.CohortID) == cid && r.LearnerPhone == phone {
			return r
		}
	}
	return nil
}

func (st *EnrolmentsState) byCohortAndEmail(cohortID, email string) *EnrolmentRecord {
	if st == nil || strings.TrimSpace(email) == "" {
		return nil
	}
	cid := strings.ToLower(strings.TrimSpace(cohortID))
	em := strings.ToLower(strings.TrimSpace(email))
	for _, r := range st.Records {
		if strings.ToLower(r.CohortID) == cid && strings.ToLower(r.LearnerEmail) == em {
			return r
		}
	}
	return nil
}

func (st *EnrolmentsState) byPaymentRef(ref string) *EnrolmentRecord {
	if st == nil || strings.TrimSpace(ref) == "" {
		return nil
	}
	for _, r := range st.Records {
		if r.PaymentRef == ref {
			return r
		}
	}
	return nil
}

func (st *EnrolmentsState) forPhone(phone string) []*EnrolmentRecord {
	if st == nil {
		return nil
	}
	var out []*EnrolmentRecord
	for _, r := range st.Records {
		if r.LearnerPhone == phone {
			out = append(out, r)
		}
	}
	return out
}

func (st *EnrolmentsState) batchByID(id string) *EnrolmentDispatchBatch {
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

func (b *EnrolmentDispatchBatch) contains(id string) bool {
	for _, x := range b.EnrolmentIDs {
		if x == id {
			return true
		}
	}
	return false
}

func (b *EnrolmentDispatchBatch) wasDispatched(id string) bool {
	for _, x := range b.Dispatched {
		if x == id {
			return true
		}
	}
	return false
}

// ClassifyEnrolment deterministically places a learner record into one of the 4 coordinator buckets.
func ClassifyEnrolment(rec *EnrolmentRecord, cohort *Cohort) string {
	if rec == nil || cohort == nil {
		return BucketUnpaidOrClaim
	}
	if rec.PaymentStatus == EnrolPayRefunded {
		return BucketPartialOrRefunded
	}
	if rec.PaymentStatus == EnrolPayVerified && rec.AccessStatus == EnrolAccessSent {
		return BucketVerifiedAndSent
	}
	if rec.PaymentStatus == EnrolPayPartial {
		if cohort.AllowPartialAccess && rec.AccessStatus == EnrolAccessSent {
			return BucketVerifiedAndSent
		}
		return BucketPartialOrRefunded
	}
	if rec.PaymentStatus == EnrolPayVerified && rec.PaidInr >= cohort.PriceInr && rec.AccessStatus != EnrolAccessRevoked {
		return BucketPaidMissingAccess
	}
	return BucketUnpaidOrClaim
}
