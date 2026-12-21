import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildEnrolmentsGuardSpec } from "../scripts/guard-spec.ts";
import type { EnrolmentsSettingsFile } from "../scripts/guard-spec.ts";

const tpl = JSON.parse(readFileSync(new URL("../template.json", import.meta.url), "utf8"));
const example = JSON.parse(readFileSync(new URL("../settings/design-cohort.example.json", import.meta.url), "utf8")) as EnrolmentsSettingsFile;

test("template.json points to Go fees program", () => {
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "enrolment-desk");
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "fees");
  assert.equal(tpl.settingsExample, "settings/design-cohort.example.json");
});

test("example settings require coordinator approval and block partial access by default", () => {
  assert.ok(example.enrolments.cohorts.length >= 1);
  const c = example.enrolments.cohorts[0];
  assert.equal(c.allowPartialAccess, false);
  assert.equal(c.requireCoordinatorApproval, true);
  assert.ok(c.accessLink.startsWith("https://"));
});

test("guard-spec generates a valid schema-1 limits spec bound to cohort pricing", () => {
  const spec = buildEnrolmentsGuardSpec(example, { tenant: "design-cohort", reviewedBy: "builder-test", version: 1 });
  assert.equal(spec.schema, 1);
  assert.equal(spec.tenant, "design-cohort");
  assert.ok(Array.isArray(spec.rules) && spec.rules.length > 0);
});
