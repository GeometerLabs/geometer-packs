// Package mandate performs pure, deterministic constraint verification on
// AP2 W3C Verifiable Credential mandates and ACP/Razorpay delegated payment tokens.
//
// Architectural boundary: pure stdlib + core/money. Cryptographic key resolution
// and JWS/EdDSA/ES256 verification happen in adapters/protocols/ap2; core/mandate
// verifies the extracted claims against the cart, merchant audience, clock, and ceiling.
package mandate

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/commerce/core/money"
)

// Scheme identifies the authorization rail.
type Scheme string

const (
	SchemeAP2VC             Scheme = "ap2_vc"
	SchemeACPSPT            Scheme = "acp_spt"
	SchemeRazorpayUPIResPay Scheme = "razorpay_upi_reserve"
)

// Mandate holds verified claims extracted from an AP2 VC or delegated payment token.
type Mandate struct {
	MandateID         string         `json:"mandate_id"`
	Scheme            Scheme         `json:"scheme"`
	Issuer            string         `json:"issuer"`
	Subject           string         `json:"subject,omitempty"`
	Audience          string         `json:"audience"` // merchant store_id or origin
	Currency          money.Currency `json:"currency"`
	MaxAmountMinor    int64          `json:"max_amount_minor"`
	NotBefore         time.Time      `json:"nbf"`
	ExpiresAt         time.Time      `json:"exp"`
	AllowedSKUs       []string       `json:"allowed_skus,omitempty"`
	AllowedCategories []string       `json:"allowed_categories,omitempty"`
	BoundCartSHA256   string         `json:"bound_cart_sha256,omitempty"` // if set, cart mutation invalidates mandate
	BoundSessionID    string         `json:"bound_session_id,omitempty"`
	SignatureVerified bool           `json:"signature_verified"`
}

// Digest returns a deterministic SHA-256 fingerprint of the mandate claims.
func (m Mandate) Digest() string {
	b, _ := json.Marshal(m)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// CheckContext supplies the merchant store and cart parameters to verify against.
type CheckContext struct {
	StoreID         string
	SessionID       string
	Currency        money.Currency
	GrandTotalMinor int64
	CartSHA256      string
	SKUs            []string
	Categories      []string
	Now             time.Time
}

// Result is the deterministic outcome of checking a mandate.
type Result struct {
	OK          bool
	RefusalCode string // "" if OK, otherwise "mandate_invalid" or "mandate_exceeded"
	Reason      string
}

// Verify checks all mandate constraints per ADR 0003.
func Verify(m Mandate, ctx CheckContext) Result {
	if !m.SignatureVerified {
		return Result{RefusalCode: "mandate_invalid", Reason: "mandate cryptographic signature not verified"}
	}
	if m.MandateID == "" || m.Issuer == "" || m.Audience == "" {
		return Result{RefusalCode: "mandate_invalid", Reason: "mandate missing mandate_id, issuer or audience"}
	}
	if m.Audience != ctx.StoreID {
		return Result{RefusalCode: "mandate_invalid", Reason: fmt.Sprintf("mandate audience %q does not match store %q", m.Audience, ctx.StoreID)}
	}
	if ctx.Now.IsZero() {
		return Result{RefusalCode: "mandate_invalid", Reason: "verification timestamp is zero"}
	}
	if !m.NotBefore.IsZero() && ctx.Now.Before(m.NotBefore) {
		return Result{RefusalCode: "mandate_invalid", Reason: "mandate not yet valid (nbf)"}
	}
	if m.ExpiresAt.IsZero() || !ctx.Now.Before(m.ExpiresAt) {
		return Result{RefusalCode: "mandate_invalid", Reason: "mandate expired"}
	}
	if m.Currency != ctx.Currency {
		return Result{RefusalCode: "mandate_invalid", Reason: fmt.Sprintf("mandate currency %s != cart currency %s", m.Currency, ctx.Currency)}
	}
	if m.BoundSessionID != "" && m.BoundSessionID != ctx.SessionID {
		return Result{RefusalCode: "mandate_invalid", Reason: "mandate bound to a different checkout session"}
	}
	if m.BoundCartSHA256 != "" && m.BoundCartSHA256 != ctx.CartSHA256 {
		return Result{RefusalCode: "mandate_invalid", Reason: "cart was modified after mandate binding"}
	}
	if len(m.AllowedSKUs) > 0 {
		if len(ctx.SKUs) == 0 {
			return Result{RefusalCode: "mandate_invalid", Reason: "mandate restricts allowed_skus but cart skus are empty"}
		}
		for _, sku := range ctx.SKUs {
			if !slices.Contains(m.AllowedSKUs, sku) {
				return Result{RefusalCode: "mandate_invalid", Reason: fmt.Sprintf("sku %q outside mandate allowed_skus", sku)}
			}
		}
	}
	if len(m.AllowedCategories) > 0 {
		if len(ctx.Categories) == 0 {
			return Result{RefusalCode: "mandate_invalid", Reason: "mandate restricts allowed_categories but cart categories are empty"}
		}
		for _, cat := range ctx.Categories {
			if !slices.Contains(m.AllowedCategories, cat) {
				return Result{RefusalCode: "mandate_invalid", Reason: fmt.Sprintf("category %q outside mandate allowed_categories", cat)}
			}
		}
	}
	if m.MaxAmountMinor <= 0 {
		return Result{RefusalCode: "mandate_invalid", Reason: "mandate max_amount_minor must be positive"}
	}
	if ctx.GrandTotalMinor > m.MaxAmountMinor {
		return Result{
			RefusalCode: "mandate_exceeded",
			Reason:      fmt.Sprintf("cart total %d exceeds mandate ceiling %d %s", ctx.GrandTotalMinor, m.MaxAmountMinor, m.Currency),
		}
	}
	return Result{OK: true}
}
