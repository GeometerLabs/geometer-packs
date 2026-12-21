// Package contribution measures what a candidate strategy adds: its daily
// returns are regressed on the reference book and on three generic factors
// any desk could hold for free, and what is left over (the alpha) is what the
// candidate is promoted on, not its standalone Sharpe ratio.
//
// The method (as in Numerai's meta-model contribution and WorldQuant BRAIN's
// correlation limit, done linearly; see ADR 0017):
//
//	r_t = a + b_book * book_t + b_mkt * market_t + b_carry * carry_t + b_trend * trend_t + e_t
//
// by ordinary least squares with an intercept, over the days every series
// has a value. The factors are built from stored market data by
// BuildFactors:
//
//   - market: the daily close-to-close return of a market benchmark index, the
//     return of buying and holding it;
//   - carry: the daily financing or carry accrual (such as futures basis/roll
//     or borrowing/lending yield), the cash flow of a generic delta-neutral
//     carry exposure before costs;
//   - trend: simple time-series momentum (Moskowitz, Ooi and Pedersen 2012)
//     on the same instrument: long for the day if its close the day before
//     was above its close the lookback earlier, short if below.
//
// The book is the reference book (Book): the strategies already running, each
// as its daily returns over the research period with a weight. An empty book
// is allowed (no strategy runs yet), and then only the factors are used.
//
// What Assess reports:
//
//   - the residual (alpha) Sharpe ratio a / sd(e) * sqrt(periods a year),
//     the appraisal ratio of Treynor and Black (1973): the Sharpe ratio of
//     the part of the returns no factor explains;
//   - the correlation of the candidate's returns with the book's;
//   - the change in the book's Sharpe ratio when the candidate joins it with
//     one member's share of the book's risk.
//
// Invariants:
//   - Pure and deterministic: no clock, I/O, randomness or global state.
//   - A number that cannot be computed is an error or absent, never a
//     default. A factor with no variance over the sample (for example carry
//     on an instrument without funding) is left out of the regression and
//     named, because it cannot explain anything.
//   - The book is identified by the SHA-256 of its canonical encoding, which
//     is stored with every trial, because the metric moves with the book.
package contribution
