// From dedun/core/sim/statements.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"sort"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/money"
)

// Balances is the venue's statement of each asset it holds, sorted by asset,
// stamped with the exchange's clock. With separate spot and derivatives
// wallets each asset's figures are the sums over the wallets (see Wallets for
// the detail), because a statement has no wallet and the books that reconcile
// against it keep one cash balance per asset.
//
// Total is the wallet balance, which excludes unrealised P&L: it moves only
// with realised P&L, fees, funding, settlement cash flows, option premiums and
// spot trades. Available is what new orders may use: for derivatives the
// pool's equity less the initial margin of its positions and open orders, for
// spot the balance less open orders' reservations, floored at zero. It is a
// sum, not a single wallet's capacity: funds in one wallet cannot back orders
// in the other.
func (x *Exchange) Balances() ([]account.Balance, error) {
	wallets, err := x.Wallets()
	if err != nil {
		return nil, err
	}
	index := map[money.Asset]int{}
	var out []account.Balance
	for _, w := range wallets {
		i, seen := index[w.Asset]
		if !seen {
			i = len(out)
			index[w.Asset] = i
			out = append(out, account.Balance{Asset: w.Asset, Exchange: w.Exchange, Received: w.Received})
		}
		out[i].Total = out[i].Total.Add(w.Total)
		out[i].Available = out[i].Available.Add(w.Available)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Asset < out[j].Asset })
	return out, nil
}

// Positions is the venue's statement of each open position, sorted by
// instrument. Size is signed (positive long) in the instrument's quantity
// unit. EntryPrice is the exact average entry price (harmonic for inverse
// contracts) rounded to 8 places.
func (x *Exchange) Positions() ([]account.Position, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	ids := x.sortedPositions()
	out := make([]account.Position, 0, len(ids))
	for _, id := range ids {
		h := x.positions[id]
		entry, err := h.entryPrice(x.specs[id])
		if err != nil {
			return nil, err
		}
		out = append(out, account.Position{
			Instrument: id, Size: h.size, EntryPrice: entry, Exchange: x.now, Received: x.stamp(x.now),
		})
	}
	return out, nil
}
