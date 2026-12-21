// From dedun/core/portfolio/property_test.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"math/big"
	"math/rand/v2"
	"testing"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// roundingBound is the most that n roundings to 8 places can move a sum from
// its exact value: half a unit in the last place each, plus a hair for the
// 24-place average entry.
func roundingBound(n int) *big.Rat {
	bound := big.NewRat(int64(n), 2*100_000_000)
	return bound.Add(bound, big.NewRat(1, 1_000_000_000_000_000))
}

func withinBound(got decimal.Decimal, want *big.Rat, n int) (diff *big.Rat, ok bool) {
	diff = new(big.Rat).Sub(got.Rat(), want)
	return diff, new(big.Rat).Abs(diff).Cmp(roundingBound(n)) <= 0
}

type historyFill struct {
	signed decimal.Decimal // signed size in the instrument's quantity unit
	price  decimal.Decimal
}

func randomSide(rng *rand.Rand, position decimal.Decimal) (order.Side, int) {
	// Half the time trade against the position so that reductions and flips
	// are common; otherwise any side.
	if !position.IsZero() && rng.IntN(2) == 0 {
		if position.IsPositive() {
			return order.Sell, -1
		}
		return order.Buy, 1
	}
	if rng.IntN(2) == 0 {
		return order.Buy, 1
	}
	return order.Sell, -1
}

// perpProperty drives random fills through a perpetual and checks, after
// every fill and at several marks, that the book's realised plus unrealised
// P&L equals the P&L of the whole fill history computed directly, up to the
// ledger rounding of each realisation, and that the ledger always balances.
// pnl returns the exact P&L of holding one signed fill to the mark.
//
// Along the way the venue also settles the open position at a random price
// near its entry (a session settlement cash flow): the amount goes to cash and
// the entry resets, which must leave total P&L, and so its agreement with the
// fill history, untouched.
func perpProperty(t *testing.T, spec instrument.Spec, venue string, settle money.Asset, deposited string,
	randomFill func(rng *rand.Rand) (size, price, fee decimal.Decimal), randomMark func(rng *rand.Rand) decimal.Decimal,
	exactPnL func(q, price, mark decimal.Decimal) *big.Rat,
	settledAt func(h Holding, price decimal.Decimal) decimal.Decimal) {
	t.Helper()
	for seed := uint64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewPCG(seed, 2026))
		b := newBook(t)
		deposit(t, b, venue, string(settle), deposited)
		var history []historyFill
		position, fees := decimal.Zero, decimal.Zero
		reductions := 0
		for i := range 80 {
			side, sign := randomSide(rng, position)
			size, price, fee := randomFill(rng)
			f := fill(spec, decimal.FromInt(int64(i)).String(), side, price.String(), size.String(), "")
			f.Fee = money.New(settle, fee)
			if !position.IsZero() && position.Sign() != sign {
				reductions++
			}
			mustFill(t, b, spec, f)
			signed := size
			if sign < 0 {
				signed = size.Neg()
			}
			position = position.Add(signed)
			fees = fees.Add(fee)
			history = append(history, historyFill{signed, price})

			if got := b.Position(spec.ID); !got.Equal(position) {
				t.Fatalf("seed %d fill %d: position %s, want %s", seed, i, got, position)
			}
			if h, _ := b.Holding(spec.ID); !position.IsZero() && rng.IntN(5) == 0 {
				moved := h.AvgEntry.Mul(decimal.New(10_000+rng.Int64N(601)-300, 4)) // within 3% of entry
				cf := flow("s"+decimal.FromInt(int64(i)).String(), account.Settlement, spec.ID, money.New(settle, settledAt(h, moved)))
				if applied, err := b.ApplyCashFlow(venue, cf); err != nil || !applied {
					t.Fatalf("seed %d fill %d: settlement flow %s = %v, %v", seed, i, cf.Amount, applied, err)
				}
			}
			if h, _ := b.Holding(spec.ID); position.IsZero() && !h.AvgEntry.IsZero() {
				t.Fatalf("seed %d fill %d: flat position keeps average entry %s", seed, i, h.AvgEntry)
			}
			for _, line := range b.Journal().TrialBalance() {
				if !line.Net().IsZero() {
					t.Fatalf("seed %d fill %d: trial balance in %s off by %s", seed, i, line.Asset, line.Net())
				}
			}
		}
		if err := b.Journal().Verify(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		realized, _ := b.Realized(spec.ID)
		total := realized.Total().Value
		// Cash is the deposit, plus the realised P&L the ledger booked, less
		// fees: exactly, with nothing to round.
		wantCash(t, b, venue, string(settle), d(deposited).Add(total).Sub(fees).String())

		for range 6 {
			mark := randomMark(rng)
			unrealised, err := b.Unrealised(spec.ID, mark)
			if err != nil {
				t.Fatal(err)
			}
			exact := new(big.Rat)
			for _, h := range history {
				exact.Add(exact, exactPnL(h.signed, h.price, mark))
			}
			if diff, ok := withinBound(total.Add(unrealised.Value), exact, reductions+1); !ok {
				t.Fatalf("seed %d, mark %s: realised %s + unrealised %s = %s, history says %s (off by %s after %d reductions)",
					seed, mark, total, unrealised.Value, total.Add(unrealised.Value), exact.FloatString(12), diff.FloatString(12), reductions)
			}
		}
	}
}

// inverseSettlement is what an inverse position earns by settling at price:
// size * multiplier * (1/entry - 1/price) = exposure * (price - entry) / (entry * price).
func inverseSettlement(h Holding, price decimal.Decimal) decimal.Decimal {
	multiplier, _ := h.Spec.Multiplier()
	exposure := h.Size.Mul(multiplier)
	amount, err := exposure.Mul(price.Sub(h.AvgEntry)).Quo(h.AvgEntry.Mul(price), 8, decimal.ToNearestEven)
	if err != nil {
		panic(err)
	}
	return amount
}

func TestPropertyLinearPerpMatchesFillHistory(t *testing.T) {
	perpProperty(t, linearPerp(), "binance", "USDT", "1000000",
		func(rng *rand.Rand) (size, price, fee decimal.Decimal) {
			size = decimal.New(1+rng.Int64N(2000), 3)           // 0.001 to 2.000
			price = decimal.New(500_000+rng.Int64N(200_001), 1) // 50000.0 to 70000.0
			fee = decimal.New(rng.Int64N(600)-100, 2)           // a rebate of 1.00 up to a fee of 4.99
			return
		},
		func(rng *rand.Rand) decimal.Decimal { return decimal.New(400_000+rng.Int64N(400_001), 1) },
		// A linear fill of q at p is worth q * (mark - p) at the mark.
		func(q, price, mark decimal.Decimal) *big.Rat {
			return new(big.Rat).Mul(q.Rat(), new(big.Rat).Sub(mark.Rat(), price.Rat()))
		},
		// Settling at a price pays size * (price - entry).
		func(h Holding, price decimal.Decimal) decimal.Decimal {
			return h.Size.Mul(price.Sub(h.AvgEntry)).Round(8, decimal.ToNearestEven)
		})
}

func TestPropertyInversePerpMatchesFillHistory(t *testing.T) {
	perpProperty(t, faceValuePerp(), "deribit", "BTC", "100",
		func(rng *rand.Rand) (size, price, fee decimal.Decimal) {
			size = decimal.New(10*(1+rng.Int64N(500)), 0)                    // 10 to 5000 USD in steps of 10
			price = decimal.New(40_000+rng.Int64N(120_001), 0).Mul(d("0.5")) // 20000 to 80000 in 0.5 steps
			fee = decimal.New(rng.Int64N(3000), 8)
			return
		},
		func(rng *rand.Rand) decimal.Decimal { return decimal.New(20_000+rng.Int64N(60_001), 0) },
		// An inverse fill of q USD at p is worth q * (1/p - 1/mark) BTC; the
		// harmonic average entry preserves exactly this sum.
		func(q, price, mark decimal.Decimal) *big.Rat {
			inverse := new(big.Rat).Sub(new(big.Rat).Inv(price.Rat()), new(big.Rat).Inv(mark.Rat()))
			return inverse.Mul(inverse, q.Rat())
		},
		// Settling at a price pays size * (1/entry - 1/price) BTC.
		inverseSettlement)
}

func TestPropertyContractsPerpMatchesFillHistory(t *testing.T) {
	perpProperty(t, contractsPerp(), "binance", "BTC", "100",
		func(rng *rand.Rand) (size, price, fee decimal.Decimal) {
			size = decimal.FromInt(1 + rng.Int64N(60)) // contracts of 100 USD
			price = decimal.New(200_000+rng.Int64N(600_001), 1)
			fee = decimal.New(rng.Int64N(3000), 8)
			return
		},
		func(rng *rand.Rand) decimal.Decimal { return decimal.New(200_000+rng.Int64N(600_001), 1) },
		func(q, price, mark decimal.Decimal) *big.Rat {
			inverse := new(big.Rat).Sub(new(big.Rat).Inv(price.Rat()), new(big.Rat).Inv(mark.Rat()))
			return inverse.Mul(inverse, new(big.Rat).Mul(q.Rat(), big.NewRat(100, 1)))
		},
		inverseSettlement)
}

// TestPropertySpotQuoteFees: with fees in the quote asset every cash amount is
// exact (5 decimal sizes times 2 decimal prices), so the equity the wallet
// implies equals the history's P&L exactly, and the book's realised plus
// unrealised P&L matches it to the rounding of each realisation.
func TestPropertySpotQuoteFees(t *testing.T) {
	spot := spotBTCUSDT()
	for seed := uint64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewPCG(seed, 7))
		b := newBook(t)
		deposit(t, b, "binance", "USDT", "10000000")
		var history []historyFill
		position, fees := decimal.Zero, decimal.Zero
		reductions := 0
		for i := range 80 {
			side, sign := randomSide(rng, position)
			size := decimal.New(1+rng.Int64N(50_000), 5)
			price := decimal.New(5_000_000+rng.Int64N(2_000_001), 2)
			fee := decimal.New(rng.Int64N(300), 2)
			f := fill(spot, decimal.FromInt(int64(i)).String(), side, price.String(), size.String(), "")
			f.Fee = money.New("USDT", fee)
			if !position.IsZero() && position.Sign() != sign {
				reductions++
			}
			mustFill(t, b, spot, f)
			signed := size
			if sign < 0 {
				signed = size.Neg()
			}
			position = position.Add(signed)
			fees = fees.Add(fee)
			history = append(history, historyFill{signed, price})
			// The holding follows the wallet.
			if !b.Position(spot.ID).Equal(position) || !b.Cash("binance", "BTC").Value.Equal(position) {
				t.Fatalf("seed %d fill %d: position %s, wallet %s, want %s", seed, i, b.Position(spot.ID), b.Cash("binance", "BTC"), position)
			}
		}
		if err := b.Journal().Verify(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		mark := decimal.New(500_000+rng.Int64N(200_001), 1)
		equity, err := b.Equity("USDT", func(a money.Asset) (decimal.Decimal, bool) { return mark, a == "BTC" }, nil)
		if err != nil {
			t.Fatal(err)
		}
		exact := new(big.Rat)
		for _, h := range history {
			exact.Add(exact, new(big.Rat).Mul(h.signed.Rat(), new(big.Rat).Sub(mark.Rat(), h.price.Rat())))
		}
		want := new(big.Rat).Add(exact, new(big.Rat).Sub(d("10000000").Rat(), fees.Rat()))
		if equity.Value.Rat().Cmp(want) != 0 {
			t.Fatalf("seed %d: equity %s, history says %s", seed, equity.Value, want.FloatString(12))
		}
		realized, _ := b.Realized(spot.ID)
		unrealised, err := b.Unrealised(spot.ID, mark)
		if err != nil {
			t.Fatal(err)
		}
		if diff, ok := withinBound(realized.Total().Value.Add(unrealised.Value), exact, reductions+1); !ok {
			t.Fatalf("seed %d: realised + unrealised off from history by %s", seed, diff.FloatString(12))
		}
	}
}

// TestPropertySpotBaseFees: buys pay their fee in the BTC received and sells
// in USDT, as Binance does. The holding must follow the wallet exactly, and
// the books must balance after every fill.
func TestPropertySpotBaseFees(t *testing.T) {
	spot := spotBTCUSDT()
	for seed := uint64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewPCG(seed, 11))
		b := newBook(t)
		deposit(t, b, "binance", "USDT", "10000000")
		for i := range 80 {
			price := decimal.New(5_000_000+rng.Int64N(2_000_001), 2)
			held := b.Position(spot.ID)
			var f order.Fill
			if held.IsPositive() && rng.IntN(2) == 0 {
				size := held
				if rng.IntN(2) == 0 {
					size = held.Mul(d("0.5")).Round(5, decimal.ToZero)
				}
				if !size.IsPositive() {
					continue
				}
				f = fill(spot, decimal.FromInt(int64(i)).String(), order.Sell, price.String(), size.String(), "")
				f.Fee = money.New("USDT", size.Mul(price).Mul(d("0.001")).Round(8, decimal.ToNearestEven))
			} else {
				size := decimal.New(1+rng.Int64N(50_000), 5)
				f = fill(spot, decimal.FromInt(int64(i)).String(), order.Buy, price.String(), size.String(), "")
				f.Fee = money.New("BTC", size.Mul(d("0.001")).Round(8, decimal.ToNearestEven))
			}
			mustFill(t, b, spot, f)
			if !b.Position(spot.ID).Equal(b.Cash("binance", "BTC").Value) {
				t.Fatalf("seed %d fill %d: position %s, wallet %s", seed, i, b.Position(spot.ID), b.Cash("binance", "BTC"))
			}
			if b.Cash("binance", "BTC").Value.IsNegative() {
				t.Fatalf("seed %d fill %d: sold more than the wallet held", seed, i)
			}
		}
		if err := b.Journal().Verify(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
	}
}

// TestPropertyOptionsBalance trades an inverse call at random, then expires
// whatever is left. Every entry must balance after rounding, the position
// must end flat, and the inventory that carries the premium cost basis must
// end within the rounding of the realisations of zero.
func TestPropertyOptionsBalance(t *testing.T) {
	call := btcCall73000(t)
	inventory := func(b *Book) decimal.Decimal {
		for _, balance := range b.Journal().Balances() {
			if a := balance.Account; a.Instrument == call.ID && a.Kind == "inventory" {
				return balance.Amount.Value
			}
		}
		return decimal.Zero
	}
	for seed := uint64(1); seed <= 40; seed++ {
		rng := rand.New(rand.NewPCG(seed, 13))
		b := newBook(t)
		deposit(t, b, "deribit", "BTC", "1000")
		position, fees, premiums := decimal.Zero, decimal.Zero, decimal.Zero
		realisations := 1 // the expiry
		for i := range 40 {
			side, sign := randomSide(rng, position)
			size := decimal.New(1+rng.Int64N(50), 1)     // 0.1 to 5.0
			price := decimal.New(10+rng.Int64N(2000), 4) // 0.0010 to 0.2009
			fee := decimal.New(rng.Int64N(300), 8)
			f := fill(call, decimal.FromInt(int64(i)).String(), side, price.String(), size.String(), "")
			f.Fee = money.New("BTC", fee)
			if !position.IsZero() && position.Sign() != sign {
				realisations++
			}
			mustFill(t, b, call, f)
			signed := size
			if sign < 0 {
				signed = size.Neg()
			}
			position = position.Add(signed)
			fees = fees.Add(fee)
			premiums = premiums.Add(signed.Mul(price)) // paid by a buyer
			for _, line := range b.Journal().TrialBalance() {
				if !line.Net().IsZero() {
					t.Fatalf("seed %d fill %d: trial balance off by %s", seed, i, line.Net())
				}
			}
		}
		// Option value at any premium mark is held out of cash, so equity is
		// cash plus value.
		mark := d("0.05")
		equity, err := b.Equity("BTC", nil, func(instrument.ID) (decimal.Decimal, bool) { return mark, true })
		if err != nil {
			t.Fatal(err)
		}
		wantEquity := d("1000").Sub(fees).Sub(premiums).Add(position.Mul(mark))
		if !equity.Value.Equal(wantEquity) {
			t.Fatalf("seed %d: equity %s, want cash + value = %s", seed, equity.Value, wantEquity)
		}

		if position.IsZero() {
			continue
		}
		settlement := decimal.FromInt(40_000 + rng.Int64N(60_000))
		side, closing := order.Sell, position
		if position.IsNegative() {
			side, closing = order.Buy, position.Neg()
		}
		mustFill(t, b, call, venueFill(call, order.ExerciseFill, "X", side, settlement.String(), closing.String(), ""))
		if !b.Position(call.ID).IsZero() {
			t.Fatalf("seed %d: position %s after expiry", seed, b.Position(call.ID))
		}
		payoff, err := call.Payoff(position, settlement, decimal.Rounding{Places: 8, Mode: decimal.ToNearestEven})
		if err != nil {
			t.Fatal(err)
		}
		// Cash is the deposit less fees and premiums paid, plus the payoff:
		// exactly, since premiums have 5 places.
		wantCash(t, b, "deribit", "BTC", d("1000").Sub(fees).Sub(premiums).Add(payoff.Value).String())
		if err := b.Journal().Verify(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		realized, _ := b.Realized(call.ID)
		// The ledger's realised P&L equals the cash P&L to the rounding of
		// each realisation, and so does the inventory left behind.
		cashPnL := new(big.Rat).Sub(payoff.Value.Rat(), premiums.Rat())
		if diff, ok := withinBound(realized.Total().Value, cashPnL, realisations); !ok {
			t.Fatalf("seed %d: realised %s, cash P&L %s (off by %s)", seed, realized.Total().Value, cashPnL.FloatString(12), diff.FloatString(12))
		}
		if dust := inventory(b); new(big.Rat).Abs(dust.Rat()).Cmp(roundingBound(realisations)) > 0 {
			t.Fatalf("seed %d: inventory %s after expiry", seed, dust)
		}
	}
}
