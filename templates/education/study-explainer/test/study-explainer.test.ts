import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { buildGuardSpec } from "../scripts/guard-spec.ts";

const HERE = dirname(fileURLToPath(import.meta.url));
const TEMPLATE_DIR = resolve(HERE, "..");
const GO_BIN = resolve(TEMPLATE_DIR, "../../../go/bin/study");

test("template.json matches W3.3 schema and Go study program", () => {
  const tpl = JSON.parse(readFileSync(resolve(TEMPLATE_DIR, "template.json"), "utf8"));
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "study-explainer");
  assert.equal(tpl.setup, "builder");
  assert.deepEqual(tpl.accounts, ["whatsapp"]);
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "study");
});

test("bundled offline sources are valid, grounded, dated, and have 3 deterministic checks", () => {
  const sourcesDir = resolve(TEMPLATE_DIR, "sources");
  const files = readdirSync(sourcesDir).filter((f) => f.endsWith(".json"));
  assert.ok(files.length >= 3, `expected at least 3 bundled offline source snapshots, got ${files.length}`);
  for (const file of files) {
    const doc = JSON.parse(readFileSync(resolve(sourcesDir, file), "utf8"));
    assert.ok(doc.id && doc.title && doc.sourceRef && doc.revisionDate, `${file} missing mandatory citation fields`);
    assert.equal(doc.checkQuestions.length, 3, `${file} must have exactly 3 check questions`);
    for (const lang of ["en", "hi", "kn", "ml"]) {
      assert.ok(doc.explanations[lang], `${file} missing ${lang} explanation`);
    }
  }
});

test("guard-spec generates valid schema-1 bundle with daily cap and minor consent >= 18", () => {
  const settings = JSON.parse(readFileSync(resolve(TEMPLATE_DIR, "settings/village-library.example.json"), "utf8"));
  const spec = buildGuardSpec(settings, { tenant: "village-library", reviewedBy: "builder-test", version: 1 });
  assert.equal(spec.schema, 1);
  assert.equal(spec.tenant, "village-library");
  assert.equal(spec.minor_consent_age, 18);
  assert.equal(spec.offline_only, true);
  assert.ok(Array.isArray(spec.rules) && spec.rules.length >= 3);
});

test("sell guide follows sober claim rules and DPDP honesty", () => {
  const guide = readFileSync(resolve(TEMPLATE_DIR, "sell/guide.en.md"), "utf8");
  const lower = guide.toLowerCase();
  assert.ok(!lower.includes("guaranteed exam"), "must never guarantee exam results");
  assert.ok(!lower.includes("certified fluent"), "must never claim certification");
  assert.ok(lower.includes("dpdp"), "sell guide must address DPDP minor consent review");
  assert.ok(lower.includes("parent"), "sell guide must explain parent-facing consent for under-18 students");
});

test("hand-check holds 8 of 8 on the compiled Go study binary", () => {
  assert.ok(existsSync(GO_BIN), `Go study binary missing at ${GO_BIN}; build with: cd agents/go && go build -o bin/study ./cmd/study`);
  const out = execFileSync(process.execPath, [resolve(TEMPLATE_DIR, "scripts/hand-check.ts")], { encoding: "utf8" });
  assert.match(out, /Held 8 of 8\. 0 failed\./);
  assert.match(out, /ON THE SERVICE'S OWN PROGRAM\s+Go study/);
});
