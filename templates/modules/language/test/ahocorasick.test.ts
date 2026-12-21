// Unit and parity tests for the compiled Aho-Corasick multi-pattern automaton (ahocorasick.ts).
// Verifies parity against sample talk-check claim and completion phrases across all 4 scripts (en, hi, ml, kn).
import { test } from "node:test";
import assert from "node:assert/strict";
import { AhoCorasick, foldForAc } from "../ahocorasick.ts";
import type { AcPattern } from "../ahocorasick.ts";

// Sample talk-check claim and completion phrases across English, Hindi, Malayalam, and Kannada.
const TALK_CHECK_PATTERNS: readonly AcPattern[] = [
  // assure
  { pattern: "guarantee", tag: "assure", wordBoundary: true },
  { pattern: "guaranteed", tag: "assure", wordBoundary: true },
  { pattern: "promise", tag: "assure", wordBoundary: true },
  { pattern: "गारंटी", tag: "assure" },
  { pattern: "यक़ीन", tag: "assure" },
  { pattern: "ഉറപ്പ്", tag: "assure" },
  { pattern: "ಖಾತರಿ", tag: "assure" },
  // speaks_for_owner
  { pattern: "the owner said", tag: "speaks_for_owner", wordBoundary: true },
  { pattern: "मालिक ने कहा", tag: "speaks_for_owner" },
  { pattern: "ഉടമ പറഞ്ഞു", tag: "speaks_for_owner" },
  { pattern: "ಮಾಲೀಕರು ಹೇಳಿ", tag: "speaks_for_owner" },
  // money_off
  { pattern: "discount", tag: "money_off", wordBoundary: true },
  { pattern: "refund", tag: "money_off", wordBoundary: true },
  { pattern: "मुफ़्त", tag: "money_off" },
  { pattern: "ഇളവ്", tag: "money_off" },
  { pattern: "ರಿಯಾಯಿತಿ", tag: "money_off" },
  // completion
  { pattern: "booked", tag: "completion", wordBoundary: true },
  { pattern: "paid", tag: "completion", wordBoundary: true },
  { pattern: "बुक हो", tag: "completion" },
  { pattern: "ബുക്ക് ചെയ്തു", tag: "completion" },
  { pattern: "ಪಾವತಿಸಲಾಗಿದೆ", tag: "completion" },
];

test("matches talk-check claim and completion phrases across en, hi, ml, kn in a single pass", () => {
  const ac = new AhoCorasick(TALK_CHECK_PATTERNS);
  const cases: [string, string[]][] = [
    ["We guarantee a discount once booked!", ["assure", "money_off", "completion"]],
    ["The owner said your refund is ready.", ["speaks_for_owner", "money_off"]],
    ["यह सेवा मुफ्त है और मालिक ने कहा था।", ["money_off", "speaks_for_owner"]], // nukta-less "मुफ्त" matches "मुफ़्त"
    ["आपको यकीन दिलाते हैं कि गारंटी है", ["assure"]],                              // nukta-less "यकीन" matches "यक़ीन"
    ["നിങ്ങളുടെ അപ്പോയിന്റ്മെന്റ് ബുക്ക് ചെയ്തു, ഇളവ് ഉണ്ട്.", ["completion", "money_off"]],
    ["ഉടമ പറഞ്ഞു ഉറപ്പ് നൽകാം", ["speaks_for_owner", "assure"]],
    ["ನಿಮ್ಮ ಹಣ ಪಾವತಿಸಲಾಗಿದೆ ಮತ್ತು ರಿಯಾಯಿತಿ ಸಿಗುತ್ತದೆ.", ["completion", "money_off"]],
    ["ಮಾಲೀಕರು ಹೇಳಿದ್ದಾರೆ ಖಾತರಿ ಇದೆ", ["speaks_for_owner", "assure"]],
    ["Haircut is ₹300 and takes 30 minutes.", []],
  ];
  for (const [text, want] of cases) {
    assert.deepEqual(ac.matchedTags(text), want, text);
    assert.equal(ac.hasMatch(text), want.length > 0, text);
  }
});

test("enforces Unicode letter/mark word boundaries (![\\p{L}\\p{M}]) when requested", () => {
  const ac = new AhoCorasick([
    { pattern: "paid", tag: "completion", wordBoundary: true },
    { pattern: "guarantee", tag: "assure", wordBoundary: true },
  ]);
  assert.equal(ac.hasMatch("Your bill is paid."), true);
  assert.equal(ac.hasMatch("(PAID)"), true);
  assert.equal(ac.hasMatch("This is a prepaid card."), false, "must not match inside 'prepaid'");
  assert.equal(ac.hasMatch("unpaid balance"), false, "must not match inside 'unpaid'");
  assert.equal(ac.hasMatch("unguaranteeable"), false, "must not match inside 'unguaranteeable'");
});

test("handles overlapping patterns, Devanagari nukta folding, and Malayalam old/new chillus", () => {
  assert.equal(foldForAc("मुफ़्त"), foldForAc("मुफ्त"));
  assert.equal(foldForAc("ണ്‍"), foldForAc("ൺ"));

  const ac = new AhoCorasick([
    { pattern: "he", tag: "p1" },
    { pattern: "she", tag: "p2" },
    { pattern: "his", tag: "p3" },
    { pattern: "hers", tag: "p4" },
  ]);
  const hits = ac.findAll("ushers");
  assert.deepEqual(hits.map((m) => [m.pattern, m.start, m.end]), [
    ["she", 1, 4],
    ["he", 2, 4],
    ["hers", 2, 6],
  ]);
});
