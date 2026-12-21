package scenarios

import (
	"math"
	"reflect"
	"testing"

	"github.com/GeometerLabs/markets/core/pricing"
)

func almostEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestRunShockGrid_LinearEquityAndFuture(t *testing.T) {
	positions := []Position{
		{
			Symbol:     "ACME",
			Underlying: "ACME",
			Currency:   "USD",
			Kind:       KindEquity,
			Qty:        100, // default LotSize = 1
			Spot:       50,
		},
		{
			Symbol:     "INDX_FUT",
			Underlying: "INDX",
			Currency:   "USD",
			Kind:       KindFuture,
			Qty:        -2,
			Spot:       1000,
			LotSize:    10,
		},
	}

	resp, err := RunShockGrid(ShockRequest{
		Positions:    positions,
		SpotMovesPct: []float64{-10, 0, 10},
		VolShiftsPct: []float64{-20, 0, 40},
		TimeDays:     0,
	})
	if err != nil {
		t.Fatalf("RunShockGrid error: %v", err)
	}

	if resp.Provenance.TotalLegs != 2 || resp.Provenance.PricedLegs != 2 || resp.Provenance.Partial {
		t.Fatalf("unexpected provenance: %+v", resp.Provenance)
	}
	if resp.Provenance.Kind != ProvenanceKindSimulation || resp.Provenance.PricingModel != PricingModelBlack76 {
		t.Fatalf("unexpected provenance metadata: %+v", resp.Provenance)
	}

	// BaseValue = |100|*1*50 + |-2|*10*1000 = 5000 + 20000 = 25000.
	if !almostEqual(resp.BaseValue, 25000, 1e-9) {
		t.Fatalf("BaseValue = %v, want 25000", resp.BaseValue)
	}

	// Linear legs are invariant to vol shifts:
	// Spot -10%: ACME = 100*(-5) = -500; INDX_FUT = -20*(-100) = +2000; total = +1500.
	// Spot   0%: total = 0.
	// Spot +10%: ACME = +500; INDX_FUT = -2000; total = -1500.
	wantByRow := []float64{1500, 0, -1500}
	for i, want := range wantByRow {
		for j := range resp.VolShiftsPct {
			cell := resp.Grid[i][j]
			if !almostEqual(cell.PnL, want, 1e-9) {
				t.Errorf("Grid[%d][%d].PnL = %v, want %v", i, j, cell.PnL, want)
			}
			wantPct := (want / 25000.0) * 100.0
			if !almostEqual(cell.PnLPct, wantPct, 1e-9) {
				t.Errorf("Grid[%d][%d].PnLPct = %v, want %v", i, j, cell.PnLPct, wantPct)
			}
		}
	}

	if resp.WorstCase == nil || !almostEqual(resp.WorstCase.PnL, -1500, 1e-9) || resp.WorstCase.SpotMovePct != 10 {
		t.Fatalf("WorstCase = %+v, want PnL -1500 at +10%% spot", resp.WorstCase)
	}
	if resp.BestCase == nil || !almostEqual(resp.BestCase.PnL, 1500, 1e-9) || resp.BestCase.SpotMovePct != -10 {
		t.Fatalf("BestCase = %+v, want PnL +1500 at -10%% spot", resp.BestCase)
	}

	// Loss drivers at worst case (+10% spot): INDX_FUT (-2000) first, ACME (+500) second.
	if len(resp.LossDrivers) != 2 {
		t.Fatalf("len(LossDrivers) = %d, want 2", len(resp.LossDrivers))
	}
	if resp.LossDrivers[0].Symbol != "INDX_FUT" || !almostEqual(resp.LossDrivers[0].PnL, -2000, 1e-9) {
		t.Errorf("LossDrivers[0] = %+v, want INDX_FUT -2000", resp.LossDrivers[0])
	}
	if resp.LossDrivers[1].Symbol != "ACME" || !almostEqual(resp.LossDrivers[1].PnL, 500, 1e-9) {
		t.Errorf("LossDrivers[1] = %+v, want ACME +500", resp.LossDrivers[1])
	}
	// SharePct reconciles to 100%.
	sumShare := resp.LossDrivers[0].SharePct + resp.LossDrivers[1].SharePct
	if !almostEqual(sumShare, 100.0, 1e-9) {
		t.Errorf("sum of LossDrivers.SharePct = %v, want 100", sumShare)
	}
}

func TestRunShockGrid_OptionsBlack76AndSyntheticForwardParity(t *testing.T) {
	// With Rate = 0, a long CE + short PE at the same strike, expiry, and IV
	// replicates a long forward across EVERY spot and volatility shock by Black-76 put-call parity!
	spot := 1000.0
	strike := 1000.0
	expiryDays := 30.0
	iv := 0.25
	lotSize := 10.0

	syntheticForward := []Position{
		{
			Symbol: "SYN_1000CE", Underlying: "SYN", Kind: "call", // also tests shorthand alias
			Qty: 1, Spot: spot, Strike: strike, ExpiryDays: expiryDays, ImpliedVol: iv, Rate: 0, LotSize: lotSize,
		},
		{
			Symbol: "SYN_1000PE", Underlying: "SYN", Kind: "put",
			Qty: -1, Spot: spot, Strike: strike, ExpiryDays: expiryDays, ImpliedVol: iv, Rate: 0, LotSize: lotSize,
		},
	}

	resp, err := RunShockGrid(ShockRequest{
		Positions:    syntheticForward,
		SpotMovesPct: []float64{-15, -5, 0, 5, 15},
		VolShiftsPct: []float64{-40, 0, 60},
		TimeDays:     5,
	})
	if err != nil {
		t.Fatalf("RunShockGrid error: %v", err)
	}

	for i, sm := range resp.SpotMovesPct {
		expectedForwardPnL := lotSize * spot * (sm / 100.0)
		for j := range resp.VolShiftsPct {
			got := resp.Grid[i][j].PnL
			if !almostEqual(got, expectedForwardPnL, 1e-7) {
				t.Errorf("parity mismatch at spot=%v%% vol=%v%%: got %v, want %v",
					sm, resp.VolShiftsPct[j], got, expectedForwardPnL)
			}
		}
	}

	// Verify single option repricing matches core/pricing.Black76Model directly.
	model := pricing.NewBlack76Model(0)
	opt := Position{
		Symbol: "OPT_PE", Underlying: "SYN", Kind: KindOptionPut,
		Qty: 2, Spot: 22000, Strike: 21500, ExpiryDays: 14, ImpliedVol: 0.20, Rate: 0.05, LotSize: 25,
	}
	optResp, err := RunShockGrid(ShockRequest{
		Positions:    []Position{opt},
		SpotMovesPct: []float64{-10, 0},
		VolShiftsPct: []float64{0, 50},
		TimeDays:     2,
	})
	if err != nil {
		t.Fatalf("RunShockGrid option error: %v", err)
	}
	baseP := model.Price(pricing.Black76Params{
		FuturesPrice: 22000, Strike: 21500, TimeToExpiry: 14.0 / 365.0, Volatility: 0.20, RiskFreeRate: 0.05, IsCall: false,
	})
	shockP := model.Price(pricing.Black76Params{
		FuturesPrice: 19800, Strike: 21500, TimeToExpiry: 12.0 / 365.0, Volatility: 0.30, RiskFreeRate: 0.05, IsCall: false,
	})
	wantPnL := 2 * 25 * (shockP - baseP)
	gotPnL := optResp.Grid[0][1].PnL
	if !almostEqual(gotPnL, wantPnL, 1e-9) {
		t.Errorf("option shock PnL = %v, want %v", gotPnL, wantPnL)
	}
}

func TestRunShockGrid_TimeDecayPastExpiryIntrinsic(t *testing.T) {
	pos := Position{
		Symbol: "NEAR_CE", Underlying: "IDX", Kind: KindOptionCall,
		Qty: 1, Spot: 100, Strike: 105, ExpiryDays: 3, ImpliedVol: 0.30, Rate: 0.0, LotSize: 1,
	}
	resp, err := RunShockGrid(ShockRequest{
		Positions:    []Position{pos},
		SpotMovesPct: []float64{0, 10}, // 100 (OTM -> 0 intrinsic), 110 (ITM -> 5 intrinsic)
		VolShiftsPct: []float64{0, 80}, // vol shift irrelevant at expiry!
		TimeDays:     5,                // past ExpiryDays (3)
	})
	if err != nil {
		t.Fatalf("RunShockGrid error: %v", err)
	}

	model := pricing.NewBlack76Model(0)
	baseP := model.Price(pricing.Black76Params{
		FuturesPrice: 100, Strike: 105, TimeToExpiry: 3.0 / 365.0, Volatility: 0.30, IsCall: true,
	})

	// At spot 100 (OTM at expiry), shocked price = 0 => PnL = -baseP regardless of vol.
	if !almostEqual(resp.Grid[0][0].PnL, -baseP, 1e-9) || !almostEqual(resp.Grid[0][1].PnL, -baseP, 1e-9) {
		t.Errorf("OTM at expiry PnL = (%v, %v), want %v", resp.Grid[0][0].PnL, resp.Grid[0][1].PnL, -baseP)
	}
	// At spot 110 (ITM at expiry), shocked price = 5 => PnL = 5 - baseP regardless of vol.
	if !almostEqual(resp.Grid[1][0].PnL, 5-baseP, 1e-9) || !almostEqual(resp.Grid[1][1].PnL, 5-baseP, 1e-9) {
		t.Errorf("ITM at expiry PnL = (%v, %v), want %v", resp.Grid[1][0].PnL, resp.Grid[1][1].PnL, 5-baseP)
	}
}

func TestProvenance_NeverSilentlyDropsLegs(t *testing.T) {
	positions := []Position{
		{Symbol: "GOOD_EQ", Underlying: "ALPHA", Currency: "USD", Kind: KindEquity, Qty: 10, Spot: 100},
		{Symbol: "NO_SPOT", Underlying: "ALPHA", Currency: "USD", Kind: KindEquity, Qty: 10, Spot: 0},
		{Symbol: "NO_IV", Underlying: "BETA", Currency: "EUR", Kind: KindOptionCall, Qty: 1, Spot: 100, Strike: 105, ExpiryDays: 10, ImpliedVol: 0},
		{Symbol: "NO_STRIKE", Underlying: "BETA", Currency: "EUR", Kind: KindOptionPut, Qty: 1, Spot: 100, Strike: 0, ExpiryDays: 10, ImpliedVol: 0.2},
		{Symbol: "EXPIRED", Underlying: "BETA", Currency: "EUR", Kind: KindOptionCall, Qty: 1, Spot: 100, Strike: 100, ExpiryDays: 0, ImpliedVol: 0.2},
		{Symbol: "BAD_KIND", Underlying: "GAMMA", Currency: "USD", Kind: PositionKind("variance_swap"), Qty: 1, Spot: 100},
		{Symbol: "ZERO_QTY", Underlying: "GAMMA", Currency: "USD", Kind: KindFuture, Qty: 0, Spot: 100},
		{Symbol: "NAN_SPOT", Underlying: "GAMMA", Currency: "USD", Kind: KindEquity, Qty: 5, Spot: math.NaN()},
	}

	resp, err := RunShockGrid(ShockRequest{Positions: positions})
	if err != nil {
		t.Fatalf("RunShockGrid error: %v", err)
	}

	if resp.Provenance.TotalLegs != len(positions) {
		t.Fatalf("TotalLegs = %d, want %d", resp.Provenance.TotalLegs, len(positions))
	}
	if resp.Provenance.PricedLegs != 1 {
		t.Fatalf("PricedLegs = %d, want 1", resp.Provenance.PricedLegs)
	}
	if !resp.Provenance.Partial {
		t.Fatalf("Partial = false, want true")
	}
	if len(resp.Provenance.Unpriced) != 7 {
		t.Fatalf("len(Unpriced) = %d, want 7", len(resp.Provenance.Unpriced))
	}

	wantReasons := map[string]string{
		"NO_SPOT":   ReasonMissingSpot,
		"NO_IV":     ReasonMissingIV,
		"NO_STRIKE": ReasonMissingStrike,
		"EXPIRED":   ReasonExpiredOption,
		"BAD_KIND":  ReasonUnsupportedKind,
		"ZERO_QTY":  ReasonZeroQuantity,
		"NAN_SPOT":  ReasonInvalidNumber,
	}
	for _, u := range resp.Provenance.Unpriced {
		if want := wantReasons[u.Symbol]; u.Reason != want {
			t.Errorf("unpriced %s: got reason %q, want %q", u.Symbol, u.Reason, want)
		}
	}

	// Verify ByUnderlying statuses: ALPHA=partial, BETA=unpriced, GAMMA=unpriced.
	if len(resp.ByUnderlying) != 3 {
		t.Fatalf("len(ByUnderlying) = %d, want 3", len(resp.ByUnderlying))
	}
	statusByUnder := map[string]string{}
	totalAcrossUnder := 0
	for _, u := range resp.ByUnderlying {
		statusByUnder[u.Underlying] = u.Status
		totalAcrossUnder += u.TotalLegs
	}
	if totalAcrossUnder != len(positions) {
		t.Errorf("sum of ByUnderlying.TotalLegs = %d, want %d", totalAcrossUnder, len(positions))
	}
	if statusByUnder["ALPHA"] != StatusPartial || statusByUnder["BETA"] != StatusUnpriced || statusByUnder["GAMMA"] != StatusUnpriced {
		t.Errorf("unexpected underlying statuses: %+v", statusByUnder)
	}
}

func TestAllUnpricedAndEmptyPortfolio(t *testing.T) {
	// Empty portfolio
	emptyResp, err := RunShockGrid(ShockRequest{})
	if err != nil {
		t.Fatalf("empty RunShockGrid error: %v", err)
	}
	if emptyResp.WorstCase != nil || emptyResp.BestCase != nil || len(emptyResp.Grid) != 0 {
		t.Errorf("empty portfolio should have nil extremes and empty grid: %+v", emptyResp)
	}

	// All-unpriced portfolio
	unpriced := []Position{
		{Symbol: "BROKEN_OPT", Underlying: "XYZ", Kind: KindOptionPut, Qty: -1, Spot: 100, Strike: 95, ExpiryDays: 7, ImpliedVol: 0},
	}
	resp, err := RunShockGrid(ShockRequest{Positions: unpriced})
	if err != nil {
		t.Fatalf("unpriced RunShockGrid error: %v", err)
	}
	if resp.WorstCase != nil || resp.BestCase != nil || len(resp.Grid) != 0 {
		t.Errorf("all-unpriced portfolio must not fabricate a zero grid: %+v", resp)
	}
	if !resp.Provenance.Partial || resp.Provenance.PricedLegs != 0 || resp.Provenance.TotalLegs != 1 {
		t.Errorf("unexpected provenance: %+v", resp.Provenance)
	}
	if len(resp.ByUnderlying) != 1 || resp.ByUnderlying[0].Status != StatusUnpriced {
		t.Errorf("unexpected ByUnderlying: %+v", resp.ByUnderlying)
	}

	epRep, err := RunEpisodes(unpriced, nil)
	if err != nil {
		t.Fatalf("unpriced RunEpisodes error: %v", err)
	}
	if epRep.WorstEpisode != nil || epRep.BestEpisode != nil || len(epRep.Outcomes) != 0 {
		t.Errorf("all-unpriced episode report should have no outcomes: %+v", epRep)
	}
	if len(epRep.Provenance.Unpriced) != 1 || epRep.Provenance.Unpriced[0].Reason != ReasonMissingIV {
		t.Errorf("unexpected episode provenance: %+v", epRep.Provenance)
	}
}

func TestBuiltInEpisodesAndDemoPortfolio(t *testing.T) {
	eps := BuiltInEpisodes()
	if len(eps) != 5 {
		t.Fatalf("len(BuiltInEpisodes) = %d, want 5", len(eps))
	}
	wantIDs := []string{"sharp_selloff", "flash_drop", "vol_crush_rally", "slow_grind_down", "expiry_pinch"}
	for i, id := range wantIDs {
		if eps[i].ID != id {
			t.Errorf("episode[%d].ID = %q, want %q", i, eps[i].ID, id)
		}
		if eps[i].Name == "" || eps[i].Description == "" {
			t.Errorf("episode %q missing name or description", id)
		}
	}

	demo := DemoPortfolio()
	if len(demo) != 3 {
		t.Fatalf("len(DemoPortfolio) = %d, want 3", len(demo))
	}
	wantSyms := []string{"SYNTH_IDX", "SYNTH_IDX_22000CE", "SYNTH_IDX_21500PE"}
	for i, sym := range wantSyms {
		if demo[i].Symbol != sym {
			t.Errorf("demo[%d].Symbol = %q, want %q", i, demo[i].Symbol, sym)
		}
	}

	// Run shock grid on DemoPortfolio
	gridResp, err := RunShockGrid(ShockRequest{Positions: demo})
	if err != nil {
		t.Fatalf("RunShockGrid(demo) error: %v", err)
	}
	if gridResp.Provenance.PricedLegs != 3 || gridResp.Provenance.Partial {
		t.Fatalf("demo grid provenance unexpected: %+v", gridResp.Provenance)
	}
	if gridResp.WorstCase == nil || gridResp.BestCase == nil {
		t.Fatal("demo grid missing WorstCase or BestCase")
	}
	if gridResp.WorstCase.PnL >= 0 {
		t.Errorf("demo worst-case PnL = %v, expected negative stress loss", gridResp.WorstCase.PnL)
	}

	// Reconcile LossDrivers and ByUnderlying with WorstCase.PnL
	var sumDrivers float64
	for _, d := range gridResp.LossDrivers {
		sumDrivers += d.PnL
	}
	if !almostEqual(sumDrivers, gridResp.WorstCase.PnL, 1e-6) {
		t.Errorf("sum(LossDrivers) = %v, want WorstCase.PnL = %v", sumDrivers, gridResp.WorstCase.PnL)
	}
	var sumUnderWorst, sumUnderBest float64
	for _, u := range gridResp.ByUnderlying {
		sumUnderWorst += u.WorstCasePnL
		sumUnderBest += u.BestCasePnL
	}
	if !almostEqual(sumUnderWorst, gridResp.WorstCase.PnL, 1e-6) {
		t.Errorf("sum(ByUnderlying.WorstCasePnL) = %v, want %v", sumUnderWorst, gridResp.WorstCase.PnL)
	}
	if !almostEqual(sumUnderBest, gridResp.BestCase.PnL, 1e-6) {
		t.Errorf("sum(ByUnderlying.BestCasePnL) = %v, want %v", sumUnderBest, gridResp.BestCase.PnL)
	}

	// Run built-in episodes on DemoPortfolio
	epReport, err := RunEpisodes(demo, nil)
	if err != nil {
		t.Fatalf("RunEpisodes(demo) error: %v", err)
	}
	if len(epReport.Outcomes) != 5 {
		t.Fatalf("len(Outcomes) = %d, want 5", len(epReport.Outcomes))
	}
	if epReport.WorstEpisode == nil || epReport.WorstEpisode.Episode.ID != "sharp_selloff" {
		t.Errorf("WorstEpisode = %+v, expected sharp_selloff for long future + short PE book", epReport.WorstEpisode)
	}
	if epReport.BestEpisode == nil || epReport.BestEpisode.PnL <= epReport.WorstEpisode.PnL {
		t.Errorf("BestEpisode (%+v) should exceed WorstEpisode (%+v)", epReport.BestEpisode, epReport.WorstEpisode)
	}

	// Determinism check: running twice yields bit-for-bit identical responses.
	gridResp2, err := RunShockGrid(ShockRequest{Positions: demo})
	if err != nil {
		t.Fatalf("second RunShockGrid error: %v", err)
	}
	if !reflect.DeepEqual(gridResp, gridResp2) {
		t.Error("RunShockGrid is not deterministic")
	}
	epReport2, err := RunEpisodes(demo, nil)
	if err != nil {
		t.Fatalf("second RunEpisodes error: %v", err)
	}
	if !reflect.DeepEqual(epReport, epReport2) {
		t.Error("RunEpisodes is not deterministic")
	}
}

func TestExtremeShocksStayFinite(t *testing.T) {
	demo := DemoPortfolio()
	resp, err := RunShockGrid(ShockRequest{
		Positions:    demo,
		SpotMovesPct: []float64{-100, -50, 0, 100, 200},
		VolShiftsPct: []float64{-100, -50, 0, 100, 300},
		TimeDays:     100,
	})
	if err != nil {
		t.Fatalf("extreme RunShockGrid error: %v", err)
	}
	for i, row := range resp.Grid {
		for j, cell := range row {
			if !isFinite(cell.PnL) || !isFinite(cell.PnLPct) {
				t.Errorf("non-finite cell[%d][%d]: %+v", i, j, cell)
			}
		}
	}
}

func TestValidationErrors(t *testing.T) {
	demo := DemoPortfolio()

	if _, err := RunShockGrid(ShockRequest{Positions: demo, TimeDays: -1}); err == nil {
		t.Error("expected error for negative time_days")
	}
	if _, err := RunShockGrid(ShockRequest{Positions: demo, PortfolioValue: -100}); err == nil {
		t.Error("expected error for negative portfolio_value")
	}
	if _, err := RunShockGrid(ShockRequest{Positions: demo, SpotMovesPct: []float64{math.NaN()}}); err == nil {
		t.Error("expected error for NaN spot_moves_pct")
	}
	if _, err := RunShockGrid(ShockRequest{Positions: demo, VolShiftsPct: []float64{math.Inf(1)}}); err == nil {
		t.Error("expected error for Inf vol_shifts_pct")
	}

	if _, err := RunEpisodes(demo, []Episode{{ID: ""}}); err == nil {
		t.Error("expected error for empty episode ID")
	}
	if _, err := RunEpisodes(demo, []Episode{{ID: "dup"}, {ID: "dup"}}); err == nil {
		t.Error("expected error for duplicate episode ID")
	}
	if _, err := RunEpisodes(demo, []Episode{{ID: "neg", TimeDays: -1}}); err == nil {
		t.Error("expected error for negative episode TimeDays")
	}
	if _, err := RunEpisodes(demo, []Episode{{ID: "nan", SpotMovePct: math.NaN()}}); err == nil {
		t.Error("expected error for NaN episode SpotMovePct")
	}
}

func TestCustomPortfolioValueAndMultiUnderlying(t *testing.T) {
	positions := []Position{
		{Symbol: "AAPL", Underlying: "AAPL", Currency: "USD", Kind: KindEquity, Qty: 10, Spot: 200},
		{Symbol: "MSFT", Underlying: "MSFT", Currency: "USD", Kind: KindEquity, Qty: -5, Spot: 400},
		{Symbol: "AAPL_210CE", Underlying: "AAPL", Currency: "EUR", Kind: "CE", Qty: 1, Spot: 200, Strike: 210, ExpiryDays: 30, ImpliedVol: 0.25, LotSize: 100},
	}

	resp, err := RunShockGrid(ShockRequest{
		Positions:      positions,
		SpotMovesPct:   []float64{-10, 0, 10},
		VolShiftsPct:   []float64{0},
		PortfolioValue: 100000,
	})
	if err != nil {
		t.Fatalf("RunShockGrid error: %v", err)
	}
	if resp.BaseValue != 100000 {
		t.Errorf("BaseValue = %v, want 100000", resp.BaseValue)
	}
	if len(resp.ByUnderlying) != 2 {
		t.Fatalf("len(ByUnderlying) = %d, want 2", len(resp.ByUnderlying))
	}
	if resp.ByUnderlying[0].Underlying != "AAPL" || resp.ByUnderlying[0].Currency != "MIXED" {
		t.Errorf("expected AAPL with MIXED currency, got %+v", resp.ByUnderlying[0])
	}
	if resp.ByUnderlying[1].Underlying != "MSFT" || resp.ByUnderlying[1].Currency != "USD" {
		t.Errorf("expected MSFT with USD currency, got %+v", resp.ByUnderlying[1])
	}
}
