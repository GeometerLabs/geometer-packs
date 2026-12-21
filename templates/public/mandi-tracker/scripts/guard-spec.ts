// Generates the Guard limits spec (schema 1) and production guard.toml for the
// Mandi net-price & season cost tracker (W3.6 / T22).
// Run: node agents/templates/public/mandi-tracker/scripts/guard-spec.ts [--out <dir>]
import { mkdirSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseArgs } from "node:util";
import { guardToml } from "../../../../companies/guard-config.ts";
import { compileSpec, findGuard, NO_GUARD_REASON, verifyBundle } from "../../../../companies/guard-binary.ts";

export function buildMandiTrackerGuardSpec(tenant = "indore-fpo-pilot") {
  return {
    schema: 1,
    name: "mandi-tracker-limits",
    version: 1,
    tenant,
    tool: "mandi-alerts",
    description:
      "Limits outside the AI for Mandi net-price & season cost tracker: read-only official rate fetches, capped daily farmer rate alerts, and explicit refusal of any trade/payout execution endpoint.",
    routes: [
      { operation: "fetch_official_rates", method: "GET", path: "/feeds/official-rates" },
      { operation: "send_daily_rate_alert", method: "POST", path: "/messages/daily-rate-alert" },
      { operation: "execute_mandi_trade", method: "POST", path: "/trades/execute" },
    ],
    rules: [
      {
        id: "forbid-trade-execution",
        kind: "forbidden_call",
        operation: "execute_mandi_trade",
        reason: "The mandi tracker compares dated official modal rates and private season costs only; it never places trades or moves money.",
      },
      {
        id: "daily-alert-at-most-once-per-day",
        kind: "at_most_once_effect",
        operation: "send_daily_rate_alert",
        key_fields: ["farmer_id", "quote_date", "crop"],
        reason: "At most one daily rate alert per farmer, crop, and quote date even across retries or restarts.",
      },
    ],
    limits: [
      {
        id: "daily-rate-alert-cap",
        kind: "count",
        operation: "send_daily_rate_alert",
        window: "day",
        cap: 500,
      },
      {
        id: "daily-feed-fetch-cap",
        kind: "count",
        operation: "fetch_official_rates",
        window: "day",
        cap: 48,
      },
    ],
  };
}

export function writeMandiTrackerGuardArtifacts(outDir: string, tenant = "indore-fpo-pilot") {
  mkdirSync(outDir, { recursive: true });
  const spec = buildMandiTrackerGuardSpec(tenant);
  const specFile = join(outDir, "spec.json");
  const tomlFile = join(outDir, "guard.toml");
  writeFileSync(specFile, `${JSON.stringify(spec, null, 2)}\n`, "utf8");
  const toml = guardToml({
    tenant,
    tool: spec.tool,
    deployment: "mandi-tracker-guard",
    upstream: "mandi-relay.local:443",
    tls: true,
    agents: [
      {
        id: "mandi-runtime",
        sha256: "0".repeat(64),
        operations: ["fetch_official_rates", "send_daily_rate_alert"],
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
      tenant: { type: "string", default: "indore-fpo-pilot" },
    },
  });
  const res = writeMandiTrackerGuardArtifacts(args.values.out, args.values.tenant);
  console.log(`Wrote Guard spec: ${res.specFile}`);
  console.log(`Wrote guard.toml: ${res.tomlFile}`);
  console.log(`Routes: ${res.spec.routes.length}, Rules: ${res.spec.rules.length}, Limits: ${res.spec.limits.length}`);
  console.log(`Guard binary check: ${res.note}`);
}
