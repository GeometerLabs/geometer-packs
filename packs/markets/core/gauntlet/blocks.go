package gauntlet

import (
	"fmt"
	"math"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

// Bootstrap block modes.
const (
	// BlockFixed uses BootstrapSettings.MeanBlockDays for every series.
	BlockFixed = "fixed"
	// BlockAuto estimates each series' own mean block length with the
	// Politis-White rule (resample.OptimalBlockLength, stationary bootstrap)
	// and holds it to [MinBlockDays, MaxBlockDays].
	BlockAuto = "auto"
)

// blockChoice is the mean block length chosen for one series.
type blockChoice struct {
	Mode string
	// Days is the mean block length used, in days.
	Days float64
	// Estimated is the Politis-White estimate before it was held to the
	// configured range (auto mode only).
	Estimated *float64
}

// blockFor chooses the stationary bootstrap's mean block length for a
// series. In fixed mode (or an empty mode, the zero value) it is
// MeanBlockDays; in auto mode the Politis-White estimate held to
// [MinBlockDays, MaxBlockDays]. Either way it is at most the series' length,
// which the bootstrap requires. The choice is a pure function of the series,
// so the sealed stage, recomputing from the same runs, chooses the same.
func (b BootstrapSettings) blockFor(x []float64) (blockChoice, error) {
	n := len(x)
	switch b.Mode {
	case "", BlockFixed:
		return blockChoice{Mode: BlockFixed, Days: math.Min(b.MeanBlockDays, float64(n))}, nil
	case BlockAuto:
		est, err := resample.OptimalBlockLength(x)
		if err != nil {
			return blockChoice{}, fmt.Errorf("the automatic block length: %w", err)
		}
		v := est.Stationary
		return blockChoice{Mode: BlockAuto, Days: resample.ClampBlock(v, b.MinBlockDays, b.MaxBlockDays, n), Estimated: &v}, nil
	}
	return blockChoice{}, fmt.Errorf("unknown bootstrap block mode %q", b.Mode)
}
