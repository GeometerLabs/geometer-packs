// From dedun/core/sim/property_test.go, 5 Dec 2026; changes: module path renamed; removed funding events from property test.

package sim_test

import (
	"fmt"
	"math/big"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
	"github.com/GeometerLabs/markets/core/portfolio"
	"github.com/GeometerLabs/markets/core/sim"
	"github.com/GeometerLabs/markets/core/sim/internal/num"
)

// refBook is an independent, exact reference ledger rebuilt only from the
// events an exchange emitted. It shares no code with the exchange apart from
// rational-to-decimal rounding: it averages cost with math/big directly and
// books realised P&L, fees and cash flows into per-asset totals. The
// property under test is that the exchange's balance statement equals the
// starting balance plus those totals, exactly.
type refBook struct {
	t testing.TB
	// pb is a core/portfolio book fed the same events, reconciled against
	// the exchange's statements with no tolerance at every check.
	pb       *portfolio.Book
	pbSpecs  map[instrument.ID]instrument.Spec
	specs    map[instrument.ID]instrument.Spec
	size     map[instrument.ID]*big.Rat
	basis    map[instrument.ID]*big.Rat
	total    map[money.Asset]decimal.Decimal
	rounding decimal.Rounding
}

func newRefBook(t testing.TB, start map[money.Asset]decimal.Decimal, specs ...instrument.Spec) *refBook {
	r := &refBook{t: t, specs: map[instrument.ID]instrument.Spec{}, size: map[instrument.ID]*big.Rat{},
		basis: map[instrument.ID]*big.Rat{}, total: map[money.Asset]decimal.Decimal{}, rounding: ledger8}
	for a, v := range start {
		r.total[a] = v
	}
	for _, s := range specs {
		r.specs[s.ID] = s
		r.size[s.ID] = new(big.Rat)
	}
	var err error
	if r.pb, err = portfolio.NewBook(ledgerFor); err != nil {
		t.Fatal(err)
	}
	r.pbSpecs = specs2map(specs)
	return r
}

func specs2map(specs []instrument.Spec) map[instrument.ID]instrument.Spec { return specsOf(specs...) }

// apply books one emitted event.
func (r *refBook) apply(e order.Event) {
	r.book(e)
	r.reference(e)
}

// book feeds the event to the portfolio book alone.
func (r *refBook) book(e order.Event) {
	ctx := portfolio.Context{}
	if e.CashFlow != nil && e.CashFlow.Instrument == "" {
		ctx.Venue = "binance"
	}
	if e.Fill != nil {
		ctx.Spec = r.pbSpecs[e.Fill.Instrument]
	}
	if _, err := r.pb.Apply(e, ctx); err != nil {
		r.t.Fatalf("the book refused %s: %v", dump([]order.Event{e}), err)
	}
}

// reference books the event into the independent reference ledger.
func (r *refBook) reference(e order.Event) {
	switch {
	case e.Fill != nil:
		r.fill(*e.Fill)
	case e.CashFlow != nil:
		cf := e.CashFlow
		r.total[cf.Amount.Asset] = r.total[cf.Amount.Asset].Add(cf.Amount.Value)
	}
}

// spotFill books a spot fill: base and quote move opposite ways and the fee
// comes out of the asset the venue says. The amounts and the fee are
// recomputed here from the price and size: base is size × multiplier, quote
// is size × price, each rounded once to 8 places, and the fee is 0.1% of what
// the fill delivers (the base on a buy, the quote on a sell).
func (r *refBook) spotFill(spec instrument.Spec, f order.Fill) {
	mult, _ := spec.Multiplier()
	q := f.Size.Rat()
	base := new(big.Rat).Mul(q, mult.Rat())
	quote := new(big.Rat).Mul(base, f.Price.Rat())
	round := func(v *big.Rat) decimal.Decimal {
		out, err := num.ToDecimal(v, 8, decimal.ToNearestEven)
		if err != nil {
			r.t.Fatal(err)
		}
		return out
	}
	rate := big.NewRat(1, 1000)
	var wantFee decimal.Decimal
	var feeAsset money.Asset
	if f.Side == order.Buy {
		wantFee, feeAsset = round(new(big.Rat).Mul(base, rate)), spec.Base
		r.total[spec.Base] = r.total[spec.Base].Add(round(base))
		r.total[spec.Quote] = r.total[spec.Quote].Sub(round(quote))
	} else {
		wantFee, feeAsset = round(new(big.Rat).Mul(quote, rate)), spec.Quote
		r.total[spec.Base] = r.total[spec.Base].Sub(round(base))
		r.total[spec.Quote] = r.total[spec.Quote].Add(round(quote))
	}
	if f.Fee.Asset != feeAsset || !f.Fee.Value.Equal(wantFee) {
		r.t.Fatalf("spot fee %s on %s fill of %s at %s, want %s %s", f.Fee, f.Side, f.Size, f.Price, wantFee, feeAsset)
	}
	r.total[feeAsset] = r.total[feeAsset].Sub(wantFee)
}

func (r *refBook) fill(f order.Fill) {
	spec := r.specs[f.Instrument]
	if spec.Kind == instrument.Spot {
		r.spotFill(spec, f)
		return
	}
	mult, _ := spec.Multiplier()
	inverse := spec.ContractType == instrument.Inverse
	term := f.Price.Rat()
	if inverse {
		term = new(big.Rat).Inv(term)
	}
	q := f.Size.Rat()
	signed := new(big.Rat).Set(q)
	if f.Side == order.Sell {
		signed.Neg(signed)
	}
	size, basis := r.size[spec.ID], r.basis[spec.ID]
	realised := new(big.Rat)
	switch {
	case size.Sign() == 0 || size.Sign() == signed.Sign():
		abs := new(big.Rat).Abs(size)
		total := new(big.Rat).Add(abs, q)
		if size.Sign() == 0 {
			basis = term
		} else {
			w := new(big.Rat).Mul(abs, basis)
			w.Add(w, new(big.Rat).Mul(q, term))
			basis = w.Quo(w, total)
		}
	default:
		abs := new(big.Rat).Abs(size)
		closed := q
		if abs.Cmp(q) < 0 {
			closed = abs
		}
		exposure := new(big.Rat).Mul(closed, mult.Rat())
		if size.Sign() < 0 {
			exposure.Neg(exposure)
		}
		var move *big.Rat
		if inverse {
			move = new(big.Rat).Sub(basis, term)
		} else {
			move = new(big.Rat).Sub(term, basis)
		}
		realised = exposure.Mul(exposure, move)
		if q.Cmp(abs) > 0 {
			basis = term
		}
	}
	size = new(big.Rat).Add(size, signed)
	if size.Sign() == 0 {
		basis = nil
	}
	r.size[spec.ID], r.basis[spec.ID] = size, basis
	pnl, err := num.ToDecimal(realised, r.rounding.Places, r.rounding.Mode)
	if err != nil {
		r.t.Fatal(err)
	}
	asset := spec.Settle
	if f.Fee.Asset != asset {
		r.t.Fatalf("fee in %s for a %s instrument", f.Fee.Asset, asset)
	}
	r.total[asset] = r.total[asset].Add(pnl).Sub(f.Fee.Value)
}

// check compares the exchange's statements with the reference.
func (r *refBook) check(x *sim.Exchange, step string) {
	r.t.Helper()
	balances, err := x.Balances()
	if err != nil {
		r.t.Fatalf("%s: %v", step, err)
	}
	for _, b := range balances {
		if want := r.total[b.Asset]; !b.Total.Equal(want) {
			r.t.Fatalf("%s: %s balance %s, reference %s", step, b.Asset, b.Total, want)
		}
		if b.Total.IsNegative() || b.Available.IsNegative() {
			r.t.Fatalf("%s: negative balance %+v", step, b)
		}
	}
	wallets, err := x.Wallets()
	if err != nil {
		r.t.Fatalf("%s: %v", step, err)
	}
	sums := map[money.Asset]decimal.Decimal{}
	for _, w := range wallets {
		if w.Total.IsNegative() || w.Available.IsNegative() {
			r.t.Fatalf("%s: negative wallet %+v", step, w)
		}
		sums[w.Asset] = sums[w.Asset].Add(w.Total)
	}
	for _, b := range balances {
		if !sums[b.Asset].Equal(b.Total) {
			r.t.Fatalf("%s: %s statement %s differs from the wallets' sum %s", step, b.Asset, b.Total, sums[b.Asset])
		}
	}
	positions, err := x.Positions()
	if err != nil {
		r.t.Fatalf("%s: %v", step, err)
	}
	if breaks := r.pb.Reconcile("binance", balances, positions, nil); len(breaks) != 0 {
		for _, b := range breaks {
			r.t.Errorf("%s: portfolio break: %s", step, b)
		}
		r.t.FailNow()
	}
	seen := map[instrument.ID]bool{}
	for _, p := range positions {
		if r.specs[p.Instrument].Kind == instrument.Spot {
			r.t.Fatalf("%s: the venue lists a spot position %+v", step, p)
		}
		seen[p.Instrument] = true
		if p.Size.Rat().Cmp(r.size[p.Instrument]) != 0 {
			r.t.Fatalf("%s: %s size %s, reference %s", step, p.Instrument, p.Size, r.size[p.Instrument])
		}
		basis := r.basis[p.Instrument]
		if r.specs[p.Instrument].ContractType == instrument.Inverse {
			basis = new(big.Rat).Inv(basis)
		}
		entry, _ := num.ToDecimal(basis, 8, decimal.ToNearestEven)
		if !p.EntryPrice.Equal(entry) {
			r.t.Fatalf("%s: %s entry %s, reference %s", step, p.Instrument, p.EntryPrice, entry)
		}
	}
	for id, size := range r.size {
		if size.Sign() != 0 && !seen[id] {
			r.t.Fatalf("%s: reference holds %s of %s but the venue reports none", step, size.FloatString(8), id)
		}
	}
}

// flow counts what a random run exercised.
type flow struct {
	fills, spotFills, liquidations, funding, cancels, rejects, expired, partial int
}

// randomRun replays a random order flow on hourly bars of the USDT perpetual
// and the BTC-margined perpetual, checking the identity after every step.
func randomRun(t *testing.T, seed uint64, latency sim.Latency, vol float64, usdtBalance, btcBalance string, shared bool) flow {
	rng := rand.New(rand.NewPCG(seed, seed*7919+1))
	perp, coin, spot := binancePerp(t), binanceCoinM(t), binanceSpot(t)
	deriv := map[money.Asset]decimal.Decimal{"USDT": d(usdtBalance), "BTC": d(btcBalance)}
	spotWallet := map[money.Asset]decimal.Decimal{"USDT": d("50000"), "BTC": d("0.5")}
	start := map[money.Asset]decimal.Decimal{}
	for _, w := range []map[money.Asset]decimal.Decimal{deriv, spotWallet} {
		for a, v := range w {
			start[a] = start[a].Add(v)
		}
	}
	cfg := sim.Config{Venue: "binance", Rules: binanceRules(t), FeeTier: tier, Fill: nextBar(t, "1"), Latency: latency,
		Margin: sim.AssumedMargin("binance"), Balances: deriv, SpotBalances: spotWallet}
	if shared {
		// One account: everything sits in the one wallet.
		cfg.Balances, cfg.SpotBalances, cfg.SharedWallet = start, nil, true
	}
	x, err := sim.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ref := newRefBook(t, start, perp, coin, spot)
	// The reference starts from the starting balances; the portfolio book
	// books them as the opening transfers.
	for _, e := range x.OpeningBalances(hour(0)) {
		ref.book(e)
	}
	var out flow
	var last time.Time
	book := func(events []order.Event) {
		for _, e := range events {
			var at time.Time
			switch {
			case e.Fill != nil:
				at = e.Fill.Exchange
				out.fills++
				if e.Fill.Instrument == spot.ID {
					out.spotFills++
				}
				if e.Fill.Kind == order.LiquidationFill {
					out.liquidations++
				}
			case e.CashFlow != nil:
				at = e.CashFlow.Exchange
				if e.CashFlow.Kind == "funding" {
					out.funding++
				}
			case e.Update != nil:
				at = e.Update.Exchange
				switch e.Update.Status {
				case order.Canceled:
					out.cancels++
				case order.Rejected:
					out.rejects++
				case order.Expired:
					out.expired++
				case order.PartiallyFilled:
					out.partial++
				}
			}
			if at.Before(last) {
				t.Fatalf("seed %d: event time %s went back before %s", seed, at, last)
			}
			last = at
			ref.apply(e)
		}
	}

	price := map[instrument.ID]float64{perp.ID: 65000, coin.ID: 65000, spot.ID: 65000}
	instruments := []instrument.Spec{perp, coin, spot}
	round := func(p float64, tick float64) string {
		return fmt.Sprintf("%.1f", float64(int64(p/tick+0.5))*tick)
	}
	live := []order.ClientID{}
	seq := 0
	const hours = 160
	for h := 0; h < hours; h++ {
		start := hour(h)
		for _, spec := range instruments {
			open := price[spec.ID]
			move := (rng.Float64() - 0.5) * 2 * vol
			closing := open * (1 + move)
			high := max(open, closing) * (1 + rng.Float64()*vol/3)
			low := min(open, closing) * (1 - rng.Float64()*vol/3)
			e := barEvent("binance", spec.ID, start, time.Hour, round(open, 0.1), round(high, 0.1), round(low, 0.1), round(closing, 0.1),
				fmt.Sprintf("%d", 50+rng.IntN(500)))
			evs, err := x.OnMarket(e)
			if err != nil {
				t.Fatalf("seed %d hour %d: %v", seed, h, err)
			}
			book(evs)
			price[spec.ID] = closing
		}
		now := hour(h + 1)
		// Marks (derivatives only).
		for _, spec := range []instrument.Spec{perp, coin} {
			evs, err := x.OnMarket(markEvent("binance", spec.ID, now, round(price[spec.ID], 0.1)))
			if err != nil {
				t.Fatal(err)
			}
			book(evs)
		}
		ref.check(x, fmt.Sprintf("seed %d after hour %d events", seed, h))

		// Orders for the next hour.
		for _, spec := range instruments {
			if rng.Float64() < 0.5 {
				continue
			}
			seq++
			side := order.Buy
			if rng.IntN(2) == 0 {
				side = order.Sell
			}
			var req order.Request
			size := fmt.Sprintf("%d", 1+rng.IntN(40)) // contracts
			switch spec.ID {
			case perp.ID:
				size = fmt.Sprintf("%.3f", float64(1+rng.IntN(300))/1000)
			case spot.ID:
				size = fmt.Sprintf("%.5f", float64(100+rng.IntN(6000))/100000)
			}
			id := fmt.Sprintf("o%d", seq)
			if rng.Float64() < 0.4 {
				req = market(id, spec.ID, side, size)
			} else {
				off := (rng.Float64() - 0.45) * 0.01
				px := price[spec.ID] * (1 + off)
				req = limit(id, spec.ID, side, size, round(px, 0.1))
				switch rng.IntN(10) {
				case 0:
					req.PostOnly = true
				case 1:
					req.TimeInForce = order.ImmediateOrCancel
				}
			}
			req.ReduceOnly = spec.ID != spot.ID && rng.Float64() < 0.15
			ack, evs, err := x.Submit(now, req)
			if err != nil {
				t.Fatalf("seed %d: submit %+v: %v", seed, req, err)
			}
			book(evs)
			if ack.Status == order.Open {
				live = append(live, req.ClientID)
			}
		}
		if len(live) > 0 && rng.Float64() < 0.3 {
			i := rng.IntN(len(live))
			victim := live[i]
			live = append(live[:i], live[i+1:]...)
			_, evs, err := x.Cancel(now, perp.ID, victim)
			if err != nil {
				t.Fatal(err)
			}
			book(evs)
			_, evs, err = x.Cancel(now, coin.ID, victim)
			if err != nil {
				t.Fatal(err)
			}
			book(evs)
			_, evs, err = x.Cancel(now, spot.ID, victim)
			if err != nil {
				t.Fatal(err)
			}
			book(evs)
		}
		ref.check(x, fmt.Sprintf("seed %d after hour %d orders", seed, h))
	}
	return out
}

func TestRandomOrderFlowKeepsStatementsConsistentWithEvents(t *testing.T) {
	var total flow
	runs := []struct {
		latency sim.Latency
		vol     float64
		usdt    string
		btc     string
		shared  bool
	}{
		{sim.Latency{}, 0.01, "200000", "5", false},
		{sim.Latency{Submit: 30 * time.Minute, Report: time.Second}, 0.01, "200000", "5", false},
		// Thin accounts and wild prices, so liquidations and shortfalls happen.
		{sim.Latency{}, 0.04, "3000", "0.1", false},
		{sim.Latency{Submit: time.Second}, 0.04, "3000", "0.1", false},
		// One wallet for spot and derivatives.
		{sim.Latency{}, 0.01, "200000", "5", true},
		{sim.Latency{}, 0.04, "3000", "0.1", true},
	}
	for ri, r := range runs {
		for seed := uint64(1); seed <= 25; seed++ {
			f := randomRun(t, seed+uint64(ri)*1000, r.latency, r.vol, r.usdt, r.btc, r.shared)
			total.fills += f.fills
			total.spotFills += f.spotFills
			total.liquidations += f.liquidations
			total.funding += f.funding
			total.cancels += f.cancels
			total.rejects += f.rejects
			total.expired += f.expired
			total.partial += f.partial
		}
	}
	t.Logf("exercised: %+v", total)
	if total.fills < 500 || total.spotFills < 200 || total.liquidations == 0 || total.cancels == 0 || total.rejects == 0 || total.expired == 0 {
		t.Errorf("the random runs did not exercise enough: %+v", total)
	}
}
