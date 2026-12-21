package monitor_test

import (
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/monitor"
	"github.com/GeometerLabs/markets/core/order"
)

func costCfg() monitor.CostConfig { return monitor.DefaultThresholds().Costs }

// costFill describes one fill and its decision in the cost tests. Its zero
// fields take the values of the worked example in the comments: a buy of 1
// BTCUSDT at 60,006 against an arrival of 60,000, a fee of 24 USD where the
// model expected 22.5 USD and 0.5 bps of slippage.
type costFill struct {
	spec     instrument.Spec
	decision string
	trade    string
	side     order.Side
	price    string
	size     string
	fee      money.Amount
	arrival  string
	modelBPS string
	modelFee money.Amount
	liq      order.Liquidity
	kind     order.FillKind
	at       time.Time     // decision time
	delay    time.Duration // from the decision to the fill
}

func (c costFill) input(t *testing.T) monitor.FillCostInput {
	t.Helper()
	if c.spec.ID == "" {
		c.spec = linearFut(t)
	}
	if c.side == "" {
		c.side = order.Buy
	}
	if c.price == "" {
		c.price = "60006"
	}
	if c.size == "" {
		c.size = "1"
	}
	if c.fee.Asset == "" {
		c.fee = usd("24")
	}
	if c.arrival == "" {
		c.arrival = "60000"
	}
	if c.modelBPS == "" {
		c.modelBPS = "0.5"
	}
	if c.modelFee.Asset == "" {
		c.modelFee = usd("22.5")
	}
	if c.liq == "" {
		c.liq = order.Taker
	}
	if c.at.IsZero() {
		c.at = t0
	}
	if c.delay == 0 {
		c.delay = 2 * time.Second
	}
	if c.decision == "" {
		c.decision = "d1"
	}
	if c.trade == "" {
		c.trade = "t1"
	}
	return monitor.FillCostInput{
		Spec: c.spec,
		Fill: order.Fill{Kind: c.kind, ClientID: order.ClientID(c.decision + "-0-1"), VenueOrderID: "v1", TradeID: c.trade, Instrument: c.spec.ID,
			Side: c.side, Price: d(c.price), Size: d(c.size), Fee: c.fee, Liquidity: c.liq, Exchange: c.at.Add(c.delay), Received: c.at.Add(c.delay)},
		DecisionID: c.decision, DecisionAt: c.at, Arrival: d(c.arrival), ModelSlippageBPS: d(c.modelBPS), ModelFee: c.modelFee,
	}
}

func analyze(t *testing.T, cfg monitor.CostConfig, fills ...monitor.FillCostInput) monitor.CostReport {
	t.Helper()
	rep, err := monitor.AnalyzeCosts(monitor.CostInput{Fills: fills}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func amount(t *testing.T, got money.Amount, asset money.Asset, value string) {
	t.Helper()
	if got.Asset != asset || !got.Value.Equal(d(value)) {
		t.Fatalf("amount = %s, want %s %s", got, value, asset)
	}
}

func TestPerFillShortfallOfALinearBuy(t *testing.T) {
	rep := analyze(t, costCfg(), costFill{}.input(t))
	if rep.Fills != 1 || len(rep.PerFill) != 1 || len(rep.Unpriced) != 0 || rep.NonTradeFills != 0 {
		t.Fatalf("report = %+v", rep)
	}
	f := rep.PerFill[0]
	// Notional 1 x 60,000. Slippage 1 x (60,006 - 60,000) = 6; fee 24; shortfall 30.
	// Model: 0.5 bps of 60,000 = 3, plus a fee of 22.5, makes 25.5; excess 4.5.
	amount(t, f.Notional, "USD", "60000")
	amount(t, f.Slippage, "USD", "6")
	amount(t, f.Fee, "USD", "24")
	amount(t, f.Shortfall, "USD", "30")
	amount(t, f.ModelShortfall, "USD", "25.5")
	amount(t, f.Excess, "USD", "4.5")
	for name, p := range map[string][2]float64{
		"slippage bps": {f.SlippageBPS, 1}, "fee bps": {f.FeeBPS, 4}, "shortfall bps": {f.ShortfallBPS, 5},
		"model bps": {f.ModelShortfallBPS, 4.25}, "slippage excess bps": {f.SlippageExcessBPS, 0.5},
		"fee excess bps": {f.FeeExcessBPS, 0.25}, "excess bps": {f.ExcessBPS, 0.75},
	} {
		near(t, name, p[0], p[1], 1e-9)
	}
	if f.DecisionID != "d1" || f.TradeID != "t1" || f.ClientID != "d1-0-1" || f.Instrument != linearFut(t).ID || f.Side != order.Buy ||
		f.Liquidity != order.Taker || f.Day != "2026-10-01" || f.Delay.Std() != 2*time.Second {
		t.Fatalf("identity of the fill cost = %+v", f)
	}
}

func TestPerFillShortfallOfASellAndOfFavourableFills(t *testing.T) {
	// Selling below the arrival price loses the difference: 60,000 - 59,994 = 6.
	rep := analyze(t, costCfg(), costFill{side: order.Sell, price: "59994"}.input(t))
	amount(t, rep.PerFill[0].Slippage, "USD", "6")
	near(t, "sell slippage bps", rep.PerFill[0].SlippageBPS, 1, 1e-9)

	// Selling above it gains: slippage -3, which is -0.5 bps, and the excess over the model's 0.5 is -1 bps.
	rep = analyze(t, costCfg(), costFill{side: order.Sell, price: "60003", fee: usd("0"), modelFee: usd("0")}.input(t))
	f := rep.PerFill[0]
	amount(t, f.Slippage, "USD", "-3")
	amount(t, f.Shortfall, "USD", "-3")
	amount(t, f.ModelShortfall, "USD", "3")
	amount(t, f.Excess, "USD", "-6")
	near(t, "excess bps", f.ExcessBPS, -1, 1e-9)

	// Buying below it gains too.
	rep = analyze(t, costCfg(), costFill{price: "59997", fee: usd("0"), modelFee: usd("0")}.input(t))
	amount(t, rep.PerFill[0].Slippage, "USD", "-3")

	// A fill at the arrival price has no slippage.
	rep = analyze(t, costCfg(), costFill{price: "60000"}.input(t))
	amount(t, rep.PerFill[0].Slippage, "USD", "0")
}

func TestMakerRebate(t *testing.T) {
	// A passive buy 1 below the arrival gains 1; the venue rebated 3 where the model expected 2.4.
	rep := analyze(t, costCfg(), costFill{price: "59999", liq: order.Maker, fee: usd("-3"), modelFee: usd("-2.4"), modelBPS: "0"}.input(t))
	f := rep.PerFill[0]
	amount(t, f.Slippage, "USD", "-1")
	amount(t, f.Fee, "USD", "-3")
	amount(t, f.Shortfall, "USD", "-4")
	amount(t, f.ModelShortfall, "USD", "-2.4")
	amount(t, f.Excess, "USD", "-1.6")
	near(t, "fee excess bps", f.FeeExcessBPS, -0.6/6, 1e-9)
	if f.Liquidity != order.Maker {
		t.Fatalf("liquidity = %s", f.Liquidity)
	}
}

func TestSpotFeeInTheBaseAssetIsValuedAtTheFillPrice(t *testing.T) {
	// Buy 0.5 IDX at 60,010 against 60,000: slippage 5 USD on a notional of 30,000.
	// The venue took 0.0005 IDX, worth 0.0005 x 60,010 = 30.005 USD; the model expected 0.0004 IDX = 24.004 USD.
	in := costFill{spec: spot(t), price: "60010", size: "0.5", fee: money.New("IDX", d("0.0005")), modelFee: money.New("IDX", d("0.0004")), modelBPS: "0"}.input(t)
	rep := analyze(t, costCfg(), in)
	f := rep.PerFill[0]
	amount(t, f.Notional, "USD", "30000")
	amount(t, f.Slippage, "USD", "5")
	amount(t, f.Fee, "USD", "30.005")
	amount(t, f.Shortfall, "USD", "35.005")
	amount(t, f.ModelShortfall, "USD", "24.004")
	amount(t, f.Excess, "USD", "11.001")
	near(t, "fee bps", f.FeeBPS, 30.005/30000*1e4, 1e-9)
}

func TestInverseContractCostsAreInTheSettleAsset(t *testing.T) {
	// 60,000 USD of GLD-INV-FUT bought at 60,006 against an arrival of 60,000. The notional is
	// 60,000 / 60,000 = 1 IDX and the slippage 60,000 x (1/60,000 - 1/60,006) = 6/60,006 IDX.
	in := costFill{spec: inverseFut(t), size: "60000", price: "60006", fee: money.New("GLD", d("0.0001")),
		modelFee: money.New("GLD", d("0.00008")), modelBPS: "0.5"}.input(t)
	rep := analyze(t, costCfg(), in)
	if len(rep.Unpriced) != 0 {
		t.Fatalf("unpriced = %+v", rep.Unpriced)
	}
	f := rep.PerFill[0]
	amount(t, f.Notional, "GLD", "1")
	if f.Slippage.Asset != "GLD" {
		t.Fatalf("slippage asset = %s", f.Slippage.Asset)
	}
	near(t, "slippage IDX", f.Slippage.Value.Float64(), 6.0/60006, 1e-18)
	// The slippage is exact to 40 places: 6/60006 = 0.0000999900009999000099990000999900009999...
	if got := f.Slippage.Value.String(); got != "0.0000999900009999000099990000999900009999" {
		t.Fatalf("slippage = %s", got)
	}
	amount(t, f.Fee, "GLD", "0.0001")
	amount(t, f.ModelShortfall, "GLD", "0.00013") // 0.5 bps of 1 IDX = 0.00005, plus 0.00008
	near(t, "slippage bps", f.SlippageBPS, 6.0/60006*1e4, 1e-9)
	near(t, "fee bps", f.FeeBPS, 1, 1e-9)
	near(t, "excess bps", f.ExcessBPS, (6.0/60006+0.0001-0.00013)*1e4, 1e-9)
}

func TestInverseFeeInTheQuoteAssetIsConvertedAtTheFillPrice(t *testing.T) {
	// A fee in USD on an inverse contract settled in IDX: 6.0006 USD at 60,006 is 0.0001 IDX.
	in := costFill{spec: inverseFut(t), size: "60000", price: "60006", fee: money.New("USD", d("6.0006")), modelFee: money.New("GLD", d("0.0001")), modelBPS: "0"}.input(t)
	rep := analyze(t, costCfg(), in)
	if len(rep.Unpriced) != 0 {
		t.Fatalf("unpriced = %+v", rep.Unpriced)
	}
	amount(t, rep.PerFill[0].Fee, "GLD", "0.0001")
}

func TestLinearOptionCostsUseThePremium(t *testing.T) {
	series := instrument.Series{ExpiryTime: "08:00", Terms: instrument.Terms{
		Venue: "nse", Segment: "options", Kind: instrument.Option, ContractType: instrument.Linear,
		Base: "GLD", Quote: "USD", Settle: "USD", StrikeAsset: "USD", QuantityUnit: instrument.UnitBase,
		PriceTicks: instrument.TickRule{Size: d("5")}, QuantityStep: d("0.01"), MinQuantity: d("0.01"),
		Exercise: instrument.European, Settlement: instrument.Cash}}
	series.ID = series.CanonicalID()
	spec, err := series.Instrument("IDX-261014-72500-C", time.Date(2026, 10, 14, 8, 0, 0, 0, time.UTC), d("72500"), instrument.Call)
	if err != nil {
		t.Fatal(err)
	}
	// Two options bought at a premium of 1,010 against an arrival premium of 1,000: the notional
	// is the premium paid at arrival, 2,000, and the slippage 2 x 10 = 20, which is 100 bps.
	rep := analyze(t, costCfg(), costFill{spec: spec, size: "2", price: "1010", arrival: "1000", fee: usd("2.4"), modelFee: usd("2"), modelBPS: "50"}.input(t))
	if len(rep.Unpriced) != 0 {
		t.Fatalf("unpriced = %+v", rep.Unpriced)
	}
	f := rep.PerFill[0]
	amount(t, f.Notional, "USD", "2000")
	amount(t, f.Slippage, "USD", "20")
	amount(t, f.ModelShortfall, "USD", "12") // 50 bps of 2,000 is 10, plus 2
	amount(t, f.Excess, "USD", "10.4")
	near(t, "slippage bps", f.SlippageBPS, 100, 1e-9)
}

func TestUnpricedFillsAreListedWithTheirReason(t *testing.T) {
	cases := []struct {
		name string
		fill costFill
		mut  func(*monitor.FillCostInput)
		want monitor.UnpricedCode
	}{
		{"no decision", costFill{}, func(in *monitor.FillCostInput) { in.DecisionID = "" }, monitor.UnpricedDecisionMissing},
		{"no decision time", costFill{}, func(in *monitor.FillCostInput) { in.DecisionAt = time.Time{} }, monitor.UnpricedDecisionTimeMissing},
		{"zero arrival", costFill{arrival: "0"}, nil, monitor.UnpricedArrivalMissing},
		{"negative arrival", costFill{arrival: "-5"}, nil, monitor.UnpricedArrivalMissing},
		{"zero price", costFill{price: "0"}, nil, monitor.UnpricedFillInvalid},
		{"zero size", costFill{size: "0"}, nil, monitor.UnpricedFillInvalid},
		{"no side", costFill{}, func(in *monitor.FillCostInput) { in.Fill.Side = "" }, monitor.UnpricedFillInvalid},
		{"fill before the decision", costFill{}, func(in *monitor.FillCostInput) { in.Fill.Exchange = in.DecisionAt.Add(-time.Nanosecond) }, monitor.UnpricedFillBeforeDecision},
		{"fee in an unrelated asset", costFill{fee: money.New("BNB", d("0.01"))}, nil, monitor.UnpricedFeeUnsupported},
		{"modelled fee in an unrelated asset", costFill{modelFee: money.New("BNB", d("0.01"))}, nil, monitor.UnpricedFeeUnsupported},
		{"negative modelled slippage", costFill{modelBPS: "-1"}, nil, monitor.UnpricedCalculationFailed},
	}
	for _, tc := range cases {
		in := tc.fill.input(t)
		if tc.mut != nil {
			tc.mut(&in)
		}
		rep := analyze(t, costCfg(), in)
		if rep.Fills != 0 || len(rep.PerFill) != 0 || len(rep.Unpriced) != 1 {
			t.Fatalf("%s: report = %+v", tc.name, rep)
		}
		u := rep.Unpriced[0]
		if u.Code != tc.want || u.Source != "fill" || u.ID != "t1" || u.Detail == "" || u.Instrument != in.Fill.Instrument {
			t.Fatalf("%s: unpriced = %+v, want code %s", tc.name, u, tc.want)
		}
	}
	// A fee in the quote asset of a linear futures that settles in it is the settle asset itself,
	// but a fee in the base asset of an inverse contract cannot be valued.
	in := costFill{spec: inverseFut(t), size: "60000", fee: money.New("SEC", d("1"))}.input(t)
	if rep := analyze(t, costCfg(), in); len(rep.Unpriced) != 1 || rep.Unpriced[0].Code != monitor.UnpricedFeeUnsupported {
		t.Fatalf("report = %+v", rep)
	}
}

func TestUnpricedFillsDoNotEnterTheStatistics(t *testing.T) {
	good := costFill{trade: "t1", decision: "d1"}.input(t)
	bad := costFill{trade: "t2", decision: "d2", arrival: "0"}.input(t)
	rep := analyze(t, costCfg(), good, bad)
	if rep.Fills != 1 || len(rep.Unpriced) != 1 || rep.Overall.Fills != 1 || rep.Unpriced[0].DecisionID != "d2" {
		t.Fatalf("report = %+v", rep)
	}
}

func TestNonTradeFillsAreCountedAndOutsideTheAnalysis(t *testing.T) {
	trade := costFill{}.input(t)
	liq := costFill{trade: "t2", kind: order.LiquidationFill, decision: "", arrival: "0"}.input(t)
	liq.Fill.ClientID = ""
	rep := analyze(t, costCfg(), trade, liq)
	if rep.Fills != 1 || rep.NonTradeFills != 1 || len(rep.Unpriced) != 0 {
		t.Fatalf("report = %+v", rep)
	}
}

func TestCostReportOfNothingIsEmptyAndSerialisable(t *testing.T) {
	rep := analyze(t, costCfg())
	if rep.Fills != 0 || rep.Overall.Fills != 0 || rep.Alarmed() {
		t.Fatalf("report = %+v", rep)
	}
	if rep.Unpriced == nil || rep.PerFill == nil || rep.ByInstrument == nil || rep.ByDay == nil || rep.Decisions == nil || rep.Funding == nil || rep.Alarms == nil {
		t.Fatalf("an empty list is nil: %+v", rep)
	}
	if rep.Overall.Excess.TDefined || rep.Overall.Excess.N != 0 {
		t.Fatalf("stat of nothing = %+v", rep.Overall.Excess)
	}
}

func TestAnalyzeCostsRejectsAnInvalidConfig(t *testing.T) {
	cfg := costCfg()
	cfg.MinFills = 1
	if _, err := monitor.AnalyzeCosts(monitor.CostInput{}, cfg); !errors.Is(err, monitor.ErrInvalidConfig) {
		t.Fatalf("error %v, want ErrInvalidConfig", err)
	}
}

// ---- statistics -------------------------------------------------------------------

// excessFill is a fill with no slippage and no modelled cost, whose fee is the
// whole excess: on a notional of 60,000 a fee of x USD is x/6 basis points.
func excessFill(t *testing.T, decision, trade string, feeUSDT float64) monitor.FillCostInput {
	t.Helper()
	return costFill{decision: decision, trade: trade, price: "60000", modelBPS: "0", modelFee: usd("0"), fee: usd(fmt.Sprint(feeUSDT))}.input(t)
}

func TestStatisticsByHand(t *testing.T) {
	// Excess of 1, 2, 3 and 6 bps (fees of 6, 12, 18, 36 USD), each fill its own decision.
	// Mean 3, squared deviations 4, 1, 0, 9: SD = sqrt(14/3) = 2.16025, SE = SD/2 = 1.08012, T = 2.77746.
	rep := analyze(t, costCfg(),
		excessFill(t, "d1", "t1", 6), excessFill(t, "d2", "t2", 12), excessFill(t, "d3", "t3", 18), excessFill(t, "d4", "t4", 36))
	s := rep.Overall.Excess
	if s.N != 4 || s.Clusters != 4 || !s.TDefined {
		t.Fatalf("stat = %+v", s)
	}
	near(t, "mean", s.Mean, 3, 1e-9)
	near(t, "sd", s.SD, math.Sqrt(14.0/3), 1e-9)
	near(t, "se", s.SE, math.Sqrt(14.0/3)/2, 1e-9)
	near(t, "t", s.T, 3/(math.Sqrt(14.0/3)/2), 1e-9)
	// All of the excess is fee excess, none slippage.
	near(t, "fee mean", rep.Overall.Fee.Mean, 3, 1e-9)
	near(t, "slippage mean", rep.Overall.Slippage.Mean, 0, 1e-12)
}

func TestStatisticsClusterTheFillsOfOneDecision(t *testing.T) {
	// The same four fills, but 1 and 2 belong to one decision, 3 and 6 to another. Cluster sums of
	// deviations from the mean 3: (1-3)+(2-3) = -3 and (3-3)+(6-3) = 3. With G = 2 clusters and N = 4:
	// Var(mean) = G/(G-1) x (9 + 9) / N^2 = 2 x 18 / 16 = 2.25, SE = 1.5, T = 2.
	rep := analyze(t, costCfg(),
		excessFill(t, "d1", "t1", 6), excessFill(t, "d1", "t2", 12), excessFill(t, "d2", "t3", 18), excessFill(t, "d2", "t4", 36))
	s := rep.Overall.Excess
	if s.N != 4 || s.Clusters != 2 || !s.TDefined {
		t.Fatalf("stat = %+v", s)
	}
	near(t, "mean", s.Mean, 3, 1e-9)
	near(t, "se", s.SE, 1.5, 1e-9)
	near(t, "t", s.T, 2, 1e-9)
	// The plain standard deviation over fills is unchanged.
	near(t, "sd", s.SD, math.Sqrt(14.0/3), 1e-9)
}

func TestStatisticsNeedTwoClusters(t *testing.T) {
	rep := analyze(t, costCfg(), excessFill(t, "d1", "t1", 6), excessFill(t, "d1", "t2", 12))
	s := rep.Overall.Excess
	if s.N != 2 || s.Clusters != 1 || s.TDefined || s.T != 0 || s.SE != 0 {
		t.Fatalf("one decision: stat = %+v", s)
	}
	rep = analyze(t, costCfg(), excessFill(t, "d1", "t1", 6))
	if s := rep.Overall.Excess; s.N != 1 || s.TDefined || s.SD != 0 {
		t.Fatalf("one fill: stat = %+v", s)
	}
}

func TestStatisticsOfEqualExcessAreSaturatedNotInfinite(t *testing.T) {
	// Every fill costs exactly 1 bps more than modelled: zero spread, so the standard error is 0
	// and T is saturated at the largest float, which still serialises.
	var fills []monitor.FillCostInput
	for i := 0; i < 5; i++ {
		fills = append(fills, excessFill(t, fmt.Sprintf("d%d", i), fmt.Sprintf("t%d", i), 6))
	}
	s := analyze(t, costCfg(), fills...).Overall.Excess
	if !s.TDefined || s.SE != 0 || s.T != math.MaxFloat64 {
		t.Fatalf("stat = %+v", s)
	}
	// And a saturated fall below the model is saturated the other way.
	fills = nil
	for i := 0; i < 5; i++ {
		fills = append(fills, excessFill(t, fmt.Sprintf("d%d", i), fmt.Sprintf("t%d", i), -6))
	}
	s = analyze(t, costCfg(), fills...).Overall.Excess
	if !s.TDefined || s.T != -math.MaxFloat64 {
		t.Fatalf("stat = %+v", s)
	}
	// Equal and exactly on the model: T is 0.
	fills = nil
	for i := 0; i < 5; i++ {
		fills = append(fills, excessFill(t, fmt.Sprintf("d%d", i), fmt.Sprintf("t%d", i), 0))
	}
	s = analyze(t, costCfg(), fills...).Overall.Excess
	if !s.TDefined || s.T != 0 || s.Mean != 0 {
		t.Fatalf("stat = %+v", s)
	}
}

func TestAggregatesPerInstrumentAndPerDay(t *testing.T) {
	day2 := t0.Add(24 * time.Hour)
	btcFill := func(decision, trade string, fee float64, at time.Time) monitor.FillCostInput {
		return costFill{decision: decision, trade: trade, price: "60000", modelBPS: "0", modelFee: usd("0"), fee: usd(fmt.Sprint(fee)), at: at}.input(t)
	}
	ethFill := func(decision, trade string, fee float64, at time.Time) monitor.FillCostInput {
		// 2 SEC at 3,000: notional 6,000, so a fee of x USD is 10x/6 bps; make it 1 bps per 0.6 USD.
		return costFill{spec: secFut(t), decision: decision, trade: trade, price: "3000", size: "2", arrival: "3000", modelBPS: "0", modelFee: usd("0"), fee: usd(fmt.Sprint(fee)), at: at}.input(t)
	}
	rep := analyze(t, costCfg(),
		btcFill("d1", "t1", 6, t0),    // 1 bps, day 1
		ethFill("d2", "t2", 1.2, t0),  // 2 bps, day 1
		btcFill("d3", "t3", 18, day2), // 3 bps, day 2
		ethFill("d4", "t4", 3, day2),  // 5 bps, day 2
		btcFill("d5", "t5", 24, day2), // 4 bps, day 2
	)
	if len(rep.ByInstrument) != 2 || rep.ByInstrument[0].Key != string(linearFut(t).ID) || rep.ByInstrument[1].Key != string(secFut(t).ID) {
		// Keys sort as text: nse:nfo:IDX-FUT... is spelled by CanonicalID; assert both are present and sorted.
		keys := []string{rep.ByInstrument[0].Key, rep.ByInstrument[1].Key}
		if !(keys[0] < keys[1]) {
			t.Fatalf("instrument groups not sorted: %v", keys)
		}
	}
	byKey := map[string]monitor.CostGroup{}
	for _, g := range rep.ByInstrument {
		byKey[g.Key] = g
	}
	b, e := byKey[string(linearFut(t).ID)], byKey[string(secFut(t).ID)]
	// IDX: 1, 3, 4 bps -> mean 8/3; SEC: 2, 5 -> mean 3.5.
	if b.Fills != 3 || e.Fills != 2 {
		t.Fatalf("fills per instrument = %d, %d", b.Fills, e.Fills)
	}
	near(t, "idx mean", b.Excess.Mean, 8.0/3, 1e-9)
	near(t, "sec mean", e.Excess.Mean, 3.5, 1e-9)
	near(t, "idx sd", b.Excess.SD, math.Sqrt(((1-8.0/3)*(1-8.0/3)+(3-8.0/3)*(3-8.0/3)+(4-8.0/3)*(4-8.0/3))/2), 1e-9)
	// Exact sums per asset: the fees add as decimals.
	if len(b.ExcessAmount) != 1 {
		t.Fatalf("idx excess amount = %v", b.ExcessAmount)
	}
	amount(t, b.ExcessAmount[0], "USD", "48") // 6 + 18 + 24
	amount(t, e.ExcessAmount[0], "USD", "4.2")
	near(t, "idx mean shortfall bps", b.MeanShortfallBPS, 8.0/3, 1e-9)
	near(t, "idx mean model bps", b.MeanModelBPS, 0, 1e-12)

	if len(rep.ByDay) != 2 || rep.ByDay[0].Key != "2026-10-01" || rep.ByDay[1].Key != "2026-10-02" {
		t.Fatalf("day groups = %+v", rep.ByDay)
	}
	near(t, "day 1 mean", rep.ByDay[0].Excess.Mean, 1.5, 1e-9)
	near(t, "day 2 mean", rep.ByDay[1].Excess.Mean, 4, 1e-9)
	near(t, "overall mean", rep.Overall.Excess.Mean, 3, 1e-9)
	if rep.Overall.Fills != 5 {
		t.Fatalf("overall fills = %d", rep.Overall.Fills)
	}
}

func TestExactSumsOfSmallAmounts(t *testing.T) {
	// 0.1 + 0.2 is exactly 0.3 in decimals.
	rep := analyze(t, costCfg(),
		costFill{decision: "d1", trade: "t1", price: "60000", modelBPS: "0", modelFee: usd("0"), fee: usd("0.1")}.input(t),
		costFill{decision: "d2", trade: "t2", price: "60000", modelBPS: "0", modelFee: usd("0"), fee: usd("0.2")}.input(t))
	amount(t, rep.Overall.ExcessAmount[0], "USD", "0.3")
	amount(t, rep.Overall.Shortfall[0], "USD", "0.3")
	amount(t, rep.Overall.ModelShortfall[0], "USD", "0")
}

func TestSumsAreKeptPerAsset(t *testing.T) {
	rep := analyze(t, costCfg(),
		costFill{decision: "d1", trade: "t1", price: "60000", modelBPS: "0", modelFee: usd("0"), fee: usd("6")}.input(t),
		costFill{decision: "d2", trade: "t2", spec: inverseFut(t), size: "60000", price: "60000", modelBPS: "0", fee: money.New("GLD", d("0.0001")), modelFee: money.New("GLD", d("0"))}.input(t))
	if len(rep.Overall.Shortfall) != 2 || rep.Overall.Shortfall[0].Asset != "GLD" || rep.Overall.Shortfall[1].Asset != "USD" {
		t.Fatalf("shortfall by asset = %v", rep.Overall.Shortfall)
	}
	amount(t, rep.Overall.Shortfall[0], "GLD", "0.0001")
	amount(t, rep.Overall.Shortfall[1], "USD", "6")
}

func TestDelayBetweenDecisionAndFill(t *testing.T) {
	rep := analyze(t, costCfg(),
		costFill{decision: "d1", trade: "t1", delay: time.Second}.input(t),
		costFill{decision: "d1", trade: "t2", delay: 4 * time.Second}.input(t),
		costFill{decision: "d2", trade: "t3", delay: 10 * time.Second}.input(t))
	if len(rep.Decisions) != 2 {
		t.Fatalf("decisions = %+v", rep.Decisions)
	}
	d1, d2 := rep.Decisions[0], rep.Decisions[1]
	if d1.DecisionID != "d1" || d1.Fills != 2 || d1.FirstDelay.Std() != time.Second || d1.LastDelay.Std() != 4*time.Second || d1.MeanDelay.Std() != 2500*time.Millisecond {
		t.Fatalf("d1 timing = %+v", d1)
	}
	if d2.DecisionID != "d2" || d2.Fills != 1 || d2.FirstDelay.Std() != 10*time.Second || d2.LastDelay != d2.FirstDelay || d2.MeanDelay != d2.FirstDelay {
		t.Fatalf("d2 timing = %+v", d2)
	}
	if rep.Delay.Fills != 3 || rep.Delay.Max.Std() != 10*time.Second || rep.Delay.Mean.Std() != 5*time.Second {
		t.Fatalf("delay = %+v", rep.Delay)
	}
	// A fill at the instant of the decision has no delay and is allowed.
	in := costFill{}.input(t)
	in.Fill.Exchange = in.DecisionAt
	rep = analyze(t, costCfg(), in)
	if rep.Fills != 1 || rep.PerFill[0].Delay != 0 {
		t.Fatalf("zero delay: %+v", rep)
	}
}

// ---- the alarm ----------------------------------------------------------------------

// excessSample returns n fills, each its own decision, whose excess in bps
// alternates around mean by spread.
func excessSample(t *testing.T, n int, meanBPS, spreadBPS float64) []monitor.FillCostInput {
	t.Helper()
	out := make([]monitor.FillCostInput, n)
	for i := range out {
		bps := meanBPS + spreadBPS
		if i%2 == 1 {
			bps = meanBPS - spreadBPS
		}
		out[i] = excessFill(t, fmt.Sprintf("d%d", i), fmt.Sprintf("t%d", i), bps*6)
	}
	return out
}

func TestCostAlarmFiresOnSignificantExcess(t *testing.T) {
	cfg := costCfg() // 30 fills, 3 standard errors, 0.5 bps
	rep := analyze(t, cfg, excessSample(t, 30, 2, 1)...)
	s := rep.Overall.Excess
	if s.T <= cfg.AlarmStandardErrors || s.Mean <= cfg.MinExcessBPS {
		t.Fatalf("sample is not a clear excess: %+v", s)
	}
	if !rep.Alarmed() || len(rep.Alarms) < 1 || rep.Alarms[0].Scope != "overall" {
		t.Fatalf("alarms = %+v", rep.Alarms)
	}
	a := rep.Alarms[0]
	if a.Fills != 30 || a.Threshold != 3 || a.T != s.T || a.MeanExcessBPS != s.Mean {
		t.Fatalf("alarm = %+v", a)
	}
	// An excess that is not distinguishable from noise is no alarm: mean 0.2 with spread 2.
	rep = analyze(t, cfg, excessSample(t, 30, 0.2, 2)...)
	if rep.Alarmed() {
		t.Fatalf("noise raised an alarm: %+v", rep.Alarms)
	}
	// Realised below the model is never an alarm, however significant.
	rep = analyze(t, cfg, excessSample(t, 30, -2, 1)...)
	if rep.Alarmed() || rep.Overall.Excess.T > -cfg.AlarmStandardErrors {
		t.Fatalf("savings raised an alarm or are not significant: %+v %+v", rep.Alarms, rep.Overall.Excess)
	}
}

func TestCostAlarmThresholdsAreStrict(t *testing.T) {
	fills := excessSample(t, 30, 2, 1)
	cfg := costCfg()
	s := analyze(t, cfg, fills...).Overall.Excess

	// T exactly at the configured number of standard errors is not above it.
	atT := cfg
	atT.AlarmStandardErrors = s.T
	if analyze(t, atT, fills...).Alarmed() {
		t.Fatal("T equal to the threshold raised an alarm")
	}
	belowT := cfg
	belowT.AlarmStandardErrors = math.Nextafter(s.T, 0)
	if !analyze(t, belowT, fills...).Alarmed() {
		t.Fatal("T just above the threshold raised no alarm")
	}

	// A mean exactly at the economic floor is not above it.
	atFloor := cfg
	atFloor.MinExcessBPS = s.Mean
	if analyze(t, atFloor, fills...).Alarmed() {
		t.Fatal("a mean equal to min_excess_bps raised an alarm")
	}
	belowFloor := cfg
	belowFloor.MinExcessBPS = math.Nextafter(s.Mean, 0)
	if !analyze(t, belowFloor, fills...).Alarmed() {
		t.Fatal("a mean just above min_excess_bps raised no alarm")
	}
}

// With enough fills a negligible excess becomes statistically significant;
// the floor keeps it from being an alarm.
func TestCostAlarmEconomicFloor(t *testing.T) {
	cfg := costCfg()
	cfg.MinExcessBPS = 0.5
	fills := excessSample(t, 400, 0.3, 0.1) // t is about 60, the excess is 0.3 bps
	rep := analyze(t, cfg, fills...)
	if rep.Overall.Excess.T < 20 {
		t.Fatalf("sample is not significant: %+v", rep.Overall.Excess)
	}
	if rep.Alarmed() {
		t.Fatalf("a 0.3 bps excess raised an alarm: %+v", rep.Alarms)
	}
	cfg.MinExcessBPS = 0.2
	if !analyze(t, cfg, fills...).Alarmed() {
		t.Fatal("with a lower floor the same sample must alarm")
	}
}

func TestCostAlarmNeedsMinimumFills(t *testing.T) {
	cfg := costCfg()
	if rep := analyze(t, cfg, excessSample(t, 29, 2, 1)...); rep.Alarmed() {
		t.Fatalf("29 fills raised an alarm: %+v", rep.Alarms)
	}
	if rep := analyze(t, cfg, excessSample(t, 30, 2, 1)...); !rep.Alarmed() {
		t.Fatal("30 fills raised no alarm")
	}
}

func TestCostAlarmPerInstrument(t *testing.T) {
	cfg := costCfg()
	cfg.MinFills = 30
	// 30 IDX fills with a clear excess and 30 SEC fills with none: the IDX group alarms on its own
	// and the pool of both has half the excess.
	fills := excessSample(t, 30, 2, 1)
	for i := 0; i < 30; i++ {
		bps := -0.2
		if i%2 == 1 {
			bps = 0.2
		}
		// 2 SEC at 3,000: x USD is 10x/6 bps, so bps*0.6 USD.
		fills = append(fills, costFill{spec: secFut(t), decision: fmt.Sprintf("e%d", i), trade: fmt.Sprintf("e%d", i), price: "3000", size: "2", arrival: "3000",
			modelBPS: "0", modelFee: usd("0"), fee: usd(fmt.Sprint(bps * 0.6))}.input(t))
	}
	rep := analyze(t, cfg, fills...)
	var scopes []string
	for _, a := range rep.Alarms {
		scopes = append(scopes, a.Scope)
	}
	want := "instrument:" + string(linearFut(t).ID)
	found := false
	for _, s := range scopes {
		if s == want {
			found = true
		}
		if s == "instrument:"+string(secFut(t).ID) {
			t.Fatalf("the quiet instrument alarmed: %v", scopes)
		}
	}
	if !found {
		t.Fatalf("alarms = %v, want %s among them", scopes, want)
	}
}

// ---- funding ------------------------------------------------------------------------

func fundingFlow(id string, inst instrument.ID, amt, modelled string) monitor.FundingInput {
	return monitor.FundingInput{
		Flow:     account.CashFlow{ID: id, Kind: account.Interest, Instrument: inst, Amount: usd(amt), Exchange: t0, Received: t0},
		Modelled: usd(modelled),
	}
}

func TestFundingAgainstTheModel(t *testing.T) {
	idxID := linearFut(t).ID
	rep, err := monitor.AnalyzeCosts(monitor.CostInput{Funding: []monitor.FundingInput{
		fundingFlow("f1", idxID, "-1.5", "-1"), // paid 1.5 where 1 was expected: shortfall 0.5
		fundingFlow("f2", idxID, "0.25", "1"),  // received 0.25 where 1 was expected: shortfall 0.75
		fundingFlow("f3", idxID, "2", "1.5"),   // received more than expected: shortfall -0.5
		fundingFlow("g1", secFut(t).ID, "1", "1"),
	}}, costCfg())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Funding) != 2 || len(rep.Unpriced) != 0 {
		t.Fatalf("funding = %+v unpriced %+v", rep.Funding, rep.Unpriced)
	}
	var g monitor.FundingGroup
	for _, x := range rep.Funding {
		if x.Instrument == idxID {
			g = x
		}
	}
	if g.Payments != 3 || g.Asset != "USD" {
		t.Fatalf("group = %+v", g)
	}
	amount(t, g.Realised, "USD", "0.75")  // -1.5 + 0.25 + 2
	amount(t, g.Modelled, "USD", "1.5")   // -1 + 1 + 1.5
	amount(t, g.Shortfall, "USD", "0.75") // modelled - realised
	// Per-payment shortfalls 0.5, 0.75, -0.5: mean 0.25, SD sqrt(((0.25)^2 + 0.5^2 + 0.75^2)/2) = sqrt(0.4375).
	near(t, "mean", g.Per.Mean, 0.25, 1e-12)
	near(t, "sd", g.Per.SD, math.Sqrt(0.4375), 1e-12)
	if g.Per.N != 3 || g.Per.Clusters != 3 || !g.Per.TDefined {
		t.Fatalf("per-payment stat = %+v", g.Per)
	}
	// Groups are sorted by instrument.
	if rep.Funding[0].Instrument >= rep.Funding[1].Instrument {
		t.Fatalf("funding groups not sorted: %v, %v", rep.Funding[0].Instrument, rep.Funding[1].Instrument)
	}
}

func TestFundingAlarm(t *testing.T) {
	cfg := costCfg() // 10 payments, 3 standard errors
	idxID := linearFut(t).ID
	payments := func(n int) []monitor.FundingInput {
		var in []monitor.FundingInput
		for i := 0; i < n; i++ {
			// Realised 0.4 less than modelled on average, with a spread so the deviation is not zero.
			realised := "-0.9"
			if i%2 == 1 {
				realised = "-1.1"
			}
			in = append(in, fundingFlow(fmt.Sprintf("f%d", i), idxID, realised, "-0.5"))
		}
		return in
	}
	rep, _ := monitor.AnalyzeCosts(monitor.CostInput{Funding: payments(10)}, cfg)
	if len(rep.Alarms) != 1 || rep.Alarms[0].Scope != "funding:"+string(idxID) || rep.Alarms[0].T <= 3 || rep.Alarms[0].Fills != 10 {
		t.Fatalf("alarms = %+v", rep.Alarms)
	}
	// Nine payments are too few.
	rep, _ = monitor.AnalyzeCosts(monitor.CostInput{Funding: payments(9)}, cfg)
	if rep.Alarmed() {
		t.Fatalf("9 payments raised an alarm: %+v", rep.Alarms)
	}
	// Receiving more than the model is no alarm.
	var better []monitor.FundingInput
	for i := 0; i < 10; i++ {
		realised := "-0.1"
		if i%2 == 1 {
			realised = "-0.3"
		}
		better = append(better, fundingFlow(fmt.Sprintf("f%d", i), idxID, realised, "-0.5"))
	}
	if rep, _ = monitor.AnalyzeCosts(monitor.CostInput{Funding: better}, cfg); rep.Alarmed() {
		t.Fatalf("better than modelled raised an alarm: %+v", rep.Alarms)
	}
	// Every payment exactly 0.4 short: no spread, T saturated, still an alarm.
	var flat []monitor.FundingInput
	for i := 0; i < 10; i++ {
		flat = append(flat, fundingFlow(fmt.Sprintf("f%d", i), idxID, "-0.9", "-0.5"))
	}
	rep, _ = monitor.AnalyzeCosts(monitor.CostInput{Funding: flat}, cfg)
	if len(rep.Alarms) != 1 || rep.Alarms[0].T != math.MaxFloat64 {
		t.Fatalf("flat shortfall: alarms = %+v", rep.Alarms)
	}
}

func TestInvalidFundingIsUnpriced(t *testing.T) {
	idxID := linearFut(t).ID
	notFunding := fundingFlow("f1", idxID, "1", "1")
	notFunding.Flow.Kind = account.Fee
	noInstrument := fundingFlow("f2", "", "1", "1")
	otherAsset := fundingFlow("f3", idxID, "1", "1")
	otherAsset.Modelled = money.New("GLD", d("1"))
	good := fundingFlow("f4", idxID, "1", "1")
	rep, err := monitor.AnalyzeCosts(monitor.CostInput{Funding: []monitor.FundingInput{notFunding, noInstrument, otherAsset, good}}, costCfg())
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Unpriced) != 3 || len(rep.Funding) != 1 || rep.Funding[0].Payments != 1 {
		t.Fatalf("report = %+v", rep)
	}
	for i, id := range []string{"f1", "f2", "f3"} {
		u := rep.Unpriced[i]
		if u.Source != "funding" || u.ID != id || u.Code != monitor.UnpricedFundingInvalid || u.Detail == "" {
			t.Fatalf("unpriced %d = %+v", i, u)
		}
	}
}

func TestFundingInTwoAssetsOfOneInstrumentIsKeptApart(t *testing.T) {
	idxID := linearFut(t).ID
	a := fundingFlow("f1", idxID, "1", "1")
	b := monitor.FundingInput{Flow: account.CashFlow{ID: "f2", Kind: account.Interest, Instrument: idxID, Amount: money.New("GLD", d("0.00001"))}, Modelled: money.New("GLD", d("0.00002"))}
	rep, _ := monitor.AnalyzeCosts(monitor.CostInput{Funding: []monitor.FundingInput{a, b}}, costCfg())
	if len(rep.Funding) != 2 || rep.Funding[0].Asset != "GLD" || rep.Funding[1].Asset != "USD" {
		t.Fatalf("funding = %+v", rep.Funding)
	}
}

// ---- passive execution quality ---------------------------------------------------------

func postOnly(id string, size string, sent time.Time, deadline time.Time, crossed string, fills ...order.Fill) monitor.PassiveOrder {
	return monitor.PassiveOrder{ClientID: order.ClientID(id), Instrument: passiveInstrument, PostOnly: true, Size: d(size), SentAt: sent, Deadline: deadline,
		Fills: fills, CrossedSize: d(crossed)}
}

const passiveInstrument instrument.ID = "nse:nfo:IDX-FUT"

func passiveFill(id, size string, at time.Time) order.Fill {
	return order.Fill{ClientID: order.ClientID(id), TradeID: id + at.Format("150405"), Instrument: passiveInstrument, Side: order.Buy, Price: d("60000"), Size: d(size), Fee: usd("0"), Liquidity: order.Maker, Exchange: at}
}

func TestPassiveExecutionQualityByHand(t *testing.T) {
	dl := t0.Add(30 * time.Second)
	orders := []monitor.PassiveOrder{
		// Filled completely in two parts, 4 s and 10 s after it rested.
		postOnly("a", "1", t0, dl, "0", passiveFill("a", "0.4", t0.Add(4*time.Second)), passiveFill("a", "0.6", t0.Add(10*time.Second))),
		// Never filled: crossed the whole 2 after the deadline.
		postOnly("b", "2", t0, dl, "2"),
		// Filled 1 of 3 after 6 s, then crossed the remaining 2.
		postOnly("c", "3", t0, dl, "2", passiveFill("c", "1", t0.Add(6*time.Second))),
		// Filled completely in one part after 20 s.
		postOnly("d", "4", t0, dl, "0", passiveFill("d", "4", t0.Add(20*time.Second))),
		// Not post-only: skipped.
		{ClientID: "e", PostOnly: false, Size: d("9"), SentAt: t0},
	}
	q, err := monitor.PassiveExecutionQuality(orders)
	if err != nil {
		t.Fatal(err)
	}
	if q.Orders != 4 || q.NotPostOnly != 1 || len(q.Rejected) != 0 {
		t.Fatalf("quality = %+v", q)
	}
	// Sent 1 + 2 + 3 + 4 = 10; filled 1 + 0 + 1 + 4 = 6; crossed 0 + 2 + 2 + 0 = 4.
	near(t, "size fill rate", q.SizeFillRate, 0.6, 1e-12)
	near(t, "crossed size share", q.CrossedSizeShare, 0.4, 1e-12)
	// Three of four orders filled at all, two filled completely, two crossed.
	near(t, "any fill share", q.AnyFillShare, 0.75, 1e-12)
	near(t, "full fill share", q.FullFillShare, 0.5, 1e-12)
	near(t, "crossed share", q.CrossedShare, 0.5, 1e-12)
	// First fills at 4, 6 and 20 s: mean 10, median 6, nearest-rank 90th percentile 20, max 20.
	f := q.TimeToFirstFill
	if f.N != 3 || f.Mean.Std() != 10*time.Second || f.Median.Std() != 6*time.Second || f.P90.Std() != 20*time.Second || f.Max.Std() != 20*time.Second {
		t.Fatalf("time to first fill = %+v", f)
	}
	// Complete fills at 10 s (a) and 20 s (d): mean 15, median 15, p90 20.
	c := q.TimeToFullFill
	if c.N != 2 || c.Mean.Std() != 15*time.Second || c.Median.Std() != 15*time.Second || c.P90.Std() != 20*time.Second || c.Max.Std() != 20*time.Second {
		t.Fatalf("time to full fill = %+v", c)
	}
}

func TestPassiveExecutionQualityOfNothing(t *testing.T) {
	q, err := monitor.PassiveExecutionQuality(nil)
	if err != nil {
		t.Fatal(err)
	}
	if q.Orders != 0 || q.SizeFillRate != 0 || q.CrossedShare != 0 || q.TimeToFirstFill.N != 0 || q.Rejected == nil {
		t.Fatalf("quality = %+v", q)
	}
}

func TestPassiveExecutionQualityRejectsInconsistentRecords(t *testing.T) {
	dl := t0.Add(30 * time.Second)
	cases := map[string]monitor.PassiveOrder{
		"no size":                   postOnly("a", "0", t0, dl, "0"),
		"no send time":              postOnly("a", "1", time.Time{}, dl, "0"),
		"fill before the order":     postOnly("a", "1", t0, dl, "0", passiveFill("a", "1", t0.Add(-time.Second))),
		"fill without size":         postOnly("a", "1", t0, dl, "0", passiveFill("a", "0", t0.Add(time.Second))),
		"overfilled":                postOnly("a", "1", t0, dl, "0", passiveFill("a", "1.5", t0.Add(time.Second))),
		"crossed more than is left": postOnly("a", "1", t0, dl, "0.8", passiveFill("a", "0.4", t0.Add(time.Second))),
		"negative crossed":          postOnly("a", "1", t0, dl, "-0.1"),
		"crossed with no deadline":  postOnly("a", "1", t0, time.Time{}, "1"),
	}
	for name, o := range cases {
		q, err := monitor.PassiveExecutionQuality([]monitor.PassiveOrder{o, postOnly("ok", "1", t0, dl, "0", passiveFill("ok", "1", t0.Add(time.Second)))})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if q.Orders != 1 || len(q.Rejected) != 1 || q.Rejected[0].Source != "passive_order" || q.Rejected[0].ID != "a" || q.Rejected[0].Detail == "" {
			t.Fatalf("%s: quality = %+v", name, q)
		}
	}
}
