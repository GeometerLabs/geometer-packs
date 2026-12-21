package fees

// Append-only state, hash chain, and HMAC-SHA256 signed balance statements for W3.1 Community & committee fund book.
// Persisted inside agent.db (member `fund`).
//
// Tamper detection works at two layers:
//  1. Every ledger entry carries an immutable SHA-256 chain hash over (PrevHash, Seq, EntryID, Kind,
//     AmountInr, MemberName, MemberPhone, Description, BillPhotoRef, RequestedBy, RefEntryID, AtMs).
//  2. Every state mutation updates `LedgerSeal` (HMAC-SHA256 over the full canonical ledger + approvals),
//     and every generated FundStatement carries an HMAC-SHA256 signature binding the totals, entries, and
//     LedgerTipHash. Quietly editing any row in SQLite immediately breaks VerifyFundState and VerifyFundStatement.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Fund entry kinds (append-only).
const (
	FundKindContribution = "contribution"
	FundKindExpense      = "expense"
	FundKindCorrection   = "correction"
)

// Fund entry statuses.
const (
	FundStatusRecorded        = "recorded"
	FundStatusPendingApproval = "pending_approval"
	FundStatusApproved        = "approved"
	FundStatusRejected        = "rejected"
)

// FundApproval is one committee approver's recorded sign-off on an expense.
type FundApproval struct {
	ApproverID    string `json:"approverId"`
	ApproverName  string `json:"approverName"`
	ApproverPhone string `json:"approverPhone"`
	Decision      string `json:"decision"` // approve | deny
	AtMs          int64  `json:"atMs"`
}

// FundEntry is one immutable append-only row in the fund ledger.
type FundEntry struct {
	Seq          int64          `json:"seq"`
	EntryID      string         `json:"entryId"`
	Kind         string         `json:"kind"`
	Status       string         `json:"status"`
	MemberName   string         `json:"memberName,omitempty"`
	MemberPhone  string         `json:"memberPhone,omitempty"`
	Description  string         `json:"description,omitempty"`
	AmountInr    int64          `json:"amountInr"`
	BillPhotoRef string         `json:"billPhotoRef,omitempty"`
	RequestedBy  string         `json:"requestedBy"` // approver ID or phone who created the entry
	RefEntryID   string         `json:"refEntryId,omitempty"`
	Approvals    []FundApproval `json:"approvals,omitempty"`
	AtMs         int64          `json:"atMs"`
	PrevHash     string         `json:"prevHash"`
	EntryHash    string         `json:"entryHash"`
}

// FundStatementEntry is the public/member-readable projection of one ledger entry in a signed statement.
type FundStatementEntry struct {
	Seq          int64    `json:"seq"`
	EntryID      string   `json:"entryId"`
	Kind         string   `json:"kind"`
	Status       string   `json:"status"`
	MemberName   string   `json:"memberName,omitempty"`
	Description  string   `json:"description,omitempty"`
	AmountInr    int64    `json:"amountInr"`
	BillPhotoRef string   `json:"billPhotoRef,omitempty"`
	RefEntryID   string   `json:"refEntryId,omitempty"`
	Approvers    []string `json:"approvers,omitempty"`
	EntryHash    string   `json:"entryHash"`
}

// FundStatementPayload is the exact JSON signed by HMAC-SHA256.
type FundStatementPayload struct {
	FundName                 string               `json:"fundName"`
	GeneratedAtMs            int64                `json:"generatedAtMs"`
	EntryCount               int                  `json:"entryCount"`
	TotalCollectedInr        int64                `json:"totalCollectedInr"`
	TotalApprovedExpensesInr int64                `json:"totalApprovedExpensesInr"`
	PendingExpensesInr       int64                `json:"pendingExpensesInr"`
	NetCorrectionsInr        int64                `json:"netCorrectionsInr"`
	RemainingBalanceInr      int64                `json:"remainingBalanceInr"`
	LedgerTipHash            string               `json:"ledgerTipHash"`
	Disclaimer               string               `json:"disclaimer"`
	Entries                  []FundStatementEntry `json:"entries"`
}

// FundStatement is a member-verifiable signed balance statement.
type FundStatement struct {
	Payload          FundStatementPayload `json:"payload"`
	Algorithm        string               `json:"algorithm"`        // HMAC-SHA256
	VerificationCode string               `json:"verificationCode"` // short 12-char uppercase code derived from Signature
	Signature        string               `json:"signature"`        // full 64-hex HMAC-SHA256
}

// FundState is persisted as the `fund` member of the Fees store.
type FundState struct {
	Entries          []*FundEntry   `json:"entries"`
	NextSeq          int64          `json:"nextSeq"`
	NextContribution int64          `json:"nextContribution"`
	NextExpense      int64          `json:"nextExpense"`
	NextCorrection   int64          `json:"nextCorrection"`
	SigningKey       string         `json:"signingKey"` // 64-hex HMAC-SHA256 key
	LedgerSeal       string         `json:"ledgerSeal"` // HMAC-SHA256 over full canonical Entries
	LastStatement    *FundStatement `json:"lastStatement,omitempty"`
}

func newFundSigningKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Store) fundOf(create bool, configuredSecret string) *FundState {
	if s.fund == nil && s.Fund != nil {
		var st FundState
		if json.Unmarshal(s.Fund, &st) == nil {
			if st.NextSeq < 1 {
				st.NextSeq = 1
			}
			if st.NextContribution < 1 {
				st.NextContribution = 1
			}
			if st.NextExpense < 1 {
				st.NextExpense = 1
			}
			if st.NextCorrection < 1 {
				st.NextCorrection = 1
			}
			if st.Entries == nil {
				st.Entries = []*FundEntry{}
			}
			if st.SigningKey == "" {
				if configuredSecret != "" {
					st.SigningKey = configuredSecret
				} else {
					st.SigningKey = newFundSigningKey()
				}
			}
			s.fund = &st
		}
	}
	if s.fund == nil && create {
		key := configuredSecret
		if key == "" {
			key = newFundSigningKey()
		}
		st := &FundState{
			Entries:          []*FundEntry{},
			NextSeq:          1,
			NextContribution: 1,
			NextExpense:      1,
			NextCorrection:   1,
			SigningKey:       key,
		}
		st.LedgerSeal = ComputeFundLedgerSeal(st.Entries, st.SigningKey)
		s.fund = st
	}
	return s.fund
}

func (st *FundState) byID(id string) *FundEntry {
	if st == nil {
		return nil
	}
	low := strings.ToLower(strings.TrimSpace(id))
	for _, e := range st.Entries {
		if strings.ToLower(e.EntryID) == low {
			return e
		}
	}
	return nil
}

func (st *FundState) tipHash() string {
	if st == nil || len(st.Entries) == 0 {
		return "genesis"
	}
	return st.Entries[len(st.Entries)-1].EntryHash
}

// ComputeFundEntryHash computes the immutable creation SHA-256 hash chaining PrevHash + immutable entry fields.
func ComputeFundEntryHash(e *FundEntry) string {
	payload := struct {
		Seq          int64  `json:"seq"`
		EntryID      string `json:"entryId"`
		Kind         string `json:"kind"`
		MemberName   string `json:"memberName,omitempty"`
		MemberPhone  string `json:"memberPhone,omitempty"`
		Description  string `json:"description,omitempty"`
		AmountInr    int64  `json:"amountInr"`
		BillPhotoRef string `json:"billPhotoRef,omitempty"`
		RequestedBy  string `json:"requestedBy"`
		RefEntryID   string `json:"refEntryId,omitempty"`
		AtMs         int64  `json:"atMs"`
		PrevHash     string `json:"prevHash"`
	}{
		Seq:          e.Seq,
		EntryID:      e.EntryID,
		Kind:         e.Kind,
		MemberName:   e.MemberName,
		MemberPhone:  e.MemberPhone,
		Description:  e.Description,
		AmountInr:    e.AmountInr,
		BillPhotoRef: e.BillPhotoRef,
		RequestedBy:  e.RequestedBy,
		RefEntryID:   e.RefEntryID,
		AtMs:         e.AtMs,
		PrevHash:     e.PrevHash,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// ComputeFundLedgerSeal computes an HMAC-SHA256 seal over every field of every ledger entry (including approvals and status).
func ComputeFundLedgerSeal(entries []*FundEntry, secret string) string {
	raw, _ := json.Marshal(entries)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("geometer-fund-ledger-v1:"))
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

// SignFundStatement builds and signs a FundStatement from the current FundState.
func SignFundStatement(st *FundState, fundName, disclaimer string, nowMs int64) *FundStatement {
	var collected, approvedExp, pendingExp, corrections int64
	rows := make([]FundStatementEntry, 0, len(st.Entries))
	for _, e := range st.Entries {
		var apprNames []string
		for _, ap := range e.Approvals {
			if ap.Decision == "approve" {
				apprNames = append(apprNames, ap.ApproverName)
			}
		}
		switch e.Kind {
		case FundKindContribution:
			if e.Status == FundStatusRecorded {
				collected += e.AmountInr
			}
		case FundKindExpense:
			if e.Status == FundStatusApproved {
				approvedExp += e.AmountInr
			} else if e.Status == FundStatusPendingApproval {
				pendingExp += e.AmountInr
			}
		case FundKindCorrection:
			if e.Status == FundStatusRecorded {
				corrections += e.AmountInr
			}
		}
		rows = append(rows, FundStatementEntry{
			Seq:          e.Seq,
			EntryID:      e.EntryID,
			Kind:         e.Kind,
			Status:       e.Status,
			MemberName:   e.MemberName,
			Description:  e.Description,
			AmountInr:    e.AmountInr,
			BillPhotoRef: e.BillPhotoRef,
			RefEntryID:   e.RefEntryID,
			Approvers:    apprNames,
			EntryHash:    e.EntryHash,
		})
	}
	payload := FundStatementPayload{
		FundName:                 fundName,
		GeneratedAtMs:            nowMs,
		EntryCount:               len(st.Entries),
		TotalCollectedInr:        collected,
		TotalApprovedExpensesInr: approvedExp,
		PendingExpensesInr:       pendingExp,
		NetCorrectionsInr:        corrections,
		RemainingBalanceInr:      collected - approvedExp + corrections,
		LedgerTipHash:            st.tipHash(),
		Disclaimer:               disclaimer,
		Entries:                  rows,
	}
	sig := signFundPayload(payload, st.SigningKey)
	return &FundStatement{
		Payload:          payload,
		Algorithm:        "HMAC-SHA256",
		VerificationCode: strings.ToUpper(sig[:12]),
		Signature:        sig,
	}
}

func signFundPayload(payload FundStatementPayload, secret string) string {
	raw, _ := json.Marshal(payload)
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("geometer-fund-statement-v1:"))
	mac.Write(raw)
	return hex.EncodeToString(mac.Sum(nil))
}

// VerifyFundState verifies both the per-entry SHA-256 hash chain and the whole-ledger HMAC-SHA256 seal.
func VerifyFundState(st *FundState) (bool, string) {
	if st == nil {
		return false, "fund state is missing"
	}
	if st.SigningKey == "" {
		return false, "signing key is missing"
	}
	prev := "genesis"
	for i, e := range st.Entries {
		if e.Seq != int64(i+1) {
			return false, fmt.Sprintf("entry sequence gap at index %d (got seq %d, want %d)", i, e.Seq, i+1)
		}
		if e.PrevHash != prev {
			return false, fmt.Sprintf("hash chain broken at %s (prevHash mismatch)", e.EntryID)
		}
		expectedHash := ComputeFundEntryHash(e)
		if e.EntryHash != expectedHash {
			return false, fmt.Sprintf("tampering detected on %s (entryHash mismatch)", e.EntryID)
		}
		prev = e.EntryHash
	}
	expectedSeal := ComputeFundLedgerSeal(st.Entries, st.SigningKey)
	if !hmac.Equal([]byte(st.LedgerSeal), []byte(expectedSeal)) {
		return false, "ledger HMAC seal mismatch (tampering detected in stored ledger)"
	}
	return true, "ok"
}

// VerifyFundStatement verifies a statement's HMAC-SHA256 signature AND checks that it matches the live SQLite ledger integrity.
func VerifyFundStatement(stmt *FundStatement, st *FundState) (bool, string) {
	if stmt == nil {
		return false, "statement is nil"
	}
	if ok, reason := VerifyFundState(st); !ok {
		return false, reason
	}
	expectedSig := signFundPayload(stmt.Payload, st.SigningKey)
	if !hmac.Equal([]byte(stmt.Signature), []byte(expectedSig)) {
		return false, "statement HMAC-SHA256 signature mismatch"
	}
	if strings.ToUpper(expectedSig[:12]) != stmt.VerificationCode {
		return false, "statement verification code mismatch"
	}
	if stmt.Payload.LedgerTipHash != st.tipHash() || stmt.Payload.EntryCount != len(st.Entries) {
		return false, "statement does not match current ledger tip"
	}
	return true, "ok"
}
