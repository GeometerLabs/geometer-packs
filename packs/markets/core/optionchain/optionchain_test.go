// From dedun/core/optionchain/optionchain_test.go, 6 Dec 2026; changes: none.

package optionchain

import (
	"strings"
	"testing"
	"time"
)

func TestValidateSnapshotAge(t *testing.T) {
	asOf := time.Date(2026, 8, 22, 10, 0, 0, 0, time.UTC)
	snapshot := Snapshot{ID: "s", VenueID: "v", UnderlyingID: "u", AsOf: asOf, Expiry: asOf.Add(24 * time.Hour), IndexPrice: 100,
		Contracts: []Contract{{InstrumentID: "c100", Right: RightCall, Strike: 100, Bid: 1, Ask: 2}}}
	tests := []struct {
		name    string
		now     time.Time
		maxAge  time.Duration
		wantErr string
	}{
		{name: "no age limit ignores the evaluation time", maxAge: 0},
		{name: "within the limit", now: asOf.Add(time.Minute), maxAge: time.Minute},
		{name: "past the limit", now: asOf.Add(time.Minute + time.Nanosecond), maxAge: time.Minute, wantErr: "maximum age"},
		{name: "a limit without an evaluation time", maxAge: time.Minute, wantErr: "evaluation time"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := snapshot.Validate(test.now, test.maxAge)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), test.wantErr) {
				t.Fatalf("Validate() = %v, want error containing %q", err, test.wantErr)
			}
		})
	}
}
