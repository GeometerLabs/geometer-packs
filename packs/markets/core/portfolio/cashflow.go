// From dedun/core/portfolio/cashflow.go, 5 Dec 2026; changes: module path renamed; removed account.Funding posting.

package portfolio

import (
	"fmt"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/ledger"
)

// ApplyCashFlow books one balance change a venue reported outside a fill and
// reports whether it changed the book. venue names where the flow happened;
// account.CashFlow does not carry it. Amount is positive into the account and
// negative out of it, whatever the kind, so a funding payment or a fee
// charged to the account is negative.
//
// The wallet in the flow's asset is debited by Amount (rounded once to the
// venue's ledger precision) and the counter account credited by the same:
//
//	Funding     funding/<venue>[/<instrument>]
//	Settlement  settlement/<venue>[/<instrument>]
//	Fee         fees/<venue>
//	Transfer    capital/<venue>
//	Interest    interest/<venue>
//
// A cash flow is keyed "cashflow:<venue>:<kind>:<instrument or ->:<ID>", so
// that flow IDs from different namespaces at one venue never collide. The
// same flow again is a no-op; the same key with different content is an error
// wrapping ledger.ErrConflict. A flow that rounds to zero is still recorded,
// with no postings, so that its replay is recognised.
//
// A settlement flow on an open perpetual or future also moves the instrument's
// average entry. A venue's session settlement realises the position's
// unrealised P&L into cash and resets its entry price to the settlement price;
// without the same reset the settled amount would be realised a second time
// when the position closes, and Equity would count it twice meanwhile. The
// flow carries no price, so the book infers it from the amount: linear
// avg' = avg + amount / (size * multiplier), inverse
// avg' = size * multiplier * avg / (size * multiplier - amount * avg), each
// as one division to AvgEntryPlaces. Total P&L (realised plus unrealised at
// any mark) is unchanged by the flow. The flow is refused with
// ErrInvalidCashFlow if it is not in the instrument's settle asset or implies
// a non-positive price. Settlement flows on flat, unknown, spot and option
// instruments only move cash. A venue that reports a delivery both as a
// settlement flow and as a settlement fill would count it twice; adapters
// must send one.
func (b *Book) ApplyCashFlow(venue string, cf account.CashFlow) (bool, error) {
	invalid := func(format string, args ...any) error {
		return fmt.Errorf("%w: %s", ErrInvalidCashFlow, fmt.Sprintf(format, args...))
	}
	entryKind, ok := cashFlowEntryKind(cf.Kind)
	switch {
	case venue == "":
		return false, invalid("flow %q has no venue", cf.ID)
	case cf.ID == "":
		return false, invalid("a %s flow at %s has no ID to deduplicate it by", cf.Kind, venue)
	case !ok:
		return false, invalid("flow %q has unknown kind %q", cf.ID, string(cf.Kind))
	case cf.Exchange.IsZero():
		return false, invalid("flow %q has no exchange time", cf.ID)
	case cf.Instrument != "" && venueOf(cf.Instrument) != venue:
		return false, invalid("flow %q is for %s, not venue %s", cf.ID, cf.Instrument, venue)
	}
	if err := cf.Amount.Asset.Validate(); err != nil {
		return false, invalid("flow %q: %v", cf.ID, err)
	}
	instrumentKey := "-"
	if cf.Instrument != "" {
		instrumentKey = string(cf.Instrument)
	}
	id := strings.Join([]string{"cashflow", venue, string(cf.Kind), instrumentKey, cf.ID}, ":")
	source := fmt.Sprintf("cashflow venue=%q kind=%q instrument=%q id=%q amount=%s at=%s",
		venue, string(cf.Kind), string(cf.Instrument), cf.ID, cf.Amount, cf.Exchange.UTC().Format(time.RFC3339Nano))
	if prior, ok := b.journal.Entry(id); ok {
		if prior.Source == source {
			return false, nil
		}
		return false, fmt.Errorf("%w: cash flow %s was already booked as %q", ledger.ErrConflict, id, prior.Source)
	}

	r, err := b.round(venue, cf.Amount.Asset)
	if err != nil {
		return false, err
	}
	amount := cf.Amount.Round(r)
	// A session settlement resets the entry price of an open derivative.
	var reset *Holding
	if cf.Kind == account.Settlement && cf.Instrument != "" {
		if h, ok := b.holdings[cf.Instrument]; ok && !h.Flat() && (h.Spec.Kind == instrument.Perpetual || h.Spec.Kind == instrument.Future) {
			if amount.Asset != h.Spec.Settle {
				return false, invalid("settlement flow %q is in %s but %s settles in %s", cf.ID, amount.Asset, h.Spec.ID, h.Spec.Settle)
			}
			avg, err := resetEntry(h, amount.Value)
			if err != nil {
				return false, invalid("settlement flow %q: %v", cf.ID, err)
			}
			h.AvgEntry = avg
			reset = &h
		}
	}
	var counter ledger.Account
	switch cf.Kind {
	case account.Settlement:
		counter = ledger.SettlementAccount(venue, cf.Instrument)
	case account.Fee:
		counter = ledger.FeesAccount(venue)
	case account.Transfer:
		counter = ledger.CapitalAccount(venue)
	case account.Interest:
		counter = ledger.InterestAccount(venue)
	}
	var p poster
	p.add(ledger.CashAccount(venue, amount.Asset), amount)
	p.add(counter, amount.Neg())
	entry := ledger.Entry{
		ID: id, Time: cf.Exchange, Kind: entryKind, Source: source, Postings: p.postings,
		Refs: ledger.Refs{Instrument: cf.Instrument},
	}
	if err := b.post(entry); err != nil {
		return false, fmt.Errorf("portfolio: book cash flow %s: %w", id, err)
	}
	if reset != nil {
		b.holdings[cf.Instrument] = *reset
	}
	return true, nil
}
