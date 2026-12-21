import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { activePolicyOf, buildGuardSpec } from "../scripts/guard-spec.ts";
import type { DeskSettings } from "../scripts/guard-spec.ts";

const here = dirname(fileURLToPath(import.meta.url));
const templateDir = resolve(here, "..");
const agentsDir = resolve(templateDir, "../../..");
const settingsPath = resolve(templateDir, "settings/acme-saas.example.json");
const openApiPath = resolve(templateDir, "openapi/refunds-desk.openapi.json");

const sampleSettings = JSON.parse(readFileSync(settingsPath, "utf8")) as DeskSettings;

test("guard-spec: pilot mode (liveMoneyMovement=false) forbids refund, credit, and transfer calls", () => {
  const spec = buildGuardSpec(sampleSettings, {
    tenant: "acme-saas",
    reviewedBy: "priya.nair",
  });
  assert.equal(spec.schema, 1);
  assert.equal(spec.tenant, "acme-saas");
  assert.equal(spec.reviewed_by, "priya.nair");

  const forbiddenOps = spec.rules
    .filter((r) => r.kind === "forbidden_call")
    .map((r) => r.operation)
    .sort();
  assert.deepEqual(forbiddenOps, ["create_credit", "create_refund", "create_transfer"]);
  assert.equal(spec.limits.length, 0);
  assert.equal(spec.intents.length, 0);
});

test("guard-spec: live mode pins call_bound_approval threshold to active policy auto_cap_minor", () => {
  const active = activePolicyOf(sampleSettings);
  assert.equal(active.version, "v2-2026-11");
  assert.equal(active.auto_cap_minor, 150000);

  const spec = buildGuardSpec(sampleSettings, {
    tenant: "acme-saas",
    reviewedBy: "priya.nair",
    liveOverride: true,
    version: 2,
  });
  assert.equal(spec.version, 2);

  const refundApproval = spec.rules.find(
    (r) => r.kind === "call_bound_approval" && r.operation === "create_refund",
  );
  assert.ok(refundApproval, "expected call_bound_approval rule for create_refund");
  assert.equal(refundApproval.threshold, String(active.auto_cap_minor));

  const refundBound = spec.rules.find(
    (r) => r.kind === "argument_bound" && r.operation === "create_refund",
  );
  assert.ok(refundBound, "expected argument_bound rule for create_refund");
  assert.equal(refundBound.min, "1");
  assert.ok(Number(refundBound.max) > active.auto_cap_minor);

  const transferForbidden = spec.rules.find(
    (r) => r.kind === "forbidden_call" && r.operation === "create_transfer",
  );
  assert.ok(transferForbidden, "expected create_transfer to stay forbidden in live mode");

  const refundIntent = spec.intents.find((i) => i.operation === "create_refund");
  assert.ok(refundIntent, "expected idempotency intent for create_refund");
  assert.deepEqual(refundIntent.key_fields, ["order_id", "ticket_id"]);
  assert.equal(refundIntent.idempotency_header, "Idempotency-Key");
});

test("guard-spec CLI outputs valid JSON for example settings", () => {
  const out = execFileSync(
    process.execPath,
    [
      resolve(templateDir, "scripts/guard-spec.ts"),
      "--settings",
      settingsPath,
      "--tenant",
      "acme-saas",
      "--reviewed-by",
      "priya.nair",
      "--live",
    ],
    { encoding: "utf8" },
  );
  const parsed = JSON.parse(out);
  assert.equal(parsed.schema, 1);
  assert.equal(parsed.name, "acme-saas-refund-desk");
  assert.ok(Array.isArray(parsed.rules) && parsed.rules.length >= 7);
});

test("openapi/refunds-desk.openapi.json drafts cleanly through agents/companies/openapi-to-spec.ts", () => {
  const companiesCli = resolve(agentsDir, "companies/openapi-to-spec.ts");
  const workDir = mkdtempSync(join(tmpdir(), "refund-desk-openapi-"));
  try {
    const draftPath = join(workDir, "draft.json");
    execFileSync(
      process.execPath,
      [companiesCli, "draft", openApiPath, "--out", draftPath, "--tool", "refund-desk"],
      { encoding: "utf8" },
    );
    const draft = JSON.parse(readFileSync(draftPath, "utf8"));
    assert.equal(draft.skipped.length, 0);
    const ops = draft.routes.map((r: { operation: string }) => r.operation);
    assert.ok(ops.includes("create_refund"));
    assert.ok(ops.includes("create_credit"));
    assert.ok(ops.includes("create_transfer"));
  } finally {
    rmSync(workDir, { recursive: true, force: true });
  }
});
