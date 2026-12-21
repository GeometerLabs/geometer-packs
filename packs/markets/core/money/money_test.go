// From dedun/core/money/money_test.go, 5 Dec 2026; changes: module path renamed.

package money

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
)

func TestAssetValidate(t *testing.T) {
	for _, valid := range []Asset{"BTC", "USDT", "USD", "1000PEPE", "USDC.E", "BTC-PERP", "A"} {
		if err := valid.Validate(); err != nil {
			t.Errorf("Validate(%q) = %v", valid, err)
		}
	}
	for _, invalid := range []Asset{"", "btc", "BT C", "-BTC", "BTC-", "BTC..X", "₿", "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456"} {
		if err := invalid.Validate(); !errors.Is(err, ErrInvalidAsset) {
			t.Errorf("Validate(%q) = %v, want ErrInvalidAsset", invalid, err)
		}
	}
}

func TestArithmeticRequiresOneAsset(t *testing.T) {
	btc := New("BTC", decimal.MustParse("0.5"))
	more := New("BTC", decimal.MustParse("0.25"))
	usdt := New("USDT", decimal.MustParse("100"))

	if sum, err := btc.Add(more); err != nil || sum.String() != "0.75 BTC" {
		t.Errorf("Add = %s, %v", sum, err)
	}
	if diff, err := more.Sub(btc); err != nil || diff.String() != "-0.25 BTC" {
		t.Errorf("Sub = %s, %v", diff, err)
	}
	if c, err := btc.Cmp(more); err != nil || c != 1 {
		t.Errorf("Cmp = %d, %v", c, err)
	}
	if _, err := btc.Add(usdt); !errors.Is(err, ErrAssetMismatch) {
		t.Errorf("Add across assets error = %v", err)
	}
	if _, err := btc.Sub(usdt); !errors.Is(err, ErrAssetMismatch) {
		t.Errorf("Sub across assets error = %v", err)
	}
	if _, err := btc.Cmp(usdt); !errors.Is(err, ErrAssetMismatch) {
		t.Errorf("Cmp across assets error = %v", err)
	}
	if _, err := Sum("BTC", btc, more, usdt); !errors.Is(err, ErrAssetMismatch) {
		t.Errorf("Sum across assets error = %v", err)
	}
	if total, err := Sum("BTC", btc, more); err != nil || total.String() != "0.75 BTC" {
		t.Errorf("Sum = %s, %v", total, err)
	}
	if empty, err := Sum("ETH"); err != nil || !empty.Equal(Zero("ETH")) {
		t.Errorf("Sum of nothing = %s, %v", empty, err)
	}
	if New("BTC", decimal.MustParse("1")).Equal(New("ETH", decimal.MustParse("1"))) {
		t.Error("amounts in different assets must not be equal")
	}
}

func TestScalingAndRounding(t *testing.T) {
	notional := New("USDT", decimal.MustParse("65000.1"))
	fee := notional.Mul(decimal.MustParse("0.0005"))
	if fee.String() != "32.50005 USDT" {
		t.Errorf("fee = %s", fee)
	}
	if rounded := fee.Round(decimal.Rounding{Places: 4, Mode: decimal.ToNearestEven}); rounded.String() != "32.5 USDT" {
		t.Errorf("rounded fee = %s", rounded)
	}
	if got := fee.Neg().Abs(); !got.Equal(fee) || fee.Neg().Sign() != -1 || Zero("USDT").Sign() != 0 || !Zero("USDT").IsZero() {
		t.Error("sign helpers")
	}
}

func TestJSON(t *testing.T) {
	data, err := json.Marshal(New("BTC", decimal.MustParse("0.00181818")))
	if err != nil || string(data) != `{"asset":"BTC","value":"0.00181818"}` {
		t.Fatalf("Marshal = %s, %v", data, err)
	}
	var amount Amount
	if err := json.Unmarshal([]byte(`{"asset":"USDT","value":"12.50"}`), &amount); err != nil || amount.String() != "12.5 USDT" {
		t.Errorf("Unmarshal = %s, %v", amount, err)
	}
}
