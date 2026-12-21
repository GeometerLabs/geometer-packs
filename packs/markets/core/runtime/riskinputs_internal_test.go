// From dedun/core/runtime/riskinputs_internal_test.go, 5 Dec 2026; changes: module path renamed; removed peg, collateral, margin-mode, and liquidation-distance tests.

package runtime

import (
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

func dec(s string) decimal.Decimal { return decimal.MustParse(s) }

var at0 = time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)

type idle struct{ ids []instrument.ID }

func (s idle) Name() string                    { return "idle" }
func (s idle) Universe() Universe              { return Universe{Instruments: s.ids} }
func (s idle) OnMarket(marketdata.Event) error { return nil }
func (s idle) Due(time.Time) bool              { return false }
func (s idle) Decide(View) (Targets, error)    { return Targets{}, nil }

func linearPerp() instrument.Spec {
	s := instrument.Spec{Symbol: "BTCUSDT", Terms: instrument.Terms{Venue: "binance", Segment: "usdm",
		Kind: instrument.Perpetual, ContractType: instrument.Linear, Base: "BTC", Quote: "USDT", Settle: "USDT",
		QuantityUnit: instrument.UnitBase, PriceTicks: instrument.TickRule{Size: dec("0.1")},
		QuantityStep: dec("0.001"), MinQuantity: dec("0.001")}}
	s.ID = s.CanonicalID()
	return s
}

func inversePerp() instrument.Spec {
	s := instrument.Spec{Symbol: "BTC-PERPETUAL", Terms: instrument.Terms{Venue: "deribit", Kind: instrument.Perpetual,
		ContractType: instrument.Inverse, Base: "BTC", Quote: "USD", Settle: "BTC", QuantityUnit: instrument.UnitQuote,
		PriceTicks: instrument.TickRule{Size: dec("0.5")}, QuantityStep: dec("10"), MinQuantity: dec("10"), Underlying: "btc_usd"}}
	s.ID = s.CanonicalID()
	return s
}

func testGate(t *testing.T, reporting money.Asset, lim func(*risk.Limits)) risk.Gate {
	t.Helper()
	l := risk.DefaultLimits()
	l.Order.MaxNotional = dec2p("1000000")
	l.Instrument.MaxPositionShare = dec2p("100")
	l.Strategy.MaxGrossExposure = dec2p("100")
	l.Account.MaxGrossLeverage = dec2p("100")
	l.Account.MaxNetLeverage = dec2p("100")
	l.Venue.MaxCapitalShare = dec2p("1")
	if lim != nil {
		lim(&l)
	}
	g, err := risk.NewGate("internal", reporting, l)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func dec2p(s string) *decimal.Decimal { v := dec(s); return &v }

// newTestEngine builds an engine over spec funded with cash in its settle
// asset, holding size at entry, with a mark.
func newTestEngine(t *testing.T, spec instrument.Spec, reporting money.Asset, cfg func(*Config), cash, size, entry, mark string) *Engine {
	t.Helper()
	c := Config{
		Strategy: idle{ids: []instrument.ID{spec.ID}},
		Specs:    func(instrument.ID, time.Time) (instrument.Spec, error) { return spec, nil },
		Rounding: func(string, money.Asset) (decimal.Rounding, error) {
			return decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}, nil
		},
		Gate: testGate(t, reporting, nil), Reporting: reporting, Allocation: dec("10000"),
		Prices: map[money.Asset]PriceSource{"BTC": {Instrument: spec.ID}},
	}
	if cfg != nil {
		cfg(&c)
	}
	e, err := NewEngine(c)
	if err != nil {
		t.Fatal(err)
	}
	cf := account.CashFlow{ID: "open", Kind: account.Transfer, Amount: money.New(spec.Settle, dec(cash)), Exchange: at0, Received: at0}
	if _, err := e.OnExecution(spec.Venue, order.Event{CashFlow: &cf}); err != nil {
		t.Fatal(err)
	}
	if size != "0" {
		side := order.Buy
		q := dec(size)
		if q.IsNegative() {
			side, q = order.Sell, q.Neg()
		}
		f := order.Fill{ClientID: "x", TradeID: "x", Instrument: spec.ID, Side: side, Price: dec(entry), Size: q,
			Fee: money.New(spec.Settle, decimal.Zero), Liquidity: order.Taker, Exchange: at0, Received: at0}
		if _, err := e.OnExecution(spec.Venue, order.Event{Fill: &f}); err != nil {
			t.Fatal(err)
		}
	}
	e.market.Update(marketdata.Event{Kind: marketdata.KindMark, Venue: spec.Venue, Mark: &marketdata.MarkPrice{
		Instrument: spec.ID, Price: dec(mark), Times: marketdata.Times{Exchange: at0, Received: at0}}})
	e.revalue(at0)
	return e
}

func TestRiskStateCarriesTheUpgradeInputs(t *testing.T) {
	inv := inversePerp()
	e := newTestEngine(t, inv, "USD", func(cfg *Config) {
		cfg.OtherEquity = dec("150000")
		cfg.Reference = func(instrument.ID) (decimal.Decimal, string, bool) {
			return dec("50200"), "the cross-venue median", true
		}
		cfg.Gate = testGate(t, "USD", func(l *risk.Limits) {
			l.State.MaxMarkDivergenceBPS = dec2p("100")
			l.Instrument.Depth = &risk.DepthLimits{NearBPS: dec("10"), FarBPS: dec("50"), MaxOrderShare: dec("0.1"),
				MaxPositionShare: dec("0.25"), MinDepthToVolume: dec("0.0001"), MaxAge: risk.Duration(5 * time.Second)}
		})
	}, "1", "-100000", "50000", "50500")
	stamp := marketdata.Times{Exchange: at0, Received: at0}
	e.market.Update(marketdata.Event{Kind: marketdata.KindIndex, Venue: "deribit", Index: &marketdata.IndexPrice{Index: "btc_usd", Price: dec("50000"), Times: stamp}})
	e.market.Update(marketdata.Event{Kind: marketdata.KindBook, Venue: "deribit", Book: &marketdata.Book{Instrument: inv.ID,
		Bids: []marketdata.Level{{Price: dec("50490"), Size: dec("1000")}, {Price: dec("50300"), Size: dec("5000")}},
		Asks: []marketdata.Level{{Price: dec("50510"), Size: dec("2000")}}, Times: stamp}})
	e.revalue(at0)
	st := e.riskState(at0, inv)

	// The mark 50500 is 100 bps from the index and 59.760957 bps (rounded up)
	// from the median: the index is the farther.
	if !st.Health.MarkDivergence.Equal(dec("100")) || st.Health.MarkReference != "the index btc_usd" {
		t.Errorf("mark divergence %s against %q", st.Health.MarkDivergence, st.Health.MarkReference)
	}
	if !st.Account.HighWater.IsPositive() {
		t.Errorf("account = %+v", st.Account)
	}
	if !st.Venue.FundEquity.Equal(st.Venue.Equity.Add(dec("150000"))) || !st.Venue.Equity.Equal(st.Account.Equity) {
		t.Errorf("venue = %+v, account equity %s", st.Venue, st.Account.Equity)
	}
	// Mid 50500; 10 bps is 50.5 either side.
	if d := st.Depth; d == nil || !d.Mid.Equal(dec("50500")) || !d.BidNear.Equal(dec("1000")) || !d.AskNear.Equal(dec("2000")) || !d.BidFar.Equal(dec("6000")) {
		t.Errorf("depth = %+v", st.Depth)
	}
	// A gap forgets the book.
	e.market.Update(marketdata.Event{Kind: marketdata.KindStatus, Venue: "deribit", Status: &marketdata.Status{Kind: marketdata.Gap, Instrument: inv.ID, Times: stamp}})
	if st := e.riskState(at0, inv); st.Depth != nil {
		t.Errorf("depth after a gap = %+v", st.Depth)
	}
	// An index older than the data age limit is not a reference.
	e.market.Update(marketdata.Event{Kind: marketdata.KindMark, Venue: "deribit", Mark: &marketdata.MarkPrice{Instrument: inv.ID, Price: dec("50500"),
		Times: marketdata.Times{Exchange: at0.Add(time.Minute), Received: at0.Add(time.Minute)}}})
	if st := e.riskState(at0.Add(time.Minute), inv); st.Health.MarkReference != "the cross-venue median" {
		t.Errorf("a stale index was used: %+v", st.Health)
	}
	// With the controls off the State carries none of their inputs.
	e.cfg.Gate = testGate(t, "USD", nil)
	if st := e.riskState(at0, inv); !st.Health.MarkDivergence.IsZero() {
		t.Errorf("inputs computed for controls that are off: %+v", st.Health)
	}
}
