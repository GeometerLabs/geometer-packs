// From dedun/core/portfolio/fill.go, 5 Dec 2026; changes: module path renamed; removed account.Funding mapping.

package portfolio

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/ledger"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Context is what the book needs besides the venue message itself.
type Context struct {
	// Spec is the instrument's terms in force when a fill happened. It is
	// required for fills and ignored for cash flows.
	Spec instrument.Spec
	// Venue names the venue a cash flow came from. It may be empty when the
	// flow names an instrument, whose ID starts with its venue. Fills take
	// their venue from Spec.
	Venue string
	// DecisionID joins a fill to the decision that produced its order. It is
	// empty for venue-initiated events.
	DecisionID string
	// Arrival is the instrument's price when that decision was made, the
	// benchmark of implementation shortfall (Perold, 1988). When it is set
	// and positive, a trade fill also posts its shortfall, see ApplyFillAt;
	// zero posts none.
	Arrival decimal.Decimal
}

// Apply books one message from a venue's execution stream and reports whether
// it changed the book. An order update changes nothing: orders move money
// only when they fill. A fill or cash flow that was already applied is a
// no-op (false, nil). Exactly one of the event's messages must be set.
func (b *Book) Apply(ev order.Event, c Context) (bool, error) {
	set := 0
	if ev.Update != nil {
		set++
	}
	if ev.Fill != nil {
		set++
	}
	if ev.CashFlow != nil {
		set++
	}
	if set != 1 {
		return false, fmt.Errorf("%w: %d of update, fill and cash flow are set", ErrInvalidEvent, set)
	}
	switch {
	case ev.Fill != nil:
		return b.ApplyFillAt(c.Spec, *ev.Fill, c.DecisionID, c.Arrival)
	case ev.CashFlow != nil:
		venue := c.Venue
		if venue == "" {
			venue = venueOf(ev.CashFlow.Instrument)
		}
		return b.ApplyCashFlow(venue, *ev.CashFlow)
	}
	return false, nil
}

// venueOf returns the venue an instrument ID starts with, or "".
func venueOf(id instrument.ID) string {
	venue, _, _ := strings.Cut(string(id), ":")
	return venue
}

// ApplyFill books one fill of the instrument described by spec, the terms in
// force when the fill happened, and reports whether it changed the book.
// decisionID, if known, is recorded on the ledger entry.
//
// The fill is one ledger entry keyed "fill:<instrument>:<trade ID>" (venues
// number trades per symbol). The same fill again is a no-op; the same key with
// a different fill is an error wrapping ledger.ErrConflict. Either way, and on
// any error, nothing changes.
//
// Fee is read as the venue reported it: positive charged, negative a rebate,
// in the asset the venue charged. Money is rounded once, to the venue's
// ledger precision for each asset, when posted.
//
// How a fill moves position and money, by instrument:
//
//   - Spot: cash moves between base (size times the multiplier) and quote
//     (Spec.Notional) with the side. The position follows the wallet, so a
//     fee charged in the base asset reduces it. Realised P&L on a reduction
//     is Spec.PnL in the quote asset and is posted to pnl/realized against
//     inventory/<instrument>, which carries the cost basis; inventory takes
//     the other side of whatever else the entry posts, so every entry
//     balances exactly after rounding.
//   - Perpetuals and futures: opening or increasing moves no cash. The closed
//     part of a reduction, flip or close realises Spec.PnL in the settle
//     asset: cash is credited and the result account debited.
//   - Options: the premium (Spec.Premium) moves at trade time, paid by the
//     buyer and received by the seller, in the premium asset, against
//     inventory/<instrument>, which carries the premium cost basis. The closed
//     part of a reduction realises Spec.PnL.
//
// Fill kinds beyond a trade must reduce the position and may not open or
// flip it. P&L goes to pnl/realized for a trade or an auto-deleveraging,
// liquidation/ for a liquidation and settlement/ for a settlement or
// exercise. A liquidation or auto-deleveraging fill is booked like a trade at
// the fill price, as a forced entry (ledger.EntryLiquidation). A
// SettlementFill closes a future (or option) and an ExerciseFill closes an
// option. For options, Fill.Price of a settlement or exercise fill is the
// underlying's settlement price S, not a premium: cash is Spec.Payoff of the
// closed quantity at S (received by a long, paid by a short), and realised
// P&L is that payoff less the premium cost Spec.Premium(closed quantity,
// average entry). An option that expires worthless therefore loses its cost
// basis and moves no cash.
// For futures the price is the delivery price and P&L is Spec.PnL as usual.
// Contracts that settle by physical delivery are refused (ErrInvalidFill):
// the book only books cash settlement.
//
// Rounding and inventory: cash legs (Spec.Notional, Spec.Premium, Spec.Payoff)
// and P&L (Spec.PnL) are each rounded once; the inventory leg is the exact
// plug, so entries balance by construction. Inventory therefore carries the
// cost basis to within the rounding of each realisation (half a unit of the
// asset's last place per reduction) and, for spot, the base-asset units paid
// as fees at their entry cost; it is a contra account, not a source of cash
// or P&L, and nothing reads it for valuation.
func (b *Book) ApplyFill(spec instrument.Spec, f order.Fill, decisionID string) (bool, error) {
	return b.ApplyFillAt(spec, f, decisionID, decimal.Zero)
}

// ApplyFillAt is ApplyFill that also records the fill's implementation
// shortfall against arrival, the instrument's price when its decision was
// made, when arrival is positive and the fill is a trade. The shortfall is
// what the fill cost against trading the same size at the arrival price:
//
//	shortfall = -PnL(signed size, entry = fill price, exit = arrival)
//
// (instrument.Spec.PnL, so linear, inverse and option maths live in one
// place, and the same formula as core/monitor's cost analysis), in the
// settle asset, rounded once to the venue's ledger precision. It is posted
// in the fill's own entry to shortfall/<venue>/<instrument>, a debit for a
// cost, against shortfall-contra, so it changes no cash, P&L or position:
// see ledger.KindShortfall. Venue-initiated fills (liquidations,
// settlements, exercises) have no decision and post none.
func (b *Book) ApplyFillAt(spec instrument.Spec, f order.Fill, decisionID string, arrival decimal.Decimal) (bool, error) {
	if err := checkFill(spec, f); err != nil {
		return false, err
	}
	id := "fill:" + string(f.Instrument) + ":" + f.TradeID
	source := fillSource(f)
	if prior, ok := b.journal.Entry(id); ok {
		if prior.Source == source {
			return false, nil
		}
		return false, fmt.Errorf("%w: fill %s was already booked as %q", ledger.ErrConflict, id, prior.Source)
	}
	held := b.holdings[spec.ID]
	if held.Spec.ID != "" && held.Spec.Settle != spec.Settle {
		return false, fmt.Errorf("%w: %s settled in %s, now %s", ErrInvalidFill, spec.ID, held.Spec.Settle, spec.Settle)
	}
	next, entry, err := b.planFill(spec, held, f)
	if err != nil {
		return false, err
	}
	if arrival.IsPositive() && f.Kind == order.TradeFill {
		if err := b.postShortfall(&entry, spec, f, arrival); err != nil {
			return false, err
		}
	}
	entry.ID = id
	entry.Source = source
	entry.Refs = ledger.Refs{
		DecisionID: decisionID, ClientOrderID: string(f.ClientID), VenueOrderID: f.VenueOrderID,
		TradeID: f.TradeID, Instrument: f.Instrument,
	}
	if err := b.post(entry); err != nil {
		return false, fmt.Errorf("portfolio: book fill %s: %w", id, err)
	}
	b.holdings[spec.ID] = next
	return true, nil
}

// postShortfall adds a fill's implementation shortfall to its entry, as an
// equal and opposite pair of memo postings.
func (b *Book) postShortfall(entry *ledger.Entry, spec instrument.Spec, f order.Fill, arrival decimal.Decimal) error {
	r, err := b.round(spec.Venue, spec.Settle)
	if err != nil {
		return err
	}
	signed := f.Size
	if f.Side == order.Sell {
		signed = signed.Neg()
	}
	pnl, err := spec.PnL(signed, f.Price, arrival, r)
	if err != nil {
		return fmt.Errorf("%w: %s %s shortfall: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
	}
	if shortfall := pnl.Neg(); !shortfall.IsZero() {
		entry.Postings = append(entry.Postings,
			ledger.Posting{Account: ledger.ShortfallAccount(spec.Venue, spec.ID), Amount: shortfall},
			ledger.Posting{Account: ledger.ShortfallContraAccount(spec.Venue, spec.ID), Amount: pnl})
	}
	return nil
}

// checkFill validates the fill against the instrument it claims to be for.
func checkFill(spec instrument.Spec, f order.Fill) error {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidFill, fmt.Sprintf(format, args...))
	}
	switch {
	case spec.ID == "" || spec.Venue == "" || !spec.Kind.Valid():
		return invalid("no instrument terms for %q", string(f.Instrument))
	case f.Instrument != spec.ID:
		return invalid("fill for %s applied with the terms of %s", f.Instrument, spec.ID)
	case f.TradeID == "":
		return invalid("fill in %s has no trade ID to deduplicate it by", f.Instrument)
	case f.Side != order.Buy && f.Side != order.Sell:
		return invalid("fill %s has unknown side %q", f.TradeID, string(f.Side))
	case !f.Size.IsPositive():
		return invalid("fill %s has size %s", f.TradeID, f.Size)
	case !f.Price.IsPositive():
		return invalid("fill %s has price %s", f.TradeID, f.Price)
	case f.Exchange.IsZero():
		return invalid("fill %s has no exchange time", f.TradeID)
	}
	if (f.Kind == order.SettlementFill || f.Kind == order.ExerciseFill) && spec.Settlement == instrument.Physical {
		return invalid("%s fill %s for %s, which settles by physical delivery; the book only books cash settlement", kindName(f.Kind), f.TradeID, spec.ID)
	}
	switch f.Kind {
	case order.TradeFill, order.LiquidationFill, order.ADLFill:
	case order.SettlementFill:
		if !spec.Kind.Expires() {
			return invalid("settlement fill %s for %s, which does not expire", f.TradeID, spec.ID)
		}
	case order.ExerciseFill:
		if spec.Kind != instrument.Option {
			return invalid("exercise fill %s for %s, which is not an option", f.TradeID, spec.ID)
		}
	default:
		return invalid("fill %s has unknown kind %q", f.TradeID, string(f.Kind))
	}
	return nil
}

// fillSource is the canonical record of a fill message. It leaves out the
// receive time, which differs between deliveries of the same message.
func fillSource(f order.Fill) string {
	return fmt.Sprintf("fill kind=%q client=%q order=%q trade=%q instrument=%q side=%s price=%s size=%s fee=%s liquidity=%q at=%s",
		string(f.Kind), string(f.ClientID), f.VenueOrderID, f.TradeID, string(f.Instrument), f.Side,
		f.Price, f.Size, f.Fee, string(f.Liquidity), f.Exchange.UTC().Format(time.RFC3339Nano))
}

// poster collects the postings of one entry.
type poster struct{ postings []ledger.Posting }

// add posts amount to a unless it is zero.
func (p *poster) add(a ledger.Account, amount money.Amount) {
	if !amount.IsZero() {
		p.postings = append(p.postings, ledger.Posting{Account: a, Amount: amount})
	}
}

// plug posts to a whatever makes every asset sum to zero.
func (p *poster) plug(a ledger.Account) {
	sums := make(map[money.Asset]decimal.Decimal)
	for _, posting := range p.postings {
		sums[posting.Amount.Asset] = sums[posting.Amount.Asset].Add(posting.Amount.Value)
	}
	assets := make([]money.Asset, 0, len(sums))
	for asset := range sums {
		assets = append(assets, asset)
	}
	slices.Sort(assets)
	for _, asset := range assets {
		p.add(a, money.New(asset, sums[asset].Neg()))
	}
}

func signedAmount(sign int, a money.Amount) money.Amount {
	if sign < 0 {
		return a.Neg()
	}
	return a
}

// planFill works out the holding after the fill and its ledger entry (minus
// ID, source and refs) without changing the book.
func (b *Book) planFill(spec instrument.Spec, held Holding, f order.Fill) (Holding, ledger.Entry, error) {
	venue := spec.Venue
	sign := f.Side.Sign()
	st, err := advance(spec, held.Size, held.AvgEntry, sign, f.Size, f.Price)
	if err != nil {
		return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
	}
	if f.Kind != order.TradeFill && !st.Opened.IsZero() {
		return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s fill %s of %s would open %s past a position of %s; it may only reduce",
			ErrInvalidFill, kindName(f.Kind), f.TradeID, f.Size, st.Opened, held.Size)
	}
	rSettle, err := b.round(venue, spec.Settle)
	if err != nil {
		return Holding{}, ledger.Entry{}, err
	}

	var p poster
	result := resultAccount(f.Kind, venue, spec.ID)
	inventory := ledger.InventoryAccount(venue, spec.ID)
	settleCash := ledger.CashAccount(venue, spec.Settle)
	// realise books the P&L of the closed part of the old position at the fill
	// price into the result account and returns it.
	realise := func() (money.Amount, error) {
		if st.Closed.IsZero() {
			return money.Zero(spec.Settle), nil
		}
		pnl, err := spec.PnL(st.Closed, held.AvgEntry, f.Price, rSettle)
		if err != nil {
			return money.Amount{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
		}
		p.add(result, pnl.Neg())
		return pnl, nil
	}

	switch {
	case spec.Kind == instrument.Spot:
		multiplier, multiplierAsset := spec.Multiplier()
		if multiplierAsset != spec.Base {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: spot %s counts quantity in %s, not its base asset %s", ErrInvalidFill, spec.ID, multiplierAsset, spec.Base)
		}
		rBase, err := b.round(venue, spec.Base)
		if err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		base := money.New(spec.Base, f.Size.Mul(multiplier)).Round(rBase)
		quote, err := spec.Notional(f.Size, f.Price, rSettle)
		if err != nil {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
		}
		p.add(ledger.CashAccount(venue, spec.Base), signedAmount(sign, base))
		p.add(settleCash, signedAmount(-sign, quote))
		if _, err := realise(); err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		p.plug(inventory)

	case spec.Kind == instrument.Option && (f.Kind == order.SettlementFill || f.Kind == order.ExerciseFill):
		payoff, err := spec.Payoff(st.Closed, f.Price, rSettle)
		if err != nil {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
		}
		rQuote, err := b.round(venue, spec.Quote)
		if err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		cost, err := spec.Premium(st.Closed, held.AvgEntry, rQuote)
		if err != nil {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
		}
		pnl, err := payoff.Sub(cost)
		if err != nil {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
		}
		p.add(settleCash, payoff)
		p.add(result, pnl.Neg())
		p.plug(inventory) // releases exactly the cost basis

	case spec.Kind == instrument.Option:
		rQuote, err := b.round(venue, spec.Quote)
		if err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		premium, err := spec.Premium(f.Size, f.Price, rQuote)
		if err != nil {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
		}
		p.add(ledger.CashAccount(venue, spec.Quote), signedAmount(-sign, premium))
		if _, err := realise(); err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		p.plug(inventory)

	default: // perpetuals and futures
		pnl, err := realise()
		if err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		p.add(settleCash, pnl)
	}

	size, avg := st.Size, st.Avg
	if !f.Fee.Value.IsZero() {
		if err := f.Fee.Asset.Validate(); err != nil {
			return Holding{}, ledger.Entry{}, fmt.Errorf("%w: fill %s fee: %w", ErrInvalidFill, f.TradeID, err)
		}
		rFee, err := b.round(venue, f.Fee.Asset)
		if err != nil {
			return Holding{}, ledger.Entry{}, err
		}
		fee := f.Fee.Round(rFee)
		p.add(ledger.FeesAccount(venue), fee)
		p.add(ledger.CashAccount(venue, fee.Asset), fee.Neg())
		if spec.Kind == instrument.Spot && fee.Asset == spec.Base && !fee.IsZero() {
			multiplier, _ := spec.Multiplier()
			units, err := fee.Value.Quo(multiplier, AvgEntryPlaces, decimal.ToNearestEven)
			if err != nil {
				return Holding{}, ledger.Entry{}, fmt.Errorf("%w: %s %s: %w", ErrInvalidFill, spec.ID, f.TradeID, err)
			}
			size, avg = adjustSize(size, avg, units.Neg(), f.Price)
		}
	}

	return Holding{Spec: spec, Size: size, AvgEntry: avg},
		ledger.Entry{Time: f.Exchange, Kind: entryKind(f.Kind), Postings: p.postings}, nil
}

// resultAccount is where the realised P&L of a fill of the given kind goes.
// Auto-deleveraging realises trading P&L: the account was solvent and the
// venue closed its position at a price of its choosing, so the P&L is the
// position's own, and it is not a loss of being liquidated.
func resultAccount(kind order.FillKind, venue string, id instrument.ID) ledger.Account {
	switch kind {
	case order.LiquidationFill:
		return ledger.LiquidationAccount(venue, id)
	case order.SettlementFill, order.ExerciseFill:
		return ledger.SettlementAccount(venue, id)
	}
	return ledger.RealizedPnLAccount(venue, id)
}

// entryKind is the ledger entry a fill makes. Auto-deleveraging is a fill the
// venue forced, the ledger's EntryLiquidation, whatever account its P&L goes
// to.
func entryKind(kind order.FillKind) ledger.EntryKind {
	switch kind {
	case order.LiquidationFill, order.ADLFill:
		return ledger.EntryLiquidation
	case order.SettlementFill:
		return ledger.EntrySettlement
	case order.ExerciseFill:
		return ledger.EntryExercise
	}
	return ledger.EntryTrade
}

func kindName(kind order.FillKind) string {
	if kind == order.TradeFill {
		return "trade"
	}
	return string(kind)
}

// cashFlowEntryKind maps a cash flow kind to its ledger entry kind.
func cashFlowEntryKind(kind account.CashFlowKind) (ledger.EntryKind, bool) {
	switch kind {
	case account.Settlement:
		return ledger.EntrySettlement, true
	case account.Fee:
		return ledger.EntryFee, true
	case account.Transfer:
		return ledger.EntryTransfer, true
	case account.Interest:
		return ledger.EntryInterest, true
	}
	return "", false
}
