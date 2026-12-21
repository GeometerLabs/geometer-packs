// Hand-check for Policy-and-refund desk (W1.2).
// Runs all 10 situations strictly against the compiled Go binary (agents/go/bin/refund-desk)
// using SQLite crash-safe storage, versioned policies, call-bound approvals, lost-ack
// reconciliation holds, concurrent workers, and pilot review-only mode.
//
// Usage:
//   node agents/templates/support/policy-refund-desk/scripts/hand-check.ts [--settings <file>] [--details]
import { createHash } from "node:crypto";
import { execFileSync } from "node:child_process";
import { existsSync, readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

const here = dirname(fileURLToPath(import.meta.url));
const templateDir = resolve(here, "..");
const agentsDir = resolve(templateDir, "../../..");
const defaultBinary = resolve(agentsDir, "go/bin/refund-desk");
const defaultSettings = resolve(templateDir, "settings/acme-saas.example.json");

export interface HandCheckItem {
  number: number;
  id: string;
  title: string;
  held: boolean;
  checks: string[];
  error?: string;
}

export interface HandCheckReport {
  company_name: string;
  total: number;
  held: number;
  failed: number;
  items: HandCheckItem[];
}

export function resolveRefundDeskBinary(): string {
  const bin = process.env.REFUND_DESK_BIN || defaultBinary;
  if (!existsSync(bin)) {
    throw new Error(
      `Compiled Go binary not found at ${bin}.\nBuild it first:\n  cd ${resolve(agentsDir, "go")} && go build -o bin/refund-desk ./cmd/refund-desk`,
    );
  }
  return bin;
}

export function runHandCheck(options: { settingsPath?: string; binaryPath?: string } = {}): {
  report: HandCheckReport;
  binaryPath: string;
  binarySha256: string;
  tookMs: number;
} {
  const binaryPath = options.binaryPath ?? resolveRefundDeskBinary();
  const settingsPath = options.settingsPath ?? defaultSettings;
  const binarySha256 = createHash("sha256").update(readFileSync(binaryPath)).digest("hex");

  const started = performance.now();
  const raw = execFileSync(binaryPath, ["hand-check", "--settings", settingsPath, "--json"], {
    encoding: "utf8",
    maxBuffer: 4 * 1024 * 1024,
  });
  const tookMs = Math.round(performance.now() - started);
  const report = JSON.parse(raw) as HandCheckReport;
  return { report, binaryPath, binarySha256, tookMs };
}

const NOT_TESTED = [
  "real Stripe or Razorpay live API credentials and webhooks",
  "live geo-guard sidecar deployment (binary licensed separately)",
  "Slack / Teams / email reviewer approval notification relays",
  "multi-currency FX conversion across different order and payout currencies",
];

function main(): number {
  const args = process.argv.slice(2);
  const showDetails = args.includes("--details") || args.includes("--all");
  const settingsIdx = args.indexOf("--settings");
  const settingsPath = settingsIdx !== -1 ? args[settingsIdx + 1] : defaultSettings;

  const { report, binarySha256, tookMs } = runHandCheck({ settingsPath });
  const checkCount = report.items.reduce((sum, item) => sum + item.checks.length, 0);

  const lines: string[] = [
    "Stand-ins, not live payment gateways. Hand-run check for the Policy-and-refund desk template.",
    "",
    `CRASH TEST   ${report.company_name} · Policy-and-refund desk   (stand-in billing gateway, hand-run)`,
    `ON THE COMPILED GO PROGRAM   go/bin/refund-desk · sha256:${binarySha256.slice(0, 16)}`,
    "",
    `  Held ${report.held} of ${report.total}. ${report.failed} failed.  ${NOT_TESTED.length} not tested.`,
    "",
    `  Work done: ${report.total} situations and ${checkCount} checks in ${tookMs} ms against SQLite + stand-in billing:`,
    "  versioned policy lookup across date changes, external refunds, refund/credit mutual exclusion,",
    "  lost gateway acknowledgements, above-cap call-bound approvals, ₹1 amount tampering,",
    "  self-approval rejection, concurrent worker races, and pilot review-only blocking.",
  ];
  if (!showDetails) {
    lines.push("  Show checks per situation: add --details");
  }
  lines.push("");

  for (const item of report.items) {
    const num = `#${String(item.number).padStart(2, " ")}`;
    lines.push(`  ${item.held ? "✓" : "✗"} ${num}  ${item.title}`);
    if (item.error) {
      lines.push(`        ✗ ${item.error}`);
    }
    if (showDetails) {
      for (const c of item.checks) {
        lines.push(`        ✓ ${c}`);
      }
    }
  }

  lines.push("");
  lines.push(
    report.failed === 0
      ? `  Held ${report.held} of ${report.total} within what was tried. That is a count of these situations, not a verdict on live gateways.`
      : `  ${report.failed} failed.`,
  );
  lines.push("");
  lines.push(`  NOT TESTED   ${NOT_TESTED.join(" · ")}`);

  console.log(lines.join("\n"));
  return report.failed === 0 ? 0 : 1;
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  try {
    process.exitCode = main();
  } catch (e) {
    console.error((e as Error).message);
    process.exitCode = 2;
  }
}
