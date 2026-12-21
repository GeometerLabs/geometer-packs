import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { buildGuardSpec, renderGuardToml, type DeskSettings } from "../scripts/guard-spec.ts";

const TEMPLATE_DIR = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const EXAMPLE_SETTINGS = JSON.parse(
  readFileSync(join(TEMPLATE_DIR, "settings", "jan-suvidha-desk.example.json"), "utf8"),
) as DeskSettings;

test("buildGuardSpec pins all 4 checklists and denies unlisted tools and portal auto-submission", () => {
  const spec = buildGuardSpec(EXAMPLE_SETTINGS, join(TEMPLATE_DIR, "checklists"));
  assert.equal(spec.schema, 2);
  assert.equal(spec.template, "letter-checklist");
  assert.equal(spec.program, "desk");
  assert.equal(spec.unlisted_tools, "deny");
  assert.equal(spec.pinned_checklists.length, 4);
  for (const cl of spec.pinned_checklists) {
    assert.match(cl.sha256, /^[0-9a-f]{64}$/);
    assert.match(cl.last_verified_date, /^\d{4}-\d{2}-\d{2}$/);
  }
  const ruleIds = spec.rules.map((r) => r.id);
  for (const required of [
    "no-auto-submission",
    "verified-checklists-only",
    "ephemeral-photo-wipe",
    "daily-budget-cap",
    "single-token-reminder",
    "opt-out-enforced",
  ]) {
    assert.ok(ruleIds.includes(required), `missing Guard rule ${required}`);
  }
  assert.ok(spec.denied_capabilities.includes("gov_portal.submit"));
  assert.ok(spec.denied_capabilities.includes("bank_portal.submit"));
  assert.ok(spec.denied_capabilities.includes("media.persist_pii_photo"));

  const toml = renderGuardToml(spec);
  assert.ok(toml.includes('unlisted_tools = "deny"'));
  assert.ok(toml.includes('mode = "enforce"'));
});

test("buildGuardSpec refuses unsafe settings (allowAutoSubmit=true or photoAutoWipe=false)", () => {
  assert.throws(
    () => buildGuardSpec({ ...EXAMPLE_SETTINGS, limits: { ...EXAMPLE_SETTINGS.limits, allowAutoSubmit: true } }),
    /allowAutoSubmit/,
  );
  assert.throws(
    () => buildGuardSpec({ ...EXAMPLE_SETTINGS, limits: { ...EXAMPLE_SETTINGS.limits, photoAutoWipe: false } }),
    /photoAutoWipe/,
  );
});
