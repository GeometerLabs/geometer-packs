// Generate a Geometer Guard limits spec (schema 1) from a policy-refund-desk settings file.
//
//   node agents/templates/support/policy-refund-desk/scripts/guard-spec.ts \
//     --settings agents/templates/support/policy-refund-desk/settings/acme-saas.example.json \
//     --tenant acme-saas --reviewed-by priya.nair [--live] [--version 1] [--max-minor 500000]
//
// In pilot review-only mode (liveMoneyMovement: false, the default in settings), Guard forbids
// create_refund and create_credit by name so no live payout can leave the desk.
// In guarded live mode (liveMoneyMovement: true or --live), Guard bounds refund/credit amounts,
// holds calls above the active policy's auto_cap_minor for exact call-bound reviewer approval,
// enforces at-most-once execution via Idempotency-Key, forbids account transfers, and enforces
// daily spend and call-count caps.
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";

export interface PolicyConfig {
  policy_id: string;
  version: string;
  effective_from_ms: number;
  effective_to_ms?: number | null;
  return_window_days: number;
  auto_cap_minor: number;
  currency?: string;
  eligible_reasons: string[];
  non_refundable_tiers: string[];
  allow_split_refund_and_credit?: boolean;
  source_file?: string;
}

export interface DeskSettings {
  companyName: string;
  tenant?: string;
  currency: string;
  liveMoneyMovement: boolean;
  approvalTtlSeconds?: number;
  allowedReviewers?: string[];
  dailyRefundCapMinor?: number;
  dailyRefundCountCap?: number;
  policies: PolicyConfig[];
}

export interface GuardSpecOptions {
  tenant: string;
  reviewedBy: string;
  version?: number;
  liveOverride?: boolean;
  maxMinor?: number;
  approvalTtlSeconds?: number;
}

export interface GuardSpec {
  schema: 1;
  tenant: string;
  tool: string;
  name: string;
  version: number;
  reviewed_by: string;
  approval_ttl_seconds: number;
  routes: Array<{ method: string; path: string; operation: string }>;
  rules: Array<Record<string, unknown>>;
  limits: Array<Record<string, unknown>>;
  intents: Array<Record<string, unknown>>;
  fail_policy: unknown[];
}

function minorUnitName(currency: string): string {
  switch (currency.toUpperCase()) {
    case "INR":
      return "paise";
    case "USD":
    case "EUR":
    case "GBP":
      return "cents";
    default:
      return "minor_units";
  }
}

export function activePolicyOf(settings: DeskSettings): PolicyConfig {
  if (!Array.isArray(settings.policies) || settings.policies.length === 0) {
    throw new Error("Settings must declare at least one versioned policy.");
  }
  const sorted = [...settings.policies].sort((a, b) => b.effective_from_ms - a.effective_from_ms);
  const openEnded = sorted.find((p) => p.effective_to_ms == null);
  return openEnded ?? sorted[0];
}

export function buildGuardSpec(settings: DeskSettings, opts: GuardSpecOptions): GuardSpec {
  const tenant = opts.tenant.trim();
  const reviewedBy = opts.reviewedBy.trim();
  const version = opts.version ?? 1;
  if (!tenant) throw new Error("tenant is required.");
  if (!reviewedBy) throw new Error("reviewed_by is required.");
  if (!Number.isInteger(version) || version < 1) {
    throw new Error("version must be a whole number >= 1.");
  }

  const active = activePolicyOf(settings);
  const live = opts.liveOverride !== undefined ? opts.liveOverride : Boolean(settings.liveMoneyMovement);
  const currency = (active.currency || settings.currency || "INR").toUpperCase();
  const unit = minorUnitName(currency);
  const approvalTtlSeconds = opts.approvalTtlSeconds ?? settings.approvalTtlSeconds ?? 3600;
  const threshold = active.auto_cap_minor;
  if (!Number.isInteger(threshold) || threshold < 0) {
    throw new Error(`active policy auto_cap_minor must be an integer >= 0 (got ${threshold}).`);
  }
  const maxMinor = opts.maxMinor ?? Math.max(threshold * 5, 500000);
  if (!Number.isInteger(maxMinor) || maxMinor <= threshold) {
    throw new Error(`maxMinor (${maxMinor}) must be an integer strictly greater than auto_cap_minor (${threshold}).`);
  }
  const dailySpendCap = settings.dailyRefundCapMinor ?? Math.max(maxMinor * 2, 1000000);
  if (dailySpendCap < maxMinor) {
    throw new Error(`dailyRefundCapMinor (${dailySpendCap}) cannot be smaller than maxMinor (${maxMinor}).`);
  }
  const dailyCountCap = settings.dailyRefundCountCap ?? 50;

  const routes = [
    { method: "GET", path: "/v1/orders/{order_id}", operation: "get_order" },
    { method: "GET", path: "/v1/refunds/{refund_id}", operation: "get_refund" },
    { method: "POST", path: "/v1/refunds", operation: "create_refund" },
    { method: "POST", path: "/v1/credits", operation: "create_credit" },
    { method: "POST", path: "/v1/transfers", operation: "create_transfer" },
  ];

  const rules: Array<Record<string, unknown>> = [];
  const limits: Array<Record<string, unknown>> = [];
  const intents: Array<Record<string, unknown>> = [];

  if (!live) {
    // Pilot review-only mode: read-only billing lookups allowed; all money movement forbidden at Guard.
    rules.push(
      { id: "pilot-create_refund-forbidden", kind: "forbidden_call", operation: "create_refund" },
      { id: "pilot-create_credit-forbidden", kind: "forbidden_call", operation: "create_credit" },
      { id: "create_transfer-forbidden", kind: "forbidden_call", operation: "create_transfer" },
    );
  } else {
    rules.push(
      {
        id: "create_refund-amount-bound",
        kind: "argument_bound",
        operation: "create_refund",
        field: "amount",
        min: "1",
        max: String(maxMinor),
        units: { amount: unit },
      },
      {
        id: "create_refund-needs-approval",
        kind: "call_bound_approval",
        operation: "create_refund",
        amount_field: "amount",
        threshold: String(threshold),
        units: { amount: unit },
      },
      {
        id: "create_refund-once",
        kind: "at_most_once_effect",
        operation: "create_refund",
      },
      {
        id: "create_credit-amount-bound",
        kind: "argument_bound",
        operation: "create_credit",
        field: "amount",
        min: "1",
        max: String(maxMinor),
        units: { amount: unit },
      },
      {
        id: "create_credit-needs-approval",
        kind: "call_bound_approval",
        operation: "create_credit",
        amount_field: "amount",
        threshold: String(threshold),
        units: { amount: unit },
      },
      {
        id: "create_credit-once",
        kind: "at_most_once_effect",
        operation: "create_credit",
      },
      {
        id: "create_transfer-forbidden",
        kind: "forbidden_call",
        operation: "create_transfer",
      },
    );

    limits.push(
      {
        id: "create_refund-spend-per-day",
        kind: "spend",
        operation: "create_refund",
        amount_field: "amount",
        scope: [],
        cap: String(dailySpendCap),
        window_seconds: 86400,
      },
      {
        id: "create_refund-count-per-day",
        kind: "count",
        operation: "create_refund",
        scope: [],
        cap: String(dailyCountCap),
        window_seconds: 86400,
      },
      {
        id: "create_credit-count-per-day",
        kind: "count",
        operation: "create_credit",
        scope: [],
        cap: String(dailyCountCap),
        window_seconds: 86400,
      },
    );

    intents.push(
      {
        operation: "create_refund",
        key_fields: ["order_id", "ticket_id"],
        idempotency_header: "Idempotency-Key",
        derive_key: true,
      },
      {
        operation: "create_credit",
        key_fields: ["order_id", "ticket_id"],
        idempotency_header: "Idempotency-Key",
        derive_key: true,
      },
    );
  }

  return {
    schema: 1,
    tenant,
    tool: "refund-desk",
    name: `${tenant}-refund-desk`,
    version,
    reviewed_by: reviewedBy,
    approval_ttl_seconds: approvalTtlSeconds,
    routes,
    rules,
    limits,
    intents,
    fail_policy: [],
  };
}

function runCLI(): void {
  const args = process.argv.slice(2);
  const option = (name: string): string | undefined => {
    const i = args.indexOf(`--${name}`);
    return i === -1 ? undefined : args[i + 1];
  };
  if (args.includes("--help") || args.includes("-h")) {
    console.log(
      "Usage: node scripts/guard-spec.ts --settings <file> --tenant <id> --reviewed-by <id> [--live | --pilot] [--version 1] [--max-minor 500000] [--approval-hours 1]",
    );
    process.exit(0);
  }
  const file = option("settings");
  const tenant = option("tenant");
  const reviewedBy = option("reviewed-by");
  if (!file || !tenant || !reviewedBy) {
    console.error("Give --settings, --tenant and --reviewed-by (see --help).");
    process.exit(2);
  }
  const settings = JSON.parse(readFileSync(file, "utf8")) as DeskSettings;
  const liveOverride = args.includes("--live") ? true : args.includes("--pilot") ? false : undefined;
  const maxMinorRaw = option("max-minor");
  const hoursRaw = option("approval-hours");
  const spec = buildGuardSpec(settings, {
    tenant,
    reviewedBy,
    version: Number(option("version") ?? 1),
    liveOverride,
    maxMinor: maxMinorRaw ? Number(maxMinorRaw) : undefined,
    approvalTtlSeconds: hoursRaw ? Math.round(Number(hoursRaw) * 3600) : undefined,
  });
  console.log(JSON.stringify(spec, null, 2));
}

if (process.argv[1] && fileURLToPath(import.meta.url) === process.argv[1]) {
  try {
    runCLI();
  } catch (e) {
    console.error((e as Error).message);
    process.exit(1);
  }
}
