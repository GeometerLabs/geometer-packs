// From dedun/core/optionchain/book_test.go, 6 Dec 2026; changes: module path renamed.

package optionchain_test

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/optionchain"
)

const series = instrument.ID("deribit:option:BTC-USD:BTC")

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func optionID(expiry time.Time, strike int, right string) instrument.ID {
	return instrument.ID(fmt.Sprintf("%s:%s:%d:%s", series, expiry.Format("20060102T1504Z"), strike, right))
}

// ticker is a quote at 08:00 expiries; bid and ask are mark -/+ 5%.
func ticker(at time.Time, expiry time.Time, strike int, right string, mark float64, iv, delta float64, under int) marketdata.Event {
	f := func(x float64) decimal.Decimal { return d(fmt.Sprintf("%.6f", x)) }
	return marketdata.Event{Kind: marketdata.KindOptionTicker, Venue: "deribit", OptionTicker: &marketdata.OptionTicker{
		Instrument: optionID(expiry, strike, right), Bid: f(mark * 0.95), Ask: f(mark * 1.05), Mark: f(mark),
		MarkIV: f(iv), Delta: f(delta), UnderlyingPrice: d(fmt.Sprint(under)),
		Times: marketdata.Times{Exchange: at, Received: at},
	}}
}

// chain feeds a symmetric chain around 30000 at every strike of strikes, with
// the same volatility at all of them.
func feed(b *optionchain.Book, at time.Time, expiry time.Time, iv float64) {
	for _, k := range []int{24000, 27000, 30000, 33000, 36000} {
		for _, right := range []string{"C", "P"} {
			e := ticker(at, expiry, k, right, 0.02, iv, 0.3, 30000)
			b.Observe(&e)
		}
	}
}

func TestATMIVInterpolatesTotalVarianceInTime(t *testing.T) {
	b := optionchain.NewBook(series)
	now := t0
	near, far := now.Add(10*24*time.Hour), now.Add(40*24*time.Hour)
	feed(b, now, near, 0.40)
	feed(b, now, far, 0.60)
	r := optionchain.Rules{MaxAge: time.Hour}
	// At the listed horizons the volatility is the expiry's own.
	if iv, ok := b.ATMIV(now, 10*24*time.Hour, r); !ok || math.Abs(iv-0.40) > 1e-12 {
		t.Errorf("at the near expiry: %v %v", iv, ok)
	}
	// In between, total variance is linear in time: w = iv^2 T.
	tn, tf, tt := 10.0, 40.0, 25.0
	w := (0.16*tn + (0.36*tf-0.16*tn)*(tt-tn)/(tf-tn)) / tt
	if iv, ok := b.ATMIV(now, 25*24*time.Hour, r); !ok || math.Abs(iv-math.Sqrt(w)) > 1e-12 {
		t.Errorf("between the expiries: %v %v, want %v", iv, ok, math.Sqrt(w))
	}
	// Outside the listed expiries nothing is extrapolated.
	for _, dte := range []time.Duration{5 * 24 * time.Hour, 60 * 24 * time.Hour} {
		if iv, ok := b.ATMIV(now, dte, r); ok {
			t.Errorf("dte %s extrapolated to %v", dte, iv)
		}
	}
}

func TestBookIsPointInTime(t *testing.T) {
	b := optionchain.NewBook(series)
	expiry := t0.Add(30 * 24 * time.Hour)
	other := t0.Add(60 * 24 * time.Hour)
	feed(b, t0, expiry, 0.5)
	feed(b, t0, other, 0.5)
	r := optionchain.Rules{MaxAge: 2 * time.Hour}
	if _, ok := b.ATMIV(t0.Add(time.Hour), 45*24*time.Hour-time.Hour, r); !ok {
		t.Fatal("a fresh chain gives no volatility")
	}
	// A quote older than the rule is not a quote.
	if _, ok := b.ATMIV(t0.Add(3*time.Hour), 45*24*time.Hour, r); ok {
		t.Error("a stale chain gave a volatility")
	}
	// A quote available after the decision is not seen at it.
	late := optionchain.NewBook(series)
	feed(late, t0.Add(time.Hour), expiry, 0.5)
	feed(late, t0.Add(time.Hour), other, 0.5)
	if _, ok := late.ATMIV(t0, 45*24*time.Hour, r); ok {
		t.Error("a quote from the future was used")
	}
	// A contract at its expiry is gone.
	if got := b.Expiries(expiry, optionchain.Rules{MaxAge: 100 * 24 * time.Hour}); len(got) != 1 || !got[0].Equal(other) {
		t.Errorf("expiries at the first expiry = %v", got)
	}
	// Another series' tickers are not this book's.
	foreign := marketdata.Event{Kind: marketdata.KindOptionTicker, Venue: "deribit", OptionTicker: &marketdata.OptionTicker{
		Instrument: "deribit:option:ETH-USD:ETH:20260201T0800Z:2000:C", Mark: d("0.1"), Times: marketdata.Times{Exchange: t0, Received: t0}}}
	if b.Observe(&foreign) {
		t.Error("an ETH option entered the BTC book")
	}
}

// putChain lists puts and calls at a 30 day expiry with deltas that fall away
// from the money; the quotes are two-sided unless a strike is in missing.
func putChain(missing map[string]bool) *optionchain.Book {
	b := optionchain.NewBook(series)
	expiry := t0.Add(30 * 24 * time.Hour)
	puts := []struct {
		k     int
		delta float64
		mark  float64
	}{{21000, -0.05, 0.002}, {24000, -0.11, 0.006}, {27000, -0.21, 0.016}, {30000, -0.5, 0.045}, {33000, -0.8, 0.1}}
	calls := []struct {
		k     int
		delta float64
		mark  float64
	}{{30000, 0.5, 0.045}, {33000, 0.2, 0.014}, {36000, 0.1, 0.006}, {39000, 0.05, 0.002}}
	for _, p := range puts {
		e := ticker(t0, expiry, p.k, "P", p.mark, 0.5, p.delta, 30000)
		if missing[fmt.Sprintf("%dP", p.k)] {
			e.OptionTicker.Bid = decimal.Zero
		}
		b.Observe(&e)
	}
	for _, c := range calls {
		e := ticker(t0, expiry, c.k, "C", c.mark, 0.5, c.delta, 30000)
		if missing[fmt.Sprintf("%dC", c.k)] {
			e.OptionTicker.Ask = decimal.Zero
		}
		b.Observe(&e)
	}
	return b
}

func legs(s optionchain.Structure) string {
	var parts []string
	for _, l := range s.Legs {
		sign := "+"
		if l.Sign < 0 {
			sign = "-"
		}
		parts = append(parts, fmt.Sprintf("%s%d%s", sign, int(l.Quote.Strike), string(l.Quote.Right)[:1]))
	}
	return strings.Join(parts, " ")
}

func TestSelectPutSpreadByDelta(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	req := optionchain.Request{Kind: optionchain.PutSpread, DTE: 30 * 24 * time.Hour,
		Short: optionchain.Target{Delta: 0.2}, Long: optionchain.Target{Delta: 0.1}}
	got, why := putChain(nil).Select(t0, req, r)
	if why != "" {
		t.Fatal(why)
	}
	if legs(got) != "-27000p +24000p" {
		t.Errorf("legs = %s", legs(got))
	}
	// Credit: the short put at the bid, the long at the ask.
	wantCredit := 0.016*0.95 - 0.006*1.05
	if math.Abs(got.Credit-wantCredit) > 1e-9 {
		t.Errorf("credit = %v, want %v", got.Credit, wantCredit)
	}
	// Loss per unit: the width less the credit at the underlying price.
	if want := 3000 - wantCredit*30000; math.Abs(got.MaxLossPerUnit-want) > 1e-6 {
		t.Errorf("max loss per unit = %v, want %v", got.MaxLossPerUnit, want)
	}
	if !got.Expiry.Equal(t0.Add(30 * 24 * time.Hour)) {
		t.Errorf("expiry = %s", got.Expiry)
	}
}

func TestSelectByMoneyness(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	req := optionchain.Request{Kind: optionchain.PutSpread, DTE: 30 * 24 * time.Hour,
		Short: optionchain.Target{Moneyness: 0.9}, Long: optionchain.Target{Moneyness: 0.8}}
	got, why := putChain(nil).Select(t0, req, r)
	if why != "" {
		t.Fatal(why)
	}
	if legs(got) != "-27000p +24000p" {
		t.Errorf("legs = %s", legs(got))
	}
}

func TestSelectIronCondor(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	req := optionchain.Request{Kind: optionchain.IronCondor, DTE: 30 * 24 * time.Hour,
		Short: optionchain.Target{Delta: 0.2}, Long: optionchain.Target{Delta: 0.1}}
	got, why := putChain(nil).Select(t0, req, r)
	if why != "" {
		t.Fatal(why)
	}
	if legs(got) != "-27000p +24000p -33000c +36000c" {
		t.Errorf("legs = %s", legs(got))
	}
	// Both sides are 3000 wide; only one can lose, so the loss is one width less both credits.
	credit := 0.016*0.95 - 0.006*1.05 + 0.014*0.95 - 0.006*1.05
	if want := 3000 - credit*30000; math.Abs(got.MaxLossPerUnit-want) > 1e-6 {
		t.Errorf("max loss per unit = %v, want %v", got.MaxLossPerUnit, want)
	}
}

func TestAStructureWhoseLegsCannotAllBeQuotedIsNotOpened(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	req := optionchain.Request{Kind: optionchain.IronCondor, DTE: 30 * 24 * time.Hour,
		Short: optionchain.Target{Delta: 0.2}, Long: optionchain.Target{Delta: 0.1}}
	for name, missing := range map[string]map[string]bool{
		"the short put has no bid":    {"27000P": true},
		"the long put has no bid":     {"24000P": true},
		"the long call has no ask":    {"36000C": true},
		"the short call has no ask":   {"33000C": true},
		"both wings are one-sided":    {"24000P": true, "36000C": true},
		"the short put is one-sided":  {"27000P": true},
		"the call wing is one-sided":  {"36000C": true},
		"the short call is one-sided": {"33000C": true},
	} {
		// A one-sided quote is not tradeable at the touch; the next strike
		// along may be, but then it is not near the delta wanted.
		if got, why := putChain(missing).Select(t0, req, r); why == "" {
			t.Errorf("%s: opened %s", name, legs(got))
		}
	}
}

func TestSelectRefusals(t *testing.T) {
	r := optionchain.Rules{MaxAge: time.Hour}
	good := optionchain.Request{Kind: optionchain.PutSpread, DTE: 30 * 24 * time.Hour,
		Short: optionchain.Target{Delta: 0.2}, Long: optionchain.Target{Delta: 0.1}}
	b := putChain(nil)
	for name, tc := range map[string]struct {
		req optionchain.Request
		now time.Time
	}{
		"no expiry near the horizon":        {optionchain.Request{Kind: good.Kind, DTE: 90 * 24 * time.Hour, Short: good.Short, Long: good.Long}, t0},
		"a stale chain":                     {good, t0.Add(5 * time.Hour)},
		"no strike near the short delta":    {optionchain.Request{Kind: good.Kind, DTE: good.DTE, Short: optionchain.Target{Delta: 0.35}, Long: good.Long}, t0},
		"no put below the short strike":     {optionchain.Request{Kind: good.Kind, DTE: good.DTE, Short: optionchain.Target{Delta: 0.05}, Long: optionchain.Target{Delta: 0.05}}, t0},
		"no strike near the moneyness":      {optionchain.Request{Kind: good.Kind, DTE: good.DTE, Short: optionchain.Target{Moneyness: 0.6}, Long: optionchain.Target{Moneyness: 0.5}}, t0},
		"a chain before its first quote":    {good, t0.Add(-time.Hour)},
		"the horizon is not positive":       {optionchain.Request{Kind: good.Kind, DTE: 0, Short: good.Short, Long: good.Long}, t0},
		"the expiry is not yet near enough": {optionchain.Request{Kind: good.Kind, DTE: 5 * 24 * time.Hour, Short: good.Short, Long: good.Long}, t0},
	} {
		if got, why := b.Select(tc.now, tc.req, r); why == "" {
			t.Errorf("%s: opened %s", name, legs(got))
		}
	}
	// A credit that is not there is not a structure.
	free := optionchain.NewBook(series)
	expiry := t0.Add(30 * 24 * time.Hour)
	for _, e := range []marketdata.Event{
		ticker(t0, expiry, 27000, "P", 0.006, 0.5, -0.21, 30000), ticker(t0, expiry, 24000, "P", 0.006, 0.5, -0.11, 30000),
		ticker(t0, expiry, 30000, "P", 0.045, 0.5, -0.5, 30000), ticker(t0, expiry, 33000, "P", 0.1, 0.5, -0.8, 30000),
		ticker(t0, expiry, 30000, "C", 0.045, 0.5, 0.5, 30000), ticker(t0, expiry, 33000, "C", 0.014, 0.5, 0.2, 30000),
	} {
		free.Observe(&e)
	}
	if got, why := free.Select(t0, good, r); why == "" {
		t.Errorf("a spread with no credit opened: %s", legs(got))
	}
}

func TestDTEToleranceIsAQuarterAndAtLeastADay(t *testing.T) {
	if got := optionchain.DTETolerance(30 * 24 * time.Hour); got != 180*time.Hour {
		t.Errorf("30d: %s", got)
	}
	if got := optionchain.DTETolerance(2 * 24 * time.Hour); got != 24*time.Hour {
		t.Errorf("2d: %s", got)
	}
}
