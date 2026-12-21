package language

// Single-pass O(n) compiled Aho-Corasick multi-pattern automaton with Unicode NFD folding (dropping Devanagari
// nukta U+093C, matching modules/assistant/talk-check.ts) and optional Unicode letter/mark word-boundary checks
// (![\p{L}\p{M}]). Zero external dependencies (the Go twin of modules/language/ahocorasick.ts).
//
// Designed for deterministic multi-script scanning of claim, completion, and banned phrases across English, Hindi,
// Malayalam, and Kannada without regex backtracking or repeated full-text passes.

import (
	"strings"
	"unicode"
)

// ACPattern specifies one literal phrase to compile into the Aho-Corasick automaton.
type ACPattern struct {
	Pattern      string
	Tag          string
	WordBoundary bool
}

// ACMatch is one matched occurrence in the folded text (code-point indices).
type ACMatch struct {
	Pattern string
	Tag     string
	Start   int
	End     int
}

// FoldAC folds text identically to talk-check.ts and ahocorasick.ts:
// Plain (NFC, Malayalam chillu, ZWJ/ZWNJ, Indic digits) -> NFD drop Devanagari nukta (U+093C) -> lowercase.
func FoldAC(text string) string {
	return strings.ToLower(Fold(Plain(text)))
}

func isACLetterOrMark(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsMark(r)
}

type acCompiledPattern struct {
	pattern      string
	tag          string
	runeLen      int
	wordBoundary bool
}

type acNode struct {
	next    map[rune]int
	fail    int
	outputs []acCompiledPattern
}

// AhoCorasick is a compiled multi-pattern automaton over Unicode runes.
type AhoCorasick struct {
	nodes []acNode
}

// NewAhoCorasick compiles literal patterns into a single-pass Aho-Corasick automaton.
func NewAhoCorasick(patterns []ACPattern) *AhoCorasick {
	nodes := []acNode{{next: map[rune]int{}}}

	for _, spec := range patterns {
		folded := []rune(FoldAC(spec.Pattern))
		if len(folded) == 0 {
			continue
		}
		state := 0
		for _, r := range folded {
			target, ok := nodes[state].next[r]
			if !ok {
				target = len(nodes)
				nodes = append(nodes, acNode{next: map[rune]int{}})
				nodes[state].next[r] = target
			}
			state = target
		}
		nodes[state].outputs = append(nodes[state].outputs, acCompiledPattern{
			pattern:      spec.Pattern,
			tag:          spec.Tag,
			runeLen:      len(folded),
			wordBoundary: spec.WordBoundary,
		})
	}

	// BFS failure links and dictionary-suffix output propagation.
	var queue []int
	for _, target := range nodes[0].next {
		nodes[target].fail = 0
		queue = append(queue, target)
	}
	for head := 0; head < len(queue); head++ {
		state := queue[head]
		for r, target := range nodes[state].next {
			queue = append(queue, target)
			f := nodes[state].fail
			for f != 0 {
				if _, ok := nodes[f].next[r]; ok {
					break
				}
				f = nodes[f].fail
			}
			failTarget := nodes[f].next[r]
			nodes[target].fail = failTarget
			if len(nodes[failTarget].outputs) > 0 {
				nodes[target].outputs = append(nodes[target].outputs, nodes[failTarget].outputs...)
			}
		}
	}

	return &AhoCorasick{nodes: nodes}
}

// StateCount returns the number of states in the compiled automaton (including root).
func (ac *AhoCorasick) StateCount() int { return len(ac.nodes) }

func (ac *AhoCorasick) step(state int, r rune) int {
	cur := state
	for cur != 0 {
		if next, ok := ac.nodes[cur].next[r]; ok {
			return next
		}
		cur = ac.nodes[cur].fail
	}
	return ac.nodes[0].next[r]
}

func acBoundaryOK(runes []rune, start, end int) bool {
	if start > 0 && isACLetterOrMark(runes[start-1]) {
		return false
	}
	if end < len(runes) && isACLetterOrMark(runes[end]) {
		return false
	}
	return true
}

// FindAll runs a single-pass O(n) scan returning all valid pattern matches.
func (ac *AhoCorasick) FindAll(text string) []ACMatch {
	if len(ac.nodes) <= 1 {
		return nil
	}
	runes := []rune(FoldAC(text))
	var matches []ACMatch
	state := 0

	for i, r := range runes {
		state = ac.step(state, r)
		outputs := ac.nodes[state].outputs
		if len(outputs) == 0 {
			continue
		}
		end := i + 1
		for _, p := range outputs {
			start := end - p.runeLen
			if p.wordBoundary && !acBoundaryOK(runes, start, end) {
				continue
			}
			matches = append(matches, ACMatch{Pattern: p.pattern, Tag: p.tag, Start: start, End: end})
		}
	}
	return matches
}

// HasMatch runs a single-pass scan returning true on the first valid match.
func (ac *AhoCorasick) HasMatch(text string) bool {
	if len(ac.nodes) <= 1 {
		return false
	}
	runes := []rune(FoldAC(text))
	state := 0

	for i, r := range runes {
		state = ac.step(state, r)
		outputs := ac.nodes[state].outputs
		if len(outputs) == 0 {
			continue
		}
		end := i + 1
		for _, p := range outputs {
			start := end - p.runeLen
			if !p.wordBoundary || acBoundaryOK(runes, start, end) {
				return true
			}
		}
	}
	return false
}

// MatchedTags returns deduplicated non-empty tags in order of first match.
func (ac *AhoCorasick) MatchedTags(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range ac.FindAll(text) {
		if m.Tag != "" && !seen[m.Tag] {
			seen[m.Tag] = true
			out = append(out, m.Tag)
		}
	}
	return out
}
