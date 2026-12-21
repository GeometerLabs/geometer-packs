// From dedun/core/instrument/dated.go, 5 Dec 2026; changes: module path renamed.

package instrument

import (
	"strings"
	"time"

	"github.com/GeometerLabs/markets/core/decimal"
)

// Dated is the identity of a dated instrument split out of its canonical ID:
// the series it belongs to and the terms that pin it within the series.
type Dated struct {
	// Series is the series' canonical ID, venue:kind:PAIR:SETTLE.
	Series ID
	Kind   Kind
	Expiry time.Time
	// Strike and Right are set for options only.
	Strike decimal.Decimal
	Right  Right
}

// SplitDated splits the canonical ID of a future or an option, as
// Spec.CanonicalID writes it, into its series and its expiry, strike and
// right. It reports false for any other ID, or one whose parts do not read.
// It checks the shape only; whether the series exists is for reference data.
func SplitDated(id ID) (Dated, bool) {
	fields := strings.Split(string(id), ":")
	var d Dated
	switch {
	case len(fields) == 5 && Kind(fields[1]) == Future:
		d.Kind = Future
	case len(fields) == 7 && Kind(fields[1]) == Option:
		d.Kind = Option
	default:
		return Dated{}, false
	}
	d.Series = ID(strings.Join(fields[:4], ":"))
	expiry, err := time.Parse(expiryLayout, fields[4])
	if err != nil || expiry.Format(expiryLayout) != fields[4] {
		return Dated{}, false
	}
	d.Expiry = expiry
	if d.Kind == Future {
		return d, true
	}
	strike, err := decimal.Parse(fields[5])
	if err != nil || !strike.IsPositive() {
		return Dated{}, false
	}
	d.Strike = strike
	switch fields[6] {
	case "C":
		d.Right = Call
	case "P":
		d.Right = Put
	default:
		return Dated{}, false
	}
	return d, true
}

// IsSeries reports whether id has the shape of a series ID of a dated kind,
// venue:future:PAIR:SETTLE or venue:option:PAIR:SETTLE: no expiry, strike or
// right.
func IsSeries(id ID) bool {
	fields := strings.Split(string(id), ":")
	return len(fields) == 4 && Kind(fields[1]).Expires()
}

// SeriesPrefix is the prefix every instrument of the series has in its ID.
func SeriesPrefix(series ID) string { return string(series) + ":" }
