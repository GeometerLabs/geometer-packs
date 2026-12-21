// From dedun/core/runtime/state.go, 5 Dec 2026; changes: module path renamed; removed peg, collateral, liquidation-distance, and margin-mode state assembly.

package runtime

import (
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/risk"
)

// riskState assembles what the gate decides on for an order on spec. The
// engine runs one strategy per account, so the strategy's book and the
// account's are the same; a multi-strategy desk splits them upstream.
func (e *Engine) riskState(now time.Time, spec instrument.Spec) risk.State {
	conn, recon, skew, regime := e.cfg.Health(now)
	limits := e.cfg.Gate.Limits()
	mark, _ := e.market.Mark(spec.ID)
	quoteRate, _ := e.price(spec.Quote)
	gross, net, margin := e.exposure()
	position := e.book.Position(spec.ID)
	last := e.market.LastActivity(spec.ID)
	if last.IsZero() {
		last = e.market.Now()
	}
	equity, dayStart, highWater := e.equity, e.dayStartEquity, e.highWater
	if !e.equityOK {
		// An unpriced book is an invalid state; the gate refuses new risk.
		equity, dayStart, highWater = decimal.Zero, decimal.Zero, decimal.Zero
	}
	daily := equity.Sub(dayStart)
	kill := risk.Armed
	if s := e.sw(); s != nil {
		kill = s.EffectiveFor(spec.Venue, e.cfg.Strategy.Name(), string(spec.ID))
	}
	var index decimal.Decimal
	if spec.Kind == instrument.Option {
		index, _ = e.market.Index(spec.Underlying)
	}
	window := flowWindow(limits)
	e.orders.prune(e.market.Now().Add(-window))
	health := risk.Health{LastMarketData: last, ClockSkew: skew, Connection: conn, Reconciliation: recon, Regime: regime}
	// The upgrade inputs are computed only when a limit reads them: the State
	// is built on every market event, and a replay with the controls off
	// should cost what it always did.
	if limits.State.MaxMarkDivergenceBPS != nil {
		health.MarkDivergence, health.MarkReference = e.markDivergence(spec, mark, limits.State.MaxDataAge.Std())
	}
	st := risk.State{
		Now: now, Spec: spec, Mark: mark, Index: index, Volume24h: e.market.Volume24h(spec.ID),
		Reporting: e.cfg.Reporting, QuoteRate: quoteRate,
		Strategy: risk.StrategyState{
			Name: e.cfg.Strategy.Name(), Allocation: e.cfg.Allocation, Equity: equity, HighWater: decimal.Max(highWater, equity),
			DailyPnL: daily, Position: position, GrossExposure: gross, NetExposure: net,
			LosingStreak: e.streak, LastLossAt: e.lastLossAt, InstrumentLosses: e.instrumentStreak[spec.ID],
		},
		Account: risk.AccountState{
			Equity: equity, DayStartEquity: dayStart, DailyPnL: daily, Position: position,
			GrossExposure: gross, NetExposure: net, MarginUsed: margin, MarginRate: e.marginRate(spec),
			HighWater: decimal.Max(highWater, equity),
		},
		Venue: risk.VenueState{Equity: equity, FundEquity: equity.Add(e.cfg.OtherEquity)},
		Orders: risk.OrderFlow{
			Open:             len(e.orders.openAll("")),
			Recent:           e.orders.recent(now, window),
			EmergencyRecent:  since(e.orders.emergencySent, now, window),
			Intents:          since(e.orders.intents, now, window),
			RestingReduceQty: e.orders.reducingQty(spec.ID),
		},
		Health: health,
		Kill:   kill,
	}
	if dl := limits.Instrument.Depth; dl != nil {
		if depth, ok := e.market.Depth(spec.ID, dl.NearBPS, dl.FarBPS); ok {
			st.Depth = &depth
		}
	}
	return st
}

// flowWindow is the longest window any order-flow limit counts over, so the
// send, intent and cancel times the checks need are kept that long.
func flowWindow(l risk.Limits) time.Duration {
	var w time.Duration
	if r := l.Order.Rate; r != nil {
		w = max(w, r.Window.Std())
	}
	if e := l.Order.Emergency; e != nil {
		w = max(w, e.Rate.Window.Std())
	}
	if r := l.Order.IntentRatio; r != nil {
		w = max(w, r.Window.Std())
	}
	if r := l.Order.CancelRate; r != nil {
		w = max(w, r.Window.Std())
	}
	return w
}

// marginRate is the initial margin fraction for an instrument.
func (e *Engine) marginRate(spec instrument.Spec) decimal.Decimal {
	if spec.Kind == instrument.Spot {
		return decimal.Zero
	}
	if r, ok := e.cfg.MarginRates[spec.ID]; ok {
		return r
	}
	return e.cfg.DefaultMarginRate
}

// exposure returns the book's gross and net exposure and the margin it
// uses, all in the reporting asset, valuing each position at its mark.
func (e *Engine) exposure() (gross, net, margin decimal.Decimal) {
	for _, h := range e.book.Holdings() {
		if h.Flat() {
			continue
		}
		mark, ok := e.market.Mark(h.Spec.ID)
		if !ok {
			continue
		}
		value, ok := e.notional(h.Spec, h.Size, mark)
		if !ok {
			continue
		}
		gross = gross.Add(value.Abs())
		net = net.Add(value)
		margin = margin.Add(value.Abs().Mul(e.marginRate(h.Spec)))
	}
	return gross, net, margin
}

// notional values a signed position in the reporting asset: quantity ×
// multiplier × mark in the quote asset, which is right for linear and
// inverse contracts alike (an inverse contract's face value is in the
// quote asset), converted at the quote asset's price.
func (e *Engine) notional(spec instrument.Spec, size, mark decimal.Decimal) (decimal.Decimal, bool) {
	multiplier, asset := spec.Multiplier()
	exposure := size.Mul(multiplier)
	var quoteValue decimal.Decimal
	switch {
	case spec.Kind == instrument.Option:
		// The underlying an option controls, in the strike asset.
		index, ok := e.market.Index(spec.Underlying)
		if !ok {
			return decimal.Zero, false
		}
		rate, ok := e.price(spec.StrikeAsset)
		if !ok {
			return decimal.Zero, false
		}
		return exposure.Mul(index).Mul(rate), true
	case asset == spec.Quote:
		quoteValue = exposure // face value already in the quote asset
	default:
		quoteValue = exposure.Mul(mark)
	}
	rate, ok := e.price(spec.Quote)
	if !ok {
		return decimal.Zero, false
	}
	return quoteValue.Mul(rate), true
}
