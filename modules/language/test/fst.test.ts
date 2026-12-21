// Unit and parity tests for Step-0 minimal acyclic FST + Levenshtein-1 matcher (fst.ts).
// Shares the same multilingual entries and query vectors with go/internal/language/fst_test.go.
import { test } from "node:test";
import assert from "node:assert/strict";
import { AliasFst, normaliseAlias } from "../fst.ts";
import type { FstEntry } from "../fst.ts";

const ENTRIES: readonly FstEntry[] = [
  { alias: "Masala Dosa", id: "item:masala-dosa" },
  { alias: "मसाला डोसा", id: "item:masala-dosa" },
  { alias: "മസാല ദോശ", id: "item:masala-dosa" },
  { alias: "ಮಸಾಲ ದೋಸೆ", id: "item:masala-dosa" },
  { alias: "Dosa", id: "item:plain-dosa" },
  { alias: "Thrissur", id: "town:thrissur" },
  { alias: "തൃശ്ശൂർ", id: "town:thrissur" },
  { alias: "Haircut", id: "svc:haircut" },
  { alias: "बाल कटवाना", id: "svc:haircut" },
  { alias: "മുടി വെട്ട്", id: "svc:haircut" },
  { alias: "ಕೂದಲು ಕತ್ತರಿಸುವುದು", id: "svc:haircut" },
  { alias: "Beard Cut", id: "svc:beard-cut" },
  { alias: "Facial", id: "svc:facial" },
  { alias: "Shave", id: "svc:shave" },
  { alias: "Shape", id: "svc:shape" },
  { alias: "Café Latte", id: "item:cafe-latte" },
  { alias: "मुफ़्त परामर्श", id: "svc:free-consult" },
];

test("exact matches across en, hi, ml, kn, Latin diacritics, and Devanagari nukta folding", () => {
  const fst = new AliasFst(ENTRIES);
  const exactCases: [string, string][] = [
    ["masala dosa", "item:masala-dosa"],
    ["MASALA  DOSA", "item:masala-dosa"],
    ["मसाला डोसा", "item:masala-dosa"],
    ["മസാല ദോശ", "item:masala-dosa"],
    ["ಮಸಾಲ ದೋಸೆ", "item:masala-dosa"],
    ["Thrissur", "town:thrissur"],
    ["തൃശ്ശൂർ", "town:thrissur"],
    ["haircut", "svc:haircut"],
    ["बाल कटवाना", "svc:haircut"],
    ["മുടി വെട്ട്", "svc:haircut"],
    ["ಕೂದಲು ಕತ್ತರಿಸುವುದು", "svc:haircut"],
    ["cafe latte", "item:cafe-latte"],
    ["मुफ्त परामर्श", "svc:free-consult"],
  ];
  for (const [q, want] of exactCases) {
    const hit = fst.lookup(q);
    assert.ok(hit, `expected exact match for "${q}"`);
    assert.equal(hit.id, want, q);
    assert.equal(hit.distance, 0, q);
  }
});

test("deterministic Levenshtein-1 fuzzy matching for >= 5 code points (deletion, insertion, substitution)", () => {
  const fst = new AliasFst(ENTRIES);
  const typoCases: [string, string][] = [
    ["masla dosa", "item:masala-dosa"],  // missing 'a'
    ["thrissr", "town:thrissur"],        // missing 'u'
    ["hairct", "svc:haircut"],           // missing 'u'
    ["hairkut", "svc:haircut"],          // substitution 'c' -> 'k'
    ["haircuut", "svc:haircut"],         // extra 'u'
    ["haircu", "svc:haircut"],           // missing trailing 't'
    ["faciall", "svc:facial"],           // extra trailing 'l'
  ];
  for (const [q, want] of typoCases) {
    const hit = fst.lookup(q);
    assert.ok(hit, `expected distance-1 match for "${q}"`);
    assert.equal(hit.id, want, q);
    assert.equal(hit.distance, 1, q);
  }
});

test("refuses ambiguous distance-1 ties, short-token fuzzy (< 5 runes), and distance >= 2", () => {
  const fst = new AliasFst(ENTRIES);
  // "shaze" is distance 1 from BOTH "shave" (svc:shave) and "shape" (svc:shape) -> MUST return undefined!
  assert.equal(fst.lookup("shaze"), undefined, "ambiguous distance-1 tie must be refused");
  const allTie = fst.lookupAll("shaze");
  assert.deepEqual(allTie.ids, ["svc:shape", "svc:shave"]);
  assert.equal(allTie.distance, 1);

  // Short token (< 5 runes): "dos" is distance 1 from "dosa" (4 runes) -> refused!
  assert.equal(fst.lookup("dos"), undefined, "short query (< 5 runes) must not fuzzy match");
  // Exact short token still works!
  assert.equal(fst.lookup("dosa")?.id, "item:plain-dosa");
  assert.equal(fst.lookup("dosa")?.distance, 0);

  // Distance 2 -> refused!
  assert.equal(fst.lookup("hrct"), undefined);
  assert.equal(fst.lookup("thrxxr"), undefined);

  // Ambiguous exact alias shared by two distinct IDs -> refused by lookup().
  const ambig = new AliasFst([{ alias: "cut", id: "svc:a" }, { alias: "cut", id: "svc:b" }]);
  assert.equal(ambig.lookup("cut"), undefined);
  assert.deepEqual(ambig.lookupAll("cut").ids, ["svc:a", "svc:b"]);
});

test("multi-token phrase scanning prefers longest spans and returns non-overlapping matches in order", () => {
  const fst = new AliasFst(ENTRIES);

  // "masla dosa" (span 2, dist 1) beats "dosa" (span 1, dist 0); "thrissr" also matched.
  const hits1 = fst.scan("Need 2 masla dosa near thrissr please");
  assert.deepEqual(hits1.map((h) => [h.id, h.distance]), [
    ["item:masala-dosa", 1],
    ["town:thrissur", 1],
  ]);

  // Mixed script + typo.
  const hits2 = fst.scan("kal shaam hairct aur facial chahiye");
  assert.deepEqual(hits2.map((h) => [h.id, h.distance]), [
    ["svc:haircut", 1],
    ["svc:facial", 0],
  ]);

  // Malayalam sentence.
  const hits3 = fst.scan("എനിക്ക് മസാല ദോശ വേണം തൃശ്ശൂർ");
  assert.deepEqual(hits3.map((h) => [h.id, h.distance]), [
    ["item:masala-dosa", 0],
    ["town:thrissur", 0],
  ]);
});

test("minimal acyclic FST shares identical suffix states", () => {
  const fst = new AliasFst([
    { alias: "haircut", id: "svc:a" },
    { alias: "beardcut", id: "svc:a" },
  ]);
  // Uncompacted trie would have 1 + 7 + 8 = 16 states; shared "cut" suffix merges 4 states (including terminal).
  assert.ok(fst.stateCount < 16, `expected suffix compaction (< 16 states), got ${fst.stateCount}`);
  assert.equal(normaliseAlias("  Café  मुफ़्त "), "cafe मुफ्त");
});
