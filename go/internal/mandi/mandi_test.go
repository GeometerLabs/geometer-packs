package mandi

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sampleFreshCSV = `source,mandi_name,state,crop,grade,unit,modal_rate_inr,min_rate_inr,max_rate_inr,quote_date
Agmarknet,Indore APMC,Madhya Pradesh,Soybean,FAQ,quintal,4800,4550,4950,2026-12-09T06:00:00Z
e-NAM,Sehore Mandi,Madhya Pradesh,Wheat,Sharbati,quintal,2850,2700,3000,2026-12-09T06:00:00Z
`

const sampleStaleCSV = `source,mandi_name,state,crop,grade,unit,modal_rate_inr,min_rate_inr,max_rate_inr,quote_date
Agmarknet,Indore APMC,Madhya Pradesh,Soybean,FAQ,quintal,4700,4500,4850,2026-12-05T06:00:00Z
`

func openTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dir
}

// Situation 1: Season input expenses ("DAP 2400", "Tractor 3 hrs 1800", "Labour 1200", etc.)
// sum deterministically to exact total cost, cost per acre, and break-even price per quintal.
func TestSituation1_SeasonExpensesAndBreakEven(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	farmer := "+919820000001"
	nowMs := int64(1765280000000)

	sec, err := s.CreateSeason(farmer, "Soybean", "Kharif 2026", 4.0, nowMs)
	if err != nil {
		t.Fatalf("CreateSeason: %v", err)
	}

	inputs := []string{
		"Soybean seed 4800",
		"DAP 2400",
		"Tractor 3 hrs 1800",
		"Labour 1200",
		"Pesticide spray 1800",
		"Harvesting thresher 6000",
	}
	// Total = 4800 + 2400 + 1800 + 1200 + 1800 + 6000 = 18000 INR on 4 acres = 4500/acre.
	// Yield = 4.0 quintals? Let's say 4.0 quintals total? Realistic for 4 acres soybean is ~24 quintals, or 4 quintals = 4500/qtl.
	// Let's log an extra expense or use 4 quintals -> let's test with realistic 24 quintals -> 18000/24 = 750?
	// Even more realistic: 4 acres * 6 quintals/acre = 24 quintals; if expenses = 108000? Let's use 1 acre or realistic 4-acre inputs summing to 54000 / 12 qtl = 4500/qtl!
	for i, txt := range inputs {
		exp, err := s.LogExpenseFromText(farmer, sec.SeasonID, txt, "2026-07-15", nowMs+int64(i*10))
		if err != nil {
			t.Fatalf("LogExpenseFromText(%q): %v", txt, err)
		}
		if exp.AmountInr <= 0 {
			t.Fatalf("invalid amount parsed for %q", txt)
		}
	}

	// Verify parser extracted quantity note on "Tractor 3 hrs 1800".
	p, err := ParseExpenseText("Tractor 3 hrs 1800")
	if err != nil || p.AmountInr != 1800 || p.Category != "machinery" || p.QuantityNote != "3 hrs" {
		t.Fatalf("unexpected ParseExpenseText result: %+v err=%v", p, err)
	}

	// Close & reopen to verify SQLite durability before yield entry.
	_ = s.Close()
	s2, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer s2.Close()

	// Harvest yield = 4.0 quintals -> exact break-even = 18000 / 4.0 = 4500.00 INR/quintal; cost/acre = 18000 / 4.0 = 4500.00.
	summary, err := s2.RecordHarvestYield(farmer, sec.SeasonID, 4.0)
	if err != nil {
		t.Fatalf("RecordHarvestYield: %v", err)
	}
	if summary.TotalCostInr != 18000.0 {
		t.Fatalf("expected total 18000.0, got %.2f", summary.TotalCostInr)
	}
	if summary.CostPerAcreInr != 4500.0 {
		t.Fatalf("expected cost/acre 4500.0, got %.2f", summary.CostPerAcreInr)
	}
	if !summary.HasYield || summary.BreakEvenPerQuintalInr == nil || *summary.BreakEvenPerQuintalInr != 4500.0 {
		t.Fatalf("expected exact break-even 4500.0, got %+v", summary.BreakEvenPerQuintalInr)
	}
}

// Situation 2 & 4: Net-price comparison deducts freight, hamali, and commission % deterministically,
// and ALWAYS outputs source, mandi_name, crop/grade, unit, quote_date, and explicit disclaimer.
func TestSituation2And4_NetPriceDeductionsAndSourceAttribution(t *testing.T) {
	feed, err := LoadRatesCSV(strings.NewReader(sampleFreshCSV))
	if err != nil {
		t.Fatalf("LoadRatesCSV: %v", err)
	}
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	q, err := feed.LookupFreshQuote("Soybean", "Indore", "", now, DefaultMaxAgeHours)
	if err != nil {
		t.Fatalf("LookupFreshQuote: %v", err)
	}

	// Modal = 4800, transport = 120, hamali = 40, commission = 2% of 4800 = 96.
	// Total deductions = 120 + 40 + 96 = 256.
	// Mandi net = 4800 - 256 = 4544.00 INR/quintal.
	traderOffer := 4400.0
	cmp, err := CompareNetPrice(CompareRequest{
		Quote: q,
		Deductions: CostDeductions{
			TransportPerQuintalInr:     120,
			LoadingHamaliPerQuintalInr: 40,
			CommissionPct:              2.0,
		},
		QuantityQuintals:    10,
		LocalTraderOfferInr: &traderOffer,
	})
	if err != nil {
		t.Fatalf("CompareNetPrice: %v", err)
	}

	if cmp.CommissionPerQuintalInr != 96.0 {
		t.Fatalf("expected commission 96.0, got %.2f", cmp.CommissionPerQuintalInr)
	}
	if cmp.TotalDeductionsInr != 256.0 {
		t.Fatalf("expected total deductions 256.0, got %.2f", cmp.TotalDeductionsInr)
	}
	if cmp.MandiNetPerQuintalInr != 4544.0 {
		t.Fatalf("expected mandi net 4544.0, got %.2f", cmp.MandiNetPerQuintalInr)
	}
	if cmp.MandiNetTotalInr != 45440.0 {
		t.Fatalf("expected mandi net total 45440.0, got %.2f", cmp.MandiNetTotalInr)
	}
	if cmp.BetterOption != "mandi" || cmp.MandiVsTraderPerQuintal == nil || *cmp.MandiVsTraderPerQuintal != 144.0 {
		t.Fatalf("expected mandi better by +144.0, got option=%q diff=%v", cmp.BetterOption, cmp.MandiVsTraderPerQuintal)
	}

	// Mandatory attribution & disclaimer check.
	if cmp.Source != "Agmarknet" || cmp.MandiName != "Indore APMC" || cmp.Crop != "Soybean" || cmp.Grade != "FAQ" || cmp.Unit != "quintal" || cmp.QuoteDate == "" {
		t.Fatalf("missing attribution fields: %+v", cmp)
	}
	if cmp.Disclaimer != RateDisclaimer || !strings.Contains(strings.ToLower(cmp.SummaryText), "past mandi modal rate is not a guaranteed sale price") {
		t.Fatalf("missing mandatory disclaimer in comparison: %q", cmp.SummaryText)
	}
}

// Situation 3: Stale mandi feed (>48h) or missing feed is refused instead of guessing.
func TestSituation3_StaleAndMissingFeedRefused(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	// Missing feed -> ErrFeedMissing
	var emptyFeed *Feed
	if _, err := emptyFeed.LookupFreshQuote("Soybean", "Indore", "", now, DefaultMaxAgeHours); !errors.Is(err, ErrFeedMissing) {
		t.Fatalf("expected ErrFeedMissing for nil feed, got %v", err)
	}

	// Stale feed (2026-12-05T06:00Z vs 2026-12-09T12:00Z = 102 hours > 48h) -> ErrFeedStale
	staleFeed, err := LoadRatesCSV(strings.NewReader(sampleStaleCSV))
	if err != nil {
		t.Fatalf("LoadRatesCSV stale: %v", err)
	}
	if _, err := staleFeed.LookupFreshQuote("Soybean", "Indore", "", now, DefaultMaxAgeHours); !errors.Is(err, ErrFeedStale) {
		t.Fatalf("expected ErrFeedStale for >48h feed, got %v", err)
	}

	// JSON loader also works and enforces freshness.
	jsonFeed, err := LoadRatesJSON(strings.NewReader(`{"quotes":[{"source":"e-NAM","mandi_name":"Ujjain APMC","crop":"Soybean","grade":"FAQ","unit":"quintal","modal_rate_inr":4750,"quote_date":"2026-12-09T05:00:00Z"}]}`))
	if err != nil {
		t.Fatalf("LoadRatesJSON: %v", err)
	}
	q, err := jsonFeed.LookupFreshQuote("Soybean", "Ujjain", "", now, DefaultMaxAgeHours)
	if err != nil || q.Source != "e-NAM" || q.Disclaimer != RateDisclaimer {
		t.Fatalf("expected fresh JSON quote with disclaimer, got %+v err=%v", q, err)
	}
}

// Situation 5: Local trader offer below farmer's break-even cost is clearly highlighted.
func TestSituation5_LocalTraderBelowBreakEvenHighlighted(t *testing.T) {
	feed, _ := LoadRatesCSV(strings.NewReader(sampleFreshCSV))
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	q, _ := feed.LookupFreshQuote("Soybean", "Indore", "", now, DefaultMaxAgeHours)

	breakEven := 4500.0
	lowTraderOffer := 4200.0
	cmp, err := CompareNetPrice(CompareRequest{
		Quote: q,
		Deductions: CostDeductions{
			TransportPerQuintalInr:     120,
			LoadingHamaliPerQuintalInr: 40,
			CommissionPct:              2.0,
		},
		QuantityQuintals:       10,
		LocalTraderOfferInr:    &lowTraderOffer,
		BreakEvenPerQuintalInr: &breakEven,
	})
	if err != nil {
		t.Fatalf("CompareNetPrice: %v", err)
	}
	if !cmp.TraderBelowBreakEven {
		t.Fatal("expected TraderBelowBreakEven=true for 4200 < 4500")
	}
	if cmp.MandiBelowBreakEven {
		t.Fatal("expected MandiBelowBreakEven=false for 4544 >= 4500")
	}
	if cmp.TraderMarginPerQuintal == nil || *cmp.TraderMarginPerQuintal != -300.0 {
		t.Fatalf("expected trader margin -300.0, got %v", cmp.TraderMarginPerQuintal)
	}
	if len(cmp.Warnings) == 0 || !strings.Contains(cmp.Warnings[0], "BELOW BREAK-EVEN") {
		t.Fatalf("expected BELOW BREAK-EVEN warning, got %+v", cmp.Warnings)
	}
}

// Situation 6: Private per-farmer cost ledger isolation.
func TestSituation6_PerFarmerIsolation(t *testing.T) {
	s, _ := openTestStore(t)
	farmerA := "+919820000010"
	farmerB := "+919820000020"
	nowMs := int64(1765280000000)

	secA, err := s.CreateSeason(farmerA, "Soybean", "Kharif 2026", 3.0, nowMs)
	if err != nil {
		t.Fatalf("CreateSeason A: %v", err)
	}
	_, err = s.LogExpenseFromText(farmerA, secA.SeasonID, "DAP 2400", "2026-07-01", nowMs+10)
	if err != nil {
		t.Fatalf("LogExpense A: %v", err)
	}

	// FarmerB cannot read FarmerA's season summary.
	if _, err := s.GetSeasonSummary(farmerB, secA.SeasonID); !errors.Is(err, ErrUnauthorizedUser) {
		t.Fatalf("expected ErrUnauthorizedUser when FarmerB reads FarmerA season, got %v", err)
	}
	// FarmerB cannot log an expense into FarmerA's season.
	if _, err := s.LogExpenseFromText(farmerB, secA.SeasonID, "Labour 500", "2026-07-02", nowMs+20); !errors.Is(err, ErrUnauthorizedUser) {
		t.Fatalf("expected ErrUnauthorizedUser when FarmerB writes to FarmerA season, got %v", err)
	}
	// FarmerB's own season list must be empty.
	listB, err := s.ListSeasons(farmerB)
	if err != nil || len(listB) != 0 {
		t.Fatalf("expected 0 seasons for FarmerB, got %d err=%v", len(listB), err)
	}
}

// Situation 7: STOP ends daily mandi rate alerts immediately and persists across restart.
func TestSituation7_StopEndsDailyRateAlerts(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	feed, _ := LoadRatesCSV(strings.NewReader(sampleFreshCSV))
	farmer := "+919820000030"
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)

	// Before STOP: alert sends once with source, date, and disclaimer.
	alert, _, err := s.SendDailyRateAlert(farmer, feed, "Soybean", "Indore", "", DefaultSettings().DefaultDeductions, now)
	if err != nil {
		t.Fatalf("SendDailyRateAlert before STOP: %v", err)
	}
	if !strings.Contains(alert.Body, "Agmarknet") || !strings.Contains(alert.Body, RateDisclaimer) {
		t.Fatalf("alert body missing source or disclaimer: %q", alert.Body)
	}

	// Farmer sends STOP.
	if err := s.SetStopped(farmer, true, now.UnixMilli()+1000); err != nil {
		t.Fatalf("SetStopped: %v", err)
	}

	// Simulate restart.
	_ = s.Close()
	s2, err := Open(dir, DefaultSettings())
	if err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	defer s2.Close()

	// After STOP + restart: daily rate alert MUST be blocked with ErrStopped.
	if _, _, err := s2.SendDailyRateAlert(farmer, feed, "Soybean", "Indore", "", DefaultSettings().DefaultDeductions, now.Add(time.Hour)); !errors.Is(err, ErrStopped) {
		t.Fatalf("expected ErrStopped after STOP + restart, got %v", err)
	}
	alerts, _ := s2.ListAlerts(farmer)
	if len(alerts) != 1 {
		t.Fatalf("expected strictly 1 alert total (none after STOP), got %d", len(alerts))
	}
}

func TestHTTPEndpointsSmoke(t *testing.T) {
	s, _ := openTestStore(t)
	feed, _ := LoadRatesCSV(strings.NewReader(sampleFreshCSV))
	fixedNow := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	h := NewHandler(s, feed, func() time.Time { return fixedNow })

	doJSON := func(method, target string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		b, _ := json.Marshal(payload)
		req := httptest.NewRequest(method, target, bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Create season -> log expense via WhatsApp -> yield -> compare -> STOP
	rec1 := doJSON(http.MethodPost, "/api/seasons", map[string]any{
		"farmer_id": "+919820000099", "crop": "Soybean", "season_name": "Kharif 2026", "acres": 2.0,
	})
	if rec1.Code != http.StatusCreated {
		t.Fatalf("create season: %d %s", rec1.Code, rec1.Body.String())
	}
	var sResp struct {
		Season Season `json:"season"`
	}
	_ = json.NewDecoder(rec1.Body).Decode(&sResp)

	rec2 := doJSON(http.MethodPost, "/whatsapp/inbound", map[string]any{
		"farmer_id": "+919820000099", "season_id": sResp.Season.SeasonID, "text": "DAP 9000",
	})
	if rec2.Code != http.StatusOK {
		t.Fatalf("log expense: %d %s", rec2.Code, rec2.Body.String())
	}

	rec3 := doJSON(http.MethodPost, "/api/seasons/"+sResp.Season.SeasonID+"/yield", map[string]any{
		"farmer_id": "+919820000099", "yield_quintals": 2.0,
	})
	if rec3.Code != http.StatusOK {
		t.Fatalf("record yield: %d %s", rec3.Code, rec3.Body.String())
	}

	rec4 := doJSON(http.MethodPost, "/api/compare", map[string]any{
		"farmer_id": "+919820000099", "season_id": sResp.Season.SeasonID,
		"local_trader_offer_inr": 4200, "now": "2026-12-09T12:00:00Z",
	})
	if rec4.Code != http.StatusOK {
		t.Fatalf("compare: %d %s", rec4.Code, rec4.Body.String())
	}
	if !strings.Contains(rec4.Body.String(), "BELOW BREAK-EVEN") {
		t.Fatalf("expected BELOW BREAK-EVEN in HTTP compare response: %s", rec4.Body.String())
	}
}
