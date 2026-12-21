// Package catalog defines the canonical SKU, product, pricing cost-basis,
// checkout eligibility, inventory and seller-policy model for Geometer Commerce.
//
// Architectural boundary: pure Go stdlib + core/money only, zero I/O.
package catalog

import (
	"fmt"

	"github.com/GeometerLabs/commerce/core/money"
)

// Availability matches ACP / UCP stock availability states.
type Availability string

const (
	InStock    Availability = "in_stock"
	OutOfStock Availability = "out_of_stock"
	Preorder   Availability = "preorder"
	Backorder  Availability = "backorder"
)

// Product is the canonical merchant SKU representation shared across ACP, UCP, MCP and Guard.
type Product struct {
	SKU              string         `json:"sku"`
	Title            string         `json:"title"`
	Description      string         `json:"description"`
	Category         string         `json:"category,omitempty"`
	TaxonomyNodeID   string         `json:"taxonomy_node_id,omitempty"`
	Currency         money.Currency `json:"currency"`
	UnitPriceMinor   int64          `json:"unit_price_minor"`
	UnitCostMinor    int64          `json:"unit_cost_minor"` // merchant cost basis (0 means unset unless CostConfigured=true)
	CostConfigured   bool           `json:"cost_configured"`
	MinMarginMinor   int64          `json:"min_margin_minor"` // minimum net realization above cost per unit
	TaxRateBps       int64          `json:"tax_rate_bps"`     // e.g. 1800 = 18% GST
	StockAvailable   int64          `json:"stock_available"`
	Availability     Availability   `json:"availability"`
	EnableSearch     bool           `json:"enable_search"`
	EnableCheckout   bool           `json:"enable_checkout"`
	NonReturnable    bool           `json:"non_returnable,omitempty"`
	ReturnWindowDays int            `json:"return_window_days,omitempty"`
	ExcludedPromos   []string       `json:"excluded_promos,omitempty"`
	MOQ              int64          `json:"moq,omitempty"` // B2B minimum order quantity
	MaxUnitsPerOrder int64          `json:"max_units_per_order,omitempty"`
	URL              string         `json:"url"`
	ImageURL         string         `json:"image_url,omitempty"`
}

// Validate checks basic invariants on a product record.
func (p Product) Validate() error {
	if p.SKU == "" {
		return fmt.Errorf("catalog: sku is required")
	}
	if p.Title == "" {
		return fmt.Errorf("catalog: product %s missing title", p.SKU)
	}
	if _, err := money.MinorUnitScale(p.Currency); err != nil {
		return fmt.Errorf("catalog: product %s: %w", p.SKU, err)
	}
	if p.UnitPriceMinor <= 0 {
		return fmt.Errorf("catalog: product %s unit_price_minor must be positive", p.SKU)
	}
	if p.UnitCostMinor < 0 || p.MinMarginMinor < 0 || p.TaxRateBps < 0 {
		return fmt.Errorf("catalog: product %s has negative cost, margin or tax rate", p.SKU)
	}
	return nil
}
