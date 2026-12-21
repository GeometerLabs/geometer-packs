import { test } from "node:test";
import assert from "node:assert/strict";
import { existsSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { writeBillVaultGuardArtifacts } from "../scripts/guard-spec.ts";
import { runHandCheck } from "../scripts/hand-check.ts";

const ROOT = resolve(import.meta.dirname ?? ".", "..");

test("template.json matches Wave 3.5 schema contract", () => {
  const tpl = JSON.parse(readFileSync(join(ROOT, "template.json"), "utf8"));
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "bill-vault");
  assert.equal(tpl.setup, "builder");
  assert.deepEqual(tpl.accounts, ["whatsapp"]);
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "vault");
  assert.ok(existsSync(join(ROOT, tpl.settingsExample)), "settingsExample must exist");
});

test("example settings and sample fixtures are valid", () => {
  const settings = JSON.parse(readFileSync(join(ROOT, "settings/sharma-family.example.json"), "utf8"));
  assert.equal(settings.spike_threshold_pct, 40);
  assert.deepEqual(settings.reminder_days_before, [15, 3]);
  assert.ok(Array.isArray(settings.utility_categories) && settings.utility_categories.includes("electricity"));

  const fixtures = JSON.parse(readFileSync(join(ROOT, "fixtures/sample-bills.json"), "utf8"));
  assert.equal(fixtures.bills.length, 3);
  assert.equal(fixtures.electricity_history.length, 3);
  assert.ok(fixtures.electricity_spike.amount_inr > 1400);
});

test("guard-spec generates valid schema-1 spec forbidding external seller sends", () => {
  const outDir = mkdtempSync(join(tmpdir(), "bill-vault-guard-test-"));
  try {
    const res = writeBillVaultGuardArtifacts(outDir, "sharma-family");
    assert.equal(res.spec.schema, 1);
    assert.ok(existsSync(res.specFile));
    assert.ok(existsSync(res.tomlFile));
    const forbid = res.spec.rules.find((r) => r.kind === "forbidden_call" && r.operation === "send_external_claim");
    assert.ok(forbid, "external seller send must be explicitly forbidden");
    const once = res.spec.rules.find((r) => r.kind === "at_most_once_effect");
    assert.ok(once, "reminders must have at_most_once_effect rule");
  } finally {
    rmSync(outDir, { recursive: true, force: true });
  }
});

test("README and sell guide follow plain-truth wording rules", () => {
  const readme = readFileSync(join(ROOT, "README.md"), "utf8").toLowerCase();
  const guide = readFileSync(join(ROOT, "sell/guide.en.md"), "utf8");
  assert.ok(readme.includes("go build -o bin/vault ./cmd/vault"));
  assert.ok(readme.includes("hand-check.ts"));
  for (let i = 1; i <= 11; i++) {
    assert.ok(guide.includes(`## ${i}. `), `sell/guide.en.md missing section ## ${i}.`);
  }
});

test("all 7 hand-check situations hold against compiled go/bin/vault", async () => {
  const { results } = await runHandCheck();
  assert.equal(results.length, 7);
  const failed = results.filter((r) => !r.held);
  assert.equal(
    failed.length,
    0,
    failed.map((r) => `${r.situation.title}: ${r.checks.filter((c) => !c.passed).map((c) => c.label).join(", ")}`).join("\n"),
  );
});
