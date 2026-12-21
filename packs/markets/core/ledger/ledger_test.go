// From dedun/core/ledger/ledger_test.go, 5 Dec 2026; changes: module path renamed; removed KindFunding and EntryFunding test cases.

package ledger

import (
	"encoding/json"
	"errors"
	"math/big"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

const (
	perp   instrument.ID = "binance:perpetual:BTC-USDT:USDT"
	spot   instrument.ID = "binance:spot:BTC-USDT"
	option instrument.ID = "deribit:option:BTC-USD:BTC:20261014T0800Z:73000:C"
)

var t0 = time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)

func d(s string) decimal.Decimal { return decimal.MustParse(s) }

func amt(asset, value string) money.Amount { return money.New(money.Asset(asset), d(value)) }

func post(a Account, asset, value string) Posting {
	return Posting{Account: a, Amount: amt(asset, value)}
}

// deposit10000 books 10000 USDT of capital at Binance.
func deposit10000() Entry {
	return Entry{
		ID: "cashflow:binance:transfer:-:dep-1", Time: t0, Kind: EntryTransfer,
		Postings: []Posting{
			post(CashAccount("binance", "USDT"), "USDT", "10000"),
			post(CapitalAccount("binance"), "USDT", "-10000"),
		},
	}
}

func TestAccountStringAndParse(t *testing.T) {
	tests := []struct {
		account Account
		want    string
	}{
		{CashAccount("binance", "USDT"), "cash/binance/USDT"},
		{CashAccount("deribit", "BTC"), "cash/deribit/BTC"},
		{InventoryAccount("binance", spot), "inventory/binance/binance:spot:BTC-USDT"},
		{RealizedPnLAccount("binance", perp), "pnl/realized/binance/binance:perpetual:BTC-USDT:USDT"},
		{LiquidationAccount("binance", perp), "liquidation/binance/binance:perpetual:BTC-USDT:USDT"},
		{SettlementAccount("deribit", option), "settlement/deribit/deribit:option:BTC-USD:BTC:20261014T0800Z:73000:C"},
		{SettlementAccount("deribit", ""), "settlement/deribit"},
		{FeesAccount("binance"), "fees/binance"},
		{InterestAccount("binance"), "interest/binance"},
		{CapitalAccount("deribit"), "capital/deribit"},
		{ShortfallAccount("binance", perp), "shortfall/binance/binance:perpetual:BTC-USDT:USDT"},
		{ShortfallContraAccount("binance", perp), "shortfall-contra/binance/binance:perpetual:BTC-USDT:USDT"},
	}
	for _, test := range tests {
		if err := test.account.Validate(); err != nil {
			t.Errorf("Validate(%s) = %v", test.want, err)
		}
		if got := test.account.String(); got != test.want {
			t.Errorf("String = %q, want %q", got, test.want)
		}
		parsed, err := ParseAccount(test.want)
		if err != nil {
			t.Errorf("ParseAccount(%q) = %v", test.want, err)
			continue
		}
		if parsed != test.account {
			t.Errorf("ParseAccount(%q) = %+v, want %+v", test.want, parsed, test.account)
		}
		text, err := test.account.MarshalText()
		if err != nil || string(text) != test.want {
			t.Errorf("MarshalText = %q, %v", text, err)
		}
		var decoded Account
		if err := decoded.UnmarshalText(text); err != nil || decoded != test.account {
			t.Errorf("UnmarshalText(%q) = %+v, %v", text, decoded, err)
		}
	}
}

func TestAccountRejects(t *testing.T) {
	invalid := []Account{
		{},
		{Kind: "bank", Venue: "binance"},
		{Kind: KindCash, Venue: "binance"}, // no asset
		{Kind: KindCash, Venue: "binance", Asset: "usdt"},                   // lower-case asset
		{Kind: KindCash, Venue: "Binance", Asset: "USDT"},                   // upper-case venue
		{Kind: KindCash, Venue: "bin--ance", Asset: "USDT"},                 // double dash
		{Kind: KindCash, Venue: "binance-", Asset: "USDT"},                  // trailing dash
		{Kind: KindCash, Venue: "", Asset: "USDT"},                          // no venue
		{Kind: KindCash, Venue: "binance", Asset: "USDT", Instrument: perp}, // cash has no instrument
		{Kind: KindFees, Venue: "binance", Asset: "USDT"},                   // fees have no asset
		{Kind: KindFees, Venue: "binance", Instrument: perp},                // fees have no instrument
		{Kind: KindRealizedPnL, Venue: "binance"},                           // needs an instrument
		{Kind: KindInventory, Venue: "binance", Instrument: option},         // instrument of another venue
		{Kind: KindSettlement, Venue: "binance", Instrument: "binance:a/b"}, // separator inside the ID
		{Kind: KindSettlement, Venue: "binance", Instrument: "binance:a b"}, // space inside the ID
	}
	for _, account := range invalid {
		if err := account.Validate(); !errors.Is(err, ErrInvalidAccount) {
			t.Errorf("Validate(%+v) = %v, want ErrInvalidAccount", account, err)
		}
		if _, err := account.MarshalText(); !errors.Is(err, ErrInvalidAccount) {
			t.Errorf("MarshalText(%+v) = %v", account, err)
		}
	}
	for _, s := range []string{
		"", "cash", "cash/", "cash/binance", "cash/binance/", "cash/binance/USDT/extra", "cash//USDT",
		"bank/binance", "fees/binance/USDT", "fees/binance/", "funding/binance/", "capital/binance/binance:spot:BTC-USDT",
		"pnl/binance/binance:perpetual:BTC-USDT:USDT", "pnl/realized/binance", "pnl/realized/deribit/binance:spot:BTC-USDT",
		"CASH/binance/USDT", " cash/binance/USDT",
	} {
		if account, err := ParseAccount(s); !errors.Is(err, ErrInvalidAccount) {
			t.Errorf("ParseAccount(%q) = %+v, %v; want ErrInvalidAccount", s, account, err)
		}
	}
}

func TestAppendBooksBalancedEntries(t *testing.T) {
	j := NewJournal()
	// Deposit 10000 USDT, then buy 0.1 BTC spot at 60000 with a 0.0001 BTC fee:
	//   BTC:  cash +0.1 - 0.0001, fees +0.0001, inventory -0.1   -> sums to 0
	//   USDT: cash -6000, inventory +6000                         -> sums to 0
	trade := Entry{
		ID: "fill:" + string(spot) + ":T1", Time: t0.Add(time.Minute), Kind: EntryTrade,
		Refs: Refs{DecisionID: "dec-1", ClientOrderID: "c-1", VenueOrderID: "v-1", TradeID: "T1", Instrument: spot},
		Postings: []Posting{
			post(CashAccount("binance", "BTC"), "BTC", "0.0999"),
			post(FeesAccount("binance"), "BTC", "0.0001"),
			post(InventoryAccount("binance", spot), "BTC", "-0.1"),
			post(CashAccount("binance", "USDT"), "USDT", "-6000"),
			post(InventoryAccount("binance", spot), "USDT", "6000"),
		},
	}
	for _, e := range []Entry{deposit10000(), trade} {
		appended, err := j.Append(e)
		if err != nil || !appended {
			t.Fatalf("Append(%s) = %v, %v", e.ID, appended, err)
		}
	}
	if j.Len() != 2 {
		t.Errorf("Len = %d", j.Len())
	}
	balances := []struct {
		account Account
		asset   money.Asset
		want    string
	}{
		{CashAccount("binance", "USDT"), "USDT", "4000"},
		{CashAccount("binance", "BTC"), "BTC", "0.0999"},
		{CapitalAccount("binance"), "USDT", "-10000"},
		{FeesAccount("binance"), "BTC", "0.0001"},
		{InventoryAccount("binance", spot), "BTC", "-0.1"},
		{InventoryAccount("binance", spot), "USDT", "6000"},
		{CashAccount("deribit", "BTC"), "BTC", "0"},
	}
	for _, b := range balances {
		if got := j.Balance(b.account, b.asset); !got.Value.Equal(d(b.want)) || got.Asset != b.asset {
			t.Errorf("Balance(%s, %s) = %s, want %s", b.account, b.asset, got, b.want)
		}
	}
	// Trial balance per asset: BTC debits 0.0999+0.0001 = 0.1, credits 0.1;
	// USDT debits 4000+6000 = 10000, credits 10000.
	want := []TrialBalanceLine{
		{Asset: "BTC", Debits: d("0.1"), Credits: d("0.1")},
		{Asset: "USDT", Debits: d("10000"), Credits: d("10000")},
	}
	got := j.TrialBalance()
	if len(got) != len(want) {
		t.Fatalf("TrialBalance = %+v", got)
	}
	for i := range want {
		if got[i].Asset != want[i].Asset || !got[i].Debits.Equal(want[i].Debits) || !got[i].Credits.Equal(want[i].Credits) || !got[i].Net().IsZero() {
			t.Errorf("TrialBalance[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if err := j.Verify(); err != nil {
		t.Errorf("Verify = %v", err)
	}
	// Balances are sorted by account string then asset.
	var order []string
	for _, b := range j.Balances() {
		order = append(order, b.Account.String()+" "+string(b.Amount.Asset))
	}
	if !slices.IsSorted(order) {
		t.Errorf("Balances not sorted: %v", order)
	}
	if got := j.AccountBalances(InventoryAccount("binance", spot)); len(got) != 2 || got[0].Asset != "BTC" || got[1].Asset != "USDT" {
		t.Errorf("AccountBalances = %v", got)
	}
	entries := j.Entries()
	if len(entries) != 2 || entries[0].ID != deposit10000().ID || entries[1].ID != trade.ID {
		t.Errorf("entries out of append order: %v", entries)
	}
	if e, ok := j.Entry(trade.ID); !ok || e.Refs != trade.Refs {
		t.Errorf("Entry(%s) = %+v, %v", trade.ID, e, ok)
	}
	if _, ok := j.Entry("missing"); ok {
		t.Error("Entry found a missing ID")
	}
}

func TestAppendRejects(t *testing.T) {
	usdt := CashAccount("binance", "USDT")
	capital := CapitalAccount("binance")
	tests := []struct {
		name   string
		mutate func(*Entry)
		want   error
	}{
		{"unbalanced", func(e *Entry) { e.Postings[1].Amount.Value = d("-9999.99999999") }, ErrUnbalanced},
		{"one-sided", func(e *Entry) { e.Postings = e.Postings[:1] }, ErrUnbalanced},
		{"assets never net against each other", func(e *Entry) { e.Postings[1] = post(capital, "USD", "-10000") }, ErrUnbalanced},
		{"cash posting in another asset", func(e *Entry) {
			e.Postings = []Posting{post(usdt, "BTC", "1"), post(capital, "BTC", "-1")}
		}, ErrInvalidEntry},
		{"invalid account", func(e *Entry) { e.Postings[0].Account = Account{Kind: KindCash, Venue: "binance"} }, ErrInvalidAccount},
		{"invalid asset", func(e *Entry) { e.Postings[1].Amount.Asset = "usdt" }, ErrInvalidEntry},
		{"no ID", func(e *Entry) { e.ID = "" }, ErrInvalidEntry},
		{"padded ID", func(e *Entry) { e.ID = " x" }, ErrInvalidEntry},
		{"control character in ID", func(e *Entry) { e.ID = "a\nb" }, ErrInvalidEntry},
		{"long ID", func(e *Entry) { e.ID = strings.Repeat("a", maxIDLength+1) }, ErrInvalidEntry},
		{"no time", func(e *Entry) { e.Time = time.Time{} }, ErrInvalidEntry},
		{"unknown kind", func(e *Entry) { e.Kind = "gift" }, ErrInvalidEntry},
	}
	for _, test := range tests {
		j := NewJournal()
		e := deposit10000()
		test.mutate(&e)
		appended, err := j.Append(e)
		if appended || !errors.Is(err, test.want) {
			t.Errorf("%s: Append = %v, %v; want %v", test.name, appended, err, test.want)
		}
		if j.Len() != 0 || len(j.Balances()) != 0 {
			t.Errorf("%s: a rejected entry changed the journal", test.name)
		}
	}

	var unbalanced *UnbalancedError
	e := deposit10000()
	e.Postings[1].Amount.Value = d("-9999")
	if _, err := NewJournal().Append(e); !errors.As(err, &unbalanced) || unbalanced.Asset != "USDT" || !unbalanced.Sum.Equal(d("1")) {
		t.Errorf("unbalanced error = %v", err)
	}
}

func TestAppendIsIdempotent(t *testing.T) {
	j := NewJournal()
	original := deposit10000()
	if appended, err := j.Append(original); err != nil || !appended {
		t.Fatal(appended, err)
	}

	// The same entry again, with its postings reversed, its time in another
	// zone and a value spelled with trailing zeros, is the same entry.
	replay := deposit10000()
	slices.Reverse(replay.Postings)
	replay.Time = t0.In(time.FixedZone("UTC+8", 8*3600))
	replay.Postings[0].Amount.Value = d("-10000.000")
	if appended, err := j.Append(replay); err != nil || appended {
		t.Errorf("identical replay = %v, %v; want a no-op", appended, err)
	}
	if j.Len() != 1 || !j.Balance(CashAccount("binance", "USDT"), "USDT").Value.Equal(d("10000")) {
		t.Errorf("replay changed the books: %d entries", j.Len())
	}

	// The same ID with different content is an error and changes nothing.
	conflicts := map[string]func(*Entry){
		"different amount": func(e *Entry) {
			e.Postings[0].Amount.Value = d("9999")
			e.Postings[1].Amount.Value = d("-9999")
		},
		"different account": func(e *Entry) {
			e.Postings[0].Account = CashAccount("binance", "USDT")
			e.Postings[1].Account = CapitalAccount("deribit")
		},
		"different time":   func(e *Entry) { e.Time = t0.Add(time.Nanosecond) },
		"different kind":   func(e *Entry) { e.Kind = EntryInterest },
		"different refs":   func(e *Entry) { e.Refs.DecisionID = "other" },
		"different source": func(e *Entry) { e.Source = "other" },
		"no postings":      func(e *Entry) { e.Postings = nil },
	}
	for name, mutate := range conflicts {
		conflict := deposit10000()
		mutate(&conflict)
		if appended, err := j.Append(conflict); appended || !errors.Is(err, ErrConflict) {
			t.Errorf("%s: Append = %v, %v; want ErrConflict", name, appended, err)
		}
	}
	if j.Len() != 1 || !j.Balance(CashAccount("binance", "USDT"), "USDT").Value.Equal(d("10000")) {
		t.Error("a conflicting entry changed the books")
	}
	if first, _ := j.Entry(original.ID); first.Postings[0].Amount.Value.Equal(d("9999")) {
		t.Error("the conflicting entry replaced the first")
	}
}

func TestAppendNormalisesPostings(t *testing.T) {
	j := NewJournal()
	cash := CashAccount("binance", "USDT")
	// Two postings to one account merge, a pair that nets to zero vanishes,
	// and an entry with no postings at all is allowed.
	e := Entry{
		ID: "n1", Time: t0, Kind: EntryTransfer,
		Postings: []Posting{
			post(cash, "USDT", "30"), post(cash, "USDT", "70"), post(CapitalAccount("binance"), "USDT", "-100"),
			post(FeesAccount("binance"), "USDT", "5"), post(FeesAccount("binance"), "USDT", "-5"),
		},
	}
	if appended, err := j.Append(e); err != nil || !appended {
		t.Fatal(appended, err)
	}
	stored, _ := j.Entry("n1")
	// Sorted by account string: capital/binance before cash/binance/USDT.
	if len(stored.Postings) != 2 || stored.Postings[1].Account != cash || !stored.Postings[1].Amount.Value.Equal(d("100")) {
		t.Errorf("stored postings = %+v", stored.Postings)
	}
	empty := Entry{ID: "fill:binance:perp:T9", Time: t0, Kind: EntryTrade}
	if appended, err := j.Append(empty); err != nil || !appended {
		t.Fatalf("empty entry = %v, %v", appended, err)
	}
	if appended, err := j.Append(empty); err != nil || appended {
		t.Errorf("empty entry replay = %v, %v", appended, err)
	}
	// Entries hands out copies.
	got := j.Entries()
	got[0].Postings[0].Amount.Value = d("1")
	got[0].ID = "tampered"
	if again := j.Entries(); again[0].ID != "n1" || !again[0].Postings[0].Amount.Value.Equal(d("-100")) {
		t.Error("mutating a returned entry changed the journal")
	}
	if err := j.Verify(); err != nil {
		t.Error(err)
	}
}

func TestEntryJSONRoundTrip(t *testing.T) {
	e := deposit10000()
	e.Refs = Refs{DecisionID: "dec-1", Instrument: perp}
	e.Source = "transfer|10000 USDT"
	data, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Entry
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("%s: %v", data, err)
	}
	j := NewJournal()
	if _, err := j.Append(e); err != nil {
		t.Fatal(err)
	}
	if appended, err := j.Append(decoded); err != nil || appended {
		t.Errorf("decoded entry should replay as identical: %v, %v\n%s", appended, err, data)
	}
	if !strings.Contains(string(data), `"account":"cash/binance/USDT"`) {
		t.Errorf("accounts should encode as canonical strings: %s", data)
	}
}

func TestJournalIsDeterministic(t *testing.T) {
	build := func() *Journal {
		j := NewJournal()
		rng := rand.New(rand.NewPCG(7, 7))
		for i := range 200 {
			if _, err := j.Append(randomEntry(rng, i)); err != nil {
				t.Fatal(err)
			}
		}
		return j
	}
	a, b := build(), build()
	ja, _ := json.Marshal(a.Balances())
	jb, _ := json.Marshal(b.Balances())
	if string(ja) != string(jb) {
		t.Error("balances differ between identical builds")
	}
	ta, _ := json.Marshal(a.TrialBalance())
	tb, _ := json.Marshal(b.TrialBalance())
	if string(ta) != string(tb) {
		t.Error("trial balances differ between identical builds")
	}
}

// randomEntry returns a balanced entry over a small universe of accounts and
// assets: each asset's postings are random and a closing posting makes the
// asset sum to zero.
func randomEntry(rng *rand.Rand, n int) Entry {
	accounts := []Account{
		CashAccount("binance", "USDT"), CashAccount("binance", "BTC"), CashAccount("deribit", "BTC"),
		FeesAccount("binance"), FeesAccount("deribit"), CapitalAccount("binance"),
		InventoryAccount("binance", spot), RealizedPnLAccount("binance", perp),
		SettlementAccount("deribit", option), LiquidationAccount("binance", perp), InterestAccount("deribit"),
	}
	kinds := []EntryKind{EntryTrade, EntryLiquidation, EntrySettlement, EntryExercise, EntryFee, EntryTransfer, EntryInterest}
	e := Entry{
		ID:   "e" + decimal.FromInt(int64(n)).String(),
		Time: t0.Add(time.Duration(n) * time.Second),
		Kind: kinds[rng.IntN(len(kinds))],
		Refs: Refs{TradeID: "t" + decimal.FromInt(int64(n)).String()},
	}
	for _, asset := range []money.Asset{"USDT", "BTC", "USD"} {
		if rng.IntN(3) == 0 {
			continue
		}
		sum := decimal.Zero
		for range 1 + rng.IntN(4) {
			value := decimal.New(rng.Int64N(2_000_000_001)-1_000_000_000, 8)
			account := accounts[rng.IntN(len(accounts))]
			if account.Kind == KindCash && account.Asset != asset {
				account = CapitalAccount("binance")
			}
			e.Postings = append(e.Postings, Posting{Account: account, Amount: money.New(asset, value)})
			sum = sum.Add(value)
		}
		closing := InventoryAccount("binance", spot)
		e.Postings = append(e.Postings, Posting{Account: closing, Amount: money.New(asset, sum.Neg())})
	}
	rng.Shuffle(len(e.Postings), func(i, j int) { e.Postings[i], e.Postings[j] = e.Postings[j], e.Postings[i] })
	return e
}

// TestRandomBalancedEntries appends random balanced entries and checks, after
// every one, that the books equal an independent model, the trial balance
// nets to zero, a replay is a no-op, and a conflicting replay is an error.
func TestRandomBalancedEntries(t *testing.T) {
	for seed := uint64(1); seed <= 5; seed++ {
		rng := rand.New(rand.NewPCG(seed, seed*977))
		j := NewJournal()
		model := make(map[balanceKey]*big.Rat)
		var booked []Entry
		for n := range 300 {
			e := randomEntry(rng, n)
			appended, err := j.Append(e)
			if err != nil || !appended {
				t.Fatalf("seed %d entry %d: Append = %v, %v", seed, n, appended, err)
			}
			booked = append(booked, e)
			for _, p := range e.Postings {
				k := balanceKey{p.Account, p.Amount.Asset}
				if model[k] == nil {
					model[k] = new(big.Rat)
				}
				model[k].Add(model[k], p.Amount.Value.Rat())
			}
			// Replay a random earlier entry, shuffled.
			earlier := booked[rng.IntN(len(booked))]
			shuffled := earlier
			shuffled.Postings = slices.Clone(earlier.Postings)
			rng.Shuffle(len(shuffled.Postings), func(a, b int) {
				shuffled.Postings[a], shuffled.Postings[b] = shuffled.Postings[b], shuffled.Postings[a]
			})
			if again, err := j.Append(shuffled); err != nil || again {
				t.Fatalf("seed %d: replay of %s = %v, %v", seed, earlier.ID, again, err)
			}
			if len(earlier.Postings) > 0 {
				altered := earlier
				altered.Postings = slices.Clone(earlier.Postings)
				altered.Postings[0].Amount.Value = altered.Postings[0].Amount.Value.Add(d("0.00000001"))
				if _, err := j.Append(altered); !errors.Is(err, ErrUnbalanced) && !errors.Is(err, ErrConflict) {
					t.Fatalf("seed %d: altered replay of %s = %v", seed, earlier.ID, err)
				}
			}
			for _, line := range j.TrialBalance() {
				if !line.Net().IsZero() {
					t.Fatalf("seed %d entry %d: trial balance in %s off by %s", seed, n, line.Asset, line.Net())
				}
			}
		}
		if j.Len() != len(booked) {
			t.Fatalf("seed %d: %d entries, booked %d", seed, j.Len(), len(booked))
		}
		for k, want := range model {
			if got := j.Balance(k.account, k.asset).Value.Rat(); got.Cmp(want) != 0 {
				t.Fatalf("seed %d: Balance(%s, %s) = %s, model %s", seed, k.account, k.asset, got.FloatString(8), want.FloatString(8))
			}
		}
		if err := j.Verify(); err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		for i, e := range j.Entries() {
			if e.ID != booked[i].ID {
				t.Fatalf("seed %d: entry %d is %s, appended %s", seed, i, e.ID, booked[i].ID)
			}
		}
	}
}

func TestVerifyDetectsCorruption(t *testing.T) {
	j := NewJournal()
	if _, err := j.Append(deposit10000()); err != nil {
		t.Fatal(err)
	}
	if err := j.Verify(); err != nil {
		t.Fatal(err)
	}
	// Tamper with the running balances behind the journal's back.
	j.balances[balanceKey{CashAccount("binance", "USDT"), "USDT"}] = d("10001")
	if err := j.Verify(); err == nil {
		t.Error("Verify missed a balance that does not match its postings")
	}
	delete(j.balances, balanceKey{CashAccount("binance", "USDT"), "USDT"})
	if err := j.Verify(); err == nil {
		t.Error("Verify missed a missing balance")
	}
	j.balances[balanceKey{CashAccount("binance", "USDT"), "USDT"}] = d("10000")
	j.balances[balanceKey{CashAccount("binance", "BTC"), "BTC"}] = d("1")
	if err := j.Verify(); err == nil {
		t.Error("Verify missed a balance with no postings")
	}
	// An entry that was stored unbalanced.
	k := NewJournal()
	k.entries = append(k.entries, Entry{ID: "x", Postings: []Posting{post(FeesAccount("binance"), "USDT", "1")}})
	if err := k.Verify(); !errors.Is(err, ErrUnbalanced) {
		t.Errorf("Verify of an unbalanced entry = %v", err)
	}
}

func TestErrorsAndKinds(t *testing.T) {
	_, err := NewJournal().Append(Entry{ID: "u", Time: t0, Kind: EntryFee, Postings: []Posting{post(FeesAccount("binance"), "USDT", "0.5")}})
	if err == nil || err.Error() != `ledger: entry does not balance: entry "u" is off by 0.5 USDT` {
		t.Errorf("error text = %v", err)
	}
	for _, kind := range allKinds() {
		if !kind.Valid() {
			t.Errorf("%s should be valid", kind)
		}
	}
	if AccountKind("bank").Valid() || EntryKind("gift").Valid() {
		t.Error("undefined kinds should be invalid")
	}
	var account Account
	if err := account.UnmarshalText([]byte("nonsense")); !errors.Is(err, ErrInvalidAccount) {
		t.Errorf("UnmarshalText = %v", err)
	}
	long := strings.Repeat("x", 100)
	if _, err := ParseAccount(long); !errors.Is(err, ErrInvalidAccount) || len(err.Error()) > 200 {
		t.Errorf("long input should be clipped in the error: %v", err)
	}
}

func TestVerifyReportsTheSameMismatchEveryTime(t *testing.T) {
	j := NewJournal()
	if _, err := j.Append(deposit10000()); err != nil {
		t.Fatal(err)
	}
	// Corrupt two balances; the sorted-first one must always be reported.
	j.balances[balanceKey{CashAccount("binance", "USDT"), "USDT"}] = d("1")
	j.balances[balanceKey{CapitalAccount("binance"), "USDT"}] = d("2")
	first := j.Verify()
	if first == nil || !strings.Contains(first.Error(), "capital/binance") {
		t.Fatalf("Verify = %v, want the capital account (sorted first)", first)
	}
	for range 50 {
		if again := j.Verify(); again == nil || again.Error() != first.Error() {
			t.Fatalf("Verify is not stable: %v then %v", first, again)
		}
	}
}
