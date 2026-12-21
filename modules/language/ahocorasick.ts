// Single-pass O(n) compiled Aho-Corasick multi-pattern automaton with Unicode NFD folding (dropping Devanagari
// nukta U+093C, matching modules/assistant/talk-check.ts) and optional Unicode letter/mark word-boundary checks
// (?<![\p{L}\p{M}]) ... (?![\p{L}\p{M}]). Zero dependencies.
//
// Designed for deterministic multi-script scanning of claim, completion, and banned phrases across English, Hindi,
// Malayalam, and Kannada without catastrophic regex backtracking or repeated full-text passes.
import { plain } from "./format.ts";

export interface AcPattern {
  /** Literal phrase to match (folded at compile time). */
  pattern: string;
  /** Optional category tag (e.g. "assure", "speaks_for_owner", "money_off", "completion"). */
  tag?: string;
  /** Require Unicode letter/mark word boundaries (![\p{L}\p{M}]) on both sides. Overrides compiler default. */
  wordBoundary?: boolean;
}

export interface AcOptions {
  /** Default word-boundary setting for patterns that do not specify one. Default false. */
  wordBoundary?: boolean;
}

export interface AcMatch {
  pattern: string;
  tag: string;
  /** Inclusive start code-point index in the folded text. */
  start: number;
  /** Exclusive end code-point index in the folded text. */
  end: number;
}

/**
 * Fold text the exact way talk-check.ts does: plain() (NFC, chillu, ZWJ/ZWNJ, Indic digits),
 * then NFD with Devanagari nukta (U+093C) dropped, then lowercase.
 */
export function foldForAc(text: string): string {
  return plain(text).normalize("NFD").replace(/\u093c/gu, "").toLowerCase();
}

const LETTER_OR_MARK = /[\p{L}\p{M}]/u;
const isLetterOrMark = (ch: string): boolean => LETTER_OR_MARK.test(ch);

interface CompiledPattern {
  pattern: string;
  tag: string;
  runeLen: number;
  wordBoundary: boolean;
}

interface AcNode {
  next: Map<string, number>;
  fail: number;
  outputs: CompiledPattern[];
}

/** Compiled Aho-Corasick multi-pattern automaton over Unicode code points. */
export class AhoCorasick {
  private readonly nodes: readonly AcNode[];

  constructor(patterns: readonly (string | AcPattern)[], options: AcOptions = {}) {
    const defaultBoundary = options.wordBoundary ?? false;
    const nodes: AcNode[] = [{ next: new Map(), fail: 0, outputs: [] }];

    for (const item of patterns) {
      const spec: AcPattern = typeof item === "string" ? { pattern: item } : item;
      const folded = foldForAc(spec.pattern);
      const chars = [...folded];
      if (chars.length === 0) continue;

      let state = 0;
      for (const ch of chars) {
        let target = nodes[state].next.get(ch);
        if (target === undefined) {
          target = nodes.length;
          nodes.push({ next: new Map(), fail: 0, outputs: [] });
          nodes[state].next.set(ch, target);
        }
        state = target;
      }
      nodes[state].outputs.push({
        pattern: spec.pattern,
        tag: spec.tag ?? "",
        runeLen: chars.length,
        wordBoundary: spec.wordBoundary ?? defaultBoundary,
      });
    }

    // BFS failure-link construction and dictionary-suffix output propagation.
    const queue: number[] = [];
    for (const target of nodes[0].next.values()) {
      nodes[target].fail = 0;
      queue.push(target);
    }

    for (let qIdx = 0; qIdx < queue.length; qIdx++) {
      const state = queue[qIdx];
      for (const [ch, target] of nodes[state].next) {
        queue.push(target);
        let f = nodes[state].fail;
        while (f !== 0 && !nodes[f].next.has(ch)) {
          f = nodes[f].fail;
        }
        const failTarget = nodes[f].next.get(ch) ?? 0;
        nodes[target].fail = failTarget;
        if (nodes[failTarget].outputs.length > 0) {
          nodes[target].outputs.push(...nodes[failTarget].outputs);
        }
      }
    }

    this.nodes = nodes;
  }

  /** Number of automaton states (including root). */
  get stateCount(): number {
    return this.nodes.length;
  }

  private step(state: number, ch: string): number {
    let cur = state;
    while (cur !== 0 && !this.nodes[cur].next.has(ch)) {
      cur = this.nodes[cur].fail;
    }
    return this.nodes[cur].next.get(ch) ?? 0;
  }

  private boundaryOk(chars: readonly string[], start: number, end: number): boolean {
    if (start > 0 && isLetterOrMark(chars[start - 1])) return false;
    if (end < chars.length && isLetterOrMark(chars[end])) return false;
    return true;
  }

  /** Single-pass O(n) scan returning all matching patterns (respecting per-pattern word boundaries). */
  findAll(text: string): AcMatch[] {
    if (this.nodes.length <= 1) return [];
    const chars = [...foldForAc(text)];
    const matches: AcMatch[] = [];
    let state = 0;

    for (let i = 0; i < chars.length; i++) {
      state = this.step(state, chars[i]);
      const outputs = this.nodes[state].outputs;
      if (outputs.length === 0) continue;
      const end = i + 1;
      for (const p of outputs) {
        const start = end - p.runeLen;
        if (p.wordBoundary && !this.boundaryOk(chars, start, end)) continue;
        matches.push({ pattern: p.pattern, tag: p.tag, start, end });
      }
    }
    return matches;
  }

  /** Single-pass scan returning true on the first valid match (early exit). */
  hasMatch(text: string): boolean {
    if (this.nodes.length <= 1) return false;
    const chars = [...foldForAc(text)];
    let state = 0;

    for (let i = 0; i < chars.length; i++) {
      state = this.step(state, chars[i]);
      const outputs = this.nodes[state].outputs;
      if (outputs.length === 0) continue;
      const end = i + 1;
      for (const p of outputs) {
        const start = end - p.runeLen;
        if (!p.wordBoundary || this.boundaryOk(chars, start, end)) return true;
      }
    }
    return false;
  }

  /** Deduplicated list of matched non-empty tags in order of first match. */
  matchedTags(text: string): string[] {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const m of this.findAll(text)) {
      if (m.tag && !seen.has(m.tag)) {
        seen.add(m.tag);
        out.push(m.tag);
      }
    }
    return out;
  }
}
