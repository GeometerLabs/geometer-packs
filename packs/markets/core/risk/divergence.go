// From dedun/core/risk/divergence.go, 5 Dec 2026; changes: module path renamed; removed peg divergence check.

package risk

// The mark divergence check (T5). It is a state layer check: it says whether
// the prices every other check reads can be trusted, so it stops new risk and
// leaves exits alone. The kill switch's trigger reads the same evaluator.

func checkMarkDivergence(c *evalCtx) *Refusal { return markDivergence(c.l, c.s.Health) }

// markDivergence passes at a divergence of exactly the limit. The plan's T5
// cites the July 2026 xyz:SKHYNIX incident on Hyperliquid, where one venue's
// mark could not be trusted: a mark checked against independent references
// stops new risk instead of sizing and margining against it.
func markDivergence(l Limits, h Health) *Refusal {
	limit := l.State.MaxMarkDivergenceBPS
	if limit == nil || !h.MarkDivergence.GreaterThan(*limit) {
		return nil
	}
	against := h.MarkReference
	if against == "" {
		against = "its references"
	}
	return refuse(CodeMarkDivergence, LayerState, "state.max_mark_divergence_bps", OpAtMost, *limit, h.MarkDivergence, UnitBPS,
		"the venue's mark is %s bps from %s, the limit is %s bps; new risk stops until they agree", h.MarkDivergence, against, *limit)
}
