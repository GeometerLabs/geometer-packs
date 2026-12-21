// From dedun/core/portfolio/book.go, 5 Dec 2026; changes: module path renamed; removed Funding accessor.

package portfolio

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/ledger"
	"github.com/GeometerLabs/markets/core/money"
)

// AvgEntryPlaces is the fixed precision of average entry prices: every
// update of an average is one exact division rounded to this many places,
// to nearest even. 24 places keep the drift of an average over millions of
// fills far below the smallest money unit of any asset.
const AvgEntryPlaces int32 = 24

var (
	// ErrNoRounding is returned when the ledger rounding for an asset cannot
	// be found or is invalid. The book never guesses a precision.
	ErrNoRounding = errors.New("portfolio: no ledger rounding")
	// ErrInvalidFill is wrapped by every fill the book refuses.
	ErrInvalidFill = errors.New("portfolio: invalid fill")
	// ErrInvalidCashFlow is wrapped by every cash flow the book refuses.
	ErrInvalidCashFlow = errors.New("portfolio: invalid cash flow")
	// ErrInvalidEvent is wrapped when an order.Event does not carry exactly
	// one message.
	ErrInvalidEvent = errors.New("portfolio: invalid event")
	// ErrUnknownInstrument is returned when a question names an instrument
	// the book has never seen a fill for.
	ErrUnknownInstrument = errors.New("portfolio: unknown instrument")
	// ErrNoPrice is returned by Equity when an asset has a balance or result
	// but no conversion price into the reporting asset.
	ErrNoPrice = errors.New("portfolio: no conversion price")
	// ErrNoMark is returned when a valuation needs a mark price that was not
	// supplied.
	ErrNoMark = errors.New("portfolio: no mark price")
)

// LedgerRounding returns how a venue rounds balances, fees and P&L in an
// asset, normally from refdata (Venue.Asset(code).Ledger). It must fail
// rather than default: money is rounded exactly as the venue rounds it or
// not at all.
type LedgerRounding func(venue string, asset money.Asset) (decimal.Rounding, error)

// Holding is the book's record of one instrument.
type Holding struct {
	// Spec is the instrument's terms as of the latest fill.
	Spec instrument.Spec
	// Size is signed (positive long) and in the instrument's quantity unit.
	// For spot it is the holding the instrument's fills have built, net of
	// fees charged in the base asset, so it follows the wallet.
	Size decimal.Decimal
	// AvgEntry is the average entry price of the open position: the
	// volume-weighted price, or the harmonic mean for inverse perpetuals and
	// futures. It is zero when the position is flat.
	AvgEntry decimal.Decimal
}

// Flat reports whether there is no open position.
func (h Holding) Flat() bool { return h.Size.IsZero() }

// Book holds positions per instrument and cash per venue and asset, backed by
// a ledger journal. See the package documentation for its invariants.
type Book struct {
	journal  *ledger.Journal
	rounding LedgerRounding
	holdings map[instrument.ID]Holding
	// wallets indexes the cash accounts the journal has postings for, so that
	// valuation and reconciliation need not scan every account.
	wallets map[ledger.Account]struct{}
}

// NewBook returns an empty book that rounds money with rounding.
func NewBook(rounding LedgerRounding) (*Book, error) {
	if rounding == nil {
		return nil, fmt.Errorf("%w: a book needs a rounding lookup", ErrNoRounding)
	}
	return &Book{
		journal:  ledger.NewJournal(),
		rounding: rounding,
		holdings: make(map[instrument.ID]Holding),
		wallets:  make(map[ledger.Account]struct{}),
	}, nil
}

// post appends an entry to the journal and indexes the wallets it touches.
func (b *Book) post(e ledger.Entry) error {
	if _, err := b.journal.Append(e); err != nil {
		return err
	}
	for _, p := range e.Postings {
		if p.Account.Kind == ledger.KindCash {
			b.wallets[p.Account] = struct{}{}
		}
	}
	return nil
}

// sortedWallets returns every cash account the book has used, sorted by
// canonical name, so wallets iterate by venue then asset.
func (b *Book) sortedWallets() []ledger.Account {
	accounts := make([]ledger.Account, 0, len(b.wallets))
	for a := range b.wallets {
		accounts = append(accounts, a)
	}
	slices.SortFunc(accounts, func(x, y ledger.Account) int { return strings.Compare(x.String(), y.String()) })
	return accounts
}

// round returns the venue's ledger rounding for asset, validated.
func (b *Book) round(venue string, asset money.Asset) (decimal.Rounding, error) {
	r, err := b.rounding(venue, asset)
	if err != nil {
		return decimal.Rounding{}, fmt.Errorf("%w: %s on %s: %w", ErrNoRounding, asset, venue, err)
	}
	if err := r.Validate(); err != nil {
		return decimal.Rounding{}, fmt.Errorf("%w: %s on %s: %w", ErrNoRounding, asset, venue, err)
	}
	return r, nil
}

// Journal returns the read-only side of the book's ledger. Every applied
// message is an entry in it, joined to its decision, orders and fill by the
// entry's refs.
func (b *Book) Journal() ledger.Reader { return b.journal }

// Position returns the signed position in the instrument's quantity unit, or
// zero if the book has never seen the instrument. It has the signature of
// runtime.View's Position.
func (b *Book) Position(id instrument.ID) decimal.Decimal { return b.holdings[id].Size }

// Holding returns the book's record of an instrument, including a flat one.
func (b *Book) Holding(id instrument.ID) (Holding, bool) {
	h, ok := b.holdings[id]
	return h, ok
}

// Holdings returns every instrument the book has seen, flat or not, sorted by
// instrument ID.
func (b *Book) Holdings() []Holding {
	ids := b.sortedIDs()
	out := make([]Holding, len(ids))
	for i, id := range ids {
		out[i] = b.holdings[id]
	}
	return out
}

func (b *Book) sortedIDs() []instrument.ID {
	ids := make([]instrument.ID, 0, len(b.holdings))
	for id := range b.holdings {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// Cash returns the wallet balance of asset at venue: every fill, fee,
// funding payment, settlement, transfer and interest flow applied so far.
// Unrealised P&L is not in it, which matches the wallet balance venues report
// (account.Balance.Total).
func (b *Book) Cash(venue string, asset money.Asset) money.Amount {
	return b.journal.Balance(ledger.CashAccount(venue, asset), asset)
}

// CashBalance is one wallet balance.
type CashBalance struct {
	Venue  string
	Amount money.Amount
}

// CashBalances returns every non-zero wallet balance, sorted by venue then
// asset.
func (b *Book) CashBalances() []CashBalance {
	var out []CashBalance
	for _, a := range b.sortedWallets() {
		if amount := b.journal.Balance(a, a.Asset); !amount.IsZero() {
			out = append(out, CashBalance{Venue: a.Venue, Amount: amount})
		}
	}
	return out
}

// Realized is the profit (positive) or loss realised on one instrument,
// split by what realised it, in the instrument's settle asset.
type Realized struct {
	// Trading is P&L realised by ordinary fills.
	Trading money.Amount
	// Liquidation is P&L realised when the venue liquidated the position.
	Liquidation money.Amount
	// Settlement is P&L realised at delivery, expiry or exercise.
	Settlement money.Amount
}

// Total returns the sum of the three parts.
func (r Realized) Total() money.Amount {
	return money.New(r.Trading.Asset, r.Trading.Value.Add(r.Liquidation.Value).Add(r.Settlement.Value))
}

// Realized returns the P&L the instrument has realised so far, profit
// positive and before fees, from the ledger. It reports false for an
// instrument the book has never seen.
func (b *Book) Realized(id instrument.ID) (Realized, bool) {
	h, ok := b.holdings[id]
	if !ok {
		return Realized{}, false
	}
	venue, settle := h.Spec.Venue, h.Spec.Settle
	profit := func(a ledger.Account) money.Amount { return b.journal.Balance(a, settle).Neg() }
	return Realized{
		Trading:     profit(ledger.RealizedPnLAccount(venue, id)),
		Liquidation: profit(ledger.LiquidationAccount(venue, id)),
		Settlement:  profit(ledger.SettlementAccount(venue, id)),
	}, true
}

// Shortfall returns the implementation shortfall the instrument's fills
// have recorded against their arrival prices, cost positive, in its settle
// asset (see ApplyFillAt). It reports false for an instrument the book has
// never seen. Fills applied without an arrival price are not in it.
func (b *Book) Shortfall(id instrument.ID) (money.Amount, bool) {
	h, ok := b.holdings[id]
	if !ok {
		return money.Amount{}, false
	}
	return b.journal.Balance(ledger.ShortfallAccount(h.Spec.Venue, id), h.Spec.Settle), true
}

// Fees returns the net fees paid at venue per asset, cost positive and rebate
// negative, sorted by asset. It covers both the fees on fills and fee cash
// flows.
func (b *Book) Fees(venue string) []money.Amount {
	return b.journal.AccountBalances(ledger.FeesAccount(venue))
}
