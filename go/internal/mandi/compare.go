package mandi

import (
	"fmt"
	"time"
)

// CostDeductions holds the farmer's per-quintal (or total lot) costs to sell at the mandi.
type CostDeductions struct {
	TransportPerQuintalInr     float64 `json:"transport_per_quintal_inr"`
	TransportTotalInr          float64 `json:"transport_total_inr,omitempty"`
	LoadingHamaliPerQuintalInr float64 `json:"loading_hamali_per_quintal_inr"`
	CommissionPct              float64 `json:"commission_pct"`
	OtherChargesPerQuintalInr  float64 `json:"other_charges_per_quintal_inr,omitempty"`
}

// CompareRequest specifies inputs for deterministic net-in-hand comparison.
type CompareRequest struct {
	Quote                    MandiQuote     `json:"quote"`
	Deductions               CostDeductions `json:"deductions"`
	QuantityQuintals         float64        `json:"quantity_quintals"`
	LocalTraderOfferInr      *float64       `json:"local_trader_offer_inr,omitempty"`
	BreakEvenPerQuintalInr   *float64       `json:"break_even_per_quintal_inr,omitempty"`
}

// NetPriceComparison is the deterministic Go calculation comparing net rupees in hand
// at the official mandi against a local trader's offer and the farmer's break-even cost.
type NetPriceComparison struct {
	// Mandatory source/date attribution
	Source     string `json:"source"`
	MandiName  string `json:"mandi_name"`
	Crop       string `json:"crop"`
	Grade      string `json:"grade"`
	Unit       string `json:"unit"`
	QuoteDate  string `json:"quote_date"`
	Disclaimer string `json:"disclaimer"`

	// Deterministic per-quintal breakdown
	QuantityQuintals          float64 `json:"quantity_quintals"`
	GrossModalRateInr         float64 `json:"gross_modal_rate_inr"`
	TransportPerQuintalInr    float64 `json:"transport_per_quintal_inr"`
	HamaliPerQuintalInr       float64 `json:"hamali_per_quintal_inr"`
	CommissionPct             float64 `json:"commission_pct"`
	CommissionPerQuintalInr   float64 `json:"commission_per_quintal_inr"`
	OtherChargesPerQuintalInr float64 `json:"other_charges_per_quintal_inr"`
	TotalDeductionsInr        float64 `json:"total_deductions_inr"`
	MandiNetPerQuintalInr     float64 `json:"mandi_net_per_quintal_inr"`
	MandiNetTotalInr          float64 `json:"mandi_net_total_inr"`

	// Local trader side-by-side comparison
	LocalTraderOfferInr      *float64 `json:"local_trader_offer_inr,omitempty"`
	LocalTraderTotalInr      *float64 `json:"local_trader_total_inr,omitempty"`
	MandiVsTraderPerQuintal  *float64 `json:"mandi_vs_trader_per_quintal,omitempty"`
	MandiVsTraderTotalInr    *float64 `json:"mandi_vs_trader_total_inr,omitempty"`
	BetterOption             string   `json:"better_option,omitempty"` // mandi | local_trader | equal

	// Break-even checks & warnings
	BreakEvenPerQuintalInr   *float64 `json:"break_even_per_quintal_inr,omitempty"`
	MandiBelowBreakEven      bool     `json:"mandi_below_break_even"`
	MandiMarginPerQuintal    *float64 `json:"mandi_margin_per_quintal,omitempty"`
	TraderBelowBreakEven     bool     `json:"trader_below_break_even"`
	TraderMarginPerQuintal   *float64 `json:"trader_margin_per_quintal,omitempty"`
	Warnings                 []string `json:"warnings"`
	SummaryText              string   `json:"summary_text"`
}

// CompareNetPrice runs deterministic Go arithmetic (never LLM math) to subtract transport,
// loading/hamali, and mandi commission % from the dated official modal rate and compare
// side-by-side against a local trader's offer and the farmer's break-even cost.
func CompareNetPrice(req CompareRequest) (NetPriceComparison, error) {
	q, err := validateQuote(req.Quote)
	if err != nil {
		return NetPriceComparison{}, err
	}
	if req.Deductions.TransportPerQuintalInr < 0 || req.Deductions.TransportTotalInr < 0 ||
		req.Deductions.LoadingHamaliPerQuintalInr < 0 || req.Deductions.CommissionPct < 0 ||
		req.Deductions.CommissionPct > 100 || req.Deductions.OtherChargesPerQuintalInr < 0 {
		return NetPriceComparison{}, fmt.Errorf("%w: deductions cannot be negative (and commission_pct must be 0..100)", ErrInvalidInput)
	}
	qty := req.QuantityQuintals
	if qty <= 0 {
		qty = 1
	}
	qty = round2(qty)

	transport := req.Deductions.TransportPerQuintalInr
	if transport == 0 && req.Deductions.TransportTotalInr > 0 {
		transport = req.Deductions.TransportTotalInr / qty
	}
	transport = round2(transport)
	hamali := round2(req.Deductions.LoadingHamaliPerQuintalInr)
	other := round2(req.Deductions.OtherChargesPerQuintalInr)
	commission := round2(q.ModalRateInr * (req.Deductions.CommissionPct / 100.0))
	totalDeductions := round2(transport + hamali + commission + other)
	mandiNet := round2(q.ModalRateInr - totalDeductions)
	mandiNetTotal := round2(mandiNet * qty)

	out := NetPriceComparison{
		Source:                    q.Source,
		MandiName:                 q.MandiName,
		Crop:                      q.Crop,
		Grade:                     q.Grade,
		Unit:                      q.Unit,
		QuoteDate:                 q.QuoteDate,
		Disclaimer:                RateDisclaimer,
		QuantityQuintals:          qty,
		GrossModalRateInr:         q.ModalRateInr,
		TransportPerQuintalInr:    transport,
		HamaliPerQuintalInr:       hamali,
		CommissionPct:             round2(req.Deductions.CommissionPct),
		CommissionPerQuintalInr:   commission,
		OtherChargesPerQuintalInr: other,
		TotalDeductionsInr:        totalDeductions,
		MandiNetPerQuintalInr:     mandiNet,
		MandiNetTotalInr:          mandiNetTotal,
		Warnings:                  []string{},
	}

	if req.LocalTraderOfferInr != nil {
		offer := round2(*req.LocalTraderOfferInr)
		if offer <= 0 {
			return NetPriceComparison{}, fmt.Errorf("%w: local_trader_offer_inr must be > 0", ErrInvalidInput)
		}
		offerTotal := round2(offer * qty)
		diff := round2(mandiNet - offer)
		diffTotal := round2(mandiNetTotal - offerTotal)
		out.LocalTraderOfferInr = &offer
		out.LocalTraderTotalInr = &offerTotal
		out.MandiVsTraderPerQuintal = &diff
		out.MandiVsTraderTotalInr = &diffTotal
		switch {
		case diff > 0:
			out.BetterOption = "mandi"
		case diff < 0:
			out.BetterOption = "local_trader"
		default:
			out.BetterOption = "equal"
		}
	}

	if req.BreakEvenPerQuintalInr != nil {
		be := round2(*req.BreakEvenPerQuintalInr)
		out.BreakEvenPerQuintalInr = &be
		mMargin := round2(mandiNet - be)
		out.MandiMarginPerQuintal = &mMargin
		if mandiNet < be {
			out.MandiBelowBreakEven = true
			out.Warnings = append(out.Warnings, fmt.Sprintf(
				"WARNING: Estimated mandi net in hand (₹%.2f/%s) is BELOW your break-even cost (₹%.2f/%s) by ₹%.2f/%s.",
				mandiNet, q.Unit, be, q.Unit, round2(be-mandiNet), q.Unit,
			))
		}
		if out.LocalTraderOfferInr != nil {
			tMargin := round2(*out.LocalTraderOfferInr - be)
			out.TraderMarginPerQuintal = &tMargin
			if *out.LocalTraderOfferInr < be {
				out.TraderBelowBreakEven = true
				out.Warnings = append(out.Warnings, fmt.Sprintf(
					"BELOW BREAK-EVEN: Local trader offer (₹%.2f/%s) is BELOW your break-even cost (₹%.2f/%s) by ₹%.2f/%s.",
					*out.LocalTraderOfferInr, q.Unit, be, q.Unit, round2(be-*out.LocalTraderOfferInr), q.Unit,
				))
			}
		}
	}

	summary := fmt.Sprintf(
		"%s (%s) at %s | Source: %s | Quote date: %s | Unit: %s\n"+
			"Modal rate: ₹%.2f | Deductions: ₹%.2f (transport ₹%.2f + hamali ₹%.2f + commission %.1f%% ₹%.2f)\n"+
			"Estimated mandi net in hand: ₹%.2f/%s (₹%.2f for %.2f %s)",
		q.Crop, q.Grade, q.MandiName, q.Source, q.QuoteDate, q.Unit,
		q.ModalRateInr, totalDeductions, transport, hamali, out.CommissionPct, commission,
		mandiNet, q.Unit, mandiNetTotal, qty, q.Unit,
	)
	if out.LocalTraderOfferInr != nil {
		summary += fmt.Sprintf("\nLocal trader offer: ₹%.2f/%s | Difference (mandi - trader): ₹%.2f/%s",
			*out.LocalTraderOfferInr, q.Unit, *out.MandiVsTraderPerQuintal, q.Unit)
	}
	if out.BreakEvenPerQuintalInr != nil {
		summary += fmt.Sprintf("\nYour break-even cost: ₹%.2f/%s", *out.BreakEvenPerQuintalInr, q.Unit)
	}
	for _, w := range out.Warnings {
		summary += "\n" + w
	}
	summary += "\nNote: " + RateDisclaimer
	out.SummaryText = summary
	return out, nil
}

// SendDailyRateAlert looks up a fresh official quote and records a daily alert for farmerID.
// Hard invariants:
//   - If farmerID sent STOP, halts immediately and writes zero alerts (returns ErrStopped).
//   - If the official feed is missing or stale (>48h), refuses to send a guessed quote.
//   - Output always carries source, mandi_name, crop/grade, unit, quote_date, and RateDisclaimer.
func (s *Store) SendDailyRateAlert(farmerID string, feed *Feed, crop, mandiName, grade string, deductions CostDeductions, now time.Time) (AlertRecord, NetPriceComparison, error) {
	farmerID = normalizeID(farmerID)
	if farmerID == "" {
		return AlertRecord{}, NetPriceComparison{}, ErrInvalidInput
	}
	stopped, err := s.IsStopped(farmerID)
	if err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}
	if stopped {
		return AlertRecord{}, NetPriceComparison{}, ErrStopped
	}

	q, err := feed.LookupFreshQuote(crop, mandiName, grade, now, s.Settings.MaxFeedAgeHours)
	if err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}
	cmp, err := CompareNetPrice(CompareRequest{
		Quote:            q,
		Deductions:       deductions,
		QuantityQuintals: 1,
	})
	if err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}

	nowMs := now.UTC().UnixMilli()
	body := cmp.SummaryText + "\nReply STOP to end daily rate alerts."

	tx, err := s.db.Begin()
	if err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := ensureFarmerTx(tx, farmerID, nowMs); err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}
	res, err := tx.Exec(
		`INSERT INTO alerts_log (farmer_id, kind, body, created_at_ms) VALUES (?, 'daily_rate_alert', ?, ?)`,
		farmerID, body, nowMs,
	)
	if err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}
	if err := tx.Commit(); err != nil {
		return AlertRecord{}, NetPriceComparison{}, err
	}
	id, _ := res.LastInsertId()
	return AlertRecord{
		ID:          id,
		FarmerID:    farmerID,
		Kind:        "daily_rate_alert",
		Body:        body,
		CreatedAtMs: nowMs,
	}, cmp, nil
}
