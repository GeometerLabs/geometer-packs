import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildInvoicesGuardSpec } from "../scripts/guard-spec.ts";
import type { InvoicesSettingsFile } from "../scripts/guard-spec.ts";

const tpl = JSON.parse(readFileSync(new URL("../template.json", import.meta.url), "utf8"));
const example = JSON.parse(readFileSync(new URL("../settings/sharma-electricals-b2b.example.json", import.meta.url), "utf8")) as InvoicesSettingsFile;

test("template.json points to Go fees program", () => {
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "invoices");
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "fees");
  assert.equal(tpl.settingsExample, "settings/sharma-electricals-b2b.example.json");
});

test("example settings enforce batch approval and valid seed invoices", () => {
  assert.equal(example.invoices.requireBatchApproval, true);
  assert.ok(Array.isArray(example.invoices.seed) && (example.invoices.seed as unknown[]).length >= 2);
  assert.equal(example.refund.limitInr, 1000);
});

test("guard-spec generates a valid schema-1 limits spec bound to settings", () => {
  const spec = buildInvoicesGuardSpec(example, { tenant: "sharma-electricals", reviewedBy: "builder-test", version: 1 });
  assert.equal(spec.schema, 1);
  assert.equal(spec.tenant, "sharma-electricals");
  assert.equal(spec.reviewed_by, "builder-test");
  assert.ok(Array.isArray(spec.rules) && spec.rules.length > 0);
});
