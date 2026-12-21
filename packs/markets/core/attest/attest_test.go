// From dedun/core/attest/attest_test.go, 5 Dec 2026; changes: module path renamed; replaced account.Funding cash flows with account.Settlement in tests.

package attest

import (
	"crypto/ed25519"
	"errors"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

var (
	chain   = Chain{ID: "binance-sub-f1", Venue: "binance", Account: "sub-f1", Mode: Paper}
	day1    = time.Date(2026, 10, 13, 0, 0, 0, 0, time.UTC)
	day2    = day1.Add(24 * time.Hour)
	day3    = day2.Add(24 * time.Hour)
	signer  = ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize))
	keys    = map[string]ed25519.PublicKey{KeyID(signer.Public().(ed25519.PublicKey)): signer.Public().(ed25519.PublicKey)}
	perpID  = instrument.ID("binance:perpetual:BTC-USDT:USDT")
	feeUSDT = money.New("USDT", decimal.MustParse("0.0650001"))
)

func fill(id string, at time.Time) Report {
	return Report{Fill: &order.Fill{ClientID: "d1-0", VenueOrderID: "v" + id, TradeID: id, Instrument: perpID, Side: order.Buy,
		Price: decimal.MustParse("65000.1"), Size: decimal.MustParse("0.002"), Fee: feeUSDT, Liquidity: order.Taker, Exchange: at, Received: at.Add(time.Millisecond)}}
}

func settlement(id string, at time.Time) Report {
	return Report{CashFlow: &account.CashFlow{ID: id, Kind: account.Settlement, Instrument: perpID, Amount: money.New("USDT", decimal.MustParse("-0.013")), Exchange: at, Received: at}}
}

func venueTime(r Report) time.Time {
	if r.Fill != nil {
		return r.Fill.Exchange
	}
	return r.CashFlow.Exchange
}

// record builds a two-day record with a checkpoint per day.
func record(t *testing.T) ([]Entry, []Checkpoint) {
	t.Helper()
	r, err := NewRecorder(chain, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var entries []Entry
	add := func(rep Report) {
		e, err := r.Append(rep, venueTime(rep).Add(time.Second))
		if err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	add(fill("1", day1.Add(time.Hour)))
	add(settlement("f-1", day1.Add(8*time.Hour)))
	first, err := Sign(r, nil, day1, day2, signer)
	if err != nil {
		t.Fatal(err)
	}
	add(fill("2", day2.Add(time.Hour)))
	second, err := Sign(r, &first, day2, day3, signer)
	if err != nil {
		t.Fatal(err)
	}
	return entries, []Checkpoint{first, second}
}

func TestRecordVerifies(t *testing.T) {
	entries, checkpoints := record(t)
	if err := Verify(chain, entries, checkpoints, keys); err != nil {
		t.Fatal(err)
	}
	if checkpoints[0].Statement.LastSeq != 2 || checkpoints[1].Statement.FirstSeq != 3 || checkpoints[1].Statement.Previous != checkpoints[0].Statement.Digest() {
		t.Errorf("checkpoints = %+v", checkpoints)
	}
}

// TestFormatIsStable pins the genesis hash: changing the hashing format
// without changing Version would make old records unverifiable.
func TestFormatIsStable(t *testing.T) {
	const want = "e1a904304a41c88a7c8d0e6817951264ee98f1d725cbe2ce8b8374da74df5aaf"
	got := chain.Genesis().String()
	if got != want {
		t.Fatalf("genesis = %s, want %s; a format change needs a new Version", got, want)
	}
	again := Chain{ID: chain.ID, Venue: chain.Venue, Account: chain.Account, Mode: Paper}.Genesis().String()
	if got != again {
		t.Error("genesis must depend only on the chain's fields")
	}
	live := chain
	live.Mode = Live
	if live.Genesis() == chain.Genesis() {
		t.Error("live and paper chains must not share a genesis")
	}
}

func TestTamperingIsDetected(t *testing.T) {
	tests := map[string]struct {
		mutate func([]Entry, []Checkpoint) ([]Entry, []Checkpoint)
		want   error
	}{
		"changed price": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			f := *e[0].Report.Fill
			f.Price = decimal.MustParse("65000.2")
			e[0].Report.Fill = &f
			return e, c
		}, ErrBrokenChain},
		"removed entry": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			return append(e[:1:1], e[2:]...), c
		}, ErrBrokenChain},
		"reordered entries": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			e[0], e[1] = e[1], e[0]
			return e, c
		}, ErrBrokenChain},
		"forged signature": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			c[1].Signature = append([]byte(nil), c[1].Signature...)
			c[1].Signature[0] ^= 1
			return e, c
		}, ErrBadSignature},
		"unknown key": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			c[0].KeyID = "other"
			return e, c
		}, ErrUnknownKey},
		"dropped checkpoint": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			return e, c[1:]
		}, ErrCheckpointGap},
		"anchor for another statement": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			c[0].Anchors = []Anchor{{Service: "timestamp", Digest: c[1].Statement.Digest()}}
			return e, c
		}, ErrInvalid},
		"truncated after a checkpoint": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			return e[:2], c
		}, ErrCheckpointGap},
		"moved recording time": {func(e []Entry, c []Checkpoint) ([]Entry, []Checkpoint) {
			e[2].Recorded = day1.Add(23 * time.Hour)
			return e, c
		}, ErrBrokenChain},
	}
	for name, test := range tests {
		entries, checkpoints := record(t)
		entries, checkpoints = test.mutate(entries, checkpoints)
		if err := Verify(chain, entries, checkpoints, keys); !errors.Is(err, test.want) {
			t.Errorf("%s: Verify() = %v, want %v", name, err, test.want)
		}
	}
	entries, checkpoints := record(t)
	live := chain
	live.Mode = Live
	if err := Verify(live, entries, checkpoints, keys); err == nil {
		t.Error("a paper record must not verify as live")
	}
}

func TestRecorderRules(t *testing.T) {
	r, err := NewRecorder(chain, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(fill("1", day1), day1); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Append(fill("1", day1), day1); !errors.Is(err, ErrDuplicateReport) {
		t.Errorf("a redelivered fill must not be recorded twice: %v", err)
	}
	if seq, _ := r.Head(); seq != 1 {
		t.Errorf("a refused report changed the chain: seq %d", seq)
	}
	for name, bad := range map[string]Report{
		"empty":           {},
		"both":            {Fill: fill("2", day1).Fill, CashFlow: settlement("f", day1).CashFlow},
		"fill without id": {Fill: &order.Fill{Instrument: perpID}},
		"flow without id": {CashFlow: &account.CashFlow{Kind: account.Settlement}},
	} {
		if _, err := r.Append(bad, day1); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := r.Append(fill("3", day1), day1.Add(-time.Second)); !errors.Is(err, ErrInvalid) {
		t.Errorf("recording time must not go backwards: %v", err)
	}
	if _, err := r.Append(fill("3", day1), time.Time{}); !errors.Is(err, ErrInvalid) {
		t.Errorf("an entry needs a recording time: %v", err)
	}
	if _, err := Sign(r, nil, day1, day1, signer); !errors.Is(err, ErrInvalid) {
		t.Errorf("an empty period: %v", err)
	}
	if _, err := Sign(r, nil, day2, day3, signer); !errors.Is(err, ErrInvalid) {
		t.Errorf("a period that ends before an entry it covers is refused: %v", err)
	}

	// Continuing a chain from its last entry carries on the same hashes.
	entries, _ := record(t)
	resumed, err := NewRecorder(chain, entries[:2], 2)
	if err != nil {
		t.Fatal(err)
	}
	e, err := resumed.Append(fill("2", day2.Add(time.Hour)), day2.Add(time.Hour+time.Second))
	if err != nil || e.Hash != entries[2].Hash {
		t.Errorf("a resumed recorder must continue the chain exactly: %v", err)
	}
	if _, err := resumed.Append(settlement("f-1", day2), day2.Add(2*time.Hour)); !errors.Is(err, ErrDuplicateReport) {
		t.Errorf("reports recorded before the restart must stay deduplicated: %v", err)
	}
	// A restart in the middle of a day still signs that day's checkpoint.
	_, checkpoints := record(t)
	midday, err := NewRecorder(chain, entries[:3], 2)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := Sign(midday, &checkpoints[0], day2, day3, signer); err != nil || again.Statement.Head != checkpoints[1].Statement.Head {
		t.Errorf("signing after a restart: %v", err)
	}
	broken := append([]Entry(nil), entries...)
	broken[1].Hash[0] ^= 1
	if _, err := NewRecorder(chain, broken, 0); !errors.Is(err, ErrBrokenChain) {
		t.Errorf("a damaged history must not be resumed: %v", err)
	}
	if _, err := NewRecorder(Chain{ID: "x", Venue: "v", Account: "a", Mode: "demo"}, nil, 0); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown mode: %v", err)
	}
}

func TestTimeZonesDoNotChangeHashes(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	a, _ := NewRecorder(chain, nil, 0)
	b, _ := NewRecorder(chain, nil, 0)
	ea, _ := a.Append(fill("1", day1), day1)
	eb, _ := b.Append(fill("1", day1.In(ist)), day1.In(ist))
	if ea.Hash != eb.Hash {
		t.Error("the same report in another time zone must hash the same")
	}
}

func TestLateVenueReportsGoIntoTheNextCheckpoint(t *testing.T) {
	r, err := NewRecorder(chain, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var entries []Entry
	e, err := r.Append(fill("1", day1.Add(time.Hour)), day1.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, e)
	first, err := Sign(r, nil, day1, day2, signer)
	if err != nil {
		t.Fatal(err)
	}
	// The venue delivers a day-one funding payment after day one was signed.
	// It is recorded on day two with its own time intact, and day two still
	// signs.
	late := settlement("f-late", day1.Add(16*time.Hour))
	e, err = r.Append(late, day2.Add(10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	entries = append(entries, e)
	second, err := Sign(r, &first, day2, day3, signer)
	if err != nil {
		t.Fatalf("a late report must not block the next checkpoint: %v", err)
	}
	if err := Verify(chain, entries, []Checkpoint{first, second}, keys); err != nil {
		t.Fatal(err)
	}
	if !entries[1].Report.CashFlow.Exchange.Equal(day1.Add(16 * time.Hour)) {
		t.Error("the venue's own time must be kept in the report")
	}
}
