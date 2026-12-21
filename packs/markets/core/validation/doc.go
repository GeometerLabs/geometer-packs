// Package validation is the root of the strategy-validation statistics that
// back the gauntlet. It holds no code of its own; the work is in its
// subpackages, which are pure, deterministic and market-agnostic:
//
//   - folds: purged, embargoed walk-forward folds (G2) and combinatorial purged
//     cross-validation splits (for G2's paths and G3's PBO) over time-ordered
//     observations.
//   - cvpaths: the backtest paths of combinatorial purged cross-validation
//     for a procedure that selects among candidate strategies (G2).
//   - overfit: Sharpe estimators, the Probabilistic and Deflated Sharpe Ratio,
//     the minimum track record length, the Probability of Backtest
//     Overfitting, the folding of scale-equivalent strategies (G3), the power
//     of a Sharpe test and P(strategy is real) (reported for G2 to G4), and
//     the minimum backtest length (admission).
//   - resample: seeded stationary and circular block bootstraps, percentile
//     intervals for the mean and the Sharpe ratio, effective sample sizes and
//     the Politis-White automatic block length (G1, G4, G5).
//   - superiority: Hansen's SPA test, Romano and Wolf's StepM, the
//     Harvey-Liu haircut and the t-statistic floor (G3).
//   - robustness: P&L concentration by regime and by calendar month, Sharpe
//     retention under parameter perturbation and the cost-stress check (G4).
//   - gates: typed, data-driven thresholds for G1 to G5 and an evaluator that
//     explains every failure.
//
// The internal prng package supplies the seeded generator, because core may
// not use math/rand or crypto/rand.
//
// All returns are per-observation excess returns; Sharpe annualisation always
// takes an explicit periods-per-year argument and nothing assumes a market
// calendar.
package validation
