package monitor

import (
	"fmt"
	"math"
	"sort"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

// OrderCalibration compares one order's fills in the paper run with the same
// order's fills in the shadow run.
type OrderCalibration struct {
	ClientID   order.ClientID  `json:"client_id"`
	Instrument instrument.ID   `json:"instrument"`
	Side       order.Side      `json:"side"`
	ShadowSize decimal.Decimal `json:"shadow_size"`
	PaperSize  decimal.Decimal `json:"paper_size"`
	// ShadowVWAP and PaperVWAP are the size-weighted average fill prices.
	ShadowVWAP decimal.Decimal `json:"shadow_vwap"`
	PaperVWAP  decimal.Decimal `json:"paper_vwap"`
	// AdversePriceBPS is how much worse the paper price is than the shadow
	// price for the order's side, in basis points of the shadow price: positive
	// when paper bought dearer or sold cheaper.
	AdversePriceBPS float64 `json:"adverse_price_bps"`
	// SizeRatio is paper size over shadow size.
	SizeRatio float64 `json:"size_ratio"`
}

// CalibrationReport says how well the simulated fill model predicted what the
// venue's testnet did, order by order, for the same decisions. Orders are
// matched by client ID, which the engine derives from the decision, so the
// same decision gives the same ID in both runs.
type CalibrationReport struct {
	// ShadowOrders and PaperOrders count the orders with fills in each run.
	ShadowOrders int `json:"shadow_orders"`
	PaperOrders  int `json:"paper_orders"`
	// Matched counts orders filled in both runs on the same instrument and
	// side. ShadowOnly and PaperOnly were filled in one run only. Mismatched
	// share a client ID but not an instrument or side, which means the runs
	// did not make the same decision.
	Matched    int `json:"matched"`
	ShadowOnly int `json:"shadow_only"`
	PaperOnly  int `json:"paper_only"`
	Mismatched int `json:"mismatched"`
	// Unattributed counts fills with no client ID or that are not trades
	// (liquidations, settlements), which are outside the comparison.
	Unattributed int `json:"unattributed"`
	// MatchShare is Matched over ShadowOrders (0 when there are none).
	MatchShare float64 `json:"match_share"`
	// MeanAdversePriceBPS and MaxAdversePriceBPS summarise the matched orders'
	// AdversePriceBPS; both are 0 with no matched order.
	MeanAdversePriceBPS float64 `json:"mean_adverse_price_bps"`
	MaxAdversePriceBPS  float64 `json:"max_adverse_price_bps"`
	// MeanSizeRatio is the mean paper-to-shadow size ratio over matched orders
	// and SizeRatioDeviation its distance from 1.
	MeanSizeRatio      float64 `json:"mean_size_ratio"`
	SizeRatioDeviation float64 `json:"size_ratio_deviation"`
	// Orders lists the matched orders in client ID order.
	Orders []OrderCalibration `json:"orders"`
}

type orderFills struct {
	instrument instrument.ID
	side       order.Side
	size       decimal.Decimal
	notional   decimal.Decimal
}

func groupFills(fills []order.Fill, unattributed *int) (map[order.ClientID]*orderFills, error) {
	out := map[order.ClientID]*orderFills{}
	for i, f := range fills {
		if f.ClientID == "" || f.Kind != order.TradeFill {
			*unattributed++
			continue
		}
		if !f.Price.IsPositive() || !f.Size.IsPositive() || (f.Side != order.Buy && f.Side != order.Sell) {
			return nil, invalid("fill %d (%s) needs a positive price and size and a side", i, f.ClientID)
		}
		g := out[f.ClientID]
		if g == nil {
			g = &orderFills{instrument: f.Instrument, side: f.Side}
			out[f.ClientID] = g
		} else if g.instrument != f.Instrument || g.side != f.Side {
			return nil, invalid("order %s has fills on different instruments or sides", f.ClientID)
		}
		g.size = g.size.Add(f.Size)
		g.notional = g.notional.Add(f.Size.Mul(f.Price))
	}
	return out, nil
}

// CalibrateFills compares the shadow run's fills with the paper run's for the
// same decisions: whether paper filled what shadow filled, at what price
// difference, and how much of the size.
func CalibrateFills(shadow, paper []order.Fill) (CalibrationReport, error) {
	rep := CalibrationReport{Orders: []OrderCalibration{}}
	s, err := groupFills(shadow, &rep.Unattributed)
	if err != nil {
		return CalibrationReport{}, fmt.Errorf("monitor: shadow fills: %w", err)
	}
	p, err := groupFills(paper, &rep.Unattributed)
	if err != nil {
		return CalibrationReport{}, fmt.Errorf("monitor: paper fills: %w", err)
	}
	rep.ShadowOrders, rep.PaperOrders = len(s), len(p)
	ids := make([]string, 0, len(s))
	for id := range s {
		ids = append(ids, string(id))
	}
	sort.Strings(ids)
	var sumBPS, sumRatio float64
	for _, name := range ids {
		id := order.ClientID(name)
		a := s[id]
		b, ok := p[id]
		switch {
		case !ok:
			rep.ShadowOnly++
			continue
		case a.instrument != b.instrument || a.side != b.side:
			rep.Mismatched++
			continue
		}
		sv, err := a.notional.Quo(a.size, 18, decimal.ToNearestEven)
		if err != nil {
			return CalibrationReport{}, err
		}
		pv, err := b.notional.Quo(b.size, 18, decimal.ToNearestEven)
		if err != nil {
			return CalibrationReport{}, err
		}
		diff := pv.Sub(sv)
		if a.side == order.Sell {
			diff = diff.Neg()
		}
		bps, err := diff.Mul(bpsFactor).Quo(sv, 12, decimal.ToNearestEven)
		if err != nil {
			return CalibrationReport{}, err
		}
		size, err := b.size.Quo(a.size, 12, decimal.ToNearestEven)
		if err != nil {
			return CalibrationReport{}, err
		}
		oc := OrderCalibration{ClientID: id, Instrument: a.instrument, Side: a.side, ShadowSize: a.size, PaperSize: b.size,
			ShadowVWAP: sv, PaperVWAP: pv, AdversePriceBPS: bps.Float64(), SizeRatio: size.Float64()}
		rep.Orders = append(rep.Orders, oc)
		sumBPS += oc.AdversePriceBPS
		sumRatio += oc.SizeRatio
		if rep.Matched == 0 || oc.AdversePriceBPS > rep.MaxAdversePriceBPS {
			rep.MaxAdversePriceBPS = oc.AdversePriceBPS
		}
		rep.Matched++
	}
	for id, b := range p {
		if _, ok := s[id]; !ok && b != nil {
			rep.PaperOnly++
		}
	}
	if rep.ShadowOrders > 0 {
		rep.MatchShare = float64(rep.Matched) / float64(rep.ShadowOrders)
	}
	if rep.Matched > 0 {
		n := float64(rep.Matched)
		rep.MeanAdversePriceBPS = sumBPS / n
		rep.MeanSizeRatio = sumRatio / n
		rep.SizeRatioDeviation = math.Abs(rep.MeanSizeRatio - 1)
	}
	return rep, nil
}
