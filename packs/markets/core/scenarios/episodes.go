package scenarios

import (
	"fmt"
	"strings"

	"github.com/GeometerLabs/markets/core/pricing"
)

// BuiltInEpisodes returns classic global market stress templates spanning
// selloffs, intraday gaps, volatility crushes, multi-session grinds, and
// near-expiry gamma pinches. Templates are synthetic and market-neutral.
func BuiltInEpisodes() []Episode {
	return []Episode{
		{
			ID:          "sharp_selloff",
			Name:        "Sharp Selloff",
			Description: "Broad market drawdown paired with a sharp expansion in implied volatility over one session.",
			Regime:      "selloff",
			SpotMovePct: -10.0,
			VolShiftPct: 60.0,
			TimeDays:    1.0,
		},
		{
			ID:          "flash_drop",
			Name:        "Flash Drop",
			Description: "Sudden intraday gap lower with immediate implied volatility expansion and zero elapsed time.",
			Regime:      "flash",
			SpotMovePct: -6.0,
			VolShiftPct: 40.0,
			TimeDays:    0.0,
		},
		{
			ID:          "vol_crush_rally",
			Name:        "Volatility Crush Rally",
			Description: "Relief rally accompanied by sharp compression in implied volatility over one session.",
			Regime:      "vol_crush",
			SpotMovePct: 5.0,
			VolShiftPct: -30.0,
			TimeDays:    1.0,
		},
		{
			ID:          "slow_grind_down",
			Name:        "Slow Grind Down",
			Description: "Multi-session drift lower with moderate volatility expansion and five days of time decay.",
			Regime:      "grind",
			SpotMovePct: -8.0,
			VolShiftPct: 20.0,
			TimeDays:    5.0,
		},
		{
			ID:          "expiry_pinch",
			Name:        "Expiry Pinch",
			Description: "Near-expiry pullback with elevated gamma sensitivity and rising front-month volatility.",
			Regime:      "expiry",
			SpotMovePct: -3.0,
			VolShiftPct: 35.0,
			TimeDays:    1.0,
		},
	}
}

// RunEpisodes evaluates positions across the provided stress episodes.
// When episodes is empty, BuiltInEpisodes() is used.
func RunEpisodes(positions []Position, episodes []Episode) (EpisodeReport, error) {
	eps := episodes
	if len(eps) == 0 {
		eps = BuiltInEpisodes()
	} else {
		eps = append([]Episode(nil), eps...)
	}

	seen := make(map[string]bool, len(eps))
	for i, ep := range eps {
		id := strings.TrimSpace(ep.ID)
		if id == "" {
			return EpisodeReport{}, fmt.Errorf("scenarios: episode[%d] requires a non-empty id", i)
		}
		if seen[id] {
			return EpisodeReport{}, fmt.Errorf("scenarios: duplicate episode id %q", id)
		}
		seen[id] = true
		if !isFinite(ep.SpotMovePct) || !isFinite(ep.VolShiftPct) || !isFinite(ep.TimeDays) {
			return EpisodeReport{}, fmt.Errorf("scenarios: episode %q contains non-finite shock values", id)
		}
		if ep.TimeDays < 0 {
			return EpisodeReport{}, fmt.Errorf("scenarios: episode %q time_days must be non-negative", id)
		}
	}

	model := pricing.NewBlack76Model(0)
	book := prepareBook(positions, model)
	baseVal := resolveBaseValue(0, book)
	prov := buildProvenance(len(positions), book)

	report := EpisodeReport{
		BaseValue:  baseVal,
		Provenance: prov,
	}

	if len(book.legs) == 0 {
		report.ByUnderlying = buildUnderlyingSummaries(model, book, false, 0, 0, 0, false, 0, 0, 0)
		return report, nil
	}

	outcomes := make([]EpisodeOutcome, len(eps))
	worstIdx := 0
	bestIdx := 0

	for i, ep := range eps {
		var total float64
		for _, leg := range book.legs {
			total += legPnLAt(model, leg, ep.SpotMovePct, ep.VolShiftPct, ep.TimeDays)
		}
		outcomes[i] = EpisodeOutcome{
			Episode:     ep,
			PnL:         total,
			PnLPct:      pnlPct(total, baseVal),
			LossDrivers: buildLossDrivers(model, book.legs, ep.SpotMovePct, ep.VolShiftPct, ep.TimeDays, total),
		}
		if i > 0 {
			if outcomes[i].PnL < outcomes[worstIdx].PnL {
				worstIdx = i
			}
			if outcomes[i].PnL > outcomes[bestIdx].PnL {
				bestIdx = i
			}
		}
	}

	worst := outcomes[worstIdx]
	best := outcomes[bestIdx]
	report.Outcomes = outcomes
	report.WorstEpisode = &worst
	report.BestEpisode = &best
	report.ByUnderlying = buildUnderlyingSummaries(
		model, book,
		true, worst.Episode.SpotMovePct, worst.Episode.VolShiftPct, worst.Episode.TimeDays,
		true, best.Episode.SpotMovePct, best.Episode.VolShiftPct, best.Episode.TimeDays,
	)

	return report, nil
}

// DemoPortfolio returns a synthetic index and options book for zero-setup
// offline preview runs. All symbols and levels are synthetic.
func DemoPortfolio() []Position {
	return []Position{
		{
			Symbol:     "SYNTH_IDX",
			Underlying: "SYNTH_IDX",
			Currency:   "USD",
			Kind:       KindFuture,
			Qty:        1,
			EntryPrice: 22000,
			Spot:       22000,
			Rate:       0.05,
			LotSize:    10,
		},
		{
			Symbol:     "SYNTH_IDX_22000CE",
			Underlying: "SYNTH_IDX",
			Currency:   "USD",
			Kind:       KindOptionCall,
			Qty:        -2,
			EntryPrice: 310,
			Spot:       22000,
			Strike:     22000,
			ExpiryDays: 14,
			ImpliedVol: 0.18,
			Rate:       0.05,
			LotSize:    10,
		},
		{
			Symbol:     "SYNTH_IDX_21500PE",
			Underlying: "SYNTH_IDX",
			Currency:   "USD",
			Kind:       KindOptionPut,
			Qty:        -1,
			EntryPrice: 165,
			Spot:       22000,
			Strike:     21500,
			ExpiryDays: 14,
			ImpliedVol: 0.21,
			Rate:       0.05,
			LotSize:    10,
		},
	}
}
