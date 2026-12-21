// Emit a valid Guard limits spec (schema 1) from an invoices settings file.
//
//   node templates/commerce/invoices/scripts/guard-spec.ts \
//     --settings templates/commerce/invoices/settings/sharma-electricals-b2b.example.json \
//     --tenant sharma-electricals --reviewed-by builder-arjun
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { approvalTtlFrom, capsFrom, paymentLimitsSpecFrom, rupeesToPaise } from "../../../../modules/payments/guard-limits.ts";
import type { LimitsSpec } from "../../../../modules/payments/guard-limits.ts";
import { gatewayGuardOf } from "../../../../modules/payments/providers/index.ts";

export interface InvoicesSettingsFile {
  name: string;
  timezone: string;
  languages: string[];
  invoices: {
    companyName?: string;
    maxInvoiceInr?: number;
    [k: string]: unknown;
  };
  refund: { limitInr: number };
  payment: { module: string; [k: string]: unknown };
  owner: { whatsapp: string; language?: string };
  [k: string]: unknown;
}

export function buildInvoicesGuardSpec(
  settings: InvoicesSettingsFile,
  identity: { tenant: string; reviewedBy: string; version?: number },
  options: { approvalTtlSeconds?: number } = {},
): LimitsSpec {
  const version = identity.version ?? 1;
  if (!Number.isInteger(version) || version < 1) throw new Error("version must be an integer >= 1");
  const maxInr = settings.invoices?.maxInvoiceInr ?? 500_000;
  const maxPaise = rupeesToPaise(maxInr);
  const refundThresholdPaise = rupeesToPaise(settings.refund?.limitInr ?? 0);
  const caps = capsFrom({ refundPaisePerDay: Math.max(500_000, maxPaise) });
  const approvalTtlSeconds = approvalTtlFrom(options.approvalTtlSeconds);
  const gateway = gatewayGuardOf(settings.payment.module === "razorpay" ? settings.payment as never : { module: "razorpay" } as never);
  return paymentLimitsSpecFrom(
    {
      identity: { tenant: identity.tenant, reviewedBy: identity.reviewedBy, version },
      approvalTtlSeconds,
      caps,
      link: { ruleId: "invoice-amount-bound", minPaise: 100, maxPaise },
      refundBound: { ruleId: "invoice-refund-at-most-max", maxPaise },
      refundThresholdPaise,
    },
    gateway,
  );
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  const args = process.argv.slice(2);
  const opt = (name: string): string | undefined => {
    const i = args.indexOf(`--${name}`);
    return i === -1 ? undefined : args[i + 1];
  };
  if (args.includes("--help")) {
    console.log("Usage: node scripts/guard-spec.ts --settings <file> --tenant <id> --reviewed-by <id> [--version 1] [--approval-hours 24]");
    process.exit(0);
  }
  const file = opt("settings");
  const tenant = opt("tenant");
  const reviewedBy = opt("reviewed-by");
  if (!file || !tenant || !reviewedBy) {
    console.error("Give --settings, --tenant, and --reviewed-by (see --help).");
    process.exit(2);
  }
  const settings = JSON.parse(readFileSync(file, "utf8")) as InvoicesSettingsFile;
  const hours = opt("approval-hours");
  const spec = buildInvoicesGuardSpec(
    settings,
    { tenant, reviewedBy, version: Number(opt("version") ?? 1) },
    hours ? { approvalTtlSeconds: Math.round(Number(hours) * 3600) } : {},
  );
  console.log(JSON.stringify(spec, null, 2));
}
