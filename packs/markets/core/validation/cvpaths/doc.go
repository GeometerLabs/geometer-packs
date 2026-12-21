// Package cvpaths builds the out-of-sample backtest paths of combinatorial
// purged cross-validation (CPCV) for a procedure that selects among
// candidate strategies, and measures each path.
//
// Why selection. Lopez de Prado's CPCV (Advances in Financial Machine
// Learning, 2018, ch. 12) fits a model on each split's training groups and
// tests it on the held-out groups; stitching the held-out results of the
// splits gives C(N-1, k-1) full-length paths, each made only of predictions
// for data the model never trained on. A strategy spec has nothing to fit,
// so run naively every path would stitch the same daily returns and CPCV
// would be one walk-forward path counted many times. What a spec does have
// is a choice: among the baseline and its parameter variants (the grid a
// researcher could have picked from), which one to trade. This package makes
// that choice the procedure under test: on each split, the candidate with the
// best Sharpe ratio on the training groups (after purge and embargo) is
// selected, and its returns on the held-out groups are what the split
// contributes to its paths. The paths then differ wherever the in-sample
// choice differs, and their spread measures how much of the edge survives
// choosing on one part of the history and trading on another.
//
// Invariants:
//   - Pure and deterministic: no randomness, clock or state. Splits come from
//     core/validation/folds in their fixed order; ties in the selection go to
//     the lowest column, so put the baseline first.
//   - Every path covers every usable observation exactly once, in time order,
//     and every observation's return on a path comes from a split that held
//     it out (folds.Paths).
//   - Duplicate columns make the selection among them arbitrary; fold them
//     first (overfit.EquivalentColumns).
//   - Sharpe ratios are per observation period; the caller annualises.
package cvpaths
