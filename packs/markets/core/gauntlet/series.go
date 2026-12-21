package gauntlet

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/GeometerLabs/markets/core/validation/overfit"
)

// Day is one UTC day.
const Day = 24 * time.Hour

// Series is a run's daily results: for each UTC day, the return of equity and
// the equity gained in the reporting asset. Days are UTC midnights in
// increasing order.
type Series struct {
	Days    []time.Time
	Returns []float64
	PnL     []float64
}

// ErrSeries is wrapped by invalid series.
var ErrSeries = errors.New("gauntlet: invalid daily series")

// NewSeries checks and returns a series.
func NewSeries(days []time.Time, returns, pnl []float64) (Series, error) {
	s := Series{Days: days, Returns: returns, PnL: pnl}
	return s, s.Validate()
}

// Validate checks that the three slices agree, the days are increasing UTC
// midnights and every number is finite.
func (s Series) Validate() error {
	if len(s.Days) != len(s.Returns) || len(s.Days) != len(s.PnL) {
		return fmt.Errorf("%w: %d days, %d returns, %d P&L values", ErrSeries, len(s.Days), len(s.Returns), len(s.PnL))
	}
	for i, d := range s.Days {
		if !d.Equal(d.UTC().Truncate(Day)) {
			return fmt.Errorf("%w: day %d (%s) is not a UTC midnight", ErrSeries, i, d.Format(time.RFC3339))
		}
		if i > 0 && !d.After(s.Days[i-1]) {
			return fmt.Errorf("%w: day %d is not after day %d", ErrSeries, i, i-1)
		}
		if math.IsNaN(s.Returns[i]) || math.IsInf(s.Returns[i], 0) || math.IsNaN(s.PnL[i]) || math.IsInf(s.PnL[i], 0) {
			return fmt.Errorf("%w: a non-finite value on day %d", ErrSeries, i)
		}
	}
	return nil
}

// Len is the number of days.
func (s Series) Len() int { return len(s.Days) }

// Window returns the days in [from, to).
func (s Series) Window(from, to time.Time) Series {
	lo := sort.Search(len(s.Days), func(i int) bool { return !s.Days[i].Before(from) })
	hi := sort.Search(len(s.Days), func(i int) bool { return !s.Days[i].Before(to) })
	return Series{Days: s.Days[lo:hi], Returns: s.Returns[lo:hi], PnL: s.PnL[lo:hi]}
}

// Covers reports whether the series has a value for every one of the days.
func (s Series) Covers(days []time.Time) bool {
	have := make(map[int64]bool, len(s.Days))
	for _, d := range s.Days {
		have[d.Unix()] = true
	}
	for _, d := range days {
		if !have[d.Unix()] {
			return false
		}
	}
	return true
}

// ReturnsOn returns the series' returns on the given days, in their order.
// A day the series does not have is an error: no value is invented.
func (s Series) ReturnsOn(days []time.Time) ([]float64, error) {
	at := make(map[int64]float64, len(s.Days))
	for i, d := range s.Days {
		at[d.Unix()] = s.Returns[i]
	}
	out := make([]float64, len(days))
	for i, d := range days {
		v, ok := at[d.Unix()]
		if !ok {
			return nil, fmt.Errorf("%w: no return on %s", ErrSeries, d.Format(time.DateOnly))
		}
		out[i] = v
	}
	return out, nil
}

// AnnualSharpe is the Sharpe ratio of daily returns annualised with
// PeriodsPerYear. A series too short to have one, or flat, has no edge and
// gives 0.
func AnnualSharpe(returns []float64) float64 {
	sr, err := overfit.SharpeAnnualized(returns, PeriodsPerYear)
	if err != nil {
		return 0
	}
	return sr
}

// Sum adds the values.
func Sum(x []float64) float64 {
	var s float64
	for _, v := range x {
		s += v
	}
	return s
}

// Seed derives a random seed for one purpose from a version ID, so every
// random draw of an evaluation is reproducible from the version alone and no
// two purposes share a stream.
func Seed(versionID, purpose string) uint64 {
	h := sha256.New()
	h.Write([]byte("geometer-gauntlet-seed/1"))
	for _, part := range []string{versionID, purpose} {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(len(part)))
		h.Write(n[:])
		h.Write([]byte(part))
	}
	return binary.BigEndian.Uint64(h.Sum(nil)[:8])
}
