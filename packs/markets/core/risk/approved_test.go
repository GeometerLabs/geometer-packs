// From dedun/core/risk/approved_test.go, 5 Dec 2026; changes: module path renamed.

package risk_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

func TestApprovedCannotBeFabricatedFromOutside(t *testing.T) {
	// Every field is unexported, so no package but risk can set one. The only
	// value another package can build is the zero one, and it is invalid.
	rt := reflect.TypeFor[risk.Approved]()
	if rt.NumField() == 0 {
		t.Fatal("Approved has no fields to inspect")
	}
	for i := 0; i < rt.NumField(); i++ {
		if f := rt.Field(i); f.IsExported() {
			t.Errorf("field %s is exported: any package could set it", f.Name)
		}
	}

	var zero risk.Approved
	if zero.Valid() {
		t.Error("the zero Approved is valid")
	}
	g := gate(t, limits())
	if err := g.Verify(zero, order.Request{}, now); !errors.Is(err, risk.ErrNotApproved) {
		t.Errorf("Verify(zero) = %v, want ErrNotApproved", err)
	}
	req := buy("0.5", "70000")
	if err := g.Verify(risk.Approved{}, req, now); !errors.Is(err, risk.ErrNotApproved) {
		t.Errorf("Verify(Approved{}, req) = %v", err)
	}

	// It cannot be decoded from data either.
	real := wantApproved(t, g, req, state())
	data, err := json.Marshal(real)
	if err != nil {
		t.Fatal(err)
	}
	var decoded risk.Approved
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Valid() {
		t.Error("JSON produced a valid Approved")
	}
	if !strings.Contains(string(data), `"decision_id":"`+real.DecisionID()+`"`) || !strings.Contains(string(data), `"limits_version":"`+version+`"`) {
		t.Errorf("the audit encoding lacks the decision: %s", data)
	}
}

func TestApprovedCarriesTheDecision(t *testing.T) {
	g := gate(t, limits())
	req := buy("0.5", "70000")
	a := wantApproved(t, g, req, state())
	if !a.Valid() || !strings.HasPrefix(a.DecisionID(), "rd_") || a.LimitsVersion() != version || !a.CheckedAt().Equal(now) {
		t.Errorf("approval = %+v", a)
	}
	if want := now.Add(2 * time.Second); !a.ExpiresAt().Equal(want) {
		t.Errorf("expires %s, want %s", a.ExpiresAt(), want)
	}
	if got := a.Request(); got.ClientID != req.ClientID || !got.Size.Equal(req.Size) || !got.Price.Equal(req.Price) {
		t.Errorf("Request() = %+v", got)
	}
}

func TestDecisionIDsAreDeterministicAndDistinct(t *testing.T) {
	g := gate(t, limits())
	req := buy("0.5", "70000")
	a1 := wantApproved(t, g, req, state())
	a2 := wantApproved(t, g, req, state())
	if a1.DecisionID() != a2.DecisionID() {
		t.Error("the same decision has different IDs in two runs")
	}

	later := state()
	later.Now = now.Add(time.Millisecond)
	later.Health.LastMarketData = later.Now
	if a3 := wantApproved(t, g, req, later); a3.DecisionID() == a1.DecisionID() {
		t.Error("another check time has the same ID")
	}
	other := buy("0.501", "70000")
	if a4 := wantApproved(t, g, other, state()); a4.DecisionID() == a1.DecisionID() {
		t.Error("another request has the same ID")
	}
	g2, err := risk.NewGate("limits-test-2", "USD", limits())
	if err != nil {
		t.Fatal(err)
	}
	if a5 := wantApproved(t, g2, req, state()); a5.DecisionID() == a1.DecisionID() || a5.LimitsVersion() != "limits-test-2" {
		t.Error("another limits version has the same ID")
	}
}

func TestVerifyRejectsWhatTheGateDidNotApprove(t *testing.T) {
	g := gate(t, limits())
	req := buy("0.5", "70000")
	a := wantApproved(t, g, req, state())

	// The same request passes, also when rebuilt from equal values: decimals
	// compare by value, not by address.
	same := order.Request{
		ClientID: "c1", Instrument: perp().ID, Side: order.Buy, Type: order.Limit,
		Size: d("0.50"), Price: d("70000.0"), TimeInForce: order.GoodTillCancel,
	}
	if err := g.Verify(a, same, now); err != nil {
		t.Errorf("an equal request: %v", err)
	}
	// The boundary of the TTL: valid at the instant it expires, invalid after.
	if err := g.Verify(a, req, a.ExpiresAt()); err != nil {
		t.Errorf("at expiry: %v", err)
	}
	if err := g.Verify(a, req, a.ExpiresAt().Add(time.Nanosecond)); !errors.Is(err, risk.ErrApprovalExpired) {
		t.Errorf("after expiry: %v", err)
	}
	// An approval from the future is as suspect as an expired one.
	if err := g.Verify(a, req, now.Add(-time.Nanosecond)); !errors.Is(err, risk.ErrApprovalExpired) {
		t.Errorf("before the check: %v", err)
	}

	changes := map[string]func(*order.Request){
		"client ID":   func(r *order.Request) { r.ClientID = "c2" },
		"instrument":  func(r *order.Request) { r.Instrument = ethPerp().ID },
		"side":        func(r *order.Request) { r.Side = order.Sell },
		"type":        func(r *order.Request) { r.Type = order.Market },
		"size":        func(r *order.Request) { r.Size = d("0.501") },
		"price":       func(r *order.Request) { r.Price = d("70000.1") },
		"time":        func(r *order.Request) { r.TimeInForce = order.ImmediateOrCancel },
		"post-only":   func(r *order.Request) { r.PostOnly = true },
		"reduce-only": func(r *order.Request) { r.ReduceOnly = true },
	}
	for name, change := range changes {
		other := req
		change(&other)
		if err := g.Verify(a, other, now); !errors.Is(err, risk.ErrRequestMismatch) {
			t.Errorf("a different %s: %v, want ErrRequestMismatch", name, err)
		}
	}

	// Another gate version does not honour it.
	g2, err := risk.NewGate("limits-test-2", "USD", limits())
	if err != nil {
		t.Fatal(err)
	}
	if err := g2.Verify(a, req, now); !errors.Is(err, risk.ErrLimitsChanged) {
		t.Errorf("under other limits: %v", err)
	}
}

func TestApprovalTTLIsConfigurable(t *testing.T) {
	l := limits()
	l.ApprovalTTL = risk.Duration(10 * time.Second)
	g := gate(t, l)
	a := wantApproved(t, g, buy("0.5", "70000"), state())
	if want := now.Add(10 * time.Second); !a.ExpiresAt().Equal(want) {
		t.Errorf("expires %s, want %s", a.ExpiresAt(), want)
	}
}

func TestRefusalNeverComesWithAnApproval(t *testing.T) {
	g := gate(t, limits())
	s := state()
	s.Kill = risk.Halted
	a, r := g.Check(buy("0.5", "70000"), s)
	if r == nil || a.Valid() {
		t.Fatalf("approval %+v, refusal %+v", a, r)
	}
}

func TestChecksAreDeterministicAndDoNotChangeTheGate(t *testing.T) {
	g := gate(t, limits())
	req, s := everythingWrong()
	first := g.CheckAll(req, s)
	for i := 0; i < 3; i++ {
		if again := g.CheckAll(req, s); !reflect.DeepEqual(first, again) {
			t.Fatal("the same input gave a different answer")
		}
	}
	// The limits handed out are copies.
	l := g.Limits()
	*l.Order.MaxNotional = decimal.FromInt(1)
	if got := *g.Limits().Order.MaxNotional; !got.Equal(d("50000")) {
		t.Errorf("editing the copy changed the gate: %s", got)
	}
}

func TestNewGateValidates(t *testing.T) {
	bad := limits()
	bad.Order.PriceCollarBPS = decimal.Zero
	for name, fn := range map[string]func() error{
		"invalid limits":   func() error { _, err := risk.NewGate(version, "USD", bad); return err },
		"empty version":    func() error { _, err := risk.NewGate("", "USD", limits()); return err },
		"bad asset":        func() error { _, err := risk.NewGate(version, "usd", limits()); return err },
		"space in version": func() error { _, err := risk.NewGate("a b", "USD", limits()); return err },
	} {
		if err := fn(); !errors.Is(err, risk.ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
