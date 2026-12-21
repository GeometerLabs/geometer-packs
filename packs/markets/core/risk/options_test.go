// From dedun/core/risk/options_test.go, 5 Dec 2026; changes: module path renamed.

package risk_test

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/risk"
)

// The option fixtures: a strategy with 100000 allocated and a 1% option
// budget (1000), trading a 72500 call whose mark is 2000 USDT per BTC with
// the index at 70000.

func optionLimits() risk.Limits {
	l := limits()
	l.Strategy.OptionMaxLoss = dp("0.01")
	l.Order.MaxNotional = dp("1000000")
	l.Instrument.MaxPositionShare = dp("10")
	l.Strategy.MaxGrossExposure = dp("10")
	return l
}

func optionState(spec instrument.Spec) risk.State {
	s := state()
	s.Spec = spec
	s.Mark = d("2000")
	if spec.Strike.Equal(d("75000")) {
		s.Mark = d("900") // the further-out strike is cheaper
	}
	s.Index = d("70000")
	s.Account.MarginRate = decimal.Zero // a bought option uses no margin
	return s
}

func optionOrder(spec instrument.Spec, side order.Side, size, price string) order.Request {
	r := order.Request{ClientID: "o1", Instrument: spec.ID, Side: side, Size: d(size)}
	if price == "" {
		r.Type, r.TimeInForce = order.Market, order.ImmediateOrCancel
		return r
	}
	r.Type, r.Price, r.TimeInForce = order.Limit, d(price), order.GoodTillCancel
	return r
}

func TestLongOptionMustFitTheBudgetByItsPremium(t *testing.T) {
	call := option("72500", instrument.Call)
	g := gate(t, optionLimits())

	// 0.5 BTC at 2000 is a premium of 1000: exactly the budget.
	wantApproved(t, g, optionOrder(call, order.Buy, "0.5", "2000"), optionState(call))
	// 2005 is 1002.5 (and within the collar).
	r := wantRefused(t, g, optionOrder(call, order.Buy, "0.5", "2005"), optionState(call), risk.CodeOptionMaxLoss)
	if r.Layer != risk.LayerStrategy || !r.Threshold.Equal(d("1000")) || !r.Observed.Equal(d("1002.5")) {
		t.Errorf("refusal = %+v", r)
	}

	// Open structures already use part of the budget.
	s := optionState(call)
	s.Strategy.OptionMaxLoss = d("400")
	wantApproved(t, g, optionOrder(call, order.Buy, "0.3", "2000"), s) // 600
	wantRefused(t, g, optionOrder(call, order.Buy, "0.3", "2005"), s, risk.CodeOptionMaxLoss)

	// A market order is priced at the mark.
	wantApproved(t, g, optionOrder(call, order.Buy, "0.5", ""), optionState(call))
	s = optionState(call)
	s.Mark = d("2005")
	wantRefused(t, g, optionOrder(call, order.Buy, "0.5", ""), s, risk.CodeOptionMaxLoss)

	// The premium is converted into the reporting asset.
	s = optionState(call)
	s.QuoteRate = d("0.5")
	wantApproved(t, g, optionOrder(call, order.Buy, "1", "2000"), s) // 2000 USDT is 1000
}

func TestUnsetOptionBudgetRefusesOptionOrders(t *testing.T) {
	call := option("72500", instrument.Call)
	l := optionLimits()
	l.Strategy.OptionMaxLoss = nil
	r := wantRefused(t, gate(t, l), optionOrder(call, order.Buy, "0.5", "2000"), optionState(call), risk.CodeLimitNotConfigured)
	if r.Limit != "strategy.option_max_loss" || r.Layer != risk.LayerStrategy {
		t.Errorf("refusal = %+v", r)
	}
}

func TestShortOptionNeedsADefinedRiskStructure(t *testing.T) {
	short := option("75000", instrument.Call)
	g := gate(t, optionLimits())
	req := optionOrder(short, order.Sell, "0.5", "900")

	// Naked: no structure supplied.
	r := wantRefused(t, g, req, optionState(short), risk.CodeOptionUndefinedRisk)
	if r.Layer != risk.LayerInstrument {
		t.Errorf("layer = %s", r.Layer)
	}
	// A structure that is not bounded is naked however it is described.
	s := optionState(short)
	s.Structure = &risk.OptionStructure{After: risk.RiskOf{Defined: false}}
	wantRefused(t, g, req, s, risk.CodeOptionUndefinedRisk)

	// A bull call spread, bought 72500 at 2000 and sold 75000 at 900, half a BTC.
	long := option("72500", instrument.Call)
	before := risk.StructureBounds([]risk.Leg{{Kind: risk.LegCall, Strike: d("72500"), Long: true, Quantity: d("0.5"), Price: d("2000")}})
	after := risk.StructureBounds([]risk.Leg{
		{Kind: risk.LegCall, Strike: d("72500"), Long: true, Quantity: d("0.5"), Price: d("2000")},
		{Kind: risk.LegCall, Strike: d("75000"), Long: false, Quantity: d("0.5"), Price: d("900")},
	})
	_ = long
	if !after.Bounded() || !after.MaxLoss.Equal(d("550")) || !before.MaxLoss.Equal(d("1000")) {
		t.Fatalf("bounds before %+v, after %+v", before, after)
	}
	s = optionState(short)
	s.Structure = &risk.OptionStructure{Before: before.Risk(d("1")), After: after.Risk(d("1"))}
	wantApproved(t, g, req, s)

}

func TestStructureMaxLossIsTheBudgetAtItsBoundary(t *testing.T) {
	short := option("75000", instrument.Call)
	g := gate(t, optionLimits())
	req := optionOrder(short, order.Sell, "0.5", "900")
	for _, c := range []struct {
		other, maxLoss string
		ok             bool
	}{{"0", "1000", true}, {"0", "1000.01", false}, {"450", "550", true}, {"450.01", "550", false}} {
		s := optionState(short)
		s.Strategy.OptionMaxLoss = d(c.other)
		s.Structure = &risk.OptionStructure{
			Before: risk.RiskOf{Defined: true, MaxLoss: d("0")},
			After:  risk.RiskOf{Defined: true, MaxLoss: d(c.maxLoss)},
		}
		if c.ok {
			wantApproved(t, g, req, s)
		} else {
			wantRefused(t, g, req, s, risk.CodeOptionMaxLoss)
		}
	}
}

func TestAStructureThatShrinksIsNotChargedAgainstTheBudget(t *testing.T) {
	// Over budget already, but the order lowers the structure's maximum loss.
	short := option("75000", instrument.Call)
	g := gate(t, optionLimits())
	s := optionState(short)
	s.Strategy.OptionMaxLoss = d("5000")
	s.Structure = &risk.OptionStructure{
		Before: risk.RiskOf{Defined: true, MaxLoss: d("1000")},
		After:  risk.RiskOf{Defined: true, MaxLoss: d("550")},
	}
	wantApproved(t, g, optionOrder(short, order.Sell, "0.5", "900"), s)
}

func TestClosingTheLongLegOfASpreadIsNotReducing(t *testing.T) {
	// Short the 75000 call, long the 72500 call, a bull call spread. Selling
	// the long leg reduces the position in that instrument but leaves a naked
	// short: it is new risk, and in NoNewRisk it is refused.
	long := option("72500", instrument.Call)
	spread := []risk.Leg{
		{Kind: risk.LegCall, Strike: d("72500"), Long: true, Quantity: d("0.5"), Price: d("2000")},
		{Kind: risk.LegCall, Strike: d("75000"), Long: false, Quantity: d("0.5"), Price: d("900")},
	}
	nakedShort := []risk.Leg{spread[1]}
	before := risk.StructureBounds(spread).Risk(d("1"))
	after := risk.StructureBounds(nakedShort).Risk(d("1"))
	if after.Defined {
		t.Fatal("a naked short call is not defined risk")
	}

	g := gate(t, optionLimits())
	s := optionState(long)
	s.Strategy.Position, s.Account.Position = d("0.5"), d("0.5")
	s.Structure = &risk.OptionStructure{Before: before, After: after}
	req := optionOrder(long, order.Sell, "0.5", "2000")

	s.Kill = risk.NoNewRisk
	wantRefused(t, g, req, s, risk.CodeKillNoNewRisk)
	s.Kill = risk.Armed
	wantRefused(t, g, req, s, risk.CodeOptionUndefinedRisk)

	// Without the structure the gate sees only the instrument, and the same sale
	// is an ordinary reduction.
	s.Structure = nil
	s.Kill = risk.NoNewRisk
	wantApproved(t, g, req, s)
}

func TestBuyingBackTheShortLegOfASpreadIsReducing(t *testing.T) {
	short := option("75000", instrument.Call)
	spread := []risk.Leg{
		{Kind: risk.LegCall, Strike: d("72500"), Long: true, Quantity: d("0.5"), Price: d("2000")},
		{Kind: risk.LegCall, Strike: d("75000"), Long: false, Quantity: d("0.5"), Price: d("900")},
	}
	longOnly := spread[:1]
	before := risk.StructureBounds(spread)
	after := risk.StructureBounds(longOnly)
	// The long call alone can lose its whole premium, more than the spread, yet
	// leaves no exposure the spread did not have: premium is not exposure.
	if !after.MaxLoss.GreaterThan(before.MaxLoss) {
		t.Fatalf("max loss before %s, after %s", before.MaxLoss, after.MaxLoss)
	}
	if !risk.NoMoreExposure(before.Risk(d("1")), after.Risk(d("1"))) {
		t.Fatal("buying back the short leg is a reduction")
	}

	g := gate(t, optionLimits())
	s := optionState(short)
	s.Strategy.Position, s.Account.Position = d("-0.5"), d("-0.5")
	s.Structure = &risk.OptionStructure{Before: before.Risk(d("1")), After: after.Risk(d("1"))}
	s.Kill = risk.NoNewRisk
	wantApproved(t, g, optionOrder(short, order.Buy, "0.5", "900"), s)
}

func TestReducingALongOptionNeedsNoBudget(t *testing.T) {
	call := option("72500", instrument.Call)
	g := gate(t, optionLimits())
	s := optionState(call)
	s.Strategy.Position, s.Account.Position = d("1"), d("1")
	s.Strategy.OptionMaxLoss = d("999999") // far over budget
	s.Kill = risk.NoNewRisk
	wantApproved(t, g, optionOrder(call, order.Sell, "0.5", "2000"), s)
}

func TestOptionExposureUsesTheUnderlyingNotional(t *testing.T) {
	// 0.5 BTC of calls control 35000 of the underlying, which is what the order
	// cap and the exposure limits see; the premium is what the budget sees.
	call := option("72500", instrument.Call)
	l := optionLimits()
	l.Order.MaxNotional = dp("35000")
	wantApproved(t, gate(t, l), optionOrder(call, order.Buy, "0.5", "2000"), optionState(call))
	l.Order.MaxNotional = dp("34999")
	wantRefused(t, gate(t, l), optionOrder(call, order.Buy, "0.5", "2000"), optionState(call), risk.CodeOrderNotionalCap)
}
