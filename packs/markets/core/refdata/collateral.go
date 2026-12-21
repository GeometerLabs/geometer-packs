// From dedun/core/refdata/collateral.go, 5 Dec 2026; changes: module path renamed.

package refdata

import (
	"fmt"
	"slices"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
	"github.com/GeometerLabs/markets/core/money"
)

// AssetClass says what stands behind an asset. It is reference data, not
// policy: the risk gate's collateral limits decide which classes may back
// margin (see core/risk), and this package only records what each asset is.
type AssetClass string

// Asset classes. The set is closed; a new class is added here, never spelled
// ad hoc in a file.
const (
	// ClassFiat is a government currency used as a unit of account or held as
	// bank money: USD, EUR.
	ClassFiat AssetClass = "fiat"
	// ClassCoin is a native crypto asset that is nobody's liability: BTC, ETH.
	ClassCoin AssetClass = "coin"
	// ClassFiatStablecoin is a token its issuer redeems one for one against
	// reserves of the currency it is pegged to: USDT, USDC. It can still
	// trade away from its peg (USDC traded near 0.87 USD in March 2023).
	ClassFiatStablecoin AssetClass = "fiat_stablecoin"
	// ClassSyntheticStablecoin holds its peg through a hedging or algorithmic
	// mechanism rather than redeemable reserves: USDe. The plan's T3 keeps it
	// out of margin.
	ClassSyntheticStablecoin AssetClass = "synthetic_stablecoin"
	// ClassStakingToken is an exchange-issued liquid staking token, such as
	// wBETH or BNSOL. wBETH, posted as Binance collateral, traded about 80%
	// below its reference on 10 October 2025; the plan's T3 keeps these out
	// of margin.
	ClassStakingToken AssetClass = "staking_token"
)

// AssetClasses returns every class, in a fixed order.
func AssetClasses() []AssetClass {
	return []AssetClass{ClassFiat, ClassCoin, ClassFiatStablecoin, ClassSyntheticStablecoin, ClassStakingToken}
}

// Valid reports whether c is a defined class.
func (c AssetClass) Valid() bool { return slices.Contains(AssetClasses(), c) }

// Stable reports whether the class holds a peg to another asset by design.
func (c AssetClass) Stable() bool { return c == ClassFiatStablecoin || c == ClassSyntheticStablecoin }

// Peg is what a stablecoin is meant to be worth: Redemption units of Asset
// for one unit of the coin, which is what its issuer pays out on redemption.
// The live market rate is compared with it to detect a depeg (the gate's
// state.max_peg_divergence_bps).
type Peg struct {
	Asset      money.Asset     `json:"asset"`
	Redemption decimal.Decimal `json:"redemption"`
}

// validateAsset checks the attributes an asset may carry beyond its ledger
// rounding: a class from the closed set, cited, and a peg only on a class
// that holds one.
func validateAsset(a Asset, sources map[string]bool) error {
	if a.Class == "" {
		if a.Peg != nil || a.ClassSource != "" {
			return fmt.Errorf("%w: asset %s has a peg or class source but no class", ErrInvalid, a.Code)
		}
		return nil
	}
	if !a.Class.Valid() {
		return fmt.Errorf("%w: asset %s has unknown class %q", ErrInvalid, a.Code, a.Class)
	}
	if !sources[a.ClassSource] {
		return fmt.Errorf("%w: asset %s class cites unknown source %q", ErrInvalid, a.Code, a.ClassSource)
	}
	switch {
	case a.Class.Stable() && a.Peg == nil:
		return fmt.Errorf("%w: asset %s is a %s and needs a peg", ErrInvalid, a.Code, a.Class)
	case !a.Class.Stable() && a.Peg != nil:
		return fmt.Errorf("%w: asset %s is a %s and cannot have a peg", ErrInvalid, a.Code, a.Class)
	case a.Peg != nil:
		if err := a.Peg.Asset.Validate(); err != nil {
			return fmt.Errorf("%w: asset %s peg: %v", ErrInvalid, a.Code, err)
		}
		if a.Peg.Asset == a.Code || !a.Peg.Redemption.IsPositive() {
			return fmt.Errorf("%w: asset %s peg must name another asset and a positive redemption value", ErrInvalid, a.Code)
		}
	}
	return nil
}

// MarginMode is how a venue account pools margin across positions. It
// decides what backs a position and so how far its liquidation is.
type MarginMode string

// Margin modes.
const (
	// MarginCross pools the equity of every position settled in one asset:
	// Binance USDⓈ-M in cross mode, and Deribit's standard margin per
	// currency. It is what core/sim models.
	MarginCross MarginMode = "cross"
	// MarginIsolated gives each position its own margin: one liquidation
	// does not touch the rest, and each liquidates sooner.
	MarginIsolated MarginMode = "isolated"
	// MarginPortfolio computes margin from a risk model across positions,
	// and on some venues across currencies. Its liquidation price comes only
	// from the venue.
	MarginPortfolio MarginMode = "portfolio"
)

// MarginModes returns every mode, in a fixed order.
func MarginModes() []MarginMode { return []MarginMode{MarginCross, MarginIsolated, MarginPortfolio} }

// Valid reports whether m is a defined mode.
func (m MarginMode) Valid() bool { return slices.Contains(MarginModes(), m) }

// MarginTerms are the margin modes a venue segment offers an account, the
// venue's default first.
type MarginTerms struct {
	Modes []MarginMode `json:"modes"`
}

func (t MarginTerms) validate() error {
	if len(t.Modes) == 0 {
		return fmt.Errorf("%w: margin terms list no mode", ErrInvalid)
	}
	seen := map[MarginMode]bool{}
	for _, m := range t.Modes {
		if !m.Valid() || seen[m] {
			return fmt.Errorf("%w: margin mode %q is unknown or listed twice", ErrInvalid, m)
		}
		seen[m] = true
	}
	return nil
}

// Offers reports whether the terms include mode m.
func (t MarginTerms) Offers(m MarginMode) bool { return slices.Contains(t.Modes, m) }

// MarginAt returns the margin modes a segment offers at t; segment is empty
// on a venue without segments, whose terms sit on the venue itself.
func (v *Venue) MarginAt(segment string, at time.Time) (MarginTerms, Provenance, error) {
	tl := v.Margin
	if segment != "" {
		tl = nil
		for _, s := range v.Segments {
			if s.ID == segment {
				tl = s.Margin
			}
		}
	}
	entry, ok := tl.At(at)
	if !ok {
		key := v.ID
		if segment != "" {
			key += "/" + segment
		}
		return MarginTerms{}, Provenance{}, missing("margin terms", key, at)
	}
	return entry.Value, provenance(v, entry), nil
}

// validateMargin checks the venue's and every segment's margin timelines.
func (v *Venue) validateMargin(sources map[string]bool) error {
	check := func(t MarginTerms) error { return t.validate() }
	if len(v.Margin) > 0 {
		if len(v.Segments) > 0 {
			return fmt.Errorf("%w: venue %s has segments, so its margin terms belong on them", ErrInvalid, v.ID)
		}
		if err := v.Margin.validate("margin", sources, check); err != nil {
			return err
		}
	}
	for _, s := range v.Segments {
		if len(s.Margin) == 0 {
			continue
		}
		if err := s.Margin.validate("segment "+s.ID+" margin", sources, check); err != nil {
			return err
		}
	}
	return nil
}
