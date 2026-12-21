package gauntlet

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/backtest"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Trade is one episode of the strategy being in the market: from the fill
// that took its positions away from all-zero (or flipped one) to the fill that
// brought them back to all-zero (or flipped one).
type Trade struct {
	// OpenedAt and ClosedAt are the times of the fills that opened and closed
	// the trade. ClosedAt is the time of the last equity sample for a trade
	// still open when the run ended.
	OpenedAt, ClosedAt time.Time
	// From and To are the equity samples the P&L is measured between.
	From, To time.Time
	// PnL is the equity at To less the equity at From, in the reporting
	// asset: the trade's net result after the fees, slippage, and carry or
	// financing payments incurred while it was open.
	PnL decimal.Decimal
	// Fills counts the fills of the trade.
	Fills int
	// StillOpen is true for a trade the run ended in the middle of.
	StillOpen bool
}

// EpisodeInput is what Episodes needs.
type EpisodeInput struct {
	// Fills in the order the venue reported them.
	Fills []order.Fill
	// Equity is the equity curve, sampled at the bar interval, in time order.
	Equity []backtest.Point
	// Flat gives, for an instrument, the size below which a position counts
	// as zero (the instrument's quantity step: smaller holdings are dust from
	// rounding and cannot be sold). An instrument not listed is flat only at
	// exactly zero.
	Flat map[instrument.ID]decimal.Decimal
}

// ErrEpisodes is wrapped by errors from Episodes.
var ErrEpisodes = errors.New("gauntlet: trade episodes")

// Episodes finds the strategy-level trades in a run and values each from the
// equity curve.
//
// A trade is an episode of the strategy's whole position vector, not of one
// instrument: it opens when the vector leaves all-zero and closes when it
// returns to all-zero or when any leg changes sign. A change of sign closes
// one trade and opens the next at the same fill. A pair (such as long cash
// equity, short index future) is therefore one trade, however many fills it
// takes to build and unwind.
//
// Positions come from fills in order. A spot fill whose fee is charged in the
// instrument's base asset (venues that take the fee from what they deliver)
// changes the holding by the size less the fee: buying 1.0 and paying 0.001
// leaves 0.999, which is what the strategy later sells. Without this a
// round trip would never return to zero.
//
// A trade's P&L is the equity at its close less the equity at its open, both
// read from the equity curve, so it includes every fee, slippage, and carry
// or financing payment between them. The samples are chosen so that each fill's costs
// land in exactly one trade and trades that follow each other share a
// boundary:
//   - a trade that opens from flat starts at the last sample at or before its
//     first fill, which is taken before the fill is booked, so the entry's
//     costs are in the trade;
//   - a trade ends at the first sample after its last fill, which includes the
//     exit's costs, and a trade that opens by a flip starts at that same
//     sample, so the flip's costs belong to the trade it closed;
//   - a trade still open at the end closes at the last sample.
//
// Samples taken before a fill is booked is a property of the runner: it
// samples at an instant before it processes the events of that instant. The
// tests pin the rule with a scripted run.
func Episodes(in EpisodeInput) ([]Trade, error) {
	if len(in.Equity) == 0 {
		return nil, fmt.Errorf("%w: no equity samples", ErrEpisodes)
	}
	for i := 1; i < len(in.Equity); i++ {
		if !in.Equity[i].At.After(in.Equity[i-1].At) {
			return nil, fmt.Errorf("%w: equity samples are not in time order at %d", ErrEpisodes, i)
		}
	}
	lastAtOrBefore := func(t time.Time) int {
		i := sort.Search(len(in.Equity), func(i int) bool { return in.Equity[i].At.After(t) }) - 1
		if i < 0 {
			return 0
		}
		return i
	}
	firstAfter := func(t time.Time) int {
		i := sort.Search(len(in.Equity), func(i int) bool { return in.Equity[i].At.After(t) })
		if i >= len(in.Equity) {
			return len(in.Equity) - 1
		}
		return i
	}

	type open struct {
		at         time.Time
		fromSample int
		fills      int
	}
	var (
		trades []Trade
		cur    *open
		pos    = map[instrument.ID]decimal.Decimal{}
	)
	closeTrade := func(at time.Time, toSample int, still bool) {
		from, to := in.Equity[cur.fromSample], in.Equity[toSample]
		trades = append(trades, Trade{
			OpenedAt: cur.at, ClosedAt: at, From: from.At, To: to.At,
			PnL: to.Equity.Sub(from.Equity), Fills: cur.fills, StillOpen: still,
		})
		cur = nil
	}
	for i, f := range in.Fills {
		if i > 0 && f.Exchange.Before(in.Fills[i-1].Exchange) {
			return nil, fmt.Errorf("%w: fill %d is before fill %d", ErrEpisodes, i, i-1)
		}
		before := signs(pos, in.Flat)
		delta := f.Size.Mul(decimal.FromInt(int64(f.Side.Sign())))
		if baseFee, err := feeInBase(f); err != nil {
			return nil, err
		} else if !baseFee.IsZero() {
			delta = delta.Sub(baseFee)
		}
		pos[f.Instrument] = pos[f.Instrument].Add(delta)
		after := signs(pos, in.Flat)

		wasFlat, isFlat := allZero(before), allZero(after)
		flipped := !wasFlat && !isFlat && flips(before, after)
		switch {
		case cur == nil && !isFlat:
			cur = &open{at: f.Exchange, fromSample: lastAtOrBefore(f.Exchange), fills: 1}
		case cur != nil && isFlat:
			cur.fills++
			closeTrade(f.Exchange, firstAfter(f.Exchange), false)
		case cur != nil && flipped:
			cur.fills++
			to := firstAfter(f.Exchange)
			closeTrade(f.Exchange, to, false)
			cur = &open{at: f.Exchange, fromSample: to, fills: 1}
		case cur != nil:
			cur.fills++
		}
		// Leaving flat and flat again within one fill cannot happen; a fill
		// while flat and staying flat (a dust-sized fill) opens nothing.
	}
	if cur != nil {
		closeTrade(in.Equity[len(in.Equity)-1].At, len(in.Equity)-1, true)
	}
	return trades, nil
}

// feeInBase returns the part of a spot fill's fee charged in the instrument's
// base asset, which reduces what the strategy holds. For equity/futures symbols
// whose fees are always charged in settlement currency, this returns zero.
func feeInBase(f order.Fill) (decimal.Decimal, error) {
	if f.Instrument == "" {
		return decimal.Zero, fmt.Errorf("%w: fill has empty instrument", ErrEpisodes)
	}
	if base, ok := parseSpotBase(f.Instrument); ok && f.Fee.Asset == base {
		return f.Fee.Value, nil
	}
	return decimal.Zero, nil
}

// parseSpotBase extracts the base asset from a canonical spot instrument ID of
// the form "venue:spot:BASE-QUOTE". Non-spot and exchange-prefixed stock
// symbols (such as "NSE:NIFTYBEES") return ("", false).
func parseSpotBase(id instrument.ID) (money.Asset, bool) {
	fields := strings.Split(string(id), ":")
	if len(fields) != 3 || instrument.Kind(fields[1]) != instrument.Spot {
		return "", false
	}
	pair := fields[2]
	for i := 0; i < len(pair); i++ {
		if pair[i] != '-' {
			continue
		}
		base, quote := money.Asset(pair[:i]), money.Asset(pair[i+1:])
		if base.Validate() == nil && quote.Validate() == nil {
			return base, true
		}
	}
	return "", false
}

// signs maps each instrument to -1, 0 or 1, treating holdings below the
// instrument's flat threshold as zero.
func signs(pos map[instrument.ID]decimal.Decimal, flat map[instrument.ID]decimal.Decimal) map[instrument.ID]int {
	out := make(map[instrument.ID]int, len(pos))
	for id, p := range pos {
		if limit, ok := flat[id]; ok && p.Abs().LessThan(limit) {
			continue
		}
		out[id] = p.Sign()
	}
	return out
}

func allZero(s map[instrument.ID]int) bool {
	for _, v := range s {
		if v != 0 {
			return false
		}
	}
	return true
}

// flips reports whether some instrument changed from one sign to the other.
func flips(before, after map[instrument.ID]int) bool {
	for id, b := range before {
		if a := after[id]; b != 0 && a != 0 && a != b {
			return true
		}
	}
	return false
}
