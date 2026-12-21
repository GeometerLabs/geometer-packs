package contribution

import (
	"math"
	"time"
)

// Close is an instrument's last close of one UTC day.
type Close struct {
	Day   time.Time
	Price float64
}

// Funding is the funding settled on one UTC day: the rates of the day's
// settlements added up (a fraction of notional, paid by longs to shorts when
// positive).
type Funding struct {
	Day  time.Time
	Rate float64
}

// Factor names, in the order they enter the regression after the book.
const (
	FactorBook   = "book"
	FactorMarket = "market"
	FactorCarry  = "carry"
	FactorTrend  = "trend"
)

// Factors are the generic factors' daily returns, on the days all three are
// defined.
type Factors struct {
	Days   []time.Time
	Market []float64
	Carry  []float64
	Trend  []float64
	// TrendLookbackDays is the trend factor's lookback.
	TrendLookbackDays int
}

const day = 24 * time.Hour

// BuildFactors makes the factors from daily closes and daily funding:
//
//   - market_d = close_d / close_{d-1} - 1, for a day whose previous day has
//     a close;
//   - carry_d = the funding settled on day d (a day with no settlement earns
//     no carry);
//   - trend_d = sign(close_{d-1} / close_{d-1-L} - 1) * market_d, with L the
//     lookback in days: the position is set from what was known at the close
//     before the day, so the factor has no look-ahead.
//
// A day enters when market and trend are both defined. Closes must be on
// increasing UTC midnights with positive prices.
func BuildFactors(closes []Close, funding []Funding, lookbackDays int) (Factors, error) {
	if lookbackDays < 1 {
		return Factors{}, invalid("the trend lookback must be at least 1 day, got %d", lookbackDays)
	}
	price := make(map[time.Time]float64, len(closes))
	for i, c := range closes {
		if !c.Day.Equal(c.Day.UTC().Truncate(day)) {
			return Factors{}, invalid("close %d is not on a UTC midnight", i)
		}
		if i > 0 && !c.Day.After(closes[i-1].Day) {
			return Factors{}, invalid("closes must be on increasing days (close %d)", i)
		}
		if !(c.Price > 0) || math.IsInf(c.Price, 0) {
			return Factors{}, invalid("close %d has a price that is not positive and finite", i)
		}
		price[c.Day.UTC()] = c.Price
	}
	carry := make(map[time.Time]float64, len(funding))
	for i, f := range funding {
		if math.IsNaN(f.Rate) || math.IsInf(f.Rate, 0) {
			return Factors{}, invalid("funding %d is not finite", i)
		}
		carry[f.Day.UTC().Truncate(day)] += f.Rate
	}
	out := Factors{TrendLookbackDays: lookbackDays}
	lookback := time.Duration(lookbackDays) * day
	for _, c := range closes {
		d := c.Day.UTC()
		prev, ok := price[d.Add(-day)]
		if !ok {
			continue
		}
		then, ok := price[d.Add(-day-lookback)]
		if !ok {
			continue
		}
		m := c.Price/prev - 1
		var pos float64
		switch past := prev/then - 1; {
		case past > 0:
			pos = 1
		case past < 0:
			pos = -1
		}
		out.Days = append(out.Days, d)
		out.Market = append(out.Market, m)
		out.Carry = append(out.Carry, carry[d])
		out.Trend = append(out.Trend, pos*m)
	}
	return out, nil
}
