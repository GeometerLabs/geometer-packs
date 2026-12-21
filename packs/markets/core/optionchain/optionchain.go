// From dedun/core/optionchain/optionchain.go, 6 Dec 2026; changes: none.

// Package optionchain contains validated, side-effect-free option-chain inputs.
package optionchain

import (
	"fmt"
	"sort"
	"time"
)

type Right string

const (
	RightCall Right = "call" // wordcheck:ignore
	RightPut  Right = "put"
)

// Contract is a public option quote normalized at an adapter boundary.
type Contract struct {
	InstrumentID string    `json:"instrument_id"`
	Right        Right     `json:"right"`
	Strike       float64   `json:"strike_price"`
	Bid          float64   `json:"bid"`
	Ask          float64   `json:"ask"`
	Mark         float64   `json:"mark_price"`
	OpenInterest float64   `json:"open_interest"`
	Volume       float64   `json:"volume"`
	SourceTime   time.Time `json:"source_time"`
}

// Snapshot contains one expiry of a single underlying. Values are only valid
// for deterministic generation after Validate succeeds.
type Snapshot struct {
	ID           string
	VenueID      string
	UnderlyingID string
	Expiry       time.Time
	AsOf         time.Time
	IndexPrice   float64
	Contracts    []Contract
	Stale        bool
	SequenceGap  bool
}

// Validate checks the snapshot's identity, quality flags and quotes. When
// maxAge is positive the snapshot must also be no older than maxAge at now,
// the caller's evaluation time; the package never reads the wall clock.
func (s Snapshot) Validate(now time.Time, maxAge time.Duration) error {
	if s.ID == "" || s.VenueID == "" || s.UnderlyingID == "" {
		return fmt.Errorf("snapshot identity is required")
	}
	if s.Expiry.IsZero() || s.AsOf.IsZero() || s.Expiry.Before(s.AsOf) {
		return fmt.Errorf("snapshot expiry must be after snapshot time")
	}
	if s.IndexPrice <= 0 {
		return fmt.Errorf("index price must be positive")
	}
	if len(s.Contracts) == 0 {
		return fmt.Errorf("snapshot must contain contracts")
	}
	if s.Stale || s.SequenceGap {
		return fmt.Errorf("snapshot has unresolved quality issue")
	}
	if maxAge > 0 {
		if now.IsZero() {
			return fmt.Errorf("snapshot age check needs an evaluation time")
		}
		if now.Sub(s.AsOf) > maxAge {
			return fmt.Errorf("snapshot exceeds maximum age")
		}
	}
	seen := map[string]bool{}
	for index, contract := range s.Contracts {
		if contract.InstrumentID == "" || seen[contract.InstrumentID] {
			return fmt.Errorf("contract %d has missing or duplicate instrument ID", index)
		}
		seen[contract.InstrumentID] = true
		if contract.Right != RightCall && contract.Right != RightPut {
			return fmt.Errorf("contract %s has invalid right", contract.InstrumentID)
		}
		if contract.Strike <= 0 || contract.Bid < 0 || contract.Ask < 0 || contract.Mark < 0 {
			return fmt.Errorf("contract %s has invalid price", contract.InstrumentID)
		}
		if contract.Ask > 0 && contract.Bid > contract.Ask {
			return fmt.Errorf("contract %s has crossed book", contract.InstrumentID)
		}
	}
	return nil
}

func (s Snapshot) ByRight(right Right) []Contract {
	output := make([]Contract, 0)
	for _, contract := range s.Contracts {
		if contract.Right == right {
			output = append(output, contract)
		}
	}
	sort.Slice(output, func(i, j int) bool { return output[i].Strike < output[j].Strike })
	return output
}

func (c Contract) Premium() float64 {
	if c.Mark > 0 {
		return c.Mark
	}
	if c.Bid > 0 && c.Ask > 0 {
		return (c.Bid + c.Ask) / 2
	}
	return c.Ask
}

func (c Contract) SpreadBPS() float64 {
	if c.Bid <= 0 || c.Ask <= 0 {
		return 1e9
	}
	mid := (c.Bid + c.Ask) / 2
	if mid == 0 {
		return 1e9
	}
	return (c.Ask - c.Bid) / mid * 10000
}
