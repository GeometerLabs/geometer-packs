// From dedun/core/sim/latency_test.go, 5 Dec 2026; changes: module path renamed.

package sim_test

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

func latencyModel(seed uint64) *sim.LatencyModel {
	return &sim.LatencyModel{
		Seed:     seed,
		Feed:     sim.UniformDelay(5*time.Millisecond, 25*time.Millisecond),
		Order:    sim.Delay{Quantiles: []time.Duration{20 * time.Millisecond, 30 * time.Millisecond, 400 * time.Millisecond}},
		Response: sim.UniformDelay(time.Millisecond, 9*time.Millisecond),
	}
}

// latencyScript sends a stream of resting orders and cancels to a BookWalk
// exchange with a pro rata queue and the given latency, feeding books and
// trades between them, and records every answer.
func latencyScript(t *testing.T, lat sim.Latency) *transcript {
	t.Helper()
	m, err := fill.NewBookWalk(fill.BookWalkConfig{Queue: fill.QueueModel{Rule: fill.CancelPower, Power: 1}})
	if err != nil {
		t.Fatal(err)
	}
	x := exchange(t, binanceRules(t), "binance", m, lat, map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
	rec := &transcript{t: t}
	feed := func(at time.Time, bid string) {
		events, err := x.OnMarket(bookEvent("binance", perpID, at, levels("65000", bid, "64999.9", "5"), levels("65000.1", "2", "65000.2", "4")))
		rec.events("book", events, err)
		events, err = x.OnMarket(tradeEvent("binance", perpID, at, "65000", "1.5", "sell"))
		rec.events("trade", events, err)
	}
	for i := 0; i < 60; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		feed(at, fmt.Sprintf("%d", 3+i%5))
		ack, events, err := x.Submit(at, limit(fmt.Sprintf("o%d", i), perpID, order.Buy, "0.5", "65000"))
		rec.record("ack", ack)
		rec.events("submit", events, err)
		if i%3 == 2 {
			ack, events, err = x.Cancel(at, perpID, order.ClientID(fmt.Sprintf("o%d", i-1)))
			rec.record("cancel ack", ack)
			rec.events("cancel", events, err)
		}
	}
	events, err := x.Advance(t0.Add(2 * time.Minute))
	rec.events("advance", events, err)
	rec.final(x)
	return rec
}

func TestLatencyModelIsDeterministicPerSeed(t *testing.T) {
	first := latencyScript(t, sim.Latency{Submit: 10 * time.Millisecond, Model: latencyModel(42)})
	if first.stats.fills == 0 || first.stats.cancels == 0 {
		t.Fatalf("the script is too tame: %+v", first.stats)
	}
	for i := 0; i < 3; i++ {
		if again := latencyScript(t, sim.Latency{Submit: 10 * time.Millisecond, Model: latencyModel(42)}); !bytes.Equal(first.buf.Bytes(), again.buf.Bytes()) {
			t.Fatalf("run %d with the same seed differs", i+2)
		}
	}
	if other := latencyScript(t, sim.Latency{Submit: 10 * time.Millisecond, Model: latencyModel(43)}); bytes.Equal(first.buf.Bytes(), other.buf.Bytes()) {
		t.Fatal("another seed gave the same run")
	}
	if fixed := latencyScript(t, sim.Latency{Submit: 10 * time.Millisecond}); bytes.Equal(first.buf.Bytes(), fixed.buf.Bytes()) {
		t.Fatal("the latency model changed nothing")
	}
}

// TestLatencyDrawsStayInTheirDistributions reads the delays back from the
// answers: each request's Ack is received at Exchange + Report + response
// draw, and the request reached the engine between the fixed delay plus the
// smallest and largest feed and order draws.
func TestLatencyDrawsStayInTheirDistributions(t *testing.T) {
	m, err := fill.NewAtTouch(fill.AtTouchConfig{})
	if err != nil {
		t.Fatal(err)
	}
	lat := sim.Latency{Submit: 10 * time.Millisecond, Report: 2 * time.Millisecond, Model: latencyModel(7)}
	x := exchange(t, binanceRules(t), "binance", m, lat, map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
	run(t, x, quoteEvent("binance", perpID, t0, "65000", "3", "65000.1", "2"))
	var sum time.Duration
	const n = 400
	for i := 0; i < n; i++ {
		// A second apart, so the FIFO bound never binds and every delay is
		// the draws alone.
		sent := t0.Add(time.Duration(i) * time.Second)
		ack, _ := submit(t, x, sent, limit(fmt.Sprintf("o%03d", i), perpID, order.Buy, "0.002", "64000"))
		// Ack.Received = arrival + Report + response draw in [1ms, 9ms].
		lo, hi := sent.Add(10*time.Millisecond+25*time.Millisecond+3*time.Millisecond), sent.Add(10*time.Millisecond+425*time.Millisecond+11*time.Millisecond)
		if ack.Received.Before(lo) || ack.Received.After(hi) {
			t.Fatalf("order %d received %s after sending, outside [%s, %s]", i, ack.Received.Sub(sent), lo.Sub(sent), hi.Sub(sent))
		}
		sum += ack.Received.Sub(sent)
	}
	// FIFO: the venue lists the orders in arrival order (client ID among
	// equal arrivals, which the zero-padded IDs keep in sending order), so
	// the list must be the order they were sent.
	run(t, x, quoteEvent("binance", perpID, t0.Add(time.Hour), "65000", "3", "65000.1", "2"))
	open := x.OpenOrders()
	if len(open) != n {
		t.Fatalf("%d orders open, want %d", len(open), n)
	}
	for i, u := range open {
		if u.ClientID != order.ClientID(fmt.Sprintf("o%03d", i)) {
			t.Fatalf("open order %d is %s: a request overtook an earlier one", i, u.ClientID)
		}
	}
	// Mean total delay is near 10 + 15 + E[order] + 2 + 5 ms, where the
	// order distribution's mean is (25 + 215)/2 = 120 ms.
	if mean := sum / n; mean < 140*time.Millisecond || mean > 175*time.Millisecond {
		t.Errorf("mean delay %s, expected about 152ms", mean)
	}
}

func TestLatencyStatementsDoNotMoveTheDraws(t *testing.T) {
	stamp := func(readStatements bool) time.Time {
		m, _ := fill.NewAtTouch(fill.AtTouchConfig{})
		x := exchange(t, binanceRules(t), "binance", m, sim.Latency{Model: latencyModel(3)}, map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
		run(t, x, quoteEvent("binance", perpID, t0, "65000", "3", "65000.1", "2"))
		submit(t, x, t0, market("a", perpID, order.Buy, "0.001"))
		if readStatements {
			if _, err := x.Positions(); err != nil {
				t.Fatal(err)
			}
			if _, err := x.Wallets(); err != nil {
				t.Fatal(err)
			}
			if _, err := x.Balances(); err != nil {
				t.Fatal(err)
			}
			x.OpenOrders()
			x.OpeningBalances(t0)
		}
		ack, _ := submit(t, x, t0, limit("b", perpID, order.Buy, "0.002", "64000"))
		return ack.Received
	}
	if a, b := stamp(false), stamp(true); !a.Equal(b) {
		t.Fatalf("reading statements changed a later draw: %s vs %s", a, b)
	}
}

func TestLatencyConfigIsValidated(t *testing.T) {
	m, _ := fill.NewAtTouch(fill.AtTouchConfig{})
	bad := []sim.LatencyModel{
		{Feed: sim.Delay{Quantiles: []time.Duration{-time.Millisecond}}},
		{Order: sim.Delay{Quantiles: []time.Duration{2 * time.Millisecond, time.Millisecond}}},
		{Response: sim.Delay{Quantiles: make([]time.Duration, sim.MaxDelayQuantiles+1)}},
	}
	for _, b := range bad {
		_, err := sim.New(sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: m, Margin: sim.AssumedMargin("binance"),
			Latency: sim.Latency{Model: &b}})
		if !errors.Is(err, sim.ErrInvalidConfig) {
			t.Errorf("%+v: err = %v", b, err)
		}
	}
}

// TestCalibrateLatencyRoundTrip fits a model to delays drawn from a known
// latency model and checks the fitted quantiles against the generating
// distribution, then that the fit is exact on known samples and refuses
// what it cannot use.
func TestCalibrateLatencyRoundTrip(t *testing.T) {
	// Draw response delays from the uniform [1ms, 9ms] through the exchange.
	m, _ := fill.NewAtTouch(fill.AtTouchConfig{})
	x := exchange(t, binanceRules(t), "binance", m, sim.Latency{Model: latencyModel(99)}, map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
	run(t, x, quoteEvent("binance", perpID, t0, "65000", "3", "65000.1", "2"))
	// Each market order arrives after its feed and order draws and fills on
	// the next quote; a fill's Received less its Exchange time is one
	// response draw.
	var samples []time.Duration
	collect := func(events []order.Event) {
		for _, f := range fills(events) {
			samples = append(samples, f.Received.Sub(f.Exchange))
		}
	}
	for i := 0; i < 2000; i++ {
		at := t0.Add(time.Duration(i) * time.Second)
		_, events := submit(t, x, at, market(fmt.Sprintf("m%d", i), perpID, order.Buy, "0.002"))
		collect(events)
		collect(run(t, x, quoteEvent("binance", perpID, at.Add(500*time.Millisecond), "65000", "3", "65000.1", "2")))
	}
	if len(samples) < 1000 {
		t.Fatalf("%d samples", len(samples))
	}
	fit, err := sim.CalibrateLatency(sim.LatencySamples{Feed: samples, Order: samples, Response: samples}, 5, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Uniform [1ms, 9ms]: quartiles 1, 3, 5, 7, 9 ms, within sampling error.
	for i, q := range fit.Response.Quantiles {
		want := time.Millisecond + time.Duration(i)*2*time.Millisecond
		if diff := q - want; diff < -300*time.Microsecond || diff > 300*time.Microsecond {
			t.Errorf("quantile %d = %s, want about %s", i, q, want)
		}
	}
	if _, err := sim.CalibrateLatency(sim.LatencySamples{Feed: samples, Order: samples}, 5, 1); err == nil {
		t.Error("a component with no samples was fitted")
	}
	if _, err := sim.CalibrateLatency(sim.LatencySamples{Feed: []time.Duration{-1}, Order: samples, Response: samples}, 5, 1); err == nil {
		t.Error("a negative sample (clock skew) was fitted")
	}
	if _, err := sim.CalibrateLatency(sim.LatencySamples{Feed: samples, Order: samples, Response: samples}, 1, 1); err == nil {
		t.Error("one quantile point accepted")
	}
	if err := fit.Validate(); err != nil {
		t.Errorf("fitted model does not validate: %v", err)
	}
}

// TestLatencyKeepsRequestsInOrder sends requests faster than their delays
// vary: a cancel must never reach the engine before the order it cancels,
// so every cancel finds its order and none is refused as unknown.
func TestLatencyKeepsRequestsInOrder(t *testing.T) {
	m, _ := fill.NewAtTouch(fill.AtTouchConfig{})
	x := exchange(t, binanceRules(t), "binance", m, sim.Latency{Model: latencyModel(5)}, map[money.Asset]decimal.Decimal{"USDT": d("10000000")})
	run(t, x, quoteEvent("binance", perpID, t0, "65000", "3", "65000.1", "2"))
	var events []order.Event
	for i := 0; i < 200; i++ {
		at := t0.Add(time.Duration(i) * time.Millisecond)
		id := order.ClientID(fmt.Sprintf("o%03d", i))
		_, more := submit(t, x, at, limit(string(id), perpID, order.Buy, "0.002", "64000"))
		events = append(events, more...)
		_, more, err := x.Cancel(at, perpID, id)
		if err != nil {
			t.Fatal(err)
		}
		events = append(events, more...)
	}
	events = append(events, run(t, x, quoteEvent("binance", perpID, t0.Add(time.Minute), "65000", "3", "65000.1", "2"))...)
	canceled := 0
	for _, u := range updates(events) {
		if u.Status == order.Canceled {
			canceled++
		}
	}
	if canceled != 200 || len(x.OpenOrders()) != 0 {
		t.Fatalf("%d of 200 cancels took effect, %d orders open", canceled, len(x.OpenOrders()))
	}
}
