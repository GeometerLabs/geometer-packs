// From dedun/core/risk/depth.go, 5 Dec 2026; changes: module path renamed.

package risk

import (
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/order"
)

// The depth caps (T4): size by the displayed book near the touch, and a floor
// on the book against the day's volume. Off when instrument.depth is unset.

// checkBookDepth caps an opening order at a share of the book within the
// near band on the side it takes, and the position it leaves at a share of
// the book within the far band on the side it would exit into. No book, a
// book measured at other bands or an old one refuses new risk: the gate
// never sizes against depth it cannot see. Exactly the share passes.
func checkBookDepth(c *evalCtx) *Refusal {
	dl := c.l.Instrument.Depth
	if dl == nil {
		return nil
	}
	if r := bookUsable(dl, c.s, CodeBookDepth); r != nil {
		return r
	}
	d := c.s.Depth
	take := d.AskNear
	if c.req.Side == order.Sell {
		take = d.BidNear
	}
	if limit := dl.MaxOrderShare.Mul(take); c.req.Size.GreaterThan(limit) {
		return refuse(CodeBookDepth, LayerInstrument, "instrument.depth.max_order_share", OpAtMost, limit, c.req.Size, UnitQuantity,
			"order of %s is above %s of the %s shown within %s bps on the side it takes", c.req.Size, dl.MaxOrderShare, take, dl.NearBPS)
	}
	if !c.increases() {
		return nil
	}
	exit := d.BidFar
	if c.after.IsNegative() {
		exit = d.AskFar
	}
	if limit, size := dl.MaxPositionShare.Mul(exit), abs(c.after); size.GreaterThan(limit) {
		return refuse(CodeBookDepth, LayerInstrument, "instrument.depth.max_position_share", OpAtMost, limit, size, UnitQuantity,
			"position of %s is above %s of the %s shown within %s bps on the side it would exit into", size, dl.MaxPositionShare, exit, dl.FarBPS)
	}
	return nil
}

func checkDepthFloor(c *evalCtx) *Refusal { return depthFloor(c.l, c.s) }

// depthFloor stops new risk when the thinner side of the book within the far
// band is below MinDepthToVolume of the 24h volume, and when no fresh book
// at the configured bands is known. It is shared with the kill switch's
// trigger, which holds the venue in NoNewRisk while it lasts. Volume rising
// while depth falls is the 10 October 2025 pattern: the ratio falls from
// both ends. Exactly the floor passes; a zero volume has nothing to compare
// and passes (the volume cap refuses opening orders then).
func depthFloor(l Limits, s State) *Refusal {
	dl := l.Instrument.Depth
	if dl == nil {
		return nil
	}
	if r := bookUsable(dl, s, CodeDepthFloor); r != nil {
		return r
	}
	thinner := decimal.Min(s.Depth.BidFar, s.Depth.AskFar)
	need := dl.MinDepthToVolume.Mul(s.Volume24h)
	if thinner.LessThan(need) {
		return refuse(CodeDepthFloor, LayerInstrument, "instrument.depth.min_depth_to_volume", OpAtLeast, need, thinner, UnitQuantity,
			"the thinner side shows %s within %s bps, below %s of the 24h volume %s; new risk stops until the book recovers",
			thinner, dl.FarBPS, dl.MinDepthToVolume, s.Volume24h)
	}
	return nil
}

// bookUsable refuses, under code, a State without a book, with a book
// measured at bands other than the limits', or with one older than MaxAge.
func bookUsable(dl *DepthLimits, s State, code Code) *Refusal {
	d := s.Depth
	switch {
	case d == nil:
		return refuseDetail(code, LayerInstrument, "instrument.depth", "no book",
			"no order book is known for %s; new risk waits for one", s.Spec.ID)
	case !d.NearBPS.Equal(dl.NearBPS) || !d.FarBPS.Equal(dl.FarBPS):
		return refuseDetail(code, LayerInstrument, "instrument.depth", "other bands",
			"the book was measured within %s and %s bps, the limits use %s and %s", d.NearBPS, d.FarBPS, dl.NearBPS, dl.FarBPS)
	}
	if age := s.Now.Sub(d.At); age > dl.MaxAge.Std() {
		return refuse(code, LayerInstrument, "instrument.depth.max_age", OpAtMost, millis(dl.MaxAge.Std()), millis(age), UnitMillis,
			"the order book is %s old, the limit is %s", age, dl.MaxAge.Std())
	}
	return nil
}
