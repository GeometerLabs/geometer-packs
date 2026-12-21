// From dedun/core/ledger/entry.go, 5 Dec 2026; changes: module path renamed; removed EntryFunding.

package ledger

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

var (
	// ErrInvalidEntry is wrapped by every entry validation failure other
	// than imbalance.
	ErrInvalidEntry = errors.New("ledger: invalid entry")
	// ErrUnbalanced is wrapped by UnbalancedError: an entry whose postings do
	// not sum to zero in some asset.
	ErrUnbalanced = errors.New("ledger: entry does not balance")
	// ErrConflict is returned when an entry ID is reused for different
	// content. The journal keeps the first entry.
	ErrConflict = errors.New("ledger: entry ID reused with different content")
)

// UnbalancedError reports the first asset (in sorted order) in which an
// entry's postings do not sum to zero.
type UnbalancedError struct {
	Entry string
	Asset money.Asset
	// Sum is what the postings in Asset add up to; it is never zero.
	Sum decimal.Decimal
}

// Error implements error.
func (e *UnbalancedError) Error() string {
	return fmt.Sprintf("%v: entry %q is off by %s %s", ErrUnbalanced, e.Entry, e.Sum, e.Asset)
}

// Unwrap lets errors.Is(err, ErrUnbalanced) match.
func (e *UnbalancedError) Unwrap() error { return ErrUnbalanced }

// EntryKind says what produced an entry.
type EntryKind string

// Entry kinds. The first four come from fills, the rest from account cash
// flows.
const (
	// EntryTrade is an ordinary fill.
	EntryTrade EntryKind = "trade"
	// EntryLiquidation is a fill the venue forced to close a position.
	EntryLiquidation EntryKind = "liquidation"
	// EntrySettlement is a fill that closes a dated contract at delivery,
	// or a venue's periodic settlement cash flow.
	EntrySettlement EntryKind = "settlement"
	// EntryExercise is a fill that closes an option at expiry.
	EntryExercise EntryKind = "exercise"
	// EntryFee is a fee charged outside a fill.
	EntryFee EntryKind = "fee"
	// EntryTransfer is a deposit or withdrawal.
	EntryTransfer EntryKind = "transfer"
	// EntryInterest is borrowing or lending interest.
	EntryInterest EntryKind = "interest"
)

// Valid reports whether k is a defined kind.
func (k EntryKind) Valid() bool {
	switch k {
	case EntryTrade, EntryLiquidation, EntrySettlement, EntryExercise,
		EntryFee, EntryTransfer, EntryInterest:
		return true
	}
	return false
}

// Refs join an entry to the rest of the audit trail: the decision that
// produced an order, the order at both ends, and the fill. Every field is
// optional because venue-initiated events (liquidations, funding, transfers)
// have no decision or order.
type Refs struct {
	DecisionID    string        `json:"decision_id,omitempty"`
	ClientOrderID string        `json:"client_order_id,omitempty"`
	VenueOrderID  string        `json:"venue_order_id,omitempty"`
	TradeID       string        `json:"trade_id,omitempty"`
	Instrument    instrument.ID `json:"instrument,omitempty"`
}

// Posting is a signed change to one account in one asset: positive debits
// the account, negative credits it.
type Posting struct {
	Account Account      `json:"account"`
	Amount  money.Amount `json:"amount"`
}

// Entry is one balanced set of postings that happened together.
type Entry struct {
	// ID is the idempotency key, normally the venue's trade or cash flow ID
	// with the venue (and, where venues number per symbol, the instrument) in
	// front of it. The same ID with the same content is booked once.
	ID string `json:"id"`
	// Time is the venue's exchange time, not the time Dedun received the
	// message, so a redelivered message is the same entry.
	Time time.Time `json:"time"`
	Kind EntryKind `json:"kind"`
	Refs Refs      `json:"refs"`
	// Source is an optional canonical record of the message the entry was
	// derived from. Callers that derive postings from state (the portfolio
	// book) compare it to tell a replayed message from a conflicting one
	// without re-deriving the postings.
	Source string `json:"source,omitempty"`
	// Postings may be empty: a fill that moves no money is still recorded so
	// that its replay is recognised.
	Postings []Posting `json:"postings"`
}

// maxIDLength bounds entry IDs.
const maxIDLength = 512

func validID(id string) error {
	if id == "" || len(id) > maxIDLength {
		return fmt.Errorf("%w: ID must be 1 to %d characters, got %d", ErrInvalidEntry, maxIDLength, len(id))
	}
	if strings.TrimSpace(id) != id {
		return fmt.Errorf("%w: ID %q is padded", ErrInvalidEntry, clip(id))
	}
	for i := 0; i < len(id); i++ {
		if id[i] < ' ' || id[i] == 0x7f {
			return fmt.Errorf("%w: ID %q has a control character", ErrInvalidEntry, clip(id))
		}
	}
	return nil
}

// normalize validates e and returns an independent copy whose postings are
// merged per (account, asset), stripped of zeros and sorted by account then
// asset. The copy's time is UTC. It returns *UnbalancedError when the
// postings do not sum to zero in some asset.
func (e Entry) normalize() (Entry, error) {
	if err := validID(e.ID); err != nil {
		return Entry{}, err
	}
	if e.Time.IsZero() {
		return Entry{}, fmt.Errorf("%w: %q has no time", ErrInvalidEntry, e.ID)
	}
	if !e.Kind.Valid() {
		return Entry{}, fmt.Errorf("%w: %q has unknown kind %q", ErrInvalidEntry, e.ID, string(e.Kind))
	}
	type key struct {
		account Account
		asset   money.Asset
	}
	merged := make(map[key]decimal.Decimal, len(e.Postings))
	totals := make(map[money.Asset]decimal.Decimal)
	for _, p := range e.Postings {
		if err := p.Account.Validate(); err != nil {
			return Entry{}, fmt.Errorf("%w: %q: %w", ErrInvalidEntry, e.ID, err)
		}
		if err := p.Amount.Asset.Validate(); err != nil {
			return Entry{}, fmt.Errorf("%w: %q: %w", ErrInvalidEntry, e.ID, err)
		}
		if p.Account.Kind == KindCash && p.Account.Asset != p.Amount.Asset {
			return Entry{}, fmt.Errorf("%w: %q: %w: posting %s to %s", ErrInvalidEntry, e.ID, money.ErrAssetMismatch, p.Amount, p.Account)
		}
		k := key{p.Account, p.Amount.Asset}
		merged[k] = merged[k].Add(p.Amount.Value)
		totals[p.Amount.Asset] = totals[p.Amount.Asset].Add(p.Amount.Value)
	}
	for _, asset := range sortedAssets(totals) {
		if sum := totals[asset]; !sum.IsZero() {
			return Entry{}, &UnbalancedError{Entry: e.ID, Asset: asset, Sum: sum}
		}
	}
	out := e
	out.Time = e.Time.UTC()
	out.Postings = make([]Posting, 0, len(merged))
	for k, value := range merged {
		if !value.IsZero() {
			out.Postings = append(out.Postings, Posting{Account: k.account, Amount: money.New(k.asset, value)})
		}
	}
	slices.SortFunc(out.Postings, comparePostings)
	return out, nil
}

func comparePostings(a, b Posting) int {
	if c := strings.Compare(a.Account.String(), b.Account.String()); c != 0 {
		return c
	}
	return strings.Compare(string(a.Amount.Asset), string(b.Amount.Asset))
}

func sortedAssets(m map[money.Asset]decimal.Decimal) []money.Asset {
	assets := make([]money.Asset, 0, len(m))
	for asset := range m {
		assets = append(assets, asset)
	}
	slices.Sort(assets)
	return assets
}

// sameContent reports whether two normalised entries are identical.
func sameContent(a, b Entry) bool {
	if a.ID != b.ID || !a.Time.Equal(b.Time) || a.Kind != b.Kind || a.Refs != b.Refs ||
		a.Source != b.Source || len(a.Postings) != len(b.Postings) {
		return false
	}
	for i := range a.Postings {
		if a.Postings[i].Account != b.Postings[i].Account || !a.Postings[i].Amount.Equal(b.Postings[i].Amount) {
			return false
		}
	}
	return true
}

// clone returns a copy that shares nothing mutable with e.
func (e Entry) clone() Entry {
	e.Postings = slices.Clone(e.Postings)
	return e
}
