// Purpose: Tests for stop-loss (StopMarket / StopLimit) crossing, tick grid
// enforcement and conservative tick rounding, exchange circuit-limit bands,
// adverse spread/slippage modeling, and core/decimal + core/money + core/order
// integration.
package paperfill

import (
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

func TestStopMarketAndStopLimitCrossing(t *testing.T) {
	// Sell SL-M at trigger ₹99.50: does not trigger while LTP is ₹99.90.
	b1 := depthBook(t0)
	b1.LTP = 9990
	res := match(t, Intent{Side: Sell, Kind: StopMarket, Trigger: 9950, Units: 50}, b1, nil, t0)
	if res.State != StateResting || res.Filled != 0 || res.Events[0].Reason != ReasonStopNotTriggered {
		t.Fatalf("untriggered SL-M = %+v", res)
	}

	// Next tick: LTP drops to ₹99.50 -> triggers and walks bids (40 @ 9980, 10 @ 9960).
	rested := t0
	b2 := depthBook(t0.Add(2 * time.Second))
	b2.LTP = 9950
	res = match(t, Intent{Side: Sell, Kind: StopMarket, Trigger: 9950, Units: 50, RestingSince: &rested}, b2, nil, t0.Add(3*time.Second))
	checkFills(t, res, want{40, 9980, 0}, want{10, 9960, 1})
	if res.State != StateFilled || fills(res)[0].Basis != BasisStopTrigger {
		t.Fatalf("triggered SL-M = %+v", res)
	}
	if !contains(res.Assumptions, AssumeStopTriggered) {
		t.Fatalf("expected AssumeStopTriggered in %v", res.Assumptions)
	}

	// Buy SL-L at trigger ₹100.20, limit ₹100.50: triggers when LTP >= 100.20,
	// takes 50 @ 100.00 and 75 @ 100.50, rests remaining 25 at limit 100.50.
	b3 := depthBook(t0.Add(4 * time.Second))
	b3.LTP = 10025
	res = match(t, Intent{Side: Buy, Kind: StopLimit, Trigger: 10020, Limit: 10050, Units: 150, RestingSince: &rested}, b3, nil, t0.Add(5*time.Second))
	checkFills(t, res, want{50, 10000, 0}, want{75, 10050, 1})
	if res.State != StateResting || res.Remaining != 25 {
		t.Fatalf("triggered SL-L = %+v", res)
	}
}

func TestTickRoundingAndOffTickRejection(t *testing.T) {
	// NSE 5-paisa tick grid (₹0.05 = 5 paise).
	if got := RoundToTick(10002, 5, Buy); got != 10005 {
		t.Errorf("Buy RoundToTick(10002, 5) = %d, want 10005", got)
	}
	if got := RoundToTick(10002, 5, Sell); got != 10000 {
		t.Errorf("Sell RoundToTick(10002, 5) = %d, want 10000", got)
	}
	if got := RoundToTick(10005, 5, Buy); got != 10005 {
		t.Errorf("on-tick RoundToTick = %d, want 10005", got)
	}

	b := depthBook(t0)
	b.TickSize = 5
	// Off-tick limit price ₹100.02 rejected.
	res := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10002, Units: 10}, b, nil, t0)
	if res.State != StateRejected || !strings.Contains(res.Events[0].Reason, ReasonOffTick) {
		t.Fatalf("off-tick limit = %+v", res)
	}
	// On-tick limit price ₹100.00 accepted and fills.
	res = match(t, Intent{Side: Buy, Kind: Limit, Limit: 10000, Units: 10}, b, nil, t0)
	if res.State != StateFilled {
		t.Fatalf("on-tick limit = %+v", res)
	}
}

func TestCircuitLimitAwareness(t *testing.T) {
	band := &PriceBand{Lower: 9960, Upper: 10050}
	b := depthBook(t0)
	b.PriceBand = band

	// Limit above upper circuit rejected.
	res := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10100, Units: 10}, b, nil, t0)
	if res.State != StateRejected || !strings.Contains(res.Events[0].Reason, ReasonCircuitLimit) {
		t.Fatalf("limit above upper circuit = %+v", res)
	}

	// Market buy walks levels inside band (50 @ 10000, 75 @ 10050) and stops before ask @ 10100 (above upper circuit).
	res = match(t, Intent{Side: Buy, Kind: Market, Units: 150}, b, nil, t0)
	checkFills(t, res, want{50, 10000, 0}, want{75, 10050, 1})
	if res.State != StateCancelled || res.Remaining != 25 {
		t.Fatalf("market capped by upper circuit = %+v", res)
	}

	// Market close sweep penalty cannot breach lower circuit.
	res = match(t, Intent{Side: Sell, Kind: Market, Units: 100, AllowIndicative: true, Sweep: true, SweepPenalty: 50}, b, nil, t0)
	// Bids inside band [9960, 10050]: 40 @ 9980, 30 @ 9960; remaining 30 swept clamped to lower circuit 9960.
	checkFills(t, res, want{40, 9980, 0}, want{30, 9960, 1}, want{30, 9960, -1})
}

func TestSlippageAndSpreadModeling(t *testing.T) {
	b := depthBook(t0)
	b.TickSize = 5

	// Market buy with 10 bps adverse slippage: 10000 * 1.001 = 10010 (on 5-paisa tick).
	res := match(t, Intent{Side: Buy, Kind: Market, Units: 50, Slippage: SlippageModel{SlippageBps: 10}}, b, nil, t0)
	checkFills(t, res, want{50, 10010, 0})
	if !contains(res.Assumptions, AssumeSlippageModel) {
		t.Fatalf("expected AssumeSlippageModel in %v", res.Assumptions)
	}

	// Limit buy with slippage still respects the order's limit price (never fills worse than limit).
	res = match(t, Intent{Side: Buy, Kind: Limit, Limit: 10005, Units: 50, Slippage: SlippageModel{SlippageBps: 10}}, b, nil, t0)
	checkFills(t, res, want{50, 10005, 0})

	// Indicative close with half-spread widening on halted book: LTP 9990, sell with 20 bps half-spread -> 9990 - 20 = 9970 (worse than best bid 9980, so 9970 kept).
	halted := depthBook(t0)
	halted.Halted = true
	res = match(t, Intent{Side: Sell, Kind: Market, Units: 10, AllowIndicative: true, Slippage: SlippageModel{HalfSpreadBps: 20}}, halted, nil, t0)
	checkFills(t, res, want{10, 9970, -1})
}

func TestMarketsTypeAdapters(t *testing.T) {
	p, ok := PriceFromDecimal(decimal.MustParse("123.45"))
	if !ok || p != 12345 {
		t.Fatalf("PriceFromDecimal(123.45) = %d, %v", p, ok)
	}
	if _, ok := PriceFromDecimal(decimal.MustParse("123.455")); ok {
		t.Fatal("sub-paisa decimal accepted")
	}
	amt := p.ToMoney(money.Asset("INR"))
	if amt.String() != "123.45 INR" {
		t.Errorf("ToMoney = %q, want 123.45 INR", amt.String())
	}
	if SideFromOrder(order.Buy) != Buy || SideFromOrder(order.Sell) != Sell {
		t.Error("SideFromOrder mismatch")
	}
	if KindFromOrder(order.Market) != Market || KindFromOrder(order.Limit) != Limit || KindFromOrder(order.StopMarket) != StopMarket {
		t.Error("KindFromOrder mismatch")
	}
}
