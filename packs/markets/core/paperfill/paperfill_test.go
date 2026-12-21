// From fairstake/trader/pkg/paperfill/paperfill_test.go, 6 Dec 2026; changes:
// adapted to core/paperfill Paise type and Markets module path.
package paperfill

import (
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 10, 9, 4, 0, 0, 0, time.UTC) // 09:30 IST

func depthBook(at time.Time) *Book {
	return &Book{
		Symbol: "SYNTH_IDX_OPT",
		Bids:   []Level{{Price: 9980, Units: 40}, {Price: 9960, Units: 30}, {Price: 9940, Units: 500}},
		Asks:   []Level{{Price: 10000, Units: 50}, {Price: 10050, Units: 75}, {Price: 10100, Units: 100}},
		LTP:    9990, Depth: true, SourceTime: at, SourceClock: "exchange",
	}
}

func match(t *testing.T, in Intent, b *Book, c Consumed, clock time.Time) Result {
	t.Helper()
	res, err := Match(in, b, c, clock, DefaultPolicy())
	if err != nil {
		t.Fatalf("Match: %v", err)
	}
	return res
}

func fills(res Result) []Event {
	var out []Event
	for _, e := range res.Events {
		if e.Kind == EventFill {
			out = append(out, e)
		}
	}
	return out
}

type want struct {
	units int64
	price Paise
	level int
}

func checkFills(t *testing.T, res Result, w ...want) {
	t.Helper()
	got := fills(res)
	if len(got) != len(w) {
		t.Fatalf("fills = %+v, want %d", got, len(w))
	}
	for i := range w {
		if got[i].Units != w[i].units || got[i].Price != w[i].price || got[i].Level != w[i].level {
			t.Errorf("fill %d = %d @ %d (level %d), want %d @ %d (level %d)", i, got[i].Units, got[i].Price, got[i].Level, w[i].units, w[i].price, w[i].level)
		}
		if got[i].Notional != Paise(int64(w[i].price)*w[i].units) {
			t.Errorf("fill %d notional %d, want %d", i, got[i].Notional, int64(w[i].price)*w[i].units)
		}
	}
}

func TestMarketBuyWalksTheAsks(t *testing.T) {
	res := match(t, Intent{OrderID: "o", LegID: "l", Side: Buy, Kind: Market, Units: 150}, depthBook(t0), nil, t0.Add(time.Second))
	checkFills(t, res, want{50, 10000, 0}, want{75, 10050, 1}, want{25, 10100, 2})
	if res.State != StateFilled || res.Filled != 150 || res.Remaining != 0 || res.Fidelity != FidelityDepth {
		t.Fatalf("result = %+v", res)
	}
	var notional Paise
	for _, f := range fills(res) {
		notional += f.Notional
		if f.Basis != BasisWalk || f.Fidelity != FidelityDepth {
			t.Errorf("fill basis %q fidelity %q", f.Basis, f.Fidelity)
		}
	}
	if notional != 1506250 {
		t.Fatalf("notional %d, want 1506250", notional)
	}
	if len(res.Takes) != 3 || res.Takes[2] != (Take{Symbol: "SYNTH_IDX_OPT", Side: AskSide, Price: 10100, Units: 25, At: t0.Add(time.Second)}) {
		t.Fatalf("takes = %+v", res.Takes)
	}
}

func TestSellLimitTakesWithinItsLimitAndRests(t *testing.T) {
	clock := t0.Add(time.Second)
	res := match(t, Intent{Side: Sell, Kind: Limit, Limit: 9950, Units: 100}, depthBook(t0), nil, clock)
	checkFills(t, res, want{40, 9980, 0}, want{30, 9960, 1})
	if res.State != StateResting || res.Remaining != 30 || res.RestingSince == nil || !res.RestingSince.Equal(clock) {
		t.Fatalf("result = %+v", res)
	}
	last := res.Events[len(res.Events)-1]
	if last.Kind != EventRest || last.Reason != ReasonRemainderRests || last.Remaining != 30 {
		t.Fatalf("last event = %+v", last)
	}
}

func TestMarketBeyondVisibleDepthIsCancelled(t *testing.T) {
	res := match(t, Intent{Side: Buy, Kind: Market, Units: 300}, depthBook(t0), nil, t0)
	checkFills(t, res, want{50, 10000, 0}, want{75, 10050, 1}, want{100, 10100, 2})
	last := res.Events[len(res.Events)-1]
	if res.State != StateCancelled || res.Remaining != 75 || last.Kind != EventCancel || last.Reason != ReasonBeyondVisibleDepth {
		t.Fatalf("result = %+v", res)
	}
	if !contains(res.Assumptions, AssumeNoHiddenDepth) {
		t.Fatalf("assumptions %v", res.Assumptions)
	}
}

func TestConsumedDepthIsNotTakenTwice(t *testing.T) {
	c := Consumed{}
	c.Add(Take{Side: AskSide, Price: 10000, Units: 30})
	c.Add(Take{Side: AskSide, Price: 10050, Units: 75})
	res := match(t, Intent{Side: Buy, Kind: Market, Units: 40}, depthBook(t0), c, t0)
	checkFills(t, res, want{20, 10000, 0}, want{20, 10100, 2})
}

func TestSequentialOrdersShareTheDepth(t *testing.T) {
	c := Consumed{}
	book := depthBook(t0)
	var total int64
	for range 4 {
		res := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10050, Units: 40}, book, c, t0)
		for _, tk := range res.Takes {
			c.Add(tk)
		}
		total += res.Filled
	}
	if total != 125 || c[AskSide][10000] != 50 || c[AskSide][10050] != 75 {
		t.Fatalf("filled %d, consumed %v", total, c)
	}
}

func TestNonMarketableLimitRests(t *testing.T) {
	res := match(t, Intent{Side: Buy, Kind: Limit, Limit: 9900, Units: 75}, depthBook(t0), nil, t0)
	if len(fills(res)) != 0 || res.State != StateResting || res.Events[0].Reason != ReasonNotMarketable {
		t.Fatalf("result = %+v", res)
	}
}

func TestRestingLimitFillsOnlyOnTradeThrough(t *testing.T) {
	rested := t0
	in := Intent{Side: Buy, Kind: Limit, Limit: 9900, Units: 75, RestingSince: &rested}
	touch := &Book{Asks: []Level{{Price: 9900, Units: 500}}, Bids: []Level{{Price: 9890, Units: 10}}, Depth: true, SourceTime: t0.Add(2 * time.Second)}
	if res := match(t, in, touch, nil, t0.Add(3*time.Second)); res.State != StateUnchanged || res.Filled != 0 {
		t.Fatalf("touch filled: %+v", res)
	}
	through := &Book{Asks: []Level{{Price: 9890, Units: 30}, {Price: 9900, Units: 500}}, Bids: []Level{{Price: 9880, Units: 10}}, Depth: true, SourceTime: t0.Add(4 * time.Second)}
	res := match(t, in, through, nil, t0.Add(5*time.Second))
	checkFills(t, res, want{30, 9900, 0})
	f := fills(res)[0]
	if f.Basis != BasisTradeThrough || f.LevelPrice != 9890 || res.State != StateResting || res.Remaining != 45 {
		t.Fatalf("result = %+v", res)
	}
	if res.Takes[0].Price != 9890 || res.Takes[0].Units != 30 {
		t.Fatalf("takes = %+v", res.Takes)
	}
	if !contains(res.Assumptions, AssumeQueueUnknown) {
		t.Fatalf("assumptions %v", res.Assumptions)
	}
}

func TestRestingOrderIgnoresABookNoNewerThanItsRest(t *testing.T) {
	rested := t0.Add(time.Second)
	in := Intent{Side: Buy, Kind: Limit, Limit: 10200, Units: 10, RestingSince: &rested}
	if res := match(t, in, depthBook(t0.Add(time.Second)), nil, t0.Add(2*time.Second)); res.State != StateUnchanged || res.Filled != 0 {
		t.Fatalf("result = %+v", res)
	}
}

func TestStaleOrMissingBooks(t *testing.T) {
	stale := depthBook(t0)
	clock := t0.Add(11 * time.Second)
	res := match(t, Intent{Side: Buy, Kind: Market, Units: 10}, stale, nil, clock)
	if res.State != StateRejected || !strings.Contains(res.Events[0].Reason, "11s old") {
		t.Fatalf("stale market = %+v", res)
	}
	res = match(t, Intent{Side: Buy, Kind: Limit, Limit: 10100, Units: 10}, stale, nil, clock)
	if res.State != StateResting || res.Filled != 0 {
		t.Fatalf("stale limit = %+v", res)
	}
	res = match(t, Intent{Side: Buy, Kind: Limit, Limit: 10100, Units: 10}, nil, nil, clock)
	if res.State != StateRejected || res.Events[0].Reason != ReasonNoQuote {
		t.Fatalf("no book = %+v", res)
	}
	noTime := depthBook(time.Time{})
	if res = match(t, Intent{Side: Buy, Kind: Market, Units: 10}, noTime, nil, clock); res.State != StateRejected {
		t.Fatalf("no source time = %+v", res)
	}
	future := depthBook(t0.Add(3 * time.Second))
	if res = match(t, Intent{Side: Buy, Kind: Market, Units: 10}, future, nil, t0); res.State != StateRejected || !strings.Contains(res.Events[0].Reason, "after the simulation clock") {
		t.Fatalf("future book = %+v", res)
	}
	oneSided := &Book{Bids: []Level{{Price: 500, Units: 10}}, Depth: true, SourceTime: t0}
	if res = match(t, Intent{Side: Buy, Kind: Market, Units: 10}, oneSided, nil, t0); res.State != StateRejected {
		t.Fatalf("no asks = %+v", res)
	}
	crossed := &Book{Bids: []Level{{Price: 510, Units: 10}}, Asks: []Level{{Price: 505, Units: 10}}, Depth: true, SourceTime: t0}
	if res = match(t, Intent{Side: Buy, Kind: Market, Units: 10}, crossed, nil, t0); res.State != StateRejected || !strings.Contains(res.Events[0].Reason, "crossed") {
		t.Fatalf("crossed = %+v", res)
	}
}

func TestIndicativeOnlyWhereAllowed(t *testing.T) {
	clock := t0.Add(20 * time.Second)
	in := Intent{Side: Sell, Kind: Market, Units: 25, AllowIndicative: true, Reference: 9000}
	halted := depthBook(clock)
	halted.Halted = true
	res := match(t, in, halted, nil, clock)
	checkFills(t, res, want{25, 9980, -1})
	if res.Fidelity != FidelityIndicative || fills(res)[0].Basis != BasisIndicativeLTP || res.State != StateFilled {
		t.Fatalf("result = %+v", res)
	}
	buy := in
	buy.Side = Buy
	checkFills(t, match(t, buy, halted, nil, clock), want{25, 10000, -1})
	low := depthBook(clock)
	low.Halted, low.LTP = true, 9970
	checkFills(t, match(t, in, low, nil, clock), want{25, 9970, -1})
	noLTP := depthBook(clock)
	noLTP.Halted, noLTP.LTP = true, 0
	res = match(t, in, noLTP, nil, clock)
	checkFills(t, res, want{25, 9980, -1})
	if fills(res)[0].Basis != BasisIndicativeMid {
		t.Fatalf("basis %q", fills(res)[0].Basis)
	}
	stale := depthBook(t0)
	res = match(t, in, stale, nil, clock)
	checkFills(t, res, want{25, 9000, -1})
	if fills(res)[0].Basis != BasisIndicativeRef {
		t.Fatalf("basis %q", fills(res)[0].Basis)
	}
	high := in
	high.Reference = 9990
	checkFills(t, match(t, high, stale, nil, clock), want{25, 9980, -1})
	none := in
	none.Reference = 0
	if res = match(t, none, stale, nil, clock); res.Filled != 0 || res.State != StateRejected {
		t.Fatalf("stale book without a reference = %+v", res)
	}
	res = match(t, in, nil, nil, clock)
	checkFills(t, res, want{25, 9000, -1})
	if fills(res)[0].Basis != BasisIndicativeRef {
		t.Fatalf("basis %q", fills(res)[0].Basis)
	}
	res = match(t, in, depthBook(clock), nil, clock)
	if res.Fidelity != FidelityDepth {
		t.Fatalf("fresh book filled %q", res.Fidelity)
	}
	in.AllowIndicative = false
	if res = match(t, in, stale, nil, clock); res.Filled != 0 || res.State != StateRejected {
		t.Fatalf("unpermitted = %+v", res)
	}
}

func TestTopOfBookOnlyIsPaperQuote(t *testing.T) {
	b := depthBook(t0)
	b.Depth = false
	b.Asks = b.Asks[:1]
	res := match(t, Intent{Side: Buy, Kind: Market, Units: 80}, b, nil, t0)
	checkFills(t, res, want{50, 10000, 0})
	if res.Fidelity != FidelityQuote || res.State != StateCancelled || res.Remaining != 30 {
		t.Fatalf("result = %+v", res)
	}
}

func TestMidRoundsHalfToEven(t *testing.T) {
	for _, c := range []struct {
		bid, ask, mid Paise
	}{{9980, 10000, 9990}, {100, 101, 100}, {101, 102, 102}, {5, 10, 8}} {
		b := &Book{Bids: []Level{{Price: c.bid, Units: 1}}, Asks: []Level{{Price: c.ask, Units: 1}}}
		if m, _ := b.Mid(); m != c.mid {
			t.Errorf("mid(%d, %d) = %d, want %d", c.bid, c.ask, m, c.mid)
		}
	}
}

func TestValidation(t *testing.T) {
	bad := []Intent{
		{Side: "hold", Kind: Market, Units: 1},
		{Side: Buy, Kind: Market, Units: 0},
		{Side: Buy, Kind: Limit, Units: 1},
		{Side: Buy, Kind: Market, Limit: 5, Units: 1},
		{Side: Buy, Kind: "unknown_kind", Units: 1},
		{Side: Buy, Kind: Market, Units: 1, RestingSince: &t0},
		{Side: Buy, Kind: Market, Units: MaxUnits + 1},
		{Side: Buy, Kind: StopMarket, Units: 1},
		{Side: Buy, Kind: StopLimit, Trigger: 100, Units: 1},
	}
	for _, in := range bad {
		if _, err := Match(in, nil, nil, t0, DefaultPolicy()); err == nil {
			t.Errorf("intent %+v accepted", in)
		}
	}
	unordered := &Book{Asks: []Level{{Price: 101, Units: 1}, {Price: 100, Units: 1}}, SourceTime: t0}
	if _, err := Match(Intent{Side: Buy, Kind: Market, Units: 1}, unordered, nil, t0, DefaultPolicy()); err == nil {
		t.Error("unordered asks accepted")
	}
	p := DefaultPolicy()
	p.Version = "paper-fill-v0"
	if _, err := Match(Intent{Side: Buy, Kind: Market, Units: 1}, nil, nil, t0, p); err == nil {
		t.Error("foreign policy version accepted")
	}
}

func TestPriceFromRupees(t *testing.T) {
	for _, c := range []struct {
		in   float64
		want Paise
		ok   bool
	}{{123.45, 12345, true}, {0.05, 5, true}, {24500, 2450000, true}, {123.455, 0, false}, {0, 0, false}, {-1, 0, false}} {
		got, ok := PriceFromRupees(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("PriceFromRupees(%v) = %d, %v; want %d, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}

func TestWorst(t *testing.T) {
	if Worst(FidelityDepth, FidelityIndicative) != FidelityIndicative || Worst("", FidelityQuote) != FidelityQuote || Worst(FidelityDepth, FidelityQuote) != FidelityQuote {
		t.Fatal("Worst")
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestTimeInForce(t *testing.T) {
	ioc := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10050, Units: 150, TimeInForce: IOC}, depthBook(t0), nil, t0)
	checkFills(t, ioc, want{50, 10000, 0}, want{75, 10050, 1})
	if ioc.State != StateCancelled || ioc.Remaining != 25 || ioc.Events[len(ioc.Events)-1].Reason != ReasonImmediateOrCancel {
		t.Fatalf("IOC = %+v", ioc)
	}
	fok := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10050, Units: 150, TimeInForce: FOK}, depthBook(t0), nil, t0)
	if fok.State != StateRejected || fok.Filled != 0 || len(fok.Takes) != 0 {
		t.Fatalf("FOK past the depth = %+v, want nothing filled", fok)
	}
	whole := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10050, Units: 125, TimeInForce: FOK}, depthBook(t0), nil, t0)
	checkFills(t, whole, want{50, 10000, 0}, want{75, 10050, 1})
	if whole.State != StateFilled {
		t.Fatalf("FOK within the depth = %+v", whole)
	}
	c := Consumed{}
	c.Add(Take{Side: AskSide, Price: 10000, Units: 1})
	if res := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10050, Units: 125, TimeInForce: FOK}, depthBook(t0), c, t0); res.Filled != 0 {
		t.Fatalf("FOK filled against consumed depth: %+v", res)
	}
	stale := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10100, Units: 10, TimeInForce: IOC}, depthBook(t0), nil, t0.Add(time.Minute))
	if stale.State != StateRejected {
		t.Fatalf("IOC on a stale book = %+v, want rejected", stale)
	}
	if _, err := Match(Intent{Side: Buy, Kind: Limit, Limit: 1, Units: 1, TimeInForce: IOC, RestingSince: &t0}, nil, nil, t0, DefaultPolicy()); err == nil {
		t.Error("a resting IOC accepted")
	}
}

func TestTakesAreWholeLots(t *testing.T) {
	b := &Book{Asks: []Level{{Price: 10000, Units: 100}, {Price: 10050, Units: 50}, {Price: 10100, Units: 200}}, Depth: true, SourceTime: t0}
	res := match(t, Intent{Side: Buy, Kind: Market, Units: 195, LotUnits: 65}, b, nil, t0)
	checkFills(t, res, want{65, 10000, 0}, want{130, 10100, 2})
	if res.State != StateFilled {
		t.Fatalf("result = %+v", res)
	}
	if _, err := Match(Intent{Side: Buy, Kind: Market, Units: 100, LotUnits: 65}, b, nil, t0, DefaultPolicy()); err == nil {
		t.Error("an order of 100 units of a 65-unit lot accepted")
	}
}

func TestHaltedBookIsNotExecutable(t *testing.T) {
	b := depthBook(t0)
	b.Halted = true
	if res := match(t, Intent{Side: Buy, Kind: Market, Units: 10}, b, nil, t0); res.State != StateRejected || !strings.Contains(res.Events[0].Reason, "continuous trading") {
		t.Fatalf("market = %+v", res)
	}
	if res := match(t, Intent{Side: Buy, Kind: Limit, Limit: 10100, Units: 10}, b, nil, t0); res.State != StateResting || res.Filled != 0 {
		t.Fatalf("limit = %+v", res)
	}
	res := match(t, Intent{Side: Sell, Kind: Market, Units: 10, AllowIndicative: true}, b, nil, t0)
	if res.Fidelity != FidelityIndicative || fills(res)[0].Price != 9980 {
		t.Fatalf("permitted close = %+v", res)
	}
}

func TestCloseSweepsPastTheVisibleDepth(t *testing.T) {
	b := &Book{Bids: []Level{{Price: 9980, Units: 40}, {Price: 9960, Units: 30}}, Asks: []Level{{Price: 10000, Units: 50}}, Depth: true, SourceTime: t0}
	res := match(t, Intent{Side: Sell, Kind: Market, Units: 100, AllowIndicative: true, Sweep: true, SweepPenalty: 10}, b, nil, t0)
	checkFills(t, res, want{40, 9980, 0}, want{30, 9960, 1}, want{30, 9950, -1})
	if f := fills(res)[2]; f.Basis != BasisBeyondDepth || f.Fidelity != FidelityIndicative || res.Fidelity != FidelityIndicative || res.State != StateFilled {
		t.Fatalf("sweep = %+v", res)
	}
	if len(res.Takes) != 2 {
		t.Fatalf("takes = %+v, the estimate takes no depth", res.Takes)
	}
	if _, err := Match(Intent{Side: Buy, Kind: Limit, Limit: 1, Units: 1, Sweep: true}, b, nil, t0, DefaultPolicy()); err == nil {
		t.Error("a limit sweep accepted")
	}
}
