// From dedun/core/sim/fill/slippage_test.go, 5 Dec 2026; changes: module path renamed.

package fill_test

import (
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

// tenth is a spec whose only relevant term is a 0.1 price tick.
var tenth = instrument.Spec{Terms: instrument.Terms{PriceTicks: instrument.TickRule{Size: d("0.1")}}}

func TestSlippagePrice(t *testing.T) {
	tests := []struct {
		name     string
		s        fill.Slippage
		side     order.Side
		ref      string
		size     string
		volume   string
		want     string
		fraction string
	}{
		// 5 bps on 65000: 65000 × 1.0005 = 65032.5, already on the tick.
		{"fixed buy", fill.Slippage{FixedBps: d("5")}, order.Buy, "65000", "1", "100", "65032.5", "0.0005"},
		{"fixed sell", fill.Slippage{FixedBps: d("5")}, order.Sell, "65000", "1", "100", "64967.5", "0.0005"},
		// Participation 25 ÷ 100 = 0.25, √ = 0.5; 4 + 100 × 0.5 = 54 bps;
		// 65000.1 × 1.0054 = 65351.10054, rounded up to the tick.
		{"square root buy", fill.Slippage{FixedBps: d("4"), ImpactBps: d("100")}, order.Buy, "65000.1", "25", "100", "65351.2", "0.0054"},
		// 65000 × (1 − 0.0054) = 64649, on the tick: rounding down changes nothing.
		{"square root sell", fill.Slippage{FixedBps: d("4"), ImpactBps: d("100")}, order.Sell, "65000", "25", "100", "64649", "0.0054"},
		// √0.3 = 0.5477225575051661, truncated to 12 places = 0.547722557505;
		// bps = 54.7722557505; 65000 × 1.00547722557505 = 65356.01966..., up.
		{"irrational root", fill.Slippage{ImpactBps: d("100")}, order.Buy, "65000", "30", "100", "65356.1", "0.00547722557505"},
		// An order larger than the reference volume is capped at full participation.
		{"capped participation", fill.Slippage{ImpactBps: d("100")}, order.Buy, "65000", "500", "100", "65650", "0.01"},
		// No known volume is the worst case: full participation.
		{"unknown volume", fill.Slippage{ImpactBps: d("100")}, order.Buy, "65000", "1", "0", "65650", "0.01"},
		// Impact off: volume is irrelevant.
		{"no impact term", fill.Slippage{FixedBps: d("10")}, order.Buy, "65000", "1", "0", "65065", "0.001"},
	}
	for _, tt := range tests {
		got, err := tt.s.Price(tenth, tt.side, d(tt.ref), d(tt.size), d(tt.volume))
		if err != nil || got.String() != tt.want {
			t.Errorf("%s: price = %s, %v; want %s", tt.name, got, err, tt.want)
		}
		frac, err := tt.s.Fraction(d(tt.size), d(tt.volume))
		if err != nil || frac.String() != tt.fraction {
			t.Errorf("%s: fraction = %s, %v; want %s", tt.name, frac, err, tt.fraction)
		}
	}
}

func TestSlippageNeverHelpsTheOrder(t *testing.T) {
	s := fill.Slippage{FixedBps: d("1"), ImpactBps: d("30")}
	for _, ref := range []string{"65000.1", "65000.3", "64999.9", "100.1"} {
		for _, size := range []string{"0.1", "1", "7", "40"} {
			buy, err := s.Price(tenth, order.Buy, d(ref), d(size), d("40"))
			if err != nil || buy.LessThan(d(ref)) || !buy.IsMultipleOf(d("0.1")) {
				t.Errorf("buy %s: %s, %v", ref, buy, err)
			}
			sell, err := s.Price(tenth, order.Sell, d(ref), d(size), d("40"))
			if err != nil || sell.GreaterThan(d(ref)) || !sell.IsMultipleOf(d("0.1")) {
				t.Errorf("sell %s: %s, %v", ref, sell, err)
			}
		}
	}
}

func TestModelConstructorsValidate(t *testing.T) {
	bad := fill.Slippage{FixedBps: d("-1")}
	if _, err := fill.NewNextBar(fill.NextBarConfig{Slippage: bad}); !errors.Is(err, fill.ErrInvalidModel) {
		t.Errorf("next bar: %v", err)
	}
	if _, err := fill.NewAtTouch(fill.AtTouchConfig{Slippage: bad}); !errors.Is(err, fill.ErrInvalidModel) {
		t.Errorf("at touch: %v", err)
	}
	if _, err := fill.NewBookWalk(fill.BookWalkConfig{Slippage: bad}); !errors.Is(err, fill.ErrInvalidModel) {
		t.Errorf("book walk: %v", err)
	}
	for name, m := range map[string]func() (fill.Model, error){
		"next_bar":  func() (fill.Model, error) { return fill.NewNextBar(fill.NextBarConfig{}) },
		"at_touch":  func() (fill.Model, error) { return fill.NewAtTouch(fill.AtTouchConfig{}) },
		"book_walk": func() (fill.Model, error) { return fill.NewBookWalk(fill.BookWalkConfig{}) },
	} {
		model, err := m()
		if err != nil || model.Name() != name {
			t.Errorf("%s: %v", name, err)
		}
	}
}
