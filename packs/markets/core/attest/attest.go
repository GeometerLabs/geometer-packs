// From dedun/core/attest/attest.go, 5 Dec 2026; changes: module path renamed.

// Package attest makes a trading record that an outsider can verify: every
// fill and cash flow the venue reported, hash-chained in order, with signed
// checkpoints whose digests are anchored publicly.
//
// Invariants:
//   - An entry's hash commits to its sequence number, the previous entry's
//     hash, when the attestor recorded it and the canonical encoding of what
//     the venue reported. Changing, removing, reordering or inserting any
//     entry breaks every later hash.
//   - Checkpoint periods are in recording time, which never goes backwards
//     along the chain. A report the venue delivers late (a fill reported
//     after its day's checkpoint) is recorded when it arrives, keeping the
//     venue's own times in the report, so a late report never blocks the
//     next checkpoint.
//   - A chain records one mode (live or paper) for one account. Paper
//     results can never be passed off as live ones, because the mode is part
//     of the genesis hash and of every checkpoint.
//   - Checkpoints are signed with Ed25519 over a canonical statement of the
//     chain head and the period it covers. Signing is deterministic, so the
//     package needs no randomness; keys are generated elsewhere.
//   - Verification needs only the entries, the checkpoints and the public
//     key, and reports the first point where the record stops being
//     consistent.
//
// Shared primitive: see github.com/GeometerLabs/geometer-sdk/go/geoattest for the
// canonical cross-domain Ed25519 hash-chain primitive. This domain-owned package
// preserves markets pure-core zero-dependency isolation and exported API stability.
package attest

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/order"
)

// Version names the hashing and statement format. It is part of every hash,
// so a future format can never be confused with this one.
const Version = "dedun-attest/1"

// Mode is whether a chain records real money or testnet trading.
type Mode string

// Modes.
const (
	Live  Mode = "live"
	Paper Mode = "paper"
)

// Errors verification reports, each wrapped with the entry or checkpoint
// where it was found.
var (
	ErrInvalid         = errors.New("attest: invalid record")
	ErrBrokenChain     = errors.New("attest: broken chain")
	ErrBadSignature    = errors.New("attest: bad signature")
	ErrCheckpointGap   = errors.New("attest: checkpoints do not cover the chain contiguously")
	ErrHeadMismatch    = errors.New("attest: checkpoint head does not match the chain")
	ErrUnknownKey      = errors.New("attest: checkpoint signed by an unknown key")
	ErrDuplicateReport = errors.New("attest: venue report recorded twice")
)

// Chain identifies one record: an account at a venue, in one mode.
type Chain struct {
	ID      string `json:"id"`
	Venue   string `json:"venue"`
	Account string `json:"account"`
	Mode    Mode   `json:"mode"`
}

// Validate checks the chain's identity.
func (c Chain) Validate() error {
	if c.ID == "" || c.Venue == "" || c.Account == "" {
		return fmt.Errorf("%w: chain needs an ID, venue and account", ErrInvalid)
	}
	if c.Mode != Live && c.Mode != Paper {
		return fmt.Errorf("%w: chain mode %q is neither live nor paper", ErrInvalid, c.Mode)
	}
	return nil
}

// Genesis is the hash every chain starts from. It commits to the chain's
// identity and mode.
func (c Chain) Genesis() Hash {
	return digest("genesis", mustJSON(c))
}

// Hash is a SHA-256 digest, written as lower-case hex.
type Hash [sha256.Size]byte

func (h Hash) String() string { return hex.EncodeToString(h[:]) }

// MarshalText writes the hash as hex.
func (h Hash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText reads a hex hash.
func (h *Hash) UnmarshalText(text []byte) error {
	b, err := hex.DecodeString(string(text))
	if err != nil || len(b) != sha256.Size {
		return fmt.Errorf("%w: hash %q is not 64 hex digits", ErrInvalid, text)
	}
	copy(h[:], b)
	return nil
}

// Report is what the venue said: exactly one of a fill or a cash flow.
type Report struct {
	Fill     *order.Fill       `json:"fill,omitempty"`
	CashFlow *account.CashFlow `json:"cash_flow,omitempty"`
}

// key identifies the venue report so it is recorded once.
func (r Report) key() (string, error) {
	switch {
	case r.Fill != nil && r.CashFlow == nil:
		if r.Fill.TradeID == "" {
			return "", fmt.Errorf("%w: a fill needs the venue's trade ID", ErrInvalid)
		}
		return "fill/" + string(r.Fill.Instrument) + "/" + r.Fill.TradeID, nil
	case r.CashFlow != nil && r.Fill == nil:
		if r.CashFlow.ID == "" {
			return "", fmt.Errorf("%w: a cash flow needs the venue's ID", ErrInvalid)
		}
		return "cash/" + r.CashFlow.ID, nil
	}
	return "", fmt.Errorf("%w: a report holds exactly one fill or cash flow", ErrInvalid)
}

// Entry is one link of the chain.
type Entry struct {
	Seq  uint64 `json:"seq"`
	Prev Hash   `json:"prev"`
	// Recorded is when the attestor recorded the report, in UTC.
	Recorded time.Time `json:"recorded"`
	Report   Report    `json:"report"`
	Hash     Hash      `json:"hash"`
}

// entryHash commits to the sequence, the previous hash, the recording time
// and the report.
func entryHash(seq uint64, prev Hash, recorded time.Time, report Report) Hash {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], seq)
	stamp, err := recorded.UTC().MarshalText()
	if err != nil {
		panic(err)
	}
	return digest("entry", buf[:], prev[:], stamp, mustJSON(normalise(report)))
}

// normalise puts the report's times in UTC so the encoding does not depend
// on the zone a caller happened to use.
func normalise(r Report) Report {
	if r.Fill != nil {
		f := *r.Fill
		f.Exchange, f.Received = f.Exchange.UTC(), f.Received.UTC()
		r.Fill = &f
	}
	if r.CashFlow != nil {
		c := *r.CashFlow
		c.Exchange, c.Received = c.Exchange.UTC(), c.Received.UTC()
		r.CashFlow = &c
	}
	return r
}

// Recorder appends reports to a chain. It is not safe for concurrent use;
// the attestor service serialises appends.
type Recorder struct {
	chain Chain
	head  Hash
	seq   uint64
	seen  map[string]bool
	// lastRecorded is the latest entry's recording time.
	lastRecorded time.Time
	// pending counts the entries appended since the last checkpoint and the
	// span of their recording times, which the next checkpoint must cover.
	pending                  uint64
	pendingFrom, pendingLast time.Time
}

// NewRecorder starts a chain from its history (empty for a new chain): it
// verifies the history's links, rebuilds the head and the set of recorded
// venue reports (so a redelivered message is never recorded twice), and
// counts the entries after checkpointedThrough, the last sequence number a
// signed checkpoint covers, as the span the next checkpoint must cover.
func NewRecorder(chain Chain, history []Entry, checkpointedThrough uint64) (*Recorder, error) {
	if err := chain.Validate(); err != nil {
		return nil, err
	}
	heads, err := verifyEntries(chain, history)
	if err != nil {
		return nil, err
	}
	if checkpointedThrough > uint64(len(history)) {
		return nil, fmt.Errorf("%w: checkpoints cover entry %d but the history has %d", ErrCheckpointGap, checkpointedThrough, len(history))
	}
	r := &Recorder{chain: chain, head: heads[len(history)], seq: uint64(len(history)), seen: map[string]bool{}}
	for _, e := range history {
		key, _ := e.Report.key()
		r.seen[key] = true
		r.lastRecorded = e.Recorded
		if e.Seq > checkpointedThrough {
			r.notePending(e.Recorded)
		}
	}
	return r, nil
}

func (r *Recorder) notePending(t time.Time) {
	if r.pending == 0 || t.Before(r.pendingFrom) {
		r.pendingFrom = t
	}
	if r.pending == 0 || t.After(r.pendingLast) {
		r.pendingLast = t
	}
	r.pending++
}

// Append records one venue report, recorded at the given time, and returns
// its entry. Recording times must not go backwards. A report already
// recorded returns ErrDuplicateReport and leaves the chain unchanged.
func (r *Recorder) Append(report Report, recorded time.Time) (Entry, error) {
	key, err := report.key()
	if err != nil {
		return Entry{}, err
	}
	if r.seen[key] {
		return Entry{}, fmt.Errorf("%w: %s", ErrDuplicateReport, key)
	}
	if recorded.IsZero() || recorded.Before(r.lastRecorded) {
		return Entry{}, fmt.Errorf("%w: recorded at %s, before the previous entry at %s", ErrInvalid,
			recorded.UTC().Format(time.RFC3339Nano), r.lastRecorded.UTC().Format(time.RFC3339Nano))
	}
	entry := Entry{Seq: r.seq + 1, Prev: r.head, Recorded: recorded.UTC(), Report: normalise(report)}
	entry.Hash = entryHash(entry.Seq, entry.Prev, entry.Recorded, entry.Report)
	r.seq, r.head, r.seen[key], r.lastRecorded = entry.Seq, entry.Hash, true, entry.Recorded
	r.notePending(entry.Recorded)
	return entry, nil
}

// Head returns the latest sequence number and hash.
func (r *Recorder) Head() (uint64, Hash) { return r.seq, r.head }

// Statement is what a checkpoint signs: the chain, the period it covers and
// the head at its end.
type Statement struct {
	Version string `json:"version"`
	Chain   Chain  `json:"chain"`
	// From and To bound the period, [From, To), in UTC.
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
	// FirstSeq and LastSeq are the entries the period added; an empty period
	// has FirstSeq = LastSeq + 1.
	FirstSeq uint64 `json:"first_seq"`
	LastSeq  uint64 `json:"last_seq"`
	Head     Hash   `json:"head"`
	// Previous is the digest of the previous checkpoint's statement, or the
	// chain's genesis hash for the first one, so checkpoints chain too.
	Previous Hash `json:"previous"`
}

// Digest is the statement's hash: what is signed and what is anchored.
func (s Statement) Digest() Hash { return digest("statement", mustJSON(s)) }

// Checkpoint is a signed statement and, once anchored, the anchor receipt.
type Checkpoint struct {
	Statement Statement `json:"statement"`
	// KeyID identifies the signing key: the hex SHA-256 of the public key.
	KeyID     string `json:"key_id"`
	Signature []byte `json:"signature"`
	// Anchors are receipts from public timestamping services for the
	// statement's digest, which commits to the chain head. Verify checks
	// that each receipt recomputes to its commitments (see CheckAnchor);
	// whether a commitment is on the public chain is for the reader to
	// confirm against a block header.
	Anchors []Anchor `json:"anchors,omitempty"`
}

// Anchor is a receipt from a public timestamping service. For
// ServiceOpenTimestamps the receipt is an OpenTimestamps detached proof.
type Anchor struct {
	Service string `json:"service"`
	Digest  Hash   `json:"digest"`
	Receipt []byte `json:"receipt"`
}

// KeyID returns the identifier of a public key.
func KeyID(public ed25519.PublicKey) string {
	sum := sha256.Sum256(public)
	return hex.EncodeToString(sum[:])
}

// Sign makes a checkpoint for the period [from, to) ending at the recorder's
// head, continuing from the previous checkpoint (nil for the first).
func Sign(r *Recorder, previous *Checkpoint, from, to time.Time, key ed25519.PrivateKey) (Checkpoint, error) {
	if !to.After(from) {
		return Checkpoint{}, fmt.Errorf("%w: checkpoint period must end after it starts", ErrInvalid)
	}
	statement := Statement{Version: Version, Chain: r.chain, From: from.UTC(), To: to.UTC(), FirstSeq: 1, LastSeq: r.seq, Head: r.head, Previous: r.chain.Genesis()}
	if previous != nil {
		if !previous.Statement.To.Equal(statement.From) {
			return Checkpoint{}, fmt.Errorf("%w: period starts at %s but the previous one ended at %s", ErrCheckpointGap, statement.From, previous.Statement.To)
		}
		statement.FirstSeq = previous.Statement.LastSeq + 1
		statement.Previous = previous.Statement.Digest()
	}
	if statement.LastSeq-(statement.FirstSeq-1) != r.pending {
		return Checkpoint{}, fmt.Errorf("%w: the recorder holds %d entries since its last checkpoint, but the previous checkpoint ends at entry %d of %d", ErrCheckpointGap, r.pending, statement.FirstSeq-1, r.seq)
	}
	if r.pending > 0 && (r.pendingFrom.Before(statement.From) || !r.pendingLast.Before(statement.To)) {
		return Checkpoint{}, fmt.Errorf("%w: entries since the last checkpoint were recorded from %s to %s, outside [%s, %s)", ErrInvalid,
			r.pendingFrom.Format(time.RFC3339Nano), r.pendingLast.Format(time.RFC3339Nano), statement.From.Format(time.RFC3339), statement.To.Format(time.RFC3339))
	}
	d := statement.Digest()
	r.pending = 0
	return Checkpoint{Statement: statement, KeyID: KeyID(key.Public().(ed25519.PublicKey)), Signature: ed25519.Sign(key, d[:])}, nil
}

// Verify checks a whole record: every entry's link and hash, that no venue
// report appears twice, and that the checkpoints chain to each other, cover
// the entries contiguously, match the chain's head at each end, are signed by
// a known key, and that every anchor commits to its statement. keys maps key
// IDs to public keys.
func Verify(chain Chain, entries []Entry, checkpoints []Checkpoint, keys map[string]ed25519.PublicKey) error {
	if err := chain.Validate(); err != nil {
		return err
	}
	heads, err := verifyEntries(chain, entries)
	if err != nil {
		return err
	}
	previous := chain.Genesis()
	var next uint64 = 1
	var end time.Time
	for i, c := range checkpoints {
		s := c.Statement
		where := fmt.Sprintf("checkpoint %d", i+1)
		if s.Version != Version || s.Chain != chain {
			return fmt.Errorf("%w: %s belongs to another chain or format", ErrInvalid, where)
		}
		if s.Previous != previous {
			return fmt.Errorf("%w: %s does not follow the one before it", ErrCheckpointGap, where)
		}
		if i > 0 && !s.From.Equal(end) {
			return fmt.Errorf("%w: %s starts at %s, not %s", ErrCheckpointGap, where, s.From, end)
		}
		if s.FirstSeq != next || s.LastSeq+1 < s.FirstSeq || s.LastSeq > uint64(len(entries)) {
			return fmt.Errorf("%w: %s covers entries %d to %d, expected to start at %d", ErrCheckpointGap, where, s.FirstSeq, s.LastSeq, next)
		}
		if heads[s.LastSeq] != s.Head {
			return fmt.Errorf("%w: %s claims head %s at entry %d", ErrHeadMismatch, where, s.Head, s.LastSeq)
		}
		for seq := s.FirstSeq; seq <= s.LastSeq; seq++ {
			at := entries[seq-1].Recorded
			if at.Before(s.From) || !at.Before(s.To) {
				return fmt.Errorf("%w: entry %d at %s lies outside %s's period", ErrInvalid, seq, at.Format(time.RFC3339Nano), where)
			}
		}
		public, ok := keys[c.KeyID]
		if !ok {
			return fmt.Errorf("%w: %s, key %s", ErrUnknownKey, where, c.KeyID)
		}
		d := s.Digest()
		if !ed25519.Verify(public, d[:], c.Signature) {
			return fmt.Errorf("%w: %s", ErrBadSignature, where)
		}
		for _, a := range c.Anchors {
			if a.Digest != d {
				return fmt.Errorf("%w: %s has a %s anchor for another statement", ErrInvalid, where, a.Service)
			}
			if _, err := CheckAnchor(a, d, nil); err != nil {
				return fmt.Errorf("%s: %w", where, err)
			}
		}
		previous, next, end = d, s.LastSeq+1, s.To
	}
	return nil
}

// verifyEntries checks every entry's sequence, link, uniqueness and hash,
// and returns the chain head after each entry (heads[0] is the genesis).
func verifyEntries(chain Chain, entries []Entry) ([]Hash, error) {
	heads := make([]Hash, len(entries)+1)
	heads[0] = chain.Genesis()
	seen := map[string]bool{}
	for i, e := range entries {
		seq := uint64(i + 1)
		if e.Seq != seq {
			return nil, fmt.Errorf("%w: entry %d has sequence %d", ErrBrokenChain, seq, e.Seq)
		}
		if e.Prev != heads[i] {
			return nil, fmt.Errorf("%w: entry %d does not follow entry %d", ErrBrokenChain, seq, i)
		}
		key, err := e.Report.key()
		if err != nil {
			return nil, fmt.Errorf("entry %d: %w", seq, err)
		}
		if seen[key] {
			return nil, fmt.Errorf("entry %d: %w: %s", seq, ErrDuplicateReport, key)
		}
		seen[key] = true
		if e.Recorded.IsZero() || (i > 0 && e.Recorded.Before(entries[i-1].Recorded)) {
			return nil, fmt.Errorf("%w: entry %d is recorded before entry %d", ErrInvalid, seq, i)
		}
		if want := entryHash(e.Seq, e.Prev, e.Recorded, e.Report); e.Hash != want {
			return nil, fmt.Errorf("%w: entry %d's content does not match its hash", ErrBrokenChain, seq)
		}
		heads[i+1] = e.Hash
	}
	return heads, nil
}

// digest hashes a domain label and parts under the format version, so a
// hash of one kind can never be presented as another.
func digest(label string, parts ...[]byte) Hash {
	h := sha256.New()
	h.Write([]byte(Version))
	h.Write([]byte{0})
	h.Write([]byte(label))
	for _, p := range parts {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		h.Write(n[:])
		h.Write(p)
	}
	var out Hash
	h.Sum(out[:0])
	return out
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
