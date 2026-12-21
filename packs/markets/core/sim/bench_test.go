// From dedun/core/sim/bench_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"testing"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
)

// BenchmarkOnMarketWithOpenPosition measures the per-event cost of a replay
// with one open position and a resting order.
func BenchmarkOnMarketWithOpenPosition(b *testing.B) {
	x := exchange(b, binanceRules(b), "binance", nextBar(b, "1"), sim.Latency{}, map[money.Asset]decimal.Decimal{"USDT": d("1000000")})
	run(b, x, hourBar("binance", perpID, 0, "65000"))
	if ack, _, err := x.Submit(hour(1), market("open", perpID, order.Buy, "1")); err != nil || ack.Status != order.Open {
		b.Fatal(ack, err)
	}
	if ack, _, err := x.Submit(hour(1), limit("rest", perpID, order.Buy, "1", "30000")); err != nil || ack.Status != order.Open {
		b.Fatal(ack, err)
	}
	events := make([]marketdata.Event, 0, b.N)
	for i := 0; i < b.N; i++ {
		events = append(events, hourBar("binance", perpID, 1+i, "65000"))
	}
	b.ResetTimer()
	for _, e := range events {
		if _, err := x.OnMarket(e); err != nil {
			b.Fatal(err)
		}
	}
}
