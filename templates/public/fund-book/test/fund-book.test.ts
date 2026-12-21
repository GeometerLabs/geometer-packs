import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { buildFundGuardSpec } from "../scripts/guard-spec.ts";
import type { FundSettingsFile } from "../scripts/guard-spec.ts";

const tpl = JSON.parse(readFileSync(new URL("../template.json", import.meta.url), "utf8"));
const example = JSON.parse(readFileSync(new URL("../settings/gram-utsav-committee.example.json", import.meta.url), "utf8")) as FundSettingsFile;

test("template.json points to Go fees program and uses whatsapp only", () => {
  assert.equal(tpl.schema, 1);
  assert.equal(tpl.id, "fund-book");
  assert.equal(tpl.runtime, "go");
  assert.equal(tpl.program, "fees");
  assert.deepEqual(tpl.accounts, ["whatsapp"]);
  assert.equal(tpl.settingsExample, "settings/gram-utsav-committee.example.json");
});

test("example settings list distinct committee approvers and non-custodial disclaimer", () => {
  assert.ok(example.fund.approvers.length >= 2);
  const phones = new Set(example.fund.approvers.map((a) => a.phone));
  assert.equal(phones.size, example.fund.approvers.length);
  assert.ok(example.fund.legalDisclaimer?.includes("never holds, pools, lends, or moves money"));
});

test("guard-spec explicitly denies all money movement", () => {
  const spec = buildFundGuardSpec(example, { tenant: "gram-utsav", reviewedBy: "builder-test", version: 1 });
  assert.equal(spec.schema, 1);
  assert.equal(spec.policy_summary.non_custodial, true);
  assert.equal(spec.rules[0].effect, "deny");
  assert.ok(spec.rules[0].operations.includes("create_payout"));
  assert.ok(spec.rules[0].operations.includes("create_refund"));
});
