package language

// Step-0 minimal acyclic FST (finite-state transducer) + deterministic Levenshtein-1 automaton over 4-language
// (en, hi, ml, kn) and Latin-folded aliases -> canonical ID (serviceId / itemId / town). Zero external dependencies
// (the Go twin of modules/language/fst.ts).
//
// Resolves exact and single-typo customer phrases at ₹0 before calling any model:
//   - Exact match (distance 0) for any length, refusing aliases shared by multiple distinct IDs.
//   - Deterministic Levenshtein edit-distance-1 traversal over the compiled FST for queries of >= 5 Unicode
//     runes, returning a match ONLY when unambiguous (ties between two distinct canonical IDs return ok=false).
//   - Multi-token phrase scanning over a customer message, preferring longest non-overlapping spans.

import (
	"sort"
	"strconv"
	"strings"
	"unicode"

	xnorm "golang.org/x/text/unicode/norm"
)

// DefaultMinFuzzyRunes is the minimum Unicode rune length required before Levenshtein-1 fuzzy matching runs.
const DefaultMinFuzzyRunes = 5

// FSTEntry maps one surface alias (in any of the 4 languages or Romanised Latin) to a canonical ID.
type FSTEntry struct {
	Alias string
	ID    string
}

// FSTMatch is a single unambiguous FST match.
type FSTMatch struct {
	ID       string
	Distance int // 0 (exact) or 1 (Levenshtein-1)
	Phrase   string
}

// FSTScanMatch is a non-overlapping match located inside a multi-token message.
type FSTScanMatch struct {
	ID         string
	Distance   int
	Phrase     string
	StartToken int
	EndToken   int
}

// NormaliseAlias matches modules/language/fst.ts `normaliseAlias`:
// Plain (NFC, chillu, ZWJ/ZWNJ, Indic digits) -> NFD drop Latin combining diacritics (U+0300..U+036F) and
// Devanagari nukta (U+093C) -> NFC -> lowercase -> collapse JS whitespace -> trim.
func NormaliseAlias(text string) string {
	nfd := xnorm.NFD.String(Plain(text))
	var b strings.Builder
	b.Grow(len(nfd))
	for _, r := range nfd {
		if (r >= 0x0300 && r <= 0x036f) || r == 0x093c {
			continue
		}
		b.WriteRune(r)
	}
	nfc := strings.ToLower(xnorm.NFC.String(b.String()))
	return TrimJS(collapse(nfc))
}

// TokeniseAlias splits normalised text into runs of Unicode letters, combining marks, and numbers (preserving Indic matras).
func TokeniseAlias(text string) []string {
	norm := NormaliseAlias(text)
	if norm == "" {
		return nil
	}
	var out []string
	var cur strings.Builder
	for _, r := range norm {
		if unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r) {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

type fstTrieNode struct {
	edges map[rune]*fstTrieNode
	ids   map[string]bool
}

type fstEdge struct {
	r      rune
	target int
}

type fstState struct {
	edges []fstEdge // sorted by r for binary search & deterministic iteration
	ids   []string
}

func (s *fstState) next(r rune) (int, bool) {
	lo, hi := 0, len(s.edges)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if s.edges[mid].r < r {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	if lo < len(s.edges) && s.edges[lo].r == r {
		return s.edges[lo].target, true
	}
	return 0, false
}

// AliasFST is a compact minimal acyclic FST mapping normalised multilingual aliases to canonical IDs.
type AliasFST struct {
	states         []fstState
	root           int
	maxAliasTokens int
	minFuzzyRunes  int
}

// NewAliasFST compiles entries into a minimal acyclic FST (bottom-up suffix sharing).
// Pass minFuzzyRunes <= 0 to use DefaultMinFuzzyRunes (5).
func NewAliasFST(entries []FSTEntry, minFuzzyRunes int) *AliasFST {
	if minFuzzyRunes <= 0 {
		minFuzzyRunes = DefaultMinFuzzyRunes
	}
	trieRoot := &fstTrieNode{edges: map[rune]*fstTrieNode{}, ids: map[string]bool{}}
	maxTokens := 0
	for _, e := range entries {
		tokens := TokeniseAlias(e.Alias)
		if len(tokens) == 0 || e.ID == "" {
			continue
		}
		if len(tokens) > maxTokens {
			maxTokens = len(tokens)
		}
		key := strings.Join(tokens, " ")
		cur := trieRoot
		for _, r := range key {
			next, ok := cur.edges[r]
			if !ok {
				next = &fstTrieNode{edges: map[rune]*fstTrieNode{}, ids: map[string]bool{}}
				cur.edges[r] = next
			}
			cur = next
		}
		cur.ids[e.ID] = true
	}

	var states []fstState
	intern := map[string]int{}

	var compile func(n *fstTrieNode) int
	compile = func(n *fstTrieNode) int {
		runes := make([]rune, 0, len(n.edges))
		for r := range n.edges {
			runes = append(runes, r)
		}
		sort.Slice(runes, func(i, j int) bool { return runes[i] < runes[j] })

		edges := make([]fstEdge, len(runes))
		var sig strings.Builder
		ids := make([]string, 0, len(n.ids))
		for id := range n.ids {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for i, id := range ids {
			if i > 0 {
				sig.WriteByte(0)
			}
			sig.WriteString(id)
		}
		sig.WriteByte(1)
		for i, r := range runes {
			target := compile(n.edges[r])
			edges[i] = fstEdge{r: r, target: target}
			if i > 0 {
				sig.WriteByte(2)
			}
			sig.WriteRune(r)
			sig.WriteByte(':')
			sig.WriteString(strconv.Itoa(target))
		}
		key := sig.String()
		if id, ok := intern[key]; ok {
			return id
		}
		id := len(states)
		states = append(states, fstState{edges: edges, ids: ids})
		intern[key] = id
		return id
	}

	root := compile(trieRoot)
	return &AliasFST{states: states, root: root, maxAliasTokens: maxTokens, minFuzzyRunes: minFuzzyRunes}
}

// StateCount returns the number of compacted states in the minimal acyclic FST.
func (f *AliasFST) StateCount() int { return len(f.states) }

func (f *AliasFST) walkExact(startState int, runes []rune) []string {
	cur := startState
	for _, r := range runes {
		next, ok := f.states[cur].next(r)
		if !ok {
			return nil
		}
		cur = next
	}
	if len(f.states[cur].ids) == 0 {
		return nil
	}
	return f.states[cur].ids
}

// LookupAll returns all canonical IDs matching query at minimum edit distance (0, or 1 if rune length >= minFuzzyRunes).
func (f *AliasFST) LookupAll(query string) (ids []string, distance int, phrase string) {
	tokens := TokeniseAlias(query)
	if len(tokens) == 0 {
		return nil, 0, ""
	}
	phrase = strings.Join(tokens, " ")
	runes := []rune(phrase)

	// 1. Exact walk (distance 0).
	if exact := f.walkExact(f.root, runes); len(exact) > 0 {
		return append([]string(nil), exact...), 0, phrase
	}

	// 2. Deterministic Levenshtein-1 traversal for queries >= minFuzzyRunes runes.
	if len(runes) < f.minFuzzyRunes {
		return nil, 0, phrase
	}

	found := map[string]bool{}
	collect := func(hit []string) {
		for _, id := range hit {
			found[id] = true
		}
	}

	cur := f.root
	for i := 0; i <= len(runes); i++ {
		// Deletion from query (extra char in query at i).
		if i < len(runes) {
			collect(f.walkExact(cur, runes[i+1:]))
		}
		// Insertion into query (missing char before i) and substitution at i.
		for _, edge := range f.states[cur].edges {
			collect(f.walkExact(edge.target, runes[i:]))
			if i < len(runes) && edge.r != runes[i] {
				collect(f.walkExact(edge.target, runes[i+1:]))
			}
		}
		if i < len(runes) {
			next, ok := f.states[cur].next(runes[i])
			if !ok {
				break
			}
			cur = next
		}
	}

	if len(found) == 0 {
		return nil, 0, phrase
	}
	out := make([]string, 0, len(found))
	for id := range found {
		out = append(out, id)
	}
	sort.Strings(out)
	return out, 1, phrase
}

// Lookup returns one unambiguous canonical ID for query, or ok=false if nothing matches or multiple IDs tie.
func (f *AliasFST) Lookup(query string) (FSTMatch, bool) {
	ids, dist, phrase := f.LookupAll(query)
	if len(ids) != 1 {
		return FSTMatch{}, false
	}
	return FSTMatch{ID: ids[0], Distance: dist, Phrase: phrase}, true
}

// Scan scans a customer message for multi-token and single-token unambiguous alias matches.
// Overlapping candidates resolve by: longer token span > distance 0 over 1 > leftmost position.
func (f *AliasFST) Scan(message string) []FSTScanMatch {
	if f.maxAliasTokens == 0 {
		return nil
	}
	tokens := TokeniseAlias(message)
	if len(tokens) == 0 {
		return nil
	}

	maxWin := f.maxAliasTokens
	if len(tokens) < maxWin {
		maxWin = len(tokens)
	}

	var candidates []FSTScanMatch
	for start := 0; start < len(tokens); start++ {
		limit := start + maxWin
		if limit > len(tokens) {
			limit = len(tokens)
		}
		phrase := ""
		for end := start + 1; end <= limit; end++ {
			if end == start+1 {
				phrase = tokens[start]
			} else {
				phrase += " " + tokens[end-1]
			}
			if hit, ok := f.Lookup(phrase); ok {
				candidates = append(candidates, FSTScanMatch{
					ID:         hit.ID,
					Distance:   hit.Distance,
					Phrase:     hit.Phrase,
					StartToken: start,
					EndToken:   end,
				})
			}
		}
	}

	if len(candidates) <= 1 {
		return candidates
	}

	sort.Slice(candidates, func(i, j int) bool {
		spanI := candidates[i].EndToken - candidates[i].StartToken
		spanJ := candidates[j].EndToken - candidates[j].StartToken
		if spanI != spanJ {
			return spanI > spanJ
		}
		if candidates[i].Distance != candidates[j].Distance {
			return candidates[i].Distance < candidates[j].Distance
		}
		return candidates[i].StartToken < candidates[j].StartToken
	})

	used := make([]bool, len(tokens))
	var chosen []FSTScanMatch
	for _, c := range candidates {
		overlap := false
		for t := c.StartToken; t < c.EndToken; t++ {
			if used[t] {
				overlap = true
				break
			}
		}
		if overlap {
			continue
		}
		for t := c.StartToken; t < c.EndToken; t++ {
			used[t] = true
		}
		chosen = append(chosen, c)
	}

	sort.Slice(chosen, func(i, j int) bool { return chosen[i].StartToken < chosen[j].StartToken })
	return chosen
}
