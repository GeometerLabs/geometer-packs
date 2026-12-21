package gauntlet_test

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/gauntlet"
)

var d0 = time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

func closesFrom(prices []float64) []gauntlet.DailyClose {
	out := make([]gauntlet.DailyClose, len(prices))
	for i, p := range prices {
		out[i] = gauntlet.DailyClose{Day: d0.Add(time.Duration(i) * gauntlet.Day), Close: p}
	}
	return out
}

// pathOf is the price path that starts at 100 and moves by the given daily
// log returns.
func pathOf(returns ...float64) []float64 {
	logp := math.Log(100)
	out := []float64{math.Exp(logp)}
	for _, r := range returns {
		logp += r
		out = append(out, math.Exp(logp))
	}
	return out
}

// alternating is 30 daily log returns, +x then -y, fifteen of each.
func alternating(x, y float64) []float64 {
	out := make([]float64, 30)
	for i := range out {
		out[i] = x
		if i%2 == 1 {
			out[i] = -y
		}
	}
	return out
}

// Hand-worked: fifteen returns of +x and fifteen of -y have mean (x-y)/2 and
// sample standard deviation (x+y)/2 x sqrt(30/29), so the statistic, the
// mean over sd/sqrt(30), is (x-y)/(x+y) x sqrt(29). With x=0.011 and
// y=0.009 it is 0.1 x sqrt(29) = 0.539, above the band of 0.5: bull. With
// x=0.0105, y=0.0095 it is 0.269: chop. Swapped, -0.539: bear. Thirty equal
// returns have no variation and are bull or bear by their sign; a flat
// window is chop. Only day 30, the first with a full window, is labelled.
func TestTrendLabelsByHand(t *testing.T) {
	if gauntlet.RegimesVersion != "regimes/2" {
		t.Fatalf("labeller %s", gauntlet.RegimesVersion)
	}
	for _, c := range []struct {
		name    string
		returns []float64
		want    string
	}{
		{"bull", alternating(0.011, 0.009), gauntlet.Bull},
		{"chop", alternating(0.0105, 0.0095), gauntlet.Chop},
		{"bear", alternating(0.009, 0.011), gauntlet.Bear},
		{"steady rise", alternating(0.001, -0.001), gauntlet.Bull},
		{"steady fall", alternating(-0.001, 0.001), gauntlet.Bear},
		{"flat", make([]float64, 30), gauntlet.Chop},
	} {
		r, err := gauntlet.LabelRegimes(closesFrom(pathOf(c.returns...)))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if r.Version != gauntlet.RegimesVersion || r.Days != 1 {
			t.Errorf("%s: %s over %d days", c.name, r.Version, r.Days)
		}
		for i := 0; i <= 30; i++ {
			rd, ok := r.At(d0.Add(time.Duration(i) * gauntlet.Day))
			got := rd.Trend
			switch {
			case i < 30 && ok:
				t.Errorf("%s: day %d is warm-up and was labelled %q", c.name, i, got)
			case i == 30 && (!ok || got != c.want):
				t.Errorf("%s: day 30 = %q (%v), want %q", c.name, got, ok, c.want)
			}
		}
	}
}

// The band sits at a t-statistic of 0.5: (x-y)/(x+y) x sqrt(29) = 0.5 at a
// ratio of 0.0928. Just either side of it, the label changes.
func TestTrendBandIsATStatisticOfOneHalf(t *testing.T) {
	ratio := 0.5 / math.Sqrt(29)
	for _, c := range []struct {
		eps  float64
		want string
	}{{+1e-6, gauntlet.Bull}, {-1e-6, gauntlet.Chop}} {
		q := ratio + c.eps
		// x - y = q (x + y) with x + y = 0.02.
		x, y := 0.01*(1+q), 0.01*(1-q)
		r, err := gauntlet.LabelRegimes(closesFrom(pathOf(alternating(x, y)...)))
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := r.At(d0.Add(30 * gauntlet.Day)); got.Trend != c.want {
			t.Errorf("ratio %.7f: %q, want %q", q, got, c.want)
		}
	}
}

// The concentration labels are regimes/1's. Hand-worked: 30 flat days at 100 (days 0 to 29), then 100, 110, 99, 99 on
// days 30 to 33. Four days have a full 30-return window.
//
//	day 30: all returns 0                      vol 0,       30-day return 0
//	day 31: returns 0 x29 and +0.1             vol 0.01826, 30-day return +0.10
//	day 32: returns 0 x28, +0.1 and -0.1       vol 0.02626, 30-day return -0.01
//	day 33: returns 0 x28... the same two      vol 0.02626, 30-day return -0.01
//
// (0.1 and -0.1 give mean 0 and variance 0.02/29; 0.1 alone gives
// (0.01 - 30 * (0.1/30)^2) / 29.) The median of the four vols is
// (0.01826 + 0.02626) / 2 = 0.02226.
func TestLabelRegimesByHand(t *testing.T) {
	prices := make([]float64, 34)
	for i := range prices {
		prices[i] = 100
	}
	prices[31], prices[32], prices[33] = 110, 99, 99
	r, err := gauntlet.LabelRegimes(closesFrom(prices))
	if err != nil {
		t.Fatal(err)
	}
	wantVar := (0.01 - 30*math.Pow(0.1/30, 2)) / 29
	wantMid := (math.Sqrt(wantVar) + math.Sqrt(0.02/29)) / 2
	if math.Abs(r.VolMedian-wantMid) > 1e-12 || r.Days != 4 || r.Version != gauntlet.RegimesVersion {
		t.Errorf("median %g over %d days (%s), want %g over 4", r.VolMedian, r.Days, r.Version, wantMid)
	}
	want := map[int]string{30: gauntlet.LowVolDown, 31: gauntlet.LowVolUp, 32: gauntlet.HighVolDown, 33: gauntlet.HighVolDown}
	for i := 0; i < 34; i++ {
		got, ok := r.Label(d0.Add(time.Duration(i) * gauntlet.Day))
		if w, labelled := want[i]; labelled {
			if !ok || got != w {
				t.Errorf("day %d = %q (%v), want %q", i, got, ok, w)
			}
		} else if ok {
			t.Errorf("day %d is warm-up and was labelled %q", i, got)
		}
	}
}

// A missing close takes out every window that contains it. With day 40
// missing from 70 days, the windows ending on days 40 to 69 all contain it;
// only days 30 to 39 have a full window.
func TestLabelRegimesNeedACompleteWindow(t *testing.T) {
	prices := make([]float64, 70)
	for i := range prices {
		prices[i] = 100 + float64(i%7)
	}
	closes := closesFrom(prices)
	gap := append(append([]gauntlet.DailyClose{}, closes[:40]...), closes[41:]...)
	r, err := gauntlet.LabelRegimes(gap)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 70; i++ {
		_, ok := r.Label(d0.Add(time.Duration(i) * gauntlet.Day))
		if want := i >= 30 && i <= 39; ok != want {
			t.Errorf("day %d labelled=%v, want %v", i, ok, want)
		}
	}
}

// The funding label is the sign of the mean rate settled over the 7 days
// ending on the day. In units of 0.0001, rates are +3 once on day 30 and once
// on day 31, and -1 three times a day on days 33 to 36:
//
//	day 30: +3                        mean +3     positive
//	day 31: +3 +3                     mean +3     positive
//	day 33: +3 +3 -1 -1 -1            mean +0.6   positive
//	day 34: +3 +3 and six -1          mean 0      not positive: negative
//	day 37: days 31-37, +3 and -1 x12 mean -9/13  negative
//	day 42: days 36-42, -1 x3         mean -1     negative
//	day 43: days 37-43 hold nothing               no label
//
// So days 30 to 42 have a funding label and no other day does.
func TestFundingLabelIsTheSignOfTheWeeksMean(t *testing.T) {
	prices := make([]float64, 50)
	for i := range prices {
		prices[i] = 100 + float64(i%3)
	}
	at := func(day, hour int) time.Time {
		return d0.Add(time.Duration(day)*gauntlet.Day + time.Duration(hour)*time.Hour)
	}
	funding := []gauntlet.FundingRate{{At: at(30, 0), Rate: 0.0003}, {At: at(31, 8), Rate: 0.0003}}
	for day := 33; day <= 36; day++ {
		for _, h := range []int{0, 8, 16} {
			funding = append(funding, gauntlet.FundingRate{At: at(day, h), Rate: -0.0001})
		}
	}
	r, err := gauntlet.LabelMarket(closesFrom(prices), funding)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{
		29: "", 30: gauntlet.FundingPositive, 31: gauntlet.FundingPositive, 33: gauntlet.FundingPositive,
		34: gauntlet.FundingNegative, 37: gauntlet.FundingNegative, 38: gauntlet.FundingNegative, 42: gauntlet.FundingNegative,
		43: "", 44: "",
	}
	for day, w := range want {
		rd, ok := r.At(d0.Add(time.Duration(day) * gauntlet.Day))
		if day < 30 {
			if ok {
				t.Errorf("day %d has a trend label in warm-up", day)
			}
			continue
		}
		if !ok || rd.Funding != w {
			t.Errorf("day %d: %+v (%v), want funding %q", day, rd, ok, w)
		}
	}
	if r.FundingDays != 13 {
		t.Errorf("%d days with a funding label, want 13 (days 30 to 42)", r.FundingDays)
	}
}

// The breakdown by regime adds up the run's days by hand: day 29 has no
// label, days 30 and 31 are bull and earn 30 and 10, and a fall of 20% on
// day 32 makes it bear, losing 20; the labelled total is 20, so the bull
// share is 2 and the bear share -1. Funding settled once, on day 30, so all
// three labelled days are funding_positive.
func TestByRegimeAndCoverage(t *testing.T) {
	returns := alternating(0.011, 0.009)
	returns = append(returns, 0.011, -0.2)
	prices := pathOf(returns...)
	funding := []gauntlet.FundingRate{{At: d0.Add(30 * gauntlet.Day), Rate: 0.0001}}
	r, err := gauntlet.LabelMarket(closesFrom(prices), funding)
	if err != nil {
		t.Fatal(err)
	}
	days := []time.Time{d0.Add(29 * gauntlet.Day), d0.Add(30 * gauntlet.Day), d0.Add(31 * gauntlet.Day), d0.Add(32 * gauntlet.Day)}
	labels := make([]string, len(days))
	for i, d := range days {
		rd, _ := r.At(d)
		labels[i] = rd.Trend
	}
	if labels[0] != "" || labels[1] != gauntlet.Bull || labels[2] != gauntlet.Bull || labels[3] != gauntlet.Bear {
		t.Fatalf("labels = %q", labels)
	}
	s, err := gauntlet.NewSeries(days, []float64{0.5, 0.003, 0.001, -0.002}, []float64{999, 30, 10, -20})
	if err != nil {
		t.Fatal(err)
	}
	b := gauntlet.ByRegime(s, r)
	if b == nil || b.Days != 3 || b.Version != "regimes/2" {
		t.Fatalf("breakdown = %+v", b)
	}
	bull, bear := b.Trend[gauntlet.Bull], b.Trend[gauntlet.Bear]
	if bull.Days != 2 || bull.PnL != 40 || bull.Share == nil || *bull.Share != 2 || bear.Days != 1 || bear.PnL != -20 || *bear.Share != -1 {
		t.Errorf("trend = %+v / %+v", bull, bear)
	}
	if f := b.Funding[gauntlet.FundingPositive]; f.Days != 3 || len(b.Funding) != 1 {
		t.Errorf("funding = %+v", b.Funding)
	}
	if c := b.Combined["bull/funding_positive"]; c.Days != 2 || c.PnL != 40 {
		t.Errorf("combined = %+v", b.Combined)
	}
	cov := gauntlet.Coverage(days, r)
	if cov.Days != 3 || cov.Trend[gauntlet.Bull] != 2 || cov.Trend[gauntlet.Bear] != 1 || cov.Funding[gauntlet.FundingPositive] != 3 {
		t.Errorf("coverage = %+v", cov)
	}
	if gauntlet.Coverage(days, nil) != nil {
		t.Error("coverage without a labeller")
	}
}

func TestLabelRegimesRejectsBadInput(t *testing.T) {
	short := closesFrom(make([]float64, 5))
	for i := range short {
		short[i].Close = 100
	}
	if _, err := gauntlet.LabelRegimes(short); !errors.Is(err, gauntlet.ErrRegimes) {
		t.Errorf("too short: %v", err)
	}
	if _, err := gauntlet.LabelRegimes(nil); !errors.Is(err, gauntlet.ErrRegimes) {
		t.Errorf("empty: %v", err)
	}
	bad := closesFrom([]float64{100, -1})
	if _, err := gauntlet.LabelRegimes(bad); !errors.Is(err, gauntlet.ErrRegimes) {
		t.Errorf("negative price: %v", err)
	}
	ok := closesFrom(pathOf(make([]float64, 30)...))
	if _, err := gauntlet.LabelMarket(ok, []gauntlet.FundingRate{{At: d0, Rate: math.NaN()}}); !errors.Is(err, gauntlet.ErrRegimes) {
		t.Errorf("NaN funding: %v", err)
	}
	var r *gauntlet.Regimes
	if _, ok := r.Label(d0); ok {
		t.Error("a nil labeller labelled a day")
	}
	if _, ok := r.At(d0); ok {
		t.Error("a nil labeller labelled a day")
	}
}
