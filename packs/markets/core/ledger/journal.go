// From dedun/core/ledger/journal.go, 5 Dec 2026; changes: module path renamed.

package ledger

import (
	"fmt"
	"slices"
	"strings"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
)

// AccountBalance is the balance of one account in one asset. The balance is
// the sum of the account's postings: positive when debits exceed credits.
type AccountBalance struct {
	Account Account
	Amount  money.Amount
}

// TrialBalanceLine totals every account's balance in one asset. Debits is the
// sum of the positive balances and Credits the magnitude of the negative
// ones, so Net is Debits minus Credits.
type TrialBalanceLine struct {
	Asset   money.Asset
	Debits  decimal.Decimal
	Credits decimal.Decimal
}

// Net returns Debits minus Credits. For a journal built by Append it is
// always zero.
func (l TrialBalanceLine) Net() decimal.Decimal { return l.Debits.Sub(l.Credits) }

// Reader is the read-only side of a Journal. The portfolio book hands it out
// so that callers can inspect the books without appending to them behind the
// book's back.
type Reader interface {
	Len() int
	Entries() []Entry
	Entry(id string) (Entry, bool)
	Balance(a Account, asset money.Asset) money.Amount
	AccountBalances(a Account) []money.Amount
	Balances() []AccountBalance
	TrialBalance() []TrialBalanceLine
	Verify() error
}

type balanceKey struct {
	account Account
	asset   money.Asset
}

// Journal is an append-only list of balanced entries with the running balance
// of every account.
type Journal struct {
	entries  []Entry
	index    map[string]int
	balances map[balanceKey]decimal.Decimal
}

var _ Reader = (*Journal)(nil)

// NewJournal returns an empty journal.
func NewJournal() *Journal {
	return &Journal{index: make(map[string]int), balances: make(map[balanceKey]decimal.Decimal)}
}

// Append books e. It reports whether the entry was new:
//   - A valid, balanced entry with a new ID is appended and balances are
//     updated; Append returns true.
//   - An entry identical to the one already booked under its ID is a no-op;
//     Append returns false and a nil error.
//   - An entry that reuses an ID with different content is rejected with
//     ErrConflict, and the journal keeps the first.
//   - An invalid entry is rejected with ErrInvalidEntry or ErrInvalidAccount,
//     and an unbalanced one with *UnbalancedError (errors.Is ErrUnbalanced).
//
// A rejected Append changes nothing. Two entries are identical when their
// normalised forms are equal: same ID, time instant, kind, refs, source and
// postings, however the postings were ordered.
func (j *Journal) Append(e Entry) (bool, error) {
	normalized, err := e.normalize()
	if err != nil {
		return false, err
	}
	if at, ok := j.index[normalized.ID]; ok {
		if sameContent(j.entries[at], normalized) {
			return false, nil
		}
		return false, fmt.Errorf("%w: %q", ErrConflict, normalized.ID)
	}
	for _, p := range normalized.Postings {
		k := balanceKey{p.Account, p.Amount.Asset}
		j.balances[k] = j.balances[k].Add(p.Amount.Value)
	}
	j.index[normalized.ID] = len(j.entries)
	j.entries = append(j.entries, normalized)
	return true, nil
}

// Len returns the number of entries.
func (j *Journal) Len() int { return len(j.entries) }

// Entries returns copies of every entry in append order.
func (j *Journal) Entries() []Entry {
	out := make([]Entry, len(j.entries))
	for i, e := range j.entries {
		out[i] = e.clone()
	}
	return out
}

// Entry returns a copy of the entry booked under id.
func (j *Journal) Entry(id string) (Entry, bool) {
	at, ok := j.index[id]
	if !ok {
		return Entry{}, false
	}
	return j.entries[at].clone(), true
}

// Balance returns the balance of account a in asset, zero if it has none.
func (j *Journal) Balance(a Account, asset money.Asset) money.Amount {
	return money.New(asset, j.balances[balanceKey{a, asset}])
}

// AccountBalances returns a's non-zero balances, sorted by asset.
func (j *Journal) AccountBalances(a Account) []money.Amount {
	var out []money.Amount
	for k, v := range j.balances {
		if k.account == a && !v.IsZero() {
			out = append(out, money.New(k.asset, v))
		}
	}
	slices.SortFunc(out, func(x, y money.Amount) int { return strings.Compare(string(x.Asset), string(y.Asset)) })
	return out
}

// Balances returns every non-zero balance, sorted by account then asset.
func (j *Journal) Balances() []AccountBalance {
	out := make([]AccountBalance, 0, len(j.balances))
	for k, v := range j.balances {
		if !v.IsZero() {
			out = append(out, AccountBalance{Account: k.account, Amount: money.New(k.asset, v)})
		}
	}
	sortBalances(out)
	return out
}

func sortBalances(b []AccountBalance) {
	slices.SortFunc(b, func(x, y AccountBalance) int {
		if c := strings.Compare(x.Account.String(), y.Account.String()); c != 0 {
			return c
		}
		return strings.Compare(string(x.Amount.Asset), string(y.Amount.Asset))
	})
}

// TrialBalance totals the account balances per asset, sorted by asset. Every
// line nets to zero; Verify recomputes it from the entries to prove that.
func (j *Journal) TrialBalance() []TrialBalanceLine {
	return trialBalance(j.balances)
}

func trialBalance(balances map[balanceKey]decimal.Decimal) []TrialBalanceLine {
	byAsset := make(map[money.Asset]*TrialBalanceLine)
	for k, v := range balances {
		line := byAsset[k.asset]
		if line == nil {
			line = &TrialBalanceLine{Asset: k.asset}
			byAsset[k.asset] = line
		}
		if v.IsNegative() {
			line.Credits = line.Credits.Add(v.Neg())
		} else {
			line.Debits = line.Debits.Add(v)
		}
	}
	out := make([]TrialBalanceLine, 0, len(byAsset))
	for _, line := range byAsset {
		out = append(out, *line)
	}
	slices.SortFunc(out, func(x, y TrialBalanceLine) int { return strings.Compare(string(x.Asset), string(y.Asset)) })
	return out
}

// Verify recomputes every balance from the entries and checks that the
// running balances match, that each entry still balances, and that the trial
// balance nets to zero in every asset. It is an integrity check for tests and
// for startup, not something Append needs.
func (j *Journal) Verify() error {
	recomputed := make(map[balanceKey]decimal.Decimal, len(j.balances))
	for _, e := range j.entries {
		sums := make(map[money.Asset]decimal.Decimal)
		for _, p := range e.Postings {
			k := balanceKey{p.Account, p.Amount.Asset}
			recomputed[k] = recomputed[k].Add(p.Amount.Value)
			sums[p.Amount.Asset] = sums[p.Amount.Asset].Add(p.Amount.Value)
		}
		for _, asset := range sortedAssets(sums) {
			if !sums[asset].IsZero() {
				return &UnbalancedError{Entry: e.ID, Asset: asset, Sum: sums[asset]}
			}
		}
	}
	// Compare in sorted order so that the first mismatch reported is stable.
	keys := make([]balanceKey, 0, len(recomputed)+len(j.balances))
	for k := range recomputed {
		keys = append(keys, k)
	}
	for k := range j.balances {
		if _, ok := recomputed[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(x, y balanceKey) int {
		if c := strings.Compare(x.account.String(), y.account.String()); c != 0 {
			return c
		}
		return strings.Compare(string(x.asset), string(y.asset))
	})
	for _, k := range keys {
		if want, got := recomputed[k], j.balances[k]; !want.Equal(got) {
			return fmt.Errorf("ledger: balance of %s in %s is %s but its postings sum to %s", k.account, k.asset, got, want)
		}
	}
	for _, line := range trialBalance(recomputed) {
		if !line.Net().IsZero() {
			return fmt.Errorf("ledger: trial balance in %s is off by %s", line.Asset, line.Net())
		}
	}
	return nil
}
