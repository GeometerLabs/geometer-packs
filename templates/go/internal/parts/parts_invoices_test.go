package parts

import (
	"testing"
)

func TestJoinOwnerViewsCarriesInvoicesAndOneTap(t *testing.T) {
	views := []map[string]any{
		{
			"shop":     map[string]any{"name": "Sharma Desk", "timezone": "Asia/Kolkata", "ownerLanguage": "en"},
			"kind":     "orders",
			"services": []any{},
			"items":    []any{map[string]any{"kind": "hold_ask", "case": "o-1"}},
			"upcoming": []any{},
		},
		{
			"shop":     map[string]any{"name": "Sharma Desk", "timezone": "Asia/Kolkata", "ownerLanguage": "en"},
			"kind":     "fees",
			"services": []any{},
			"items":    []any{},
			"upcoming": []any{},
			"invoices": map[string]any{
				"companyName":  "Sharma Desk",
				"deliveryMode": "manual",
				"counts":       map[string]any{"open": 2, "totalOpenInr": 27700},
			},
			"oneTap": []any{
				map[string]any{
					"kind":   "invoice_reminder",
					"action": "invoice_send",
					"case":   "batch-1:inv-1",
					"waUrl":  "https://wa.me/919845011111?text=Hello",
				},
			},
		},
	}

	joined := joinOwnerViews(views, []string{"orders", "fees"})
	if joined["kind"] != "orders" {
		t.Fatalf("expected customer part kind 'orders', got %v", joined["kind"])
	}
	inv, ok := joined["invoices"].(map[string]any)
	if !ok || inv["deliveryMode"] != "manual" {
		t.Fatalf("expected joined invoices block with deliveryMode=manual, got %#v", joined["invoices"])
	}
	ot, ok := joined["oneTap"].([]any)
	if !ok || len(ot) != 1 {
		t.Fatalf("expected 1 joined oneTap item, got %#v", joined["oneTap"])
	}
}
