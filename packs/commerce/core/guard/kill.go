// Ported from markets/core/risk/kill.go, 6 Dec 2026; changes: scopes changed
// from (global, account, strategy, symbol) to (global, protocol, agent_id, sku, promo_id),
// modes changed to halt_all, no_new_checkouts, browse_only.

// Package guard implements the deterministic Checkout & Margin Guard kernel
// enforcing all 13 check families and refusal codes from docs/product.md §3B.
//
// Architectural boundary: pure Go stdlib + core/{catalog,cart,mandate,promo,claim,money,attest}.
package guard

import "time"

// KillScope identifies the blast radius of an operator kill switch.
type KillScope string

const (
	ScopeGlobal   KillScope = "global"
	ScopeProtocol KillScope = "protocol"
	ScopeAgentID  KillScope = "agent_id"
	ScopeSKU      KillScope = "sku"
	ScopePromoID  KillScope = "promo_id"
)

// KillMode defines what actions are blocked while a kill switch is engaged.
type KillMode string

const (
	ModeDisarmed       KillMode = "disarmed"
	ModeHaltAll        KillMode = "halt_all"         // blocks everything including checkouts and refunds
	ModeNoNewCheckouts KillMode = "no_new_checkouts" // blocks new checkouts/holds; existing paid orders still fulfil/refund
	ModeBrowseOnly     KillMode = "browse_only"      // allows catalog search/get only; blocks quotes, holds, checkouts
)

// KillRule is one active kill-switch entry.
type KillRule struct {
	Scope     KillScope `json:"scope"`
	Target    string    `json:"target,omitempty"` // empty for global
	Mode      KillMode  `json:"mode"`
	Reason    string    `json:"reason"`
	UpdatedAt time.Time `json:"updated_at"`
}

// KillState holds all active kill-switch rules.
type KillState struct {
	Rules []KillRule `json:"rules,omitempty"`
}

// Blocks reports whether an action ("browse", "quote", "checkout", "refund") is
// blocked by any active kill switch for the given protocol, agent, SKUs, or promos.
func (k KillState) Blocks(action, protocol, agentID string, skus, promos []string) (bool, string) {
	for _, r := range k.Rules {
		if r.Mode == ModeDisarmed || r.Mode == "" {
			continue
		}
		if !ruleMatches(r, protocol, agentID, skus, promos) {
			continue
		}
		switch r.Mode {
		case ModeHaltAll:
			return true, r.Reason
		case ModeNoNewCheckouts:
			if action == "checkout" || action == "reserve" || action == "capture" {
				return true, r.Reason
			}
		case ModeBrowseOnly:
			if action != "browse" {
				return true, r.Reason
			}
		default:
			reason := r.Reason
			if reason == "" {
				reason = "unknown kill switch mode: " + string(r.Mode)
			}
			return true, reason
		}
	}
	return false, ""
}

func ruleMatches(r KillRule, protocol, agentID string, skus, promos []string) bool {
	switch r.Scope {
	case ScopeGlobal:
		return true
	case ScopeProtocol:
		return r.Target == protocol
	case ScopeAgentID:
		return r.Target == agentID
	case ScopeSKU:
		for _, s := range skus {
			if s == r.Target {
				return true
			}
		}
	case ScopePromoID:
		for _, p := range promos {
			if p == r.Target {
				return true
			}
		}
	}
	return false
}
