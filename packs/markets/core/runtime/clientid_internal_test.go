// From dedun/core/runtime/clientid_internal_test.go, 5 Dec 2026; changes: module path renamed.

package runtime

import "testing"

// A client ID names one request for good. The replan of a pair used to
// number its legs by their place among the instruments waiting at that
// moment, always as attempt 0, so the perp's replan and, later, the spot
// leg's replan of the same decision were both "<decision>-100-0" and the
// simulator refused the second (F1's negative control 02 stopped on it).
// A send now moves to the first attempt of its leg that was never sent.
func TestASendNeverReusesAClientID(t *testing.T) {
	o := newOrders()
	o.decisionOf[clientID("dabc", 0, 0)] = "dabc"
	o.decisionOf[clientID("dabc", 0, 1)] = "dabc"
	for _, c := range []struct{ leg, attempt, want int }{
		{0, 0, 2}, // the leg's first two attempts were sent
		{0, 1, 2},
		{0, 3, 3}, // a later attempt that is free stays as asked
		{1, 0, 0}, // another leg of the decision is untouched
	} {
		if got := o.freshAttempt("dabc", c.leg, c.attempt); got != c.want {
			t.Errorf("leg %d attempt %d: got %d, want %d", c.leg, c.attempt, got, c.want)
		}
	}
	if got := o.freshAttempt("dother", 0, 0); got != 0 {
		t.Errorf("another decision: got %d", got)
	}
}
