package superiority

import (
	"math"
	"sort"

	"github.com/GeometerLabs/markets/core/validation/resample"
)

// HaircutInput is what the Harvey and Liu (2015) haircut needs.
type HaircutInput struct {
	// Sharpe is the strategy's annualised Sharpe ratio, annualised with
	// PeriodsPerYear from Observations returns.
	Sharpe         float64
	Observations   int
	PeriodsPerYear float64
	// Autocorrelation is the first-order autocorrelation of the returns; the
	// Sharpe ratio is corrected for it before testing (Lo 2002), as Harvey
	// and Liu do. Pass 0 for none. It must be in (-1, 1).
	Autocorrelation float64
	// Tests is the number of strategies tried, this one included (N >= 1).
	Tests int
	// Correlation is the assumed average correlation among the returns of the
	// strategies tried, in [0, 0.8], the range of the Harvey, Liu and Zhu
	// (2016) estimates.
	Correlation float64
	// Simulations is the number of simulated populations of other tests the
	// Holm and BHY adjustments are taken against (Harvey and Liu use 2,000);
	// Seed seeds them.
	Simulations int
	Seed        uint64
}

// Adjusted is one multiple-testing adjustment of the strategy's p-value and
// the Sharpe ratio it corresponds to.
type Adjusted struct {
	// PValue is the adjusted two-sided p-value.
	PValue float64 `json:"pvalue"`
	// Sharpe is the annualised Sharpe ratio whose single-test p-value is
	// PValue, the haircut Sharpe ratio; Haircut is the share of the
	// (autocorrelation-corrected) Sharpe ratio it removes.
	Sharpe  float64 `json:"sharpe"`
	Haircut float64 `json:"haircut"`
}

// Haircut is the Harvey and Liu haircut of a Sharpe ratio at one assumed
// correlation.
type Haircut struct {
	Correlation float64 `json:"correlation"`
	// Sharpe is the annualised Sharpe ratio tested, after the autocorrelation
	// correction; Months is the sample length in months.
	Sharpe float64 `json:"sharpe"`
	Months int     `json:"months"`
	// PValue is the single-test two-sided p-value.
	PValue     float64  `json:"pvalue"`
	Bonferroni Adjusted `json:"bonferroni"`
	Holm       Adjusted `json:"holm"`
	BHY        Adjusted `json:"bhy"`
}

// hlzRow is one row of the parameters Harvey, Liu and Zhu (2016) estimated
// for the population of tested factors at an average correlation rho: the
// total number of tests (only a bound on the simulated population), the
// probability that a tested factor has no edge, and the mean monthly return
// of the factors that do (exponentially distributed). The values are those
// of Harvey and Liu's haircut program ("para0").
type hlzRow struct{ rho, total, nullShare, meanEdge float64 }

func hlzTable() [5]hlzRow {
	return [5]hlzRow{
		{0.0, 1295, 0.39660, 0.0054995},
		{0.2, 1377, 0.44589, 0.0055508},
		{0.4, 1476, 0.48604, 0.0055413},
		{0.6, 1773, 0.59902, 0.0055512},
		{0.8, 3109, 0.83901, 0.0055956},
	}
}

// hlzAt interpolates the table linearly in rho, as Harvey and Liu's program
// does.
func hlzAt(rho float64) hlzRow {
	tab := hlzTable()
	for i := 0; i < len(tab)-1; i++ {
		a, b := tab[i], tab[i+1]
		if rho <= b.rho {
			w := (rho - a.rho) / (b.rho - a.rho)
			return hlzRow{rho, a.total + w*(b.total-a.total), a.nullShare + w*(b.nullShare-a.nullShare), a.meanEdge + w*(b.meanEdge-a.meanEdge)}
		}
	}
	return tab[len(tab)-1]
}

// The simulated population follows Harvey and Liu's program: 240 months of
// returns with a monthly volatility of 15% a year.
const (
	hlMonths = 240
	hlVol    = 0.15 / 3.4641016151377544 // 0.15 / sqrt(12)
)

// HaircutSharpe is the Harvey and Liu (2015) haircut Sharpe ratio, following
// their published program step by step:
//
//  1. The annualised Sharpe ratio is corrected for first-order
//     autocorrelation rho (Lo 2002):
//     SR * (1 + 2 rho/(1-rho) (1 - (1-rho^q)/(q (1-rho))))^(-1/2), q periods a
//     year.
//  2. The sample is N = floor(observations * 12 / q) months; the monthly
//     Sharpe ratio is SR/sqrt(12), its t-statistic t = SR_m sqrt(N), and the
//     single-test p-value p = 2 (1 - F_t(t; N-1)).
//  3. Bonferroni: min(1, M p) over M = Tests.
//  4. Holm and BHY need the other tests' p-values, which are not observed.
//     Each simulation draws M-1 others from the Harvey, Liu and Zhu (2016)
//     model at the stated correlation: a test has no edge with probability
//     p0, otherwise a mean monthly return drawn from an exponential with mean
//     lambda; their returns over 240 months share an equicorrelated noise
//     (correlation rho, drawn as sqrt(rho) Z_0 + sqrt(1-rho) Z_i); their
//     t-statistics are |mu sqrt(240)/sigma + noise| and p-values
//     2(1 - Phi(t)). With the strategy's p among them, the Holm adjusted
//     p-value is min(1, max_{j <= r} (M-j+1) p_(j)) and the BHY one
//     min(1, min_{j >= r} M c(M) p_(j) / j), c(M) = sum_{i<=M} 1/i, r the
//     strategy's rank. The adjustment reported is the median over the
//     simulations.
//  5. Each adjusted p-value is turned back into the annualised Sharpe ratio
//     with that single-test p-value: F_t^-1(1 - p/2; N-1) / sqrt(N) * sqrt(12).
//
// Two departures from the program, both stated: the strategy is one of the M
// tests (the program adds it to M others, so its Holm and BHY use M+1), and
// BHY is the textbook step-up of Benjamini and Yekutieli (2001); the program
// uses the largest raw p-value in place of c(M) times it at the top of the
// step-up, which can only make its adjusted p-values smaller, so this one is
// at least as conservative. Annualisation uses PeriodsPerYear, not the
// program's 360 days.
//
// A Sharpe ratio at or below zero is no discovery: every p-value is 1 and
// every haircut Sharpe ratio is the observed one.
func HaircutSharpe(in HaircutInput) (Haircut, error) {
	if !finite(in.Sharpe) {
		return Haircut{}, invalid("Sharpe must be finite")
	}
	if !(in.PeriodsPerYear >= 1) || !finite(in.PeriodsPerYear) {
		return Haircut{}, invalid("periods per year must be at least 1, got %g", in.PeriodsPerYear)
	}
	if !(in.Autocorrelation > -1 && in.Autocorrelation < 1) {
		return Haircut{}, invalid("autocorrelation must be in (-1, 1), got %g", in.Autocorrelation)
	}
	if in.Tests < 1 {
		return Haircut{}, invalid("tests must be at least 1, got %d", in.Tests)
	}
	if !(in.Correlation >= 0 && in.Correlation <= 0.8) {
		return Haircut{}, invalid("correlation must be in [0, 0.8], got %g", in.Correlation)
	}
	if in.Simulations < 1 {
		return Haircut{}, invalid("simulations must be at least 1, got %d", in.Simulations)
	}
	months := int(math.Floor(float64(in.Observations) * 12 / in.PeriodsPerYear))
	if months < 2 {
		return Haircut{}, invalid("%d observations are less than two months", in.Observations)
	}
	sr := in.Sharpe
	if rho := in.Autocorrelation; rho != 0 {
		q := in.PeriodsPerYear
		f := 1 + 2*rho/(1-rho)*(1-(1-math.Pow(rho, q))/(q*(1-rho)))
		if !(f > 0) {
			return Haircut{}, invalid("the autocorrelation correction is undefined for rho %g", rho)
		}
		sr *= 1 / math.Sqrt(f)
	}
	out := Haircut{Correlation: in.Correlation, Sharpe: sr, Months: months}
	if !(sr > 0) {
		none := Adjusted{PValue: 1, Sharpe: sr}
		out.PValue, out.Bonferroni, out.Holm, out.BHY = 1, none, none, none
		return out, nil
	}
	df := float64(months - 1)
	tStat := sr / math.Sqrt(12) * math.Sqrt(float64(months))
	p := 2 * (1 - StudentTCDF(tStat, df))
	out.PValue = p
	toSharpe := func(adj float64) Adjusted {
		a := Adjusted{PValue: adj}
		if adj < 1 {
			a.Sharpe = StudentTQuantile(1-adj/2, df) / math.Sqrt(float64(months)) * math.Sqrt(12)
		}
		// A p-value so small that 1 - p/2 rounds to 1 has no finite quantile:
		// the evidence is beyond what floating point can haircut, and the
		// observed Sharpe ratio stands. The adjusted Sharpe ratio is never
		// above the observed one.
		if math.IsNaN(a.Sharpe) || math.IsInf(a.Sharpe, 0) || a.Sharpe > sr {
			a.Sharpe = sr
		}
		a.Haircut = (sr - a.Sharpe) / sr
		return a
	}
	m := in.Tests
	out.Bonferroni = toSharpe(math.Min(1, float64(m)*p))
	if m == 1 {
		out.Holm, out.BHY = toSharpe(p), toSharpe(p)
		return out, nil
	}

	row := hlzAt(in.Correlation)
	c := 0.0
	for i := 1; i <= m; i++ {
		c += 1 / float64(i)
	}
	rng := resample.NewSource(in.Seed)
	sqRho, sqRest := math.Sqrt(in.Correlation), math.Sqrt(1-in.Correlation)
	scale := math.Sqrt(hlMonths) / hlVol
	holm := make([]float64, in.Simulations)
	bhy := make([]float64, in.Simulations)
	all := make([]float64, m)
	for s := 0; s < in.Simulations; s++ {
		z0 := rng.NormFloat64()
		for i := 0; i < m-1; i++ {
			mu := 0.0
			if rng.Float64() >= row.nullShare {
				mu = -row.meanEdge * math.Log(1-rng.Float64())
			}
			t := math.Abs(mu*scale + sqRho*z0 + sqRest*rng.NormFloat64())
			all[i] = math.Erfc(t / math.Sqrt2)
		}
		all[m-1] = p
		sort.Float64s(all)
		r := sort.SearchFloat64s(all, p) // first position holding p (0-based)
		h := 0.0
		for j := 0; j <= r; j++ {
			h = math.Max(h, float64(m-j)*all[j])
		}
		holm[s] = math.Min(1, h)
		b := 1.0
		for j := m - 1; j >= r; j-- {
			b = math.Min(b, float64(m)*c*all[j]/float64(j+1))
		}
		bhy[s] = b
	}
	out.Holm = toSharpe(median(holm))
	out.BHY = toSharpe(median(bhy))
	return out, nil
}

// median is the median of xs (the mean of the two middle values for an even
// count), as R's median. It sorts xs.
func median(xs []float64) float64 {
	sort.Float64s(xs)
	n := len(xs)
	if n%2 == 1 {
		return xs[n/2]
	}
	return (xs[n/2-1] + xs[n/2]) / 2
}

// HaircutCurve is HaircutSharpe at each assumed correlation, with the same
// seed, so that the curve moves with the correlation and not with the draws.
func HaircutCurve(in HaircutInput, correlations []float64) ([]Haircut, error) {
	if len(correlations) == 0 {
		return nil, invalid("need at least one correlation")
	}
	out := make([]Haircut, 0, len(correlations))
	for _, rho := range correlations {
		in.Correlation = rho
		h, err := HaircutSharpe(in)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}
