// From dedun/core/portfolio/valuation.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"fmt"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// Prices converts assets into the reporting asset of a valuation: it returns
// the price of one unit of asset in reporting terms, such as BTC in USD from
// an index. It reports false when it has no price. The reporting asset itself
// never needs one.
type Prices func(asset money.Asset) (decimal.Decimal, bool)

// Marks returns the current mark price of an instrument, as runtime.View.Mark
// does: the mark for a derivative, the premium mark for an option. It reports
// false when it has none.
type Marks func(id instrument.ID) (decimal.Decimal, bool)

// Unrealised returns the profit or loss of the instrument's open position at
// mark, in its settle asset, from Spec.PnL on the average entry price and
// rounded once to the venue's ledger precision. It is zero for a flat
// position, an error for an instrument the book has never seen, and mark must
// be positive.
//
// For spot it is the cost-basis gain on the holding, shown for information:
// the holding is already in the wallet balance, so Equity does not add it.
func (b *Book) Unrealised(id instrument.ID, mark decimal.Decimal) (money.Amount, error) {
	h, ok := b.holdings[id]
	if !ok {
		return money.Amount{}, fmt.Errorf("%w: %s", ErrUnknownInstrument, id)
	}
	if h.Flat() {
		return money.Zero(h.Spec.Settle), nil
	}
	r, err := b.round(h.Spec.Venue, h.Spec.Settle)
	if err != nil {
		return money.Amount{}, err
	}
	pnl, err := h.Spec.PnL(h.Size, h.AvgEntry, mark, r)
	if err != nil {
		return money.Amount{}, fmt.Errorf("portfolio: unrealised %s at %s: %w", id, mark, err)
	}
	return pnl, nil
}

// Equity returns the book's equity in the reporting asset: every wallet
// balance, plus what the open positions are worth beyond their cost.
//   - Cash is converted with prices. A balance in the reporting asset needs no
//     price; a zero balance needs none either; any other asset without a
//     positive price is an error wrapping ErrNoPrice, never a silent 1:1.
//   - A perpetual or future adds its unrealised P&L (Unrealised) in the settle
//     asset, converted. Its mark must be supplied.
//   - An option adds its market value, Spec.Premium of the size at the mark,
//     converted: the premium already left the wallet when it was paid, so the
//     value, not the gain, is what is missing from cash. A short option
//     contributes a negative value.
//   - Spot adds nothing: its base asset is in the wallet and converted there.
//
// The result is exact: each part is rounded once at the venue's ledger
// precision (cash is already, as is each position's contribution) and the
// conversion products are not rounded. Callers round for display. Iteration
// is in sorted order, so the result and the first error are deterministic.
func (b *Book) Equity(reporting money.Asset, prices Prices, marks Marks) (money.Amount, error) {
	if err := reporting.Validate(); err != nil {
		return money.Amount{}, fmt.Errorf("portfolio: equity: %w", err)
	}
	total := decimal.Zero
	convert := func(a money.Amount, what string) error {
		if a.IsZero() {
			return nil
		}
		if a.Asset == reporting {
			total = total.Add(a.Value)
			return nil
		}
		var price decimal.Decimal
		var ok bool
		if prices != nil {
			price, ok = prices(a.Asset)
		}
		if !ok || !price.IsPositive() {
			return fmt.Errorf("%w: %s to %s for %s", ErrNoPrice, a.Asset, reporting, what)
		}
		total = total.Add(a.Value.Mul(price))
		return nil
	}

	for _, wallet := range b.sortedWallets() {
		if err := convert(b.journal.Balance(wallet, wallet.Asset), "cash at "+wallet.Venue); err != nil {
			return money.Amount{}, err
		}
	}
	for _, id := range b.sortedIDs() {
		h := b.holdings[id]
		if h.Flat() || h.Spec.Kind == instrument.Spot {
			continue
		}
		var mark decimal.Decimal
		var ok bool
		if marks != nil {
			mark, ok = marks(id)
		}
		if !ok {
			return money.Amount{}, fmt.Errorf("%w: %s", ErrNoMark, id)
		}
		var contribution money.Amount
		var err error
		if h.Spec.Kind == instrument.Option {
			contribution, err = b.optionValue(h, mark)
		} else {
			contribution, err = b.Unrealised(id, mark)
		}
		if err != nil {
			return money.Amount{}, err
		}
		if err := convert(contribution, "position "+string(id)); err != nil {
			return money.Amount{}, err
		}
	}
	return money.New(reporting, total), nil
}

// optionValue returns the market value of an open option position: its size
// times the multiplier times the premium mark, in the premium asset.
func (b *Book) optionValue(h Holding, mark decimal.Decimal) (money.Amount, error) {
	r, err := b.round(h.Spec.Venue, h.Spec.Quote)
	if err != nil {
		return money.Amount{}, err
	}
	value, err := h.Spec.Premium(h.Size, mark, r)
	if err != nil {
		return money.Amount{}, fmt.Errorf("portfolio: value of %s at %s: %w", h.Spec.ID, mark, err)
	}
	return value, nil
}
