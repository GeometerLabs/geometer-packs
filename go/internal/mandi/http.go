package mandi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Server wraps a Mandi Store and dated rate Feed with an HTTP JSON + WhatsApp-inbound interface.
type Server struct {
	Store *Store
	Now   func() time.Time

	mu   sync.RWMutex
	feed *Feed
}

// NewHandler constructs the HTTP handler for the mandi binary.
func NewHandler(store *Store, initialFeed *Feed, now func() time.Time) http.Handler {
	if now == nil {
		now = time.Now
	}
	s := &Server{Store: store, feed: initialFeed, Now: now}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealth)
	mux.HandleFunc("GET /readyz", s.handleHealth)
	mux.HandleFunc("POST /api/seasons", s.handleCreateSeason)
	mux.HandleFunc("GET /api/seasons", s.handleListSeasons)
	mux.HandleFunc("POST /api/expenses", s.handleLogExpense)
	mux.HandleFunc("POST /api/seasons/{id}/yield", s.handleRecordYield)
	mux.HandleFunc("GET /api/seasons/{id}/summary", s.handleSeasonSummary)
	mux.HandleFunc("POST /api/rates/load", s.handleLoadRates)
	mux.HandleFunc("POST /api/compare", s.handleCompare)
	mux.HandleFunc("POST /api/alerts/daily", s.handleDailyAlert)
	mux.HandleFunc("GET /api/alerts", s.handleListAlerts)
	mux.HandleFunc("POST /api/stop", s.handleStop)
	mux.HandleFunc("POST /whatsapp/inbound", s.handleWhatsAppInbound)
	return mux
}

func (s *Server) currentFeed() *Feed {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.feed
}

func (s *Server) setFeed(f *Feed) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.feed = f
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrQuoteIncomplete):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrUnauthorizedUser):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
	case errors.Is(err, ErrFeedStale):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "code": "feed_stale"})
	case errors.Is(err, ErrFeedMissing):
		writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": err.Error(), "code": "feed_missing"})
	case errors.Is(err, ErrStopped):
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "code": "stopped"})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}

func parseOptNow(s string, fallback func() time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return fallback().UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse("2006-01-02", s); err == nil {
		return t.UTC(), nil
	}
	return time.Time{}, ErrInvalidInput
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	feedCount := 0
	if f := s.currentFeed(); f != nil {
		feedCount = len(f.Quotes)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"service":      "mandi",
		"name":         s.Store.Settings.Name,
		"loaded_rates": feedCount,
	})
}

func (s *Server) handleCreateSeason(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FarmerID   string  `json:"farmer_id"`
		Crop       string  `json:"crop"`
		SeasonName string  `json:"season_name"`
		Acres      float64 `json:"acres"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	sec, err := s.Store.CreateSeason(req.FarmerID, req.Crop, req.SeasonName, req.Acres, s.Now().UnixMilli())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"season": sec})
}

func (s *Server) handleListSeasons(w http.ResponseWriter, r *http.Request) {
	farmerID := r.URL.Query().Get("farmer_id")
	list, err := s.Store.ListSeasons(farmerID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if list == nil {
		list = []Season{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"seasons": list})
}

func (s *Server) handleLogExpense(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FarmerID     string  `json:"farmer_id"`
		SeasonID     string  `json:"season_id"`
		Text         string  `json:"text"`
		Item         string  `json:"item"`
		Category     string  `json:"category"`
		QuantityNote string  `json:"quantity_note"`
		AmountInr    float64 `json:"amount_inr"`
		IncurredDate string  `json:"incurred_date"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(req.IncurredDate) == "" {
		req.IncurredDate = s.Now().UTC().Format("2006-01-02")
	}
	var exp Expense
	var err error
	if strings.TrimSpace(req.Text) != "" {
		exp, err = s.Store.LogExpenseFromText(req.FarmerID, req.SeasonID, req.Text, req.IncurredDate, s.Now().UnixMilli())
	} else {
		exp, err = s.Store.LogExpense(req.FarmerID, req.SeasonID, Expense{
			Item:         req.Item,
			Category:     req.Category,
			QuantityNote: req.QuantityNote,
			AmountInr:    req.AmountInr,
			IncurredDate: req.IncurredDate,
		}, s.Now().UnixMilli())
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"expense": exp})
}

func (s *Server) handleRecordYield(w http.ResponseWriter, r *http.Request) {
	seasonID := r.PathValue("id")
	var req struct {
		FarmerID      string  `json:"farmer_id"`
		YieldQuintals float64 `json:"yield_quintals"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	summary, err := s.Store.RecordHarvestYield(req.FarmerID, seasonID, req.YieldQuintals)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary})
}

func (s *Server) handleSeasonSummary(w http.ResponseWriter, r *http.Request) {
	seasonID := r.PathValue("id")
	farmerID := r.URL.Query().Get("farmer_id")
	summary, err := s.Store.GetSeasonSummary(farmerID, seasonID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"summary": summary})
}

func (s *Server) handleLoadRates(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Format string `json:"format"` // csv | json | clear
		Data   string `json:"data"`
		File   string `json:"file"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Format), "clear") {
		s.setFeed(nil)
		writeJSON(w, http.StatusOK, map[string]any{"loaded": 0})
		return
	}
	var feed *Feed
	var err error
	if strings.TrimSpace(req.File) != "" {
		feed, err = LoadRatesFile(req.File)
	} else if strings.EqualFold(strings.TrimSpace(req.Format), "json") {
		feed, err = LoadRatesJSON(strings.NewReader(req.Data))
	} else {
		feed, err = LoadRatesCSV(strings.NewReader(req.Data))
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	s.setFeed(feed)
	writeJSON(w, http.StatusOK, map[string]any{"loaded": len(feed.Quotes)})
}

func (s *Server) handleCompare(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FarmerID               string          `json:"farmer_id"`
		SeasonID               string          `json:"season_id"`
		Crop                   string          `json:"crop"`
		MandiName              string          `json:"mandi_name"`
		Grade                  string          `json:"grade"`
		Deductions             *CostDeductions `json:"deductions"`
		QuantityQuintals       float64         `json:"quantity_quintals"`
		LocalTraderOfferInr    *float64        `json:"local_trader_offer_inr"`
		BreakEvenPerQuintalInr *float64        `json:"break_even_per_quintal_inr"`
		Now                    string          `json:"now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}

	nowTime, err := parseOptNow(req.Now, s.Now)
	if err != nil {
		writeErr(w, err)
		return
	}

	breakEven := req.BreakEvenPerQuintalInr
	crop := strings.TrimSpace(req.Crop)
	qty := req.QuantityQuintals
	if strings.TrimSpace(req.SeasonID) != "" {
		summary, err := s.Store.GetSeasonSummary(req.FarmerID, req.SeasonID)
		if err != nil {
			writeErr(w, err)
			return
		}
		if crop == "" {
			crop = summary.Season.Crop
		}
		if breakEven == nil && summary.BreakEvenPerQuintalInr != nil {
			breakEven = summary.BreakEvenPerQuintalInr
		}
		if qty <= 0 && summary.YieldQuintals > 0 {
			qty = summary.YieldQuintals
		}
	}

	mandiName := strings.TrimSpace(req.MandiName)
	if mandiName == "" {
		mandiName = s.Store.Settings.DefaultMandi
	}
	deductions := s.Store.Settings.DefaultDeductions
	if req.Deductions != nil {
		deductions = *req.Deductions
	}

	quote, err := s.currentFeed().LookupFreshQuote(crop, mandiName, req.Grade, nowTime, s.Store.Settings.MaxFeedAgeHours)
	if err != nil {
		writeErr(w, err)
		return
	}
	cmp, err := CompareNetPrice(CompareRequest{
		Quote:                  quote,
		Deductions:             deductions,
		QuantityQuintals:       qty,
		LocalTraderOfferInr:    req.LocalTraderOfferInr,
		BreakEvenPerQuintalInr: breakEven,
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"comparison": cmp})
}

func (s *Server) handleDailyAlert(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FarmerID   string          `json:"farmer_id"`
		Crop       string          `json:"crop"`
		MandiName  string          `json:"mandi_name"`
		Grade      string          `json:"grade"`
		Deductions *CostDeductions `json:"deductions"`
		Now        string          `json:"now"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	nowTime, err := parseOptNow(req.Now, s.Now)
	if err != nil {
		writeErr(w, err)
		return
	}
	mandiName := strings.TrimSpace(req.MandiName)
	if mandiName == "" {
		mandiName = s.Store.Settings.DefaultMandi
	}
	deductions := s.Store.Settings.DefaultDeductions
	if req.Deductions != nil {
		deductions = *req.Deductions
	}
	alert, cmp, err := s.Store.SendDailyRateAlert(req.FarmerID, s.currentFeed(), req.Crop, mandiName, req.Grade, deductions, nowTime)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"sent": true, "alert": alert, "comparison": cmp})
}

func (s *Server) handleListAlerts(w http.ResponseWriter, r *http.Request) {
	farmerID := r.URL.Query().Get("farmer_id")
	list, err := s.Store.ListAlerts(farmerID)
	if err != nil {
		writeErr(w, err)
		return
	}
	if list == nil {
		list = []AlertRecord{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"alerts": list})
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FarmerID string `json:"farmer_id"`
		Stopped  *bool  `json:"stopped"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	stopVal := true
	if req.Stopped != nil {
		stopVal = *req.Stopped
	}
	if err := s.Store.SetStopped(req.FarmerID, stopVal, s.Now().UnixMilli()); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"farmer_id": req.FarmerID, "stopped": stopVal})
}

func (s *Server) handleWhatsAppInbound(w http.ResponseWriter, r *http.Request) {
	var req struct {
		FarmerID string `json:"farmer_id"`
		SeasonID string `json:"season_id"`
		Text     string `json:"text"`
		Date     string `json:"date"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	farmerID := normalizeID(req.FarmerID)
	text := strings.TrimSpace(req.Text)
	lower := strings.ToLower(text)
	if farmerID == "" || text == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "farmer_id and text are required"})
		return
	}
	if lower == "stop" {
		if err := s.Store.SetStopped(farmerID, true, s.Now().UnixMilli()); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"action": "stopped", "reply": "Daily mandi rate alerts stopped."})
		return
	}
	date := strings.TrimSpace(req.Date)
	if date == "" {
		date = s.Now().UTC().Format("2006-01-02")
	}
	exp, err := s.Store.LogExpenseFromText(farmerID, req.SeasonID, text, date, s.Now().UnixMilli())
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"action": "expense_logged", "expense": exp})
}
