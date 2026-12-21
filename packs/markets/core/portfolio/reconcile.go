// From dedun/core/portfolio/reconcile.go, 5 Dec 2026; changes: module path renamed.

package portfolio

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// BreakKind says how the book and a venue statement disagree.
type BreakKind string

// Break kinds, in the order Reconcile reports them.
const (
	// BalanceMismatch: the book's wallet balance for an asset differs from
	// the venue's Total by more than the tolerance. An asset only one side
	// has counts as zero on the other.
	BalanceMismatch BreakKind = "balance_mismatch"
	// SizeMismatch: the book and the venue both know the instrument but
	// their signed sizes differ. This includes a venue reporting a position
	// the book has closed, and a venue listing zero for one the book holds.
	SizeMismatch BreakKind = "size_mismatch"
	// MissingPosition: the book holds a non-zero position that the venue's
	// statement does not list at all.
	MissingPosition BreakKind = "missing_position"
	// UnknownInstrument: the venue reports a non-zero position in an
	// instrument the book has never seen a fill for.
	UnknownInstrument BreakKind = "unknown_instrument"
)

func (k BreakKind) rank() int {
	switch k {
	case BalanceMismatch:
		return 0
	case SizeMismatch:
		return 1
	case MissingPosition:
		return 2
	}
	return 3
}

// Break is one disagreement between the book and a venue statement. Any break
// means the book cannot be trusted to size new risk.
type Break struct {
	Kind  BreakKind
	Venue string
	// Asset is set for balance breaks.
	Asset money.Asset
	// Instrument is set for position breaks.
	Instrument instrument.ID
	// Book is the book's wallet balance or signed size; zero when the book
	// has none.
	Book decimal.Decimal
	// Statement is the venue's Total or signed size; zero when the venue did
	// not report one.
	Statement decimal.Decimal
	// Tolerance is the difference a balance break exceeded; zero for
	// position breaks, which compare exactly.
	Tolerance decimal.Decimal
}

// String formats the break for logs.
func (b Break) String() string {
	subject := string(b.Instrument)
	if b.Kind == BalanceMismatch {
		subject = string(b.Asset)
	}
	text := fmt.Sprintf("%s %s %s: book %s, venue %s", b.Venue, b.Kind, subject, b.Book, b.Statement)
	if b.Kind == BalanceMismatch {
		text += fmt.Sprintf(" (tolerance %s)", b.Tolerance)
	}
	return text
}

// Reconcile compares the book with a venue's statements and returns every
// break, in a fixed order: balance breaks by asset, then size breaks, missing
// positions and unknown instruments by instrument. No breaks is a nil slice.
// The venue's statements carry no venue of their own, so venue says whose
// they are.
//
// Balances: each statement's Total (the wallet balance excluding unrealised
// P&L) is compared with Book.Cash. They match when their difference is within
// tolerance(venue, asset), a non-negative absolute amount; a nil tolerance, or
// a negative one, means exact. An asset the book holds that the statements
// leave out is compared against zero, since venues omit empty balances.
// Available is not compared. If a statement lists an asset twice, each copy is
// compared on its own, so conflicting duplicates break.
//
// Positions are compared exactly. Sizes are whole lot steps, so there is
// nothing to tolerate. For each reported position:
//   - an instrument the book has never seen, or that belongs to another
//     venue, is an UnknownInstrument break when its size is non-zero;
//   - a known instrument whose size differs from the book's is a
//     SizeMismatch, even when one side is zero;
//
// and each instrument of this venue the book holds a non-zero position in,
// that no statement lists, is a MissingPosition.
//
// Spot holdings are not positions at the venue: they are the wallet, and are
// reconciled by balance. A known spot instrument is therefore skipped here,
// and its statements, if a venue sends any, are ignored.
//
// Entry price is not compared: venues reset it at session settlement, which
// the book infers from the settlement amount, and derive it with their own
// rounding, while sizes and balances are what bound risk.
func (b *Book) Reconcile(venue string, balances []account.Balance, positions []account.Position,
	tolerance func(venue string, asset money.Asset) decimal.Decimal) []Break {
	allowed := func(asset money.Asset) decimal.Decimal {
		if tolerance == nil {
			return decimal.Zero
		}
		if t := tolerance(venue, asset); t.IsPositive() {
			return t
		}
		return decimal.Zero
	}
	var breaks []Break

	reported := make(map[money.Asset]bool, len(balances))
	for _, s := range balances {
		reported[s.Asset] = true
		book := b.Cash(venue, s.Asset).Value
		if t := allowed(s.Asset); book.Sub(s.Total).Abs().GreaterThan(t) {
			breaks = append(breaks, Break{Kind: BalanceMismatch, Venue: venue, Asset: s.Asset, Book: book, Statement: s.Total, Tolerance: t})
		}
	}
	for _, wallet := range b.sortedWallets() {
		if wallet.Venue != venue || reported[wallet.Asset] {
			continue
		}
		book := b.journal.Balance(wallet, wallet.Asset).Value
		if t := allowed(wallet.Asset); book.Abs().GreaterThan(t) {
			breaks = append(breaks, Break{Kind: BalanceMismatch, Venue: venue, Asset: wallet.Asset, Book: book, Tolerance: t})
		}
	}

	listed := make(map[instrument.ID]bool, len(positions))
	for _, s := range positions {
		listed[s.Instrument] = true
		h, known := b.holdings[s.Instrument]
		switch {
		case !known || h.Spec.Venue != venue:
			if !s.Size.IsZero() {
				breaks = append(breaks, Break{Kind: UnknownInstrument, Venue: venue, Instrument: s.Instrument, Statement: s.Size})
			}
		case h.Spec.Kind == instrument.Spot:
		case !h.Size.Equal(s.Size):
			breaks = append(breaks, Break{Kind: SizeMismatch, Venue: venue, Instrument: s.Instrument, Book: h.Size, Statement: s.Size})
		}
	}
	for _, id := range b.sortedIDs() {
		h := b.holdings[id]
		if h.Spec.Venue == venue && h.Spec.Kind != instrument.Spot && !h.Flat() && !listed[id] {
			breaks = append(breaks, Break{Kind: MissingPosition, Venue: venue, Instrument: id, Book: h.Size})
		}
	}

	slices.SortStableFunc(breaks, func(x, y Break) int {
		return cmp.Or(
			cmp.Compare(x.Kind.rank(), y.Kind.rank()),
			strings.Compare(string(x.Asset), string(y.Asset)),
			strings.Compare(string(x.Instrument), string(y.Instrument)),
			x.Book.Cmp(y.Book),
			x.Statement.Cmp(y.Statement),
		)
	})
	return breaks
}
