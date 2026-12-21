// From dedun/core/runtime/orders_internal_test.go, 5 Dec 2026; changes: module path renamed.

package runtime

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/order"
)

// live must hold exactly the orders whose status is not terminal, whatever
// order the venue's answers come in: openAll reads it on every event in
// place of every order ever sent, so a result must not depend on which of
// the two it read.
func TestLiveOrdersFollowEveryStatusChange(t *testing.T) {
	o := newOrders()
	place := func(id order.ClientID, size string) *working {
		w := &working{request: order.Request{ClientID: id, Instrument: "x", Side: order.Buy, Size: decimal.MustParse(size)}, status: order.Open}
		o.byClient[id] = w
		o.track(w)
		return w
	}
	check := func(step string) {
		t.Helper()
		want := 0
		for id, w := range o.byClient {
			_, in := o.live[id]
			if in == w.status.Terminal() {
				t.Errorf("%s: %s is %v, in live %v", step, id, w.status, in)
			}
			if !w.status.Terminal() {
				want++
			}
		}
		if len(o.live) != want {
			t.Errorf("%s: live holds %d orders, %d are working", step, len(o.live), want)
		}
	}
	a, b, c := place("a", "1"), place("b", "2"), place("c", "1")
	check("placed")

	o.ack(order.Ack{ClientID: "a", Status: order.Open})
	o.update(order.Update{ClientID: "b", Status: order.Canceled})
	check("acked and cancelled")

	o.fill(order.Fill{ClientID: "c", Size: decimal.MustParse("1")})
	check("filled")

	o.fill(order.Fill{ClientID: "b", Size: decimal.MustParse("0.5")}) // a late fill on a finished order
	o.ack(order.Ack{ClientID: "c", Status: order.Open})               // an answer that arrives after the fill
	check("late answers")

	o.markCross(a)
	o.update(order.Update{ClientID: "a", Status: order.Canceled})
	if _, ok := o.crossing["a"]; !ok || !a.crossAfterCancel {
		t.Errorf("a cancelled order marked to cross is not in crossing")
	}
	check("cancelled to cross")

	o.withdraw("c")
	if _, ok := o.live["c"]; ok {
		t.Errorf("a withdrawn order is still live")
	}
	if len(o.openAll("")) != 0 || b.status != order.Canceled || c.status != order.Open {
		t.Errorf("openAll after every order finished or was withdrawn: %d", len(o.openAll("")))
	}
}
