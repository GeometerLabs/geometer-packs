// Package monitor holds the pure statistics that watch a strategy version once
// it runs, in shadow, on paper and live, and the rules that decide from them
// whether it moves up a stage, loses capital or is demoted. A service reads the
// engine's journals, calls these functions and acts on their answers; nothing
// here reads a journal or acts.
//
// The monitors:
//
//   - Parity (Parity, CompareDecisions, CompareFills): the decisions and fills
//     a running version recorded against a backtest replay of the same events.
//     The live engine runs the same runtime as a backtest, so in shadow every
//     difference in a target, an order set, a fill price, size or fee is a
//     defect to explain, never noise. Only timing has a tolerance.
//   - Drift (Drift and its parts): the live daily returns against the
//     evaluation's out-of-sample returns. The live Sharpe ratio located in the
//     bootstrap distribution of Sharpe ratios of as many days (SharpeBand), a
//     one-sided CUSUM of standardised returns that reports the alarm day
//     (CUSUM), the maximum drawdown against a multiple of the backtest's and
//     against the bootstrap distribution of drawdowns (DrawdownBand), and the
//     ratio of live to expected volatility (VolatilityDrift).
//   - Costs (AnalyzeCosts, PassiveExecutionQuality): each fill's implementation
//     shortfall against the arrival price, split into slippage and fee, against
//     what the cost model expected; funding against the model's; aggregates per
//     instrument and per day with t-statistics clustered by decision; an alarm
//     when realised costs exceed modelled ones by a number of standard errors.
//   - Calibration (CalibrateFills): paper fills against shadow fills of the same
//     orders, for the gate G7.
//   - Execution fidelity (ExecutionFidelity, EquivalenceTest): the run's orders
//     paired with the model's (the replay, or shadow for paper) by client ID,
//     and four paired differences per order: missed trades, fill rate,
//     slippage and latency, each with a decision-clustered standard error and
//     Schuirmann's two one-sided tests of equivalence within a margin. Shadow
//     and paper test execution, not returns: 14 days cannot tell a Sharpe
//     ratio of 1 from 0.
//   - Regime coverage (CountRegimes): the days of a record per market regime,
//     so paper extends until it has seen more than one.
//   - Tracking band (Track): adaptive conformal bands (Gibbs and Candès 2021)
//     around expected daily P&L and modelled slippage, an alarm when a full
//     trailing window holds more misses than a binomial test allows, and a
//     one-sided CUSUM of live-minus-expected P&L. "Inside the band" is
//     computed, not judged; every tracking alarm de-risks (reduce_cap).
//   - Capital scaling (Scale): two one-sided normal-mixture e-processes on
//     net daily returns, standardised by a predictable scale. The growth
//     process earns a doubling of the capital cap each time it crosses
//     1/alpha and then restarts; the haircut process tests "live >= haircut x
//     expected" and asks for demotion when it crosses. Both stay valid when
//     looked at every day. The state is plain data passed in and out.
//   - Stage gates (G6, G7, G8, Evaluate, G8.EvaluateAtCap): promotion from
//     shadow, from paper and into live at a capital cap, judged on Evidence
//     assembled from the monitors. A result short only of record (days,
//     fills, orders, regimes, or an earned doubling) is an extension, not a
//     failure (Result.Extend).
//   - Demotion (Recommend): none, reduce_cap or demote, with a fixed precedence.
//   - Power (StagePower, upgrade V5): the stage record's Sharpe test seen as a
//     test with a power against a target Sharpe ratio and a size, the minimum
//     track record length and P(real | pass), from core/validation/overfit as
//     the gauntlet reports them for G2 to G4. G6 and G7 are read as the test
//     of no edge (two weeks of a Sharpe ratio of 1 pass it under 10% of the
//     time), G8 as its own check against the evaluation's lower bound, whose
//     size is large: a G8 pass is no evidence of edge. Reported in
//     Evidence.Power and never judged; G5 stays a pass or a fail.
//
// Starting thresholds are DefaultThresholds. For a strategy that behaves
// exactly like its evaluation (independent normal returns, a long reference),
// they give these false-alarm rates; ADR 0008 has the simulations behind them
// and what changes with a short reference, serial correlation or repeated
// evaluation.
//
//   - Sharpe band: lower 5% quantile (soft) and 1% (hard) of the bootstrap
//     distribution at the live record's length; 5% and 1% of evaluations, with
//     14 live days or more.
//   - CUSUM, k = 0.1 and h = 25 standard deviations: ARL0 9058 days, 0.040
//     false alarms a year in the long run, 2.6% chance of one in the first year.
//   - Drawdown: soft above the 95th percentile of the bootstrap distribution
//     (5% of evaluations), hard above 1.5 times the backtest's.
//   - Volatility: live over expected outside [0.5, 1.5]; 0.9% of evaluations at
//     14 days, 0.02% at 28 and nil at 56.
//   - All four together: some alarm at 6% to 7.5% of single evaluations at 14 to
//     56 days, a hard one at under 1%.
//   - Equivalence tests: size at most alpha (5%) when judged once (5.1% to 5.8%
//     with 15 to 80 decisions of unequal size); judging every day until they
//     pass would more than double it, so a stage gate judges them once, on its
//     first full record.
//   - Tracking band: under a year of daily looks, a band alarm about 1.5% of
//     the time and the residual CUSUM (k = 0.5, h = 8) 3% to 6%; a residual
//     twice as wide is caught within eight weeks 90% of the time, a shortfall
//     of one deviation a day in about 16 days.
//   - E-processes: over ten years of daily looks a version with no edge earns a
//     doubling 2.7% of the time (alpha 5%); heavy tails, clustered volatility,
//     skew and a live volatility twice the reference keep it at or below 3.5%;
//     autocorrelated returns need the variance ratio. A true Sharpe ratio of 2
//     earns its first doubling in about 580 days (median), 3 in 300, 1 in
//     about six and a half years. ADR 0018 has the figures.
//
// Invariants:
//   - The package is pure. It reads no clock, file, network or global random
//     source: times and mutable state come in as arguments, and randomness comes
//     only from the seeded generator of core/validation/resample, seeded by the
//     caller (derive the seed from the version) so a result is reproducible. A
//     test reads the package's own source to enforce this.
//   - Configuration is data. Thresholds live in Config, which round-trips
//     through JSON, is validated, and is looked up per strategy family; no
//     threshold is hard-coded in an evaluation. Decode rejects unknown fields,
//     missing fields, null values and trailing data, so an omitted threshold can
//     never silently loosen a gate to its zero value. An unknown family is an
//     error. A gate or a monitor whose own configuration is invalid refuses to
//     run (Evaluate fails the gate with CodeConfigInvalid).
//   - Missing evidence is never a pass. Every section of Evidence is a pointer,
//     and a nil one, a drift check that did not run for lack of days, or a
//     non-finite value makes the gate fail with CodeMetricMissing or
//     CodeMetricInvalid. The one exception is Power, which no gate judges. Recommend returns ErrMissingMonitor rather than
//     "none" when a monitor it needs was not supplied.
//   - Every failure explains itself. A gate result lists every unmet
//     requirement as a typed Reason carrying the code, the metric, the
//     comparison, the threshold and the observed value, in a fixed order; a
//     demotion recommendation lists every rule that fired with the action each
//     supports; a parity report lists every difference with its key; a cost
//     report lists every fill it could not judge (Unpriced) and why. The reason
//     JSON extends validation/gates.Reason, so one registry column can hold the
//     reasons of the gates G1 to G8.
//   - Comparisons are exactly as written: "above" is strict, "at least" and "at
//     most" are inclusive, and a NaN satisfies none of them. A statistic equal
//     to its alarm threshold is not an alarm.
//   - Money is exact. Slippage, fees, funding and their sums are decimals in the
//     instrument's settle asset (inverse contracts included) and are summed
//     per asset; only the statistics over basis points are float64.
//   - Parity gives no slack on values. Sets, targets, prices, sizes and fees
//     compare exactly; an explanation of a known difference must name it by kind
//     and key and say why, and an explanation that no longer matches anything is
//     itself a failure, so a waiver cannot outlive the defect it excuses.
//   - Statistics respect dependence. Fills of one decision share an arrival
//     price and a market move, so their standard errors are clustered by
//     decision; returns are resampled in blocks, never singly.
//   - Alarms are graded. Drift alarms are soft or hard; a soft one asks for less
//     capital and a hard one for demotion. The stage gates fail on either.
//
// Units: Sharpe ratios are annualised with DriftConfig.PeriodsPerYear, which
// must equal the evaluation's; the live interval and the evaluation's lower
// bound handed to G8 must share it. Costs in statistics are basis points of the
// fill's notional at the arrival price. Drawdowns are fractions of the running
// peak of compounded equity. Days are UTC days.
package monitor
