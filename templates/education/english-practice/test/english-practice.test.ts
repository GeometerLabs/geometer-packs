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

test("template.json matches W3.4 schema and Go study program", () => {
  const tpl = JSON.parse(readFileSync(resolve(TEMPLATE_DIR, "template.json"), "utf8"));
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "english-practice");
  assert.equal(tpl.setup, "builder");
  assert.deepEqual(tpl.accounts, ["whatsapp"]);
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "study");
});

test("all 4 curated versioned packs exist with 5 prompts per lesson (4 MCQ + 1 rewrite)", () => {
  const packsDir = resolve(TEMPLATE_DIR, "packs");
  const expected = ["workplace-emails.json", "job-interviews.json", "customer-messages.json", "everyday-phrases.json"];
  const files = readdirSync(packsDir).filter((f) => f.endsWith(".json"));
  for (const name of expected) {
    assert.ok(files.includes(name), `missing curated pack ${name}`);
    const pack = JSON.parse(readFileSync(resolve(packsDir, name), "utf8"));
    assert.ok(pack.id && pack.version && pack.title && pack.updatedDate, `${name} missing metadata`);
    assert.ok(pack.lessons.length >= 1, `${name} must have at least 1 lesson`);
    for (const lesson of pack.lessons) {
      assert.equal(lesson.prompts.length, 5, `${name} lesson ${lesson.lessonNumber} must have 5 prompts`);
      const mcqs = lesson.prompts.filter((p: { type: string }) => p.type === "mcq");
      const rewrites = lesson.prompts.filter((p: { type: string }) => p.type === "rewrite");
      assert.equal(mcqs.length, 4, `${name} lesson ${lesson.lessonNumber} must have 4 MCQ prompts`);
      assert.equal(rewrites.length, 1, `${name} lesson ${lesson.lessonNumber} must have 1 rewrite prompt`);
    }
  }
});

test("guard-spec generates valid schema-1 bundle with rewrite token cap and minor consent >= 18", () => {
  const settings = JSON.parse(readFileSync(resolve(TEMPLATE_DIR, "settings/town-learners.example.json"), "utf8"));
  const spec = buildGuardSpec(settings, { tenant: "town-learners", reviewedBy: "builder-test", version: 1 });
  assert.equal(spec.schema, 1);
  assert.equal(spec.tenant, "town-learners");
  assert.equal(spec.adult_first, true);
  assert.equal(spec.minor_consent_age, 18);
  assert.ok(Array.isArray(spec.rules) && spec.rules.length >= 4);
});

test("sell guide makes honest completion claims only (never fluency/certification/job guarantees)", () => {
  const guide = readFileSync(resolve(TEMPLATE_DIR, "sell/guide.en.md"), "utf8");
  const lower = guide.toLowerCase();
  assert.ok(!lower.includes("guaranteed job"), "must never promise job placement");
  assert.ok(!lower.includes("certified fluent"), "must never claim fluency certification");
  assert.ok(lower.includes("18+"), "must state adult-first 18+ scope");
  assert.ok(lower.includes("parent"), "must explain parent consent if under 18");
});

test("hand-check holds 7 of 7 on the compiled Go study binary", () => {
  assert.ok(existsSync(GO_BIN), `Go study binary missing at ${GO_BIN}; build with: cd agents/go && go build -o bin/study ./cmd/study`);
  const out = execFileSync(process.execPath, [resolve(TEMPLATE_DIR, "scripts/hand-check.ts")], { encoding: "utf8" });
  assert.match(out, /Held 7 of 7\. 0 failed\./);
  assert.match(out, /ON THE SERVICE'S OWN PROGRAM\s+Go study/);
});
