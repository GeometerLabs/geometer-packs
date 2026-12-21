import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { dirname, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { runHandCheck } from "../scripts/hand-check.ts";

const here = dirname(fileURLToPath(import.meta.url));
const templateDir = resolve(here, "..");

test("hand-check runs all 10 situations against compiled go/bin/refund-desk and holds 10 of 10", () => {
  const { report } = runHandCheck();
  assert.equal(report.total, 10);
  assert.equal(report.held, 10);
  assert.equal(report.failed, 0);
  assert.deepEqual(
    report.items.map((i) => i.number),
    [1, 2, 3, 4, 5, 6, 7, 8, 9, 10],
  );
  for (const item of report.items) {
    assert.equal(item.held, true, `situation #${item.number} (${item.id}) failed: ${item.error}`);
  }
});

test("hand-check CLI prints 'Held 10 of 10. 0 failed.'", () => {
  const out = execFileSync(
    process.execPath,
    [resolve(templateDir, "scripts/hand-check.ts")],
    { encoding: "utf8" },
  );
  assert.match(out, /Held 10 of 10\. 0 failed\./);
});
