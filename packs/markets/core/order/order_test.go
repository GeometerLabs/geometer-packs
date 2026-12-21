// From dedun/core/order/order_test.go, 5 Dec 2026; changes: module path renamed; added Product validation tests.

package order

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func perp() instrument.Spec {
	minNotional := d("50")
	s := instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{
		Venue: "binance", Segment: "usdm", Kind: instrument.Perpetual, ContractType: instrument.Linear,
		Base: "BTC", Quote: "USDT", Settle: "USDT", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001"), MinQuantity: d("0.001"), MinNotional: &minNotional,
	}}
	s.ID = s.CanonicalID()
	return s
}

func TestRequestValidate(t *testing.T) {
	spec := perp()
	base := Request{ClientID: "d-42_leg-1", Instrument: spec.ID, Side: Buy, Type: Limit, Size: d("0.002"), Price: d("65000.1"), TimeInForce: GoodTillCancel, PostOnly: true}
	if err := base.Validate(spec); err != nil {
		t.Fatalf("Validate() = %v", err)
	}
	market := Request{ClientID: "m1", Instrument: spec.ID, Side: Sell, Type: Market, Size: d("0.002"), ReduceOnly: true}
	if err := market.Validate(spec); err != nil {
		t.Fatalf("market Validate() = %v", err)
	}
	tests := map[string]func(*Request){
		"empty client ID":     func(r *Request) { r.ClientID = "" },
		"long client ID":      func(r *Request) { r.ClientID = "0123456789012345678901234567890123456" },
		"client ID with dot":  func(r *Request) { r.ClientID = "a.b" },
		"other instrument":    func(r *Request) { r.Instrument = "binance:spot:BTC-USDT" },
		"unknown side":        func(r *Request) { r.Side = "hold" },
		"unknown type":        func(r *Request) { r.Type = "stop" },
		"no time in force":    func(r *Request) { r.TimeInForce = "" },
		"post-only IOC":       func(r *Request) { r.TimeInForce = ImmediateOrCancel },
		"off tick":            func(r *Request) { r.Price = d("65000.15") },
		"below min notional":  func(r *Request) { r.Price = d("10000"); r.Size = d("0.001") },
		"market with price":   func(r *Request) { r.Type = Market; r.PostOnly = false; r.TimeInForce = "" },
		"market post-only":    func(r *Request) { r.Type = Market; r.Price = decimal.Zero; r.TimeInForce = "" },
		"market resting":      func(r *Request) { r.Type = Market; r.Price = decimal.Zero; r.PostOnly = false },
		"market off lot step": func(r *Request) { *r = market; r.Size = d("0.0015") },
	}
	for name, mutate := range tests {
		r := base
		mutate(&r)
		if err := r.Validate(spec); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidRequest", name, err)
		}
	}
	r := base
	r.Price = d("65000.15")
	if err := r.Validate(spec); !errors.Is(err, instrument.ErrOffTick) {
		t.Errorf("the instrument's reason is kept: %v", err)
	}
}

func TestStatusAndSide(t *testing.T) {
	for _, s := range []Status{Filled, Canceled, Rejected, Expired} {
		if !s.Terminal() {
			t.Errorf("%s should be terminal", s)
		}
	}
	for _, s := range []Status{Open, PartiallyFilled} {
		if s.Terminal() {
			t.Errorf("%s should not be terminal", s)
		}
	}
	if Buy.Sign() != 1 || Sell.Sign() != -1 {
		t.Error("Side.Sign")
	}
}

func TestReduceOnlyIgnoresMinimumNotional(t *testing.T) {
	spec := perp()
	dust := Request{ClientID: "flat-1", Instrument: spec.ID, Side: Sell, Type: Limit, Size: d("0.001"), Price: d("10000"), TimeInForce: ImmediateOrCancel, ReduceOnly: true}
	if err := dust.Validate(spec); err != nil {
		t.Errorf("a reduce-only order below the minimum notional must pass so a residual can be closed: %v", err)
	}
	dust.ReduceOnly = false
	if err := dust.Validate(spec); !errors.Is(err, instrument.ErrBelowMinimumNotional) {
		t.Errorf("an opening order below the minimum notional must still be refused: %v", err)
	}
	dust.ReduceOnly, dust.Price = true, d("10000.05")
	if err := dust.Validate(spec); !errors.Is(err, instrument.ErrOffTick) {
		t.Errorf("reduce-only orders still respect the tick: %v", err)
	}
}

// TestTriggerOrders: a stop or take-profit has a trigger price on the tick
// grid and nothing a resting limit order has; it fires by Triggers' rule at
// its trigger exactly, and no other request ever triggers.
func TestTriggerOrders(t *testing.T) {
	spec := perp()
	stop := Request{ClientID: "p1", Instrument: spec.ID, Side: Sell, Type: StopMarket, Size: d("0.002"), TriggerPrice: d("60000.0"), ReduceOnly: true}
	if err := stop.Validate(spec); err != nil {
		t.Fatalf("stop Validate() = %v", err)
	}
	gtc := stop
	gtc.TimeInForce = GoodTillCancel
	if err := gtc.Validate(spec); err != nil {
		t.Fatalf("a good-till-cancel stop: %v", err)
	}
	bad := map[string]func(*Request){
		"no trigger":        func(r *Request) { r.TriggerPrice = decimal.Zero },
		"trigger off tick":  func(r *Request) { r.TriggerPrice = d("60000.05") },
		"limit price":       func(r *Request) { r.Price = d("60000") },
		"post-only":         func(r *Request) { r.PostOnly = true },
		"immediate":         func(r *Request) { r.TimeInForce = ImmediateOrCancel },
		"off lot step":      func(r *Request) { r.Size = d("0.0025") },
		"opening, tiny":     func(r *Request) { r.ReduceOnly = false; r.Size = d("0.0001") },
		"trigger on limit":  func(r *Request) { r.Type = Limit; r.Price = d("60000"); r.TimeInForce = GoodTillCancel },
		"trigger on market": func(r *Request) { r.Type = Market; r.TimeInForce = "" },
		"unknown STP mode":  func(r *Request) { r.SelfTrade = "cancel_newest" },
	}
	for name, mutate := range bad {
		r := stop
		mutate(&r)
		if err := r.Validate(spec); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidRequest", name, err)
		}
	}
	// A reduce-only trigger waives the minimum notional, as a reduce-only
	// limit order does; an opening one is judged at its trigger price.
	small := stop
	small.Size, small.TriggerPrice = d("0.001"), d("10000.0")
	if err := small.Validate(spec); err != nil {
		t.Errorf("a reduce-only stop below the minimum notional: %v", err)
	}
	small.ReduceOnly = false
	if err := small.Validate(spec); !errors.Is(err, instrument.ErrBelowMinimumNotional) {
		t.Errorf("an opening stop below the minimum notional: %v", err)
	}

	cases := []struct {
		typ   Type
		side  Side
		price string
		fires bool
	}{
		{StopMarket, Sell, "60000.1", false},
		{StopMarket, Sell, "60000", true}, // at the trigger exactly
		{StopMarket, Sell, "59000", true},
		{StopMarket, Buy, "59999.9", false},
		{StopMarket, Buy, "60000", true},
		{StopMarket, Buy, "61000", true},
		{TakeProfitMarket, Sell, "59999.9", false},
		{TakeProfitMarket, Sell, "60000", true},
		{TakeProfitMarket, Sell, "61000", true},
		{TakeProfitMarket, Buy, "60000.1", false},
		{TakeProfitMarket, Buy, "60000", true},
		{TakeProfitMarket, Buy, "59000", true},
	}
	for _, c := range cases {
		r := Request{Type: c.typ, Side: c.side, TriggerPrice: d("60000")}
		if got := r.Triggers(d(c.price)); got != c.fires {
			t.Errorf("%s %s with trigger 60000 at %s: Triggers = %v, want %v", c.side, c.typ, c.price, got, c.fires)
		}
	}
	for _, r := range []Request{
		{Type: Limit, Side: Sell, Price: d("60000"), TriggerPrice: d("60000")},
		{Type: Market, Side: Sell},
		{Type: StopMarket, Side: Sell, TriggerPrice: d("60000")},
	} {
		if r.Triggers(decimal.Zero) || (!r.Type.Trigger() && r.Triggers(d("1"))) {
			t.Errorf("%s fired on an unknown price or without being a trigger order", r.Type)
		}
	}
}

// TestExpiry: only a resting order can carry a good-till-date.
func TestExpiry(t *testing.T) {
	spec := perp()
	at := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	ok := []Request{
		{ClientID: "e1", Instrument: spec.ID, Side: Buy, Type: Limit, Size: d("0.002"), Price: d("65000"), TimeInForce: GoodTillCancel, ExpireAt: at},
		{ClientID: "e2", Instrument: spec.ID, Side: Buy, Type: Limit, Size: d("0.002"), Price: d("65000"), TimeInForce: GoodTillCancel, PostOnly: true, ExpireAt: at},
		{ClientID: "e3", Instrument: spec.ID, Side: Sell, Type: StopMarket, Size: d("0.002"), TriggerPrice: d("60000"), ReduceOnly: true, ExpireAt: at},
	}
	for _, r := range ok {
		if err := r.Validate(spec); err != nil {
			t.Errorf("%s: %v", r.ClientID, err)
		}
	}
	bad := []Request{
		{ClientID: "x1", Instrument: spec.ID, Side: Buy, Type: Limit, Size: d("0.002"), Price: d("65000"), TimeInForce: ImmediateOrCancel, ExpireAt: at},
		{ClientID: "x2", Instrument: spec.ID, Side: Buy, Type: Market, Size: d("0.002"), ExpireAt: at},
	}
	for _, r := range bad {
		if err := r.Validate(spec); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidRequest", r.ClientID, err)
		}
	}
}

// TestSelfTradeAndForcedKinds: the reason code that marks a venue's
// self-trade expiry, the modes, and which fill kinds the venue forced.
func TestSelfTradeAndForcedKinds(t *testing.T) {
	for reason, want := range map[string]bool{
		"self_trade_prevented: EXPIRED_IN_MATCH": true,
		"self_trade_prevented":                   true,
		"expired: IOC order could not be filled": false,
		"":                                       false,
		"self_trade_preventedX":                  false,
	} {
		if got := (Update{Reason: reason}).SelfTradePrevented(); got != want {
			t.Errorf("%q: SelfTradePrevented = %v, want %v", reason, got, want)
		}
	}
	for _, m := range []SelfTradeMode{"", ExpireMaker, ExpireTaker, ExpireBoth} {
		if !m.Valid() {
			t.Errorf("%q should be valid", m)
		}
	}
	if SelfTradeMode("none").Valid() {
		t.Error("an undefined mode is not valid")
	}
	for kind, want := range map[FillKind]bool{TradeFill: false, LiquidationFill: true, ADLFill: true, SettlementFill: false, ExerciseFill: false} {
		if kind.VenueForced() != want {
			t.Errorf("%q: VenueForced = %v", kind, !want)
		}
	}
}

func TestProductValidation(t *testing.T) {
	spec := perp()
	for _, p := range []Product{"", ProductIntraday, ProductDelivery, ProductCarry} {
		if !p.Valid() {
			t.Errorf("%q should be valid", p)
		}
		r := Request{ClientID: "p1", Instrument: spec.ID, Side: Buy, Type: Market, Size: d("0.002"), Product: p}
		if err := r.Validate(spec); err != nil {
			t.Errorf("product %q: Validate() = %v", p, err)
		}
	}
	if Product("mis").Valid() {
		t.Error("raw broker code must not be a valid canonical product")
	}
	bad := Request{ClientID: "p1", Instrument: spec.ID, Side: Buy, Type: Market, Size: d("0.002"), Product: "mis"}
	if err := bad.Validate(spec); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("unknown product: Validate() = %v, want ErrInvalidRequest", err)
	}
}
