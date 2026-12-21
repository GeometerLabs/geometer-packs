// From dedun/core/sim/config.go, 5 Dec 2026; changes: module path renamed.

package sim

import (
	"fmt"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
	"github.com/GeometerLabs/markets/core/sim/fill"
)

// Latency is the delay model, applied in event time: fixed delays, plus
// seeded draws from distributions when Model is set.
type Latency struct {
	// Submit is the delay from a request being sent to it reaching the
	// matching engine. Orders, cancels and cancel-alls all pay it, so they
	// reach the engine in the order they were sent.
	Submit time.Duration
	// Report is the delay from the venue emitting an event or answer to the
	// caller receiving it. It sets every Received timestamp.
	Report time.Duration
	// Model, when set, adds seeded random delays on top of Submit and
	// Report: feed and order delays to every request, a response delay to
	// every emitted event. Nil keeps the fixed model. See LatencyModel.
	Model *LatencyModel
}

// Config is everything an Exchange needs.
type Config struct {
	// Venue is the venue ID, such as "binance". Market events must carry it.
	Venue string
	// Rules answers the venue's market rules.
	Rules Rules
	// FeeTier is the account tier fees are looked up at, such as "regular".
	FeeTier string
	// Fill decides executions. It must not be shared with another Exchange.
	Fill fill.Model
	// Latency delays requests and reports. The zero value has none.
	Latency Latency
	// Margin gives each instrument's margin terms; see AssumedMargin.
	Margin MarginSource
	// Balances are the starting balances of the derivatives wallet, per
	// settle asset: the collateral perpetuals, futures and options are
	// margined with.
	Balances map[money.Asset]decimal.Decimal
	// SpotBalances are the starting balances of the spot wallet, per asset,
	// which spot orders trade against with no margin. They must be empty
	// when SharedWallet is set. See Wallet.
	SpotBalances map[money.Asset]decimal.Decimal
	// SharedWallet makes spot and derivatives one wallet, as on a venue with
	// a single account (Deribit): a spot trade then moves the same balance a
	// derivative pool is margined with. The default, false, keeps them apart
	// as on Binance, where the spot wallet and each futures wallet are
	// separate and funds move only by explicit Transfer.
	SharedWallet bool
	// DeliveryFeeRate is the fraction of notional charged when a dated
	// contract is settled: of the delivery notional for futures, and of the
	// underlying notional for options that finish in the money. It applies
	// only to instruments the rules hold no delivery terms for (see
	// DeliveryRules; reference data's delivery_fees), where it is the
	// assumption in force: ASSUMED zero by default. It never overrides terms
	// the data has.
	DeliveryFeeRate decimal.Decimal
	// Shocks are venue events imposed at set times for stress replays (see
	// Shock): auto-deleveraging and trading halts. Empty for every
	// validation run.
	Shocks []Shock
	// India, when non-nil, enables Indian market simulation rules (T+1 equity
	// delivery settlement, broker intraday auto square-off and cut-off,
	// circuit price bands, and strict tick-size rejection).
	India *IndiaConfig
}

// validate checks the config and returns the sorted derivatives and spot
// asset lists.
func (c Config) validate() (derivatives, spot []money.Asset, err error) {
	switch {
	case c.Venue == "":
		return nil, nil, fmt.Errorf("%w: venue is required", ErrInvalidConfig)
	case c.Rules == nil:
		return nil, nil, fmt.Errorf("%w: rules are required", ErrInvalidConfig)
	case c.FeeTier == "":
		return nil, nil, fmt.Errorf("%w: fee tier is required", ErrInvalidConfig)
	case c.Fill == nil:
		return nil, nil, fmt.Errorf("%w: a fill model is required", ErrInvalidConfig)
	case c.Margin == nil:
		return nil, nil, fmt.Errorf("%w: a margin source is required", ErrInvalidConfig)
	case c.Latency.Submit < 0 || c.Latency.Report < 0:
		return nil, nil, fmt.Errorf("%w: latency must not be negative", ErrInvalidConfig)
	case c.DeliveryFeeRate.IsNegative() || !c.DeliveryFeeRate.LessThan(decimal.MustParse("0.01")):
		return nil, nil, fmt.Errorf("%w: delivery fee rate %s must be in [0, 0.01)", ErrInvalidConfig, c.DeliveryFeeRate)
	case c.SharedWallet && len(c.SpotBalances) > 0:
		return nil, nil, fmt.Errorf("%w: a shared wallet takes its balances from Balances, not SpotBalances", ErrInvalidConfig)
	}
	if c.Latency.Model != nil {
		if err := c.Latency.Model.Validate(); err != nil {
			return nil, nil, err
		}
	}
	if derivatives, err = c.validateBalances(c.Balances); err != nil {
		return nil, nil, err
	}
	if spot, err = c.validateBalances(c.SpotBalances); err != nil {
		return nil, nil, err
	}
	return derivatives, spot, nil
}

// validateBalances checks one wallet's starting balances and returns its
// assets in order. It validates in a fixed order so a config with several
// faults always reports the same one.
func (c Config) validateBalances(balances map[money.Asset]decimal.Decimal) ([]money.Asset, error) {
	assets := make([]money.Asset, 0, len(balances))
	for asset := range balances {
		assets = append(assets, asset)
	}
	sort.Slice(assets, func(i, j int) bool { return assets[i] < assets[j] })
	for _, asset := range assets {
		if err := asset.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
		if balances[asset].IsNegative() {
			return nil, fmt.Errorf("%w: starting balance %s %s is negative", ErrInvalidConfig, balances[asset], asset)
		}
		if _, err := c.Rules.Ledger(asset); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidConfig, err)
		}
	}
	return assets, nil
}
