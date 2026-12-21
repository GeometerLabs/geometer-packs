// Purpose: Indian market simulation rules for core/sim — T+1 equity delivery
// settlement, broker-configurable intraday auto square-off and post-cutoff
// rejection, day's circuit price bands, and strict tick-size enforcement.
//
// Why: Indian cash equity and F&O venues (NSE, BSE) enforce settlement and
// intraday cut-off mechanics that differ from continuous crypto markets:
// delivery equity buys cannot be resold as delivery until T+1 settlement,
// brokers auto square-off MIS intraday positions at a configured IST cut-off
// (such as 15:20 IST for Zerodha), and exchange order entry rejects limit
// orders outside the day's circuit price band or off the instrument tick grid.
// All logic is 100% pure and deterministic (no clock, files, or LoadLocation).

package sim

import (
	"fmt"
	"strconv"
	"time"

	"github.com/GeometerLabs/markets/core/calendar"
	"github.com/GeometerLabs/markets/core/costs"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// istZone is India Standard Time (UTC+05:30). India has no daylight saving
// time, so a fixed zone keeps core/sim pure without calling time.LoadLocation.
var istZone = time.FixedZone("IST", 5*3600+30*60)

// PriceBand is an instrument's exchange circuit limit [Lower, Upper] for the
// trading day. Limit orders priced strictly below Lower or strictly above
// Upper are rejected with ReasonPriceBandCircuit.
type PriceBand struct {
	Lower decimal.Decimal
	Upper decimal.Decimal
}

// Validate checks that both bounds are positive and Lower <= Upper.
func (b PriceBand) Validate() error {
	if !b.Lower.IsPositive() || !b.Upper.IsPositive() {
		return fmt.Errorf("%w: price band [%s, %s] bounds must be positive", ErrInvalidConfig, b.Lower, b.Upper)
	}
	if b.Upper.LessThan(b.Lower) {
		return fmt.Errorf("%w: price band upper %s is below lower %s", ErrInvalidConfig, b.Upper, b.Lower)
	}
	return nil
}

// Contains reports whether price lies within [Lower, Upper].
func (b PriceBand) Contains(price decimal.Decimal) bool {
	return !price.LessThan(b.Lower) && !price.GreaterThan(b.Upper)
}

// IndiaConfig enables Indian exchange and broker simulation rules on an
// Exchange. Leave Config.India nil for generic/non-India simulations.
type IndiaConfig struct {
	// Calendar is the venue trading calendar used to resolve T+1 settlement
	// across weekends and exchange holidays. When nil, T+1 advances to the
	// next IST weekday (Monday through Friday).
	Calendar calendar.Calendar
	// IntradaySquareOffIST is the broker's intraday auto square-off cut-off in
	// 24-hour "HH:MM" IST wall-clock time (for example "15:20" for Zerodha).
	// Empty disables intraday auto square-off and cut-off rejection.
	IntradaySquareOffIST string
	// PriceBands sets initial day circuit limits [Lower, Upper] by instrument.
	// Bands can also be updated per day with Exchange.SetPriceBand.
	PriceBands map[instrument.ID]PriceBand
}

// SquareOff records one broker-initiated intraday auto square-off execution.
type SquareOff struct {
	Instrument instrument.ID   `json:"instrument"`
	Side       order.Side      `json:"side"`
	Size       decimal.Decimal `json:"size"`
	Price      decimal.Decimal `json:"price"`
	Reason     Reason          `json:"reason"`
	At         time.Time       `json:"at"`
}

// unsettledLot tracks shares from one T+0 cash equity delivery buy until T+1.
type unsettledLot struct {
	qty      decimal.Decimal
	settleAt time.Time
}

// indiaState holds runtime state for Indian market rules on an Exchange.
type indiaState struct {
	enabled      bool
	cal          calendar.Calendar
	hasCutoff    bool
	cutoffHour   int
	cutoffMinute int
	priceBands   map[instrument.ID]PriceBand
	unsettled    map[money.Asset][]unsettledLot
	intradayPos  map[instrument.ID]decimal.Decimal
	squareOffs   []SquareOff
}

// parseISTClock parses a strict 24-hour "HH:MM" clock time.
func parseISTClock(s string) (hour, minute int, err error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, 0, fmt.Errorf("%w: intraday square-off time %q must be HH:MM", ErrInvalidConfig, s)
	}
	h, err1 := strconv.Atoi(s[:2])
	m, err2 := strconv.Atoi(s[3:])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("%w: intraday square-off time %q must be valid 24-hour HH:MM", ErrInvalidConfig, s)
	}
	return h, m, nil
}

// initIndia validates an optional IndiaConfig and constructs its runtime state.
func initIndia(cfg *IndiaConfig) (indiaState, error) {
	st := indiaState{
		priceBands:  map[instrument.ID]PriceBand{},
		unsettled:   map[money.Asset][]unsettledLot{},
		intradayPos: map[instrument.ID]decimal.Decimal{},
	}
	if cfg == nil {
		return st, nil
	}
	st.enabled = true
	st.cal = cfg.Calendar
	if cfg.IntradaySquareOffIST != "" {
		h, m, err := parseISTClock(cfg.IntradaySquareOffIST)
		if err != nil {
			return indiaState{}, err
		}
		st.hasCutoff = true
		st.cutoffHour = h
		st.cutoffMinute = m
	}
	for _, id := range sortedKeys(cfg.PriceBands) {
		band := cfg.PriceBands[id]
		if err := band.Validate(); err != nil {
			return indiaState{}, fmt.Errorf("%s: %w", id, err)
		}
		st.priceBands[id] = band
	}
	return st, nil
}

// SetPriceBand sets or replaces the day's circuit price band [Lower, Upper]
// for an instrument. Limit orders priced outside the band are rejected with
// ReasonPriceBandCircuit.
func (x *Exchange) SetPriceBand(id instrument.ID, band PriceBand) error {
	if err := band.Validate(); err != nil {
		return err
	}
	x.india.priceBands[id] = band
	return nil
}

// ClearPriceBand removes any configured circuit price band for an instrument.
func (x *Exchange) ClearPriceBand(id instrument.ID) {
	delete(x.india.priceBands, id)
}

// UnsettledDelivery returns the quantity of base asset bought via cash equity
// delivery (ProductDelivery) that has not yet reached T+1 settlement at the
// exchange's current simulated clock.
func (x *Exchange) UnsettledDelivery(asset money.Asset) decimal.Decimal {
	if !x.india.enabled {
		return decimal.Zero
	}
	return x.unsettledDeliveryQty(asset, x.now)
}

// SquareOffs returns all broker-initiated intraday auto square-off records,
// oldest first.
func (x *Exchange) SquareOffs() []SquareOff {
	return append([]SquareOff(nil), x.india.squareOffs...)
}

// checkPriceBand validates a limit order's price against the instrument's
// configured circuit band, if any.
func (x *Exchange) checkPriceBand(req order.Request) (Reason, string) {
	if req.Type != order.Limit {
		return "", ""
	}
	band, ok := x.india.priceBands[req.Instrument]
	if !ok {
		return "", ""
	}
	if !band.Contains(req.Price) {
		return ReasonPriceBandCircuit, fmt.Sprintf("price %s outside circuit band [%s, %s]", req.Price, band.Lower, band.Upper)
	}
	return "", ""
}

// nextTradingDayStartIST returns the UTC instant corresponding to 00:00 IST on
// the next trading day strictly after tradeTime's IST calendar date (T+1).
func (x *Exchange) nextTradingDayStartIST(tradeTime time.Time) time.Time {
	local := tradeTime.In(istZone)
	nextDayStart := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, istZone).UTC()
	if x.india.cal != nil {
		if nextOpen, ok := x.india.cal.NextOpen(nextDayStart); ok {
			ol := nextOpen.In(istZone)
			return time.Date(ol.Year(), ol.Month(), ol.Day(), 0, 0, 0, 0, istZone).UTC()
		}
	}
	d := time.Date(local.Year(), local.Month(), local.Day()+1, 0, 0, 0, 0, istZone)
	for d.Weekday() == time.Saturday || d.Weekday() == time.Sunday {
		d = d.AddDate(0, 0, 1)
	}
	return d.UTC()
}

// recordDeliveryBuy locks bought cash equity delivery shares until T+1.
func (x *Exchange) recordDeliveryBuy(asset money.Asset, qty decimal.Decimal, at time.Time) {
	if !x.india.enabled || !qty.IsPositive() {
		return
	}
	x.pruneSettledLots(asset, at)
	settleAt := x.nextTradingDayStartIST(at)
	x.india.unsettled[asset] = append(x.india.unsettled[asset], unsettledLot{qty: qty, settleAt: settleAt})
}

// pruneSettledLots drops lots whose settlement time is at or before at.
func (x *Exchange) pruneSettledLots(asset money.Asset, at time.Time) {
	lots := x.india.unsettled[asset]
	if len(lots) == 0 {
		return
	}
	kept := lots[:0]
	for _, lot := range lots {
		if at.Before(lot.settleAt) {
			kept = append(kept, lot)
		}
	}
	if len(kept) == 0 {
		delete(x.india.unsettled, asset)
	} else {
		x.india.unsettled[asset] = kept
	}
}

// unsettledDeliveryQty returns the total unsettled delivery quantity of asset
// at instant at.
func (x *Exchange) unsettledDeliveryQty(asset money.Asset, at time.Time) decimal.Decimal {
	total := decimal.Zero
	for _, lot := range x.india.unsettled[asset] {
		if at.Before(lot.settleAt) {
			total = total.Add(lot.qty)
		}
	}
	return total
}

// recordIntradayFill updates the signed intraday net position for id.
func (x *Exchange) recordIntradayFill(id instrument.ID, side order.Side, qty decimal.Decimal) {
	if !x.india.enabled || !qty.IsPositive() {
		return
	}
	signed := qty
	if side == order.Sell {
		signed = qty.Neg()
	}
	next := x.india.intradayPos[id].Add(signed)
	if next.IsZero() {
		delete(x.india.intradayPos, id)
	} else {
		x.india.intradayPos[id] = next
	}
}

// cutoffForISTDay returns the configured square-off cutoff instant (in UTC)
// for the IST calendar date containing t.
func (x *Exchange) cutoffForISTDay(t time.Time) time.Time {
	local := t.In(istZone)
	return time.Date(local.Year(), local.Month(), local.Day(), x.india.cutoffHour, x.india.cutoffMinute, 0, 0, istZone).UTC()
}

// isIntradayCutoff reports whether instant t is at or after the configured
// intraday square-off cut-off on its IST calendar day.
func (x *Exchange) isIntradayCutoff(t time.Time) bool {
	if !x.india.enabled || !x.india.hasCutoff {
		return false
	}
	return !t.Before(x.cutoffForISTDay(t))
}

// isOpeningIntraday reports whether req is a ProductIntraday order that opens
// or increases intraday exposure rather than closing an existing intraday
// position on the opposite side.
func (x *Exchange) isOpeningIntraday(req order.Request) bool {
	if req.Product != order.ProductIntraday {
		return false
	}
	cur := x.india.intradayPos[req.Instrument]
	if cur.IsZero() || cur.Sign() == req.Side.Sign() {
		return true
	}
	return req.Size.GreaterThan(cur.Abs())
}

// hasOpenIntraday reports whether there is any open intraday position or
// resting ProductIntraday order.
func (x *Exchange) hasOpenIntraday() bool {
	if len(x.india.intradayPos) > 0 {
		return true
	}
	for _, o := range x.live {
		if o.req.Product == order.ProductIntraday {
			return true
		}
	}
	for _, o := range x.triggers {
		if o.req.Product == order.ProductIntraday {
			return true
		}
	}
	return false
}

// nextIntradaySquareOff returns the next scheduled intraday square-off instant
// in [x.now, hi), if any open intraday position or order exists.
func (x *Exchange) nextIntradaySquareOff(hi time.Time) (time.Time, bool) {
	if !x.india.enabled || !x.india.hasCutoff || !x.started || !x.hasOpenIntraday() {
		return time.Time{}, false
	}
	cutoff := x.cutoffForISTDay(x.now)
	if !cutoff.Before(x.now) && cutoff.Before(hi) {
		return cutoff, true
	}
	return time.Time{}, false
}

// squareOffIntradayIfDue runs intraday auto square-off during OnMarket when
// the event's timestamp is at or after the day's configured IST cut-off.
func (x *Exchange) squareOffIntradayIfDue(_ marketdataEventMarker) ([]order.Event, error) {
	if !x.india.enabled || !x.india.hasCutoff || !x.hasOpenIntraday() {
		return nil, nil
	}
	if !x.isIntradayCutoff(x.now) {
		return nil, nil
	}
	return x.squareOffIntraday()
}

// marketdataEventMarker keeps internal step helper signatures unambiguous.
type marketdataEventMarker struct{}

// squareOffIntraday cancels all resting ProductIntraday orders and closes all
// open ProductIntraday positions (spot and F&O) at the current market price.
// It emits normal trade fills (never LiquidationFill) paired with filled
// updates carrying ReasonIntradaySquareOff so no perpetual/liquidation events
// appear in Indian simulations.
func (x *Exchange) squareOffIntraday() ([]order.Event, error) {
	var events []order.Event
	for _, o := range x.sortedResting() {
		if o.req.Product != order.ProductIntraday {
			continue
		}
		more, err := x.cancelOrder(o, ReasonIntradaySquareOff)
		if err != nil {
			return nil, err
		}
		events = append(events, more...)
	}
	for _, id := range sortedKeys(x.india.intradayPos) {
		qty := x.india.intradayPos[id]
		if qty.IsZero() {
			delete(x.india.intradayPos, id)
			continue
		}
		spec, ok := x.specs[id]
		if !ok {
			return nil, fmt.Errorf("sim: internal: intraday position for unknown spec %s", id)
		}
		mark, ok := x.market.price(id)
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrNoPrice, id)
		}
		side := order.Sell
		if qty.IsNegative() {
			side = order.Buy
		}
		size := qty.Abs()
		var (
			more []order.Event
			err  error
		)
		if spec.Kind == instrument.Spot {
			more, err = x.squareOffSpot(spec, side, size, mark)
		} else {
			more, err = x.squareOffDerivative(spec, side, size, mark)
		}
		if err != nil {
			return nil, err
		}
		delete(x.india.intradayPos, id)
		x.india.squareOffs = append(x.india.squareOffs, SquareOff{
			Instrument: id,
			Side:       side,
			Size:       size,
			Price:      mark,
			Reason:     ReasonIntradaySquareOff,
			At:         x.now,
		})
		events = append(events, more...)
	}
	return events, nil
}

// squareOffSpot closes an open intraday cash equity (spot) position at mark.
func (x *Exchange) squareOffSpot(spec instrument.Spec, side order.Side, size, mark decimal.Decimal) ([]order.Event, error) {
	multiplier, multiplierAsset := spec.Multiplier()
	if multiplierAsset != spec.Base {
		return nil, fmt.Errorf("sim: spot %s counts quantity in %s, not its base asset %s", spec.ID, multiplierAsset, spec.Base)
	}
	terms, err := x.cfg.Rules.Fees(spec, x.cfg.FeeTier, x.now)
	if err != nil {
		return nil, fmt.Errorf("sim: %w", err)
	}
	feeAsset := spec.Quote
	if terms.Basis == costs.OnReceived && side == order.Buy {
		feeAsset = spec.Base
	}
	rBase, err := x.ledger(spec.Base)
	if err != nil {
		return nil, err
	}
	rQuote, err := x.ledger(spec.Quote)
	if err != nil {
		return nil, err
	}
	rFee, err := x.ledger(feeAsset)
	if err != nil {
		return nil, err
	}
	baseAmount := rBase.Apply(size.Mul(multiplier))
	notional, err := spec.Notional(size, mark, rQuote)
	if err != nil {
		return nil, err
	}
	fee, err := costs.TradeFee(spec, terms, costs.Fill{Side: side, Liquidity: order.Taker, Size: size, Price: mark}, rFee)
	if err != nil {
		return nil, err
	}
	if fee.Asset != feeAsset {
		return nil, fmt.Errorf("sim: fee for %s came in %s, not %s", spec.ID, fee.Asset, feeAsset)
	}
	wallet := x.spotWallet()
	if side == order.Buy {
		wallet[spec.Base] = wallet[spec.Base].Add(baseAmount)
		wallet[spec.Quote] = wallet[spec.Quote].Sub(notional.Value)
	} else {
		wallet[spec.Base] = wallet[spec.Base].Sub(baseAmount)
		wallet[spec.Quote] = wallet[spec.Quote].Add(notional.Value)
	}
	wallet[fee.Asset] = wallet[fee.Asset].Add(fee.Value)

	x.orderSeq++
	vid := "O" + strconv.FormatUint(x.orderSeq, 10)
	recv := x.received(x.now)
	return []order.Event{
		{Fill: &order.Fill{
			Kind: order.TradeFill, VenueOrderID: vid, TradeID: x.tradeID(), Instrument: spec.ID,
			Side: side, Price: mark, Size: size,
			Fee: fee.Neg(), Liquidity: order.Taker, Exchange: x.now, Received: recv,
		}},
		{Update: &order.Update{
			VenueOrderID: vid, Instrument: spec.ID, Status: order.Filled,
			Filled: size, Remaining: decimal.Zero, Reason: string(ReasonIntradaySquareOff),
			Exchange: x.now, Received: recv,
		}},
	}, nil
}

// squareOffDerivative closes an open intraday F&O position at mark.
func (x *Exchange) squareOffDerivative(spec instrument.Spec, side order.Side, size, mark decimal.Decimal) ([]order.Event, error) {
	rounding, err := x.ledger(spec.Settle)
	if err != nil {
		return nil, err
	}
	feeIn := costs.Fill{Side: side, Liquidity: order.Taker, Size: size, Price: mark}
	if spec.Kind == instrument.Option {
		under, ok := x.market.underlyingPrice(spec)
		if !ok {
			return nil, fmt.Errorf("%w: option %s squared off with no underlying price", ErrNoPrice, spec.ID)
		}
		feeIn.UnderlyingPrice = under
	}
	terms, err := x.cfg.Rules.Fees(spec, x.cfg.FeeTier, x.now)
	if err != nil {
		return nil, fmt.Errorf("sim: %w", err)
	}
	fee, err := costs.TradeFee(spec, terms, feeIn, rounding)
	if err != nil {
		return nil, err
	}
	if fee.Asset != spec.Settle {
		return nil, fmt.Errorf("sim: fee for %s came in %s, not the settle asset %s", spec.ID, fee.Asset, spec.Settle)
	}
	delta, err := x.applyTrade(spec, side, size, mark, rounding)
	if err != nil {
		return nil, err
	}
	x.wallet[spec.Settle] = x.wallet[spec.Settle].Add(delta).Add(fee.Value)

	x.orderSeq++
	vid := "O" + strconv.FormatUint(x.orderSeq, 10)
	recv := x.received(x.now)
	events := []order.Event{
		{Fill: &order.Fill{
			Kind: order.TradeFill, VenueOrderID: vid, TradeID: x.tradeID(), Instrument: spec.ID,
			Side: side, Price: mark, Size: size,
			Fee: fee.Neg(), Liquidity: order.Taker, Exchange: x.now, Received: recv,
		}},
		{Update: &order.Update{
			VenueOrderID: vid, Instrument: spec.ID, Status: order.Filled,
			Filled: size, Remaining: decimal.Zero, Reason: string(ReasonIntradaySquareOff),
			Exchange: x.now, Received: recv,
		}},
	}
	return append(events, x.pruneReduceOnly(spec.ID, nil)...), nil
}
