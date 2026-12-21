package scenarios

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/GeometerLabs/markets/core/pricing"
)

const (
	daysPerYear = 365.0
	minShockVol = 1e-4
)

// DefaultSpotMovesPct returns the default spot-shock axis in percent.
func DefaultSpotMovesPct() []float64 {
	return []float64{-15, -10, -5, 0, 5, 10, 15}
}

// DefaultVolShiftsPct returns the default relative implied-volatility shift axis in percent.
func DefaultVolShiftsPct() []float64 {
	return []float64{-30, -15, 0, 25, 50}
}

func defaultAssumptions() []string {
	return []string{
		"Options re-priced with Black-76; equities and futures re-priced linearly.",
		"Volatility shifts scale each option's baseline implied volatility proportionally.",
		"Simulation output only; excludes transaction costs, margin requirements, and liquidity impact.",
	}
}

type preparedLeg struct {
	symbol     string
	underlying string
	currency   string
	kind       PositionKind
	qty        float64
	lotSize    float64
	spot       float64
	strike     float64
	expiryDays float64
	iv         float64
	rate       float64
	basePrice  float64
	baseValue  float64
}

type underlyingBucket struct {
	underlying string
	currency   string
	mixedCcy   bool
	spot       float64
	totalLegs  int
	pricedLegs int
	baseValue  float64
	unpriced   []UnpricedLeg
}

type preparedBook struct {
	legs           []preparedLeg
	unpriced       []UnpricedLeg
	buckets        map[string]*underlyingBucket
	grossBaseValue float64
	grossNotional  float64
}

func isFinite(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0)
}

func prepareBook(positions []Position, model *pricing.Black76Model) preparedBook {
	book := preparedBook{
		buckets: make(map[string]*underlyingBucket),
	}

	getBucket := func(underlying, currency string, spot float64) *underlyingBucket {
		b, ok := book.buckets[underlying]
		if !ok {
			b = &underlyingBucket{underlying: underlying}
			book.buckets[underlying] = b
		}
		if currency != "" {
			if b.currency == "" && !b.mixedCcy {
				b.currency = currency
			} else if b.currency != currency {
				b.currency = "MIXED"
				b.mixedCcy = true
			}
		}
		if b.spot == 0 && spot > 0 && isFinite(spot) {
			b.spot = spot
		}
		return b
	}

	for i, pos := range positions {
		sym := strings.TrimSpace(pos.Symbol)
		if sym == "" {
			sym = fmt.Sprintf("leg-%d", i+1)
		}
		under := strings.ToUpper(strings.TrimSpace(pos.Underlying))
		if under == "" {
			under = strings.ToUpper(sym)
		}
		ccy := strings.ToUpper(strings.TrimSpace(pos.Currency))

		bucket := getBucket(under, ccy, pos.Spot)
		bucket.totalLegs++

		recordUnpriced := func(reason string) {
			u := UnpricedLeg{
				Symbol:     sym,
				Underlying: under,
				Kind:       string(pos.Kind),
				Reason:     reason,
			}
			book.unpriced = append(book.unpriced, u)
			bucket.unpriced = append(bucket.unpriced, u)
		}

		if !isFinite(pos.Qty) || !isFinite(pos.EntryPrice) || !isFinite(pos.Spot) ||
			!isFinite(pos.Strike) || !isFinite(pos.ExpiryDays) || !isFinite(pos.ImpliedVol) ||
			!isFinite(pos.Rate) || !isFinite(pos.LotSize) {
			recordUnpriced(ReasonInvalidNumber)
			continue
		}

		kind, ok := NormalizeKind(pos.Kind)
		if !ok {
			recordUnpriced(ReasonUnsupportedKind)
			continue
		}

		if pos.Qty == 0 {
			recordUnpriced(ReasonZeroQuantity)
			continue
		}

		if pos.Spot <= 0 {
			recordUnpriced(ReasonMissingSpot)
			continue
		}

		lotSize := pos.LotSize
		if lotSize <= 0 {
			lotSize = 1.0
		}

		if kind == KindOptionCall || kind == KindOptionPut {
			if pos.Strike <= 0 {
				recordUnpriced(ReasonMissingStrike)
				continue
			}
			if pos.ExpiryDays <= 0 {
				recordUnpriced(ReasonExpiredOption)
				continue
			}
			if pos.ImpliedVol <= 0 {
				recordUnpriced(ReasonMissingIV)
				continue
			}
		}

		leg := preparedLeg{
			symbol:     sym,
			underlying: under,
			currency:   ccy,
			kind:       kind,
			qty:        pos.Qty,
			lotSize:    lotSize,
			spot:       pos.Spot,
			strike:     pos.Strike,
			expiryDays: pos.ExpiryDays,
			iv:         pos.ImpliedVol,
			rate:       pos.Rate,
		}
		leg.basePrice = legPriceAt(model, leg, 0, 0, 0)
		leg.baseValue = math.Abs(leg.qty) * leg.lotSize * leg.basePrice

		book.legs = append(book.legs, leg)
		book.grossBaseValue += leg.baseValue
		book.grossNotional += math.Abs(leg.qty) * leg.lotSize * leg.spot

		bucket.pricedLegs++
		bucket.baseValue += leg.baseValue
	}

	return book
}

func legPriceAt(model *pricing.Black76Model, leg preparedLeg, spotMovePct, volShiftPct, timeDays float64) float64 {
	shockedSpot := leg.spot * (1.0 + spotMovePct/100.0)
	if shockedSpot < 0 {
		shockedSpot = 0
	}

	switch leg.kind {
	case KindEquity, KindFuture:
		return shockedSpot
	case KindOptionCall, KindOptionPut:
		isCall := leg.kind == KindOptionCall
		remDays := leg.expiryDays - timeDays
		if remDays < 0 {
			remDays = 0
		}
		remT := remDays / daysPerYear

		if shockedSpot <= 0 {
			if isCall {
				return 0
			}
			return math.Exp(-leg.rate*remT) * leg.strike
		}

		shockedVol := leg.iv * (1.0 + volShiftPct/100.0)
		if shockedVol < minShockVol {
			shockedVol = minShockVol
		}

		return model.Price(pricing.Black76Params{
			FuturesPrice: shockedSpot,
			Strike:       leg.strike,
			TimeToExpiry: remT,
			Volatility:   shockedVol,
			RiskFreeRate: leg.rate,
			IsCall:       isCall,
		})
	default:
		return 0
	}
}

func legPnLAt(model *pricing.Black76Model, leg preparedLeg, spotMovePct, volShiftPct, timeDays float64) float64 {
	if spotMovePct == 0 && volShiftPct == 0 && timeDays == 0 {
		return 0
	}
	shockedPrice := legPriceAt(model, leg, spotMovePct, volShiftPct, timeDays)
	return leg.qty * leg.lotSize * (shockedPrice - leg.basePrice)
}

func resolveBaseValue(portfolioValue float64, book preparedBook) float64 {
	if portfolioValue > 0 {
		return portfolioValue
	}
	if book.grossBaseValue > 0 {
		return book.grossBaseValue
	}
	return book.grossNotional
}

func pnlPct(pnl, baseValue float64) float64 {
	if baseValue <= 0 {
		return 0
	}
	return (pnl / baseValue) * 100.0
}

func buildLossDrivers(model *pricing.Black76Model, legs []preparedLeg, spotMovePct, volShiftPct, timeDays, totalPnL float64) []LossDriver {
	if len(legs) == 0 {
		return nil
	}
	drivers := make([]LossDriver, len(legs))
	for i, leg := range legs {
		p := legPnLAt(model, leg, spotMovePct, volShiftPct, timeDays)
		share := 0.0
		if totalPnL < 0 {
			share = (p / totalPnL) * 100.0
		}
		drivers[i] = LossDriver{
			Symbol:     leg.symbol,
			Underlying: leg.underlying,
			Kind:       leg.kind,
			Qty:        leg.qty,
			PnL:        p,
			SharePct:   share,
		}
	}
	sort.Slice(drivers, func(i, j int) bool {
		if drivers[i].PnL != drivers[j].PnL {
			return drivers[i].PnL < drivers[j].PnL
		}
		if drivers[i].Symbol != drivers[j].Symbol {
			return drivers[i].Symbol < drivers[j].Symbol
		}
		return drivers[i].Underlying < drivers[j].Underlying
	})
	return drivers
}

func buildUnderlyingSummaries(
	model *pricing.Black76Model,
	book preparedBook,
	hasWorst bool, worstSpot, worstVol, worstDays float64,
	hasBest bool, bestSpot, bestVol, bestDays float64,
) []UnderlyingSummary {
	if len(book.buckets) == 0 {
		return nil
	}
	worstByUnder := make(map[string]float64, len(book.buckets))
	bestByUnder := make(map[string]float64, len(book.buckets))
	for _, leg := range book.legs {
		if hasWorst {
			worstByUnder[leg.underlying] += legPnLAt(model, leg, worstSpot, worstVol, worstDays)
		}
		if hasBest {
			bestByUnder[leg.underlying] += legPnLAt(model, leg, bestSpot, bestVol, bestDays)
		}
	}

	keys := make([]string, 0, len(book.buckets))
	for k := range book.buckets {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	summaries := make([]UnderlyingSummary, 0, len(keys))
	for _, k := range keys {
		b := book.buckets[k]
		status := StatusOK
		switch {
		case b.pricedLegs == 0:
			status = StatusUnpriced
		case len(b.unpriced) > 0:
			status = StatusPartial
		}
		var unpricedCopy []UnpricedLeg
		if len(b.unpriced) > 0 {
			unpricedCopy = make([]UnpricedLeg, len(b.unpriced))
			copy(unpricedCopy, b.unpriced)
		}
		summaries = append(summaries, UnderlyingSummary{
			Underlying:   b.underlying,
			Currency:     b.currency,
			Status:       status,
			Spot:         b.spot,
			TotalLegs:    b.totalLegs,
			PricedLegs:   b.pricedLegs,
			BaseValue:    b.baseValue,
			WorstCasePnL: worstByUnder[b.underlying],
			BestCasePnL:  bestByUnder[b.underlying],
			Unpriced:     unpricedCopy,
		})
	}
	return summaries
}

func buildProvenance(totalLegs int, book preparedBook) Provenance {
	var unpricedCopy []UnpricedLeg
	if len(book.unpriced) > 0 {
		unpricedCopy = make([]UnpricedLeg, len(book.unpriced))
		copy(unpricedCopy, book.unpriced)
	}
	return Provenance{
		Kind:         ProvenanceKindSimulation,
		PricingModel: PricingModelBlack76,
		PricedLegs:   len(book.legs),
		TotalLegs:    totalLegs,
		Partial:      len(book.unpriced) > 0,
		Unpriced:     unpricedCopy,
		Assumptions:  defaultAssumptions(),
	}
}

// RunShockGrid evaluates a 2D matrix of spot moves and relative volatility
// shifts (plus optional time decay in days) across all priceable positions.
// Unpriced positions are never silently dropped; they are reported in
// Provenance.Unpriced and ByUnderlying.
func RunShockGrid(req ShockRequest) (ShockResponse, error) {
	if !isFinite(req.TimeDays) || req.TimeDays < 0 {
		return ShockResponse{}, fmt.Errorf("scenarios: time_days must be finite and non-negative")
	}
	if !isFinite(req.PortfolioValue) || req.PortfolioValue < 0 {
		return ShockResponse{}, fmt.Errorf("scenarios: portfolio_value must be finite and non-negative")
	}

	spotMoves := req.SpotMovesPct
	if len(spotMoves) == 0 {
		spotMoves = DefaultSpotMovesPct()
	} else {
		spotMoves = append([]float64(nil), spotMoves...)
		for i, v := range spotMoves {
			if !isFinite(v) {
				return ShockResponse{}, fmt.Errorf("scenarios: spot_moves_pct[%d] is not finite", i)
			}
		}
	}

	volShifts := req.VolShiftsPct
	if len(volShifts) == 0 {
		volShifts = DefaultVolShiftsPct()
	} else {
		volShifts = append([]float64(nil), volShifts...)
		for i, v := range volShifts {
			if !isFinite(v) {
				return ShockResponse{}, fmt.Errorf("scenarios: vol_shifts_pct[%d] is not finite", i)
			}
		}
	}

	model := pricing.NewBlack76Model(0)
	book := prepareBook(req.Positions, model)
	baseVal := resolveBaseValue(req.PortfolioValue, book)
	prov := buildProvenance(len(req.Positions), book)

	resp := ShockResponse{
		SpotMovesPct: spotMoves,
		VolShiftsPct: volShifts,
		TimeDays:     req.TimeDays,
		BaseValue:    baseVal,
		Provenance:   prov,
	}

	if len(book.legs) == 0 {
		resp.ByUnderlying = buildUnderlyingSummaries(model, book, false, 0, 0, 0, false, 0, 0, 0)
		return resp, nil
	}

	grid := make([][]ShockCell, len(spotMoves))
	var worst, best ShockCell
	haveExtremes := false

	for i, sm := range spotMoves {
		row := make([]ShockCell, len(volShifts))
		for j, vs := range volShifts {
			var total float64
			for _, leg := range book.legs {
				total += legPnLAt(model, leg, sm, vs, req.TimeDays)
			}
			cell := ShockCell{
				SpotMovePct: sm,
				VolShiftPct: vs,
				TimeDays:    req.TimeDays,
				PnL:         total,
				PnLPct:      pnlPct(total, baseVal),
			}
			row[j] = cell

			if !haveExtremes {
				worst, best = cell, cell
				haveExtremes = true
			} else {
				if cell.PnL < worst.PnL {
					worst = cell
				}
				if cell.PnL > best.PnL {
					best = cell
				}
			}
		}
		grid[i] = row
	}

	worstCopy := worst
	bestCopy := best
	resp.Grid = grid
	resp.WorstCase = &worstCopy
	resp.BestCase = &bestCopy
	resp.LossDrivers = buildLossDrivers(model, book.legs, worst.SpotMovePct, worst.VolShiftPct, req.TimeDays, worst.PnL)
	resp.ByUnderlying = buildUnderlyingSummaries(
		model, book,
		true, worst.SpotMovePct, worst.VolShiftPct, req.TimeDays,
		true, best.SpotMovePct, best.VolShiftPct, req.TimeDays,
	)

	return resp, nil
}
