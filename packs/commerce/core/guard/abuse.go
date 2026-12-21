// Pure deterministic return-abuse evaluation and privacy-preserving buyer
// identity-linking hashes for post-purchase returns and exchanges.
package guard

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"unicode"

	"github.com/GeometerLabs/commerce/core/cart"
)

// AbuseAction specifies what Guard should do when return-abuse signals fire.
type AbuseAction string

const (
	// AbuseActionRequireApproval routes flagged returns/exchanges to one-shot bound human approval (default).
	AbuseActionRequireApproval AbuseAction = "require_approval"
	// AbuseActionRefuse fails closed with RefusalReturnAbuseHold.
	AbuseActionRefuse AbuseAction = "refuse"
)

// AbusePolicy configures merchant-tunable deterministic return-abuse thresholds.
// Zero thresholds disable their respective individual signal.
type AbusePolicy struct {
	MaxReturnRateBps          int64       `json:"max_return_rate_bps,omitempty"`           // e.g. 3500 = 35%
	MinOrdersForRateCheck     int         `json:"min_orders_for_rate_check,omitempty"`     // e.g. 3; avoids flagging brand-new buyers
	MaxRefundNotional30dMinor int64       `json:"max_refund_notional_30d_minor,omitempty"` // 30-day rolling refund notional cap
	MaxLifetimeReturnCount    int         `json:"max_lifetime_return_count,omitempty"`     // lifetime return count ceiling
	MaxINRClaims90d           int         `json:"max_inr_claims_90d,omitempty"`            // 90-day "item_not_received" claim ceiling
	MaxConditionFlags180d     int         `json:"max_condition_flags_180d,omitempty"`      // 180-day "damaged_or_worn" / wardrobing flag ceiling
	LateWindowDaysThreshold   int         `json:"late_window_days_threshold,omitempty"`    // e.g. 2 = within last 2 days of return window
	MaxLateWindowReturns180d  int         `json:"max_late_window_returns_180d,omitempty"`  // 180-day late-window return ceiling
	Action                    AbuseAction `json:"action,omitempty"`                        // defaults to AbuseActionRequireApproval
}

// BuyerReturnProfile summarizes historical buyer return/refund metrics across
// linked accounts. Callers populate this from durable storage before calling Guard.
type BuyerReturnProfile struct {
	BuyerID                 string `json:"buyer_id"`
	LinkedAccountCount      int    `json:"linked_account_count,omitempty"` // total distinct accounts linked via identity hashes (>1 flags linked_multi_account)
	DeliveredOrders90d      int    `json:"delivered_orders_90d,omitempty"`
	ReturnedOrders90d       int    `json:"returned_orders_90d,omitempty"`
	RefundsCount30d         int    `json:"refunds_count_30d,omitempty"`
	RefundsNotional30dMinor int64  `json:"refunds_notional_30d_minor,omitempty"`
	LifetimeReturnCount     int    `json:"lifetime_return_count,omitempty"`
	INRClaims90d            int    `json:"inr_claims_90d,omitempty"`
	ConditionFlags180d      int    `json:"condition_flags_180d,omitempty"`
	LateWindowReturns180d   int    `json:"late_window_returns_180d,omitempty"`
}

// AbuseResult is the deterministic output of EvaluateReturnAbuse.
type AbuseResult struct {
	Flagged bool        `json:"flagged"`
	Action  AbuseAction `json:"action,omitempty"`
	Flags   []string    `json:"flags,omitempty"`
	Reason  string      `json:"reason,omitempty"`
}

// EvaluateReturnAbuse evaluates deterministic return-abuse signals against the
// merchant's Policy and the buyer's historical return profile.
func EvaluateReturnAbuse(
	pol Policy,
	profile BuyerReturnProfile,
	requestedAmountMinor int64,
	daysSinceDelivery int,
	returnWindowDays int,
	reasonCode string,
) AbuseResult {
	ap := pol.Abuse
	normReason := strings.ToLower(strings.TrimSpace(reasonCode))

	var flags []string
	var reasons []string
	add := func(flag, detail string) {
		flags = append(flags, flag)
		reasons = append(reasons, detail)
	}

	// 1. High 90-day return rate (only once buyer meets minimum delivered order sample).
	if ap.MaxReturnRateBps > 0 {
		minOrders := ap.MinOrdersForRateCheck
		if minOrders <= 0 {
			minOrders = 1
		}
		if profile.DeliveredOrders90d >= minOrders && profile.DeliveredOrders90d > 0 {
			projectedReturns, ok1 := cart.SafeAddInt64(int64(profile.ReturnedOrders90d), 1)
			scaledReturns, ok2 := cart.SafeMulInt64(projectedReturns, cart.BpsDenominator)
			if !ok1 || !ok2 {
				add("high_return_rate", fmt.Sprintf("projected 90d return rate overflows cap %d bps", ap.MaxReturnRateBps))
			} else {
				rateBps := scaledReturns / int64(profile.DeliveredOrders90d)
				if rateBps > ap.MaxReturnRateBps {
					add("high_return_rate", fmt.Sprintf("projected 90d return rate %d bps (%d/%d) exceeds cap %d bps",
						rateBps, projectedReturns, profile.DeliveredOrders90d, ap.MaxReturnRateBps))
				}
			}
		}
	}

	// 2. 30-day refund count velocity cap.
	if pol.MaxRefundsPerBuyer30d > 0 && profile.RefundsCount30d >= pol.MaxRefundsPerBuyer30d {
		add("refund_velocity_30d", fmt.Sprintf("30d refund count %d reached cap %d",
			profile.RefundsCount30d, pol.MaxRefundsPerBuyer30d))
	}

	// 3. 30-day rolling refund notional cap.
	if ap.MaxRefundNotional30dMinor > 0 {
		addAmt := requestedAmountMinor
		if addAmt < 0 {
			addAmt = 0
		}
		projected, ok := cart.SafeAddInt64(profile.RefundsNotional30dMinor, addAmt)
		if !ok || projected > ap.MaxRefundNotional30dMinor {
			add("refund_notional_30d", fmt.Sprintf("projected 30d refund notional exceeds cap %d",
				ap.MaxRefundNotional30dMinor))
		}
	}

	// 4. Lifetime return count ceiling.
	if ap.MaxLifetimeReturnCount > 0 && profile.LifetimeReturnCount >= ap.MaxLifetimeReturnCount {
		add("lifetime_return_cap", fmt.Sprintf("lifetime return count %d reached cap %d",
			profile.LifetimeReturnCount, ap.MaxLifetimeReturnCount))
	}

	// 5. 90-day Item-Not-Received (INR) claim pattern.
	if ap.MaxINRClaims90d > 0 {
		projectedINR := profile.INRClaims90d
		if normReason == "item_not_received" {
			projectedINR++
		}
		if projectedINR > ap.MaxINRClaims90d {
			add("inr_claim_pattern", fmt.Sprintf("90d item_not_received claims %d exceeds cap %d",
				projectedINR, ap.MaxINRClaims90d))
		}
	}

	// 6. 180-day damaged/worn (wardrobing) condition flag pattern.
	if ap.MaxConditionFlags180d > 0 {
		projectedCond := profile.ConditionFlags180d
		if normReason == "damaged_or_worn" {
			projectedCond++
		}
		if projectedCond > ap.MaxConditionFlags180d {
			add("condition_wardrobing_flags", fmt.Sprintf("180d condition/wardrobing flags %d exceeds cap %d",
				projectedCond, ap.MaxConditionFlags180d))
		}
	}

	// 7. 180-day late-window return pattern (returns clustered in the final days of the window).
	if ap.MaxLateWindowReturns180d > 0 {
		projectedLate := profile.LateWindowReturns180d
		if ap.LateWindowDaysThreshold > 0 && returnWindowDays > 0 && daysSinceDelivery >= 0 {
			if returnWindowDays-daysSinceDelivery <= ap.LateWindowDaysThreshold {
				projectedLate++
			}
		}
		if projectedLate > ap.MaxLateWindowReturns180d {
			add("late_window_pattern", fmt.Sprintf("180d late-window returns %d exceeds cap %d",
				projectedLate, ap.MaxLateWindowReturns180d))
		}
	}

	// 8. Multiple accounts linked via normalized identity tokens.
	if profile.LinkedAccountCount > 1 {
		add("linked_multi_account", fmt.Sprintf("buyer linked across %d accounts via shared identity token",
			profile.LinkedAccountCount))
	}

	if len(flags) == 0 {
		return AbuseResult{}
	}

	action := ap.Action
	if action == "" {
		action = AbuseActionRequireApproval
	}
	return AbuseResult{
		Flagged: true,
		Action:  action,
		Flags:   flags,
		Reason:  strings.Join(reasons, "; "),
	}
}

const buyerLinkHashPrefix = "geometer-buyer-link/1"

// HashIdentityToken computes a domain-separated SHA-256 hex digest over a
// normalized buyer identity attribute ("phone", "email", "address", "payment").
// Returns "" if kind or the normalized value is empty.
func HashIdentityToken(kind, raw string) string {
	k := strings.ToLower(strings.TrimSpace(kind))
	if k == "" {
		return ""
	}
	norm := normalizeIdentityToken(k, raw)
	if norm == "" {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(buyerLinkHashPrefix))
	h.Write([]byte{0})
	h.Write([]byte(k))
	h.Write([]byte{0})
	h.Write([]byte(norm))
	return hex.EncodeToString(h.Sum(nil))
}

func normalizeIdentityToken(kind, raw string) string {
	switch kind {
	case "phone":
		var b strings.Builder
		b.Grow(len(raw))
		for _, r := range raw {
			if r >= '0' && r <= '9' {
				b.WriteRune(r)
			}
		}
		return b.String()
	case "email", "payment":
		return strings.ToLower(strings.TrimSpace(raw))
	case "address":
		lower := strings.ToLower(strings.TrimSpace(raw))
		var b strings.Builder
		b.Grow(len(lower))
		needSpace := false
		for _, r := range lower {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				if needSpace && b.Len() > 0 {
					b.WriteByte(' ')
				}
				b.WriteRune(r)
				needSpace = false
			} else if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
				needSpace = true
			}
		}
		return b.String()
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}
