// From dedun/core/attest/anchor_test.go, 5 Dec 2026; changes: module path renamed.

package attest

import (
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"github.com/GeometerLabs/markets/core/attest/opentimestamps"
)

// receiptFor builds a proof of d whose tree is sha256 then the attestation.
func receiptFor(t *testing.T, d Hash, a opentimestamps.Attestation) []byte {
	t.Helper()
	root := &opentimestamps.Node{Steps: []opentimestamps.Step{{Op: opentimestamps.Op{Tag: opentimestamps.TagSHA256}, Next: &opentimestamps.Node{Attestations: []opentimestamps.Attestation{a}}}}}
	b, err := opentimestamps.Proof{Digest: d, Root: root}.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestCheckAnchorPendingAndAttested(t *testing.T) {
	d := Hash{1, 2, 3}
	pending := Anchor{Service: ServiceOpenTimestamps, Digest: d, Receipt: receiptFor(t, d, opentimestamps.Attestation{Kind: opentimestamps.Pending, Calendar: "https://cal.example"})}
	st, err := CheckAnchor(pending, d, nil)
	if err != nil || st.State != AnchorPending || st.Summary != "pending at https://cal.example" {
		t.Fatalf("%+v, %v", st, err)
	}

	btc := Anchor{Service: ServiceOpenTimestamps, Digest: d, Receipt: receiptFor(t, d, opentimestamps.Attestation{Kind: opentimestamps.Bitcoin, Height: 800000})}
	st, err = CheckAnchor(btc, d, nil)
	if err != nil || st.State != AnchorAttested || st.HeaderChecked || st.Summary != "attested in block 800000, header not checked" {
		t.Fatalf("%+v, %v", st, err)
	}

	// With the header: the merkle root (bytes 36..68) must be sha256(digest).
	root := sha256.Sum256(d[:])
	header := make([]byte, 80)
	copy(header[36:], root[:])
	st, err = CheckAnchor(btc, d, map[uint64][]byte{800000: header})
	if err != nil || !st.HeaderChecked || !strings.Contains(st.Summary, "matches the header") {
		t.Fatalf("%+v, %v", st, err)
	}
	header[40] ^= 1
	if _, err := CheckAnchor(btc, d, map[uint64][]byte{800000: header}); !errors.Is(err, ErrBadAnchor) {
		t.Fatalf("a header with another merkle root: %v", err)
	}
}

func TestCheckAnchorRefusesWrongOrBrokenReceipts(t *testing.T) {
	d, other := Hash{1}, Hash{2}
	good := receiptFor(t, other, opentimestamps.Attestation{Kind: opentimestamps.Pending, Calendar: "https://cal.example"})
	for name, a := range map[string]Anchor{
		"receipt for another digest": {Service: ServiceOpenTimestamps, Digest: d, Receipt: good},
		"garbage receipt":            {Service: ServiceOpenTimestamps, Digest: d, Receipt: []byte("nope")},
		"anchor for another digest":  {Service: ServiceOpenTimestamps, Digest: other, Receipt: good},
	} {
		if _, err := CheckAnchor(a, d, nil); !errors.Is(err, ErrBadAnchor) {
			t.Errorf("%s: %v", name, err)
		}
	}
	st, err := CheckAnchor(Anchor{Service: "other", Digest: d, Receipt: []byte("x")}, d, nil)
	if err != nil || st.State != AnchorUnchecked {
		t.Fatalf("unknown service: %+v, %v", st, err)
	}
}

func TestVerifyChecksAnchorReceipts(t *testing.T) {
	entries, checkpoints := record(t)
	d := checkpoints[0].Statement.Digest()
	checkpoints[0].Anchors = []Anchor{{Service: ServiceOpenTimestamps, Digest: d, Receipt: receiptFor(t, d, opentimestamps.Attestation{Kind: opentimestamps.Pending, Calendar: "https://cal.example"})}}
	if err := Verify(chain, entries, checkpoints, keys); err != nil {
		t.Fatal(err)
	}
	statuses, err := AnchorStatuses(checkpoints, nil)
	if err != nil || len(statuses) != 1 || statuses[0].Checkpoint != 1 || statuses[0].State != AnchorPending {
		t.Fatalf("%+v, %v", statuses, err)
	}
	checkpoints[0].Anchors[0].Receipt = []byte("not a proof")
	if err := Verify(chain, entries, checkpoints, keys); !errors.Is(err, ErrBadAnchor) {
		t.Fatalf("a broken receipt must fail verification: %v", err)
	}
	if _, err := AnchorStatuses(checkpoints, nil); !errors.Is(err, ErrBadAnchor) {
		t.Fatalf("%v", err)
	}
}
