// From dedun/core/sim/internal/num/num_test.go, 5 Dec 2026; changes: module path renamed.

package num

import (
	"math/big"
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func TestSqrt(t *testing.T) {
	tests := []struct {
		in     string
		places int32
		want   string
	}{
		{"0", 12, "0"},
		{"1", 12, "1"},
		{"4", 12, "2"},
		// 0.25 is a perfect square.
		{"0.25", 12, "0.5"},
		// sqrt(2) = 1.41421356237309504880..., truncated to 12 places.
		{"2", 12, "1.414213562373"},
		// sqrt(0.0001) = 0.01 exactly.
		{"0.0001", 12, "0.01"},
		// sqrt(0.5) = 0.70710678118654752440..., truncated to 6 places.
		{"0.5", 6, "0.707106"},
	}
	for _, tt := range tests {
		got, err := Sqrt(d(tt.in), tt.places)
		if err != nil || got.String() != tt.want {
			t.Errorf("Sqrt(%s, %d) = %s, %v; want %s", tt.in, tt.places, got, err, tt.want)
		}
	}
	if _, err := Sqrt(d("-1"), 6); err == nil {
		t.Error("negative input must fail")
	}
}

func TestToDecimalRounds(t *testing.T) {
	third := big.NewRat(1, 3)
	got, err := ToDecimal(third, 8, decimal.ToNearestEven)
	if err != nil || got.String() != "0.33333333" {
		t.Errorf("1/3 = %s, %v", got, err)
	}
	two := big.NewRat(-2, 3)
	got, err = ToDecimal(two, 4, decimal.ToZero)
	if err != nil || got.String() != "-0.6666" {
		t.Errorf("-2/3 toward zero = %s, %v", got, err)
	}
}

func TestCapOnlyRoundsHugeDenominators(t *testing.T) {
	small := big.NewRat(1, 3)
	if Cap(small) != small {
		t.Error("a small rational must be returned unchanged")
	}
	huge := new(big.Rat).SetFrac(big.NewInt(1), new(big.Int).Lsh(big.NewInt(1), 400))
	capped := Cap(huge)
	if capped.Denom().BitLen() > capBits {
		t.Errorf("capped denominator still has %d bits", capped.Denom().BitLen())
	}
}

func TestToDecimalAgreesWithDecimalQuo(t *testing.T) {
	modes := []decimal.RoundingMode{decimal.ToNearestEven, decimal.ToNearestAway, decimal.ToZero, decimal.AwayFromZero, decimal.ToNegativeInf, decimal.ToPositiveInf}
	numerators := []int64{0, 1, -1, 5, -5, 25, -25, 12345, -12345, 7, 1000003, -999999}
	denominators := []int64{1, 2, 3, 4, 8, 16, 7, 1000, 64, 12}
	for _, n := range numerators {
		for _, den := range denominators {
			for _, mode := range modes {
				for _, places := range []int32{0, 1, 2, 5} {
					r := big.NewRat(n, den)
					got, err := ToDecimal(r, places, mode)
					want, wantErr := decimal.FromInt(n).Quo(decimal.FromInt(den), places, mode)
					if err != nil || wantErr != nil || !got.Equal(want) {
						t.Fatalf("%d/%d to %d places (%s): got %s, %v; want %s", n, den, places, mode, got, err, want)
					}
				}
			}
		}
	}
}

func TestToDecimalHandlesHugeRationals(t *testing.T) {
	// 10^200 + 1 over 10^200: far past what decimal.Parse accepts as a
	// numerator, but fine as a rational.
	huge := new(big.Int).Exp(big.NewInt(10), big.NewInt(200), nil)
	r := new(big.Rat).SetFrac(new(big.Int).Add(huge, big.NewInt(1)), huge)
	got, err := ToDecimal(r, 8, decimal.ToNearestEven)
	if err != nil || got.String() != "1" {
		t.Errorf("got %s, %v", got, err)
	}
}
