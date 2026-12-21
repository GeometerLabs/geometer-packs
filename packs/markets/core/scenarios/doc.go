// Package scenarios implements Geometer Markets' offline, pure-Go Portfolio
// Shock Lab for multi-asset equity, futures, and options books.
//
// Every calculation is deterministic and uses only the Go standard library and
// core/pricing (Black-76 for options, linear repricing for equities and
// futures). No wall clock, network, filesystem, or random state is read.
//
// Honesty invariant: positions that cannot be priced (for example due to a
// missing spot price, missing implied volatility, expired option, or
// unsupported instrument kind) are never silently dropped. They are recorded
// explicitly in Provenance.Unpriced and in each UnderlyingSummary.
//
// All outputs are descriptive simulations of hypothetical market moves and
// exclude transaction costs, margin requirements, and liquidity impact.
package scenarios
