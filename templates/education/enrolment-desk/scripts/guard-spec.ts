// Emit a valid Guard limits spec (schema 1) from an enrolment-desk settings file.
//
//   node templates/education/enrolment-desk/scripts/guard-spec.ts \
//     --settings templates/education/enrolment-desk/settings/design-cohort.example.json \
//     --tenant design-cohort --reviewed-by builder-arjun
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { approvalTtlFrom, capsFrom, paymentLimitsSpecFrom, rupeesToPaise } from "../../../../modules/payments/guard-limits.ts";
import type { LimitsSpec } from "../../../../modules/payments/guard-limits.ts";
import { gatewayGuardOf } from "../../../../modules/payments/providers/index.ts";

export interface EnrolmentsSettingsFile {
  name: string;
  timezone: string;
  languages: string[];
  enrolments: {
    cohorts: {
      cohortId: string;
      name: string;
      startDate: string;
      priceInr: number;
      accessLink: string;
      welcomeTemplate?: string;
      allowPartialAccess?: boolean;
      requireCoordinatorApproval?: boolean;
    }[];
  };
  refund: { limitInr: number };
  payment: { module: string; [k: string]: unknown };
  owner: { whatsapp: string; language?: string };
  [k: string]: unknown;
}

export function buildEnrolmentsGuardSpec(
  settings: EnrolmentsSettingsFile,
  identity: { tenant: string; reviewedBy: string; version?: number },
  options: { approvalTtlSeconds?: number } = {},
): LimitsSpec {
  const version = identity.version ?? 1;
  if (!Number.isInteger(version) || version < 1) throw new Error("version must be an integer >= 1");
  const maxCohortPrice = Math.max(...settings.enrolments.cohorts.map((c) => c.priceInr));
  const maxPaise = rupeesToPaise(maxCohortPrice);
  const refundThresholdPaise = rupeesToPaise(settings.refund?.limitInr ?? 0);
  const caps = capsFrom({ refundPaisePerDay: Math.max(500_000, maxPaise) });
  const approvalTtlSeconds = approvalTtlFrom(options.approvalTtlSeconds);
  const gateway = gatewayGuardOf(settings.payment.module === "razorpay" ? settings.payment as never : { module: "razorpay" } as never);
  return paymentLimitsSpecFrom(
    {
      identity: { tenant: identity.tenant, reviewedBy: identity.reviewedBy, version },
      approvalTtlSeconds,
      caps,
      link: { ruleId: "cohort-price-bound", minPaise: 100, maxPaise },
      refundBound: { ruleId: "cohort-refund-at-most-price", maxPaise },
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
  const settings = JSON.parse(readFileSync(file, "utf8")) as EnrolmentsSettingsFile;
  const hours = opt("approval-hours");
  const spec = buildEnrolmentsGuardSpec(
    settings,
    { tenant, reviewedBy, version: Number(opt("version") ?? 1) },
    hours ? { approvalTtlSeconds: Math.round(Number(hours) * 3600) } : {},
  );
  console.log(JSON.stringify(spec, null, 2));
}
