// Package superiority tests whether a strategy, chosen from a search, beats a
// benchmark once the search is accounted for, and how much of its Sharpe ratio
// survives a multiple-testing haircut. It backs gate G3 alongside the
// deflated Sharpe ratio and the probability of backtest overfitting.
//
// What is here:
//
//   - Test runs one stationary bootstrap (Politis and Romano 1994) over a
//     matrix of performance differentials d[t][k] = model_k - benchmark
//     (positive is better) and gives two answers from the same draws:
//   - Hansen's (2005) test of superior predictive ability (SPA): the
//     p-value of "no model in the set beats the benchmark", with the lower,
//     consistent and upper recentrings of the paper. The consistent one is
//     the test; the others bound it.
//   - Romano and Wolf's (2005) stepwise multiple test (StepM): for each
//     model, the step-down adjusted p-value of "this model does not beat the
//     benchmark", controlling the family-wise error rate over the whole set
//     (adjusted p-values as in Romano and Wolf 2016). A model is superior
//     at level alpha when its adjusted p-value is at most alpha.
//   - Haircut gives the Harvey and Liu (2015) haircut Sharpe ratio: the
//     observed Sharpe ratio's single-test p-value adjusted for the number of
//     strategies tried by Bonferroni, Holm and Benjamini-Hochberg-Yekutieli
//     (BHY), with the Holm and BHY adjustments taken against a simulated
//     population of other tests drawn from the model Harvey, Liu and Zhu
//     (2016) fitted to published factors, at a stated average correlation
//     among the tests.
//   - TStat is the t-statistic of the mean return, for the Harvey, Liu and
//     Zhu (2016) floor of 3.
//   - StudentTCDF and StudentTQuantile, which the haircut needs.
//
// Invariants:
//   - Pure and deterministic: every random draw comes from the seeded
//     generator of core/validation/resample with the seed in the input; no
//     clock, no global state, no I/O. The same input gives the same result,
//     bit for bit, on the same platform.
//   - Malformed input is an error wrapping ErrInvalidInput; nothing is
//     silently clamped or dropped.
//   - The tests assume stationary, weakly dependent differentials. The
//     bootstrap's block length must cover the dependence; choose it with
//     resample.OptimalBlockLength.
//
// References:
//   - Hansen, P. R. (2005). A test for superior predictive ability. Journal
//     of Business and Economic Statistics 23(4), 365-380.
//   - White, H. (2000). A reality check for data snooping. Econometrica
//     68(5), 1097-1126.
//   - Romano, J. P. and Wolf, M. (2005). Stepwise multiple testing as
//     formalized data snooping. Econometrica 73(4), 1237-1282.
//   - Romano, J. P. and Wolf, M. (2016). Efficient computation of adjusted
//     p-values for resampling-based stepdown multiple testing. Statistics and
//     Probability Letters 113, 38-40.
//   - Politis, D. N. and Romano, J. P. (1994). The stationary bootstrap.
//     Journal of the American Statistical Association 89(428), 1303-1313.
//   - Harvey, C. R. and Liu, Y. (2015). Backtesting. Journal of Portfolio
//     Management 42(1), 13-28.
//   - Harvey, C. R., Liu, Y. and Zhu, H. (2016). ... and the cross-section of
//     expected returns. Review of Financial Studies 29(1), 5-68.
//   - Benjamini, Y. and Yekutieli, D. (2001). The control of the false
//     discovery rate in multiple testing under dependency. Annals of
//     Statistics 29(4), 1165-1188.
package superiority
