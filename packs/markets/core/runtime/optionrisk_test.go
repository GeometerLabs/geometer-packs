// From dedun/core/runtime/optionrisk_test.go, 5 Dec 2026; changes: module path renamed.

package runtime_test

import (
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
	"github.com/GeometerLabs/markets/core/runtime"
)

// The engine supplies the option structure the risk gate asks for, from the
// book and the latest targets (optionrisk.go).

var optExpiry = time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)

func btcOption(t *testing.T, strike string) instrument.Spec {
	t.Helper()
	terms := instrument.Terms{
		Venue: "deribit", Kind: instrument.Option, ContractType: instrument.Inverse,
		Base: "BTC", Quote: "BTC", Settle: "BTC", QuantityUnit: instrument.UnitBase,
		PriceTicks:   instrument.TickRule{Size: d("0.0001")},
		QuantityStep: d("0.1"), MinQuantity: d("0.1"),
		Underlying: "btc_usd", StrikeAsset: "USD", Exercise: instrument.European, Settlement: instrument.Cash,
	}
	spec, err := instrument.Series{ID: "deribit:option:BTC-USD:BTC", Terms: terms, ExpiryTime: "08:00"}.Instrument("X-"+strike, optExpiry, d(strike), instrument.Put)
	if err != nil {
		t.Fatal(err)
	}
	return spec
}

// optionPlan targets the given quantities at one instant.
type optionPlan struct {
	at      time.Time
	targets map[instrument.ID]decimal.Decimal
}

func (p *optionPlan) Name() string { return "option-plan" }
func (p *optionPlan) Universe() runtime.Universe {
	return runtime.Universe{Kinds: []marketdata.Kind{marketdata.KindOptionTicker, marketdata.KindIndex}, Indexes: []string{"btc_usd"}}
}
func (p *optionPlan) OnMarket(marketdata.Event) error { return nil }
func (p *optionPlan) Due(t time.Time) bool            { return t.Equal(p.at) }
func (p *optionPlan) Decide(v runtime.View) (runtime.Targets, error) {
	return runtime.Targets{At: v.Now(), Positions: p.targets, Execution: runtime.ExecutionStyle{Kind: runtime.Aggressive}, Reason: "option plan"}, nil
}

type optionDesk struct {
	e     *runtime.Engine
	short instrument.Spec // the 27000 put
	long  instrument.Spec // the 24000 put
	at    time.Time
}

func newOptionDesk(t *testing.T, targets func(short, long instrument.ID) map[instrument.ID]decimal.Decimal, budget string) *optionDesk {
	t.Helper()
	short, long := btcOption(t, "27000"), btcOption(t, "24000")
	at := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	plan := &optionPlan{at: at, targets: targets(short.ID, long.ID)}
	l := risk.DefaultLimits()
	l.Order.MaxNotional = dp("100000")
	open := 10
	l.Order.MaxOpenOrders = &open
	l.Order.Rate = &risk.RateLimit{MaxOrders: 100, Window: risk.Duration(time.Minute)}
	l.Instrument.MaxPositionShare = dp("10")
	l.Strategy.MaxGrossExposure = dp("10")
	l.Account.MaxGrossLeverage = dp("10")
	l.Account.MaxNetLeverage = dp("10")
	l.Venue.MaxCapitalShare = dp("1")
	l.Strategy.OptionMaxLoss = dp(budget)
	g, err := risk.NewGate("test-limits-1", "BTC", l)
	if err != nil {
		t.Fatal(err)
	}
	ledger := decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven}
	e, err := runtime.NewEngine(runtime.Config{
		Strategy: plan,
		Specs: func(id instrument.ID, _ time.Time) (instrument.Spec, error) {
			switch id {
			case short.ID:
				return short, nil
			case long.ID:
				return long, nil
			}
			return instrument.Spec{}, errors.New("unknown instrument")
		},
		Rounding: func(string, money.Asset) (decimal.Rounding, error) { return ledger, nil },
		// 1 USD is 1/30000 BTC.
		Prices: map[money.Asset]runtime.PriceSource{"USD": {Fixed: d("0.00003333333333")}},
		Gate:   g, Reporting: "BTC", Allocation: d("1"), DefaultMarginRate: d("0.1"),
	})
	if err != nil {
		t.Fatal(err)
	}
	cf := account.CashFlow{ID: "opening:BTC", Kind: account.Transfer, Amount: money.New("BTC", d("1")), Exchange: at.Add(-time.Hour), Received: at.Add(-time.Hour)}
	if _, err := e.OnExecution("deribit", order.Event{CashFlow: &cf}); err != nil {
		t.Fatal(err)
	}
	return &optionDesk{e: e, short: short, long: long, at: at}
}

// feed gives the engine what a decision at d.at needs: the index, a two-sided
// ticker of each put a second before, the volume to trade them in, and the
// event the decision is taken on.
func (d0 *optionDesk) feed(t *testing.T) []runtime.Action {
	t.Helper()
	times := func(at time.Time) marketdata.Times { return marketdata.Times{Exchange: at, Received: at} }
	index := func(at time.Time) marketdata.Event {
		return marketdata.Event{Kind: marketdata.KindIndex, Venue: "deribit", Index: &marketdata.IndexPrice{Index: "btc_usd", Price: d("30000"), Times: times(at)}}
	}
	ticker := func(s instrument.Spec, bid, ask, mark string) marketdata.Event {
		return marketdata.Event{Kind: marketdata.KindOptionTicker, Venue: "deribit", OptionTicker: &marketdata.OptionTicker{
			Instrument: s.ID, Bid: d(bid), Ask: d(ask), Mark: d(mark), MarkIV: d("0.5"), UnderlyingPrice: d("30000"), Times: times(d0.at.Add(-time.Second))}}
	}
	bar := func(s instrument.Spec) marketdata.Event {
		start := d0.at.Add(-5 * time.Hour)
		return marketdata.Event{Kind: marketdata.KindBar, Venue: "deribit", Bar: &marketdata.Bar{Instrument: s.ID, Start: start, Interval: time.Hour,
			Open: d("0.02"), High: d("0.02"), Low: d("0.02"), Close: d("0.02"), Volume: d("1000"), Times: marketdata.Times{Exchange: start, Received: start.Add(time.Hour)}}}
	}
	var actions []runtime.Action
	for _, ev := range []marketdata.Event{
		bar(d0.short), bar(d0.long), index(d0.at.Add(-2 * time.Second)),
		ticker(d0.short, "0.0155", "0.0165", "0.016"), ticker(d0.long, "0.0055", "0.0065", "0.006"),
		index(d0.at),
	} {
		acts, err := d0.e.OnMarket(ev)
		if err != nil {
			t.Fatal(err)
		}
		actions = append(actions, acts...)
	}
	return actions
}

func sidesOf(actions []runtime.Action) map[order.Side]int {
	out := map[order.Side]int{}
	for _, a := range actions {
		if a.Kind == runtime.Submit {
			out[a.Approved.Request().Side]++
		}
	}
	return out
}

func refusalCodes(e *runtime.Engine) []risk.Code {
	var out []risk.Code
	for _, dec := range e.Decisions() {
		for _, r := range dec.Refusals {
			out = append(out, r.Code)
		}
	}
	return out
}

func TestTheLegsOfOneDecisionAreJudgedTogether(t *testing.T) {
	// Sell the 27000 put and buy the 24000 put in one decision: the short is
	// admitted because the long that covers it is in the same targets.
	desk := newOptionDesk(t, func(short, long instrument.ID) map[instrument.ID]decimal.Decimal {
		return map[instrument.ID]decimal.Decimal{short: d("-1"), long: d("1")}
	}, "0.25")
	got := sidesOf(desk.feed(t))
	if got[order.Sell] != 1 || got[order.Buy] != 1 || len(refusalCodes(desk.e)) != 0 {
		t.Errorf("submits %v, refusals %v", got, refusalCodes(desk.e))
	}
}

func TestAShortPutAloneIsRefusedAsUndefinedRisk(t *testing.T) {
	desk := newOptionDesk(t, func(short, _ instrument.ID) map[instrument.ID]decimal.Decimal {
		return map[instrument.ID]decimal.Decimal{short: d("-1")}
	}, "0.25")
	got := sidesOf(desk.feed(t))
	codes := refusalCodes(desk.e)
	if len(got) != 0 || len(codes) != 1 || codes[0] != risk.CodeOptionUndefinedRisk {
		t.Errorf("submits %v, refusals %v", got, codes)
	}
}

func TestADebitSpreadIsDefinedToo(t *testing.T) {
	// Sell the 24000 put and buy the 27000 put: a bear put spread, whose worst
	// case is the debit paid, so the short is covered and admitted.
	desk := newOptionDesk(t, func(short, long instrument.ID) map[instrument.ID]decimal.Decimal {
		return map[instrument.ID]decimal.Decimal{long: d("-1"), short: d("1")}
	}, "0.25")
	got := sidesOf(desk.feed(t))
	if got[order.Sell] != 1 || got[order.Buy] != 1 {
		t.Errorf("submits %v, refusals %v", got, refusalCodes(desk.e))
	}
}

func TestTheOptionBudgetBoundsTheMaximumLoss(t *testing.T) {
	// 3 units of a 3000-wide spread lose 9000 USD, 0.3 BTC at 30000, more than a quarter of the allocation.
	desk := newOptionDesk(t, func(short, long instrument.ID) map[instrument.ID]decimal.Decimal {
		return map[instrument.ID]decimal.Decimal{short: d("-3"), long: d("3")}
	}, "0.25")
	got := sidesOf(desk.feed(t))
	found := false
	for _, c := range refusalCodes(desk.e) {
		found = found || c == risk.CodeOptionMaxLoss
	}
	if len(got) != 0 && !found {
		t.Errorf("submits %v, refusals %v", got, refusalCodes(desk.e))
	}
	if !found {
		t.Errorf("no option_max_loss refusal: %v", refusalCodes(desk.e))
	}
}

// The runtime's market takes the venue's mark and the touch from an option
// ticker, so an option is priced the way a perpetual is by its mark.
func TestOptionTickersSetTheMarkAndTheTouch(t *testing.T) {
	desk := newOptionDesk(t, func(short, long instrument.ID) map[instrument.ID]decimal.Decimal {
		return map[instrument.ID]decimal.Decimal{short: d("-1"), long: d("1")}
	}, "0.25")
	desk.feed(t)
	m := desk.e.Market()
	if mark, ok := m.Mark(desk.short.ID); !ok || !mark.Equal(d("0.016")) {
		t.Errorf("mark = %v, %v", mark, ok)
	}
	if bid, ask := m.Touch(desk.long.ID); !bid.Equal(d("0.0055")) || !ask.Equal(d("0.0065")) {
		t.Errorf("touch = %v / %v", bid, ask)
	}
}
