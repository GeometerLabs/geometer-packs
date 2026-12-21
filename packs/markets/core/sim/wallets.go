// From dedun/core/sim/wallets.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/account"
	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/order"
)

// Wallet model.
//
// A venue account holds up to two wallets:
//
//   - the derivatives wallet, one balance per settle asset, which is the
//     collateral of the perpetual, future and option pool settling in that
//     asset (see the margin model). USDT-margined and BTC-margined positions
//     draw on different balances.
//   - the spot wallet, one balance per asset, which spot orders trade against.
//     It carries no margin or leverage: a buy must be covered by the free
//     quote balance and a sell by the free base balance, where free means the
//     balance less what open spot orders reserve.
//
// By default the two are separate and funds move between them only by
// Transfer, as on Binance, where the spot wallet and each futures wallet are
// distinct. With Config.SharedWallet there is one wallet, as on Deribit: spot
// trades move the same balances derivative pools are margined with, and open
// spot orders reserve against the pool's available margin.
//
// Statements. account.Balance carries no wallet, and the books that
// reconcile against a venue (core/portfolio) keep one cash balance per venue
// and asset, so Balances sums the wallets per asset. Wallets gives the
// per-wallet detail. Spot holdings are balances only: Positions never lists a
// spot instrument.
//
// An internal Transfer is net zero for that cash balance, so a book that
// sees both of its cash flows is unchanged by it.

// Wallet names a wallet of the venue account.
type Wallet string

// Wallets. With Config.SharedWallet the derivatives wallet also holds spot.
const (
	WalletDerivatives Wallet = "derivatives"
	WalletSpot        Wallet = "spot"
)

// ErrInvalidTransfer is wrapped by every transfer refused for its shape or
// for reusing an ID with different terms.
var ErrInvalidTransfer = errors.New("sim: invalid transfer")

// ErrInsufficientBalance is returned by Transfer when the source wallet's
// free balance does not cover the amount.
var ErrInsufficientBalance = errors.New("sim: insufficient balance")

// WalletBalance is the venue's statement of one asset in one wallet.
type WalletBalance struct {
	Wallet Wallet      `json:"wallet"`
	Asset  money.Asset `json:"asset"`
	// Total is the wallet balance, excluding unrealised P&L.
	Total decimal.Decimal `json:"total"`
	// Available is what new orders or a transfer may use: for the
	// derivatives wallet the pool's equity less initial margin and
	// reservations, and for the spot wallet the balance less reservations,
	// both floored at zero.
	Available decimal.Decimal `json:"available"`
	Exchange  time.Time       `json:"exchange_time"`
	Received  time.Time       `json:"received_time"`
}

// transfer is a recorded Transfer, kept to make its ID idempotent.
type transfer struct {
	from, to Wallet
	asset    money.Asset
	amount   decimal.Decimal
}

// spotWallet returns the balances spot trades move.
func (x *Exchange) spotWallet() map[money.Asset]decimal.Decimal {
	if x.cfg.SharedWallet {
		return x.wallet
	}
	return x.spot
}

// derivativesAvailable is the free balance of an asset in the derivatives
// wallet: its pool's equity less initial margin and reservations, floored at
// zero and capped by the wallet balance when it is being withdrawn.
func (x *Exchange) derivativesAvailable(asset money.Asset) (decimal.Decimal, error) {
	p, err := x.pool(asset)
	if err != nil {
		return decimal.Zero, err
	}
	held, err := x.reserved(asset)
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.Max(decimal.Zero, p.equity.Sub(p.initial).Sub(held)), nil
}

// spotAvailable is the free balance of an asset in the spot wallet.
func (x *Exchange) spotAvailable(asset money.Asset) (decimal.Decimal, error) {
	held, err := x.spotReserved(asset, nil)
	if err != nil {
		return decimal.Zero, err
	}
	return decimal.Max(decimal.Zero, x.spot[asset].Sub(held)), nil
}

// Wallets is the venue's per-wallet statement, sorted by wallet then asset.
func (x *Exchange) Wallets() ([]WalletBalance, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	var out []WalletBalance
	stamp := func(w Wallet, asset money.Asset, total, available decimal.Decimal) error {
		rounding, err := x.ledger(asset)
		if err != nil {
			return err
		}
		out = append(out, WalletBalance{Wallet: w, Asset: asset, Total: total, Available: rounding.Apply(available),
			Exchange: x.now, Received: x.stamp(x.now)})
		return nil
	}
	for _, asset := range x.poolAssets() {
		available, err := x.derivativesAvailable(asset)
		if err != nil {
			return nil, err
		}
		if err := stamp(WalletDerivatives, asset, x.wallet[asset], available); err != nil {
			return nil, err
		}
	}
	if !x.cfg.SharedWallet {
		spot := make([]money.Asset, 0, len(x.spot))
		for a := range x.spot {
			spot = append(spot, a)
		}
		sort.Slice(spot, func(i, j int) bool { return spot[i] < spot[j] })
		for _, asset := range spot {
			available, err := x.spotAvailable(asset)
			if err != nil {
				return nil, err
			}
			if err := stamp(WalletSpot, asset, x.spot[asset], available); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// Transfer moves funds between the spot and derivatives wallets, as a venue's
// internal transfer. id is the caller's idempotency key: repeating it with
// the same terms does nothing, with different terms is ErrInvalidTransfer. The
// source wallet's free balance must cover the amount (ErrInsufficientBalance);
// the amount must be a whole number of ledger units.
//
// It is reported as two account.CashFlows of kind transfer, IDs
// "transfer:<id>:out" (negative, in the source) and "transfer:<id>:in", which
// net to zero for a book with one cash balance per asset. They carry no
// instrument, so the consumer supplies the venue. Not available with
// Config.SharedWallet, which has nowhere to move funds to.
func (x *Exchange) Transfer(at time.Time, id string, from, to Wallet, asset money.Asset, amount decimal.Decimal) ([]order.Event, error) {
	if err := x.guard(); err != nil {
		return nil, err
	}
	valid := func(w Wallet) bool { return w == WalletSpot || w == WalletDerivatives }
	switch {
	case id == "":
		return nil, fmt.Errorf("%w: an ID is required", ErrInvalidTransfer)
	case x.cfg.SharedWallet:
		return nil, fmt.Errorf("%w: a shared wallet has nowhere to transfer to", ErrInvalidTransfer)
	case !valid(from) || !valid(to) || from == to:
		return nil, fmt.Errorf("%w: from %q to %q", ErrInvalidTransfer, from, to)
	case !amount.IsPositive():
		return nil, fmt.Errorf("%w: amount %s must be positive", ErrInvalidTransfer, amount)
	}
	rounding, err := x.ledger(asset)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidTransfer, err)
	}
	if !rounding.Apply(amount).Equal(amount) {
		return nil, fmt.Errorf("%w: amount %s has more than %d places", ErrInvalidTransfer, amount, rounding.Places)
	}
	events, err := x.moveTo(at, false)
	if err != nil {
		return nil, err
	}
	record := transfer{from: from, to: to, asset: asset, amount: amount}
	if prior, done := x.transfers[id]; done {
		if prior.from != record.from || prior.to != record.to || prior.asset != record.asset || !prior.amount.Equal(amount) {
			return events, fmt.Errorf("%w: ID %q already used for a different transfer", ErrInvalidTransfer, id)
		}
		return events, nil
	}
	var free decimal.Decimal
	if from == WalletSpot {
		free, err = x.spotAvailable(asset)
	} else {
		free, err = x.derivativesAvailable(asset)
		free = decimal.Min(free, x.wallet[asset])
	}
	if err != nil {
		return events, x.fail(err)
	}
	if amount.GreaterThan(free) {
		return events, fmt.Errorf("%w: %s %s from the %s wallet, %s free", ErrInsufficientBalance, amount, asset, from, free)
	}
	wallets := map[Wallet]map[money.Asset]decimal.Decimal{WalletSpot: x.spot, WalletDerivatives: x.wallet}
	wallets[from][asset] = wallets[from][asset].Sub(amount)
	wallets[to][asset] = wallets[to][asset].Add(amount)
	x.transfers[id] = record
	now := x.now
	events = append(events,
		x.cashFlow("transfer:"+id+":out", account.Transfer, "", money.New(asset, amount.Neg()), now),
		x.cashFlow("transfer:"+id+":in", account.Transfer, "", money.New(asset, amount), now))
	return events, nil
}
