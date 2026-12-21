// From dedun/core/account/account.go, 5 Dec 2026; changes: module path renamed; removed Funding cash flow kind.

// Package account defines the balances and positions a venue reports, which
// the reconciler compares with Dedun's own ledger.
//
// Invariants:
//   - These are the venue's statements, kept as reported. They are evidence
//     for reconciliation, not Dedun's own books.
//   - Every statement carries the venue's timestamp and the time Dedun
//     received it.
package account

import (
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/instrument"
	"github.com/GeometerLabs/markets/core/money"
)

// Balance is the venue's statement of one asset.
type Balance struct {
	Asset money.Asset `json:"asset"`
	// Total is the wallet balance, excluding unrealised P&L.
	Total decimal.Decimal `json:"total"`
	// Available is what the venue would let new orders use.
	Available decimal.Decimal `json:"available"`
	Exchange  time.Time       `json:"exchange_time"`
	Received  time.Time       `json:"received_time"`
}

// Position is the venue's statement of one open position.
type Position struct {
	Instrument instrument.ID `json:"instrument"`
	// Size is signed (positive long) and in the instrument's quantity unit.
	Size       decimal.Decimal `json:"size"`
	EntryPrice decimal.Decimal `json:"entry_price"`
	// LiquidationPrice is the mark at which the venue says it would
	// liquidate the position, as of the statement (Binance USD-M's
	// liquidationPrice, Deribit's estimated_liquidation_price); zero when the
	// venue gives none. It is the venue's estimate and moves with the
	// account's other positions in cross margin; the risk gate prefers it to
	// Dedun's own model of the distance to liquidation while the position is
	// still the one the statement described.
	LiquidationPrice decimal.Decimal `json:"liquidation_price,omitzero"`
	Exchange         time.Time       `json:"exchange_time"`
	Received         time.Time       `json:"received_time"`
}

// CashFlowKind says why a balance changed outside a fill.
type CashFlowKind string

// Cash flow kinds.
const (
	// Settlement is a periodic realisation of P&L, such as a venue's daily
	// session settlement or a delivery.
	Settlement CashFlowKind = "settlement"
	// Fee is a fee charged outside a fill, such as a delivery or exercise
	// fee.
	Fee CashFlowKind = "fee"
	// Transfer moves funds into (positive) or out of the account.
	Transfer CashFlowKind = "transfer"
	// Interest is borrowing or lending interest.
	Interest CashFlowKind = "interest"
)

// CashFlow is a balance change the venue reports outside a fill.
type CashFlow struct {
	// ID is the venue's identifier for the flow, so a replayed message is
	// never booked twice.
	ID   string       `json:"id"`
	Kind CashFlowKind `json:"kind"`
	// Instrument is the instrument the flow belongs to, or "" for account
	// flows such as transfers.
	Instrument instrument.ID `json:"instrument,omitempty"`
	// Amount is positive into the account and negative out of it.
	Amount   money.Amount `json:"amount"`
	Exchange time.Time    `json:"exchange_time"`
	Received time.Time    `json:"received_time"`
}
