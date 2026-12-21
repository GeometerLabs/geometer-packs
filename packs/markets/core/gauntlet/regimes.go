package gauntlet

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"time"
)

// RegimesVersion names the regime labeller. Change it whenever the labelling
// changes, because reports built on different labellers are not comparable.
//
// regimes/2 adds to regimes/1 a trend label (bull, bear or chop, from the
// t-statistic of the trailing 30-day mean return, which needs no statistic
// of the research period and so labels a live or paper day exactly as it
// would a research day) and the sign of funding, for results by regime. The
// label G4's concentration measure uses is regimes/1's, unchanged: 30-day
// volatility against the research median, crossed with the sign of the
// 30-day return (Label).
const RegimesVersion = "regimes/2"

// regimeWindow is the trailing window of the trend label, in days.
const regimeWindow = 30

// trendBand is the t-statistic of the trailing mean daily log return beyond
// which a day is bull (above) or bear (below the negative); in between it is
// chop. For returns with no drift the statistic is about standard normal, so
// about 38% of such days are chop and 31% each bull and bear.
const trendBand = 0.5

// fundingWindow is the trailing window of the funding label, in days.
const fundingWindow = 7

// Concentration labels (regimes/1), which Label returns.
const (
	HighVolUp   = "high_vol_up"
	HighVolDown = "high_vol_down"
	LowVolUp    = "low_vol_up"
	LowVolDown  = "low_vol_down"
)

// Trend labels.
const (
	Bull = "bull"
	Bear = "bear"
	Chop = "chop"
)

// Funding labels.
const (
	FundingPositive = "funding_positive"
	FundingNegative = "funding_negative"
)

// DailyClose is one day's closing price of the instrument regimes are read
// from: the last close on that UTC day.
type DailyClose struct {
	Day   time.Time
	Close float64
}

// FundingRate is one settled carry or financing rate at its settlement time.
type FundingRate struct {
	At   time.Time
	Rate float64
}

// RegimeDay is the regime of one day. Funding is empty when no rate was
// settled in the funding window.
type RegimeDay struct {
	Trend   string `json:"trend"`
	Funding string `json:"funding,omitempty"`
}

// Regimes labels days with a market regime.
type Regimes struct {
	// Version is RegimesVersion.
	Version string
	// VolMedian is the median trailing volatility (standard deviation of
	// daily returns over the window) over the days labelled, which splits
	// the concentration labels into high and low volatility.
	VolMedian float64
	// Days counts the days with a trend (and concentration) label and
	// FundingDays those with a funding label.
	Days          int
	FundingDays   int
	concentration map[int64]string
	trend         map[int64]string
	funding       map[int64]string
}

// ErrRegimes is wrapped by errors from LabelRegimes and LabelMarket.
var ErrRegimes = errors.New("gauntlet: regimes")

// LabelRegimes labels the trend of each day of a series of daily closes
// (regimes/2), with no funding labels. See LabelMarket.
func LabelRegimes(closes []DailyClose) (*Regimes, error) { return LabelMarket(closes, nil) }

// LabelMarket labels each day of a series of daily closes with its
// concentration label and its trend and, when funding rates are given, the
// sign of funding (regimes/2).
//
// Concentration (Label; regimes/1, unchanged). For a day, the trailing
// window is the 30 daily returns ending that day. The day is high_vol when
// the window's volatility (sample standard deviation of the daily returns)
// is above the median of that volatility over all the days that have a
// window, else low_vol; and up when the 30-day return (that day's close
// over the close 30 days before, less one) is above zero, else down. The
// median is taken over the whole series passed in, which the evaluator
// limits to the research period, so a regime's volatility is judged against
// the market the strategy was researched on and never against the held-out
// period. It is the label of G4's concentration measure: with four buckets
// a strategy that earns in every kind of market keeps each under the 60%
// limit, while the three trend labels, one of which (chop) a trend follower
// loses in, push a genuine trend edge's bull or bear share over it.
//
// Trend. For a day, the window is the 30 daily log returns ending that day,
// which needs the 31 closes of the 31 consecutive days ending on it. The
// statistic is the window's mean return over its standard error (the sample
// standard deviation over the square root of 30): equivalently the 30-day
// log return over sigma times the square root of 30. Above 0.5 the day is
// bull, below -0.5 bear, otherwise chop; a window with no variation is bull
// or bear by the sign of its move, and chop if it did not move. A day
// without a full window, because the series has not run 30 days or a close
// in the window is missing, has no label and is left out of any measure by
// regime.
//
// Funding. The mean of the rates settled on the 7 days ending that day (by
// the UTC day of the settlement) is positive (funding_positive: longs pay
// shorts) or not (funding_negative). A day with no settlement in its window
// has no funding label.
//
// The trend and funding labels depend on their trailing window alone, not
// on the period the series covers. So the labeller labels live and paper
// days exactly as it labels research days, given the 30 days of closes
// before the first day to label. That is how the stage gates use it: pass
// the closes and funding from 31 days before the first day wanted, and read
// the labels with At. (Label's volatility split depends on the median of
// the series passed in, so it is for the research period only.)
func LabelMarket(closes []DailyClose, funding []FundingRate) (*Regimes, error) {
	if len(closes) == 0 {
		return nil, fmt.Errorf("%w: no closes", ErrRegimes)
	}
	for i, c := range closes {
		if !c.Day.Equal(c.Day.UTC().Truncate(Day)) {
			return nil, fmt.Errorf("%w: close %d is not on a UTC midnight", ErrRegimes, i)
		}
		if i > 0 && !c.Day.After(closes[i-1].Day) {
			return nil, fmt.Errorf("%w: closes are not in increasing day order at %d", ErrRegimes, i)
		}
		if !(c.Close > 0) || math.IsInf(c.Close, 0) {
			return nil, fmt.Errorf("%w: close %d is not a positive price", ErrRegimes, i)
		}
	}
	for i, f := range funding {
		if math.IsNaN(f.Rate) || math.IsInf(f.Rate, 0) || f.At.IsZero() {
			return nil, fmt.Errorf("%w: funding rate %d is not a finite rate at a time", ErrRegimes, i)
		}
	}
	first := closes[0].Day
	n := int(closes[len(closes)-1].Day.Sub(first)/Day) + 1
	px := make([]float64, n) // 0 means missing
	for _, c := range closes {
		px[int(c.Day.Sub(first)/Day)] = c.Close
	}
	r := &Regimes{Version: RegimesVersion, concentration: map[int64]string{}, trend: map[int64]string{}, funding: map[int64]string{}}
	type window struct {
		vol, ret float64
	}
	windows := map[int]window{}
	var vols []float64
	for i := regimeWindow; i < n; i++ {
		complete := true
		for j := i - regimeWindow; j <= i; j++ {
			if px[j] == 0 {
				complete = false
				break
			}
		}
		if !complete {
			continue
		}
		var sum, sumsq, simple, simplesq float64
		for j := i - regimeWindow + 1; j <= i; j++ {
			ret := math.Log(px[j] / px[j-1])
			sum += ret
			sumsq += ret * ret
			sr := px[j]/px[j-1] - 1
			simple += sr
			simplesq += sr * sr
		}
		sm := simple / regimeWindow
		w := window{vol: math.Sqrt(math.Max((simplesq-regimeWindow*sm*sm)/(regimeWindow-1), 0)), ret: px[i]/px[i-regimeWindow] - 1}
		windows[i] = w
		vols = append(vols, w.vol)
		mean := sum / regimeWindow
		sd := math.Sqrt(math.Max((sumsq-regimeWindow*mean*mean)/(regimeWindow-1), 0))
		label := Chop
		switch {
		case sd == 0 && sum > 0, sd > 0 && mean/(sd/math.Sqrt(regimeWindow)) > trendBand:
			label = Bull
		case sd == 0 && sum < 0, sd > 0 && mean/(sd/math.Sqrt(regimeWindow)) < -trendBand:
			label = Bear
		}
		r.trend[first.Add(time.Duration(i)*Day).Unix()] = label
	}
	if len(r.trend) == 0 {
		return nil, fmt.Errorf("%w: fewer than %d consecutive days of closes", ErrRegimes, regimeWindow+1)
	}
	r.Days = len(r.trend)
	sort.Float64s(vols)
	r.VolMedian = vols[len(vols)/2]
	if len(vols)%2 == 0 {
		r.VolMedian = (vols[len(vols)/2-1] + vols[len(vols)/2]) / 2
	}
	for i, w := range windows {
		label := LowVolDown
		switch {
		case w.vol > r.VolMedian && w.ret > 0:
			label = HighVolUp
		case w.vol > r.VolMedian:
			label = HighVolDown
		case w.ret > 0:
			label = LowVolUp
		}
		r.concentration[first.Add(time.Duration(i)*Day).Unix()] = label
	}

	// The funding label of each day of the closes' span that has a
	// settlement in its window.
	if len(funding) > 0 {
		type acc struct {
			sum float64
			n   int
		}
		byDay := map[int64]acc{}
		for _, f := range funding {
			d := f.At.UTC().Truncate(Day).Unix()
			a := byDay[d]
			a.sum += f.Rate
			a.n++
			byDay[d] = a
		}
		for i := 0; i < n; i++ {
			day := first.Add(time.Duration(i) * Day)
			var total acc
			for k := 0; k < fundingWindow; k++ {
				a := byDay[day.Add(-time.Duration(k)*Day).Unix()]
				total.sum += a.sum
				total.n += a.n
			}
			if total.n == 0 {
				continue
			}
			label := FundingNegative
			if total.sum/float64(total.n) > 0 {
				label = FundingPositive
			}
			r.funding[day.Unix()] = label
		}
		r.FundingDays = len(r.funding)
	}
	return r, nil
}

// Label returns the concentration label of a day (high_vol_up and so on),
// and false for a day without one. It is the label the concentration
// measure of G4 uses.
func (r *Regimes) Label(day time.Time) (string, bool) {
	if r == nil {
		return "", false
	}
	l, ok := r.concentration[day.UTC().Truncate(Day).Unix()]
	return l, ok
}

// At returns the regime of a day: its trend label and, when known, its
// funding label. It reports false for a day without a trend label.
func (r *Regimes) At(day time.Time) (RegimeDay, bool) {
	if r == nil {
		return RegimeDay{}, false
	}
	d := day.UTC().Truncate(Day).Unix()
	trend, ok := r.trend[d]
	if !ok {
		return RegimeDay{}, false
	}
	return RegimeDay{Trend: trend, Funding: r.funding[d]}, true
}

// RegimeStats summarises a run's days in one regime.
type RegimeStats struct {
	Days int `json:"days"`
	// PnL is the net P&L of those days and Share its share of the net P&L
	// of every labelled day. Share is omitted when that total is not
	// positive, because a share of it would mean nothing.
	PnL   float64  `json:"pnl"`
	Share *float64 `json:"share,omitempty"`
	// Sharpe is the annualised Sharpe ratio of the days' returns taken
	// together (they are not consecutive days); zero with fewer than two.
	Sharpe float64 `json:"sharpe"`
}

// RegimeBreakdown is a run's results by regime: by trend, by funding sign,
// and by both ("bull/funding_positive").
type RegimeBreakdown struct {
	Version  string                 `json:"version"`
	Days     int                    `json:"labelled_days"`
	Trend    map[string]RegimeStats `json:"trend"`
	Funding  map[string]RegimeStats `json:"funding,omitempty"`
	Combined map[string]RegimeStats `json:"combined,omitempty"`
}

// ByRegime splits a run's daily results by regime. Days without a trend
// label are left out. It returns nil when no day of the run is labelled.
func ByRegime(s Series, r *Regimes) *RegimeBreakdown {
	type group struct {
		returns []float64
		pnl     float64
	}
	trend, funding, combined := map[string]*group{}, map[string]*group{}, map[string]*group{}
	add := func(m map[string]*group, label string, ret, pnl float64) {
		g := m[label]
		if g == nil {
			g = &group{}
			m[label] = g
		}
		g.returns = append(g.returns, ret)
		g.pnl += pnl
	}
	var total float64
	days := 0
	for i, d := range s.Days {
		rd, ok := r.At(d)
		if !ok {
			continue
		}
		days++
		total += s.PnL[i]
		add(trend, rd.Trend, s.Returns[i], s.PnL[i])
		if rd.Funding != "" {
			add(funding, rd.Funding, s.Returns[i], s.PnL[i])
			add(combined, rd.Trend+"/"+rd.Funding, s.Returns[i], s.PnL[i])
		}
	}
	if days == 0 {
		return nil
	}
	stats := func(m map[string]*group) map[string]RegimeStats {
		if len(m) == 0 {
			return nil
		}
		out := make(map[string]RegimeStats, len(m))
		for label, g := range m {
			st := RegimeStats{Days: len(g.returns), PnL: g.pnl, Sharpe: AnnualSharpe(g.returns)}
			if total > 0 {
				st.Share = ptr(g.pnl / total)
			}
			out[label] = st
		}
		return out
	}
	return &RegimeBreakdown{Version: r.Version, Days: days, Trend: stats(trend), Funding: stats(funding), Combined: stats(combined)}
}

// RegimeCoverage counts the days of a period in each regime, with no result
// attached. It is all a report says about the regimes of the held-out
// period: which markets the holdout saw, never how a strategy did in each.
type RegimeCoverage struct {
	Version string         `json:"version"`
	Days    int            `json:"labelled_days"`
	Trend   map[string]int `json:"trend"`
	Funding map[string]int `json:"funding,omitempty"`
}

// Coverage counts the labelled days among days, by trend and by funding.
// It returns nil when there is no labeller.
func Coverage(days []time.Time, r *Regimes) *RegimeCoverage {
	if r == nil {
		return nil
	}
	c := &RegimeCoverage{Version: r.Version, Trend: map[string]int{}}
	for _, d := range days {
		rd, ok := r.At(d)
		if !ok {
			continue
		}
		c.Days++
		c.Trend[rd.Trend]++
		if rd.Funding != "" {
			if c.Funding == nil {
				c.Funding = map[string]int{}
			}
			c.Funding[rd.Funding]++
		}
	}
	return c
}
