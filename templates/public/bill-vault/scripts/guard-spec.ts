// Generates the Guard limits spec (schema 1) and production guard.toml for the
// Bill, warranty & renewal vault (W3.5 / T32).
// Run: node agents/templates/public/bill-vault/scripts/guard-spec.ts [--out <dir>]
import { mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";
import { guardToml } from "../../../../companies/guard-config.ts";
import { compileSpec, findGuard, NO_GUARD_REASON, verifyBundle } from "../../../../companies/guard-binary.ts";

export function buildBillVaultGuardSpec(tenant = "bill-vault-pilot") {
  return {
    schema: 1,
    name: "bill-vault-whatsapp-limits",
    version: 1,
    tenant,
    tool: "whatsapp-vault",
    description:
      "Limits outside the AI for Bill, warranty & renewal vault: user-only reminders and drafts, hard cap on daily messages, and explicit refusal of any external seller/service-centre send route.",
    routes: [
      { operation: "send_user_reminder", method: "POST", path: "/messages/user-reminder" },
      { operation: "send_user_draft", method: "POST", path: "/messages/user-draft" },
      { operation: "send_external_claim", method: "POST", path: "/messages/external-seller" },
    ],
    rules: [
      {
        id: "forbid-external-seller-send",
        kind: "forbidden_call",
        operation: "send_external_claim",
        reason: "Warranty claim drafts are for the user to review and copy; the agent may never message a seller or service centre.",
      },
      {
        id: "reminder-at-most-once-per-milestone",
        kind: "at_most_once_effect",
        operation: "send_user_reminder",
        key_fields: ["bill_id", "milestone_days"],
        reason: "Each pre-expiry milestone (15d, 3d) fires at most once per bill even across retries or restarts.",
      },
    ],
    limits: [
      {
        id: "daily-user-reminder-cap",
        kind: "count",
        operation: "send_user_reminder",
        window: "day",
        cap: 20,
      },
      {
        id: "daily-user-draft-cap",
        kind: "count",
        operation: "send_user_draft",
        window: "day",
        cap: 25,
      },
    ],
  };
}

export function writeBillVaultGuardArtifacts(outDir: string, tenant = "bill-vault-pilot") {
  mkdirSync(outDir, { recursive: true });
  const spec = buildBillVaultGuardSpec(tenant);
  const specFile = join(outDir, "spec.json");
  const tomlFile = join(outDir, "guard.toml");
  writeFileSync(specFile, `${JSON.stringify(spec, null, 2)}\n`, "utf8");
  const toml = guardToml({
    tenant,
    tool: spec.tool,
    deployment: "bill-vault-guard",
    upstream: "whatsapp-relay.local:443",
    tls: true,
    agents: [
      {
        id: "vault-runtime",
        sha256: "0".repeat(64),
        operations: ["send_user_reminder", "send_user_draft"],
      },
    ],
  });
  writeFileSync(tomlFile, toml, "utf8");

  const guardBin = findGuard();
  let compiled = false;
  let note = NO_GUARD_REASON;
  if (guardBin) {
    const bundleFile = join(outDir, "bundle.json");
    const res = compileSpec(guardBin, specFile, bundleFile);
    if (res.ok) {
      const v = verifyBundle(guardBin, bundleFile);
      compiled = v.ok;
      note = v.ok
        ? `Compiled and verified with geo-guard (${res.summary.digest})`
        : `Compiled but verify-bundle reported: ${v.problems.join("; ")}`;
    } else {
      note = `geo-guard compile refused: ${res.problems.join("; ")}`;
    }
  }
  return { spec, specFile, tomlFile, compiled, note };
}

if (import.meta.url === `file://${process.argv[1]}`) {
  const args = parseArgs({
    args: process.argv.slice(2),
    options: {
      out: { type: "string", default: resolve(import.meta.dirname ?? ".", "../.guard-work") },
      tenant: { type: "string", default: "bill-vault-pilot" },
    },
  });
  const res = writeBillVaultGuardArtifacts(args.values.out, args.values.tenant);
  console.log(`Wrote Guard spec: ${res.specFile}`);
  console.log(`Wrote guard.toml: ${res.tomlFile}`);
  console.log(`Routes: ${res.spec.routes.length}, Rules: ${res.spec.rules.length}, Limits: ${res.spec.limits.length}`);
  console.log(`Guard binary check: ${res.note}`);
}
