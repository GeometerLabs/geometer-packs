// Write the Razorpay limits spec for one Jobs shop (repair or alteration), from that shop's settings.
//
//   node templates/commerce/jobs/scripts/guard-spec.ts --settings templates/commerce/jobs/settings/coolcare-ac-repair.example.json --tenant coolcare-ac --reviewed-by builder-arjun > spec.json
//   geo-guard compile --spec spec.json --out bundle.json
//
// It only reads the settings file and prints JSON. `reviewed_by` is the builder's own declaration that a person read the numbers.
import { readFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { parseSettings } from "../src/settings.ts";
import { gatewayLimitsSpec } from "../src/guard-limits.ts";

const args = process.argv.slice(2);
const option = (name: string): string | undefined => {
  const i = args.indexOf(`--${name}`);
  return i === -1 ? undefined : args[i + 1];
};
const known = ["--settings", "--client", "--tenant", "--reviewed-by", "--version", "--approval-hours", "--help"];
if (args.includes("--help") || args.some((a) => a.startsWith("--") && !known.includes(a))) {
  console.log(
    "Usage: node templates/commerce/jobs/scripts/guard-spec.ts --settings <file>|--client <folder> --tenant <id> --reviewed-by <id> [--version 1] [--approval-hours 24]\n" +
      "Prints the payment limits spec for that shop; give it to `geo-guard compile --spec`.",
  );
  process.exit(args.includes("--help") ? 0 : 2);
}

const file = option("settings") ?? (option("client") ? join(resolve(option("client")!), "settings.json") : undefined);
const tenant = option("tenant");
const reviewedBy = option("reviewed-by");
if (!file || !tenant || !reviewedBy) {
  console.error("Give --settings (or --client), --tenant and --reviewed-by (see --help).");
  process.exit(2);
}

try {
  const settings = parseSettings(JSON.parse(readFileSync(file, "utf8")));
  const hours = option("approval-hours");
  const spec = gatewayLimitsSpec(
    settings,
    { tenant, reviewedBy, version: Number(option("version") ?? 1) },
    hours ? { approvalTtlSeconds: Math.round(Number(hours) * 3600) } : {},
  );
  console.log(JSON.stringify(spec, null, 2));
} catch (e) {
  console.error((e as Error).message);
  process.exit(1);
}
