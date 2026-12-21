package contribution

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

func near(a, b, tol float64) bool { return math.Abs(a-b) <= tol }

var day0 = time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC)

func days(n int) []time.Time {
	out := make([]time.Time, n)
	for i := range out {
		out[i] = day0.Add(time.Duration(i) * day)
	}
	return out
}

// ---- the regression ----------------------------------------------------------------

func TestFitRecoversExactCoefficients(t *testing.T) {
	rng := resample.NewSource(3)
	n := 200
	x1, x2, y := make([]float64, n), make([]float64, n), make([]float64, n)
	for i := range n {
		x1[i], x2[i] = rng.NormFloat64(), rng.NormFloat64()+0.3*x1[i]
		y[i] = 0.002 + 0.5*x1[i] - 0.2*x2[i]
	}
	fit, err := Fit(y, [][]float64{x1, x2})
	if err != nil {
		t.Fatal(err)
	}
	if !near(fit.Intercept, 0.002, 1e-12) || !near(fit.Slopes[0], 0.5, 1e-12) || !near(fit.Slopes[1], -0.2, 1e-12) || !near(fit.R2, 1, 1e-12) {
		t.Errorf("%+v", fit)
	}
}

// One regressor: the slope is cov/var and the intercept's standard error is
// s * sqrt(1/n + xbar^2 / Sxx), the textbook formulas.
func TestFitMatchesTheSimpleRegressionFormulas(t *testing.T) {
	x := []float64{1, 2, 3, 4, 5, 6, 7, 8}
	y := []float64{1.2, 1.9, 3.4, 3.8, 5.3, 5.9, 7.2, 7.7}
	fit, err := Fit(y, [][]float64{x})
	if err != nil {
		t.Fatal(err)
	}
	xm, ym := mean(x), mean(y)
	var sxx, sxy float64
	for i := range x {
		sxx += (x[i] - xm) * (x[i] - xm)
		sxy += (x[i] - xm) * (y[i] - ym)
	}
	b := sxy / sxx
	a := ym - b*xm
	var ssr float64
	for i := range x {
		e := y[i] - a - b*x[i]
		ssr += e * e
	}
	s := math.Sqrt(ssr / float64(len(x)-2))
	if !near(fit.Slopes[0], b, 1e-12) || !near(fit.Intercept, a, 1e-12) || !near(fit.ResidualSD, s, 1e-12) ||
		!near(fit.InterceptSE, s*math.Sqrt(1/float64(len(x))+xm*xm/sxx), 1e-12) {
		t.Errorf("%+v; want a %g b %g s %g", fit, a, b, s)
	}
}

func TestFitRefusesWhatItCannotFit(t *testing.T) {
	x := []float64{1, 2, 3, 4, 5}
	if _, err := Fit([]float64{1, 2, 3, 4, 6}, [][]float64{x, {2, 4, 6, 8, 10}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("collinear regressors: %v", err)
	}
	if _, err := Fit([]float64{1, 2}, [][]float64{{1, 2}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("too few observations: %v", err)
	}
	if _, err := Fit([]float64{1, 2, math.NaN(), 4}, [][]float64{{1, 2, 3, 4}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("NaN: %v", err)
	}
}

// ---- the factors -------------------------------------------------------------------

func TestFactorsFromClosesAndFunding(t *testing.T) {
	d := days(6)
	closes := []Close{{d[0], 100}, {d[1], 110}, {d[2], 99}, {d[3], 108.9}, {d[4], 98.01}, {d[5], 98.01}}
	funding := []Funding{{d[3], 0.0001}, {d[3].Add(8 * time.Hour), 0.0002}, {d[4].Add(16 * time.Hour), -0.0001}}
	f, err := BuildFactors(closes, funding, 2)
	if err != nil {
		t.Fatal(err)
	}
	// Day 3 is the first with a close the day before (day 2) and two days
	// before that (day 0).
	if len(f.Days) != 3 || !f.Days[0].Equal(d[3]) {
		t.Fatalf("days %v", f.Days)
	}
	// Day 3: market 108.9/99 - 1 = 0.1; past return 99/100 - 1 < 0, so short.
	// Day 4: market 98.01/108.9 - 1 = -0.1; past 108.9/110 - 1 < 0, short.
	// Day 5: market 0; past 98.01/99 - 1 < 0.
	wantM := []float64{0.1, -0.1, 0}
	wantT := []float64{-0.1, 0.1, 0}
	wantC := []float64{0.0003, -0.0001, 0}
	for i := range 3 {
		if !near(f.Market[i], wantM[i], 1e-12) || !near(f.Trend[i], wantT[i], 1e-12) || !near(f.Carry[i], wantC[i], 1e-15) {
			t.Errorf("day %d: market %g trend %g carry %g", i, f.Market[i], f.Trend[i], f.Carry[i])
		}
	}
	if _, err := BuildFactors(closes, nil, 0); !errors.Is(err, ErrInvalid) {
		t.Error("a lookback of zero")
	}
	if _, err := BuildFactors([]Close{{d[1], 1}, {d[0], 1}}, nil, 1); !errors.Is(err, ErrInvalid) {
		t.Error("closes out of order")
	}
	if _, err := BuildFactors([]Close{{d[0].Add(time.Hour), 1}}, nil, 1); !errors.Is(err, ErrInvalid) {
		t.Error("a close off midnight")
	}
}

// A gap in the closes leaves out the days it touches; nothing is filled in.
func TestFactorsSkipDaysAroundAGap(t *testing.T) {
	d := days(8)
	var closes []Close
	for i, x := range d {
		if i == 4 {
			continue
		}
		closes = append(closes, Close{x, 100 + float64(i)})
	}
	f, err := BuildFactors(closes, nil, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range f.Days {
		if x.Equal(d[4]) || x.Equal(d[5]) || x.Equal(d[6]) {
			// day 5 has no previous close; day 6's lookback close is day 4.
			t.Errorf("day %s should be left out", x.Format(time.DateOnly))
		}
	}
}

// ---- the contribution --------------------------------------------------------------

// world makes factor series and a candidate built from them.
type world struct {
	f    Factors
	days []time.Time
}

func newWorld(n int, seed uint64) world {
	rng := resample.NewSource(seed)
	w := world{days: days(n)}
	w.f = Factors{Days: w.days, TrendLookbackDays: 30}
	for range n {
		m := 0.03 * rng.NormFloat64()
		w.f.Market = append(w.f.Market, m)
		w.f.Carry = append(w.f.Carry, 0.0003+0.0002*rng.NormFloat64())
		// A trend factor with a positive mean, so a strategy that only holds
		// it has a good standalone Sharpe ratio.
		w.f.Trend = append(w.f.Trend, 0.002+0.02*rng.NormFloat64())
	}
	return w
}

func TestResidualSharpeFindsAPlantedAlpha(t *testing.T) {
	const n = 1000
	w := newWorld(n, 5)
	rng := resample.NewSource(6)
	y := make([]float64, n)
	for i := range y {
		y[i] = 0.001 + 0.5*w.f.Market[i] + 0.3*w.f.Trend[i] + 0.01*rng.NormFloat64()
	}
	r, err := Assess(Input{Days: w.days, Returns: y, Factors: w.f, Book: EmptyBook(), PeriodsPerYear: 365})
	if err != nil {
		t.Fatal(err)
	}
	// The planted alpha is 0.001 a day against residual noise of 0.01: an
	// appraisal ratio of 0.1 * sqrt(365) = 1.91. Its estimate has a standard
	// error of about sqrt(365/1000) = 0.6.
	if !near(r.ResidualSharpe, 1.91, 3*0.6) || r.ResidualSharpe <= 0 {
		t.Errorf("residual Sharpe %g", r.ResidualSharpe)
	}
	if !near(r.Betas[FactorMarket], 0.5, 0.05) || !near(r.Betas[FactorTrend], 0.3, 0.1) || !near(r.ResidualSD, 0.01, 0.001) {
		t.Errorf("betas %v, residual sd %g", r.Betas, r.ResidualSD)
	}
	if r.Days != n || r.From != "2023-01-01" || len(r.Factors) != 3 || r.Book.Members != 0 || r.Book.Correlation != nil {
		t.Errorf("%+v", r)
	}
	// The intercept's standard error, from the inverse of the full X'X with
	// the intercept column (Gauss-Jordan here, Cholesky of the centred
	// matrix in Fit): se(a) = s * sqrt([(X'X)^-1]_00).
	cols := [][]float64{make([]float64, n), w.f.Market, w.f.Carry, w.f.Trend}
	for i := range cols[0] {
		cols[0][i] = 1
	}
	inv := invert(gram(cols))
	if want := r.AlphaPerDay / (r.ResidualSD * math.Sqrt(inv[0][0])); !near(r.AlphaT, want, 1e-6*math.Abs(want)) {
		t.Errorf("alpha t %g, want %g", r.AlphaT, want)
	}
}

func gram(cols [][]float64) [][]float64 {
	k := len(cols)
	g := make([][]float64, k)
	for a := range k {
		g[a] = make([]float64, k)
		for b := range k {
			for i := range cols[a] {
				g[a][b] += cols[a][i] * cols[b][i]
			}
		}
	}
	return g
}

// invert is Gauss-Jordan elimination with partial pivoting.
func invert(m [][]float64) [][]float64 {
	k := len(m)
	a := make([][]float64, k)
	for i := range k {
		a[i] = append(append([]float64{}, m[i]...), make([]float64, k)...)
		a[i][k+i] = 1
	}
	for c := range k {
		p := c
		for r := c + 1; r < k; r++ {
			if math.Abs(a[r][c]) > math.Abs(a[p][c]) {
				p = r
			}
		}
		a[c], a[p] = a[p], a[c]
		piv := a[c][c]
		for j := range a[c] {
			a[c][j] /= piv
		}
		for r := range k {
			if r != c {
				f := a[r][c]
				for j := range a[r] {
					a[r][j] -= f * a[c][j]
				}
			}
		}
	}
	out := make([][]float64, k)
	for i := range k {
		out[i] = a[i][k:]
	}
	return out
}

// A strategy that only holds the generic trend factor has a high standalone
// Sharpe ratio and no residual one: it is not promoted on what any desk has.
func TestAFactorCopyHasNoResidualSharpe(t *testing.T) {
	const n = 1000
	w := newWorld(n, 9)
	rng := resample.NewSource(10)
	y := make([]float64, n)
	for i := range y {
		y[i] = 0.8*w.f.Trend[i] + 0.002*rng.NormFloat64()
	}
	standalone := mean(y) / sd(y) * math.Sqrt(365)
	r, err := Assess(Input{Days: w.days, Returns: y, Factors: w.f, Book: EmptyBook(), PeriodsPerYear: 365})
	if err != nil {
		t.Fatal(err)
	}
	if standalone < 1 || math.Abs(r.ResidualSharpe) > 3*math.Sqrt(365.0/n) {
		t.Errorf("standalone Sharpe %g, residual Sharpe %g", standalone, r.ResidualSharpe)
	}
}

func bookOf(w world, returns []float64, weight float64, name string) Member {
	m := Member{Name: name, Source: "test", Weight: weight}
	for i, d := range w.days {
		m.Days = append(m.Days, d.Format(time.DateOnly))
		m.Returns = append(m.Returns, returns[i])
	}
	return m
}

func TestTheBookIsARegressorAndIsComparedWith(t *testing.T) {
	const n = 800
	w := newWorld(n, 12)
	rng := resample.NewSource(13)
	live := make([]float64, n)
	for i := range live {
		live[i] = 0.0008 + 0.01*rng.NormFloat64()
	}
	book := Book{Version: BookVersion, Members: []Member{bookOf(w, live, 1, "live-1")}}

	// A near copy of the book: correlated, adds nothing.
	copyOf := make([]float64, n)
	// An independent edge: uncorrelated, improves the book.
	fresh := make([]float64, n)
	for i := range copyOf {
		copyOf[i] = live[i] + 0.002*rng.NormFloat64()
		fresh[i] = 0.0008 + 0.01*rng.NormFloat64()
	}
	c, err := Assess(Input{Days: w.days, Returns: copyOf, Factors: w.f, Book: book, PeriodsPerYear: 365})
	if err != nil {
		t.Fatal(err)
	}
	f, err := Assess(Input{Days: w.days, Returns: fresh, Factors: w.f, Book: book, PeriodsPerYear: 365})
	if err != nil {
		t.Fatal(err)
	}
	if c.Book.Correlation == nil || *c.Book.Correlation < 0.95 || f.Book.Correlation == nil || math.Abs(*f.Book.Correlation) > 0.15 {
		t.Fatalf("correlations %v %v", c.Book.Correlation, f.Book.Correlation)
	}
	if c.Factors[0] != FactorBook || !near(c.Betas[FactorBook], 1, 0.05) {
		t.Errorf("the copy's betas %v", c.Betas)
	}
	// Two independent edges of equal Sharpe ratio combined at equal risk
	// improve the Sharpe ratio by about sqrt(2); the copy barely moves it.
	if *f.Book.SharpeGain < 0.2*(*f.Book.Sharpe) || *c.Book.SharpeGain > *f.Book.SharpeGain {
		t.Errorf("gains: fresh %g, copy %g (book %g)", *f.Book.SharpeGain, *c.Book.SharpeGain, *f.Book.Sharpe)
	}
	if *f.Book.CandidateWeight <= 0 || f.Book.Members != 1 || f.Book.SHA256 != book.SHA256() {
		t.Errorf("%+v", f.Book)
	}
}

func TestAFactorWithoutVarianceIsDroppedAndNamed(t *testing.T) {
	const n = 300
	w := newWorld(n, 21)
	for i := range w.f.Carry {
		w.f.Carry[i] = 0 // a spot instrument has no funding
	}
	rng := resample.NewSource(22)
	y := make([]float64, n)
	for i := range y {
		y[i] = 0.0005 + 0.01*rng.NormFloat64()
	}
	r, err := Assess(Input{Days: w.days, Returns: y, Factors: w.f, Book: EmptyBook(), PeriodsPerYear: 365})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Dropped[FactorCarry]; !ok || len(r.Factors) != 2 {
		t.Errorf("factors %v dropped %v", r.Factors, r.Dropped)
	}
}

func TestTooFewCommonDaysIsAnError(t *testing.T) {
	w := newWorld(100, 1)
	y := make([]float64, 100)
	for i := range y {
		y[i] = 0.001 * float64(i%7)
	}
	// The candidate's days are after the factors' end, except a few.
	later := make([]time.Time, 100)
	for i := range later {
		later[i] = w.days[i].Add(90 * day)
	}
	if _, err := Assess(Input{Days: later, Returns: y, Factors: w.f, Book: EmptyBook(), PeriodsPerYear: 365}); !errors.Is(err, ErrInvalid) {
		t.Errorf("%v", err)
	}
}

// ---- the book file -----------------------------------------------------------------

func TestBookDecodingIsStrict(t *testing.T) {
	good := `{"version": 1, "members": [{"name": "a", "source": "reports/x", "weight": 0.5, "days": ["2024-01-01", "2024-01-02"], "returns": [0.01, -0.02]}]}`
	if _, err := DecodeBook([]byte(good)); err != nil {
		t.Fatal(err)
	}
	for name, doc := range map[string]string{
		"unknown field":   `{"version": 1, "members": [], "extra": 1}`,
		"trailing data":   `{"version": 1, "members": []} {}`,
		"no members":      `{"version": 1}`,
		"wrong version":   `{"version": 2, "members": []}`,
		"duplicate name":  strings.Replace(`{"version": 1, "members": [M, M]}`, "M", `{"name": "a", "source": "", "weight": 1, "days": ["2024-01-01"], "returns": [0]}`, 2),
		"zero weight":     `{"version": 1, "members": [{"name": "a", "source": "", "weight": 0, "days": ["2024-01-01"], "returns": [0]}]}`,
		"days unordered":  `{"version": 1, "members": [{"name": "a", "source": "", "weight": 1, "days": ["2024-01-02", "2024-01-01"], "returns": [0, 0]}]}`,
		"bad day":         `{"version": 1, "members": [{"name": "a", "source": "", "weight": 1, "days": ["2024-1-1"], "returns": [0]}]}`,
		"length mismatch": `{"version": 1, "members": [{"name": "a", "source": "", "weight": 1, "days": ["2024-01-01"], "returns": [0, 1]}]}`,
		"total loss":      `{"version": 1, "members": [{"name": "a", "source": "", "weight": 1, "days": ["2024-01-01"], "returns": [-1]}]}`,
	} {
		if _, err := DecodeBook([]byte(doc)); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The hash names the book's content: key order and spacing in the file do
// not change it, a weight does, and the empty book has one fixed hash.
func TestBookHashNamesItsContent(t *testing.T) {
	a, _ := DecodeBook([]byte(`{"version": 1, "members": [{"name": "a", "source": "s", "weight": 0.5, "days": ["2024-01-01"], "returns": [0.01]}]}`))
	b, _ := DecodeBook([]byte(`{"members":[{"returns":[0.01],"days":["2024-01-01"],"weight":0.5,"source":"s","name":"a"}],"version":1}`))
	c, _ := DecodeBook([]byte(`{"version": 1, "members": [{"name": "a", "source": "s", "weight": 0.6, "days": ["2024-01-01"], "returns": [0.01]}]}`))
	if a.SHA256() != b.SHA256() || a.SHA256() == c.SHA256() || len(a.SHA256()) != 64 {
		t.Errorf("%s %s %s", a.SHA256(), b.SHA256(), c.SHA256())
	}
	e, _ := DecodeBook([]byte(`{"version": 1, "members": []}`))
	if e.SHA256() != EmptyBook().SHA256() || !e.Empty() {
		t.Error("the empty book has two hashes")
	}
	if got := EmptyBook().SHA256(); got != EmptyBookSHA256 {
		t.Errorf("the empty book's hash is %s, the constant says %s", got, EmptyBookSHA256)
	}
}

func TestBookSeriesIsTheWeightedSumOfItsMembers(t *testing.T) {
	b := Book{Version: 1, Members: []Member{
		{Name: "a", Weight: 0.5, Days: []string{"2024-01-01", "2024-01-02"}, Returns: []float64{0.02, 0.04}},
		{Name: "b", Weight: 1, Days: []string{"2024-01-02", "2024-01-03"}, Returns: []float64{0.01, -0.01}},
	}}
	d, r := b.Series()
	want := []float64{0.01, 0.03, -0.01}
	if len(d) != 3 || d[0].Format(time.DateOnly) != "2024-01-01" {
		t.Fatalf("%v", d)
	}
	for i := range want {
		if !near(r[i], want[i], 1e-15) {
			t.Errorf("day %d: %g, want %g", i, r[i], want[i])
		}
	}
}

// A series that is constant in truth but not to the last bit is still flat:
// a carry factor fixed at one rate explains nothing and is dropped, not fitted
// with a huge slope.
func TestAConstantFactorIsFlatDespiteRounding(t *testing.T) {
	const n = 200
	w := newWorld(n, 31)
	for i := range w.f.Carry {
		w.f.Carry[i] = 0.0001
	}
	rng := resample.NewSource(32)
	y := make([]float64, n)
	for i := range y {
		y[i] = 0.0005 + 0.01*rng.NormFloat64()
	}
	r, err := Assess(Input{Days: w.days, Returns: y, Factors: w.f, Book: EmptyBook(), PeriodsPerYear: 365})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Dropped[FactorCarry]; !ok {
		t.Errorf("a constant carry was fitted: betas %v", r.Betas)
	}
	if _, ok := Correlation(y, w.f.Carry); ok {
		t.Error("a correlation with a constant")
	}
}
