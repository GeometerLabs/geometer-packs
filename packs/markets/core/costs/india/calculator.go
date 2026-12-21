// From fairstake/trader/pkg/charges/calculator.go, 5 Dec 2026; changes: rebuilt
// on exact core/decimal arithmetic, generalized from F&O-only structs to an
// ordered charge-line engine supporting NSE/BSE equity and F&O segments,
// effective-dated rate cards, IPFT, and single-leg break-even points/price.
//
// Purpose: Calculate itemized Indian transaction charges and break-even metrics
// for proposed or executed orders using dated venue rate cards and broker
// schedules.

package india

import (
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Leg is one priced leg of a proposed or filled order.
type Leg struct {
	Segment        Segment         `json:"segment"`
	InstrumentKind InstrumentKind  `json:"instrument_kind"`
	Product        Product         `json:"product,omitempty"`
	Side           Side            `json:"side"`
	Quantity       decimal.Decimal `json:"quantity"`
	Lots           int             `json:"lots,omitempty"`
	Price          decimal.Decimal `json:"price"`
}

// Request is the calculator input.
type Request struct {
	Legs []Leg `json:"legs"`
	// IncludeExit adds an estimated closing trip with each leg's side reversed
	// at its entry price.
	IncludeExit bool `json:"include_exit,omitempty"`
	// EstimatedSlippage is the caller's INR slippage estimate, added to charges
	// when computing total cost of trade and break-even figures.
	EstimatedSlippage decimal.Decimal `json:"estimated_slippage,omitzero"`
	// MaxProfit and MaxLoss are the structure's gross bounds in INR (both
	// positive). Nil or non-positive values yield a nil break-even probability.
	MaxProfit *decimal.Decimal `json:"max_profit,omitempty"`
	MaxLoss   *decimal.Decimal `json:"max_loss,omitempty"`
}

// ItemizedLine is one rounded charge component in the calculator output.
// Amount is authoritative (the unrounded entry + exit sum rounded once to the
// paisa); Entry and Exit are each rounded for display so they may differ from
// Amount by a paisa on half-paisa ties.
type ItemizedLine struct {
	Code   string          `json:"code"`
	Name   string          `json:"name"`
	Amount decimal.Decimal `json:"amount"`
	Entry  decimal.Decimal `json:"entry"`
	Exit   decimal.Decimal `json:"exit"`
}

// Result is the itemized charge breakdown and break-even analysis.
type Result struct {
	RateCardVersion      string           `json:"rate_card_version"`
	BrokerID             string           `json:"broker_id"`
	Currency             string           `json:"currency"`
	Lines                []ItemizedLine   `json:"lines"`
	Brokerage            decimal.Decimal  `json:"brokerage"`
	STT                  decimal.Decimal  `json:"stt"`
	ExchangeTxn          decimal.Decimal  `json:"exchange_txn"`
	SEBIFee              decimal.Decimal  `json:"sebi_fee"`
	IPFT                 decimal.Decimal  `json:"ipft"`
	StampDuty            decimal.Decimal  `json:"stamp_duty"`
	GST                  decimal.Decimal  `json:"gst"`
	EntryCharges         decimal.Decimal  `json:"entry_charges"`
	ExitCharges          decimal.Decimal  `json:"exit_charges"`
	Total                decimal.Decimal  `json:"total"`
	EstimatedSlippage    decimal.Decimal  `json:"estimated_slippage"`
	PremiumNet           decimal.Decimal  `json:"premium_net"`
	TotalCostOfTrade     decimal.Decimal  `json:"total_cost_of_trade"`
	MaxProfitAfterCosts  *decimal.Decimal `json:"max_profit_after_costs"`
	MaxLossAfterCosts    *decimal.Decimal `json:"max_loss_after_costs"`
	BreakevenProbability *decimal.Decimal `json:"breakeven_probability"`
	// BreakEvenPoints and BreakEvenPrice are populated for single-leg requests
	// (total cost of trade divided by quantity, and entry price adjusted in the
	// profitable direction). They are nil for multi-leg structures.
	BreakEvenPoints *decimal.Decimal `json:"break_even_points,omitempty"`
	BreakEvenPrice  *decimal.Decimal `json:"break_even_price,omitempty"`
}

// LineAmount returns the rounded amount for code, or zero if not present.
func (r *Result) LineAmount(code string) decimal.Decimal {
	for _, l := range r.Lines {
		if l.Code == code {
			return l.Amount
		}
	}
	return decimal.Zero
}

// Calculate prices req against the schedule in card that is effective at at,
// combined with broker's brokerage schedule.
//
// Rounding matches Fair's shared contract to the paisa:
//   - each line sums its unrounded entry and exit components and rounds once
//     half away from zero to ₹0.01;
//   - EntryCharges and ExitCharges each round their trip's unrounded sum once;
//   - Total is the sum of the rounded line amounts.
func Calculate(req Request, card *RateCard, broker *BrokerageSchedule, at time.Time) (*Result, error) {
	if card == nil {
		return nil, fmt.Errorf("%w: nil rate card", ErrInvalidSchedule)
	}
	if broker == nil {
		return nil, fmt.Errorf("%w: nil brokerage schedule", ErrInvalidSchedule)
	}
	sched, err := card.ScheduleAt(at)
	if err != nil {
		return nil, err
	}
	return CalculateWithSchedule(req, sched, broker)
}

// CalculateWithProfile prices req against card and a dated BrokerProfile at at,
// enforcing both the rate card's and the broker profile's effective dates.
func CalculateWithProfile(req Request, card *RateCard, profile *BrokerProfile, at time.Time) (*Result, error) {
	if profile == nil {
		return nil, fmt.Errorf("%w: nil broker profile", ErrInvalidSchedule)
	}
	if !profile.Contains(at) {
		return nil, fmt.Errorf("%w: broker profile %q not effective at %s", ErrEffectiveDate, profile.ID, istDateString(at))
	}
	sched := profile.Brokerage
	if sched.BrokerID == "" {
		sched.BrokerID = profile.ID
	}
	return Calculate(req, card, &sched, at)
}

// CalculateWithSchedule prices req against a resolved Schedule and
// BrokerageSchedule. Use Calculate or CalculateWithProfile when effective-date
// lookup is required.
func CalculateWithSchedule(req Request, sched *Schedule, broker *BrokerageSchedule) (*Result, error) {
	if sched == nil {
		return nil, fmt.Errorf("%w: nil schedule", ErrInvalidSchedule)
	}
	if broker == nil {
		return nil, fmt.Errorf("%w: nil brokerage schedule", ErrInvalidSchedule)
	}
	if len(req.Legs) == 0 {
		return nil, &ValidationError{Field: "legs", LegIndex: -1, Message: "at least one leg is required"}
	}
	if req.EstimatedSlippage.IsNegative() {
		return nil, &ValidationError{Field: "estimated_slippage", LegIndex: -1, Message: "must be non-negative"}
	}

	// Validate legs and collect the ordered set of charge line definitions
	// applicable to each leg.
	legLines := make([][]ChargeLine, len(req.Legs))
	lineOrder := []string{CodeBrokerage}
	lineNames := map[string]string{CodeBrokerage: "Brokerage"}
	seenCode := map[string]bool{CodeBrokerage: true}

	for i, leg := range req.Legs {
		if err := validateLeg(i, leg); err != nil {
			return nil, err
		}
		matched := matchingLines(sched.Lines, leg)
		if len(matched) == 0 {
			return nil, &ValidationError{
				Field:    "segment",
				LegIndex: i,
				Message:  fmt.Sprintf("no charge lines in schedule %q match segment %q kind %q product %q", sched.Version, leg.Segment, leg.InstrumentKind, leg.Product),
			}
		}
		legLines[i] = matched
		for _, cl := range matched {
			if !seenCode[cl.Code] {
				seenCode[cl.Code] = true
				lineOrder = append(lineOrder, cl.Code)
				lineNames[cl.Code] = cl.Name
			}
		}
	}

	entryAcc := make(map[string]decimal.Decimal, len(lineOrder))
	exitAcc := make(map[string]decimal.Decimal, len(lineOrder))
	var premiumNet decimal.Decimal

	for i, leg := range req.Legs {
		if err := addTrip(entryAcc, legLines[i], broker, leg, leg.Side, i); err != nil {
			return nil, err
		}
		if req.IncludeExit {
			if err := addTrip(exitAcc, legLines[i], broker, leg, leg.Side.Opposite(), i); err != nil {
				return nil, err
			}
		}
		turnover := leg.Price.Mul(leg.Quantity)
		if leg.Side == SideBuy {
			premiumNet = premiumNet.Add(turnover)
		} else {
			premiumNet = premiumNet.Sub(turnover)
		}
	}

	var entryRawSum, exitRawSum decimal.Decimal
	for _, code := range lineOrder {
		entryRawSum = entryRawSum.Add(entryAcc[code])
		exitRawSum = exitRawSum.Add(exitAcc[code])
	}

	res := &Result{
		RateCardVersion:   sched.Version,
		BrokerID:          broker.BrokerID,
		Currency:          sched.Currency,
		Lines:             make([]ItemizedLine, len(lineOrder)),
		EntryCharges:      RoundPaisa(entryRawSum),
		ExitCharges:       RoundPaisa(exitRawSum),
		EstimatedSlippage: RoundPaisa(req.EstimatedSlippage),
		PremiumNet:        RoundPaisa(premiumNet),
	}

	var total decimal.Decimal
	for i, code := range lineOrder {
		eRaw := entryAcc[code]
		xRaw := exitAcc[code]
		amt := RoundPaisa(eRaw.Add(xRaw))
		res.Lines[i] = ItemizedLine{
			Code:   code,
			Name:   lineNames[code],
			Amount: amt,
			Entry:  RoundPaisa(eRaw),
			Exit:   RoundPaisa(xRaw),
		}
		total = total.Add(amt)
		switch code {
		case CodeBrokerage:
			res.Brokerage = amt
		case CodeSTT:
			res.STT = amt
		case CodeExchangeTxn:
			res.ExchangeTxn = amt
		case CodeSEBIFee:
			res.SEBIFee = amt
		case CodeIPFT:
			res.IPFT = amt
		case CodeStampDuty:
			res.StampDuty = amt
		case CodeGST:
			res.GST = amt
		}
	}
	res.Total = RoundPaisa(total)

	cost := res.Total.Add(res.EstimatedSlippage)
	res.TotalCostOfTrade = RoundPaisa(cost)

	w, wOK := positiveBound(req.MaxProfit)
	l, lOK := positiveBound(req.MaxLoss)
	if wOK {
		v := RoundPaisa(w.Sub(cost))
		res.MaxProfitAfterCosts = &v
	}
	if lOK {
		v := RoundPaisa(l.Add(cost))
		res.MaxLossAfterCosts = &v
	}
	if wOK && lOK {
		p, err := l.Add(cost).Quo(w.Add(l), 4, decimal.ToNearestAway)
		if err == nil {
			if p.IsNegative() {
				p = decimal.Zero
			} else if one := decimal.FromInt(1); p.GreaterThan(one) {
				p = one
			}
			res.BreakevenProbability = &p
		}
	}

	if len(req.Legs) == 1 {
		leg := req.Legs[0]
		pts, err := res.TotalCostOfTrade.Quo(leg.Quantity, 4, decimal.ToNearestAway)
		if err == nil {
			res.BreakEvenPoints = &pts
			var px decimal.Decimal
			if leg.Side == SideBuy {
				px = leg.Price.Add(pts)
			} else {
				px = leg.Price.Sub(pts)
			}
			res.BreakEvenPrice = &px
		}
	}

	return res, nil
}

func validateLeg(i int, leg Leg) error {
	if !leg.Segment.Valid() {
		return &ValidationError{Field: "segment", LegIndex: i, Message: fmt.Sprintf("unsupported segment %q", leg.Segment)}
	}
	if !leg.InstrumentKind.Valid() {
		return &ValidationError{Field: "instrument_kind", LegIndex: i, Message: fmt.Sprintf("unsupported instrument_kind %q", leg.InstrumentKind)}
	}
	if leg.Product != "" && !leg.Product.Valid() {
		return &ValidationError{Field: "product", LegIndex: i, Message: fmt.Sprintf("unsupported product %q", leg.Product)}
	}
	if !leg.Side.ValidTradeSide() {
		return &ValidationError{Field: "side", LegIndex: i, Message: fmt.Sprintf("unknown side %q", leg.Side)}
	}
	if !leg.Quantity.IsPositive() {
		return &ValidationError{Field: "quantity", LegIndex: i, Message: "must be positive"}
	}
	if leg.Lots < 0 {
		return &ValidationError{Field: "lots", LegIndex: i, Message: "must be non-negative"}
	}
	if leg.Price.IsNegative() {
		return &ValidationError{Field: "price", LegIndex: i, Message: "must be non-negative"}
	}
	return nil
}

func matchingLines(lines []ChargeLine, leg Leg) []ChargeLine {
	var out []ChargeLine
	for _, cl := range lines {
		if cl.matchesInstrument(leg) {
			out = append(out, cl)
		}
	}
	return out
}

// addTrip computes and accumulates one executed order leg's unrounded charges.
// Non-dependent lines run first so BasisBrokeragePlusTxn (GST) sees brokerage
// plus every taxable transaction charge computed for this leg and trip.
func addTrip(acc map[string]decimal.Decimal, lines []ChargeLine, broker *BrokerageSchedule, leg Leg, side Side, legIndex int) error {
	turnover := leg.Price.Mul(leg.Quantity)
	bk, err := broker.BrokerageFor(leg, turnover)
	if err != nil {
		if ve, ok := err.(*ValidationError); ok {
			ve.LegIndex = legIndex
		}
		return err
	}

	tripPerCode := make(map[string]decimal.Decimal, len(lines)+1)
	tripPerCode[CodeBrokerage] = bk
	acc[CodeBrokerage] = acc[CodeBrokerage].Add(bk)

	taxableBase := bk
	var dependent []ChargeLine

	for _, cl := range lines {
		if !cl.matchesSide(side) {
			continue
		}
		if cl.Basis == BasisBrokeragePlusTxn {
			dependent = append(dependent, cl)
			continue
		}
		var amt decimal.Decimal
		switch cl.Basis {
		case BasisTurnover, BasisPremium:
			amt = turnover.Mul(cl.Rate)
		case BasisFlatPerOrder:
			amt = cl.Rate
		case BasisFlatPerLot:
			if leg.Lots <= 0 {
				return &ValidationError{Field: "lots", LegIndex: legIndex, Message: fmt.Sprintf("must be positive for %s (%s)", cl.Code, cl.Basis)}
			}
			amt = cl.Rate.Mul(decimal.FromInt(int64(leg.Lots)))
		default:
			return fmt.Errorf("%w: unsupported basis %q", ErrInvalidSchedule, cl.Basis)
		}
		amt = cl.clamp(amt)
		tripPerCode[cl.Code] = tripPerCode[cl.Code].Add(amt)
		acc[cl.Code] = acc[cl.Code].Add(amt)
		if cl.isTaxable() {
			taxableBase = taxableBase.Add(amt)
		}
	}

	for _, cl := range dependent {
		base := taxableBase
		if len(cl.BaseLines) > 0 {
			base = decimal.Zero
			for code, val := range tripPerCode {
				if slices.Contains(cl.BaseLines, code) {
					base = base.Add(val)
				}
			}
		}
		amt := cl.clamp(base.Mul(cl.Rate))
		tripPerCode[cl.Code] = tripPerCode[cl.Code].Add(amt)
		acc[cl.Code] = acc[cl.Code].Add(amt)
	}

	return nil
}

func positiveBound(p *decimal.Decimal) (decimal.Decimal, bool) {
	if p == nil || !p.IsPositive() {
		return decimal.Zero, false
	}
	return *p, true
}
