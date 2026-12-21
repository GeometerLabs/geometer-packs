package understanding

// Top-K candidate narrowing for shop catalogues (services, menu items, listings) before Step-1 System One
// or Step-2 small-local-model calls. Zero external dependencies (the Go twin of modules/understanding/narrow.ts).
//
// Large shops (50-200 items) overflow small-model attention and ChoiceQuestion criteria budgets. When the
// catalogue exceeds Threshold (default 12), NarrowCandidates shrinks it to the top K (default 8) candidates
// by combining Step-0 AliasFST matches (exact + Levenshtein-1) with multilingual token overlap, while ALWAYS
// retaining exact rule matches (KeepIDs). Catalogues of size <= Threshold pass through unchanged.

import (
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/GeometerLabs/agents/go/internal/language"
)

const (
	DefaultNarrowK         = 8
	DefaultNarrowThreshold = 12
)

// NarrowCandidate represents one catalogue item (service, menu item, listing) for top-K narrowing.
type NarrowCandidate struct {
	ID      string
	Aliases []string
}

// NarrowOptions configures top-K candidate narrowing. Zero values select defaults (K=8, Threshold=12).
type NarrowOptions struct {
	K         int
	Threshold int
	KeepIDs   []string
}

// NarrowCandidates returns up to K top-ranked candidates for query when len(items) > Threshold,
// always retaining KeepIDs. Catalogues with len(items) <= Threshold are returned unchanged in original order.
func NarrowCandidates(items []NarrowCandidate, query string, opts NarrowOptions) []NarrowCandidate {
	k := opts.K
	if k <= 0 {
		k = DefaultNarrowK
	}
	threshold := opts.Threshold
	if threshold <= 0 {
		threshold = DefaultNarrowThreshold
	}
	if len(items) <= threshold {
		out := make([]NarrowCandidate, len(items))
		copy(out, items)
		return out
	}

	keepSet := make(map[string]bool, len(opts.KeepIDs))
	for _, id := range opts.KeepIDs {
		if id != "" {
			keepSet[id] = true
		}
	}

	// 1. Build Step-0 FST over all candidate aliases (plus candidate IDs).
	entries := make([]language.FSTEntry, 0, len(items)*3)
	for _, item := range items {
		entries = append(entries, language.FSTEntry{Alias: item.ID, ID: item.ID})
		for _, a := range item.Aliases {
			if a != "" {
				entries = append(entries, language.FSTEntry{Alias: a, ID: item.ID})
			}
		}
	}
	fst := language.NewAliasFST(entries, 0)

	scores := make(map[string]int, len(items))
	for _, hit := range fst.Scan(query) {
		if hit.Distance == 0 {
			scores[hit.ID] += 100
		} else {
			scores[hit.ID] += 60
		}
	}

	// Unique normalised query tokens.
	rawQTokens := language.TokeniseAlias(query)
	seenQ := make(map[string]bool, len(rawQTokens))
	var qTokens []string
	for _, t := range rawQTokens {
		if !seenQ[t] {
			seenQ[t] = true
			qTokens = append(qTokens, t)
		}
	}

	// Per-token LookupAll so even tied distance-1 candidates get boosted into the top-K shortlist.
	for _, qt := range qTokens {
		ids, dist, _ := fst.LookupAll(qt)
		if len(ids) > 0 {
			boost := 40
			if dist > 0 {
				boost = 25
			}
			for _, id := range ids {
				scores[id] += boost
			}
		}
	}

	// 2. Multilingual token-overlap, prefix, and substring scoring.
	if len(qTokens) > 0 {
		for _, item := range items {
			aliasNorms := make([]string, 0, len(item.Aliases)+1)
			if n := language.NormaliseAlias(item.ID); n != "" {
				aliasNorms = append(aliasNorms, n)
			}
			for _, a := range item.Aliases {
				if n := language.NormaliseAlias(a); n != "" {
					aliasNorms = append(aliasNorms, n)
				}
			}
			candTokens := map[string]bool{}
			for _, norm := range aliasNorms {
				for _, t := range language.TokeniseAlias(norm) {
					candTokens[t] = true
				}
			}
			overlap := 0
			for _, qt := range qTokens {
				if candTokens[qt] {
					overlap += 12
					continue
				}
				qtRunes := utf8.RuneCountInString(qt)
				matchedPrefix := false
				if qtRunes >= 3 {
					for ct := range candTokens {
						if strings.HasPrefix(ct, qt) || (utf8.RuneCountInString(ct) >= 3 && strings.HasPrefix(qt, ct)) {
							matchedPrefix = true
							break
						}
					}
				}
				if matchedPrefix {
					overlap += 5
					continue
				}
				if qtRunes >= 4 {
					for _, a := range aliasNorms {
						if strings.Contains(a, qt) {
							overlap += 2
							break
						}
					}
				}
			}
			if overlap > 0 {
				scores[item.ID] += overlap
			}
		}
	}

	// 3. Deterministic ranking: kept exact matches first, then score desc, then catalogue index asc.
	type rankedItem struct {
		item  NarrowCandidate
		index int
		kept  bool
		score int
	}
	ranked := make([]rankedItem, len(items))
	keptCount := 0
	for i, item := range items {
		kept := keepSet[item.ID]
		if kept {
			keptCount++
		}
		ranked[i] = rankedItem{item: item, index: i, kept: kept, score: scores[item.ID]}
	}

	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].kept != ranked[j].kept {
			return ranked[i].kept
		}
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].index < ranked[j].index
	})

	limit := k
	if keptCount > limit {
		limit = keptCount
	}
	if limit > len(ranked) {
		limit = len(ranked)
	}
	out := make([]NarrowCandidate, limit)
	for i := 0; i < limit; i++ {
		out[i] = ranked[i].item
	}
	return out
}
