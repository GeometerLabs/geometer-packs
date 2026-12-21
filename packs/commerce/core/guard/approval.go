// Bound one-shot human approval semantics ported from agents/modules/approvals,
// 6 Dec 2026; changes: binds (store_id, session_id, cart_sha256, net_realization, expiry).
package guard

import (
	"fmt"
	"time"
)

// BoundApproval represents a merchant's one-shot human approval bound to an exact cart digest.
type BoundApproval struct {
	ApprovalID          string    `json:"approval_id"`
	StoreID             string    `json:"store_id"`
	SessionID           string    `json:"session_id"`
	CartSHA256          string    `json:"cart_sha256"`
	NetRealizationMinor int64     `json:"net_realization_minor"`
	Approver            string    `json:"approver"`
	Channel             string    `json:"channel"`
	ExpiresAt           time.Time `json:"expires_at"`
	Consumed            bool      `json:"consumed"`
}

// Verify checks that an approval matches the exact store, session, cart digest,
// net realization, has not expired, and has not already been consumed.
func (a BoundApproval) Verify(storeID, sessionID, cartSHA256 string, netRealizationMinor int64, now time.Time) error {
	if a.ApprovalID == "" {
		return fmt.Errorf("approval_id is empty")
	}
	if a.Consumed {
		return fmt.Errorf("approval %s was already consumed", a.ApprovalID)
	}
	if !a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt) {
		return fmt.Errorf("approval %s expired at %s", a.ApprovalID, a.ExpiresAt.Format(time.RFC3339))
	}
	if a.StoreID != storeID || a.SessionID != sessionID {
		return fmt.Errorf("approval %s bound to different store or session", a.ApprovalID)
	}
	if a.CartSHA256 != cartSHA256 {
		return fmt.Errorf("approval %s cart digest mismatch (cart modified after approval)", a.ApprovalID)
	}
	if a.NetRealizationMinor != netRealizationMinor {
		return fmt.Errorf("approval %s net realization mismatch", a.ApprovalID)
	}
	return nil
}
