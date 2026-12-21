// Top-K candidate narrowing for shop catalogues (services, menu items, listings) before Step-1 System One
// or Step-2 small-local-model calls. Zero dependencies.
//
// Large shops (50-200 items) overflow small-model attention and ChoiceQuestion criteria budgets. When the
// catalogue exceeds `threshold` (default 12), this narrows it to the top `k` (default 8) candidates by
// combining Step-0 AliasFst matches (exact + Levenshtein-1) with multilingual token overlap, while ALWAYS
// retaining exact rule matches (`keepIds`). Catalogues of size <= threshold pass through unchanged.
import { AliasFst, normaliseAlias, tokeniseAlias } from "../language/fst.ts";
import type { FstEntry } from "../language/fst.ts";

export const DEFAULT_NARROW_K = 8;
export const DEFAULT_NARROW_THRESHOLD = 12;

export interface NarrowCandidate {
  id: string;
  aliases: readonly string[];
}

export interface NarrowOptions {
  /** Maximum number of candidates to return once narrowing triggers. Default 8. */
  k?: number;
  /** Minimum catalogue size above which narrowing triggers. Catalogues <= threshold pass through untouched. Default 12. */
  threshold?: number;
  /** Canonical IDs that MUST always be retained (e.g. an exact rule-parser match). */
  keepIds?: readonly string[];
}

/**
 * Narrow a catalogue of items to the top K candidates for `query`.
 * Preserves original objects and returns the full list unchanged when `items.length <= threshold`.
 */
export function narrowCandidates<T extends NarrowCandidate>(
  items: readonly T[],
  query: string,
  options: NarrowOptions = {},
): T[] {
  const k = options.k ?? DEFAULT_NARROW_K;
  const threshold = options.threshold ?? DEFAULT_NARROW_THRESHOLD;
  if (items.length <= threshold || k <= 0) {
    return [...items];
  }

  const keepSet = new Set(options.keepIds ?? []);

  // 1. Build Step-0 FST over all candidate aliases (plus candidate IDs).
  const entries: FstEntry[] = [];
  for (const item of items) {
    entries.push({ alias: item.id, id: item.id });
    for (const a of item.aliases) {
      if (a) entries.push({ alias: a, id: item.id });
    }
  }
  const fst = new AliasFst(entries);

  const scores = new Map<string, number>();
  const addScore = (id: string, delta: number) => {
    scores.set(id, (scores.get(id) ?? 0) + delta);
  };

  // Multi-token scan hits (unambiguous phrase matches).
  for (const hit of fst.scan(query)) {
    addScore(hit.id, hit.distance === 0 ? 100 : 60);
  }

  // Per-token lookupAll so even tied distance-1 candidates get boosted into the top-K shortlist.
  const qTokens = [...new Set(tokeniseAlias(query))];
  for (const qt of qTokens) {
    const res = fst.lookupAll(qt);
    if (res.ids.length > 0) {
      const boost = res.distance === 0 ? 40 : 25;
      for (const id of res.ids) addScore(id, boost);
    }
  }

  // 2. Multilingual token-overlap, prefix, and substring scoring.
  if (qTokens.length > 0) {
    for (const item of items) {
      const aliasNorms = [normaliseAlias(item.id), ...item.aliases.map(normaliseAlias)].filter(Boolean);
      const candTokens = new Set<string>();
      for (const norm of aliasNorms) {
        for (const t of tokeniseAlias(norm)) candTokens.add(t);
      }
      let overlap = 0;
      for (const qt of qTokens) {
        if (candTokens.has(qt)) {
          overlap += 12;
          continue;
        }
        const qtLen = [...qt].length;
        let matchedPrefix = false;
        if (qtLen >= 3) {
          for (const ct of candTokens) {
            if (ct.startsWith(qt) || ([...ct].length >= 3 && qt.startsWith(ct))) {
              matchedPrefix = true;
              break;
            }
          }
        }
        if (matchedPrefix) {
          overlap += 5;
          continue;
        }
        if (qtLen >= 4 && aliasNorms.some((a) => a.includes(qt))) {
          overlap += 2;
        }
      }
      if (overlap > 0) addScore(item.id, overlap);
    }
  }

  // 3. Deterministic ranking: kept exact matches first, then score desc, then catalogue index asc.
  const ranked = items.map((item, index) => ({
    item,
    index,
    kept: keepSet.has(item.id),
    score: scores.get(item.id) ?? 0,
  }));

  ranked.sort((a, b) => {
    if (a.kept !== b.kept) return a.kept ? -1 : 1;
    if (a.score !== b.score) return b.score - a.score;
    return a.index - b.index;
  });

  const keptCount = ranked.filter((r) => r.kept).length;
  const limit = Math.max(k, keptCount);
  return ranked.slice(0, limit).map((r) => r.item);
}
