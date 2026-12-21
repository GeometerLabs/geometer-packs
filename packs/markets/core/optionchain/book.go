// From dedun/core/optionchain/book.go, 6 Dec 2026; changes: module path renamed.

package optionchain

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/marketdata"
	"github.com/GeometerLabs/markets/core/risk"
)

// Book is the option chain of one series as a strategy sees it at a decision:
// the latest ticker of every contract that was available at the book's clock,
// and nothing later. It is built only from events handed to Observe, in
// replay order, and it reads no clock of its own: every query takes the
// decision time, and a quote older than the caller's maximum age, a quote that
// shows one side of the market only, and a contract at or past its expiry
// are not quotes at all.
//
// It is the point-in-time chain that the implied-volatility features and the
// option structures of a strategy spec are chosen from.
type Book struct {
	series instrument.ID
	prefix string
	quotes map[instrument.ID]*Quote
	// purged is the clock at the last purge of expired contracts.
	purged time.Time
}

// Quote is the latest ticker of one contract. Prices are in the premium asset
// per unit of the underlying; volatilities are annualised fractions.
type Quote struct {
	ID      instrument.ID
	Expiry  time.Time
	Strike  float64
	StrikeD decimal.Decimal
	Right   instrument.Right

	Bid, Ask, Mark float64
	MarkIV         float64
	Delta          float64
	Underlying     float64
	OpenInterest   float64
	// At is when the ticker became available.
	At time.Time
}

// Quoted reports whether the quote shows both sides of the market.
func (q *Quote) Quoted() bool { return q.Bid > 0 && q.Ask > 0 && q.Ask >= q.Bid }

// NewBook returns an empty book for the series, such as
// "deribit:option:BTC-USD:BTC".
func NewBook(series instrument.ID) *Book {
	return &Book{series: series, prefix: instrument.SeriesPrefix(series), quotes: map[instrument.ID]*Quote{}}
}

// Series is the series the book holds.
func (b *Book) Series() instrument.ID { return b.series }

// Len is the number of contracts the book holds a quote for.
func (b *Book) Len() int { return len(b.quotes) }

// Observe folds one event into the book. It reports whether the event was an
// option ticker of the book's series. A contract's ticker replaces its
// previous one; contracts past their expiry are dropped as the clock passes
// them.
func (b *Book) Observe(e *marketdata.Event) bool {
	t := e.OptionTicker
	if t == nil || !strings.HasPrefix(string(t.Instrument), b.prefix) {
		return false
	}
	d, ok := instrument.SplitDated(t.Instrument)
	if !ok || d.Kind != instrument.Option || d.Series != b.series {
		return false
	}
	at := e.AvailableAt()
	if at.Sub(b.purged) >= time.Hour {
		for id, q := range b.quotes {
			if !q.Expiry.After(at) {
				delete(b.quotes, id)
			}
		}
		b.purged = at
	}
	if !d.Expiry.After(at) {
		delete(b.quotes, t.Instrument)
		return true
	}
	if prev, ok := b.quotes[t.Instrument]; ok && at.Before(prev.At) {
		return true // an older ticker than the one held: the replay order forbids it, and the newer stands
	}
	b.quotes[t.Instrument] = &Quote{
		ID: t.Instrument, Expiry: d.Expiry, Strike: d.Strike.Float64(), StrikeD: d.Strike, Right: d.Right,
		Bid: t.Bid.Float64(), Ask: t.Ask.Float64(), Mark: t.Mark.Float64(), MarkIV: t.MarkIV.Float64(),
		Delta: t.Delta.Float64(), Underlying: t.UnderlyingPrice.Float64(), OpenInterest: t.OpenInterest.Float64(), At: at,
	}
	return true
}

// Rules says which quotes count at a decision.
type Rules struct {
	// MaxAge is the oldest a quote may be at the decision time. It must be
	// positive: a chain that is never refreshed is not a chain.
	MaxAge time.Duration
}

// fresh returns the quotes of the expiry that count at now, sorted by strike
// then right.
func (b *Book) fresh(now time.Time, expiry time.Time, r Rules) []*Quote {
	var out []*Quote
	for _, q := range b.quotes {
		if !q.Expiry.Equal(expiry) || q.At.After(now) || now.Sub(q.At) > r.MaxAge || !q.Expiry.After(now) {
			continue
		}
		out = append(out, q)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Strike != out[j].Strike {
			return out[i].Strike < out[j].Strike
		}
		return out[i].Right < out[j].Right
	})
	return out
}

// Expiries lists, soonest first, the expiries after now that have at least one
// quote that counts.
func (b *Book) Expiries(now time.Time, r Rules) []time.Time {
	seen := map[time.Time]bool{}
	for _, q := range b.quotes {
		if q.Expiry.After(now) && !q.At.After(now) && now.Sub(q.At) <= r.MaxAge {
			seen[q.Expiry] = true
		}
	}
	out := make([]time.Time, 0, len(seen))
	for t := range seen {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
	return out
}

// year is the day count of the annualisation of the venue's volatilities.
const year = 365 * 24 * time.Hour

// forward is the underlying price the expiry's latest quote was made against.
func forward(quotes []*Quote) float64 {
	var latest *Quote
	for _, q := range quotes {
		if q.Underlying > 0 && (latest == nil || q.At.After(latest.At)) {
			latest = q
		}
	}
	if latest == nil {
		return 0
	}
	return latest.Underlying
}

// atmIV is the implied volatility of one expiry at the underlying's price:
// the mean of a strike's call and put volatilities where it has both, then a
// linear interpolation in strike between the two strikes that bracket the
// price. It is not ready when the quotes do not bracket the price.
func atmIV(quotes []*Quote) (iv, under float64, ok bool) {
	under = forward(quotes)
	if under <= 0 {
		return 0, 0, false
	}
	type point struct{ strike, iv float64 }
	byStrike := map[float64][]float64{}
	for _, q := range quotes {
		if q.MarkIV > 0 {
			byStrike[q.Strike] = append(byStrike[q.Strike], q.MarkIV)
		}
	}
	pts := make([]point, 0, len(byStrike))
	for k, ivs := range byStrike {
		var sum float64
		for _, v := range ivs {
			sum += v
		}
		pts = append(pts, point{k, sum / float64(len(ivs))})
	}
	sort.Slice(pts, func(i, j int) bool { return pts[i].strike < pts[j].strike })
	for i := 0; i+1 < len(pts); i++ {
		lo, hi := pts[i], pts[i+1]
		if lo.strike <= under && under <= hi.strike {
			if hi.strike == lo.strike {
				return lo.iv, under, true
			}
			w := (under - lo.strike) / (hi.strike - lo.strike)
			return lo.iv + w*(hi.iv-lo.iv), under, true
		}
	}
	return 0, under, false
}

// ATMIV is the at-the-money implied volatility at a horizon of dte: each
// listed expiry's at-the-money volatility, and, for the two expiries that
// bracket dte, a linear interpolation of total variance (volatility squared
// times time) in time. A horizon outside the listed expiries is not
// extrapolated: ok is false.
func (b *Book) ATMIV(now time.Time, dte time.Duration, r Rules) (float64, bool) {
	if dte <= 0 {
		return 0, false
	}
	var lo, hi struct {
		t  float64
		w  float64
		ok bool
	}
	target := float64(dte) / float64(year)
	for _, expiry := range b.Expiries(now, r) {
		t := float64(expiry.Sub(now)) / float64(year)
		iv, _, ok := atmIV(b.fresh(now, expiry, r))
		if !ok {
			continue
		}
		w := iv * iv * t
		switch {
		case t <= target:
			if !lo.ok || t > lo.t {
				lo.t, lo.w, lo.ok = t, w, true
			}
		default:
			if !hi.ok || t < hi.t {
				hi.t, hi.w, hi.ok = t, w, true
			}
		}
	}
	switch {
	case lo.ok && lo.t == target:
		return math.Sqrt(lo.w / target), true
	case !lo.ok || !hi.ok:
		return 0, false
	}
	w := lo.w + (hi.w-lo.w)*(target-lo.t)/(hi.t-lo.t)
	if w <= 0 {
		return 0, false
	}
	return math.Sqrt(w / target), true
}

// Target says where to put a strike: by the option's delta, in absolute value,
// or by moneyness, the strike over the underlying price. Exactly one is set.
type Target struct {
	Delta     float64
	Moneyness float64
}

// Request asks the book for a structure.
type Request struct {
	Kind string
	// DTE is the days to expiry wanted, as a duration.
	DTE time.Duration
	// Short and Long are the strike targets of the kind's legs that sit at
	// them (Kind.UsesShort, Kind.UsesLong); a target the kind does not use is
	// zero. Put-side targets are as written and call-side ones mirrored.
	Short, Long Target
}

// Leg is one contract of a structure, long (+1) or short (-1), in Qty units
// of the structure.
type Leg struct {
	Quote *Quote
	Sign  int
	Qty   int
}

// Structure is a defined-risk option structure chosen from a chain. Premiums
// and prices are per unit of the underlying, in the premium asset; the widths
// and the maximum loss are in the strike asset (USD for Deribit's BTC
// options), where a credit spread's loss is bounded.
type Structure struct {
	Kind   string
	Expiry time.Time
	Legs   []Leg
	// Underlying is the price the chain was quoted against.
	Underlying float64
	// Credit is the net premium taken in selling at the bid and buying at the
	// ask, per unit, in the premium asset. It is negative for a debit
	// structure, which pays.
	Credit float64
	// MaxLossPerUnit is the structure's largest loss at expiry per unit of the
	// underlying, in the strike asset, with the credit converted at the
	// underlying price.
	MaxLossPerUnit float64
}

// DTETolerance is how far a listed expiry may be from the wanted days to
// expiry: a quarter of it, and at least a day.
func DTETolerance(dte time.Duration) time.Duration {
	tol := dte / 4
	if tol < 24*time.Hour {
		tol = 24 * time.Hour
	}
	return tol
}

// minQuotes is the fewest quotes an expiry needs before a structure is chosen
// from it.
const minQuotes = 6

// Select chooses the structure of the request from the chain as it stands at
// now. It returns a reason, and no structure, when one cannot be opened: no
// expiry near the wanted days to expiry, a strike that is not quoted on both
// sides near its target, or a spread that takes no credit. A structure whose
// legs cannot all be quoted is not opened.
func (b *Book) Select(now time.Time, req Request, r Rules) (Structure, string) {
	if req.DTE <= 0 || r.MaxAge <= 0 {
		return Structure{}, "no days to expiry or quote age"
	}
	tol := DTETolerance(req.DTE)
	var expiry time.Time
	best := time.Duration(math.MaxInt64)
	for _, e := range b.Expiries(now, r) {
		d := e.Sub(now) - req.DTE
		if d < 0 {
			d = -d
		}
		if d <= tol && d < best && len(b.fresh(now, e, r)) >= minQuotes {
			expiry, best = e, d
		}
	}
	if expiry.IsZero() {
		return Structure{}, fmt.Sprintf("no expiry within %s of %s", tol, req.DTE)
	}
	quotes := b.fresh(now, expiry, r)
	under := forward(quotes)
	if under <= 0 {
		return Structure{}, "no underlying price in the chain"
	}
	kind, ok := Lookup(req.Kind)
	if !ok {
		return Structure{}, fmt.Sprintf("unknown structure kind %q", req.Kind)
	}
	if why := kind.check(req); why != "" {
		return Structure{}, why
	}
	st := Structure{Kind: req.Kind, Expiry: expiry, Underlying: under}
	chosen, why := choose(kind, req, quotes, under)
	if why != "" {
		return Structure{}, why
	}
	var credit float64
	for i, row := range kind.Legs {
		q := chosen[i]
		if !q.Quoted() {
			return Structure{}, "a leg is not quoted on both sides"
		}
		st.Legs = append(st.Legs, Leg{Quote: q, Sign: row.Sign, Qty: row.Qty})
		if row.Sign < 0 {
			credit += float64(row.Qty) * q.Bid
		} else {
			credit -= float64(row.Qty) * q.Ask
		}
	}
	switch {
	case kind.Credit && !(credit > 0):
		return Structure{}, "the structure takes no credit at the bid and ask"
	case !kind.Credit && !(credit < 0):
		return Structure{}, "the structure pays no debit at the bid and ask"
	}
	st.Credit = credit
	loss, why := MaxLossPerUnit(st.Legs, under)
	if why != "" {
		return Structure{}, why
	}
	st.MaxLossPerUnit = loss
	return st, ""
}

// MaxLossPerUnit is the largest loss at expiry of the legs per unit of the
// underlying, in the strike asset, with every premium (the bid for a short
// leg and the ask for a long one) converted at the underlying price. It is
// the one calculation of a structure's maximum loss: the payoff at expiry is
// piecewise linear in the underlying, and the risk gate's StructureBounds
// evaluates it at zero and at every strike and checks the slope above the
// top one. It returns a reason when the loss is not bounded or the legs
// cannot be valued, or when no loss is possible, which is a quote that cannot
// be taken.
func MaxLossPerUnit(legs []Leg, under float64) (float64, string) {
	rl := make([]risk.Leg, len(legs))
	for i, l := range legs {
		price := l.Quote.Ask
		kind := risk.LegCall
		if l.Sign < 0 {
			price = l.Quote.Bid
		}
		if l.Quote.Right == instrument.Put {
			kind = risk.LegPut
		}
		p, err := decimal.FromFloat64(price * under)
		if err != nil {
			return 0, "a leg has no usable price"
		}
		rl[i] = risk.Leg{Kind: kind, Strike: l.Quote.StrikeD, Long: l.Sign > 0, Quantity: decimal.FromInt(int64(l.Qty)), Price: p}
	}
	b := risk.StructureBounds(rl)
	if !b.Bounded() {
		return 0, "the structure's loss is not bounded or its legs cannot be valued"
	}
	if !b.MaxLoss.IsPositive() {
		return 0, "the structure cannot lose at the bid and ask: a quote that cannot be taken"
	}
	return b.MaxLoss.Float64(), ""
}

// slot is where a strike is chosen: an anchor on one side of the money.
type slot struct {
	at    Anchor
	upper bool
	right instrument.Right
}

// bodyTolerance is how far from the underlying, as a fraction of it, the
// at-the-money strike may be.
const bodyTolerance = 0.05

// choose picks the contract of every row of the kind. The strikes of each side
// of the money are chosen nearest the money first and each must lie strictly
// beyond the one before it; both sides lie beyond the body, and the strikes
// above the money lie above those below it.
func choose(kind Kind, req Request, quotes []*Quote, under float64) ([]*Quote, string) {
	var body map[instrument.Right]*Quote
	var bodyStrike float64
	if kind.Uses(AtMoney) {
		body = atTheMoney(kind, quotes, under)
		if body == nil {
			return nil, "no strike near the underlying with every contract the structure needs"
		}
		for _, q := range body {
			bodyStrike = q.Strike
		}
	}
	var slots [2][]slot // below the money, above it
	seen := map[slot]bool{}
	for _, row := range kind.Legs {
		s := slot{row.At, row.Upper, row.Right}
		if row.At == AtMoney || seen[s] {
			continue
		}
		seen[s] = true
		side := 0
		if row.Upper {
			side = 1
		}
		slots[side] = append(slots[side], s)
	}
	target := func(a Anchor) Target {
		if a == AtShort {
			return req.Short
		}
		return req.Long
	}
	for side := range slots {
		if l := slots[side]; len(l) == 2 && Nearer(target(l[1].at), target(l[0].at)) {
			l[0], l[1] = l[1], l[0]
		}
	}
	picked := map[slot]*Quote{}
	var highestBelow float64
	for side, upper := range []bool{false, true} {
		var prev float64 // the last strike chosen on this side
		for _, s := range slots[side] {
			lo, hi := 0.0, math.Inf(1)
			switch {
			case !upper && prev > 0:
				hi = prev
			case !upper && bodyStrike > 0:
				hi = bodyStrike
			case upper && prev > 0:
				lo = prev
			case upper && bodyStrike > 0:
				lo = bodyStrike
			case upper:
				lo = highestBelow
			}
			q, ok := nearest(filter(quotes, s.right), target(s.at), under, s.right, upper, lo, hi)
			if !ok {
				where, name := "below", "short"
				if upper {
					where = "above"
				}
				if s.at == AtLong {
					name = "long"
				}
				return nil, fmt.Sprintf("no %s %s the money near the %s strike target", s.right, where, name)
			}
			picked[s] = q
			prev = q.Strike
			if !upper {
				highestBelow = math.Max(highestBelow, q.Strike)
			}
		}
	}
	chosen := make([]*Quote, len(kind.Legs))
	for i, row := range kind.Legs {
		if row.At == AtMoney {
			chosen[i] = body[row.Right]
		} else {
			chosen[i] = picked[slot{row.At, row.Upper, row.Right}]
		}
	}
	return chosen, ""
}

// atTheMoney returns, for the strike nearest the underlying (the lower on a
// tie) that has a contract of every right the kind puts at the money, those
// contracts; nil when none is within bodyTolerance of the underlying.
func atTheMoney(kind Kind, quotes []*Quote, under float64) map[instrument.Right]*Quote {
	need := map[instrument.Right]bool{}
	for _, row := range kind.Legs {
		if row.At == AtMoney {
			need[row.Right] = true
		}
	}
	byStrike := map[float64]map[instrument.Right]*Quote{}
	for _, q := range quotes {
		if need[q.Right] {
			if byStrike[q.Strike] == nil {
				byStrike[q.Strike] = map[instrument.Right]*Quote{}
			}
			byStrike[q.Strike][q.Right] = q
		}
	}
	var best map[instrument.Right]*Quote
	var bestK float64
	for k, m := range byStrike {
		if len(m) != len(need) || math.Abs(k-under) > bodyTolerance*under {
			continue
		}
		if best == nil || math.Abs(k-under) < math.Abs(bestK-under) || (math.Abs(k-under) == math.Abs(bestK-under) && k < bestK) {
			best, bestK = m, k
		}
	}
	return best
}

// filter lists the quotes of one right. A contract that shows one side of the
// market only stays on the list: the strike nearest the target is the one
// wanted, and if it cannot be traded the structure is not opened, rather than
// moved to a strike that was not asked for.
func filter(quotes []*Quote, right instrument.Right) []*Quote {
	var out []*Quote
	for _, q := range quotes {
		if q.Right == right {
			out = append(out, q)
		}
	}
	return out
}

// accept is how far a chosen contract may be from its target: delta within a
// third of it (and at least 0.05), moneyness within 3 points.
func accept(q *Quote, t Target, under float64, right instrument.Right, upper bool) bool {
	if t.Moneyness > 0 {
		return math.Abs(q.Strike/under-wantMoneyness(t, upper)) <= 0.03
	}
	return math.Abs(math.Abs(q.Delta)-wantDelta(t, right, upper)) <= math.Max(0.05, t.Delta/3)
}

// wantMoneyness is the strike over the underlying a target asks for on one
// side of the money: as written below it, reflected about 1 above it.
func wantMoneyness(t Target, upper bool) float64 {
	if upper {
		return 2 - t.Moneyness
	}
	return t.Moneyness
}

// wantDelta is the absolute delta of the contract of the right at the strike
// the target asks for on one side of the money: the target's own for an
// out-of-the-money option (a put below, a call above), and one less it for an
// in-the-money one, by put-call parity.
func wantDelta(t Target, right instrument.Right, upper bool) float64 {
	if (right == instrument.Put) != upper {
		return t.Delta
	}
	return 1 - t.Delta
}

func distance(q *Quote, t Target, under float64, right instrument.Right, upper bool) float64 {
	if t.Moneyness > 0 {
		return math.Abs(q.Strike/under - wantMoneyness(t, upper))
	}
	return math.Abs(math.Abs(q.Delta) - wantDelta(t, right, upper))
}

// nearest picks the quote whose delta or moneyness is closest to the target
// among the strikes in (lo, hi); ties go to the lower strike. It needs a
// delta on the quote when the target is a delta.
func nearest(quotes []*Quote, t Target, under float64, right instrument.Right, upper bool, lo, hi float64) (*Quote, bool) {
	var best *Quote
	for _, q := range quotes {
		if !(q.Strike > lo && q.Strike < hi) {
			continue
		}
		if t.Moneyness == 0 && q.Delta == 0 {
			continue
		}
		if best == nil || distance(q, t, under, right, upper) < distance(best, t, under, right, upper) {
			best = q
		}
	}
	if best == nil || !accept(best, t, under, right, upper) {
		return nil, false
	}
	return best, true
}

// Quotes returns the quotes of the expiry that count at now, sorted by strike
// then right: the contracts the book holds at the decision, nothing older
// than the rules allow and nothing later than now. The quotes are the book's
// own and must not be changed.
func (b *Book) Quotes(now, expiry time.Time, r Rules) []*Quote { return b.fresh(now, expiry, r) }
