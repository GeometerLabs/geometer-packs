// From dedun/core/sim/queue_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// queueExchange is walkExchange with a cancel-ahead assumption.
func queueExchange(t *testing.T, q fill.QueueModel) *sim.Exchange {
	t.Helper()
	m, err := fill.NewBookWalk(fill.BookWalkConfig{Slippage: fill.Slippage{FixedBps: d("4"), ImpactBps: d("100")}, Queue: q})
	if err != nil {
		t.Fatal(err)
	}
	x := exchange(t, binanceRules(t), "binance", m, sim.Latency{}, map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
	run(t, x, openingBook())
	return x
}

var proRata = fill.QueueModel{Rule: fill.CancelPower, Power: 1}

// TestQueueCancelsAheadAdvanceTheOrder compares the cancel-ahead
// assumptions on one queue. A bid for 1 joins behind 3 at 65000.0, 3 more
// join behind it, then 2 cancel with no trade. Taken from the back (the
// default) the order still has 3 ahead; pro rata, 1 of the 2 came from ahead,
// leaving 2; with power 2 the runs are equal, so also 1. A sell of 2.5 then
// fills nothing, 0.5 and 0.5 of the order.
func TestQueueCancelsAheadAdvanceTheOrder(t *testing.T) {
	cases := []struct {
		name string
		q    fill.QueueModel
		fill string
	}{
		{"back", fill.QueueModel{}, ""},
		{"pro rata", proRata, "0.5"},
		{"power 2", fill.QueueModel{Rule: fill.CancelPower, Power: 2}, "0.5"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			x := queueExchange(t, c.q)
			submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))
			run(t, x, deltaEvent("binance", perpID, sec(1), levels("65000", "6"), nil))
			run(t, x, deltaEvent("binance", perpID, sec(2), levels("65000", "4"), nil))
			events := run(t, x, tradeEvent("binance", perpID, sec(3), "65000", "2.5", "sell"))
			fs := fills(events)
			switch {
			case c.fill == "" && len(fs) != 0:
				t.Fatalf("filled: %s", dump(events))
			case c.fill != "" && (len(fs) != 1 || fs[0].Size.String() != c.fill || fs[0].Liquidity != order.Maker):
				t.Fatalf("fills = %s, want %s", dump(events), c.fill)
			}
		})
	}
}

// TestQueueTradeIsNotAlsoACancel feeds a trade's book change before the
// trade itself, at one instant, as replays order them. The decrease is
// explained by the trade, so pro rata moves the order forward only by the
// trade: 3 ahead, 2 traded, 1 left; the next sell of 1.5 fills 0.5.
// Attributing the decrease as cancels first would have left nothing ahead
// and filled the order on the first trade.
func TestQueueTradeIsNotAlsoACancel(t *testing.T) {
	x := queueExchange(t, proRata)
	submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))
	run(t, x, deltaEvent("binance", perpID, sec(1), levels("65000", "6"), nil))
	// The delta for the trade, then the trade, both at 2s.
	run(t, x, deltaEvent("binance", perpID, sec(2), levels("65000", "4"), nil))
	if events := run(t, x, tradeEvent("binance", perpID, sec(2), "65000", "2", "sell")); len(fills(events)) != 0 {
		t.Fatalf("the trade's own book change advanced the order: %s", dump(events))
	}
	if f := onlyFill(t, run(t, x, tradeEvent("binance", perpID, sec(3), "65000", "1.5", "sell"))); f.Size.String() != "0.5" {
		t.Fatalf("fill = %+v", f)
	}
}

// TestQueueTradeThenItsBookChange feeds the trade first and its book change
// at a later time: no cancellation is left over, so the order is where the
// trade put it, as under the default.
func TestQueueTradeThenItsBookChange(t *testing.T) {
	for _, q := range []fill.QueueModel{{}, proRata} {
		x := queueExchange(t, q)
		submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))
		run(t, x, deltaEvent("binance", perpID, sec(1), levels("65000", "6"), nil))
		run(t, x, tradeEvent("binance", perpID, sec(2), "65000", "2", "sell"))
		run(t, x, deltaEvent("binance", perpID, sec(3), levels("65000", "4"), nil))
		if f := onlyFill(t, run(t, x, tradeEvent("binance", perpID, sec(4), "65000", "1.5", "sell"))); f.Size.String() != "0.5" {
			t.Fatalf("%s: fill = %+v", q, f)
		}
	}
}

// TestQueueDecreaseInsideAnInstantNets shows only the net change of an
// instant is attributed: a level that drops and comes back within one
// instant cancelled nothing.
func TestQueueDecreaseInsideAnInstantNets(t *testing.T) {
	x := queueExchange(t, proRata)
	submit(t, x, sec(0), limit("q", perpID, order.Buy, "1", "65000"))
	run(t, x, deltaEvent("binance", perpID, sec(1), levels("65000", "6"), nil))
	run(t, x, deltaEvent("binance", perpID, sec(2), levels("65000", "2"), nil))
	run(t, x, deltaEvent("binance", perpID, sec(2), levels("65000", "6"), nil))
	if events := run(t, x, tradeEvent("binance", perpID, sec(3), "65000", "3", "sell")); len(fills(events)) != 0 {
		t.Fatalf("a decrease undone in the same instant advanced the order: %s", dump(events))
	}
}
