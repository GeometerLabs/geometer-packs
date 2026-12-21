// Package robustness holds the pure statistics behind the G4 robustness gate:
// how concentrated a strategy's P&L is in one regime or calendar month, how
// much Sharpe survives parameter perturbation, and whether the edge survives
// higher trading costs.
//
// The reruns themselves (perturbed parameters, doubled costs) happen in the
// simulator; this package only judges their results, which are passed in as
// plain data.
//
// Invariants:
//   - Pure and deterministic: no clock, randomness or I/O. Results do not
//     depend on the order of observations or on map iteration order.
//   - A share of P&L is a bucket's net P&L divided by the strategy's TOTAL net
//     P&L. Losing buckets have negative shares, so a strategy whose total is
//     produced by one bucket while others lose can exceed 100%. A total that
//     is not positive has no meaningful share and is an error
//     (ErrNonPositiveTotal), never a division by zero or a silent 0.
//   - Calendar months are UTC months, labelled "YYYY-MM". Convert times before
//     calling if a different month boundary is wanted.
//   - Every label must be non-empty and every number finite; malformed input
//     is an error wrapping ErrInvalidInput.
package robustness

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

var (
	// ErrInvalidInput is wrapped by every malformed-input error.
	ErrInvalidInput = errors.New("robustness: invalid input")
	// ErrNonPositiveTotal is wrapped when total net P&L is not positive, so
	// shares of it are undefined.
	ErrNonPositiveTotal = errors.New("robustness: total P&L is not positive")
	// ErrNonPositiveBase is wrapped when the baseline Sharpe ratio is not
	// positive, so retention of it is undefined.
	ErrNonPositiveBase = errors.New("robustness: baseline Sharpe is not positive")
)

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalidInput}, args...)...)
}

func finite(x float64) bool { return !math.IsNaN(x) && !math.IsInf(x, 0) }

// Bucket is one regime or month.
type Bucket struct {
	Label string
	PnL   float64 // net P&L inside the bucket
	Share float64 // PnL / total net P&L
	Count int     // number of P&L observations in the bucket
}

// Concentration is the distribution of net P&L over buckets.
type Concentration struct {
	Total   float64  // total net P&L over all buckets
	Buckets []Bucket // ascending by label
	// Largest is the bucket with the greatest share (ties broken by the
	// smaller label).
	Largest Bucket
}

// ByLabel groups P&L observations by label (a regime name, for example) and
// reports each bucket's share of total net P&L. pnl[i] belongs to labels[i];
// the slices must have equal, non-zero length. An empty label is an error:
// unlabelled P&L must not silently form its own bucket.
func ByLabel(pnl []float64, labels []string) (Concentration, error) {
	if len(pnl) == 0 || len(pnl) != len(labels) {
		return Concentration{}, invalid("pnl and labels must be non-empty and of equal length (%d, %d)", len(pnl), len(labels))
	}
	sums := map[string]float64{}
	counts := map[string]int{}
	var total float64
	for i, v := range pnl {
		if !finite(v) {
			return Concentration{}, invalid("non-finite P&L at index %d", i)
		}
		if labels[i] == "" {
			return Concentration{}, invalid("empty label at index %d", i)
		}
		sums[labels[i]] += v
		counts[labels[i]]++
	}
	// Sum the buckets in label order so the total does not depend on the
	// observation order.
	keys := make([]string, 0, len(sums))
	for k := range sums {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		total += sums[k]
	}
	if !(total > 0) {
		return Concentration{}, fmt.Errorf("%w: total %g", ErrNonPositiveTotal, total)
	}
	c := Concentration{Total: total, Buckets: make([]Bucket, len(keys))}
	for i, k := range keys {
		b := Bucket{Label: k, PnL: sums[k], Share: sums[k] / total, Count: counts[k]}
		c.Buckets[i] = b
		if i == 0 || b.Share > c.Largest.Share {
			c.Largest = b
		}
	}
	return c, nil
}

// MonthLabel is the UTC calendar-month label of t, "YYYY-MM".
func MonthLabel(t time.Time) string { return t.UTC().Format("2006-01") }

// ByMonth groups P&L observations by the UTC calendar month of their
// timestamp (the time the P&L was realised). times[i] belongs to pnl[i];
// the slices must have equal, non-zero length and need not be sorted.
func ByMonth(times []time.Time, pnl []float64) (Concentration, error) {
	if len(times) != len(pnl) {
		return Concentration{}, invalid("times and pnl must have equal length (%d, %d)", len(times), len(pnl))
	}
	labels := make([]string, len(times))
	for i, t := range times {
		if t.IsZero() {
			return Concentration{}, invalid("zero time at index %d", i)
		}
		labels[i] = MonthLabel(t)
	}
	return ByLabel(pnl, labels)
}

// Ratio is one perturbed run's Sharpe ratio and its retention of the baseline.
type Ratio struct {
	Label  string
	Sharpe float64
	Ratio  float64 // Sharpe / baseline Sharpe
}

// Retention summarises Sharpe retention across parameter perturbations.
type Retention struct {
	Base   float64
	Ratios []Ratio // ascending by label
	Min    Ratio   // the worst retention (ties broken by the smaller label)
	Mean   float64 // mean retention across perturbations
}

// SharpeRetention compares the Sharpe ratios of perturbed reruns (for example
// every parameter moved by plus and minus 20%, keyed by a label such as
// "lookback+20%") with the baseline Sharpe. A gate that requires every
// perturbation to keep a fraction of the Sharpe should compare Retention.Min
// with the fraction. The baseline must be positive and finite, and there must
// be at least one perturbation; Sharpe ratios may be negative, which yields a
// negative ratio.
func SharpeRetention(base float64, perturbed map[string]float64) (Retention, error) {
	if !finite(base) {
		return Retention{}, invalid("non-finite baseline Sharpe")
	}
	if !(base > 0) {
		return Retention{}, fmt.Errorf("%w: %g", ErrNonPositiveBase, base)
	}
	if len(perturbed) == 0 {
		return Retention{}, invalid("need at least one perturbed run")
	}
	keys := make([]string, 0, len(perturbed))
	for k, v := range perturbed {
		if k == "" {
			return Retention{}, invalid("empty perturbation label")
		}
		if !finite(v) {
			return Retention{}, invalid("non-finite Sharpe for %q", k)
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	r := Retention{Base: base, Ratios: make([]Ratio, len(keys))}
	var sum float64
	for i, k := range keys {
		x := Ratio{Label: k, Sharpe: perturbed[k], Ratio: perturbed[k] / base}
		r.Ratios[i] = x
		sum += x.Ratio
		if i == 0 || x.Ratio < r.Min.Ratio {
			r.Min = x
		}
	}
	r.Mean = sum / float64(len(keys))
	return r, nil
}

// Perturb returns value moved down and up by fraction: value*(1-fraction) and
// value*(1+fraction). fraction must be in (0,1).
func Perturb(value, fraction float64) (lo, hi float64, err error) {
	if !finite(value) {
		return 0, 0, invalid("non-finite value")
	}
	if !(fraction > 0 && fraction < 1) {
		return 0, 0, invalid("fraction must be in (0,1), got %g", fraction)
	}
	return value * (1 - fraction), value * (1 + fraction), nil
}

// CostRun is one simulation result at a cost multiplier. Multiplier scales
// every trading cost (fees, spread or slippage, funding) relative to the
// nominal model: 1 is nominal, 2 doubles them.
type CostRun struct {
	Multiplier float64
	NetPnL     float64 // net P&L after the scaled costs
	Sharpe     float64 // Sharpe ratio after the scaled costs, in the caller's unit
}

// CostCheck is the outcome of rerunning a strategy at higher costs.
type CostCheck struct {
	Base, Stressed CostRun
	// Factor is Stressed.Multiplier / Base.Multiplier: how many times the
	// nominal costs were tested.
	Factor float64
	// Profitable is true when the stressed run still has positive net P&L.
	Profitable bool
	// SharpeRetention is Stressed.Sharpe / Base.Sharpe, or 0 when the base
	// Sharpe is not positive.
	SharpeRetention float64
}

// CostMultiplierCheck judges a strategy's results at nominal and at stressed
// costs. The stressed multiplier must exceed the base one; both must be
// positive and all numbers finite.
func CostMultiplierCheck(base, stressed CostRun) (CostCheck, error) {
	for name, r := range map[string]CostRun{"base": base, "stressed": stressed} {
		if !finite(r.Multiplier) || !finite(r.NetPnL) || !finite(r.Sharpe) {
			return CostCheck{}, invalid("%s run has a non-finite field", name)
		}
		if !(r.Multiplier > 0) {
			return CostCheck{}, invalid("%s cost multiplier must be positive, got %g", name, r.Multiplier)
		}
	}
	if !(stressed.Multiplier > base.Multiplier) {
		return CostCheck{}, invalid("stressed multiplier %g must exceed the base multiplier %g", stressed.Multiplier, base.Multiplier)
	}
	c := CostCheck{
		Base: base, Stressed: stressed,
		Factor:     stressed.Multiplier / base.Multiplier,
		Profitable: stressed.NetPnL > 0,
	}
	if base.Sharpe > 0 {
		c.SharpeRetention = stressed.Sharpe / base.Sharpe
	}
	return c, nil
}
