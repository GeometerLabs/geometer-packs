package contribution

import (
	"math"
	"time"
)

// MinDays is the fewest days, common to the candidate, the factors and the
// book, that a contribution is measured over.
const MinDays = 60

// Input is what Assess measures from.
type Input struct {
	// Days (UTC midnights, increasing) and Returns are the candidate's daily
	// returns.
	Days    []time.Time
	Returns []float64
	Factors Factors
	Book    Book
	// PeriodsPerYear annualises the Sharpe ratios (365 for daily returns of
	// markets that never close).
	PeriodsPerYear int
}

// Result is the candidate's contribution.
type Result struct {
	// Days is the size of the sample, From and To its first and last day.
	Days int    `json:"days"`
	From string `json:"from"`
	To   string `json:"to"`
	// Factors are the regressors used, in order; Dropped the ones left out
	// and why.
	Factors []string          `json:"factors"`
	Dropped map[string]string `json:"dropped,omitempty"`
	// AlphaPerDay is the intercept, AlphaT its t-statistic; Betas the slopes
	// by factor; R2 the share of the variance the factors explain.
	AlphaPerDay float64            `json:"alpha_per_day"`
	AlphaT      float64            `json:"alpha_t"`
	Betas       map[string]float64 `json:"betas"`
	R2          float64            `json:"r2"`
	// ResidualSD is the standard deviation of the residuals per day, and
	// ResidualSharpe the annualised appraisal ratio alpha / ResidualSD.
	ResidualSD        float64   `json:"residual_sd_per_day"`
	ResidualSharpe    float64   `json:"residual_sharpe"`
	TrendLookbackDays int       `json:"trend_lookback_days"`
	Book              BookStats `json:"book"`
}

// BookStats is the candidate against the reference book.
type BookStats struct {
	SHA256  string `json:"sha256"`
	Members int    `json:"members"`
	// Correlation is Pearson's correlation of the candidate's returns with
	// the book's. Sharpe and CombinedSharpe are the book's annualised Sharpe
	// ratio without and with the candidate, added at CandidateWeight, and
	// SharpeGain the difference. All are absent for an empty book.
	Correlation     *float64 `json:"correlation,omitempty"`
	Sharpe          *float64 `json:"sharpe,omitempty"`
	CombinedSharpe  *float64 `json:"combined_sharpe,omitempty"`
	SharpeGain      *float64 `json:"sharpe_gain,omitempty"`
	CandidateWeight *float64 `json:"candidate_weight,omitempty"`
}

// Assess regresses the candidate on the book and the factors over the days
// they share and measures what is left (see the package comment).
//
// The candidate joins the book with weight
//
//	lambda = sd(book) / (members * sd(candidate))
//
// so that it carries one member's share of the book's volatility; the change
// in the book's Sharpe ratio is SR(book + lambda * candidate) - SR(book).
func Assess(in Input) (Result, error) {
	if len(in.Days) != len(in.Returns) {
		return Result{}, invalid("%d days and %d returns", len(in.Days), len(in.Returns))
	}
	if in.PeriodsPerYear < 1 {
		return Result{}, invalid("periods per year must be at least 1")
	}
	if err := in.Book.Validate(); err != nil {
		return Result{}, err
	}
	f := in.Factors
	if len(f.Market) != len(f.Days) || len(f.Carry) != len(f.Days) || len(f.Trend) != len(f.Days) {
		return Result{}, invalid("the factors are not aligned")
	}
	at := make(map[time.Time]int, len(f.Days))
	for i, d := range f.Days {
		at[d.UTC()] = i
	}
	book := map[time.Time]float64{}
	bookDays, bookReturns := in.Book.Series()
	for i, d := range bookDays {
		book[d] = bookReturns[i]
	}
	withBook := !in.Book.Empty()

	var y, bk, mk, ca, tr []float64
	var first, last time.Time
	for i, d := range in.Days {
		d = d.UTC()
		j, ok := at[d]
		if !ok {
			continue
		}
		b, inBook := book[d]
		if withBook && !inBook {
			continue
		}
		if !finite(in.Returns[i]) {
			return Result{}, invalid("return %d is not finite", i)
		}
		if len(y) == 0 {
			first = d
		}
		last = d
		y = append(y, in.Returns[i])
		bk = append(bk, b)
		mk = append(mk, f.Market[j])
		ca = append(ca, f.Carry[j])
		tr = append(tr, f.Trend[j])
	}
	if len(y) < MinDays {
		what := "the factors"
		if withBook {
			what = "the factors and the reference book"
		}
		return Result{}, invalid("the candidate shares %d days with %s; at least %d are needed", len(y), what, MinDays)
	}
	if flat(y) {
		return Result{}, invalid("the candidate's returns do not vary")
	}

	res := Result{
		Days: len(y), From: first.Format(time.DateOnly), To: last.Format(time.DateOnly),
		Factors: []string{}, Betas: map[string]float64{}, TrendLookbackDays: f.TrendLookbackDays,
		Book: BookStats{SHA256: in.Book.SHA256(), Members: len(in.Book.Members)},
	}
	type column struct {
		name string
		x    []float64
	}
	var cols []column
	if withBook {
		cols = append(cols, column{FactorBook, bk})
	}
	cols = append(cols, column{FactorMarket, mk}, column{FactorCarry, ca}, column{FactorTrend, tr})
	var x [][]float64
	for _, c := range cols {
		if flat(c.x) {
			if res.Dropped == nil {
				res.Dropped = map[string]string{}
			}
			res.Dropped[c.name] = "no variance over the sample, so it cannot explain anything"
			continue
		}
		res.Factors = append(res.Factors, c.name)
		x = append(x, c.x)
	}
	fit, err := Fit(y, x)
	if err != nil {
		return Result{}, err
	}
	if !(fit.ResidualSD > 0) {
		return Result{}, invalid("the factors explain the candidate exactly; there is no residual")
	}
	ann := math.Sqrt(float64(in.PeriodsPerYear))
	res.AlphaPerDay, res.R2, res.ResidualSD = fit.Intercept, fit.R2, fit.ResidualSD
	res.ResidualSharpe = fit.Intercept / fit.ResidualSD * ann
	if fit.InterceptSE > 0 {
		res.AlphaT = fit.Intercept / fit.InterceptSE
	}
	for i, name := range res.Factors {
		res.Betas[name] = fit.Slopes[i]
	}

	if withBook {
		if c, ok := correlation(y, bk); ok {
			sdB, sdY := sd(bk), sd(y)
			lambda := sdB / (float64(len(in.Book.Members)) * sdY)
			combined := make([]float64, len(y))
			for i := range y {
				combined[i] = bk[i] + lambda*y[i]
			}
			srB := mean(bk) / sdB * ann
			res.Book.Correlation, res.Book.Sharpe, res.Book.CandidateWeight = &c, &srB, &lambda
			if sdC := sd(combined); sdC > 0 { // zero only if the candidate exactly cancels the book
				srC := mean(combined) / sdC * ann
				gain := srC - srB
				res.Book.CombinedSharpe, res.Book.SharpeGain = &srC, &gain
			}
		}
	}
	return res, nil
}
