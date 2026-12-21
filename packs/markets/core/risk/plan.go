// From dedun/core/risk/plan.go, 5 Dec 2026; changes: module path renamed.

package risk

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/order"
)

// ActionKind is what the order manager must do.
type ActionKind string

// Action kinds.
const (
	// ActionCancel cancels a resting order by its client ID.
	ActionCancel ActionKind = "cancel"
	// ActionPlace sends Request. The request is not yet approved: the order
	// manager passes it through Gate.Check like any other order, and sends
	// only the Approved that returns. Plan builds requests that pass the gate in
	// the mode that asked for them.
	ActionPlace ActionKind = "place"
)

// Action is one step a mode requires. The order manager runs every cancel and
// waits for the venue's acknowledgements before it sends any placement, so a
// resting order can never compete with the flattening request for the same
// position. Plan lists cancels first and placements after, in a fixed order.
type Action struct {
	Kind       ActionKind     `json:"kind"`
	Instrument instrument.ID  `json:"instrument"`
	ClientID   order.ClientID `json:"client_id,omitempty"`
	// Request is the order to place, for ActionPlace.
	Request *order.Request `json:"request,omitempty"`
	// Reason names the mode that required the action.
	Reason string `json:"reason"`
}

// Holding is one position to plan for, with the prices the planner needs. When
// strategies net in one venue account the position to close is the account's,
// not each strategy's: pass one Holding per instrument with the account's net
// size, because the gate refuses an order that grows the account's position,
// as an offsetting per-strategy order would.
// Plan is given these where the bare signature in the design has only
// positions, because the flattening orders need the instrument's tick rule and
// lot step (Spec), the mark that anchors the collar, and the touch.
type Holding struct {
	Strategy string
	Spec     instrument.Spec
	// Size is signed, positive long, in the instrument's quantity unit.
	Size decimal.Decimal
	// Mark and Bid and Ask are prices; Index is needed for options. A missing
	// (zero) touch falls back to the collar's edge, and with no mark either the
	// request is a market order.
	Mark, Bid, Ask, Index decimal.Decimal
	// QuoteRate is the value of one unit of the quote asset in the reporting
	// asset, to size orders against the notional cap.
	QuoteRate decimal.Decimal
}

// Resting is an order resting at a venue.
type Resting struct {
	ClientID   order.ClientID
	Venue      string
	Strategy   string
	Instrument instrument.ID
	ReduceOnly bool
}

// PlanParams are the limits the flattening orders must respect.
type PlanParams struct {
	// Seed makes the client IDs: the same seed, mode and holdings always give
	// the same orders, and a new planning round uses a new seed so a retry is a
	// new order rather than a duplicate. It is not a secret.
	Seed string
	// CollarBPS is the gate's price collar (order.price_collar_bps).
	CollarBPS decimal.Decimal
	// MaxOrderNotional is the gate's order notional cap in the reporting asset;
	// nil means none, so a position is flattened in as few orders as the venue's
	// maximum quantity allows.
	MaxOrderNotional *decimal.Decimal
	// Sweep prices each flattening order at the collar's edge instead of the
	// touch: an immediate-or-cancel limit there takes every level of the book
	// down to it (up to it, for a buy), at each level's own price, so the exit
	// is not left at the best level while the book runs. With no mark it is a
	// market order. It is for the emergency lane (Gate.CheckEmergency), whose
	// wider collar bounds the sweep.
	Sweep bool
}

// PlanParams returns the parameters that keep Plan's orders inside this gate's
// order-layer limits: its price collar and its notional cap. Planning with
// anything looser risks flattening orders the gate itself refuses. With the
// emergency lane configured (order.emergency) the plan sweeps inside the
// lane's wider collar, and its orders must go through CheckEmergency.
func (g Gate) PlanParams(seed string) PlanParams {
	p := PlanParams{Seed: seed, CollarBPS: g.limits.Order.PriceCollarBPS, MaxOrderNotional: cloneDec(g.limits.Order.MaxNotional)}
	if e := g.limits.Order.Emergency; e != nil {
		p.CollarBPS, p.Sweep = e.CollarBPS, true
	}
	return p
}

// Plan returns the deterministic actions a mode requires right now for the
// holdings and resting orders of ONE scope: the caller passes the orders and
// positions of the venue and strategy whose effective mode this is (see
// Switch.PlanAll, which does the grouping).
//
//	Armed      nothing.
//	NoNewRisk  nothing: new orders are refused at the gate, resting orders stay.
//	CancelAll  cancel every resting order that adds risk; reduce-only orders stay.
//	Halted     cancel every resting order; place nothing.
//	Flatten    cancel every resting order, then close every position with
//	           reduce-only IOC limit orders at the touch (at the collar's
//	           edge with Sweep).
//
// A flattening order sells at the bid, or buys at the ask, but never beyond the
// price collar around the mark: the price is clamped into
// [mark·(1−c), mark·(1+c)] and rounded to the tick toward the inside, so the
// order passes the gate's collar. With Sweep it sells at the collar's low
// edge, or buys at its high edge, which is a marketable limit that sweeps
// the book down (or up) to that bound. A position larger than the venue's maximum
// order quantity, or than the notional cap allows, is split into several
// orders. A residual smaller than the instrument's minimum order value cannot
// be sent at all (the venue refuses it, and so does the request check); the
// gate will say so when it is tried.
func Plan(mode Mode, holdings []Holding, resting []Resting, p PlanParams) []Action {
	var out []Action
	switch mode {
	case CancelAll:
		out = cancels(resting, func(r Resting) bool { return !r.ReduceOnly }, string(mode))
	case Halted:
		out = cancels(resting, func(Resting) bool { return true }, string(mode))
	case Flatten:
		out = cancels(resting, func(Resting) bool { return true }, string(mode))
		out = append(out, flattens(holdings, p, string(mode))...)
	}
	return out
}

func cancels(resting []Resting, want func(Resting) bool, reason string) []Action {
	var out []Action
	for _, r := range resting {
		if want(r) {
			out = append(out, Action{Kind: ActionCancel, Instrument: r.Instrument, ClientID: r.ClientID, Reason: reason})
		}
	}
	slices.SortFunc(out, func(a, b Action) int { return strings.Compare(string(a.ClientID), string(b.ClientID)) })
	return out
}

func flattens(holdings []Holding, p PlanParams, reason string) []Action {
	sorted := slices.Clone(holdings)
	slices.SortFunc(sorted, func(a, b Holding) int {
		if c := strings.Compare(a.Strategy, b.Strategy); c != 0 {
			return c
		}
		return strings.Compare(string(a.Spec.ID), string(b.Spec.ID))
	})
	var out []Action
	for _, h := range sorted {
		for _, req := range flattenRequests(h, p) {
			req := req
			out = append(out, Action{Kind: ActionPlace, Instrument: h.Spec.ID, Request: &req, Reason: reason})
		}
	}
	return out
}

// flattenRequests builds the reduce-only orders that close one holding.
func flattenRequests(h Holding, p PlanParams) []order.Request {
	if h.Size.IsZero() {
		return nil
	}
	side := order.Sell
	if h.Size.IsNegative() {
		side = order.Buy
	}
	typ, price := flattenPrice(h, side, p.CollarBPS, p.Sweep)
	maxQty := chunkQuantity(h, typ, price, p)

	var out []order.Request
	remaining := h.Size.Abs()
	for n := 0; remaining.IsPositive(); n++ {
		qty := decimal.Min(remaining, maxQty)
		out = append(out, order.Request{
			ClientID:    flattenID(p.Seed, h, n),
			Instrument:  h.Spec.ID,
			Side:        side,
			Type:        typ,
			Size:        qty,
			Price:       price,
			TimeInForce: order.ImmediateOrCancel,
			ReduceOnly:  true,
		})
		remaining = remaining.Sub(qty)
	}
	return out
}

// flattenPrice picks the order type and limit price. It is a limit order at
// the touch clamped into the collar around the mark, and a market order only
// when neither a touch nor a mark is known. With sweep it is a limit order at
// the collar's far edge, and a market order whenever the mark is unknown: a
// touch without a mark gives no bound to sweep to.
func flattenPrice(h Holding, side order.Side, collar decimal.Decimal, sweep bool) (order.Type, decimal.Decimal) {
	touch := h.Bid
	if side == order.Buy {
		touch = h.Ask
	}
	if !h.Mark.IsPositive() {
		if touch.IsPositive() && !sweep {
			return order.Limit, touch
		}
		return order.Market, decimal.Zero
	}
	if sweep {
		touch = decimal.Zero // priced at the edge below
	}
	// Exact: mark × (10000 ∓ bps) ÷ 10000.
	tenK := decimal.FromInt(10000)
	scale := decimal.New(1, 4)
	lo := h.Mark.Mul(tenK.Sub(collar)).Mul(scale)
	hi := h.Mark.Mul(tenK.Add(collar)).Mul(scale)

	target := touch
	if !target.IsPositive() {
		target = lo
		if side == order.Buy {
			target = hi
		}
	}
	target = decimal.Max(lo, decimal.Min(hi, target))

	ticks := h.Spec.PriceTicks
	inward, outward := decimal.ToPositiveInf, decimal.ToNegativeInf // a sell rounds up, to stay above the low edge
	if side == order.Buy {
		inward, outward = decimal.ToNegativeInf, decimal.ToPositiveInf
	}
	price, err := ticks.Round(target, inward)
	if err != nil || (price.GreaterThan(hi) || price.LessThan(lo)) {
		if alt, aerr := ticks.Round(target, outward); aerr == nil {
			price = alt
		}
	}
	if !price.IsPositive() {
		price = ticks.Size
	}
	return order.Limit, price
}

// chunkQuantity is the largest order size that respects the venue's maximum
// quantity and the notional cap, on the lot step, and at least the minimum.
func chunkQuantity(h Holding, typ order.Type, price decimal.Decimal, p PlanParams) decimal.Decimal {
	spec := h.Spec
	limit := h.Size.Abs()
	if spec.MaxQuantity != nil {
		limit = decimal.Min(limit, *spec.MaxQuantity)
	}
	if p.MaxOrderNotional != nil {
		ref := price
		if typ == order.Market {
			ref = h.Mark
		}
		if spec.Kind == instrument.Option {
			ref = h.Index
		}
		unit := quoteValue(spec, decimal.FromInt(1), ref).Mul(h.QuoteRate)
		if q, err := p.MaxOrderNotional.Quo(unit, 18, decimal.ToZero); err == nil {
			limit = decimal.Min(limit, q)
		}
	}
	if floored, err := limit.RoundToStep(spec.QuantityStep, decimal.ToZero); err == nil {
		limit = floored
	}
	if limit.LessThan(spec.MinQuantity) {
		limit = spec.MinQuantity
	}
	return limit
}

// flattenID is a deterministic client ID: "kf" and 24 hex digits of a hash,
// 26 characters, within the 36 the venues accept. Instrument IDs contain ':',
// which client IDs may not, hence the hash.
func flattenID(seed string, h Holding, n int) order.ClientID {
	sum := sha256.Sum256([]byte(strings.Join([]string{seed, h.Strategy, string(h.Spec.ID), strconv.Itoa(n)}, "|")))
	return order.ClientID("kf" + hex.EncodeToString(sum[:12]))
}

// PlanAll plans for every venue and strategy at once: it groups the holdings
// and resting orders by venue and strategy, looks up each group's effective
// mode, and plans each group with it. All cancels come first, then all
// placements, each in a fixed order.
func (s *Switch) PlanAll(holdings []Holding, resting []Resting, p PlanParams) []Action {
	type key struct{ venue, strategy string }
	type group struct {
		holdings []Holding
		resting  []Resting
	}
	groups := map[key]*group{}
	get := func(k key) *group {
		g, ok := groups[k]
		if !ok {
			g = &group{}
			groups[k] = g
		}
		return g
	}
	for _, h := range holdings {
		g := get(key{h.Spec.Venue, h.Strategy})
		g.holdings = append(g.holdings, h)
	}
	for _, r := range resting {
		g := get(key{r.Venue, r.Strategy})
		g.resting = append(g.resting, r)
	}
	keys := make([]key, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b key) int {
		if c := strings.Compare(a.venue, b.venue); c != 0 {
			return c
		}
		return strings.Compare(a.strategy, b.strategy)
	})

	var cancelled, placed []Action
	for _, k := range keys {
		g := groups[k]
		for _, a := range s.planGroup(k.venue, k.strategy, g.holdings, g.resting, p) {
			if a.Kind == ActionCancel {
				cancelled = append(cancelled, a)
			} else {
				placed = append(placed, a)
			}
		}
	}
	return append(cancelled, placed...)
}

// planGroup plans one venue and strategy. An instrument whose own scope holds
// a stricter mode (a human's Flatten of one instrument, say) is planned in
// that mode; with no instrument holds the group is planned in one call, as
// it always was. Each mode's actions are planned apart, then the group's
// cancels are put in client ID order and its placements in strategy and
// instrument order, as Plan orders them.
func (s *Switch) planGroup(venue, strategy string, holdings []Holding, resting []Resting, p PlanParams) []Action {
	base := s.Effective(venue, strategy)
	modeOf := func(id instrument.ID) Mode { return Stricter(base, s.ModeOf(InstrumentScope(string(id)))) }
	byMode := map[Mode]*struct {
		holdings []Holding
		resting  []Resting
	}{}
	get := func(m Mode) *struct {
		holdings []Holding
		resting  []Resting
	} {
		if byMode[m] == nil {
			byMode[m] = &struct {
				holdings []Holding
				resting  []Resting
			}{}
		}
		return byMode[m]
	}
	for _, h := range holdings {
		g := get(modeOf(h.Spec.ID))
		g.holdings = append(g.holdings, h)
	}
	for _, r := range resting {
		g := get(modeOf(r.Instrument))
		g.resting = append(g.resting, r)
	}
	if len(byMode) <= 1 {
		for m, g := range byMode {
			return Plan(m, g.holdings, g.resting, p)
		}
		return nil
	}
	var cancelled, placed []Action
	for _, m := range Modes() {
		g, ok := byMode[m]
		if !ok {
			continue
		}
		for _, a := range Plan(m, g.holdings, g.resting, p) {
			if a.Kind == ActionCancel {
				cancelled = append(cancelled, a)
			} else {
				placed = append(placed, a)
			}
		}
	}
	slices.SortStableFunc(cancelled, func(a, b Action) int { return strings.Compare(string(a.ClientID), string(b.ClientID)) })
	slices.SortStableFunc(placed, func(a, b Action) int { return strings.Compare(string(a.Instrument), string(b.Instrument)) })
	return append(cancelled, placed...)
}
