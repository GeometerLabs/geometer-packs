// Overflow-checked integer arithmetic, basis-point scaling, and canonical
// duplicate-SKU cart merging shared by core/cart, core/promo, and core/guard.
//
// Architectural boundary: pure Go stdlib only. Zero floats.
package cart

import (
	"fmt"
	"math"
	"math/bits"
	"sort"
)

// BpsDenominator is the basis-point scale (10,000 bps = 100.00%).
const BpsDenominator = 10000

// SafeAddInt64 computes a + b, returning (0, false) on signed int64 overflow.
func SafeAddInt64(a, b int64) (int64, bool) {
	if b > 0 && a > math.MaxInt64-b {
		return 0, false
	}
	if b < 0 && a < math.MinInt64-b {
		return 0, false
	}
	return a + b, true
}

// SafeSubInt64 computes a - b, returning (0, false) on signed int64 overflow.
func SafeSubInt64(a, b int64) (int64, bool) {
	if b < 0 && a > math.MaxInt64+b {
		return 0, false
	}
	if b > 0 && a < math.MinInt64+b {
		return 0, false
	}
	return a - b, true
}

// SafeMulInt64 computes a * b using 128-bit multiplication, returning (0, false) on overflow.
func SafeMulInt64(a, b int64) (int64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	neg := (a < 0) != (b < 0)
	var ua, ub uint64
	if a < 0 {
		ua = uint64(-(a + 1)) + 1
	} else {
		ua = uint64(a)
	}
	if b < 0 {
		ub = uint64(-(b + 1)) + 1
	} else {
		ub = uint64(b)
	}
	hi, lo := bits.Mul64(ua, ub)
	if hi != 0 {
		return 0, false
	}
	if neg {
		if lo > uint64(math.MaxInt64)+1 {
			return 0, false
		}
		if lo == uint64(math.MaxInt64)+1 {
			return math.MinInt64, true
		}
		return -int64(lo), true
	}
	if lo > uint64(math.MaxInt64) {
		return 0, false
	}
	return int64(lo), true
}

func mulDivBps(amount, bps int64, roundAdd uint64) (int64, bool) {
	if amount < 0 || bps < 0 {
		return 0, false
	}
	if amount == 0 || bps == 0 {
		return 0, true
	}
	hi, lo := bits.Mul64(uint64(amount), uint64(bps))
	var carry uint64
	lo, carry = bits.Add64(lo, roundAdd, 0)
	hi, carry = bits.Add64(hi, 0, carry)
	if carry != 0 || hi >= BpsDenominator {
		return 0, false
	}
	q, _ := bits.Div64(hi, lo, BpsDenominator)
	if q > uint64(math.MaxInt64) {
		return 0, false
	}
	return int64(q), true
}

// MulDivBpsCeil computes ceil(amount * bps / 10000) without intermediate int64 overflow.
func MulDivBpsCeil(amount, bps int64) (int64, bool) {
	return mulDivBps(amount, bps, BpsDenominator-1)
}

// MulDivBpsHalfUp computes floor((amount * bps + 5000) / 10000) without intermediate int64 overflow.
func MulDivBpsHalfUp(amount, bps int64) (int64, bool) {
	return mulDivBps(amount, bps, BpsDenominator/2)
}

// MulDivBpsFloor computes floor(amount * bps / 10000) without intermediate int64 overflow.
func MulDivBpsFloor(amount, bps int64) (int64, bool) {
	return mulDivBps(amount, bps, 0)
}

// CanonicalizeItems merges duplicate SKUs with overflow-checked quantity
// addition, rejects empty carts, empty SKUs, or non-positive quantities, and
// returns the merged slice sorted deterministically by SKU.
func CanonicalizeItems(items []LineRequest) ([]LineRequest, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("cart: empty cart")
	}
	merged := make(map[string]int64, len(items))
	for _, it := range items {
		if it.SKU == "" || it.Quantity <= 0 {
			return nil, fmt.Errorf("cart: invalid line item sku=%q qty=%d", it.SKU, it.Quantity)
		}
		sum, ok := SafeAddInt64(merged[it.SKU], it.Quantity)
		if !ok {
			return nil, fmt.Errorf("cart: quantity overflow merging sku %q", it.SKU)
		}
		merged[it.SKU] = sum
	}
	skus := make([]string, 0, len(merged))
	for sku := range merged {
		skus = append(skus, sku)
	}
	sort.Strings(skus)
	out := make([]LineRequest, len(skus))
	for i, sku := range skus {
		out[i] = LineRequest{SKU: sku, Quantity: merged[sku]}
	}
	return out, nil
}
