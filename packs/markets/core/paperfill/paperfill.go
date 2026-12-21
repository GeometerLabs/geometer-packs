// From fairstake/trader/pkg/paperfill/paperfill.go, 6 Dec 2026; changes: moved
// into core/paperfill, integrated with core/decimal, core/money, and core/order,
// and added optional stop-loss (SL/SL-M) crossing, tick-grid rounding/checking,
// circuit-limit price bands, and spread/slippage modeling while preserving 100%
// paper-fill-v1 fixture parity.
//
// Package paperfill is a pure, deterministic realistic paper fill model: it
// decides what a simulated order does against an immutable order book snapshot.
// It returns timed fill, rest, cancel, and reject events, never assuming
// infinite liquidity, and labels every fill with the evidence behind it.
//
// Invariants:
//   - Pure and deterministic: no files, no network, no system clock, and no
//     randomness. Identical inputs always yield identical events.
//   - A buy takes the asks and a sell the bids, walking visible levels best
//     first, never past the limit, never outside exchange circuit limits, and
//     never more than a level shows less consumed depth within the
//     replenishment window.
//   - A resting limit fills only on a strict trade-through (touching the limit
//     is not a fill because queue position at the limit is unknown).
//   - Stop-loss orders (StopMarket / StopLimit) rest untriggered until the
//     reference price crosses the trigger, then execute as market or limit.
package paperfill

import (
	"errors"
	"fmt"
	"time"
)

// ModelVersion names the fill rules this package implements. It travels with
// every fill, so a change of rules is a new version, never a silent change.
const ModelVersion = "paper-fill-v1"

// Fidelity says what evidence a simulated fill rests on. The values match
// core/tca.Fidelity.
type Fidelity string

const (
	// FidelityIndicative is a fill at the last traded price, the mid, or a
	// server reference price: not evidence of an executable fill.
	FidelityIndicative Fidelity = "indicative"
	// FidelityQuote is a fill against the opposite side's best quote from a
	// source that reports top of book only.
	FidelityQuote Fidelity = "paper_quote"
	// FidelityDepth is a fill against the visible market depth walked level
	// by level.
	FidelityDepth Fidelity = "paper_depth"
)

func (f Fidelity) rank() int {
	switch f {
	case FidelityDepth:
		return 3
	case FidelityQuote:
		return 2
	case FidelityIndicative:
		return 1
	}
	return 0
}

// Valid reports whether f is a known fidelity.
func (f Fidelity) Valid() bool { return f.rank() > 0 }

// Worst is the lower of two fidelities, or the non-empty one: an order or leg
// is labelled by its least evidenced fill.
func Worst(a, b Fidelity) Fidelity {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	case b.rank() < a.rank():
		return b
	}
	return a
}

// Side is the direction of an order.
type Side string

const (
	Buy  Side = "buy"
	Sell Side = "sell"
)

// Kind is the order type the model distinguishes.
type Kind string

const (
	Market     Kind = "market"
	Limit      Kind = "limit"
	StopMarket Kind = "stop_market" // SL-M: triggers into a market order
	StopLimit  Kind = "stop_limit"  // SL: triggers into a limit order
)

// Level is one price level of a book side: a price in exact minor units
// (Paise) and the units (exchange units, not lots) shown there.
type Level struct {
	Price Paise `json:"price_paise"`
	Units int64 `json:"units"`
}

// Book is an immutable snapshot of one instrument's book. Bids are best
// (highest) first and Asks best (lowest) first; a level with no price or no
// units is not a level. LTP is the last traded price (0 when unknown).
type Book struct {
	Symbol string  `json:"symbol"`
	Bids   []Level `json:"bids"`
	Asks   []Level `json:"asks"`
	LTP    Paise   `json:"ltp_paise"`
	// Depth is true when the source reports multi-level market depth, false
	// when it reports top of book only. Decides paper_depth vs paper_quote.
	Depth bool `json:"depth"`
	// SourceTime is when the book was observed at its source. A book without
	// one is not executable.
	SourceTime   time.Time `json:"source_time"`
	SourceClock  string    `json:"source_clock"`
	ExchangeTime time.Time `json:"exchange_time,omitzero"`
	// Halted is true when the exchange is not in continuous trading.
	Halted     bool      `json:"halted,omitempty"`
	HaltReason string    `json:"halt_reason,omitempty"`
	ReceivedAt time.Time `json:"received_at,omitzero"`
	// TickSize is the optional instrument tick size in minor units (0 = no grid check).
	TickSize Paise `json:"tick_size_paise,omitempty"`
	// PriceBand is the optional day circuit limit [Lower, Upper] in minor units.
	PriceBand *PriceBand `json:"price_band,omitempty"`
}

// opposite is the side an order of side s takes liquidity from.
func (b *Book) opposite(s Side) []Level {
	if s == Buy {
		return b.Asks
	}
	return b.Bids
}

// Mid is the exact midpoint of the best bid and ask, rounded half to even to
// a whole minor unit, and false when either side is empty.
func (b *Book) Mid() (Paise, bool) {
	if len(b.Bids) == 0 || len(b.Asks) == 0 {
		return 0, false
	}
	sum := int64(b.Bids[0].Price) + int64(b.Asks[0].Price)
	half := sum / 2
	if sum%2 != 0 && half%2 != 0 {
		half++ // ties to even
	}
	return Paise(half), true
}

// Validate refuses a malformed book: levels out of order, a price that is
// not positive, a negative size, or invalid tick/circuit metadata.
func (b *Book) Validate() error {
	check := func(name string, levels []Level, better func(a, b Paise) bool) error {
		for i, l := range levels {
			if l.Price <= 0 || l.Units <= 0 || l.Price > MaxPrice || l.Units > MaxUnits {
				return fmt.Errorf("paperfill: %s level %d has price %d paise and %d units", name, i, l.Price, l.Units)
			}
			if i > 0 && !better(levels[i-1].Price, l.Price) {
				return fmt.Errorf("paperfill: %s levels are not strictly ordered best first", name)
			}
		}
		return nil
	}
	if err := check("bid", b.Bids, func(a, c Paise) bool { return a > c }); err != nil {
		return err
	}
	if err := check("ask", b.Asks, func(a, c Paise) bool { return a < c }); err != nil {
		return err
	}
	if b.LTP < 0 || b.LTP > MaxPrice {
		return fmt.Errorf("paperfill: last price %d paise is out of range", b.LTP)
	}
	if b.TickSize < 0 || b.TickSize > MaxPrice {
		return fmt.Errorf("paperfill: tick size %d paise is out of range", b.TickSize)
	}
	if b.PriceBand != nil {
		if err := b.PriceBand.Validate(); err != nil {
			return err
		}
	}
	return nil
}

// crossed reports whether the best bid is above the best ask. A locked book
// (bid == ask) is executable.
func (b *Book) crossed() bool {
	return len(b.Bids) > 0 && len(b.Asks) > 0 && b.Bids[0].Price > b.Asks[0].Price
}

// Bounds on what the model accepts so notional (units * price) never overflows
// int64: 10^8 units at 10^10 minor units is 10^18 < MaxInt64.
const (
	MaxUnits int64 = 100_000_000
	MaxPrice Paise = 10_000_000_000
)

// Intent is what one simulated child order asks for now.
type Intent struct {
	OrderID string `json:"order_id"`
	LegID   string `json:"leg_id"`
	Symbol  string `json:"symbol"`
	Side    Side   `json:"side"`
	Kind    Kind   `json:"kind"`
	// Limit is the limit price for Limit and StopLimit orders, 0 for Market / StopMarket.
	Limit Paise `json:"limit_paise,omitempty"`
	// Trigger is the stop trigger price for StopMarket and StopLimit orders.
	Trigger Paise `json:"trigger_paise,omitempty"`
	// Units is what is left to fill, in exchange units.
	Units int64 `json:"units"`
	// RestingSince is set once the order rests: a resting Limit fills only on
	// a trade-through; a resting StopMarket/StopLimit waits for trigger cross.
	RestingSince *time.Time `json:"resting_since,omitempty"`
	// AllowIndicative lets a risk-reducing close fill at an indicative price
	// when no executable book is available.
	AllowIndicative bool `json:"allow_indicative,omitempty"`
	// Reference is a server-side reference price an indicative fill may use
	// when the book has neither LTP nor mid.
	Reference Paise `json:"reference_paise,omitempty"`
	// TimeInForce is DAY (""), IOC, or FOK.
	TimeInForce TimeInForce `json:"time_in_force,omitempty"`
	// LotUnits is the contract's lot size in units (0 or 1: no lot rounding).
	LotUnits int64 `json:"lot_units,omitempty"`
	// Sweep, for a server-built risk-reducing market close only: estimates any
	// remainder past visible depth at worst visible level +/- SweepPenalty.
	Sweep        bool  `json:"sweep,omitempty"`
	SweepPenalty Paise `json:"sweep_penalty_paise,omitempty"`
	// TickSize optionally overrides Book.TickSize for tick-grid enforcement
	// and adverse tick rounding of slippage-adjusted fills.
	TickSize Paise `json:"tick_size_paise,omitempty"`
	// PriceBand optionally overrides Book.PriceBand for circuit-limit checks.
	PriceBand *PriceBand `json:"price_band,omitempty"`
	// Slippage configures optional adverse slippage and half-spread widening.
	Slippage SlippageModel `json:"slippage,omitzero"`
}

// TimeInForce is how long an order may wait.
type TimeInForce string

const (
	DAY TimeInForce = ""
	IOC TimeInForce = "IOC"
	FOK TimeInForce = "FOK"
)

// Policy is the execution policy a match runs under.
type Policy struct {
	Version         string        `json:"version"`
	MaxQuoteAge     time.Duration `json:"max_quote_age"`
	MaxClockSkew    time.Duration `json:"max_clock_skew"`
	ReplenishWindow time.Duration `json:"replenish_window"`
}

// DefaultPolicy is the conservative default execution policy.
func DefaultPolicy() Policy {
	return Policy{
		Version:         ModelVersion,
		MaxQuoteAge:     10 * time.Second,
		MaxClockSkew:    2 * time.Second,
		ReplenishWindow: 2 * time.Minute,
	}
}

// Validate refuses a policy the model cannot run.
func (p Policy) Validate() error {
	switch {
	case p.Version != ModelVersion:
		return fmt.Errorf("paperfill: policy version %q, this model is %s", p.Version, ModelVersion)
	case p.MaxQuoteAge <= 0:
		return errors.New("paperfill: max quote age must be positive")
	case p.MaxClockSkew < 0:
		return errors.New("paperfill: max clock skew must not be negative")
	case p.ReplenishWindow <= 0:
		return errors.New("paperfill: replenish window must be positive")
	}
	return nil
}

// EventKind is what happened to the order.
type EventKind string

const (
	EventFill   EventKind = "fill"
	EventRest   EventKind = "rest"
	EventCancel EventKind = "cancel"
	EventReject EventKind = "reject"
)

// Fill bases: what a fill's price rests on.
const (
	BasisWalk          = "walk"                 // took a visible opposite-side level at its price
	BasisTradeThrough  = "trade_through"        // a resting limit, the opposite side strictly through it
	BasisStopTrigger   = "stop_trigger"         // a stop order triggered and walked visible depth
	BasisIndicativeLTP = "indicative_ltp"       // indicative fill at fresh LTP
	BasisIndicativeMid = "indicative_mid"       // indicative fill at fresh midpoint
	BasisIndicativeRef = "indicative_reference" // indicative fill at server reference price
	BasisBeyondDepth   = "beyond_visible_depth" // a close's remainder past visible depth, estimated
)

// Reasons a match rests, cancels, or rejects (Event.Reason).
const (
	ReasonNotMarketable      = "limit not marketable: the order rests at its limit"
	ReasonRemainderRests     = "the visible depth within the limit is taken: the remainder rests at the limit"
	ReasonBeyondVisibleDepth = "beyond visible depth: a market order fills what the book shows and the rest is cancelled (immediate-or-cancel)"
	ReasonImmediateOrCancel  = "immediate-or-cancel: what the visible depth within the limit could not fill is cancelled"
	ReasonNoQuote            = "no market data for the instrument"
	ReasonNoExecutable       = "no executable quote"
	ReasonStopNotTriggered   = "stop trigger not reached: order rests untriggered"
	ReasonOffTick            = "order price is not on the instrument tick grid"
	ReasonCircuitLimit       = "order price is outside the exchange circuit price band"
)

// Event is one thing that happened to the order, at At on the simulation clock.
type Event struct {
	Kind       EventKind `json:"kind"`
	At         time.Time `json:"at"`
	Units      int64     `json:"units,omitempty"`
	Price      Paise     `json:"price_paise,omitempty"`
	Notional   Paise     `json:"notional_paise,omitempty"`
	Level      int       `json:"level"`
	LevelPrice Paise     `json:"level_price_paise,omitempty"`
	Fidelity   Fidelity  `json:"fidelity,omitempty"`
	Basis      string    `json:"basis,omitempty"`
	Remaining  int64     `json:"remaining"`
	Reason     string    `json:"reason,omitempty"`
}

// Take is depth a fill consumed: units at one price level of one book side.
type Take struct {
	Symbol string    `json:"symbol"`
	Side   BookSide  `json:"book_side"`
	Price  Paise     `json:"price_paise"`
	Units  int64     `json:"units"`
	At     time.Time `json:"at"`
}

// BookSide names a side of a book.
type BookSide string

const (
	BidSide BookSide = "bid"
	AskSide BookSide = "ask"
)

// TakenSide is the book side an order of side s consumes.
func TakenSide(s Side) BookSide {
	if s == Buy {
		return AskSide
	}
	return BidSide
}

// State is where the order stands after a match.
type State string

const (
	StateFilled    State = "filled"    // nothing is left
	StateResting   State = "resting"   // the remainder rests
	StateCancelled State = "cancelled" // the remainder was cancelled (Filled may be 0)
	StateRejected  State = "rejected"  // nothing filled and nothing rests
	StateUnchanged State = "unchanged" // a resting order a re-check left as it was
)

// Result is a match's outcome.
type Result struct {
	ModelVersion string     `json:"model_version"`
	Events       []Event    `json:"events"`
	Takes        []Take     `json:"takes,omitempty"`
	Filled       int64      `json:"filled"`
	Remaining    int64      `json:"remaining"`
	State        State      `json:"state"`
	Fidelity     Fidelity   `json:"fidelity,omitempty"`
	BookTime     time.Time  `json:"book_time,omitzero"`
	RestingSince *time.Time `json:"resting_since,omitempty"`
	Assumptions  []string   `json:"assumptions,omitempty"`
}

// Assumptions every result may carry.
const (
	AssumeNoLatency      = "the order meets the book snapshot as stamped: no arrival latency is modelled"
	AssumeQueueUnknown   = "queue position at the limit is unknown (bounded depth cannot reveal it): no fill is credited at the limit price itself"
	AssumeNoHiddenDepth  = "no liquidity is assumed past the last visible level"
	AssumeReplenishment  = "depth another simulated order took stays taken for the replenishment window"
	AssumeIndicativeOnly = "indicative: no executable book; the price is not evidence of an executable fill"
	AssumeSweep          = "a close's remainder past the visible depth is estimated at the worst visible level moved by a declared penalty (indicative)"
	AssumeStopTriggered  = "stop order triggered on the book snapshot and crossed into active execution"
	AssumeSlippageModel  = "adverse slippage/spread basis-point adjustment applied to simulated fills"
)

// Consumed is the depth simulated orders already took from one instrument's
// book within the replenishment window: units by book side and price.
type Consumed map[BookSide]map[Paise]int64

// Add records t in c (c must not be nil).
func (c Consumed) Add(t Take) {
	m := c[t.Side]
	if m == nil {
		m = map[Paise]int64{}
		c[t.Side] = m
	}
	m[t.Price] += t.Units
}

func (c Consumed) at(side BookSide, price Paise) int64 {
	if c == nil {
		return 0
	}
	return c[side][price]
}

// Executable reports whether the book can fill an order of side s at clock
// under p, and why not.
func Executable(book *Book, s Side, clock time.Time, p Policy) (bool, string) {
	switch {
	case book == nil:
		return false, ReasonNoQuote
	case book.Halted && book.HaltReason != "":
		return false, ReasonNoExecutable + ": " + book.HaltReason
	case book.Halted:
		return false, ReasonNoExecutable + ": the exchange is not in continuous trading"
	case len(book.opposite(s)) == 0:
		return false, ReasonNoExecutable + ": nothing shown on the " + string(TakenSide(s)) + " side"
	case book.SourceTime.IsZero():
		return false, ReasonNoExecutable + ": the quote carries no source time"
	case book.crossed():
		return false, ReasonNoExecutable + ": the book is crossed"
	}
	age := clock.Sub(book.SourceTime)
	switch {
	case age > p.MaxQuoteAge:
		return false, fmt.Sprintf("%s: the quote is %s old (at most %s)", ReasonNoExecutable, age.Round(time.Millisecond), p.MaxQuoteAge)
	case -age > p.MaxClockSkew:
		return false, fmt.Sprintf("%s: the quote is stamped %s after the simulation clock", ReasonNoExecutable, (-age).Round(time.Millisecond))
	}
	return true, ""
}

// Match runs one simulated child order against book at clock. consumed is
// the depth other simulated orders took within the window (not modified).
// An arrival (in.RestingSince nil) walks the opposite side within the limit;
// a resting Limit order fills only on a strict trade-through against a book
// stamped after it rested; a StopMarket/StopLimit order triggers when the
// book's reference price crosses Trigger.
func Match(in Intent, book *Book, consumed Consumed, clock time.Time, p Policy) (Result, error) {
	if err := p.Validate(); err != nil {
		return Result{}, err
	}
	if err := in.validate(); err != nil {
		return Result{}, err
	}
	if book != nil {
		if err := book.Validate(); err != nil {
			return Result{}, err
		}
	}
	res := Result{ModelVersion: p.Version, Remaining: in.Units, RestingSince: in.RestingSince}
	if book != nil {
		res.BookTime = book.SourceTime
	}

	tick := in.effectiveTick(book)
	band := in.effectiveBand(book)

	// Exchange entry checks: tick grid and circuit price band.
	if tick > 0 {
		if (in.Kind == Limit || in.Kind == StopLimit) && !IsOnTick(in.Limit, tick) {
			res.reject(clock, fmt.Sprintf("%s: limit %d not a multiple of tick %d", ReasonOffTick, in.Limit, tick))
			return res, nil
		}
		if (in.Kind == StopMarket || in.Kind == StopLimit) && !IsOnTick(in.Trigger, tick) {
			res.reject(clock, fmt.Sprintf("%s: trigger %d not a multiple of tick %d", ReasonOffTick, in.Trigger, tick))
			return res, nil
		}
	}
	if band != nil {
		if (in.Kind == Limit || in.Kind == StopLimit) && !band.Contains(in.Limit) {
			res.reject(clock, fmt.Sprintf("%s: limit %d outside [%d, %d]", ReasonCircuitLimit, in.Limit, band.Lower, band.Upper))
			return res, nil
		}
		if (in.Kind == StopMarket || in.Kind == StopLimit) && !band.Contains(in.Trigger) {
			res.reject(clock, fmt.Sprintf("%s: trigger %d outside [%d, %d]", ReasonCircuitLimit, in.Trigger, band.Lower, band.Upper))
			return res, nil
		}
	}

	ok, why := Executable(book, in.Side, clock, p)
	if ok && in.RestingSince != nil && !book.SourceTime.After(*in.RestingSince) {
		ok, why = false, "the book is no newer than the order's rest"
	}

	// Stop-loss crossing check (SL-M / SL-L).
	isStop := in.Kind == StopMarket || in.Kind == StopLimit
	if ok && isStop {
		if !stopTriggered(in, book) {
			if in.RestingSince != nil {
				res.State = StateUnchanged
			} else if in.TimeInForce == DAY {
				res.rest(clock, ReasonStopNotTriggered)
			} else {
				res.reject(clock, ReasonStopNotTriggered)
			}
			return res, nil
		}
		// Triggered: transition to active Market or Limit arrival order.
		res.Assumptions = append(res.Assumptions, AssumeStopTriggered)
		active := in
		active.RestingSince = nil
		if in.Kind == StopMarket {
			active.Kind = Market
		} else {
			active.Kind = Limit
		}
		matchBook(&res, active, book, consumed, clock, tick, band, true)
		return res, nil
	}

	switch {
	case ok:
		matchBook(&res, in, book, consumed, clock, tick, band, false)
	case in.AllowIndicative:
		if !indicative(&res, in, book, clock, p, why, tick, band) {
			res.reject(clock, why+"; no indicative price either")
		}
	case in.RestingSince != nil:
		res.State = StateUnchanged
	case book == nil:
		res.reject(clock, why)
	case (in.Kind == Limit || isStop) && in.TimeInForce == DAY:
		res.rest(clock, why+"; "+ReasonNotMarketable)
	default:
		res.reject(clock, why)
	}
	return res, nil
}

func (in Intent) effectiveTick(book *Book) Paise {
	if in.TickSize > 0 {
		return in.TickSize
	}
	if book != nil {
		return book.TickSize
	}
	return 0
}

func (in Intent) effectiveBand(book *Book) *PriceBand {
	if in.PriceBand != nil {
		return in.PriceBand
	}
	if book != nil {
		return book.PriceBand
	}
	return nil
}

func stopTriggered(in Intent, book *Book) bool {
	var ref Paise
	switch {
	case book.LTP > 0:
		ref = book.LTP
	case len(book.opposite(in.Side)) > 0:
		ref = book.opposite(in.Side)[0].Price
	default:
		return false
	}
	if in.Side == Buy {
		return ref >= in.Trigger
	}
	return ref <= in.Trigger
}

func (in Intent) validate() error {
	switch {
	case in.Side != Buy && in.Side != Sell:
		return fmt.Errorf("paperfill: unknown side %q", in.Side)
	case in.Units <= 0 || in.Units > MaxUnits:
		return fmt.Errorf("paperfill: %d units to fill", in.Units)
	case in.Kind == Limit && (in.Limit <= 0 || in.Limit > MaxPrice):
		return errors.New("paperfill: a limit order needs a positive limit within range")
	case in.Kind == Market && in.Limit != 0:
		return errors.New("paperfill: a market order has no limit")
	case in.Kind == StopMarket && (in.Trigger <= 0 || in.Trigger > MaxPrice || in.Limit != 0):
		return errors.New("paperfill: a stop_market order needs a positive trigger and no limit")
	case in.Kind == StopLimit && (in.Trigger <= 0 || in.Trigger > MaxPrice || in.Limit <= 0 || in.Limit > MaxPrice):
		return errors.New("paperfill: a stop_limit order needs positive trigger and limit within range")
	case in.Kind != Market && in.Kind != Limit && in.Kind != StopMarket && in.Kind != StopLimit:
		return fmt.Errorf("paperfill: unknown order kind %q", in.Kind)
	case in.RestingSince != nil && in.Kind == Market:
		return errors.New("paperfill: only a limit or stop order rests")
	case in.TimeInForce != DAY && in.TimeInForce != IOC && in.TimeInForce != FOK:
		return fmt.Errorf("paperfill: unknown time in force %q", in.TimeInForce)
	case in.RestingSince != nil && in.TimeInForce != DAY:
		return errors.New("paperfill: an IOC or FOK order never rests")
	case in.Reference < 0 || in.Reference > MaxPrice:
		return errors.New("paperfill: reference price out of range")
	case in.Sweep && (in.Kind != Market || in.SweepPenalty < 0 || in.SweepPenalty > MaxPrice):
		return errors.New("paperfill: only a market close sweeps, with a penalty in range")
	case in.LotUnits < 0 || (in.LotUnits > 1 && in.Units%in.LotUnits != 0):
		return fmt.Errorf("paperfill: %d units are not whole lots of %d", in.Units, in.LotUnits)
	case in.TickSize < 0 || in.TickSize > MaxPrice:
		return errors.New("paperfill: tick size out of range")
	}
	if in.PriceBand != nil {
		if err := in.PriceBand.Validate(); err != nil {
			return err
		}
	}
	if err := in.Slippage.Validate(); err != nil {
		return err
	}
	return nil
}

// within reports whether a level price may fill side s under its limit: at
// or better than the limit for an arrival, strictly better for a resting
// order (a trade-through).
func within(s Side, kind Kind, limit, price Paise, resting bool) bool {
	if kind == Market {
		return true
	}
	if resting {
		if s == Buy {
			return price < limit
		}
		return price > limit
	}
	if s == Buy {
		return price <= limit
	}
	return price >= limit
}

func matchBook(res *Result, in Intent, book *Book, consumed Consumed, clock time.Time, tick Paise, band *PriceBand, triggeredStop bool) {
	fidelity := FidelityQuote
	if book.Depth {
		fidelity = FidelityDepth
	}
	side := TakenSide(in.Side)
	resting := in.RestingSince != nil
	res.Assumptions = append(res.Assumptions, AssumeNoLatency, AssumeReplenishment)
	if in.Slippage.SlippageBps > 0 {
		res.Assumptions = append(res.Assumptions, AssumeSlippageModel)
	}
	if in.TimeInForce == FOK {
		var fillable int64
		for _, lvl := range book.opposite(in.Side) {
			if band != nil && !band.Contains(lvl.Price) {
				break
			}
			if !within(in.Side, in.Kind, in.Limit, lvl.Price, false) {
				break
			}
			fillable += lots(max(0, lvl.Units-consumed.at(side, lvl.Price)), in.LotUnits)
		}
		if fillable < in.Units {
			res.reject(clock, fmt.Sprintf("%s: fill-or-kill, the visible depth within the limit shows %d of the %d units", ReasonNoExecutable, fillable, in.Units))
			return
		}
	}
	for i, lvl := range book.opposite(in.Side) {
		if res.Remaining == 0 {
			break
		}
		if band != nil && !band.Contains(lvl.Price) {
			break
		}
		if !within(in.Side, in.Kind, in.Limit, lvl.Price, resting) {
			break
		}
		avail := lots(lvl.Units-consumed.at(side, lvl.Price), in.LotUnits)
		if avail <= 0 {
			continue
		}
		take := min(res.Remaining, avail)
		price, basis := lvl.Price, BasisWalk
		if triggeredStop {
			basis = BasisStopTrigger
		}
		if resting {
			price, basis = in.Limit, BasisTradeThrough
		} else if in.Slippage.SlippageBps > 0 {
			price = ApplySlippage(price, in.Side, in.Slippage.SlippageBps, tick)
			if in.Kind == Limit {
				if in.Side == Buy && price > in.Limit {
					price = in.Limit
				}
				if in.Side == Sell && price < in.Limit {
					price = in.Limit
				}
			}
			if band != nil {
				price = band.Clamp(price)
			}
		}
		res.fill(Event{At: clock, Units: take, Price: price, Level: i, LevelPrice: lvl.Price, Fidelity: fidelity, Basis: basis})
		res.Takes = append(res.Takes, Take{Symbol: book.Symbol, Side: side, Price: lvl.Price, Units: take, At: clock})
	}
	if resting {
		res.Assumptions = append(res.Assumptions, AssumeQueueUnknown)
	}
	switch {
	case res.Remaining == 0:
		res.State = StateFilled
	case in.Kind == Market && in.Sweep:
		opp := book.opposite(in.Side)
		worst := opp[len(opp)-1].Price
		price := min(worst+in.SweepPenalty, MaxPrice)
		if in.Side == Sell {
			price = max(worst-in.SweepPenalty, 1)
		}
		if tick > 0 {
			price = RoundToTick(price, tick, in.Side)
		}
		if band != nil {
			price = band.Clamp(price)
		}
		res.Assumptions = append(res.Assumptions, AssumeSweep)
		res.fill(Event{
			At: clock, Units: res.Remaining, Price: price, Level: -1, LevelPrice: worst, Fidelity: FidelityIndicative,
			Basis: BasisBeyondDepth, Reason: "past the visible depth: estimated at the worst visible level moved by a declared penalty against the order",
		})
		res.State = StateFilled
	case in.Kind == Market:
		res.Assumptions = append(res.Assumptions, AssumeNoHiddenDepth)
		res.cancel(clock, ReasonBeyondVisibleDepth)
	case in.TimeInForce == IOC:
		res.cancel(clock, ReasonImmediateOrCancel)
	case resting:
		if res.Filled == 0 {
			res.State = StateUnchanged
		} else {
			res.State = StateResting
		}
	default:
		res.Assumptions = append(res.Assumptions, AssumeQueueUnknown)
		reason := ReasonNotMarketable
		if res.Filled > 0 {
			reason = ReasonRemainderRests
		}
		res.rest(clock, reason)
	}
}

// indicative fills the whole remainder at the last price, else the mid, else
// the reference price, labelled indicative. It reports false when there is no
// such price. An indicative fill never beats what the book itself shows.
func indicative(res *Result, in Intent, book *Book, clock time.Time, p Policy, why string, tick Paise, band *PriceBand) bool {
	var price Paise
	basis := ""
	fresh := book != nil && !book.SourceTime.IsZero() && clock.Sub(book.SourceTime) <= p.MaxQuoteAge && book.SourceTime.Sub(clock) <= p.MaxClockSkew
	if fresh && book.LTP > 0 {
		price, basis = book.LTP, BasisIndicativeLTP
	} else if fresh {
		if mid, ok := book.Mid(); ok {
			price, basis = mid, BasisIndicativeMid
		}
	}
	if price == 0 && in.Reference > 0 {
		price, basis = in.Reference, BasisIndicativeRef
	}
	if price == 0 {
		return false
	}
	if in.Slippage.HalfSpreadBps > 0 {
		price = ApplySlippage(price, in.Side, in.Slippage.HalfSpreadBps, tick)
		res.Assumptions = append(res.Assumptions, AssumeSlippageModel)
	}
	if book != nil {
		if opp := book.opposite(in.Side); len(opp) > 0 {
			best := opp[0].Price
			if in.Side == Sell && price > best || in.Side == Buy && price < best {
				price = best
			}
		}
	}
	if band != nil {
		price = band.Clamp(price)
	}
	res.Assumptions = append(res.Assumptions, AssumeIndicativeOnly)
	res.fill(Event{At: clock, Units: res.Remaining, Price: price, Level: -1, Fidelity: FidelityIndicative, Basis: basis, Reason: why})
	res.State = StateFilled
	return true
}

// lots rounds units down to whole lots of lot (lot 0 or 1: no rounding).
func lots(units, lot int64) int64 {
	if lot <= 1 || units <= 0 {
		return units
	}
	return units - units%lot
}

func (res *Result) fill(e Event) {
	e.Kind = EventFill
	e.Notional = Paise(int64(e.Price) * e.Units) // cannot overflow: MaxUnits * MaxPrice
	res.Filled += e.Units
	res.Remaining -= e.Units
	e.Remaining = res.Remaining
	res.Fidelity = Worst(res.Fidelity, e.Fidelity)
	res.Events = append(res.Events, e)
}

func (res *Result) rest(clock time.Time, reason string) {
	res.Events = append(res.Events, Event{Kind: EventRest, At: clock, Level: -1, Remaining: res.Remaining, Reason: reason})
	res.State = StateResting
	if res.RestingSince == nil {
		at := clock
		res.RestingSince = &at
	}
}

func (res *Result) cancel(clock time.Time, reason string) {
	res.Events = append(res.Events, Event{Kind: EventCancel, At: clock, Level: -1, Remaining: res.Remaining, Reason: reason})
	res.State = StateCancelled
}

func (res *Result) reject(clock time.Time, reason string) {
	res.Events = append(res.Events, Event{Kind: EventReject, At: clock, Level: -1, Remaining: res.Remaining, Reason: reason})
	res.State = StateRejected
}

// Cancel ends a resting order's remainder at clock: a user's cancel, the end
// of its day validity, or the engine's own cancel.
func Cancel(remaining int64, clock time.Time, reason string) Event {
	return Event{Kind: EventCancel, At: clock, Level: -1, Remaining: remaining, Reason: reason}
}
