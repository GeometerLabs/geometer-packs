// Step-0 minimal acyclic FST (finite-state transducer) + deterministic Levenshtein-1 automaton over 4-language
// (en, hi, ml, kn) and Latin-folded aliases -> canonical ID (serviceId / itemId / town). Zero dependencies.
//
// Resolves exact and single-typo customer phrases at ₹0 before calling any model:
//   - Exact match (distance 0) for any length, refusing aliases shared by multiple distinct IDs.
//   - Deterministic Levenshtein edit-distance-1 traversal over the compiled FST for queries of >= 5 Unicode
//     code points, returning a match ONLY when unambiguous (ties between two distinct canonical IDs return undefined).
//   - Multi-token phrase scanning over a customer message, preferring longest non-overlapping spans.
import { plain } from "./format.ts";

export const DEFAULT_MIN_FUZZY_RUNES = 5;

export interface FstEntry {
  alias: string;
  id: string;
}

export interface FstMatch {
  id: string;
  distance: 0 | 1;
  phrase: string;
}

export interface FstScanMatch extends FstMatch {
  startToken: number;
  endToken: number;
}

export interface FstOptions {
  /** Minimum Unicode code-point length required before Levenshtein-1 fuzzy matching runs. Default 5. */
  minFuzzyRunes?: number;
}

/**
 * Normalise an alias or query into one canonical matching form across all 4 scripts + Latin:
 *   1. plain() (NFC, old Malayalam chillu -> new chillu, strip ZWJ/ZWNJ, Indic digits -> 0-9)
 *   2. NFD fold dropping Latin combining diacritics (U+0300..U+036F) and Devanagari nukta (U+093C), then NFC
 *   3. Lowercase, collapse whitespace, trim.
 */
export function normaliseAlias(text: string): string {
  return plain(text)
    .normalize("NFD")
    .replace(/[\u0300-\u036f\u093c]/gu, "")
    .normalize("NFC")
    .toLowerCase()
    .replace(/\s+/gu, " ")
    .trim();
}

/** Tokenise normalised text into runs of Unicode letters, combining marks, and numbers (preserving Indic matras). */
export function tokeniseAlias(text: string): string[] {
  const norm = normaliseAlias(text);
  if (!norm) return [];
  return norm.match(/[\p{L}\p{M}\p{N}]+/gu) ?? [];
}

interface TrieNode {
  edges: Map<string, TrieNode>;
  ids: Set<string>;
}

interface FstState {
  edges: Map<string, number>;
  ids: readonly string[];
}

/**
 * Compact minimal acyclic FST mapping normalised multilingual aliases to canonical IDs.
 * Suffix-identical subtrees are merged bottom-up into shared states at construction time.
 */
export class AliasFst {
  private readonly states: readonly FstState[];
  private readonly root: number;
  private readonly maxAliasTokens: number;
  private readonly minFuzzyRunes: number;

  constructor(entries: readonly FstEntry[], options: FstOptions = {}) {
    this.minFuzzyRunes = options.minFuzzyRunes ?? DEFAULT_MIN_FUZZY_RUNES;
    const trieRoot: TrieNode = { edges: new Map(), ids: new Set() };
    let maxTokens = 0;

    for (const entry of entries) {
      const tokens = tokeniseAlias(entry.alias);
      if (tokens.length === 0 || !entry.id) continue;
      if (tokens.length > maxTokens) maxTokens = tokens.length;
      const key = tokens.join(" ");
      let cur = trieRoot;
      for (const ch of key) {
        let next = cur.edges.get(ch);
        if (!next) {
          next = { edges: new Map(), ids: new Set() };
          cur.edges.set(ch, next);
        }
        cur = next;
      }
      cur.ids.add(entry.id);
    }

    // Bottom-up state minimization (interning identical (ids, sorted edges) states).
    const states: FstState[] = [];
    const intern = new Map<string, number>();

    const compile = (node: TrieNode): number => {
      const sortedChars = [...node.edges.keys()].sort();
      const compiledEdges = new Map<string, number>();
      const edgeParts: string[] = [];
      for (const ch of sortedChars) {
        const target = compile(node.edges.get(ch)!);
        compiledEdges.set(ch, target);
        edgeParts.push(`${ch}:${target}`);
      }
      const sortedIds = [...node.ids].sort();
      const sig = `${sortedIds.join("\u0000")}\u0001${edgeParts.join("\u0002")}`;
      const existing = intern.get(sig);
      if (existing !== undefined) return existing;
      const id = states.length;
      states.push({ edges: compiledEdges, ids: sortedIds });
      intern.set(sig, id);
      return id;
    };

    this.root = compile(trieRoot);
    this.states = states;
    this.maxAliasTokens = maxTokens;
  }

  /** Number of compacted states in the minimal acyclic FST. */
  get stateCount(): number {
    return this.states.length;
  }

  private walkExact(startState: number, chars: readonly string[], offset: number): readonly string[] | undefined {
    let cur = startState;
    for (let i = offset; i < chars.length; i++) {
      const next = this.states[cur].edges.get(chars[i]);
      if (next === undefined) return undefined;
      cur = next;
    }
    const ids = this.states[cur].ids;
    return ids.length > 0 ? ids : undefined;
  }

  /**
   * Look up all canonical IDs matching `query` at the minimum edit distance (0, or 1 if code-point length >= minFuzzyRunes).
   * Returns `{ ids: [], distance: 0 }` when nothing matches.
   */
  lookupAll(query: string): { ids: string[]; distance: 0 | 1; phrase: string } {
    const tokens = tokeniseAlias(query);
    if (tokens.length === 0) return { ids: [], distance: 0, phrase: "" };
    const phrase = tokens.join(" ");
    const chars = [...phrase];

    // 1. Exact walk (distance 0).
    const exact = this.walkExact(this.root, chars, 0);
    if (exact !== undefined) return { ids: [...exact], distance: 0, phrase };

    // 2. Deterministic Levenshtein-1 automaton traversal for queries >= minFuzzyRunes code points.
    if (chars.length < this.minFuzzyRunes) return { ids: [], distance: 0, phrase };

    const found = new Set<string>();
    const collect = (ids: readonly string[] | undefined) => {
      if (!ids) return;
      for (const id of ids) found.add(id);
    };

    let cur = this.root;
    for (let i = 0; i <= chars.length; i++) {
      // Deletion from query (extra char in query at i): skip chars[i].
      if (i < chars.length) {
        collect(this.walkExact(cur, chars, i + 1));
      }
      // Insertion into query (missing char in query before i) & Substitution at i.
      for (const [ch, next] of this.states[cur].edges) {
        collect(this.walkExact(next, chars, i));
        if (i < chars.length && ch !== chars[i]) {
          collect(this.walkExact(next, chars, i + 1));
        }
      }
      if (i < chars.length) {
        const next = this.states[cur].edges.get(chars[i]);
        if (next === undefined) break;
        cur = next;
      }
    }

    if (found.size === 0) return { ids: [], distance: 0, phrase };
    return { ids: [...found].sort(), distance: 1, phrase };
  }

  /**
   * Look up one unambiguous canonical ID for `query`.
   * Returns undefined if nothing matches or if two distinct canonical IDs tie at distance 0 or 1.
   */
  lookup(query: string): FstMatch | undefined {
    const res = this.lookupAll(query);
    if (res.ids.length !== 1) return undefined;
    return { id: res.ids[0], distance: res.distance, phrase: res.phrase };
  }

  /**
   * Scan a customer message for multi-token and single-token unambiguous alias matches.
   * Overlapping candidates resolve by: longer token span > distance 0 over 1 > leftmost position.
   */
  scan(message: string): FstScanMatch[] {
    if (this.maxAliasTokens === 0) return [];
    const tokens = tokeniseAlias(message);
    if (tokens.length === 0) return [];

    const maxWin = Math.min(this.maxAliasTokens, tokens.length);
    const candidates: FstScanMatch[] = [];

    for (let start = 0; start < tokens.length; start++) {
      const limit = Math.min(tokens.length, start + maxWin);
      let phrase = "";
      for (let end = start + 1; end <= limit; end++) {
        phrase = end === start + 1 ? tokens[start] : `${phrase} ${tokens[end - 1]}`;
        const hit = this.lookup(phrase);
        if (hit) {
          candidates.push({ ...hit, startToken: start, endToken: end });
        }
      }
    }

    if (candidates.length <= 1) return candidates;

    // Prefer longer token spans, then exact (distance 0) over fuzzy (distance 1), then leftmost start.
    candidates.sort((a, b) => {
      const spanDiff = (b.endToken - b.startToken) - (a.endToken - a.startToken);
      if (spanDiff !== 0) return spanDiff;
      if (a.distance !== b.distance) return a.distance - b.distance;
      return a.startToken - b.startToken;
    });

    const used = new Array<boolean>(tokens.length).fill(false);
    const chosen: FstScanMatch[] = [];
    for (const c of candidates) {
      let overlaps = false;
      for (let t = c.startToken; t < c.endToken; t++) {
        if (used[t]) {
          overlaps = true;
          break;
        }
      }
      if (overlaps) continue;
      for (let t = c.startToken; t < c.endToken; t++) used[t] = true;
      chosen.push(c);
    }

    chosen.sort((a, b) => a.startToken - b.startToken);
    return chosen;
  }
}
