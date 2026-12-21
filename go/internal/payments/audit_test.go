package payments

import (
	"encoding/json"
	"testing"
)

func TestUntoldRefundNegativeDecimalUnmarshal(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
	}{
		{`{"paymentId":"p1","refundId":"r1","amountInr":-1.50,"sinceMs":1,"tries":0,"lastAtMs":0}`, -150},
		{`{"paymentId":"p1","refundId":"r1","amountInr":-0.50,"sinceMs":1,"tries":0,"lastAtMs":0}`, -50},
		{`{"paymentId":"p1","refundId":"r1","amountInr":-12.5,"sinceMs":1,"tries":0,"lastAtMs":0}`, -1250},
		{`{"paymentId":"p1","refundId":"r1","amountInr":12.5,"sinceMs":1,"tries":0,"lastAtMs":0}`, 1250},
		{`{"paymentId":"p1","refundId":"r1","amountInr":0,"sinceMs":1,"tries":0,"lastAtMs":0}`, 0},
		{`{"paymentId":"p1","refundId":"r1","amountInr":-100,"sinceMs":1,"tries":0,"lastAtMs":0}`, -10000},
	}
	for _, tc := range cases {
		var u UntoldRefund
		if err := json.Unmarshal([]byte(tc.raw), &u); err != nil {
			t.Fatalf("unmarshal %s: %v", tc.raw, err)
		}
		if u.AmountPaise != tc.want {
			t.Errorf("unmarshal %s: AmountPaise=%d, want %d", tc.raw, u.AmountPaise, tc.want)
		}
	}
}
