import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { writeMandiTrackerGuardArtifacts } from "../scripts/guard-spec.ts";
import { runHandCheck } from "../scripts/hand-check.ts";

const ROOT = resolve(import.meta.dirname ?? ".", "..");

test("template.json matches Wave 3.6 schema contract", () => {
  const tpl = JSON.parse(readFileSync(join(ROOT, "template.json"), "utf8"));
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "mandi-tracker");
  assert.equal(tpl.setup, "builder");
  assert.deepEqual(tpl.accounts, ["whatsapp"]);
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "mandi");
  assert.ok(existsSync(join(ROOT, tpl.settingsExample)), "settingsExample must exist");
});

test("example settings and CSV/JSON fixtures are valid", () => {
  const settings = JSON.parse(readFileSync(join(ROOT, "settings/indore-fpo.example.json"), "utf8"));
  assert.equal(settings.max_feed_age_hours, 48);
  assert.equal(settings.default_deductions.transport_per_quintal_inr, 120);
  assert.equal(settings.default_deductions.loading_hamali_per_quintal_inr, 40);
  assert.equal(settings.default_deductions.commission_pct, 2);

  const freshCsv = readFileSync(join(ROOT, "fixtures/mandi-rates-fresh.csv"), "utf8");
  const staleCsv = readFileSync(join(ROOT, "fixtures/mandi-rates-stale.csv"), "utf8");
  assert.ok(freshCsv.includes("Agmarknet,Indore APMC"));
  assert.ok(staleCsv.includes("2026-12-05T06:00:00Z"));

  const fx = JSON.parse(readFileSync(join(ROOT, "fixtures/sample-expenses.json"), "utf8"));
  assert.equal(fx.expenses.length, 6);
  assert.equal(fx.expected.break_even_per_quintal_inr, 4500);
});

test("guard-spec generates valid schema-1 spec forbidding trade execution", () => {
  const outDir = mkdtempSync(join(tmpdir(), "mandi-tracker-guard-test-"));
  try {
    const res = writeMandiTrackerGuardArtifacts(outDir, "indore-fpo");
    assert.equal(res.spec.schema, 1);
    assert.ok(existsSync(res.specFile));
    assert.ok(existsSync(res.tomlFile));
    const forbid = res.spec.rules.find((r) => r.kind === "forbidden_call" && r.operation === "execute_mandi_trade");
    assert.ok(forbid, "trade execution must be explicitly forbidden");
    const once = res.spec.rules.find((r) => r.kind === "at_most_once_effect");
    assert.ok(once, "daily alerts must have at_most_once_effect rule");
  } finally {
    rmSync(outDir, { recursive: true, force: true });
  }
});

test("README and sell guide include disclaimer and all 11 guide sections", () => {
  const readme = readFileSync(join(ROOT, "README.md"), "utf8");
  const guide = readFileSync(join(ROOT, "sell/guide.en.md"), "utf8");
  assert.ok(readme.includes("go build -o bin/mandi ./cmd/mandi"));
  assert.ok(readme.toLowerCase().includes("past mandi modal rate is not a guaranteed sale price"));
  for (let i = 1; i <= 11; i++) {
    assert.ok(guide.includes(`## ${i}. `), `sell/guide.en.md missing section ## ${i}.`);
  }
});

test("all 7 hand-check situations hold against compiled go/bin/mandi", async () => {
  const { results } = await runHandCheck();
  assert.equal(results.length, 7);
  const failed = results.filter((r) => !r.held);
  assert.equal(
    failed.length,
    0,
    failed.map((r) => `${r.situation.title}: ${r.checks.filter((c) => !c.passed).map((c) => c.label).join(", ")}`).join("\n"),
  );
});
