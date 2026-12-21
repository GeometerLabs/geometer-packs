// From dedun/core/attest/anchor.go, 5 Dec 2026; changes: module path renamed.

package attest

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/GeometerLabs/markets/core/attest/opentimestamps"
)

// ServiceOpenTimestamps names anchors whose receipt is an OpenTimestamps
// detached proof (the file the reference `ots` tool reads).
const ServiceOpenTimestamps = "opentimestamps"

// ErrBadAnchor is returned for an anchor whose receipt does not commit to
// the statement it is attached to.
var ErrBadAnchor = errors.New("attest: anchor receipt does not commit to the statement")

// AnchorState is how far an anchor has got.
type AnchorState string

// States.
const (
	// AnchorPending: a calendar has promised to publish the commitment and
	// the receipt has not been upgraded yet.
	AnchorPending AnchorState = "pending"
	// AnchorAttested: the receipt names a block that holds the commitment.
	AnchorAttested AnchorState = "attested"
	// AnchorUnchecked: a service this package has no reader for; only the
	// digest was compared.
	AnchorUnchecked AnchorState = "unchecked"
)

// AnchorStatus is what checking one anchor found.
type AnchorStatus struct {
	Service string      `json:"service"`
	State   AnchorState `json:"state"`
	// Calendars lists the calendars a pending receipt waits on.
	Calendars []string `json:"calendars,omitempty"`
	// Blocks lists the Bitcoin blocks that attest the receipt.
	Blocks []uint64 `json:"blocks,omitempty"`
	// HeaderChecked is true when every block above was checked against a
	// header the caller supplied; otherwise the blocks are only reported.
	HeaderChecked bool `json:"header_checked"`
	// Summary is a line for people: "pending at X" or "attested in block N,
	// header not checked".
	Summary string `json:"summary"`
}

// CheckAnchor checks that an anchor's receipt recomputes from the digest
// to its commitments, and reports what it attests. headers maps a block
// height to its 80-byte header; a block with a header supplied has its
// merkle root compared with the commitment, a block without one is only
// reported. Nothing here asks the network or the chain whether a header
// is real: that is for whoever supplies it.
func CheckAnchor(a Anchor, statement Hash, headers map[uint64][]byte) (AnchorStatus, error) {
	if a.Digest != statement {
		return AnchorStatus{}, fmt.Errorf("%w: %s anchor is for another statement", ErrBadAnchor, a.Service)
	}
	if a.Service != ServiceOpenTimestamps {
		return AnchorStatus{Service: a.Service, State: AnchorUnchecked, Summary: "no reader for service " + a.Service + "; digest matches"}, nil
	}
	proof, err := opentimestamps.ParseProof(a.Receipt)
	if err != nil {
		return AnchorStatus{}, fmt.Errorf("%w: %v", ErrBadAnchor, err)
	}
	commitments, err := proof.Check(statement)
	if err != nil {
		return AnchorStatus{}, fmt.Errorf("%w: %v", ErrBadAnchor, err)
	}
	st := AnchorStatus{Service: a.Service, State: AnchorPending}
	checked, unchecked := 0, 0
	for _, c := range commitments {
		switch c.Attestation.Kind {
		case opentimestamps.Pending:
			st.Calendars = append(st.Calendars, c.Attestation.Calendar)
		case opentimestamps.Bitcoin:
			st.State = AnchorAttested
			st.Blocks = append(st.Blocks, c.Attestation.Height)
			header, ok := headers[c.Attestation.Height]
			if !ok {
				unchecked++
				continue
			}
			root, err := opentimestamps.BlockMerkleRoot(header)
			if err != nil {
				return AnchorStatus{}, fmt.Errorf("%w: block %d: %v", ErrBadAnchor, c.Attestation.Height, err)
			}
			if !bytes.Equal(root, c.Message) {
				return AnchorStatus{}, fmt.Errorf("%w: the receipt's commitment is not the merkle root of the block %d header supplied", ErrBadAnchor, c.Attestation.Height)
			}
			checked++
		default:
			st.State = AnchorAttested
		}
	}
	sort.Strings(st.Calendars)
	sort.Slice(st.Blocks, func(i, j int) bool { return st.Blocks[i] < st.Blocks[j] })
	st.HeaderChecked = len(st.Blocks) > 0 && unchecked == 0 && checked > 0
	switch {
	case len(st.Blocks) > 0 && st.HeaderChecked:
		st.Summary = fmt.Sprintf("attested in block %s, merkle root matches the header supplied", joinHeights(st.Blocks))
	case len(st.Blocks) > 0:
		st.Summary = fmt.Sprintf("attested in block %s, header not checked", joinHeights(st.Blocks))
	case len(st.Calendars) > 0:
		st.Summary = "pending at " + strings.Join(st.Calendars, ", ")
	default:
		st.Summary = "attested by a service this package does not read"
	}
	return st, nil
}

func joinHeights(h []uint64) string {
	parts := make([]string, len(h))
	for i, v := range h {
		parts[i] = fmt.Sprint(v)
	}
	return strings.Join(parts, ", ")
}

// CheckpointAnchor is the status of one anchor of one checkpoint (counted
// from 1, as Verify counts them).
type CheckpointAnchor struct {
	Checkpoint int `json:"checkpoint"`
	AnchorStatus
}

// AnchorStatuses checks every anchor of every checkpoint and reports each.
// It does not check the checkpoints themselves; Verify does, and also
// fails on any anchor that does not recompute.
func AnchorStatuses(checkpoints []Checkpoint, headers map[uint64][]byte) ([]CheckpointAnchor, error) {
	var out []CheckpointAnchor
	for i, c := range checkpoints {
		d := c.Statement.Digest()
		for _, a := range c.Anchors {
			st, err := CheckAnchor(a, d, headers)
			if err != nil {
				return nil, fmt.Errorf("checkpoint %d: %w", i+1, err)
			}
			out = append(out, CheckpointAnchor{Checkpoint: i + 1, AnchorStatus: st})
		}
	}
	return out, nil
}
