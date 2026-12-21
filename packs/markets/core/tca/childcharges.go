// From fairstake/trader/pkg/tca/childcharges.go, 6 Dec 2026; changes: moved
// into core/tca, added ChargePricer abstraction with native core/costs/india
// IndiaPricer and exact core/decimal RateCard pricer.
package tca

import (
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/costs/india"
	"github.com/GeometerLabs/markets/core/decimal"
)

// Segment identifies a market segment for child-order charge pricing and
// contract-note reconciliation.
type Segment string

const (
	SegmentOptions Segment = "options"
	SegmentFutures Segment = "futures"
	SegmentEquity  Segment = "equity"
)

// Route identifies an execution route / broker destination.
type Route string

const (
	RoutePaper   Route = "paper"
	RouteZerodha Route = "zerodha"
	RouteXTS     Route = "xts"
)

// Standard charge line codes matching core/costs/india.
const (
	CodeBrokerage   = india.CodeBrokerage
	CodeSTT         = india.CodeSTT
	CodeExchangeTxn = india.CodeExchangeTxn
	CodeSEBIFee     = india.CodeSEBIFee
	CodeIPFT        = india.CodeIPFT
	CodeStampDuty   = india.CodeStampDuty
	CodeGST         = india.CodeGST
)

// Fill is one execution of a child order: quantity in exchange units at a
// price in major currency units. A child order may have one cumulative fill or
// several partial fills; either way order-level charges (such as flat
// brokerage) are charged once per executed child order.
type Fill struct {
	Qty   int     `json:"qty"`
	Price float64 `json:"price"`
}

// ChargeLine is one rounded charge line allocated to a child order.
type ChargeLine struct {
	Code        string          `json:"code"`
	Label       string          `json:"label"`
	Amount      float64         `json:"amount"`
	AmountDec   decimal.Decimal `json:"amount_decimal,omitzero"`
	AmountMinor int64           `json:"amount_minor"`
}

// ChildOrder is one broker order that actually executed, on the route it
// actually went to.
type ChildOrder struct {
	ChildID        string               `json:"child_id"`
	BrokerOrderID  string               `json:"broker_order_id"`
	Route          Route                `json:"route"`
	PlanID         string               `json:"plan_id,omitempty"`
	Currency       string               `json:"currency,omitempty"`
	Segment        Segment              `json:"segment"`
	IndiaSegment   india.Segment        `json:"india_segment,omitempty"`
	InstrumentKind india.InstrumentKind `json:"instrument_kind,omitempty"`
	Product        india.Product        `json:"product,omitempty"`
	Lots           int                  `json:"lots,omitempty"`
	Side           Side                 `json:"side"`
	Fills          []Fill               `json:"fills"`
}

// Executed returns the child's total quantity and its volume-weighted average
// price in major units. The notional is summed exactly at 1/10000 major unit.
func (c ChildOrder) Executed() (units int, avg float64) {
	var notional4 int64
	for _, f := range c.Fills {
		if f.Qty <= 0 {
			continue
		}
		units += f.Qty
		notional4 += int64(f.Qty) * px4(f.Price)
	}
	if units == 0 {
		return 0, 0
	}
	return units, float64(notional4) / float64(units) / 10000
}

// ExecutedExact returns the child's total quantity, exact notional in major
// units, and volume-weighted average price as core/decimal values.
func (c ChildOrder) ExecutedExact() (units int, notional decimal.Decimal, avg decimal.Decimal) {
	var notional4 int64
	for _, f := range c.Fills {
		if f.Qty <= 0 {
			continue
		}
		units += f.Qty
		notional4 += int64(f.Qty) * px4(f.Price)
	}
	if units == 0 {
		return 0, decimal.Zero, decimal.Zero
	}
	notional = decimal.New(notional4, 4)
	avg, _ = notional.Quo(decimal.FromInt(int64(units)), 12, decimal.ToNearestAway)
	return units, notional, avg
}

// ChildCharges is the charge breakdown of one executed child order.
type ChildCharges struct {
	RateCardVersion string       `json:"rate_card_version"`
	Route           Route        `json:"route"`
	PlanID          string       `json:"plan_id,omitempty"`
	Currency        string       `json:"currency,omitempty"`
	Units           int          `json:"units"`
	AvgPrice        float64      `json:"avg_price"`
	Lines           []ChargeLine `json:"lines"`
	// TotalPaise is the sum of the rounded lines in integer minor units.
	TotalPaise int64 `json:"total_paise"`
	// BrokerageOrders is how many orders brokerage was charged for: one per
	// executed child order, however many fills it had.
	BrokerageOrders int `json:"brokerage_orders"`
}

// ChargePricer prices one aggregated executed child order. Implementations
// include IndiaPricer (wrapping core/costs/india) and RateCard (portable
// flat/percentage schedule).
type ChargePricer interface {
	PriceChildOrder(c ChildOrder, units int, notional, avgPrice decimal.Decimal) (version string, lines []ChargeLine, err error)
	ExerciseSTTRate(segment Segment) decimal.Decimal
	IsPlanPriced(route Route) bool
}

// ChildOrderCharges prices one executed child order on its actual route:
// brokerage once for the order (with any percentage cap applied to the order's
// whole turnover), and turnover-based statutory lines on the aggregate.
// Charging each fill separately would multiply flat per-order brokerage or
// mis-apply percentage caps.
func ChildOrderCharges(pricer ChargePricer, c ChildOrder) (*ChildCharges, error) {
	if pricer == nil {
		return nil, fmt.Errorf("tca: charge pricer is nil for child order %s", c.ChildID)
	}
	units, notional, avgDec := c.ExecutedExact()
	if units == 0 {
		return nil, fmt.Errorf("child order %s has no executed quantity", c.ChildID)
	}
	_, avg := c.Executed()
	version, lines, err := pricer.PriceChildOrder(c, units, notional, avgDec)
	if err != nil {
		return nil, err
	}
	var total int64
	for _, l := range lines {
		total += l.AmountMinor
	}
	return &ChildCharges{
		RateCardVersion: version,
		Route:           c.Route,
		PlanID:          c.PlanID,
		Currency:        normalizeCurrency(c.Currency),
		Units:           units,
		AvgPrice:        avg,
		Lines:           lines,
		TotalPaise:      total,
		BrokerageOrders: 1,
	}, nil
}

// IndiaPricer bridges core/tca child-order charge allocation directly to
// core/costs/india's dated venue rate card and broker schedule.
type IndiaPricer struct {
	Card     *india.RateCard
	Schedule *india.Schedule
	Broker   *india.BrokerageSchedule
	At       time.Time
}

// PriceChildOrder prices the aggregated child order once via core/costs/india.
func (p IndiaPricer) PriceChildOrder(c ChildOrder, units int, notional, avgPrice decimal.Decimal) (string, []ChargeLine, error) {
	side, ok := c.Side.ToIndiaSide()
	if !ok {
		return "", nil, fmt.Errorf("tca: unknown side %q", c.Side)
	}
	seg, kind := resolveIndiaSegment(c)
	// Pass Quantity=1, Price=notional when lots are not needed or pass exact
	// units + avgPrice; using Quantity=units with 12-dp avgPrice preserves
	// exact turnover to sub-paisa precision while keeping leg metadata intact.
	leg := india.Leg{
		Segment:        seg,
		InstrumentKind: kind,
		Product:        c.Product,
		Side:           side,
		Quantity:       decimal.FromInt(int64(units)),
		Lots:           c.Lots,
		Price:          avgPrice,
	}
	req := india.Request{Legs: []india.Leg{leg}}
	var (
		res *india.Result
		err error
	)
	if p.Schedule != nil {
		res, err = india.CalculateWithSchedule(req, p.Schedule, p.Broker)
	} else {
		res, err = india.Calculate(req, p.Card, p.Broker, p.At)
	}
	if err != nil {
		return "", nil, err
	}
	lines := make([]ChargeLine, 0, len(res.Lines))
	for _, l := range res.Lines {
		minor := DecimalToPaise(l.Amount)
		lines = append(lines, ChargeLine{
			Code:        l.Code,
			Label:       l.Name,
			Amount:      FromPaise(minor),
			AmountDec:   l.Amount,
			AmountMinor: minor,
		})
	}
	return res.RateCardVersion, lines, nil
}

// ExerciseSTTRate returns the active schedule's exercise STT rate for options.
func (p IndiaPricer) ExerciseSTTRate(segment Segment) decimal.Decimal {
	if !isOptionSegment(segment) {
		return decimal.Zero
	}
	if p.Schedule != nil {
		return p.Schedule.ExerciseSTTRate
	}
	if p.Card != nil {
		if sched, err := p.Card.ScheduleAt(p.At); err == nil {
			return sched.ExerciseSTTRate
		}
	}
	return decimal.Zero
}

// IsPlanPriced reports false for broker-schedule-backed India pricing.
func (p IndiaPricer) IsPlanPriced(Route) bool { return false }

func resolveIndiaSegment(c ChildOrder) (india.Segment, india.InstrumentKind) {
	seg := c.IndiaSegment
	kind := c.InstrumentKind
	if seg == "" {
		switch strings.ToLower(string(c.Segment)) {
		case "options", "nse_fo":
			seg = india.SegmentNSEFO
		case "futures":
			seg = india.SegmentNSEFO
		case "equity", "nse_eq":
			seg = india.SegmentNSEEQ
		case "bse_fo":
			seg = india.SegmentBSEFO
		case "bse_eq":
			seg = india.SegmentBSEEQ
		default:
			seg = india.Segment(c.Segment)
		}
	}
	if kind == "" {
		switch strings.ToLower(string(c.Segment)) {
		case "options":
			kind = india.KindOption
		case "futures":
			kind = india.KindFuture
		case "equity", "nse_eq", "bse_eq":
			kind = india.KindEquity
		default:
			kind = india.KindOption
		}
	}
	return seg, kind
}

func isOptionSegment(segment Segment) bool {
	s := strings.ToLower(string(segment))
	return s == "options" || s == "option"
}

// SegmentRates holds statutory rates for one segment in a portable RateCard.
type SegmentRates struct {
	STTSellRate     float64 `json:"stt_sell_rate"`
	STTExerciseRate float64 `json:"stt_exercise_rate"`
	ExchangeTxnRate float64 `json:"exchange_txn_rate"`
	SEBIRate        float64 `json:"sebi_rate"`
	StampBuyRate    float64 `json:"stamp_buy_rate"`
}

// BrokerageSchedule defines flat or percentage-capped per-order brokerage.
type BrokerageSchedule struct {
	PerOrder       float64  `json:"per_order"`
	PctCap         float64  `json:"pct_cap,omitempty"`
	PctCapSegments []string `json:"pct_cap_segments,omitempty"`
}

// RateCardBrokerage groups plan-based and broker-specific brokerage schedules.
type RateCardBrokerage struct {
	Plans   map[string]BrokerageSchedule `json:"plans,omitempty"`
	Brokers map[string]BrokerageSchedule `json:"brokers,omitempty"`
}

// RateCard is a portable, pure-Go fee schedule supporting per-order flat or
// percentage-capped brokerage, statutory turnover levies, GST, and option
// exercise STT. All arithmetic uses exact core/decimal values.
type RateCard struct {
	Version       string                   `json:"version"`
	EffectiveFrom string                   `json:"effective_from,omitempty"`
	SourceURLs    []string                 `json:"source_urls,omitempty"`
	Currency      string                   `json:"currency,omitempty"`
	Segments      map[Segment]SegmentRates `json:"segments"`
	GSTRate       float64                  `json:"gst_rate"`
	Brokerage     RateCardBrokerage        `json:"brokerage"`
}

// IsPlanPriced reports whether route prices brokerage by plan rather than a
// fixed broker schedule.
func (card RateCard) IsPlanPriced(route Route) bool {
	return route == RoutePaper
}

// ExerciseSTTRate returns the option exercise STT rate for segment.
func (card RateCard) ExerciseSTTRate(segment Segment) decimal.Decimal {
	sr, ok := card.Segments[segment]
	if !ok || sr.STTExerciseRate <= 0 {
		return decimal.Zero
	}
	d, err := decimal.FromFloat64(sr.STTExerciseRate)
	if err != nil {
		return decimal.Zero
	}
	return d
}

// PriceChildOrder prices one aggregated executed child order under card using
// exact core/decimal arithmetic and half-away-from-zero rounding per line.
func (card RateCard) PriceChildOrder(c ChildOrder, units int, notional, _ decimal.Decimal) (string, []ChargeLine, error) {
	sign := Sign(c.Side)
	if sign == 0 {
		return "", nil, fmt.Errorf("tca: unknown side %q", c.Side)
	}
	sr, ok := card.Segments[c.Segment]
	if !ok {
		return "", nil, fmt.Errorf("tca: rate card %q has no segment %q", card.Version, c.Segment)
	}
	sched, err := card.brokerageFor(c.Route, c.PlanID)
	if err != nil {
		return "", nil, err
	}
	dp := int32(CurrencyDecimals(card.Currency))

	brokRaw := computeBrokerage(sched, c.Segment, notional)
	var sttRaw decimal.Decimal
	if sign < 0 {
		sttRaw = mulFloat(notional, sr.STTSellRate)
	}
	exchRaw := mulFloat(notional, sr.ExchangeTxnRate)
	sebiRaw := mulFloat(notional, sr.SEBIRate)
	var stampRaw decimal.Decimal
	if sign > 0 {
		stampRaw = mulFloat(notional, sr.StampBuyRate)
	}
	gstBase := brokRaw.Add(exchRaw).Add(sebiRaw)
	gstRaw := mulFloat(gstBase, card.GSTRate)

	makeLine := func(code, label string, raw decimal.Decimal) ChargeLine {
		rounded := raw.Round(dp, decimal.ToNearestAway)
		minor := DecimalToMinor(rounded, dp)
		return ChargeLine{
			Code:        code,
			Label:       label,
			Amount:      FromMinor(minor, card.Currency),
			AmountDec:   rounded,
			AmountMinor: minor,
		}
	}

	lines := []ChargeLine{
		makeLine(CodeBrokerage, "Brokerage", brokRaw),
		makeLine(CodeSTT, "STT", sttRaw),
		makeLine(CodeExchangeTxn, "Exchange transaction charge", exchRaw),
		makeLine(CodeSEBIFee, "SEBI turnover fee", sebiRaw),
		makeLine(CodeStampDuty, "Stamp duty", stampRaw),
		makeLine(CodeGST, "GST", gstRaw),
	}
	return card.Version, lines, nil
}

func (card RateCard) brokerageFor(route Route, planID string) (BrokerageSchedule, error) {
	if route == RoutePaper {
		if sched, ok := card.Brokerage.Plans[planID]; ok {
			return sched, nil
		}
		return BrokerageSchedule{}, fmt.Errorf("tca: rate card %q has no plan %q", card.Version, planID)
	}
	if sched, ok := card.Brokerage.Brokers[string(route)]; ok {
		return sched, nil
	}
	return BrokerageSchedule{}, fmt.Errorf("tca: rate card %q has no broker route %q", card.Version, route)
}

func computeBrokerage(sched BrokerageSchedule, seg Segment, notional decimal.Decimal) decimal.Decimal {
	perOrder, _ := decimal.FromFloat64(sched.PerOrder)
	if sched.PctCap > 0 && containsSegment(sched.PctCapSegments, seg) {
		pctAmt := mulFloat(notional, sched.PctCap)
		if pctAmt.LessThan(perOrder) {
			return pctAmt
		}
	}
	return perOrder
}

func containsSegment(list []string, seg Segment) bool {
	for _, s := range list {
		if Segment(s) == seg {
			return true
		}
	}
	return false
}

func mulFloat(d decimal.Decimal, rate float64) decimal.Decimal {
	if rate == 0 || d.IsZero() {
		return decimal.Zero
	}
	r, err := decimal.FromFloat64(rate)
	if err != nil {
		return decimal.Zero
	}
	return d.Mul(r)
}

// SettlementKind is how an option or future position ended without a closing
// trade.
type SettlementKind string

const (
	// SettleExercise: a long option held to expiry in the money.
	SettleExercise SettlementKind = "exercise"
	// SettleAssignment: a short option exercised against the position.
	SettleAssignment SettlementKind = "assignment"
	// SettleExpireWorthless: an option expired out of the money.
	SettleExpireWorthless SettlementKind = "expire_worthless"
	// SettleFuturesExpiry: a future held to expiry.
	SettleFuturesExpiry SettlementKind = "futures_expiry"
)

// Settlement is a position held to settlement.
type Settlement struct {
	Kind      SettlementKind `json:"kind"`
	Segment   Segment        `json:"segment"`
	Units     int            `json:"units"`
	Intrinsic float64        `json:"intrinsic"` // major units per unit at settlement
	Currency  string         `json:"currency,omitempty"`
}

// SettlementCharges are the charges a held-to-settlement position adds on top
// of its opening trade, per the rate card.
type SettlementCharges struct {
	Kind  SettlementKind `json:"kind"`
	Lines []ChargeLine   `json:"lines"`
	// TotalPaise is the sum of Lines in minor units.
	TotalPaise int64 `json:"total_paise"`
	// NotModelled lists charges the rate card has no rate for. They are not
	// 0: they are unknown, and the record says so.
	NotModelled []string `json:"not_modelled"`
}

// SettleCharges prices settlement. When a long option is exercised in the
// money, STT on intrinsic value (intrinsic * units * exercise_stt_rate) is
// applied. There is no exit trade, so no exit brokerage, sell-side STT, stamp
// duty, or exchange turnover charge arises from the rate card; unmodelled
// exercise/assignment brokerage and exchange exercise charges are explicitly
// reported in NotModelled.
func SettleCharges(pricer ChargePricer, s Settlement) SettlementCharges {
	out := SettlementCharges{
		Kind:        s.Kind,
		Lines:       []ChargeLine{},
		NotModelled: []string{"exercise_assignment_brokerage", "exchange_exercise_charges"},
	}
	if pricer == nil || s.Kind != SettleExercise || !isOptionSegment(s.Segment) || s.Units <= 0 || s.Intrinsic <= 0 {
		return out
	}
	rate := pricer.ExerciseSTTRate(s.Segment)
	if !rate.IsPositive() {
		return out
	}
	intrinsic, err := decimal.FromFloat64(s.Intrinsic)
	if err != nil {
		return out
	}
	dp := int32(CurrencyDecimals(s.Currency))
	sttDec := intrinsic.Mul(decimal.FromInt(int64(s.Units))).Mul(rate).Round(dp, decimal.ToNearestAway)
	minor := DecimalToMinor(sttDec, dp)
	if minor != 0 {
		out.Lines = append(out.Lines, ChargeLine{
			Code:        CodeSTT,
			Label:       "STT on exercise",
			Amount:      FromMinor(minor, s.Currency),
			AmountDec:   sttDec,
			AmountMinor: minor,
		})
		out.TotalPaise = minor
	}
	return out
}
