// Unit and parity tests for top-K candidate narrowing (narrow.ts).
// Verifies small-catalogue passthrough (<= 12), FST exact + Levenshtein-1 ranking, token overlap, and keepIds retention.
import { test } from "node:test";
import assert from "node:assert/strict";
import { DEFAULT_NARROW_K, DEFAULT_NARROW_THRESHOLD, narrowCandidates } from "../narrow.ts";
import type { NarrowCandidate } from "../narrow.ts";

function makeCatalogue(): NarrowCandidate[] {
  return [
    { id: "svc-01", aliases: ["Head Massage", "सिर की मालिश"] },
    { id: "svc-02", aliases: ["Foot Spa", "पैर स्पा"] },
    { id: "svc-03", aliases: ["Beard Trim", "दाढ़ी ट्रिम"] },
    { id: "svc-04", aliases: ["Shave", "शेव"] },
    { id: "svc-05", aliases: ["Shape", "ब्रो शेप"] },
    { id: "svc-06", aliases: ["Threading", "थ्रेडिंग"] },
    { id: "svc-07", aliases: ["Waxing", "वैक्सिंग"] },
    { id: "svc-08", aliases: ["Manicure", "मैनीक्योर"] },
    { id: "svc-09", aliases: ["Pedicure", "पेडीक्योर"] },
    { id: "svc-10", aliases: ["Hair Colour", "बालों का रंग"] },
    { id: "svc-11", aliases: ["Keratin Treatment", "केराटिन"] },
    { id: "svc-12", aliases: ["Bridal Makeup", "ब्राइडल मेकअप"] },
    { id: "svc-13", aliases: ["Haircut", "बाल कटवाना", "മുടി വെട്ട്", "ಕೂದಲು ಕತ್ತರಿಸುವುದು"] },
    { id: "svc-14", aliases: ["Masala Dosa", "मसाला डोसा", "മസാല ദോശ", "ಮಸಾಲ ದೋಸೆ"] },
    { id: "svc-15", aliases: ["Gold Facial", "गोल्ड फेशियल"] },
  ];
}

test("small catalogues (<= 12 items) pass through unchanged in original order", () => {
  const small = makeCatalogue().slice(0, DEFAULT_NARROW_THRESHOLD);
  const out = narrowCandidates(small, "hairct");
  assert.deepEqual(out.map((c) => c.id), small.map((c) => c.id));
});

test("large catalogues (> 12 items) narrow to top 8 using FST exact, Levenshtein-1, and token overlap", () => {
  const cat = makeCatalogue();
  assert.ok(cat.length > DEFAULT_NARROW_THRESHOLD);

  // Typo "hairct" finds svc-13 (Haircut) at rank 0 even though it is at index 12 in the catalogue.
  const out1 = narrowCandidates(cat, "kal shaam hairct chahiye");
  assert.equal(out1.length, DEFAULT_NARROW_K);
  assert.equal(out1[0].id, "svc-13");

  // Malayalam exact match finds svc-14 (Masala Dosa) at rank 0.
  const out2 = narrowCandidates(cat, "എനിക്ക് മസാല ദോശ വേണം");
  assert.equal(out2.length, DEFAULT_NARROW_K);
  assert.equal(out2[0].id, "svc-14");

  // Token overlap ("bridal") surfaces svc-12 (Bridal Makeup) at rank 0.
  const out3 = narrowCandidates(cat, "do you do bridal?");
  assert.equal(out3.length, DEFAULT_NARROW_K);
  assert.equal(out3[0].id, "svc-12");

  // Tied distance-1 query ("shaze" -> Shave & Shape) boosts BOTH into the top-K shortlist.
  const out4 = narrowCandidates(cat, "shaze");
  const ids4 = new Set(out4.map((c) => c.id));
  assert.ok(ids4.has("svc-04"), "Shave must be in top-K shortlist");
  assert.ok(ids4.has("svc-05"), "Shape must be in top-K shortlist");
});

test("always retains keepIds (exact rule matches) even when query text does not mention them", () => {
  const cat = makeCatalogue();
  const out = narrowCandidates(cat, "book gold facial tomorrow", { keepIds: ["svc-15", "svc-13"] });
  assert.equal(out.length, DEFAULT_NARROW_K);
  const ids = new Set(out.map((c) => c.id));
  assert.ok(ids.has("svc-15"));
  assert.ok(ids.has("svc-13"), "kept exact rule match must never be dropped");
});
