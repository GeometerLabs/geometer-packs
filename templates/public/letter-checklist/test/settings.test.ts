import assert from "node:assert/strict";
import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";

const TEMPLATE_DIR = resolve(dirname(fileURLToPath(import.meta.url)), "..");

test("template.json matches Geometer Go builder template schema", () => {
  const manifest = JSON.parse(readFileSync(join(TEMPLATE_DIR, "template.json"), "utf8"));
  assert.equal(manifest.schema, 1);
  assert.equal(manifest.id, "letter-checklist");
  assert.equal(manifest.setup, "builder");
  assert.deepEqual(manifest.accounts, ["whatsapp"]);
  assert.equal(manifest.runtime, "go");
  assert.equal(manifest.program, "desk");
  assert.ok(existsSync(join(TEMPLATE_DIR, manifest.settingsExample)), "settingsExample file must exist");
});

test("jan-suvidha-desk.example.json enforces privacy and non-submission invariants", () => {
  const settings = JSON.parse(readFileSync(join(TEMPLATE_DIR, "settings", "jan-suvidha-desk.example.json"), "utf8"));
  assert.ok(typeof settings.name === "string" && settings.name.length > 0);
  assert.deepEqual(settings.languages, ["en", "hi", "kn", "ml"]);
  assert.equal(settings.limits.photoAutoWipe, true, "photoAutoWipe must be enabled");
  assert.equal(settings.limits.allowAutoSubmit, false, "allowAutoSubmit must be false");
  assert.ok(Number.isInteger(settings.limits.dailyModelCapPerUser) && settings.limits.dailyModelCapPerUser >= 1);
  assert.equal(settings.limits.maxRemindersPerToken, 1);
  assert.equal(settings.disclaimer, "Checklist and draft only — the issuing office decides eligibility.");
});
