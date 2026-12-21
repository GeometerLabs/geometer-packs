// Package gauntlet turns the output of backtests into the numbers the
// validation gates judge, and into the report that records the judgement. It
// is the pure half of the evaluator: it reads no data, runs no backtest and
// keeps no state, so the same inputs always give the same metrics and the
// same report bytes.
//
// Callers (CLI, API, or research harness) supply backtest results, equity
// curves, or daily return slices here. This package then:
//
//   - finds the strategy's trades in its fills and values each one from the
//     equity curve (Episodes), for gate G1;
//   - slices a daily return series into walk-forward test windows and
//     measures each (WalkForward), and builds the combinatorial purged
//     cross-validation paths of choosing among the baseline and its variants
//     (assessCPCV), for gate G2;
//   - deflates the Sharpe ratio for the number of strategies tried, inflated
//     for the spec's complexity (TrialContext.Penalise), estimates the
//     probability of backtest overfitting over a matrix of variants with
//     scale-equivalent copies folded, tests superiority over a market
//     benchmark and the best of a null suite (SPA, StepM), applies the
//     Harvey-Liu haircut and the t-statistic floor (Superiority), for gate
//     G3;
//   - states each of G2 to G4 as a Sharpe test with its power, size, minimum
//     track record length and P(strategy is real) (Power), reported, not
//     judged;
//   - labels each day with a market regime (LabelMarket, regimes/2: the
//     regimes/1 volatility-and-direction label that G4's concentration uses,
//     bull, bear or chop, and optional carry/financing sign) and measures
//     robustness: Sharpe retention under perturbation, net P&L at doubled
//     costs, the bootstrap Sharpe, and how concentrated net P&L is by regime
//     and by month, for gate G4, with the baseline's results by trend and
//     carry (ByRegime) beside them;
//   - measures the memorisation audit and the negative controls of G4 from
//     the runs on transformed data (AuditRuns): the Sharpe kept on perturbed
//     data, the Sharpe on calibrated random walks, and the rank p-value of
//     the real Sharpe among the controls;
//   - summarises the stress runs (crash replays with venue shocks, their
//     analogue for a crash after the seal, regime-bootstrap paths) in a
//     section no gate reads (StressResult);
//   - compares a holdout Sharpe ratio with the walk-forward interval, for
//     gate G5; and
//   - writes the report that carries all of it, in a canonical encoding so
//     that identical inputs give identical bytes (Encode).
//
// Invariants:
//   - Pure and deterministic: no clock, randomness, I/O or global state.
//     Random draws come from core/validation/resample with an explicit seed
//     derived from the version ID (Seed); the null suite's seed is the same
//     for every version (NullSuiteSeedVersion). A bootstrap block length
//     chosen automatically is a pure function of the series it is for.
//   - One daily rule. Returns are daily equity returns with 365 periods a
//     year (PeriodsPerYear), dated by UTC day, produced by one place in the
//     backtest runner; nothing here re-derives them from another source.
//   - A metric that cannot be computed is reported as missing with the reason,
//     never filled with a default. The gates treat a missing metric as a
//     failure, so a gap can fail a strategy but never pass it.
//   - Nothing is tuned to pass. Every number a threshold needs comes from the
//     data and the stated method; the thresholds come from gates.Config.
//   - Stress is never evidence. The stress section is reported and no gate,
//     and not Judge, reads it.
//   - The trend and funding labels are functions of trailing windows only,
//     so the stage gates label live and paper days with the same function
//     (LabelMarket, read with At) and the same labels as research days.
package gauntlet

// PeriodsPerYear is the calendar-day annualisation used by the full gauntlet
// pipeline (RunQuickGauntlet defaults to 252 equity trading days and lets
// callers configure any PeriodsPerYear).
const PeriodsPerYear = 365
