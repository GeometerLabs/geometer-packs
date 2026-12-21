// From dedun/core/risk/drawdown.go, 5 Dec 2026; changes: module path renamed.

package risk

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Tiered drawdown control (T9): a strategy trades a smaller allocation past
// its first tier and stops at MaxDrawdown; the account's gross exposure
// shrinks with its drawdown cushion instead of falling off a cliff; and an
// instrument is locked after repeated losing exits in it.

// AllocationScale is the factor the strategy's allocation is multiplied by
// under strategy.drawdown_scale: Factor once equity is more than At below
// the high-water mark, 1 otherwise or when the tier is off. The gate applies
// it to the allocation-based caps; the runtime applies it to the allocation
// the strategy sizes from, so both agree. The boundary is exclusive like
// every limit: a fall of exactly At keeps the full allocation.
func AllocationScale(l Limits, st StrategyState) decimal.Decimal {
	one := decimal.FromInt(1)
	ds := l.Strategy.DrawdownScale
	if ds == nil || !st.HighWater.IsPositive() {
		return one
	}
	fall := st.HighWater.Sub(st.Equity)
	if fall.GreaterThan(ds.At.Mul(st.HighWater)) {
		return ds.Factor
	}
	return one
}

// CushionScale is the fraction of the ordinary gross leverage cap the
// account's drawdown cushion leaves (Grossman and Zhou, "Optimal investment
// strategies for controlling drawdowns", Mathematical Finance 3(3), 1993):
// with a floor of (1 − D) × the high-water mark M, risky exposure is kept
// proportional to the cushion W − (1 − D)M, scaled to the full cap at the
// high-water mark. As a fraction of the cap at equity W:
//
//	(W − (1 − D)M) ÷ (D × W), clamped to [0, 1].
//
// It is 1 at the high-water mark, falls linearly with the cushion and is 0
// at a fall of D. It is 1 when the cushion is off or the high-water mark is
// unknown, and 0 when equity is not positive. Rounded down to 12 places, so
// a scaled allocation never exceeds what the exact cap allows; the gate
// itself compares exactly (checkAccountCushion).
func CushionScale(l Limits, a AccountState) decimal.Decimal {
	one := decimal.FromInt(1)
	dd := l.Account.DrawdownCushion
	if dd == nil || !a.HighWater.IsPositive() {
		return one
	}
	if !a.Equity.IsPositive() {
		return decimal.Zero
	}
	hw := decimal.Max(a.HighWater, a.Equity)
	cushion := a.Equity.Sub(one.Sub(*dd).Mul(hw))
	if !cushion.IsPositive() {
		return decimal.Zero
	}
	f, err := cushion.Quo(dd.Mul(a.Equity), 12, decimal.ToZero)
	if err != nil {
		return decimal.Zero
	}
	return decimal.Min(one, f)
}

// checkAccountCushion caps the account's gross exposure after the order at
// MaxGrossLeverage × (W − (1 − D)M) ÷ D, compared exactly by
// cross-multiplying: after × D <= leverage × cushion. An order that does not
// grow gross exposure passes, so the desk can always get smaller.
func checkAccountCushion(c *evalCtx) *Refusal {
	dd, mult := c.l.Account.DrawdownCushion, c.l.Account.MaxGrossLeverage
	if dd == nil || mult == nil {
		return nil // the gross leverage check already refused an unset cap
	}
	a := c.s.Account
	if !a.HighWater.IsPositive() {
		return refuseDetail(CodeAccountDrawdownCushion, LayerAccount, "account.drawdown_cushion", "no high-water mark",
			"the account's high-water mark is unknown, so its drawdown cushion cannot be measured")
	}
	hw := decimal.Max(a.HighWater, a.Equity)
	cushion := a.Equity.Sub(decimal.FromInt(1).Sub(*dd).Mul(hw))
	before := a.GrossExposure
	after := before.Add(abs(c.aafter).Sub(abs(c.apos)).Mul(c.unit))
	if !after.GreaterThan(before) || !after.Mul(*dd).GreaterThan(mult.Mul(cushion)) {
		return nil
	}
	limit := decimal.Zero
	if cushion.IsPositive() {
		limit, _ = mult.Mul(cushion).Quo(*dd, 6, decimal.ToZero)
	}
	return refuse(CodeAccountDrawdownCushion, LayerAccount, "account.drawdown_cushion", OpAtMost, limit, after, UnitReporting,
		"account gross exposure would be %s %s; at %s below the high-water mark %s the drawdown cushion allows %s (%sx the cushion %s ÷ %s)",
		after, c.s.Reporting, hw.Sub(a.Equity), hw, limit, *mult, decimal.Max(cushion, decimal.Zero), *dd)
}

// scaledNote says, in a message, that the allocation-based caps use the
// drawdown tier's smaller allocation.
func (c *evalCtx) scaledNote() string {
	if c.alloc.Equal(c.s.Strategy.Allocation) {
		return ""
	}
	return fmt.Sprintf(", scaled to %s by the drawdown tier", c.alloc)
}

// instrumentStopOuts is the instrument lock's condition: Losses losing
// closing trades in a row in the order's instrument. It returns the reason
// when the lock applies, empty otherwise. It has no refusal code: the lock
// is a hold on the instrument's scope (Switch.EvaluateInstrument), which
// the gate refuses through the kill switch's mode.
func instrumentStopOuts(l Limits, st StrategyState) string {
	il := l.Strategy.InstrumentLock
	if il == nil || st.InstrumentLosses < il.Losses {
		return ""
	}
	return fmt.Sprintf("strategy %q closed %d trades in a row at a loss in this instrument (the lock is at %d); new risk in it waits for a human re-arm",
		st.Name, st.InstrumentLosses, il.Losses)
}
