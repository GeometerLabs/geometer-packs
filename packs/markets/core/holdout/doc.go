// Package holdout holds the statistics that ration the sealed holdout: an
// online false-discovery-rate account that says how strict each look must be,
// the p-value a look is judged by, and the noise that keeps the research side
// from reading the holdout through its pass/fail answers.
//
// The sealed holdout is a single stretch of data that every strategy of the
// research loop is eventually judged on. Each look at it is a hypothesis test
// on the same data, so the loop as a whole runs a sequence of tests whose
// number nobody fixes in advance. Three tools from the literature apply:
//
//   - LORD++ (Ramdas, Yang, Wainwright and Jordan 2017, "Online control of the
//     false discovery rate with decaying memory", building on Javanmard and
//     Montanari 2018, "Online rules for control of false discovery rate and
//     false discovery exceedance"). An account starts with wealth W0 <= alpha.
//     Test t is made at level
//
//     alpha_t = gamma_t W0 + (alpha - W0) gamma_{t - tau_1} + alpha * sum_{j >= 2} gamma_{t - tau_j}
//
//     where tau_j is the test number of the j-th discovery and gamma a
//     non-increasing sequence summing to 1. Each test spends its level; each
//     discovery earns alpha back (alpha - W0 for the first). Under independent
//     null p-values the false discovery rate stays at most alpha at every
//     time (Ramdas et al. 2017, Theorem 2). Account and Level implement it.
//
//   - A one-sided p-value for "the holdout Sharpe ratio is above zero", from
//     the Probabilistic Sharpe Ratio (Bailey and Lopez de Prado 2012), which
//     corrects the Sharpe ratio's standard error for skew and kurtosis
//     (TestSharpe).
//
//   - Laplace noise on a threshold comparison, the device of the reusable
//     holdout (Dwork, Feldman, Hardt, Pitassi, Reingold and Roth 2015, "The
//     reusable holdout", Science 349). Laplace draws one deterministic noise
//     value from a seed, so a retry of the same question gets the same answer.
//
// Invariants:
//   - Pure and deterministic: no clock, I/O or global state. The only
//     randomness is Laplace's, from an explicit seed through
//     core/validation/resample's generator.
//   - An account's level is never more than its remaining wealth, so wealth
//     never goes below zero even if the settings change while it is in use.
//   - A level below the account's MinLevel counts as no level at all
//     (Exhausted): a look that almost cannot pass would spend the holdout's
//     information for nothing.
//
// Assumptions stated once: the FDR guarantee of LORD++ is for independent
// p-values. Looks at one holdout share its data and are dependent, so in
// practice the guarantee is a design target rather than a theorem; the cap on
// looks per family and window and the noise bound the damage independently.
// The p-value treats daily returns as serially independent; the bootstrap
// interval of gate G5 is what accounts for dependence.
package holdout
