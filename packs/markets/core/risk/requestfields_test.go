// From dedun/core/risk/requestfields_test.go, 5 Dec 2026; changes: module path renamed; added Product binding and canonical JSON tests.

package risk_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// TestTriggerExpiryAndSelfTradeAreApproved: the request fields added for
// protective orders bind the approval like every other field, and leave the
// decision ID of a request without them as it always was.
func TestTriggerExpiryAndSelfTradeAreApproved(t *testing.T) {
	g := gate(t, limits())
	// A reduce-only stop-loss on a long position is judged reducing: its
	// trigger is far from the mark, which the price collar (limit orders
	// only) does not judge.
	stop := order.Request{ClientID: "p1", Instrument: perp().ID, Side: order.Sell, Type: order.StopMarket,
		Size: d("0.5"), TriggerPrice: d("60000"), ReduceOnly: true, ExpireAt: now.Add(24 * time.Hour), SelfTrade: order.ExpireMaker, Product: order.ProductCarry}
	a := wantApproved(t, g, stop, long(state(), "0.5"))
	if !a.Reducing() {
		t.Error("a reduce-only stop within the position is reducing")
	}
	for name, change := range map[string]func(*order.Request){
		"trigger":    func(r *order.Request) { r.TriggerPrice = d("60001") },
		"expiry":     func(r *order.Request) { r.ExpireAt = r.ExpireAt.Add(time.Second) },
		"no expiry":  func(r *order.Request) { r.ExpireAt = time.Time{} },
		"self-trade": func(r *order.Request) { r.SelfTrade = order.ExpireTaker },
		"product":    func(r *order.Request) { r.Product = order.ProductIntraday },
		"no product": func(r *order.Request) { r.Product = "" },
	} {
		other := stop
		change(&other)
		if err := g.Verify(a, other, now); !errors.Is(err, risk.ErrRequestMismatch) {
			t.Errorf("a different %s: %v, want ErrRequestMismatch", name, err)
		}
	}
	// The same expiry in another zone is the same instant.
	same := stop
	same.ExpireAt = stop.ExpireAt.In(time.FixedZone("x", 3600))
	if err := g.Verify(a, same, now); err != nil {
		t.Errorf("the same expiry in another zone: %v", err)
	}

	// The ID of a request without the new fields hashes the fields it always
	// hashed, so replays and journals keep their IDs.
	req := buy("0.5", "70000")
	plain := wantApproved(t, g, req, state())
	fields := []string{version, now.UTC().Format(time.RFC3339Nano), "c1", string(perp().ID), "buy", "limit", "0.5", "70000", "gtc", "0", "0"}
	sum := sha256.Sum256([]byte(strings.Join(fields, "|")))
	if want := "rd_" + hex.EncodeToString(sum[:12]); plain.DecisionID() != want {
		t.Errorf("decision ID %s, want the unchanged %s", plain.DecisionID(), want)
	}
	withMode := req
	withMode.SelfTrade = order.ExpireMaker
	if wantApproved(t, g, withMode, state()).DecisionID() == plain.DecisionID() {
		t.Error("a self-trade mode must change the decision ID")
	}
	withProduct := req
	withProduct.Product = order.ProductIntraday
	approvedProd := wantApproved(t, g, withProduct, state())
	if approvedProd.DecisionID() == plain.DecisionID() {
		t.Error("a product must change the decision ID")
	}
	withDelivery := req
	withDelivery.Product = order.ProductDelivery
	if wantApproved(t, g, withDelivery, state()).DecisionID() == approvedProd.DecisionID() {
		t.Error("different products must produce different decision IDs")
	}
	raw, err := json.Marshal(approvedProd)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"product":"intraday"`) {
		t.Errorf("canonical Approved JSON missing product: %s", raw)
	}
	plainRaw, err := json.Marshal(plain)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(plainRaw), `"product"`) {
		t.Errorf("canonical Approved JSON unexpectedly carried empty product: %s", plainRaw)
	}
}
