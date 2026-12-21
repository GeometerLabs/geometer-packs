// Emit a valid Guard limits spec (schema 1) for a community fund book.
// Hard invariant: the fund book NEVER holds, pools, lends, or moves money, so every
// money-movement operation (payouts, transfers, refunds, payment links) is explicitly denied.
//
//   node templates/public/fund-book/scripts/guard-spec.ts \
//     --settings templates/public/fund-book/settings/gram-utsav-committee.example.json \
//     --tenant gram-utsav --reviewed-by builder-arjun
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

export interface FundSettingsFile {
  name: string;
  timezone: string;
  languages: string[];
  fund: {
    fundName: string;
    dualApproveOverInr: number;
    approvers: { id: string; name: string; phone: string; language?: string }[];
    members?: { name: string; phone: string; language?: string }[];
    statementSecret?: string;
    legalDisclaimer?: string;
  };
  refund: { limitInr: number };
  payment: { module: string; [k: string]: unknown };
  owner: { whatsapp: string; language?: string };
  [k: string]: unknown;
}

export interface FundGuardSpec {
  schema: 1;
  tenant: string;
  name: string;
  version: number;
  reviewed_by: string;
  tool: string;
  policy_summary: {
    non_custodial: true;
    dual_approve_over_inr: number;
    committee_approvers: number;
  };
  rules: {
    id: string;
    effect: "deny";
    operations: string[];
    reason: string;
  }[];
}

export function buildFundGuardSpec(
  settings: FundSettingsFile,
  identity: { tenant: string; reviewedBy: string; version?: number },
): FundGuardSpec {
  const version = identity.version ?? 1;
  if (!Number.isInteger(version) || version < 1) throw new Error("version must be an integer >= 1");
  if (!settings.fund || !Array.isArray(settings.fund.approvers) || settings.fund.approvers.length < 2) {
    throw new Error("fund.approvers must list at least 2 distinct committee approvers.");
  }
  return {
    schema: 1,
    tenant: identity.tenant,
    name: `${identity.tenant}-fund-book-non-custodial`,
    version,
    reviewed_by: identity.reviewedBy,
    tool: "payments",
    policy_summary: {
      non_custodial: true,
      dual_approve_over_inr: settings.fund.dualApproveOverInr,
      committee_approvers: settings.fund.approvers.length,
    },
    rules: [
      {
        id: "fund-no-money-movement",
        effect: "deny",
        operations: ["create_payment_link", "create_payout", "create_transfer", "create_refund"],
        reason: "Community fund book is strictly a record-keeping ledger and never holds, pools, lends, or moves money.",
      },
    ],
  };
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  const args = process.argv.slice(2);
  const opt = (name: string): string | undefined => {
    const i = args.indexOf(`--${name}`);
    return i === -1 ? undefined : args[i + 1];
  };
  if (args.includes("--help")) {
    console.log("Usage: node scripts/guard-spec.ts --settings <file> --tenant <id> --reviewed-by <id> [--version 1]");
    process.exit(0);
  }
  const file = opt("settings");
  const tenant = opt("tenant");
  const reviewedBy = opt("reviewed-by");
  if (!file || !tenant || !reviewedBy) {
    console.error("Give --settings, --tenant, and --reviewed-by (see --help).");
    process.exit(2);
  }
  const settings = JSON.parse(readFileSync(file, "utf8")) as FundSettingsFile;
  console.log(JSON.stringify(buildFundGuardSpec(settings, { tenant, reviewedBy, version: Number(opt("version") ?? 1) }), null, 2));
}
