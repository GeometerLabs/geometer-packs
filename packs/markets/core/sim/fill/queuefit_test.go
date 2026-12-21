// From dedun/core/sim/fill/queuefit_test.go, 5 Dec 2026; changes: module path renamed.

package fill_test

import (
	"strconv"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// splitmix is SplitMix64 (Steele, Lea and Flood, OOPSLA 2014), a seeded
// generator for synthetic test data.
type splitmix struct{ s uint64 }

func (r *splitmix) next() uint64 {
	r.s += 0x9e3779b97f4a7c15
	z := r.s
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// unit is a uniform draw in [0, 1).
func (r *splitmix) unit() float64 { return float64(r.next()>>11) / (1 << 53) }

func (r *splitmix) intn(n int) int { return int(r.next() % uint64(n)) }

var (
	qt0    = time.Date(2026, 3, 2, 0, 0, 0, 0, time.UTC)
	lotted = instrument.Spec{ID: "x:perpetual:T-U:U", Terms: instrument.Terms{PriceTicks: instrument.TickRule{Size: d("0.1")}, QuantityStep: d("0.001")}}
)

func qtimes(at time.Time) marketdata.Times { return marketdata.Times{Exchange: at, Received: at} }

func bidLevel(at time.Time, size int, snapshot bool) marketdata.Event {
	bids := []marketdata.Level{{Price: d("100"), Size: decimal.FromInt(int64(size))}}
	if snapshot {
		return marketdata.Event{Kind: marketdata.KindBook, Venue: "x", Book: &marketdata.Book{Instrument: lotted.ID, Bids: bids,
			Asks: []marketdata.Level{{Price: d("100.1"), Size: d("50")}}, Times: qtimes(at)}}
	}
	return marketdata.Event{Kind: marketdata.KindBookDelta, Venue: "x", BookDelta: &marketdata.BookDelta{Instrument: lotted.ID, Bids: bids, Times: qtimes(at)}}
}

func sellTrade(at time.Time, size int, n int) marketdata.Event {
	return marketdata.Event{Kind: marketdata.KindTrade, Venue: "x", Trade: &marketdata.Trade{Instrument: lotted.ID, ID: strconv.Itoa(n),
		Price: d("100"), Size: decimal.FromInt(int64(size)), Aggressor: marketdata.Sell, Times: qtimes(at)}}
}

// trueQueue generates one case from a stochastic queue whose cancellations
// come from ahead of the order with probability f(F)/(f(F)+f(B)), f(x) = x^n,
// one lot at a time (power 0 means always from the back). The feed shows the
// public volume only, as a replay of recorded data does.
func trueQueue(r *splitmix, power int) fill.QueueCase {
	front, back, remaining := 2+r.intn(7), 0, 1
	arrival := qt0.Add(time.Second)
	c := fill.QueueCase{
		Order: fill.Order{ID: "o", Spec: lotted, Side: order.Buy, Type: order.Limit, Limit: d("100"),
			TimeInForce: order.GoodTillCancel, Remaining: d("1"), Arrival: arrival},
		Events: []marketdata.Event{bidLevel(qt0, front, true)},
		End:    arrival.Add(10 * time.Minute),
	}
	pow := func(x int) float64 {
		v := 1.0
		for i := 0; i < power; i++ {
			v *= float64(x)
		}
		return v
	}
	for step := 1; step <= 600 && remaining > 0; step++ {
		at := arrival.Add(time.Duration(step) * time.Second)
		switch u := r.unit(); {
		case u < 0.35:
			back += 1 + r.intn(3)
			c.Events = append(c.Events, bidLevel(at, front+back, false))
		case u < 0.8:
			if front+back == 0 {
				continue
			}
			ahead := power > 0 && front > 0 && r.unit() < pow(front)/(pow(front)+pow(back))
			if ahead || back == 0 {
				front--
			} else {
				back--
			}
			c.Events = append(c.Events, bidLevel(at, front+back, false))
		default:
			size := 1 + r.intn(2)
			left := size
			take := min(left, front)
			front, left = front-take, left-take
			take = min(left, remaining)
			remaining, left = remaining-take, left-take
			back -= min(left, back)
			if remaining == 0 {
				c.Filled = at
			}
			// The book change first, then the trade, as replays order them.
			c.Events = append(c.Events, bidLevel(at, front+back, false), sellTrade(at, size, step))
		}
	}
	return c
}

// TestCalibrateQueueRecoversTheCancelRule fits cases from a stochastic queue
// whose cancellations really happen at the back, or really happen pro rata
// (one lot at a time, from ahead with probability F/(F+B)), and recovers the
// rule. For a stochastic queue with a strong power (2 or 3) the best
// deterministic replay is pro rata instead: the simulator moves the order by
// each cancellation's expected share, and the expected path of a
// winner-take-all queue predicts fill times less well than the pro rata one
// does. The calibration's target is the simulator's fill times, so that is
// the right answer for it; TestCalibrateQueueIsExactOnItsOwnModel shows every
// power is recovered when the evidence follows the deterministic model.
func TestCalibrateQueueRecoversTheCancelRule(t *testing.T) {
	candidates := []fill.QueueModel{{}, {Rule: fill.CancelPower, Power: 1}, {Rule: fill.CancelPower, Power: 2}, {Rule: fill.CancelPower, Power: 3}}
	for _, truth := range []struct {
		power int
		want  fill.QueueModel
	}{
		{0, fill.QueueModel{}},
		{1, fill.QueueModel{Rule: fill.CancelPower, Power: 1}},
	} {
		r := &splitmix{s: 20261016 + uint64(truth.power)}
		var cases []fill.QueueCase
		for range 400 {
			cases = append(cases, trueQueue(r, truth.power))
		}
		fit, err := fill.CalibrateQueue(cases, candidates)
		if err != nil {
			t.Fatal(err)
		}
		if fit.Best != truth.want {
			t.Errorf("truth power %d: fitted %s; scores %+v", truth.power, fit.Best, fit.Scores)
		}
		// Determinism: the same evidence gives the same fit, byte for byte.
		again, _ := fill.CalibrateQueue(cases, candidates)
		for i := range fit.Scores {
			if fit.Scores[i] != again.Scores[i] {
				t.Fatalf("scores differ between runs: %+v vs %+v", fit.Scores[i], again.Scores[i])
			}
		}
	}
}

// replayFill runs a case's feed through BookWalk with a model and returns
// when it fills the order, the deterministic "truth" of a self-consistency
// check.
func replayFill(t *testing.T, c fill.QueueCase, q fill.QueueModel) time.Time {
	t.Helper()
	m, err := fill.NewBookWalk(fill.BookWalkConfig{Queue: q})
	if err != nil {
		t.Fatal(err)
	}
	remaining, arrived := c.Order.Remaining, false
	for _, e := range c.Events {
		if !arrived && !e.AvailableAt().Before(c.Order.Arrival) {
			if _, err := m.Arrive(c.Order); err != nil {
				t.Fatal(err)
			}
			arrived = true
		}
		m.Observe(e)
		if !arrived {
			continue
		}
		o := c.Order
		o.Remaining = remaining
		rs, err := m.Match(e, []fill.Order{o})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rs {
			for _, ex := range r.Executions {
				remaining = remaining.Sub(ex.Size)
			}
		}
		if !remaining.IsPositive() {
			return e.AvailableAt()
		}
	}
	return time.Time{}
}

func TestCalibrateQueueIsExactOnItsOwnModel(t *testing.T) {
	candidates := []fill.QueueModel{{}, {Rule: fill.CancelPower, Power: 1}, {Rule: fill.CancelPower, Power: 2}, {Rule: fill.CancelPower, Power: 3}}
	r := &splitmix{s: 7}
	var feeds []fill.QueueCase
	for range 200 {
		feeds = append(feeds, trueQueue(r, 2))
	}
	for _, truth := range candidates {
		cases := make([]fill.QueueCase, len(feeds))
		for i, c := range feeds {
			c.Filled = replayFill(t, c, truth)
			cases[i] = c
		}
		fit, err := fill.CalibrateQueue(cases, candidates)
		if err != nil {
			t.Fatal(err)
		}
		best := fit.Scores[0]
		for _, s := range fit.Scores {
			if s.Model == fit.Best {
				best = s
			}
		}
		if fit.Best != truth || best.MeanError != 0 || best.Agree != len(cases) {
			t.Errorf("truth %s: fitted %s; scores %+v", truth, fit.Best, fit.Scores)
		}
	}
}

func TestCalibrateQueueRefusesBadEvidence(t *testing.T) {
	good := trueQueue(&splitmix{s: 1}, 1)
	candidates := []fill.QueueModel{{}}
	if _, err := fill.CalibrateQueue(nil, candidates); err == nil {
		t.Error("no cases accepted")
	}
	crossing := good
	crossing.Order.Limit = d("100.1") // marketable against the ask
	crossing.Order.Spec = lotted
	if _, err := fill.CalibrateQueue([]fill.QueueCase{crossing}, candidates); err == nil {
		t.Error("a crossing order says nothing about the queue and must be refused")
	}
	ioc := good
	ioc.Order.TimeInForce = order.ImmediateOrCancel
	if _, err := fill.CalibrateQueue([]fill.QueueCase{ioc}, candidates); err == nil {
		t.Error("an immediate order accepted")
	}
	late := good
	late.Filled = late.End.Add(time.Second)
	if _, err := fill.CalibrateQueue([]fill.QueueCase{late}, candidates); err == nil {
		t.Error("a fill after End accepted")
	}
	if _, err := fill.CalibrateQueue([]fill.QueueCase{good}, []fill.QueueModel{{Rule: "front"}}); err == nil {
		t.Error("an invalid candidate accepted")
	}
}

// TestCalibrateQueueTakesTheOrderOutOfItsOwnFeed replays a live case whose
// feed counts the order in its level: with FeedShowsOrder the replay sees the
// same public queue as the synthetic feed without the order.
func TestCalibrateQueueTakesTheOrderOutOfItsOwnFeed(t *testing.T) {
	c := trueQueue(&splitmix{s: 11}, 1)
	c.Filled = replayFill(t, c, fill.QueueModel{Rule: fill.CancelPower, Power: 1})
	live := c
	live.FeedShowsOrder = true
	live.Events = nil
	remaining := c.Order.Remaining
	for _, e := range c.Events {
		if !e.AvailableAt().Before(c.Order.Arrival) && remaining.IsPositive() && e.BookDelta != nil {
			b := *e.BookDelta
			b.Bids = []marketdata.Level{{Price: b.Bids[0].Price, Size: b.Bids[0].Size.Add(remaining)}}
			e.BookDelta = &b
		}
		if !c.Filled.IsZero() && !e.AvailableAt().Before(c.Filled) {
			remaining = decimal.Zero
		}
		live.Events = append(live.Events, e)
	}
	fit, err := fill.CalibrateQueue([]fill.QueueCase{live}, []fill.QueueModel{{Rule: fill.CancelPower, Power: 1}})
	if err != nil {
		t.Fatal(err)
	}
	if fit.Scores[0].MeanError != 0 {
		t.Fatalf("the order's own size was read as public volume: %+v", fit.Scores[0])
	}
}
