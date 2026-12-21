import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const TEMPLATE_DIR = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const GUIDE_PATH = join(TEMPLATE_DIR, "sell", "guide.en.md");

test("sell/guide.en.md follows the 11-section structure and sober claim rules", () => {
  const md = readFileSync(GUIDE_PATH, "utf8");

  // Verify sections 1 through 11 appear in strict order.
  let lastIdx = -1;
  for (let i = 1; i <= 11; i++) {
    const marker = `\n## ${i}. `;
    const idx = md.indexOf(marker);
    assert.ok(idx > lastIdx, `missing or out-of-order section heading "${marker.trim()}"`);
    lastIdx = idx;
  }

  // Must state core disclaimer, STOP opt-out, non-submission, and photo wipe.
  assert.ok(md.includes("Checklist and draft only — the issuing office decides eligibility."));
  assert.ok(md.includes("STOP"));
  assert.ok(md.includes("stored_photos_count: 0"));
  assert.ok(md.includes("never auto-submits"));

  // Check that outside section 7 ("Never say"), no banned claim words appear.
  const sec7Start = md.indexOf("\n## 7. ");
  const sec8Start = md.indexOf("\n## 8. ");
  const outsideNeverSay = (md.slice(0, sec7Start) + md.slice(sec8Start)).toLowerCase();
  for (const banned of ["guaranteed", "certified", "tamper-proof", "we take the risk"]) {
    assert.ok(!outsideNeverSay.includes(banned), `banned claim word "${banned}" found outside section 7`);
  }
});
