// Package cart computes exact minor-unit quotes, tax, shipping, gateway fee
// deductions, net merchant realization, cost floors, and deterministic cart
// SHA-256 digests per ADR 0004.
//
// Architectural boundary: pure Go stdlib + core/catalog + core/money. Zero floats.
package cart

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"

	"github.com/GeometerLabs/commerce/core/catalog"
	"github.com/GeometerLabs/commerce/core/money"
)

// LineRequest is one SKU and quantity requested in a cart.
type LineRequest struct {
	SKU      string `json:"sku"`
	Quantity int64  `json:"quantity"`
}

// ShippingSpec captures customer-paid shipping and merchant shipping subsidy.
type ShippingSpec struct {
	ChargedMinor int64 `json:"charged_minor"` // paid by buyer
	CostMinor    int64 `json:"cost_minor"`    // merchant's actual carrier cost
}

// SubsidyMinor returns the net shipping subsidy absorbed by the merchant (never negative).
func (s ShippingSpec) SubsidyMinor() int64 {
	if s.CostMinor > s.ChargedMinor {
		return s.CostMinor - s.ChargedMinor
	}
	return 0
}

// GatewayFeeModel estimates payment gateway MDR + fixed fee + GST on fee in integer minor units.
type GatewayFeeModel struct {
	Gateway     string `json:"gateway"`
	MDRBps      int64  `json:"mdr_bps"`        // e.g. 200 = 2.00%
	FixedMinor  int64  `json:"fixed_minor"`    // e.g. 30 cents for Stripe USD
	GSTOnFeeBps int64  `json:"gst_on_fee_bps"` // e.g. 1800 = 18% GST on MDR in India
}

// EstimateFeeMinorChecked computes the ceiling gateway fee in minor units,
// returning an error if any intermediate or final calculation overflows int64
// or if fee configuration parameters are negative.
func (g GatewayFeeModel) EstimateFeeMinorChecked(grossPayableMinor int64) (int64, error) {
	if grossPayableMinor <= 0 {
		return 0, nil
	}
	if g.MDRBps < 0 || g.FixedMinor < 0 || g.GSTOnFeeBps < 0 {
		return 0, fmt.Errorf("cart: negative gateway fee parameter")
	}
	mdr, ok := MulDivBpsCeil(grossPayableMinor, g.MDRBps)
	if !ok {
		return 0, fmt.Errorf("cart: gateway MDR fee overflow")
	}
	base, ok := SafeAddInt64(mdr, g.FixedMinor)
	if !ok {
		return 0, fmt.Errorf("cart: gateway base fee overflow")
	}
	if g.GSTOnFeeBps == 0 {
		return base, nil
	}
	gst, ok := MulDivBpsCeil(base, g.GSTOnFeeBps)
	if !ok {
		return 0, fmt.Errorf("cart: gateway GST fee overflow")
	}
	total, ok := SafeAddInt64(base, gst)
	if !ok {
		return 0, fmt.Errorf("cart: gateway total fee overflow")
	}
	return total, nil
}

// EstimateFeeMinor computes the ceiling gateway fee in minor units so margin
// checks never under-estimate gateway charges. On overflow it saturates to
// math.MaxInt64 (fail closed).
func (g GatewayFeeModel) EstimateFeeMinor(grossPayableMinor int64) int64 {
	fee, err := g.EstimateFeeMinorChecked(grossPayableMinor)
	if err != nil {
		return math.MaxInt64
	}
	return fee
}

// QuotedLine is one priced line item in a binding quote.
type QuotedLine struct {
	SKU            string `json:"sku"`
	Title          string `json:"title"`
	Category       string `json:"category,omitempty"`
	Quantity       int64  `json:"quantity"`
	UnitPriceMinor int64  `json:"unit_price_minor"`
	GrossMinor     int64  `json:"gross_minor"`
	DiscountMinor  int64  `json:"discount_minor"`
	TaxMinor       int64  `json:"tax_minor"`
	LineTotalMinor int64  `json:"line_total_minor"`
	CostFloorMinor int64  `json:"cost_floor_minor"` // (UnitCostMinor + MinMarginMinor) * Quantity
	CostConfigured bool   `json:"cost_configured"`
}

// Quote is the canonical, deterministic quote produced from a cart, promos, shipping and fee model.
type Quote struct {
	Currency             money.Currency `json:"currency"`
	Lines                []QuotedLine   `json:"lines"`
	GrossItemTotalMinor  int64          `json:"gross_item_total_minor"`
	TotalDiscountMinor   int64          `json:"total_discount_minor"`
	TaxTotalMinor        int64          `json:"tax_total_minor"`
	ShippingChargedMinor int64          `json:"shipping_charged_minor"`
	ShippingSubsidyMinor int64          `json:"shipping_subsidy_minor"`
	GrandTotalMinor      int64          `json:"grand_total_minor"`
	EstimatedFeeMinor    int64          `json:"estimated_fee_minor"`
	NetRealizationMinor  int64          `json:"net_realization_minor"`
	CostFloorTotalMinor  int64          `json:"cost_floor_total_minor"`
	NetMarginMinor       int64          `json:"net_margin_minor"` // NetRealizationMinor - CostFloorTotalMinor
	AppliedPromos        []string       `json:"applied_promos,omitempty"`
	CartSHA256           string         `json:"cart_sha256"`
}

// ComputeQuote computes an exact integer minor-unit Quote per ADR 0004.
// lineDiscounts maps SKU -> total discount in minor units for that line;
// orderDiscountMinor is any cart-level discount; shippingWaived waives ShippingSpec.ChargedMinor.
func ComputeQuote(
	currency money.Currency,
	products map[string]catalog.Product,
	items []LineRequest,
	lineDiscounts map[string]int64,
	orderDiscountMinor int64,
	appliedPromos []string,
	shipping ShippingSpec,
	feeModel GatewayFeeModel,
) (Quote, error) {
	if _, err := money.MinorUnitScale(currency); err != nil {
		return Quote{}, err
	}
	canonical, err := CanonicalizeItems(items)
	if err != nil {
		return Quote{}, err
	}
	if shipping.ChargedMinor < 0 || shipping.CostMinor < 0 {
		return Quote{}, fmt.Errorf("cart: negative shipping amount")
	}

	q := Quote{
		Currency:             currency,
		ShippingChargedMinor: shipping.ChargedMinor,
		ShippingSubsidyMinor: shipping.SubsidyMinor(),
	}
	if len(appliedPromos) > 0 {
		q.AppliedPromos = append([]string(nil), appliedPromos...)
		sort.Strings(q.AppliedPromos)
	}

	for _, it := range canonical {
		sku := it.SKU
		qty := it.Quantity
		p, ok := products[sku]
		if !ok {
			return Quote{}, fmt.Errorf("cart: unknown sku %q", sku)
		}
		if p.Currency != currency {
			return Quote{}, fmt.Errorf("cart: sku %s currency %s != cart currency %s", sku, p.Currency, currency)
		}
		if p.UnitPriceMinor < 0 || p.UnitCostMinor < 0 || p.MinMarginMinor < 0 || p.TaxRateBps < 0 {
			return Quote{}, fmt.Errorf("cart: sku %q has negative pricing or tax configuration", sku)
		}
		gross, ok := SafeMulInt64(p.UnitPriceMinor, qty)
		if !ok {
			return Quote{}, fmt.Errorf("cart: gross price overflow for sku %q", sku)
		}
		disc := lineDiscounts[sku]
		if disc < 0 {
			disc = 0
		}
		if disc > gross {
			disc = gross
		}
		taxable := gross - disc
		tax, ok := MulDivBpsHalfUp(taxable, p.TaxRateBps)
		if !ok {
			return Quote{}, fmt.Errorf("cart: tax overflow for sku %q", sku)
		}
		lineTotal, ok := SafeAddInt64(taxable, tax)
		if !ok {
			return Quote{}, fmt.Errorf("cart: line total overflow for sku %q", sku)
		}
		unitFloor, ok := SafeAddInt64(p.UnitCostMinor, p.MinMarginMinor)
		if !ok {
			return Quote{}, fmt.Errorf("cart: unit cost floor overflow for sku %q", sku)
		}
		floor, ok := SafeMulInt64(unitFloor, qty)
		if !ok {
			return Quote{}, fmt.Errorf("cart: cost floor overflow for sku %q", sku)
		}

		q.Lines = append(q.Lines, QuotedLine{
			SKU:            sku,
			Title:          p.Title,
			Category:       p.Category,
			Quantity:       qty,
			UnitPriceMinor: p.UnitPriceMinor,
			GrossMinor:     gross,
			DiscountMinor:  disc,
			TaxMinor:       tax,
			LineTotalMinor: lineTotal,
			CostFloorMinor: floor,
			CostConfigured: p.CostConfigured,
		})
		if q.GrossItemTotalMinor, ok = SafeAddInt64(q.GrossItemTotalMinor, gross); !ok {
			return Quote{}, fmt.Errorf("cart: gross item total overflow")
		}
		if q.TotalDiscountMinor, ok = SafeAddInt64(q.TotalDiscountMinor, disc); !ok {
			return Quote{}, fmt.Errorf("cart: total discount overflow")
		}
		if q.TaxTotalMinor, ok = SafeAddInt64(q.TaxTotalMinor, tax); !ok {
			return Quote{}, fmt.Errorf("cart: tax total overflow")
		}
		if q.CostFloorTotalMinor, ok = SafeAddInt64(q.CostFloorTotalMinor, floor); !ok {
			return Quote{}, fmt.Errorf("cart: cost floor total overflow")
		}
	}

	if orderDiscountMinor > 0 {
		maxRem := q.GrossItemTotalMinor - q.TotalDiscountMinor
		if orderDiscountMinor > maxRem {
			orderDiscountMinor = maxRem
		}
		var ok bool
		if q.TotalDiscountMinor, ok = SafeAddInt64(q.TotalDiscountMinor, orderDiscountMinor); !ok {
			return Quote{}, fmt.Errorf("cart: total discount overflow")
		}
	}

	// Buyer pays: (Gross - TotalDiscounts) + Tax + ShippingCharged
	netItems := q.GrossItemTotalMinor - q.TotalDiscountMinor
	withTax, ok := SafeAddInt64(netItems, q.TaxTotalMinor)
	if !ok {
		return Quote{}, fmt.Errorf("cart: grand total overflow")
	}
	grand, ok := SafeAddInt64(withTax, q.ShippingChargedMinor)
	if !ok {
		return Quote{}, fmt.Errorf("cart: grand total overflow")
	}
	if grand < 0 {
		grand = 0
	}
	q.GrandTotalMinor = grand

	fee, err := feeModel.EstimateFeeMinorChecked(q.GrandTotalMinor)
	if err != nil {
		return Quote{}, err
	}
	q.EstimatedFeeMinor = fee

	// ADR 0004: NetRealization = GrossItemTotal - TotalDiscounts + ShippingCollected - ShippingSubsidy - EstimatedGatewayFee
	// (Tax is pass-through to the tax authority and excluded from merchant realization.)
	realization, ok := SafeAddInt64(netItems, q.ShippingChargedMinor)
	if !ok {
		return Quote{}, fmt.Errorf("cart: net realization overflow")
	}
	if realization, ok = SafeSubInt64(realization, q.ShippingSubsidyMinor); !ok {
		return Quote{}, fmt.Errorf("cart: net realization overflow")
	}
	if realization, ok = SafeSubInt64(realization, q.EstimatedFeeMinor); !ok {
		return Quote{}, fmt.Errorf("cart: net realization overflow")
	}
	q.NetRealizationMinor = realization
	margin, ok := SafeSubInt64(q.NetRealizationMinor, q.CostFloorTotalMinor)
	if !ok {
		return Quote{}, fmt.Errorf("cart: net margin overflow")
	}
	q.NetMarginMinor = margin
	q.CartSHA256 = computeCartDigest(q)
	return q, nil
}

func computeCartDigest(q Quote) string {
	type digestLine struct {
		SKU            string `json:"sku"`
		Quantity       int64  `json:"quantity"`
		UnitPriceMinor int64  `json:"unit_price_minor"`
		DiscountMinor  int64  `json:"discount_minor"`
		TaxMinor       int64  `json:"tax_minor"`
	}
	payload := struct {
		Currency             money.Currency `json:"currency"`
		Lines                []digestLine   `json:"lines"`
		TotalDiscountMinor   int64          `json:"total_discount_minor"`
		ShippingChargedMinor int64          `json:"shipping_charged_minor"`
		GrandTotalMinor      int64          `json:"grand_total_minor"`
		AppliedPromos        []string       `json:"applied_promos,omitempty"`
	}{
		Currency:             q.Currency,
		TotalDiscountMinor:   q.TotalDiscountMinor,
		ShippingChargedMinor: q.ShippingChargedMinor,
		GrandTotalMinor:      q.GrandTotalMinor,
		AppliedPromos:        q.AppliedPromos,
	}
	for _, l := range q.Lines {
		payload.Lines = append(payload.Lines, digestLine{
			SKU:            l.SKU,
			Quantity:       l.Quantity,
			UnitPriceMinor: l.UnitPriceMinor,
			DiscountMinor:  l.DiscountMinor,
			TaxMinor:       l.TaxMinor,
		})
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
